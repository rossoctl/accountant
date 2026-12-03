package record

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
	"github.com/rossoctl/accountant/host/skip"
	"github.com/rossoctl/accountant/host/thinkcount"
)

func recMsg(role, text string) (string, int) {
	s := fmt.Sprintf(`{"role":%q,"content":%q}`, role, text)
	return s, len(s)
}

func recBody(msgs ...string) []byte { return []byte(`{"messages":[` + strings.Join(msgs, ",") + `]}`) }

var recFacts = accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact}

var t0 = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func recMeta(n int, session string) accountant.RequestMeta {
	return accountant.RequestMeta{RequestID: fmt.Sprint("r", n), Session: session, At: time.Unix(int64(1000+n*10), 0),
		Billing: accountant.Billing{Mode: accountant.BillingAPI}}
}

func mustRecMsg(role, text string) string { s, _ := recMsg(role, text); return s }

// recOneRequest runs one request that masks a big message: it books a saving.
func recOneRequest(r *Recorder, n int, th accountant.Thread) *accountant.Request {
	big, nBig := recMsg("user", strings.Repeat("tool result ", 400))
	small, nSmall := recMsg("user", "[masked]")
	m0, _ := recMsg("user", "first")
	m2, _ := recMsg("assistant", "answer")
	op := accountant.Operation{Kind: accountant.KindRewrite, Operator: "demo.mask", ChangeID: "mask:a1",
		At:         accountant.Position{Section: accountant.SectionMessages, Index: 1},
		SizeBefore: accountant.Size{Bytes: nBig}, SizeAfter: accountant.Size{Bytes: nSmall}}
	req := r.Begin(recMeta(n, "s"), recBody(m0, big, m2))
	r.End(req, th, recBody(m0, small, m2), []accountant.Operation{op}, recFacts)
	return req
}

func TestRecorderPricesAMaskedMessage(t *testing.T) {
	r := NewRecorder()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	res := r.Compute(req, Usage{FreshInput: 10, CacheRead: 100})
	saved := 0
	for _, o := range res.Ops {
		saved += o.Saved.Input + o.Saved.CacheWrite5m + o.Saved.CacheWrite1h + o.Saved.CacheRead
	}
	if len(res.Checks) != 0 || saved == 0 {
		t.Fatalf("checks %+v, saved %d tokens; want none and a positive saving", res.Checks, saved)
	}
}

func TestEndRecordsTheClientAndForwardedBodies(t *testing.T) {
	r := NewRecorder()
	var rec EndRecord
	r.OnEnd = func(_ *accountant.Request, e EndRecord) { rec = e }
	m0 := mustRecMsg("user", "first")
	client := recBody(m0, mustRecMsg("user", strings.Repeat("x ", 50)))
	fwd := recBody(m0, mustRecMsg("user", "[masked]"))
	req := r.Begin(recMeta(1, "s"), client)
	got := r.End(req, ThreadOf("main", "", false), fwd, nil, recFacts)
	if len(got.Client.Pos) != 2 || len(got.Forwarded.Pos) != 2 {
		t.Fatalf("End saw client %d pos, forwarded %d pos; want 2 and 2", len(got.Client.Pos), len(got.Forwarded.Pos))
	}
	if len(rec.Forwarded.Pos) != 2 {
		t.Fatal("OnEnd must get the end record")
	}
}

func TestEndForgetsTheClientHashAndDropForgetsAnOpenOne(t *testing.T) {
	held := func(r *Recorder) (n int) { r.Clients.Range(func(any, any) bool { n++; return true }); return }
	r := NewRecorder()
	recOneRequest(r, 1, ThreadOf("main", "", false))
	if held(r) != 0 {
		t.Fatal("End must remove the client hash")
	}
	req := r.Begin(recMeta(2, "s"), recBody(mustRecMsg("user", "x")))
	if held(r) != 1 {
		t.Fatal("Begin must keep the client hash")
	}
	r.Drop(req)
	if held(r) != 0 {
		t.Fatal("Drop must remove the client hash")
	}
	var nilRec *Recorder
	nilRec.Drop(req) // nil-safe
}

