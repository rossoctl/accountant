package record

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

func tracking() *Recorder {
	r := NewRecorder()
	r.TrackRequests = true
	return r
}

// forgetScenario opens a sibling request on thread "a", then a second request on thread "b" with the
// same body, and finishes "a" as finish says. It returns what "b" is credited at End.
func forgetScenario(t *testing.T, r *Recorder, finish func(r *Recorder, a *accountant.Request)) *accountant.Position {
	t.Helper()
	body := pingMsgsBody(6)
	pinged := recFacts
	accountant.PingFacts{LastPing: time.Unix(1015, 0), PingWindow: "ka:b:1"}.Apply(&pinged)
	a := r.Begin(recMeta(1, "s"), body)
	r.End(a, ThreadOf("a", "", false), body, nil, recFacts)
	finish(r, a)
	b := r.Begin(recMeta(2, "s"), body)
	return r.End(b, ThreadOf("b", "", false), body, nil, pinged).SharedWarm
}

func TestTrackedRequestStateLivesFromEndToPriceOrDrop(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	if r.OpenRequests() != 1 {
		t.Fatalf("End keeps %d requests, want 1", r.OpenRequests())
	}
	r.Price(req, PriceIn{Status: 200, Rounds: 1, Usage: Usage{FreshInput: 10, CacheRead: 100}})
	if r.OpenRequests() != 0 {
		t.Fatal("Price must release the state of a priced request")
	}
	req = recOneRequest(r, 2, ThreadOf("main", "", false))
	r.Drop(req)
	if r.OpenRequests() != 0 {
		t.Fatal("Drop must release the state")
	}
	var nilRec *Recorder
	if nilRec.OpenRequests() != 0 {
		t.Fatal("a nil Recorder holds nothing")
	}
}

func TestStateIsOffByDefault(t *testing.T) {
	r := NewRecorder()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	if r.OpenRequests() != 0 {
		t.Fatal("an untracked Recorder keeps no request state")
	}
	if r.RatioFor(req, Usage{FreshInput: 10, CacheRead: 100}) != nil {
		t.Fatal("RatioFor has no body without TrackRequests")
	}
	if tok, by := r.RatioTextFor(req, Usage{FreshInput: 10, CacheRead: 100}, 200, 1); tok != 0 || by != 0 {
		t.Fatal("RatioTextFor keeps none without TrackRequests")
	}
}

func TestDropForgetsTheSiblingEntryOfAnEndedRequest(t *testing.T) {
	kept := forgetScenario(t, tracking(), func(r *Recorder, a *accountant.Request) {
		r.Price(a, PriceIn{Status: 200, Rounds: 1, Usage: Usage{FreshInput: 10, CacheWrite: 1000}})
	})
	if kept == nil {
		t.Fatal("setup: a priced sibling must earn the credit")
	}
	if got := forgetScenario(t, tracking(), func(r *Recorder, a *accountant.Request) { r.Drop(a) }); got != nil {
		t.Fatalf("Drop left the sibling entry: credit %+v", *got)
	}
	// Without TrackRequests, Drop keeps today's behavior: the entry stays.
	if got := forgetScenario(t, NewRecorder(), func(r *Recorder, a *accountant.Request) { r.Drop(a) }); got == nil {
		t.Fatal("an untracked Recorder must not forget a sibling")
	}
}

func TestPriceWithARejectedStatusForgetsTheSiblingEntry(t *testing.T) {
	got := forgetScenario(t, tracking(), func(r *Recorder, a *accountant.Request) {
		out := r.Price(a, PriceIn{Status: 503, Rounds: 1, Usage: Usage{FreshInput: 10}})
		if out.Priced {
			t.Fatal("a rejected request books no figure")
		}
	})
	if got != nil {
		t.Fatalf("a rejected request left the sibling entry: credit %+v", *got)
	}
	if got := forgetScenario(t, NewRecorder(), func(r *Recorder, a *accountant.Request) {
		r.Price(a, PriceIn{Status: 503, Rounds: 1})
	}); got == nil {
		t.Fatal("an untracked Recorder must not forget a sibling")
	}
	// A non-rejected request that books no figure (several rounds) keeps its entry.
	if got := forgetScenario(t, tracking(), func(r *Recorder, a *accountant.Request) {
		r.Price(a, PriceIn{Status: 200, Rounds: 3, Usage: Usage{FreshInput: 10}})
	}); got == nil {
		t.Fatal("a multi-round request wrote the cache; its entry stays")
	}
}

