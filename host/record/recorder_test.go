package record

import (
	"fmt"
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