func TestEndSharesTheWarmPrefixOnlyWhenPinged(t *testing.T) {
	body := recBody(mustRecMsg("user", "first"), mustRecMsg("user", "second"))
	pinged := recFacts
	accountant.PingFacts{LastPing: time.Unix(1015, 0), PingWindow: "ka:main:1"}.Apply(&pinged)

	r := NewRecorder()
	// One thread forwards a body, then a sibling of the same session forwards the same prefix,
	// with ping facts applied as a host would for a thread a keep-alive ping kept alive.
	req1 := r.Begin(recMeta(1, "s"), body)
	r.End(req1, ThreadOf("main", "", false), body, nil, recFacts)
	req2 := r.Begin(recMeta(2, "s"), body)
	got := r.End(req2, ThreadOf("other", "", false), body, nil, pinged)
	if len(got.Forwarded.Pos) == 0 {
		t.Fatal("End must still record the forwarded body")
	}
	// End wired SharedWarm into EntryFacts itself, not just into the store a direct caller could
	// read separately -- EndRecord.SharedWarm is exactly what facts.SharedWarm was set to.
	if got.SharedWarm == nil {
		t.Fatal("End must credit the pinged request with the warm sibling prefix")
	}
}

// Without ping facts, End's want gate (facts.PingWindow == "") finds no sibling: a rescue a ping
// did not earn is never credited, even though a live sibling exists.
func TestEndCreditsNoSharedWarmWithoutPingFacts(t *testing.T) {
	body := recBody(mustRecMsg("user", "first"), mustRecMsg("user", "second"))
	r := NewRecorder()
	req1 := r.Begin(recMeta(1, "s"), body)
	r.End(req1, ThreadOf("main", "", false), body, nil, recFacts)
	req2 := r.Begin(recMeta(2, "s"), body)
	got := r.End(req2, ThreadOf("other", "", false), body, nil, recFacts)
	if got.SharedWarm != nil {
		t.Fatalf("End credited SharedWarm %+v with no ping facts, want nil", *got.SharedWarm)
	}
	// The write still landed: a later, pinged thread of the session still sees "main" as a sibling.
	if r.Siblings.SharedWarm(recMeta(3, "s"), "third", recFacts.TTL, got.Forwarded, got.Breakpoints, true) == nil {
		t.Fatal("the unpinged request's own entry must still have been written for a later sibling")
	}
}

// pingMsgsBody is n messages after a 4000-byte system block, Anthropic-shaped with a cache_control
// mark on the system block and on message n-1 only, both at TTL 5m -- the same shape ex8/pingFacts
// sets up at the engine level (internal/engine/effects_test.go), rebuilt here through the wire
// format because host/record.Recorder.Begin/End take raw bytes, not a built accountant.Body.
func pingMsgsBody(n int) []byte {
	sys := `{"type":"text","text":"` + strings.Repeat("S", 4000) + `","cache_control":{"ttl":"5m"}}`
	msgs := make([]string, n)
	for i := 0; i < n; i++ {
		cc := ""
		if i == n-1 {
			cc = `,"cache_control":{"ttl":"5m"}`
		}
		msgs[i] = fmt.Sprintf(`{"role":"user","content":[{"type":"text","text":%q%s}]}`,
			fmt.Sprintf("msg%d %s", i, strings.Repeat("m", 900)), cc)
	}
	return []byte(`{"system":[` + sys + `],"messages":[` + strings.Join(msgs, ",") + `]}`)
}