// overruleResult prices a request with a sibling credit, with the usage u, and returns what Price
// decided. withSibling false builds the ground truth: the same request with no sibling at all.
func overruleResult(t *testing.T, track, withSibling bool, u Usage) PriceOut {
	t.Helper()
	meta := func(id string, at time.Time) accountant.RequestMeta {
		return accountant.RequestMeta{RequestID: id, Session: "s", At: at, Billing: accountant.Billing{Mode: accountant.BillingAPI}}
	}
	turn1, turn2 := pingMsgsBody(6), pingMsgsBody(7)
	facts1 := accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact}
	facts2 := accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact,
		LastPing: t0.Add(24 * time.Minute), PingRead: &accountant.Position{Section: accountant.SectionMessages, Index: 5},
		PingWindow: "ka:main:w1"}
	r := NewRecorder()
	r.TrackRequests = track
	req1 := r.Begin(meta("r1", t0.Add(20*time.Minute)), turn1)
	r.End(req1, ThreadOf("main", "", false), turn1, nil, facts1)
	if _, ok := r.ComputeSafe(req1, Usage{CacheWrite: 10000}); !ok {
		t.Fatal("turn 1 must price")
	}
	if withSibling {
		sib := r.Begin(meta("rsib", t0.Add(26*time.Minute)), turn2)
		r.End(sib, ThreadOf("other", "", false), turn2, nil, facts1)
	}
	req2 := r.Begin(meta("r2", t0.Add(28*time.Minute)), turn2)
	rec := r.End(req2, ThreadOf("main", "", false), turn2, nil, facts2)
	if withSibling && rec.Facts.SharedWarm == nil {
		t.Fatal("setup: the sibling must earn a SharedWarm credit")
	}
	out := r.Price(req2, PriceIn{Status: 200, Rounds: 1, Usage: u})
	if !out.Priced {
		t.Fatalf("not priced: %q", out.NoResult)
	}
	return out
}

func TestPriceLetsTheUsageOverruleASiblingCredit(t *testing.T) {
	// The request read little and wrote much: the sibling's write was not readable to it.
	wrote := Usage{FreshInput: 10, CacheRead: 100, CacheWrite: 10400}
	truth := overruleResult(t, true, false, wrote)
	if len(truth.Result.CacheEffects) == 0 {
		t.Fatal("setup: the ground truth must have a cache effect")
	}
	if got := overruleResult(t, true, true, wrote); !reflect.DeepEqual(got.Result.CacheEffects, truth.Result.CacheEffects) {
		t.Fatalf("overruled: %+v, want the no-sibling effects %+v", got.Result.CacheEffects, truth.Result.CacheEffects)
	} else if !got.SharedWarmOverruled {
		t.Error("overruled: PriceOut.SharedWarmOverruled must be true")
	}
	if got := overruleResult(t, false, true, wrote); reflect.DeepEqual(got.Result.CacheEffects, truth.Result.CacheEffects) {
		t.Fatal("setup: without TrackRequests the credit must stay, so this case must differ from the ground truth")
	} else if got.SharedWarmOverruled {
		t.Error("without TrackRequests, overruleSibling never runs: SharedWarmOverruled must be false")
	}
	// The request read the whole shared prefix: the sibling counts, the credit stays.
	read := Usage{FreshInput: 10, CacheRead: 10400, CacheWrite: 100}
	got, want := overruleResult(t, true, true, read), overruleResult(t, false, true, read)
	if !reflect.DeepEqual(got.Result.CacheEffects, want.Result.CacheEffects) {
		t.Fatalf("a full read must keep the credit: %+v, want %+v", got.Result.CacheEffects, want.Result.CacheEffects)
	}
	if got.SharedWarmOverruled {
		t.Error("a full read must not overrule the credit: SharedWarmOverruled must be false")
	}
	// A request that wrote nothing is never overruled.
	none := Usage{FreshInput: 10, CacheRead: 100}
	got, want = overruleResult(t, true, true, none), overruleResult(t, false, true, none)
	if !reflect.DeepEqual(got.Result.CacheEffects, want.Result.CacheEffects) {
		t.Fatalf("no write: %+v, want %+v", got.Result.CacheEffects, want.Result.CacheEffects)
	}
	if got.SharedWarmOverruled {
		t.Error("no write: SharedWarmOverruled must be false")
	}
}

