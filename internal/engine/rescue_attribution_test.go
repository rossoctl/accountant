package engine

import (
	"math"
	"testing"
	"time"
)

// Rates of the tests, in dollars for a million tokens. They give the figures of accountant#152: 819,794
// tokens at the read rate are $0.12, and their write-to-read difference is $2.99.
const (
	rateRead  = 0.15
	rateWrite = 3.8
	rateIn    = 3.0
)

func usd(t TierTokens) float64 {
	return (float64(t.CacheRead)*rateRead + float64(t.CacheWrite5m+t.CacheWrite1h)*rateWrite + float64(t.Input)*rateIn) / 1e6
}

// usdParts is the money of each owner on a rescued request, and the bill difference they must sum to.
type usdParts struct {
	ops, rescue, interaction, total float64
}

func partsOf(res Result) usdParts {
	var p usdParts
	for _, o := range res.Ops {
		p.ops += usd(o.Saved) - usd(o.Caused)
	}
	for _, e := range res.CacheEffects {
		if !e.InBaseline {
			p.rescue += usd(e.Saved) - usd(e.Caused)
		}
	}
	p.interaction = usd(res.Interaction) - usd(res.InteractionCaused)
	p.total = p.ops + p.rescue + p.interaction
	return p
}

func closeUSD(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// issue152 is the example of the issue. A summary removed 819,794 tokens on the earlier request, and a
// ping kept the summarized prompt (191,259 tokens) warm. The request that follows reads it, and the client
// body would have written everything cold. The summary is active (replayed): the ping never read the span.
func issue152(reReport bool) (Result, int) {
	sysB := []blk{b("sys", 10_000)}
	client := mk(nil, sysB, []blk{b("m0", 919_794), b("m1", 81_259), b("m2", 500)})
	fwd := mk(nil, sysB, []blk{b("m0", 100_000), b("m1", 81_259), b("m2", 500)})
	client1 := mk(nil, sysB, []blk{b("m0", 919_794), b("m1", 81_259)})
	fwd1 := mk(nil, sysB, []blk{b("m0", 100_000), b("m1", 81_259)})
	ts := NewTrackers()
	f := pingFacts()
	f.PingRead = ptr(msg(1))
	bps := bps5(sys(0), msg(1))
	req{at: t0.Add(20 * time.Minute), client: client1, clientBPs: bps, facts: f, fwd: fwd1,
		ops: []Operation{rewrite("sum", "summary", "summary:1", msg(0), 919_794, 100_000)}, usage: Usage{CacheWrite: 191_259}}.run(ts)
	second := req{at: t0.Add(28 * time.Minute), client: client, clientBPs: bps5(sys(0), msg(2)), facts: f, fwd: fwd,
		usage: Usage{CacheRead: 191_259, CacheWrite: 500}}
	if reReport { // a host that reports its summary again on every request, under the same ChangeID
		second.ops = []Operation{rewrite("sum2", "summary", "summary:1", msg(0), 919_794, 100_000)}
	}
	return second.run(ts), 10_000 + 919_794 + 81_259 + 500
}

// The example of accountant#152. Before: the rewrite booked $0.12 (the removed span at the read price), the
// rescue $0.70 and the interaction $2.99. After: the rewrite books the removed span at the price that the
// client body would have paid, the cold write, and the interaction is 0. The total does not change.
func TestARescuedSummaryOwnsItsRemovedSpanAtTheBaselineTier(t *testing.T) {
	for _, reReport := range []bool{false, true} {
		checkIssue152(t, reReport)
	}
}

func checkIssue152(t *testing.T, reReport bool) {
	res, clientTokens := issue152(reReport)
	noChecks(t, res)
	id := "active:summary:1"
	if reReport {
		id = "sum2"
	}
	p := findOp(t, res, id)
	if p.Saved != (TierTokens{CacheWrite5m: 819_794}) {
		t.Fatalf("summary saved %+v, want 819,794 at the write tier", p.Saved)
	}
	wantNoInteraction(t, res)
	e := effect(t, res, EffectRescue)
	if e.Saved != (TierTokens{CacheWrite5m: 191_259}) || e.Caused != (TierTokens{CacheRead: 191_259}) {
		t.Fatalf("rescue %+v, want 191,259 tokens write -> read: only what the ping read", e)
	}
	got := partsOf(res)
	// the figures before: 819,794 at the read rate, and the write-to-read difference on the same tokens
	oldRewrite, oldInteraction := 819_794*rateRead/1e6, 819_794*(rateWrite-rateRead)/1e6
	oldRescue := 191_259 * (rateWrite - rateRead) / 1e6
	if !closeUSD(got.ops, oldRewrite+oldInteraction) || !closeUSD(got.rescue, oldRescue) || !closeUSD(got.interaction, 0) {
		t.Fatalf("usdParts %+v, want rewrite %.4f, rescue %.4f, interaction 0", got, oldRewrite+oldInteraction, oldRescue)
	}
	if !closeUSD(got.total, oldRewrite+oldInteraction+oldRescue) {
		t.Fatalf("total %.4f changed from %.4f", got.total, oldRewrite+oldInteraction+oldRescue)
	}
	// the bill difference: the client body written cold, less the bill
	bill := (191_259*rateRead + 500*rateWrite) / 1e6
	if want := float64(clientTokens)*rateWrite/1e6 - bill; !closeUSD(got.total, want) {
		t.Fatalf("total %.6f, want the bill difference %.6f", got.total, want)
	}
	if math.Abs(oldRewrite-0.12) > 0.01 || math.Abs(oldInteraction-2.99) > 0.01 || math.Abs(got.ops-3.1) > 0.02 {
		t.Fatalf("the figures of the issue changed: old rewrite %.3f, old interaction %.3f, new rewrite %.3f", oldRewrite, oldInteraction, got.ops)
	}
}

// The open question of accountant#152: a ping that DID read tokens that a later change removes. The mask is
// reported on the rescued request, so the body that the ping replayed still held its 1,201 tokens. Both the
// ping and the mask would have avoided the cold write, so neither owns it: the split stays as it was, the
// mask at the read tier and the write-to-read difference as interaction.
func TestAChangeThatRemovesWhatThePingReadKeepsTheInteraction(t *testing.T) {
	res := exactInteraction().run()
	noChecks(t, res)
	if p := findOp(t, res, "op1"); p.Saved != (TierTokens{CacheRead: 1201}) {
		t.Fatalf("mask saved %+v, want 1201 at the read tier", p.Saved)
	}
	if res.Interaction != (TierTokens{CacheWrite5m: 1201}) || res.InteractionCaused != (TierTokens{CacheRead: 1201}) {
		t.Fatalf("interaction %+v caused %+v, want 1201 write -> read", res.Interaction, res.InteractionCaused)
	}
}

// The observe-to-enforce switch: the change was in observe mode (DryRun) on the earlier request, so the
// ping replayed a body that still held the span. The enforced change that replaces it is the first to remove
// the span: the ping read it, and the split stays.
func TestAChangeEnforcedAfterObserveKeepsTheInteraction(t *testing.T) {
	sysB := []blk{b("sys", 1255)}
	client := mk(nil, sysB, []blk{b("m0", 1214), b("m1", 100)})
	fwd := mk(nil, sysB, []blk{b("m0", 13), b("m1", 100)})
	f := pingFacts()
	f.PingRead = ptr(msg(1))
	bps := bps5(sys(0), msg(1))
	observe := rewrite("op1", "mask", "mask:1", msg(0), 1214, 13)
	observe.DryRun = true
	ts := NewTrackers()
	req{at: t0.Add(20 * time.Minute), client: client, clientBPs: bps, facts: f, fwd: client, ops: []Operation{observe}, usage: Usage{CacheWrite: 2569}}.run(ts)
	res := req{at: t0.Add(28 * time.Minute), client: client, clientBPs: bps, facts: f, fwd: fwd,
		ops: []Operation{rewrite("op2", "mask", "mask:1", msg(0), 1214, 13)}, usage: Usage{CacheRead: 1255, CacheWrite: 113}}.run(ts)
	noChecks(t, res)
	if p := findOp(t, res, "op2"); p.Saved != (TierTokens{CacheRead: 1201}) {
		t.Fatalf("enforced mask saved %+v, want 1201 at the read tier", p.Saved)
	}
	if res.Interaction != (TierTokens{CacheWrite5m: 1201}) {
		t.Fatalf("interaction %+v, want 1201 write: the ping read the span", res.Interaction)
	}
}

// Two changes on one rescued request. The summary was applied before the ping and the mask is new. Each
// gets its own rule, and the total is the bill difference.
func TestOneRescuedRequestSplitsEachChangeByWhatThePingRead(t *testing.T) {
	sysB := []blk{b("sys", 1000)}
	client1 := mk(nil, sysB, []blk{b("m0", 5000), b("m1", 800)})
	fwd1 := mk(nil, sysB, []blk{b("m0", 100), b("m1", 800)})
	client := mk(nil, sysB, []blk{b("m0", 5000), b("m1", 800), b("m2", 50)})
	fwd := mk(nil, sysB, []blk{b("m0", 100), b("m1", 80), b("m2", 50)})
	f := pingFacts()
	f.PingRead = ptr(msg(1))
	bps := bps5(sys(0), msg(1))
	ts := NewTrackers()
	req{at: t0.Add(20 * time.Minute), client: client1, clientBPs: bps, facts: f, fwd: fwd1,
		ops: []Operation{rewrite("sum", "summary", "summary:1", msg(0), 5000, 100)}, usage: Usage{CacheWrite: 1900}}.run(ts)
	res := req{at: t0.Add(28 * time.Minute), client: client, clientBPs: bps5(sys(0), msg(2)), facts: f, fwd: fwd,
		ops:   []Operation{rewrite("mask", "mask", "mask:1", msg(1), 800, 80)},
		usage: Usage{CacheRead: 1100, CacheWrite: 130}}.run(ts)
	noChecks(t, res)
	if p := findOp(t, res, "active:summary:1"); p.Saved != (TierTokens{CacheWrite5m: 4900}) {
		t.Fatalf("summary saved %+v, want 4900 at the write tier", p.Saved)
	}
	// the mask is new: the ping replayed a body that held its 800 tokens, so the old split stays
	if mask := findOp(t, res, "mask"); mask.Saved != (TierTokens{CacheRead: 720}) {
		t.Fatalf("mask saved %+v, want 720 at the read tier", mask.Saved)
	}
	if res.Interaction != (TierTokens{CacheWrite5m: 720}) || res.InteractionCaused != (TierTokens{CacheRead: 720}) {
		t.Fatalf("interaction %+v caused %+v, want the mask's 720 write -> read and nothing of the summary", res.Interaction, res.InteractionCaused)
	}
	got := partsOf(res)
	bill := (1100*rateRead + 130*rateWrite) / 1e6
	if want := 6850*rateWrite/1e6 - bill; !closeUSD(got.total, want) {
		t.Fatalf("total %.6f, want the bill difference %.6f (usdParts %+v)", got.total, want, got)
	}
}

// The base case and its replay book the same total. The split moves, and nothing else does.
func TestTheSplitMovesButTheTotalDoesNot(t *testing.T) {
	reported := exactInteraction()
	replayed := exactInteraction()
	replayed.reports = true
	a, b := partsOf(reported.run()), partsOf(replayed.run())
	// reported: the body is 2569 tokens written cold; the request reads 1255 and writes 113.
	if want := 2569*rateWrite/1e6 - (1255*rateRead+113*rateWrite)/1e6; !closeUSD(a.total, want) {
		t.Fatalf("reported total %.6f, want %.6f", a.total, want)
	}
	// replayed: the request reads the 1368 that the ping kept, and writes nothing.
	if want := 2569*rateWrite/1e6 - 1368*rateRead/1e6; !closeUSD(b.total, want) {
		t.Fatalf("replayed total %.6f, want %.6f", b.total, want)
	}
	if !closeUSD(b.interaction, 0) || closeUSD(a.interaction, 0) {
		t.Fatalf("interaction: reported %.6f, replayed %.6f, want only the reported case to keep it", a.interaction, b.interaction)
	}
}

// The trace of the review: a change applied on request 1, a ping, and request 2 is rescued and reports the same
// change again under the same ChangeID. The re-report is the earlier application, so the ping never read the
// span: 1,201 at the write tier and no interaction.
func TestAReportedAgainChangeOnARescuedRequestOwnsItsSpan(t *testing.T) {
	c := exactInteraction()
	c.reports = true
	sysB := []blk{b("sys", 1255)}
	client := mk(nil, sysB, []blk{b("m0", 1214), b("m1", 100)})
	fwd := mk(nil, sysB, []blk{b("m0", 13), b("m1", 100)})
	ts := NewTrackers()
	req{at: t0.Add(20 * time.Minute), client: client, clientBPs: c.bps, facts: c.facts, fwd: fwd, ops: []Operation{c.op}, usage: Usage{CacheWrite: 1368}}.run(ts)
	again := c.op
	again.ID = "op2"
	res := req{at: t0.Add(28 * time.Minute), client: client, clientBPs: c.bps, facts: c.facts, fwd: fwd, ops: []Operation{again}, usage: Usage{CacheRead: 1368}}.run(ts)
	noChecks(t, res)
	if p := findOp(t, res, "op2"); p.Saved != (TierTokens{CacheWrite5m: 1201}) {
		t.Fatalf("re-reported mask saved %+v, want 1201 at the write tier", p.Saved)
	}
	wantNoInteraction(t, res)
}

// A re-report with other sizes is read as the earlier application too: the whole span is the change's own. Only
// the split moves, and the total is the bill difference.
func TestAReReportWithOtherSizesIsTheChangesOwnWholeSpan(t *testing.T) {
	c := exactInteraction()
	sysB := []blk{b("sys", 1255)}
	client := mk(nil, sysB, []blk{b("m0", 1214), b("m1", 100)})
	fwd1 := mk(nil, sysB, []blk{b("m0", 13), b("m1", 100)})
	fwd2 := mk(nil, sysB, []blk{b("m0", 3), b("m1", 100)})
	ts := NewTrackers()
	req{at: t0.Add(20 * time.Minute), client: client, clientBPs: c.bps, facts: c.facts, fwd: fwd1, ops: []Operation{c.op}, usage: Usage{CacheWrite: 1368}}.run(ts)
	more := rewrite("op2", "mask", "mask:1", msg(0), 1214, 3)
	res := req{at: t0.Add(28 * time.Minute), client: client, clientBPs: c.bps, facts: c.facts, fwd: fwd2, ops: []Operation{more},
		usage: Usage{CacheRead: 1255, CacheWrite: 103}}.run(ts)
	noChecks(t, res)
	if p := findOp(t, res, "op2"); p.Saved != (TierTokens{CacheWrite5m: 1211}) {
		t.Fatalf("re-reported mask saved %+v, want 1211 at the write tier", p.Saved)
	}
	wantNoInteraction(t, res)
	got := partsOf(res)
	if want := 2569*rateWrite/1e6 - (1255*rateRead+103*rateWrite)/1e6; !closeUSD(got.total, want) {
		t.Fatalf("total %.6f, want the bill difference %.6f", got.total, want)
	}
}