// TestEndRecordLetsAHostCorrectSharedWarmBeforeCompute pins the correction path EndRecord's Thread
// and Facts fields exist for: a host whose own usage disproves a fact End guessed -- the documented
// case is clearing a SharedWarm credit a sibling's matching body earned at End, once the response's
// usage shows the credit was wrong -- calls req.EndRequest(rec.Thread, rec.Forwarded,
// rec.Breakpoints, correctedFacts) again, with rec.Facts.SharedWarm cleared, before it calls Compute
// exactly once.
//
// A real sibling thread of the same session forwards the same body first, so Siblings.Enter gives
// End a genuine (not fabricated) SharedWarm on the main thread's own End call -- then the test
// proves the redo-before-Compute path prices IDENTICALLY to a second, independent Recorder that
// never had a sibling at all, so Facts.SharedWarm was nil from End onward. Compute must run exactly
// once per request either way (a second Compute call on the same request would double-count the
// Tracker's own state), so the two paths are compared across two different Recorders, not two
// Compute calls on the one request.
func TestEndRecordLetsAHostCorrectSharedWarmBeforeCompute(t *testing.T) {
	meta := func(id string, at time.Time) accountant.RequestMeta {
		return accountant.RequestMeta{RequestID: id, Session: "s", At: at, Billing: accountant.Billing{Mode: accountant.BillingAPI}}
	}
	turn1Body, turn2Body := pingMsgsBody(6), pingMsgsBody(7)
	facts1 := accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact}
	facts2 := accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact,
		LastPing: t0.Add(24 * time.Minute), PingRead: &accountant.Position{Section: accountant.SectionMessages, Index: 5},
		PingWindow: "ka:main:w1"}
	usage2 := Usage{FreshInput: 10, CacheRead: 10000, CacheWrite: 500}

	// Ground truth: an independent Recorder with no sibling at all, so End's own Siblings.Enter call
	// returns a nil SharedWarm from the start -- this is what the corrected path below must match.
	want := func() accountant.Result {
		r := NewRecorder()
		req1 := r.Begin(meta("r1", t0.Add(20*time.Minute)), turn1Body)
		r.End(req1, ThreadOf("main", "", false), turn1Body, nil, facts1)
		if _, ok := r.ComputeSafe(req1, Usage{CacheWrite: 10000}); !ok {
			t.Fatal("turn 1 must price")
		}
		req2 := r.Begin(meta("r2", t0.Add(28*time.Minute)), turn2Body)
		rec := r.End(req2, ThreadOf("main", "", false), turn2Body, nil, facts2)
		if rec.Facts.SharedWarm != nil {
			t.Fatal("no sibling exists in this Recorder; End must not have set SharedWarm on its own")
		}
		return r.Compute(req2, usage2)
	}()

	// Corrected: a sibling of the same session really does earn a SharedWarm credit on the main
	// thread's own End call; the host then disproves it and redoes EndRequest, using exactly the
	// Thread/Forwarded/Breakpoints/Facts EndRecord returns, before Compute runs.
	got := func() accountant.Result {
		r := NewRecorder()
		req1 := r.Begin(meta("r1", t0.Add(20*time.Minute)), turn1Body)
		r.End(req1, ThreadOf("main", "", false), turn1Body, nil, facts1)
		if _, ok := r.ComputeSafe(req1, Usage{CacheWrite: 10000}); !ok {
			t.Fatal("turn 1 must price")
		}
		siblingReq := r.Begin(meta("rsib", t0.Add(26*time.Minute)), turn2Body)
		r.End(siblingReq, ThreadOf("other", "", false), turn2Body, nil, facts1)

		req2 := r.Begin(meta("r2", t0.Add(28*time.Minute)), turn2Body)
		rec := r.End(req2, ThreadOf("main", "", false), turn2Body, nil, facts2)
		if rec.Facts.SharedWarm == nil {
			t.Fatal("the sibling's matching body must have earned a real SharedWarm credit; test setup is wrong")
		}

		corrected := rec.Facts
		corrected.SharedWarm = nil
		req2.EndRequest(rec.Thread, rec.Forwarded, rec.Breakpoints, corrected)
		return r.Compute(req2, usage2)
	}()

	if len(want.CacheEffects) == 0 {
		t.Fatal("ground truth must have at least one cache effect; test setup is wrong")
	}
	if len(got.CacheEffects) != len(want.CacheEffects) {
		t.Fatalf("got %d cache effects, want %d: got=%+v want=%+v", len(got.CacheEffects), len(want.CacheEffects), got.CacheEffects, want.CacheEffects)
	}
	for i := range want.CacheEffects {
		if got.CacheEffects[i].Kind != want.CacheEffects[i].Kind || got.CacheEffects[i].Saved != want.CacheEffects[i].Saved {
			t.Fatalf("effect %d: got %+v, want %+v", i, got.CacheEffects[i], want.CacheEffects[i])
		}
	}
}