func TestRatioForIsTheRatioOfTheResult(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	u := Usage{FreshInput: 10, CacheRead: 100}
	got := r.RatioFor(req, u)
	if got == nil {
		t.Fatal("RatioFor is nil for an ended request")
	}
	res := r.Compute(req, u)
	if res.Ratio == nil {
		t.Fatal("Result.Ratio is nil")
	}
	gt, gb := got.Text()
	wt, wb := res.Ratio.Text()
	if gt != wt || gb != wb || got.Tokens(1234) != res.Ratio.Tokens(1234) {
		t.Fatalf("RatioFor = %d tokens over %d bytes, Result.Ratio = %d over %d", gt, gb, wt, wb)
	}
	r.Drop(req)
	if r.RatioFor(req, u) != nil {
		t.Fatal("Drop must forget the forwarded body")
	}
	var nilRec *Recorder
	req2 := recOneRequest(r, 2, ThreadOf("main", "", false))
	if nilRec.RatioFor(req2, u) != nil || r.RatioFor(nil, u) != nil || r.RatioFor(req2, Usage{}) != nil {
		t.Fatal("a nil Recorder, a nil request and an empty usage answer nil")
	}
}

func TestRatioTextForKeepsOnlyARatioThatBooksAFigure(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	u := Usage{FreshInput: 10, CacheRead: 100}
	if tok, by := r.RatioTextFor(req, u, 200, 1); tok <= 0 || by <= 0 {
		t.Fatalf("one round, status 200: %d, %d, want a ratio", tok, by)
	}
	for name, c := range map[string][2]int{"several rounds": {200, 3}, "rejected": {429, 1}} {
		if tok, by := r.RatioTextFor(req, u, c[0], c[1]); tok != 0 || by != 0 {
			t.Errorf("%s: %d, %d, want none", name, tok, by)
		}
	}
	if tok, by := r.RatioTextFor(req, Usage{FreshInput: 3}, 200, 1); tok != 0 || by != 0 {
		t.Errorf("an out-of-range ratio: %d, %d, want none", tok, by)
	}
	var nilRec *Recorder
	if tok, by := nilRec.RatioTextFor(req, u, 200, 1); tok != 0 || by != 0 {
		t.Errorf("nil Recorder: %d, %d", tok, by)
	}
}

func TestRatioTextOfMirrorsRatioTextFor(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	u := Usage{FreshInput: 10, CacheRead: 100}
	res := r.Compute(req, u)
	wantTok, wantBy := r.RatioTextFor(req, u, 200, 1)
	if tok, by := RatioTextOf(res); tok != wantTok || by != wantBy || tok <= 0 || by <= 0 {
		t.Fatalf("RatioTextOf = %d, %d, want %d, %d", tok, by, wantTok, wantBy)
	}
	if tok, by := RatioTextOf(accountant.Result{}); tok != 0 || by != 0 {
		t.Errorf("no ratio: %d, %d, want none", tok, by)
	}
	// A media price above the bill gives a capped Ratio (accountant's own rule, §5.3): RatioTextOf
	// then keeps none, the same as the Capped check inside RatioTextFor.
	image := []byte(`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` +
		strings.Repeat("A", 400000) + `"}}`)
	capped := accountant.NewRatio(100, accountant.NewBody(nil, nil, [][]byte{image, []byte("t")}))
	if !capped.Capped() {
		t.Fatal("setup: fixture is not capped")
	}
	if tok, by := RatioTextOf(accountant.Result{Ratio: &capped}); tok != 0 || by != 0 {
		t.Errorf("capped ratio: %d, %d, want none", tok, by)
	}
}

func TestLowerTTLIsNilSafe(t *testing.T) {
	r := NewRecorder()
	f := accountant.EntryFacts{TTL: time.Hour}
	if got := r.LowerTTL(nil, "k", f, 100, 0); got.TTL != time.Hour {
		t.Fatalf("a nil request changed the facts: %+v", got)
	}
	var nilRec *Recorder
	if got := nilRec.LowerTTL(nil, "k", f, 100, 0); got.TTL != time.Hour {
		t.Fatalf("a nil Recorder changed the facts: %+v", got)
	}
}