// TestEndRequestCalledTwiceWithTheSameOpsPricesOnce pins the risky half of EndRecord's new doc
// comment: a request that reported an operation (so the first EndRequest call's withReported stored
// it as active) and then has EndRequest called again with the same ops -- no Add in between -- must
// not count that operation twice. recOneRequest's own masked-message op is reused so the second
// EndRequest call runs on a record with real Active bookkeeping in it, not an empty one.
func TestEndRequestCalledTwiceWithTheSameOpsPricesOnce(t *testing.T) {
	usage := Usage{FreshInput: 10, CacheRead: 100}
	big, nBig := recMsg("user", strings.Repeat("tool result ", 400))
	small, nSmall := recMsg("user", "[masked]")
	m0, _ := recMsg("user", "first")
	m2, _ := recMsg("assistant", "answer")
	op := accountant.Operation{Kind: accountant.KindRewrite, Operator: "demo.mask", ChangeID: "mask:a1",
		At:         accountant.Position{Section: accountant.SectionMessages, Index: 1},
		SizeBefore: accountant.Size{Bytes: nBig}, SizeAfter: accountant.Size{Bytes: nSmall}}
	client, forwarded := recBody(m0, big, m2), recBody(m0, small, m2)

	// Reference: EndRequest runs exactly once, through End.
	want := func() accountant.Result {
		r := NewRecorder()
		req := r.Begin(recMeta(1, "s1"), client)
		r.End(req, ThreadOf("main", "", false), forwarded, []accountant.Operation{op}, recFacts)
		return r.Compute(req, usage)
	}()

	// EndRequest runs a second time, with the fields EndRecord exposes and the same facts (no
	// correction needed to exercise this claim) -- Add is not called again, so the active-operation
	// bookkeeping the first call already stored must come through unchanged.
	got := func() accountant.Result {
		r := NewRecorder()
		req := r.Begin(recMeta(2, "s2"), client)
		rec := r.End(req, ThreadOf("main", "", false), forwarded, []accountant.Operation{op}, recFacts)
		req.EndRequest(rec.Thread, rec.Forwarded, rec.Breakpoints, rec.Facts)
		return r.Compute(req, usage)
	}()

	if len(got.Ops) != 1 || len(want.Ops) != 1 {
		t.Fatalf("got %d priced ops, want %d (1): got=%+v want=%+v", len(got.Ops), len(want.Ops), got.Ops, want.Ops)
	}
	if got.Ops[0].Saved != want.Ops[0].Saved || got.Ops[0].Caused != want.Ops[0].Caused {
		t.Fatalf("a second EndRequest with the same ops must not change or double-count the priced operation:\n got  = %+v\n want = %+v",
			got.Ops[0], want.Ops[0])
	}
}

func TestThreadOfCarriesTheParent(t *testing.T) {
	if got := ThreadOf("a", "p", true); got.ID != "a" || got.Parent != "p" {
		t.Fatalf("%+v", got)
	}
	if got := ThreadOf("a", "p", false); got.Parent != "" {
		t.Fatalf("parent %q set without hasParent", got.Parent)
	}
}

func TestComputeSafeReportsAPanicAsNoResult(t *testing.T) {
	r := NewRecorder()
	// A nil request panics inside Compute; ComputeSafe must catch it and report ok=false.
	if _, ok := r.ComputeSafe(nil, Usage{CacheRead: 10}); ok {
		t.Fatal("a nil request must report ok=false, not panic")
	}
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	if _, ok := r.ComputeSafe(req, Usage{FreshInput: 10, CacheRead: 100}); !ok {
		t.Fatal("a normal request must price")
	}
}

func TestPrice(t *testing.T) {
	usage := Usage{FreshInput: 10, CacheRead: 100}
	t.Run("prices and spends the ping facts", func(t *testing.T) {
		r, pings := NewRecorder(), NewPingStore()
		pings.Put(PingKey("s", "main"), accountant.PingFacts{PingWindow: "w1"}, time.Now())
		req := recOneRequest(r, 1, ThreadOf("main", "", false))
		lowered := 0
		out := r.Price(req, PriceIn{Status: 200, Rounds: 1, Usage: usage, BeforeCompute: func() { lowered++ },
			Session: "s", Thread: "main", PingWindow: "w1", Pings: pings})
		if !out.Priced || out.NoResult != "" || lowered != 1 {
			t.Fatalf("priced=%v noResult=%q beforeCompute=%d", out.Priced, out.NoResult, lowered)
		}
		if _, ok := pings.Peek(PingKey("s", "main")); ok {
			t.Fatal("the ping facts the request read must be spent")
		}
	})
	t.Run("a rejected status books nothing and keeps the ping facts", func(t *testing.T) {
		r, pings := NewRecorder(), NewPingStore()
		pings.Put(PingKey("s", "main"), accountant.PingFacts{PingWindow: "w1"}, time.Now())
		req := recOneRequest(r, 1, ThreadOf("main", "", false))
		out := r.Price(req, PriceIn{Status: 429, Rounds: 1, Usage: usage, BeforeCompute: func() { t.Fatal("must not run") },
			Session: "s", Thread: "main", PingWindow: "w1", Pings: pings})
		if out.Priced || out.NoResult != skip.ReasonRejectedStatus {
			t.Fatalf("priced=%v noResult=%q", out.Priced, out.NoResult)
		}
		if _, ok := pings.Peek(PingKey("s", "main")); !ok {
			t.Fatal("a request that books nothing leaves the ping facts for the next one")
		}
	})
	t.Run("an unplaced deferral books nothing and keeps its reason", func(t *testing.T) {
		r := NewRecorder()
		req := recOneRequest(r, 1, ThreadOf("main", "", false))
		out := r.Price(req, PriceIn{Status: 200, Rounds: 1, NoResult: skip.ReasonDeferralUnplaced, Usage: usage,
			BeforeCompute: func() { t.Fatal("must not run") }})
		if out.Priced || out.NoResult != skip.ReasonDeferralUnplaced {
			t.Fatalf("priced=%v noResult=%q", out.Priced, out.NoResult)
		}
	})
	t.Run("several rounds book nothing and keep the earlier reason", func(t *testing.T) {
		r := NewRecorder()
		out := r.Price(recOneRequest(r, 1, ThreadOf("main", "", false)), PriceIn{Status: 200, Rounds: 2, NoResult: "earlier_reason", Usage: usage})
		if out.Priced || out.NoResult != "earlier_reason" {
			t.Fatalf("priced=%v noResult=%q", out.Priced, out.NoResult)
		}
	})
	t.Run("a panic in the library is no result", func(t *testing.T) {
		r := NewRecorder()
		out := r.Price(nil, PriceIn{Status: 200, Rounds: 1, Usage: usage})
		if out.Priced || out.NoResult != ReasonComputePanicked {
			t.Fatalf("priced=%v noResult=%q", out.Priced, out.NoResult)
		}
	})
	t.Run("a panic in the library books nothing and keeps the ping facts", func(t *testing.T) {
		r, pings := NewRecorder(), NewPingStore()
		pings.Put(PingKey("s", "main"), accountant.PingFacts{PingWindow: "w1"}, time.Now())
		out := r.Price(nil, PriceIn{Status: 200, Rounds: 1, Usage: usage,
			Session: "s", Thread: "main", PingWindow: "w1", Pings: pings})
		if out.Priced || out.NoResult != ReasonComputePanicked {
			t.Fatalf("priced=%v noResult=%q", out.Priced, out.NoResult)
		}
		if _, ok := pings.Peek(PingKey("s", "main")); !ok {
			t.Fatal("a request that panics books nothing and must leave the ping facts for the next one")
		}
	})
	t.Run("the host books the result before the rescue counter and the ping-facts drop", func(t *testing.T) {
		r, pings := NewRecorder(), NewPingStore()
		pings.Put(PingKey("s", "main"), accountant.PingFacts{PingWindow: "w1"}, time.Now())
		req := recOneRequest(r, 1, ThreadOf("main", "", false))
		calls := 0
		r.Price(req, PriceIn{Status: 200, Rounds: 1, Usage: usage, KaPings: 1, Session: "s", Thread: "main", Pings: pings,
			AfterCompute: func(accountant.Result) {
				calls++
				if _, ok := pings.Peek(PingKey("s", "main")); !ok {
					t.Error("the ping facts were spent before AfterCompute")
				}
				if r.RescueFactsMissing() != 0 {
					t.Error("the rescue counter ran before AfterCompute")
				}
			}})
		if calls != 1 || r.RescueFactsMissing() != 1 {
			t.Fatalf("AfterCompute calls=%d rescue=%d, want 1 and 1", calls, r.RescueFactsMissing())
		}
		r.Price(recOneRequest(r, 2, ThreadOf("main", "", false)), PriceIn{Status: 429, Rounds: 1, Usage: usage,
			AfterCompute: func(accountant.Result) { t.Error("AfterCompute ran for a request that books nothing") }})
	})
	t.Run("pings with no facts are counted", func(t *testing.T) {
		r := NewRecorder()
		r.Price(recOneRequest(r, 1, ThreadOf("main", "", false)), PriceIn{Status: 200, Rounds: 1, Usage: usage, KaPings: 2})
		r.Price(recOneRequest(r, 2, ThreadOf("main", "", false)), PriceIn{Status: 200, Rounds: 1, Usage: usage, KaPings: 2, PingWindow: "w"})
		if got := r.RescueFactsMissing(); got != 1 {
			t.Fatalf("RescueFactsMissing = %d, want 1", got)
		}
	})
}