func TestLowerTTLLowersTheFactsToTheBilledTier(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	asked := accountant.EntryFacts{TTL: time.Hour, Lifetime: accountant.LifetimeExact}
	// The request asked for 1h and the gateway billed the write at 5m (no 1h tokens).
	if got := r.LowerTTL(req, PingKey("s", "main"), asked, 300, 0); got.TTL != BaseTTL {
		t.Fatalf("TTL = %v, want %v", got.TTL, BaseTTL)
	}
	if oneHour, ok := r.Tiers.Get(PingKey("s", "main")); !ok || oneHour {
		t.Fatalf("the tier store holds oneHour=%v ok=%v, want a 5m tier", oneHour, ok)
	}
	// A mixed write (1-hour head, 5-minute tail) keeps the asked tier.
	if got := r.LowerTTL(req, PingKey("s", "mixed"), asked, 300, 200); got.TTL != time.Hour {
		t.Fatalf("mixed write: TTL = %v, want 1h", got.TTL)
	}
	// A write billed at 1h keeps the asked tier.
	if got := r.LowerTTL(req, PingKey("s", "other"), asked, 300, 300); got.TTL != time.Hour {
		t.Fatalf("TTL = %v, want 1h", got.TTL)
	}
	// A read-only turn keeps the thread's last billed tier (5m here).
	if got := r.LowerTTL(req, PingKey("s", "main"), asked, 0, 0); got.TTL != BaseTTL {
		t.Fatalf("read-only turn: TTL = %v, want the remembered %v", got.TTL, BaseTTL)
	}
	// A minimum lifetime has no tier to lower.
	if got := r.LowerTTL(req, PingKey("s", "min"), accountant.EntryFacts{TTL: time.Hour, Lifetime: accountant.LifetimeMinimum}, 300, 0); got.TTL != time.Hour {
		t.Fatalf("minimum lifetime: TTL = %v, want 1h", got.TTL)
	}
}

// accountant#234: a write whose own ask is already at or below the 5-minute tier must still teach
// tiers that it billed 5m, so a later 1h-ask read-only turn on the same thread downgrades instead of
// keeping a stale 1h from an earlier write.
func TestLowerTTLLearnsA5MinuteWriteBelowAnAlreadyLowTTL(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	key := PingKey("s", "main")
	asked1h := accountant.EntryFacts{TTL: time.Hour, Lifetime: accountant.LifetimeExact}
	asked5m := accountant.EntryFacts{TTL: BaseTTL, Lifetime: accountant.LifetimeExact}

	// 1h-ask write, billed 1h.
	if got := r.LowerTTL(req, key, asked1h, 300, 300); got.TTL != time.Hour {
		t.Fatalf("setup: TTL = %v, want 1h", got.TTL)
	}
	// 5m-ask write, billed 5m. Nothing to lower (the ask is already 5m), but the tier store must
	// still learn it billed 5m.
	if got := r.LowerTTL(req, key, asked5m, 300, 0); got.TTL != BaseTTL {
		t.Fatalf("5m-ask write: TTL = %v, want %v", got.TTL, BaseTTL)
	}
	if oneHour, ok := r.Tiers.Get(key); !ok || oneHour {
		t.Fatalf("after the 5m-ask write, tier store holds oneHour=%v ok=%v, want (false, true)", oneHour, ok)
	}
	// A later 1h-ask, read-only turn on the same thread must now downgrade: the last write billed 5m.
	if got := r.LowerTTL(req, key, asked1h, 0, 0); got.TTL != BaseTTL {
		t.Fatalf("1h-ask read-only turn: TTL = %v, want the remembered %v", got.TTL, BaseTTL)
	}
}