// A thinking block the client sends back is priced at its own count (design D16): RecordThinking
// stores the count a response made, and Begin's parse must pass it through wire.ParseCounted, not
// Parse's own fixed nil count.
func TestBeginPricesAReturnedThinkingBlockAtItsOwnCount(t *testing.T) {
	sig := strings.Repeat("S", 3000)
	r := NewRecorder()
	r.RecordThinking(thinkcount.Response{Opaques: []string{sig}, Tokens: 1000, HasTokens: true})
	msg := `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"` + sig + `"}]}`
	req := r.Begin(recMeta(1, "s"), []byte(`{"messages":[`+msg+`]}`))
	rec := r.End(req, ThreadOf("main", "", false), []byte(`{"messages":[`+msg+`]}`), nil, recFacts)
	p := rec.Client.Pos[0]
	if p.OpaqueCounted != 3000 || p.OpaqueTokens != 1000 {
		t.Fatalf("position %+v, want 3000 counted bytes at 1000 tokens", p)
	}
}

// Begin drops the parse error and opens the record with an empty body on an invalid client body,
// exactly as before BeginErr existed: this is the regression Begin's contract must keep.
func TestBeginOnInvalidBodyOpensAnEmptyRecordAndDropsTheError(t *testing.T) {
	r := NewRecorder()
	req := r.Begin(recMeta(1, "s"), []byte("not json"))
	rec := r.End(req, ThreadOf("main", "", false), []byte("not json"), nil, recFacts)
	if len(rec.Client.Pos) != 0 {
		t.Fatalf("Client.Pos = %+v, want none (an invalid body parses as empty)", rec.Client.Pos)
	}
}

// BeginErr gives the caller the parse error Begin drops, so a host can choose not to open a record
// at all for an invalid client body, matching a host's own stricter rule.
func TestBeginErrReturnsTheParseErrorOnAnInvalidBody(t *testing.T) {
	r := NewRecorder()
	req, err := r.BeginErr(recMeta(1, "s"), []byte("not json"))
	if err == nil {
		t.Fatal("BeginErr err = nil, want a parse error for an invalid body")
	}
	r.Drop(req) // the host's abort path: discard the client hash, never call End or Price

	if _, ok := r.Clients.Load(req); ok {
		t.Fatal("Drop did not remove the client hash BeginErr stored")
	}
}

// A valid client body gives BeginErr a nil error, and the request behaves exactly as Begin's.
func TestBeginErrReturnsNoErrorOnAValidBody(t *testing.T) {
	r := NewRecorder()
	m0 := mustRecMsg("user", "first")
	req, err := r.BeginErr(recMeta(1, "s"), recBody(m0))
	if err != nil {
		t.Fatalf("BeginErr err = %v, want nil for a valid body", err)
	}
	rec := r.End(req, ThreadOf("main", "", false), recBody(m0), nil, recFacts)
	if len(rec.Client.Pos) != 1 {
		t.Fatalf("Client.Pos = %+v, want 1 position", rec.Client.Pos)
	}
}

// The full abort path: BeginErr, Drop on the error, and never call End/Price. A later request on
// the same thread must price exactly as it would on a Recorder that never saw the aborted request --
// proven here by running the same second request on a control Recorder and requiring equal
// accountant.Result values, not just equal parsed positions (which the abort path cannot touch
// regardless, so asserting on them alone would not catch a real leak).
func TestBeginErrAbortedRequestLeavesNoStateForTheNextOne(t *testing.T) {
	m0, m1 := mustRecMsg("user", "first"), mustRecMsg("user", "second")
	runSecondRequest := func(r *Recorder) accountant.Result {
		req := r.Begin(recMeta(2, "s"), recBody(m0, m1))
		r.End(req, ThreadOf("main", "", false), recBody(m0, m1), nil, recFacts)
		return r.Compute(req, Usage{FreshInput: 10, CacheRead: 5})
	}

	control := NewRecorder()
	controlRes := runSecondRequest(control)

	r := NewRecorder()
	bad, err := r.BeginErr(recMeta(1, "s"), []byte("not json"))
	if err == nil {
		t.Fatal("BeginErr err = nil, want a parse error")
	}
	r.Drop(bad) // the abort: no End, no Price
	res := runSecondRequest(r)

	if !reflect.DeepEqual(res, controlRes) {
		t.Fatalf("Compute after an aborted request = %+v, want %+v (the control, with no aborted request)", res, controlRes)
	}
}

func TestRecordThinkingAndNilSafety(t *testing.T) {
	r := NewRecorder()
	r.RecordThinking(thinkcount.Response{Opaques: []string{"sig"}, Tokens: 1000, HasTokens: true})
	if r.Thinking.Len() != 1 {
		t.Fatalf("Thinking.Len = %d, want 1", r.Thinking.Len())
	}
	var nilRec *Recorder
	nilRec.RecordThinking(thinkcount.Response{}) // nil-safe
	nilRec.NoteRescueFactsMissing()              // nil-safe
	if nilRec.RescueFactsMissing() != 0 {
		t.Fatal("a nil Recorder must report 0")
	}
}