// accountant#234 (round-1 review): a write whose entry TTL is 5m can still bill its HEAD at 1h --
// providerfacts.For gives TTL 1h only when every breakpoint of the write asks for it, so a mixed
// write (a 1h head, a 5m tail) has a 5m entry TTL but a 1h head. The tier store must remember 1h
// for it, the same as HeadLifetimeOneHour does, not a hardcoded 5m.
func TestLowerTTLLearnsTheHeadTierOfAMixedWriteBelowAnAlreadyLowTTL(t *testing.T) {
	r := tracking()
	req := recOneRequest(r, 1, ThreadOf("main", "", false))
	key := PingKey("s", "main")
	asked1h := accountant.EntryFacts{TTL: time.Hour, Lifetime: accountant.LifetimeExact}
	// A mixed write: the entry TTL is 5m (not every breakpoint asked 1h), but the gateway billed
	// the head at 1h (cacheWrite1h > 0).
	mixed5mEntry := accountant.EntryFacts{TTL: BaseTTL, Lifetime: accountant.LifetimeExact}

	if got := r.LowerTTL(req, key, mixed5mEntry, 300, 200); got.TTL != BaseTTL {
		t.Fatalf("mixed write: TTL = %v, want %v (the ask was already 5m)", got.TTL, BaseTTL)
	}
	if oneHour, ok := r.Tiers.Get(key); !ok || !oneHour {
		t.Fatalf("after the mixed write, tier store holds oneHour=%v ok=%v, want (true, true): the head billed 1h", oneHour, ok)
	}
	// A later 1h-ask, read-only turn on the same thread must keep the asked tier: the last write's
	// head is still alive at 1h.
	if got := r.LowerTTL(req, key, asked1h, 0, 0); got.TTL != time.Hour {
		t.Fatalf("1h-ask read-only turn: TTL = %v, want 1h (the remembered head tier)", got.TTL)
	}
}

// A downgraded request must also lower its own sibling entry, so a later sibling does not credit an
// hour the entry never got.
func TestLowerTTLLowersTheSiblingEntry(t *testing.T) {
	body := []byte(strings.ReplaceAll(string(pingMsgsBody(6)), `"ttl":"5m"`, `"ttl":"1h"`))
	run := func(track bool) *accountant.Position {
		r := NewRecorder()
		r.TrackRequests = track
		asked := accountant.EntryFacts{TTL: time.Hour, Lifetime: accountant.LifetimeExact}
		a := r.Begin(recMeta(1, "s"), body)
		r.End(a, ThreadOf("a", "", false), body, nil, asked)
		r.LowerTTL(a, PingKey("s", "a"), asked, 5000, 0) // the gateway billed it at 5m
		// 20 minutes later a pinged sibling asks: a 5m entry is dead, a 1h entry is alive.
		meta := recMeta(1, "s")
		meta.RequestID, meta.At = "r2", meta.At.Add(20*time.Minute)
		pinged := asked
		accountant.PingFacts{LastPing: meta.At.Add(-time.Minute), PingWindow: "ka:b:1"}.Apply(&pinged)
		b := r.Begin(meta, body)
		return r.End(b, ThreadOf("b", "", false), body, nil, pinged).SharedWarm
	}
	if run(true) != nil {
		t.Fatal("a downgraded entry must not warm a sibling 20 minutes later")
	}
	if run(false) == nil {
		t.Fatal("setup: without TrackRequests the entry keeps its asked hour")
	}
}

// trackedSharedRequest ends a request with a sibling credit and, when withOp, a rewrite operation.
// withSibling false gives the same request with no sibling.
func trackedSharedRequest(t *testing.T, withSibling, withOp bool) (*Recorder, *accountant.Request) {
	t.Helper()
	meta := func(id string, at time.Time) accountant.RequestMeta {
		return accountant.RequestMeta{RequestID: id, Session: "s", At: at, Billing: accountant.Billing{Mode: accountant.BillingAPI}}
	}
	turn1, turn2 := pingMsgsBody(6), pingMsgsBody(7)
	client2 := turn2
	var ops []accountant.Operation
	if withOp {
		// The client sent a big last message; the forwarded body has the small one, as pingMsgsBody builds it.
		bigLast := strings.Replace(string(turn2), "msg6 ", "msg6 "+strings.Repeat("x", 3000), 1)
		client2 = []byte(bigLast)
		ops = []accountant.Operation{{Kind: accountant.KindRewrite, Operator: "demo.mask", ChangeID: "mask:a1",
			At:         accountant.Position{Section: accountant.SectionMessages, Index: 6},
			SizeBefore: accountant.Size{Bytes: lastMsgBytes(bigLast)}, SizeAfter: accountant.Size{Bytes: lastMsgBytes(string(turn2))}}}
	}
	facts1 := accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact}
	facts2 := accountant.EntryFacts{TTL: 5 * time.Minute, Lifetime: accountant.LifetimeExact,
		LastPing: t0.Add(24 * time.Minute), PingRead: &accountant.Position{Section: accountant.SectionMessages, Index: 5},
		PingWindow: "ka:main:w1"}
	r := tracking()
	req1 := r.Begin(meta("r1", t0.Add(20*time.Minute)), turn1)
	r.End(req1, ThreadOf("main", "", false), turn1, nil, facts1)
	r.ComputeSafe(req1, Usage{CacheWrite: 10000})
	if withSibling {
		sib := r.Begin(meta("rsib", t0.Add(26*time.Minute)), turn2)
		r.End(sib, ThreadOf("other", "", false), turn2, nil, facts1)
	}
	req2 := r.Begin(meta("r2", t0.Add(28*time.Minute)), client2)
	rec := r.End(req2, ThreadOf("main", "", false), turn2, ops, facts2)
	if withSibling && rec.Facts.SharedWarm == nil {
		t.Fatal("setup: the sibling must earn a SharedWarm credit")
	}
	return r, req2
}

func TestOverruleWithARewriteOperationEqualsNoSibling(t *testing.T) {
	wrote := Usage{FreshInput: 10, CacheRead: 100, CacheWrite: 10400}
	price := func(withSibling bool) accountant.Result {
		r, req := trackedSharedRequest(t, withSibling, true)
		out := r.Price(req, PriceIn{Status: 200, Rounds: 1, Usage: wrote})
		if !out.Priced {
			t.Fatalf("not priced: %q", out.NoResult)
		}
		return out.Result
	}
	got, want := price(true), price(false)
	// Setup check: without the overrule the credit stays and the result differs.
	r, req := trackedSharedRequest(t, true, true)
	r.open.Delete(req)
	if kept := r.Compute(req, wrote); reflect.DeepEqual(kept.CacheEffects, want.CacheEffects) && reflect.DeepEqual(kept.Ops, want.Ops) {
		t.Fatal("setup: the sibling credit must change the result, or this test proves nothing")
	}
	if len(got.Checks) != 0 || len(want.Checks) != 0 {
		t.Fatalf("check failures: got %+v, want %+v (unique_change or sum)", got.Checks, want.Checks)
	}
	if !reflect.DeepEqual(got.CacheEffects, want.CacheEffects) || !reflect.DeepEqual(got.Ops, want.Ops) {
		t.Fatalf("overruled with an operation: effects %+v ops %+v, want %+v %+v",
			got.CacheEffects, got.Ops, want.CacheEffects, want.Ops)
	}
}

// The overrule clears the credit only when the read is more than 1/16 below the shared prefix.
func TestOverruleMarginBoundary(t *testing.T) {
	const total = 10500
	usage := func(read int64) Usage { return Usage{FreshInput: 10, CacheRead: read, CacheWrite: total - read} }
	r, req := trackedSharedRequest(t, true, false)
	o, _ := r.open.Load(req)
	shared, ok := sharedTokens(o.(openRequest), usage(0))
	if !ok || shared < 100 {
		t.Fatalf("setup: shared = %d, ok = %v", shared, ok)
	}
	edge := shared - shared/sharedWriteMargin
	cleared := func(read int64) bool {
		r, req := trackedSharedRequest(t, true, false)
		o, _ := r.open.Load(req)
		r.overruleSibling(req, o.(openRequest), usage(read))
		// overruleSibling re-ends the request with the cleared facts; the open state keeps the old ones,
		// so observe the effect by pricing against the no-sibling truth instead.
		res := r.Compute(req, usage(read))
		rt, rq := trackedSharedRequest(t, false, false)
		truth := rt.Compute(rq, usage(read))
		return reflect.DeepEqual(res.CacheEffects, truth.CacheEffects)
	}
	if cleared(edge) {
		t.Fatalf("a read of %d (the margin edge) must keep the credit", edge)
	}
	if !cleared(edge - 1) {
		t.Fatalf("a read of %d (just below the margin) must clear the credit", edge-1)
	}
}

// lastMsgBytes is the size of the last message of a pingMsgsBody body.
func lastMsgBytes(body string) int {
	i := strings.LastIndex(body, `{"role":"user"`)
	return len(strings.TrimSuffix(body[i:], `]}`))
}
