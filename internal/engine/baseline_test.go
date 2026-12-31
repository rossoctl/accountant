package engine

import (
	"testing"
	"time"
)

// A thread whose client body grows by a message at each request. The first message is the one a rewrite
// shrinks (a summary): every request forwards it at its short size once the rewrite is reported. The
// tests bill one token per byte (helpers_test.go).
type growth struct {
	ts      *Trackers
	sys     int
	msgs    []int // client sizes
	fwdSize []int // forwarded size of each message, by index
	prev    int   // forwarded tokens of the previous request
	n       int
	window  int
	point   int
}

func newGrowth(window, point int) *growth {
	return &growth{ts: NewTrackers(), sys: 100, window: window, point: point}
}

func (g *growth) client() Body {
	bs := make([]blk, len(g.msgs))
	for i, n := range g.msgs {
		bs[i] = b("m"+itoa(i), n)
	}
	return mk(nil, []blk{b("sys", g.sys)}, bs)
}

func (g *growth) fwd() (Body, int) {
	bs := make([]blk, len(g.msgs))
	total := g.sys
	for i := range g.msgs {
		bs[i] = b("m"+itoa(i), g.fwdSize[i])
		total += g.fwdSize[i]
	}
	return mk(nil, []blk{b("sys", g.sys)}, bs), total
}

// next adds a message of size add (forwarded at fwdAdd) and runs the request, with ops reported on it.
func (g *growth) next(add, fwdAdd int, ops ...Operation) Result {
	g.msgs = append(g.msgs, add)
	g.fwdSize = append(g.fwdSize, fwdAdd)
	return g.run(ops...)
}

// run runs a request on the body as it is, with no new message.
func (g *growth) run(ops ...Operation) Result {
	for _, op := range ops {
		if op.At == msg(0) { // the summary: the forwarded body holds the first message at its short size
			g.fwdSize[0] = op.SizeAfter.Bytes
		}
	}
	fwd, total := g.fwd()
	last := len(g.msgs) - 1
	q := req{at: t0.Add(time.Duration(g.n) * time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(last)), facts: exact5m,
		ops: ops, fwd: fwd, window: g.window, point: g.point, usage: Usage{CacheRead: g.prev, CacheWrite: total - g.prev}}
	g.n++
	g.prev = total
	return q.run(g.ts)
}

// runBroken runs a request like run, but bills Usage as if everything below the system section broke:
// CacheRead the system size, CacheWrite the rest. run bills CacheRead as the whole previous forwarded
// total, which fails check 9/10 (bad_usage) once a rewrite drops the forwarded body below that total, as
// a big summary does (accountant#250).
func (g *growth) runBroken(ops ...Operation) Result {
	for _, op := range ops {
		if op.At == msg(0) {
			g.fwdSize[0] = op.SizeAfter.Bytes
		}
	}
	fwd, total := g.fwd()
	last := len(g.msgs) - 1
	q := req{at: t0.Add(time.Duration(g.n) * time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(last)), facts: exact5m,
		ops: ops, fwd: fwd, window: g.window, point: g.point, usage: Usage{CacheRead: g.sys, CacheWrite: total - g.sys}}
	g.n++
	g.prev = total
	return q.run(g.ts)
}

// nextBroken is runBroken's next: it adds a message first.
func (g *growth) nextBroken(add, fwdAdd int, ops ...Operation) Result {
	g.msgs = append(g.msgs, add)
	g.fwdSize = append(g.fwdSize, fwdAdd)
	return g.runBroken(ops...)
}

func summary(after int) Operation {
	return rewrite("sum", "summary", "summary:1", msg(0), 800, after)
}

func savedTokens(res Result) int {
	n := 0
	for _, p := range res.Ops {
		n += tierSum(p.Saved)
	}
	return n
}

// The summary fires at 950 of a 1000-token window and removes 780 tokens. Every later request carries it
// again. The baseline reaches the window at the third request and compacts. From then on the removed span
// is not in the baseline, so the summary saves nothing against it.
func TestTheBaselineStopsAtTheWindow(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	r1 := g.run(summary(20))
	noChecks(t, r1)
	if got := savedTokens(r1); got != 780 {
		t.Fatalf("request 1 saved %d, want 780: the baseline is 950, below the window", got)
	}
	if rec := r1.BaselineCompaction; rec == nil || rec.Point != 1000 || rec.Fired || rec.At != nil || rec.NotBooked != 0 {
		t.Fatalf("request 1 record %+v, want point 1000, not fired", rec)
	}
	r2 := g.next(50, 50) // the client body is now 1000 tokens: the baseline reaches the window
	noChecks(t, r2)
	if got := savedTokens(r2); got != 0 {
		t.Fatalf("request 2 saved %d, want 0: the baseline compacted", got)
	}
	if rec := r2.BaselineCompaction; rec == nil || !rec.Fired || rec.At == nil || *rec.At != msg(2) || rec.NotBooked != 780 {
		t.Fatalf("request 2 record %+v, want fired at messages[2], 780 not booked", rec)
	}
	r3 := g.next(50, 50) // the client body is 1050 and the baseline 270: it has not reached the window again
	noChecks(t, r3)
	if got := savedTokens(r3); got != 0 {
		t.Fatalf("request 3 saved %d, want 0", got)
	}
	if rec := r3.BaselineCompaction; rec == nil || rec.Fired || rec.At == nil || *rec.At != msg(2) || rec.NotBooked != 780 {
		t.Fatalf("request 3 record %+v, want the same cut, not fired again", rec)
	}
}

// With no window and no compaction point the baseline never compacts: each request books the summary
// again, as before (R58).
func TestWithNoPointTheBaselineNeverCompacts(t *testing.T) {
	g := newGrowth(0, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	for i, add := range []int{0, 50, 50, 900, 900} {
		var res Result
		if i == 0 {
			res = g.run(summary(20))
		} else {
			res = g.next(add, add)
		}
		noChecks(t, res)
		if got := savedTokens(res); got != 780 {
			t.Fatalf("request %d saved %d, want 780 on every request", i+1, got)
		}
		if res.BaselineCompaction != nil {
			t.Fatalf("request %d record %+v, want none", i+1, res.BaselineCompaction)
		}
	}
	if s := stateOf(g.ts, "main"); s.baselineCut != nil {
		t.Fatalf("state holds a cut %+v with no point", s.baselineCut)
	}
}

// The host's compaction point wins over the window when it is lower. Both lower the same: the lower one
// applies. A point above the window does not raise it. The client body of the second request is 980.
func TestTheLowerOfThePointAndTheWindowApplies(t *testing.T) {
	for _, c := range []struct {
		name          string
		window, point int
		fires         bool
	}{
		{"window only, not reached", 1000, 0, false},
		{"point only, reached", 0, 960, true},
		{"point below the window", 1000, 960, true},
		{"window below the point", 960, 1000, true},
		{"point above the window, window not reached", 1000, 1100, false},
		{"negative values count as none", -5, -5, false},
	} {
		g := newGrowth(c.window, c.point)
		g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
		g.run(summary(20))
		res := g.next(30, 30)
		noChecks(t, res)
		want := 780
		if c.fires {
			want = 0
		}
		if got := savedTokens(res); got != want {
			t.Errorf("%s: saved %d, want %d", c.name, got, want)
		}
		if fired := res.BaselineCompaction != nil && res.BaselineCompaction.Fired; fired != c.fires {
			t.Errorf("%s: fired %v, want %v", c.name, fired, c.fires)
		}
	}
}

// The compaction cuts the messages only. A change in the system section keeps its saving.
func TestTheCompactionLeavesTheSystemSection(t *testing.T) {
	g := newGrowth(1000, 0)
	g.sys = 100
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	trim := rewrite("trim", "trim", "trim:1", sys(0), 100, 60)
	// the forwarded system holds the shorter text: build the request by hand
	client := mk(nil, []blk{b("sys", 100)}, []blk{b("m0", 800), b("m1", 50)})
	fwd := mk(nil, []blk{b("sys", 60)}, []blk{b("m0", 800), b("m1", 50)})
	req{at: t0, client: client, clientBPs: bps5(sys(0), msg(1)), facts: exact5m, ops: []Operation{trim}, fwd: fwd,
		window: 1000, usage: Usage{CacheWrite: 910}}.run(g.ts)
	client2 := mk(nil, []blk{b("sys", 100)}, []blk{b("m0", 800), b("m1", 50), b("m2", 50)})
	fwd2 := mk(nil, []blk{b("sys", 60)}, []blk{b("m0", 800), b("m1", 50), b("m2", 50)})
	res := req{at: t0.Add(time.Minute), client: client2, clientBPs: bps5(sys(0), msg(2)), facts: exact5m, fwd: fwd2,
		window: 1000, usage: Usage{CacheRead: 910, CacheWrite: 50}}.run(g.ts)
	noChecks(t, res)
	if rec := res.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("setup: record %+v, want the baseline compacted at 1000", rec)
	}
	if got := savedTokens(res); got != 40 {
		t.Fatalf("saved %d, want 40: a system change is not in the summarized messages", got)
	}
}

// A span that starts after the cut saves as before. The summary of the old messages is gone from the
// baseline, but a later change on a new message is not.
func TestAChangeAfterTheCutKeepsItsSaving(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50) // compacts here, at messages[2]
	// a tool result of 200 tokens that an operator shortens to 20, on the next new message
	mask := rewrite("mask", "mask", "mask:1", msg(3), 200, 20)
	res := g.next(200, 20, mask)
	noChecks(t, res)
	if p := findOp(t, res, "mask"); tierSum(p.Saved) != 180 {
		t.Fatalf("mask saved %+v, want 180 after the cut", p.Saved)
	}
	if p := findOp(t, res, "active:summary:1"); tierSum(p.Saved) != 0 {
		t.Fatalf("summary saved %+v, want 0", p.Saved)
	}
}

// The request on which the baseline reaches the point is compacted whole: a change that it reports on that
// request saves nothing, also when it is on the newest message. A rule that lowers a saving, never raises
// one.
func TestTheRequestThatReachesThePointBooksNothingAgainstTheBaseline(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	mask := rewrite("mask", "mask", "mask:1", msg(2), 50, 10)
	res := g.next(50, 10, mask)
	noChecks(t, res)
	if got := savedTokens(res); got != 0 {
		t.Fatalf("saved %d, want 0 on the request that compacts the baseline", got)
	}
}

// The baseline compacts again when it has grown to the point again. The baseline is the client body less
// the span the summary removed, so it grows by the same messages as the client body.
func TestTheBaselineCompactsAgainAtThePointAgain(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	first := g.next(50, 50)
	if first.BaselineCompaction == nil || first.BaselineCompaction.At == nil || *first.BaselineCompaction.At != msg(2) {
		t.Fatalf("setup: first cut %+v", first.BaselineCompaction)
	}
	// 1050 - 780 = 270; one message of 800 takes the baseline to 1070
	res := g.next(800, 800)
	noChecks(t, res)
	rec := res.BaselineCompaction
	if rec == nil || !rec.Fired || rec.At == nil || *rec.At != msg(3) {
		t.Fatalf("record %+v, want a new cut at messages[3]", rec)
	}
}

// A client body that no longer starts with the summarized messages (a real client compaction) drops the
// cut: the new body is the baseline.
func TestAClientCompactionDropsTheCut(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50) // cut at messages[2]
	// the client compacted: every message is new. The body holds four, so the old cut is still in range.
	g.msgs, g.fwdSize = []int{200, 50, 50, 50}, []int{200, 50, 50, 50}
	client := mk(nil, []blk{b("sys", 100)}, []blk{b("n0", 200), b("n1", 50), b("n2", 50), b("n3", 50)})
	fwd := mk(nil, []blk{b("sys", 100)}, []blk{b("n0", 20), b("n1", 50), b("n2", 50), b("n3", 50)})
	op := rewrite("sum2", "summary", "summary:2", msg(0), 200, 20)
	res := req{at: t0.Add(10 * time.Minute), client: client, clientBPs: bps5(sys(0), msg(3)), facts: exact5m, ops: []Operation{op},
		fwd: fwd, window: 1000, usage: Usage{CacheWrite: 270}}.run(g.ts)
	noChecks(t, res)
	if got := savedTokens(res); got != 180 {
		t.Fatalf("saved %d, want 180: the new client body has no cut", got)
	}
	if rec := res.BaselineCompaction; rec == nil || rec.Fired || rec.At != nil {
		t.Fatalf("record %+v, want no cut", rec)
	}
	if s := stateOf(g.ts, "main"); s.baselineCut != nil {
		t.Fatalf("state still holds the cut %+v", s.baselineCut)
	}
}

// A request that sets no point after the baseline compacted has no cut: the host stopped asking for it.
func TestARequestWithNoPointDropsTheCut(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50)
	g.window = 0
	res := g.next(50, 50)
	if got := savedTokens(res); got != 780 {
		t.Fatalf("saved %d, want 780 when the host gives no point", got)
	}
	if res.BaselineCompaction != nil || stateOf(g.ts, "main").baselineCut != nil {
		t.Fatalf("record %+v and state %+v, want none", res.BaselineCompaction, stateOf(g.ts, "main").baselineCut)
	}
}

// The cut survives a Snapshot and a Restore.
func TestTheCutSurvivesARestart(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50)
	data, err := g.ts.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	g.ts = NewTrackers()
	if err := g.ts.Restore(data); err != nil {
		t.Fatal(err)
	}
	res := g.next(50, 50)
	noChecks(t, res)
	if got := savedTokens(res); got != 0 {
		t.Fatalf("saved %d after a restore, want 0", got)
	}
	if rec := res.BaselineCompaction; rec == nil || rec.At == nil || *rec.At != msg(2) {
		t.Fatalf("record %+v, want the stored cut", rec)
	}
}

// Preview stores nothing, so it does not store a cut.
func TestPreviewStoresNoCut(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.msgs, g.fwdSize = append(g.msgs, 50), append(g.fwdSize, 50)
	fwd, total := g.fwd()
	r := req{at: t0.Add(time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(2)), facts: exact5m, fwd: fwd,
		window: 1000, usage: Usage{CacheRead: g.prev, CacheWrite: total - g.prev}}.begin(g.ts)
	res := r.Preview(Usage{CacheRead: g.prev, CacheWrite: total - g.prev})
	if res.BaselineCompaction == nil || !res.BaselineCompaction.Fired {
		t.Fatalf("setup: record %+v", res.BaselineCompaction)
	}
	if s := stateOf(g.ts, "main"); s.baselineCut != nil {
		t.Fatalf("Preview stored a cut %+v", s.baselineCut)
	}
}

// The case of accountant#151 at its size. Opus, a 1,000,000-token window. A summary at 900,000 removes
// 819,800 tokens. The body grows by 50,000 at each request. The baseline reaches the window at the third
// later request, and the summary stops saving.
func TestTheIssueExampleAtAMillionTokens(t *testing.T) {
	g := newGrowth(1_000_000, 0)
	g.sys = 10_000
	g.msgs, g.fwdSize = []int{820_000, 70_000}, []int{820_000, 70_000}
	res := g.run(rewrite("sum", "summary", "summary:1", msg(0), 820_000, 200))
	noChecks(t, res)
	if got := savedTokens(res); got != 819_800 || res.Ops[0].Saved.CacheWrite5m != 819_800 {
		t.Fatalf("summary request saved %+v, want 819,800 at the cold write tier", res.Ops[0].Saved)
	}
	res = g.next(50_000, 50_000) // 950,000
	noChecks(t, res)
	if p := res.Ops[0]; p.Saved != (TierTokens{CacheRead: 819_800}) {
		t.Fatalf("later request saved %+v, want 819,800 at the read tier: the baseline is 950,000", p.Saved)
	}
	for i := range 3 { // 1,000,000, 1,050,000, 1,100,000
		res = g.next(50_000, 50_000)
		noChecks(t, res)
		if got := savedTokens(res); got != 0 {
			t.Fatalf("request %d after the cut saved %d, want 0", i+1, got)
		}
		if res.BaselineCompaction == nil || res.BaselineCompaction.Fired != (i == 0) {
			t.Fatalf("request %d record %+v", i+1, res.BaselineCompaction)
		}
	}
}

// A rescued request. The summary removes a span of the old messages, a ping kept the system and the old
// messages warm, and the baseline has reached the window. No operator and no interaction owns a saving
// then (the setup is the one of interaction_test.go, with a window of 2000).
func TestARescuedRequestAfterTheCutHasNoInteraction(t *testing.T) {
	run := func(window int) Result {
		sysB := []blk{b("sys", 1255)}
		client := mk(nil, sysB, []blk{b("m0", 1214), b("m1", 100)})
		fwd := mk(nil, sysB, []blk{b("m0", 13), b("m1", 100)})
		f := pingFacts()
		f.PingRead = ptr(msg(1))
		bps := bps5(sys(0), msg(1))
		ts := NewTrackers()
		req{at: t0.Add(20 * time.Minute), client: client, clientBPs: bps, facts: f, window: window, usage: Usage{CacheWrite: 2569}}.run(ts)
		return req{at: t0.Add(28 * time.Minute), client: client, clientBPs: bps, facts: f, fwd: fwd, window: window,
			ops: []Operation{rewrite("op1", "mask", "mask:1", msg(0), 1214, 13)}, usage: Usage{CacheRead: 1255, CacheWrite: 113}}.run(ts)
	}
	if res := run(0); res.Interaction != (TierTokens{CacheWrite5m: 1201}) {
		t.Fatalf("setup: interaction %+v with no window, want 1201", res.Interaction)
	}
	res := run(2000)
	noChecks(t, res)
	if res.Interaction != (TierTokens{}) || res.InteractionCaused != (TierTokens{}) {
		t.Fatalf("interaction %+v caused %+v, want none: the baseline compacted", res.Interaction, res.InteractionCaused)
	}
	if p := findOp(t, res, "op1"); tierSum(p.Saved) != 0 {
		t.Fatalf("mask saved %+v, want 0", p.Saved)
	}
	if e := effect(t, res, EffectRescue); e.Saved != (TierTokens{CacheWrite5m: 1255}) {
		t.Fatalf("rescue %+v, want it unchanged at 1255", e.Saved)
	}
}

// A dry-run change in the summarized part books no saving either, and it does not move the check.
func TestADryRunSpanInTheCutBooksNothing(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	dry := summary(20)
	dry.DryRun = true
	g.fwdSize[0] = 800
	fwd, total := g.fwd()
	res := req{at: t0, client: g.client(), clientBPs: bps5(sys(0), msg(1)), facts: exact5m, ops: []Operation{dry}, fwd: fwd,
		window: 1000, usage: Usage{CacheWrite: total}}.run(g.ts)
	noChecks(t, res)
	if got := savedTokens(res); got != 780 {
		t.Fatalf("setup: dry-run saved %d, want 780 below the window", got)
	}
	g.msgs, g.fwdSize = append(g.msgs, 50), append(g.fwdSize, 50)
	fwd, total = g.fwd()
	res = req{at: t0.Add(time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(2)), facts: exact5m, fwd: fwd,
		window: 1000, usage: Usage{CacheRead: 950, CacheWrite: total - 950}}.run(g.ts)
	noChecks(t, res)
	if got := savedTokens(res); got != 0 {
		t.Fatalf("dry-run saved %d after the cut, want 0", got)
	}
}

// A request with no usage is not priced, so it makes no cut. It keeps the one that is stored.
func TestARequestWithNoUsageMakesNoCutAndKeepsTheStoredOne(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.msgs, g.fwdSize = append(g.msgs, 50), append(g.fwdSize, 50)
	fwd, _ := g.fwd()
	noUsage := req{at: t0.Add(time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(2)), facts: exact5m, fwd: fwd, window: 1000}
	noUsage.run(g.ts)
	if s := stateOf(g.ts, "main"); s.baselineCut != nil {
		t.Fatalf("a request with no usage made a cut %+v", s.baselineCut)
	}
	res := g.run() // priced: the client body is 1000
	if rec := res.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("record %+v, want the cut on the first priced request", rec)
	}
	g.msgs, g.fwdSize = append(g.msgs, 50), append(g.fwdSize, 50)
	fwd, _ = g.fwd()
	res = req{at: t0.Add(5 * time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(3)), facts: exact5m, fwd: fwd, window: 1000}.run(g.ts)
	if s := stateOf(g.ts, "main"); s.baselineCut == nil {
		t.Fatalf("a request with no usage dropped the stored cut")
	}
	// the record is set on a request that is not priced: the stored cut, nothing fired, nothing left out
	if rec := res.BaselineCompaction; rec == nil || rec.Point != 1000 || rec.Fired || rec.At == nil || *rec.At != msg(2) || rec.NotBooked != 0 {
		t.Fatalf("record %+v on a request with no usage, want point 1000, the stored cut, not fired, 0 not booked", rec)
	}
}

// A model that the library lists has a default window: a host that passes nothing gets the cap. A host
// value replaces it, and a model that is not listed keeps the old behavior.
func TestTheDefaultWindowOfAModelApplies(t *testing.T) {
	run := func(model string, window, point int) (Result, *Trackers) {
		ts := NewTrackers()
		step := func(n int, msgs []blk, fwd []blk, usage Usage, ops ...Operation) Result {
			r := ts.BeginRequest(RequestMeta{RequestID: "r", Session: "s1", Model: model, At: t0.Add(time.Duration(n) * time.Minute), Window: window, CompactionPoint: point},
				mk(nil, []blk{b("sys", 100)}, msgs), bps5(sys(0), msg(len(msgs)-1)))
			for _, o := range ops {
				r.Add(o)
			}
			r.EndRequest(Thread{ID: "main"}, mk(nil, []blk{b("sys", 100)}, fwd), bps5(sys(0), msg(len(fwd)-1)), exact5m)
			return r.Compute(usage)
		}
		// 800k + 50k + 100: below a 1M window; the second request adds 200k and reaches it
		step(0, []blk{b("m0", 800_000), b("m1", 50_000)}, []blk{b("m0", 20), b("m1", 50_000)}, Usage{CacheWrite: 50_120}, summaryOf(800_000, 20))
		res := step(1, []blk{b("m0", 800_000), b("m1", 50_000), b("m2", 200_000)}, []blk{b("m0", 20), b("m1", 50_000), b("m2", 200_000)},
			Usage{CacheRead: 50_120, CacheWrite: 200_000})
		return res, ts
	}
	for _, c := range []struct {
		name          string
		model         string
		window, point int
		saved         int
	}{
		{"listed, default 1M reached", "claude-opus-5-5", 0, 0, 0},
		{"vendor and date spelling", "us.anthropic.claude-opus-5-5-20251101-v1:0", 0, 0, 0},
		{"gateway prefix and 1m mark", "aws/claude-opus-5-5[1m]", 0, 0, 0},
		{"host window replaces the default", "claude-opus-5-5", 2_000_000, 0, 799_980},
		{"host point replaces the default", "claude-opus-5-5", 0, 2_000_000, 799_980},
		{"unlisted model, no cap", "claude-future-9", 0, 0, 799_980},
		{"no model, no cap", "", 0, 0, 799_980},
		{"200k model", "claude-sonnet-4-5", 0, 0, 0},
	} {
		res, _ := run(c.model, c.window, c.point)
		if got := savedTokens(res); got != c.saved {
			t.Errorf("%s: saved %d, want %d", c.name, got, c.saved)
		}
	}
}

func summaryOf(before, after int) Operation {
	return rewrite("sum", "summary", "summary:1", msg(0), before, after)
}

func TestModelKeyOf(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-5":                      "claude-opus-5-5",
		"Claude-Opus-5-5[1m]":                  "claude-opus-5-5",
		"anthropic/claude-sonnet-5-5":          "claude-sonnet-5-5",
		"us.anthropic.claude-haiku-5-5-v1:0":   "claude-haiku-5-5",
		"claude-sonnet-4-5-20250929":           "claude-sonnet-4-5",
		"aws/anthropic.claude-sonnet-4-5-v2:0": "claude-sonnet-4-5",
	} {
		if got := ModelKeyOf(in); got != want {
			t.Errorf("ModelKeyOf(%q) = %q, want %q", in, got, want)
		}
	}
	if (RequestMeta{Model: "gpt-5"}).defaultWindow() != 0 || (RequestMeta{Model: "claude-opus-5-5", ModelKey: "claude-future"}).defaultWindow() != 0 {
		t.Error("an unlisted model, or a ModelKey that is unlisted, must have no default")
	}
}

// The listed windows, and the choice for a model with two: the smaller one.
func TestTheListedDefaultWindows(t *testing.T) {
	for model, want := range map[string]int{
		"claude-opus-5": 1_000_000, "claude-sonnet-5": 1_000_000, "claude-opus-5-5": 1_000_000, "claude-sonnet-5-5": 1_000_000, "claude-haiku-5-5": 1_000_000,
		"claude-opus-4-5": 200_000, "claude-sonnet-4-5": 200_000, "claude-haiku-4-5": 200_000,
		"us.anthropic.claude-sonnet-5-5-v1:0": 1_000_000,
	} {
		if got := (RequestMeta{Model: model}).compactionPoint(); got != want {
			t.Errorf("%s: point %d, want %d", model, got, want)
		}
	}
	if got := (RequestMeta{Model: "claude-opus-5-5", Window: 500_000}).compactionPoint(); got != 500_000 {
		t.Errorf("host window: point %d, want 500000", got)
	}
}

// A request that is older than the stored one (R53) must not erase the stored cut. Without the guard, its
// client body, which does not hold the cut, would clear it, and the next request would book the summary again.
func TestAnOlderRequestKeepsTheNewerCut(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50) // request 2 fires the cut at messages[2]
	if s := stateOf(g.ts, "main"); s.baselineCut == nil {
		t.Fatalf("setup: no cut")
	}
	// request B started before request 2 and has a shorter body: it does not hold the cut
	short := mk(nil, []blk{b("sys", 100)}, []blk{b("m0", 800), b("m1", 50)})
	fwd := mk(nil, []blk{b("sys", 100)}, []blk{b("m0", 20), b("m1", 50)})
	req{at: t0.Add(30 * time.Second), client: short, clientBPs: bps5(sys(0), msg(1)), facts: exact5m, fwd: fwd, window: 1000,
		usage: Usage{CacheWrite: 170}}.run(g.ts)
	if s := stateOf(g.ts, "main"); s.baselineCut == nil {
		t.Fatalf("an older request erased the newer cut")
	}
	res := g.next(50, 50) // request 3
	if got := savedTokens(res); got != 0 {
		t.Fatalf("request 3 saved %d, want 0: the cut must hold", got)
	}
}

// A span in the summarized part that added tokens makes the baseline larger, so the next cut fires sooner. The
// client body is 1600 and the summary took out 780, but a restore of 200 tokens in the same part leaves the
// baseline at 1020, above the point.
func TestAGrownSpanInTheCutGrowsTheBaseline(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50)
	g.fwdSize[1] = 250
	res := g.next(600, 600, rewrite("restore", "restore", "restore:1", msg(1), 50, 250))
	if rec := res.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("record %+v, want the baseline at 1020 to fire", rec)
	}
}

// bigSummary rewrites msg(0) from 16000 to 400 bytes: a real operator compaction big enough to break the
// cache below it (row 1, §5.2), and big enough that the baseline (window 20000) reaches the point when it
// runs, or has already reached it (accountant#250).
func bigSummary(id string) Operation {
	return rewrite(id, "summary", id+":1", msg(0), 16000, 400)
}

// R58: a break whose rewrite span starts in the baseline cut is also a break the baseline's own
// compaction would have caused, so it is charged InBaseline, once for each cut (accountant#250).

// The cut fires on the same request that reports the break: the request that reaches the point already
// books nothing for any op on it (the pre-existing rule), and now the break it reports is InBaseline too.
func TestACutFiredOnTheSameRequestMarksItsBreakInBaseline(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 3000}, []int{16000, 3000}
	noChecks(t, g.run())
	res := g.nextBroken(1000, 1000, bigSummary("sum"))
	noChecks(t, res)
	if rec := res.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("setup: record %+v, want fired", rec)
	}
	if got := savedTokens(res); got != 0 {
		t.Fatalf("saved %d, want 0: the request that fires the cut books nothing (pre-existing rule)", got)
	}
	if e := effect(t, res, EffectBreak); !e.InBaseline {
		t.Fatalf("break %+v, want InBaseline: its rewrite span starts in the cut it fires", e)
	}
	if s := stateOf(g.ts, "main"); s.baselineCut == nil || !s.baselineCut.BreakUsed {
		t.Fatalf("state %+v, want the cut's break marked used", s.baselineCut)
	}
}

// The cut was stored two requests earlier, moving with the body each time because no rewrite span was
// ever in it to drop (the bounded known limit: TestASmallSummaryGetsOnlyOneFreeBreakAcrossContinuousRefires
// covers the bound itself). The summary that finally breaks the cache has a span that starts in that cut:
// its break is InBaseline too, and this time the drop it brings stops the cut from moving again.
func TestASummaryInsideAnOlderCutMarksItsBreakInBaseline(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	r0 := g.run()
	noChecks(t, r0)
	if rec := r0.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("setup: record %+v, want fired at request 0", rec)
	}
	// No span has ever been in the cut, so it has nothing to drop: the cut simply extends to the new
	// last message at r1 too, with no break (no op is reported on it).
	r1 := g.next(500, 500)
	noChecks(t, r1)
	if rec := r1.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("setup: record %+v, want fired again (no drop)", rec)
	}
	res := g.nextBroken(500, 500, bigSummary("sum"))
	noChecks(t, res)
	if rec := res.BaselineCompaction; rec == nil || rec.Fired {
		t.Fatalf("record %+v, want the stored cut, not fired again", rec)
	}
	if e := effect(t, res, EffectBreak); !e.InBaseline {
		t.Fatalf("break %+v, want InBaseline: the summary's span starts in the cut stored two requests ago", e)
	}
}

// A second break in the same cut still counts: the cut gives one InBaseline break, not one for each
// rewrite that starts in it.
func TestASecondBreakInTheSameCutCounts(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	noChecks(t, g.run())
	noChecks(t, g.next(500, 500))
	res1 := g.nextBroken(500, 500, bigSummary("sum"))
	noChecks(t, res1)
	if e := effect(t, res1, EffectBreak); !e.InBaseline {
		t.Fatalf("setup: break %+v, want InBaseline", e)
	}
	if s := stateOf(g.ts, "main"); s.baselineCut == nil || !s.baselineCut.BreakUsed {
		t.Fatalf("setup: state %+v, want the cut's break marked used", s.baselineCut)
	}
	// msg(1) also starts in the same cut, and another rewrite now breaks the cache there too.
	g.fwdSize[1] = 200
	res2 := g.nextBroken(500, 500, rewrite("sum2", "summary", "sum2:1", msg(1), 4000, 200))
	noChecks(t, res2)
	if rec := res2.BaselineCompaction; rec == nil || rec.Fired {
		t.Fatalf("record %+v, want the stored cut, not fired again", rec)
	}
	if e := effect(t, res2, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: the cut already used its one free break", e)
	}
	if s := stateOf(g.ts, "main"); s.baselineCut == nil || !s.baselineCut.BreakUsed {
		t.Fatalf("state %+v, want the cut still marked used", s.baselineCut)
	}
}

// The bounded known limit (design §6.9 "A known limit, bounded"): a small summary whose drop is not
// enough to stop the baseline from staying above the point makes the cut fire again on every later
// request, with no gap where it only held. That is a continuous firing chain, so it is still one
// compaction episode: a second break in it counts, the same as when the cut merely holds (compare
// TestASecondBreakInTheSameCutCounts).
func TestASmallSummaryGetsOnlyOneFreeBreakAcrossContinuousRefires(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	noChecks(t, g.run()) // fires at request 0, no break possible (no PrevPrint)
	res1 := g.nextBroken(500, 500, rewrite("s1", "summary", "s1:1", msg(0), 16000, 15800))
	noChecks(t, res1)
	if rec := res1.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("setup: record %+v, want fired again (the drop of 200 is not enough to stop it)", rec)
	}
	if e := effect(t, res1, EffectBreak); !e.InBaseline {
		t.Fatalf("setup: break %+v, want InBaseline: the chain never held without firing", e)
	}
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || !bc.BreakUsed || !bc.Fired {
		t.Fatalf("setup: state %+v, want BreakUsed and Fired both true", bc)
	}
	g.fwdSize[1] = 3800
	res2 := g.nextBroken(500, 500, rewrite("s2", "summary", "s2:1", msg(1), 4000, 3800))
	noChecks(t, res2)
	if rec := res2.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("record %+v, want fired again too: still the same continuous chain", rec)
	}
	if e := effect(t, res2, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: the chain already used its one free break", e)
	}
}

// Once the baseline grows past the point again, it makes a new cut, and that cut's first break is
// InBaseline again.
func TestANewCutGetsItsOwnFreeBreak(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	noChecks(t, g.run())
	noChecks(t, g.next(500, 500))
	res1 := g.nextBroken(500, 500, bigSummary("sum"))
	noChecks(t, res1)
	cut1 := stateOf(g.ts, "main").baselineCut
	if cut1 == nil || !cut1.BreakUsed {
		t.Fatalf("setup: state %+v, want the first cut's break marked used", cut1)
	}
	// The baseline (the client body less what the cut already dropped) is at 5500. It needs 14,500 more
	// tokens to reach the point again; 15,000 more on one message is enough.
	noChecks(t, g.next(15000, 15000))
	cut2 := stateOf(g.ts, "main").baselineCut
	if cut2 == nil || cut2.At == cut1.At || cut2.BreakUsed {
		t.Fatalf("state %+v, want a new, unused cut past cut1 %+v", cut2, cut1)
	}
	// A rewrite on msg(1), which starts in the new cut, now breaks the cache. Its break is InBaseline
	// again: the new cut has not used its own break yet.
	g.fwdSize[1] = 200
	res2 := g.nextBroken(500, 500, rewrite("sum2", "summary", "sum2:1", msg(1), 4000, 200))
	noChecks(t, res2)
	if e := effect(t, res2, EffectBreak); !e.InBaseline {
		t.Fatalf("break %+v, want InBaseline: the new cut's break is unused", e)
	}
}

// With no compaction point there is no baseline cut at all: a big summary still books its full saving,
// and its break still counts, as before R58 ever applied.
func TestWithNoPointABigSummaryBreakStillCounts(t *testing.T) {
	g := newGrowth(0, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	noChecks(t, g.run())
	res := g.nextBroken(500, 500, bigSummary("sum"))
	noChecks(t, res)
	if res.BaselineCompaction != nil {
		t.Fatalf("record %+v, want none: no point", res.BaselineCompaction)
	}
	if got := savedTokens(res); got != 15600 {
		t.Fatalf("saved %d, want 15600: 16000 - 400, with no baseline to book it against", got)
	}
	if e := effect(t, res, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: there is no cut", e)
	}
}

// BreakUsed survives a Snapshot and a Restore: the free break a cut already gave does not come back
// after a restart.
func TestBreakUsedSurvivesARestart(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	noChecks(t, g.run())
	noChecks(t, g.next(500, 500))
	res1 := g.nextBroken(500, 500, bigSummary("sum"))
	noChecks(t, res1)
	if e := effect(t, res1, EffectBreak); !e.InBaseline {
		t.Fatalf("setup: break %+v, want InBaseline", e)
	}
	data, err := g.ts.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	g.ts = NewTrackers()
	if err := g.ts.Restore(data); err != nil {
		t.Fatal(err)
	}
	if s := stateOf(g.ts, "main"); s.baselineCut == nil || !s.baselineCut.BreakUsed {
		t.Fatalf("state %+v after a restore, want the cut's break still marked used", s.baselineCut)
	}
	g.fwdSize[1] = 200
	res2 := g.nextBroken(500, 500, rewrite("sum2", "summary", "sum2:1", msg(1), 4000, 200))
	noChecks(t, res2)
	if e := effect(t, res2, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v after a restore, want InBaseline false: the cut's break was already used", e)
	}
}

// A cut that never fired again after it was first made, and never gave a break, must round-trip through
// Snapshot and Restore as false, not true: an absent field is the only case that restores true.
func TestAnUnusedUnfiredCutSurvivesARestart(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50) // fires: the cut covers messages[0] and messages[1]
	g.next(50, 50) // holds, below the point again: not fired
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || bc.BreakUsed || bc.Fired {
		t.Fatalf("setup: state %+v, want BreakUsed and Fired both false", bc)
	}
	data, err := g.ts.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	g.ts = NewTrackers()
	if err := g.ts.Restore(data); err != nil {
		t.Fatal(err)
	}
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || bc.BreakUsed || bc.Fired {
		t.Fatalf("state %+v after a restore, want BreakUsed and Fired still both false", bc)
	}
}

// A client edit that keeps the same number of positions can make the new last position collide with the
// stored cut's flat index, even though the client body no longer holds that cut (a different hash at that
// index). The new cut must still start unused: holding by index alone is not enough (accountant#264 review).
func TestAClientEditAtTheSameIndexGetsAFreshCut(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 3000}, []int{16000, 3000}
	noChecks(t, g.run())
	setup := g.nextBroken(1000, 1000, bigSummary("sum"))
	noChecks(t, setup)
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || !bc.BreakUsed || !bc.Fired {
		t.Fatalf("setup: state %+v, want BreakUsed and Fired both true", bc)
	}
	// msg(2)'s client content is edited in place (same byte count, a different id so a different hash):
	// the stored cut's hash no longer holds, but the new last position is still the same flat index.
	client := mk(nil, []blk{b("sys", 100)}, []blk{b("m0", 16000), b("m1", 3000), b("m2-edited", 1000)})
	fwd := mk(nil, []blk{b("sys", 100)}, []blk{b("m0", 400), b("m1", 200), b("m2", 1000)})
	op := rewrite("sum2", "summary", "sum2:1", msg(1), 3000, 200)
	res := req{at: t0.Add(2 * time.Minute), client: client, clientBPs: bps5(sys(0), msg(2)), facts: exact5m,
		ops: []Operation{op}, fwd: fwd, window: 20000, usage: Usage{CacheRead: 100, CacheWrite: 1600}}.run(g.ts)
	noChecks(t, res)
	if rec := res.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("record %+v, want a fresh cut to fire", rec)
	}
	if e := effect(t, res, EffectBreak); !e.InBaseline {
		t.Fatalf("break %+v, want InBaseline: a fresh cut, even at the same flat index as the old one, starts unused", e)
	}
}

// A real client compaction (row 2, §5.2) is unaffected by R58's cut break: it was already InBaseline,
// for its own reason (a client edit the baseline would have had too), with no cut involved at all.
func TestARealClientCompactionBreakIsStillInBaseline(t *testing.T) {
	g := newGrowth(1000, 0)
	g.msgs, g.fwdSize = []int{800, 50}, []int{800, 50}
	g.run(summary(20))
	g.next(50, 50) // compacts here, at messages[2]
	// the real client compacted: a new, shorter body. The cut is dropped (TestAClientCompactionDropsTheCut).
	client := mk(nil, []blk{b("sys", 100)}, []blk{b("n0", 200), b("n1", 50), b("n2", 50), b("n3", 50)})
	fwd := mk(nil, []blk{b("sys", 100)}, []blk{b("n0", 20), b("n1", 50), b("n2", 50), b("n3", 50)})
	op := rewrite("sum2", "summary", "summary:2", msg(0), 200, 20)
	res := req{at: t0.Add(10 * time.Minute), client: client, clientBPs: bps5(sys(0), msg(3)), facts: exact5m, ops: []Operation{op},
		fwd: fwd, window: 1000, usage: Usage{CacheWrite: 270}}.run(g.ts)
	noChecks(t, res)
	if e := effect(t, res, EffectBreak); !e.InBaseline {
		t.Fatalf("break %+v, want InBaseline: row 2, a real client compaction", e)
	}
}

// itemInCut must test the span that covers the break's own position, not any span of the same change. A
// change with a span in tools and a span in messages, whose break sits at the tools span (tools is never
// cut), must not be marked InBaseline just because its other span, in messages, happens to start in the
// cut (accountant#264 review).
func TestItemInCutTestsTheSpanAtTheBreakNotAnySpan(t *testing.T) {
	tools := []blk{b("t0", 2000)}
	sysB := []blk{b("sys", 100)}
	msgsB := []blk{b("m0", 16000), b("m1", 4000)}
	client := mk(tools, sysB, msgsB)
	ts := NewTrackers()
	setup := req{at: t0, client: client, clientBPs: bps5(sys(0), msg(1)), facts: exact5m, fwd: client,
		window: 20000, usage: Usage{CacheWrite: 22100}}.run(ts)
	if rec := setup.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("setup: record %+v, want fired", rec)
	}
	// op1 shrinks t0 (tools) and also carries a no-op span on msg(0) (messages, same size before and
	// after): msg(0) starts in the cut, but the break this request is at t0, in tools.
	op := Operation{ID: "op1", Kind: KindRewrite, Operator: "multi", ChangeID: "multi:1", At: tool(0),
		Spans: []Span{
			{Section: SectionTools, From: 0, To: 0, SizeBefore: Size{Bytes: 2000}, SizeAfter: Size{Bytes: 100}},
			{Section: SectionMessages, From: 0, To: 0, SizeBefore: Size{Bytes: 16000}, SizeAfter: Size{Bytes: 16000}},
		},
		SizeBefore: Size{Bytes: 18000}, SizeAfter: Size{Bytes: 16100}}
	fwd := mk([]blk{b("t0", 100)}, sysB, msgsB)
	res := req{at: t0.Add(time.Minute), client: client, clientBPs: bps5(sys(0), msg(1)), facts: exact5m,
		ops: []Operation{op}, fwd: fwd, window: 20000, usage: Usage{CacheWrite: 20200}}.run(ts)
	noChecks(t, res)
	if e := effect(t, res, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: the break is at the tools span, never cut", e)
	}
}

// A negative case: a cut is stored, and a rewrite whose span starts after the cut breaks the cache. Its
// break counts (InBaseline false): R58 only reaches a break whose span starts at or before the cut.
func TestABreakAfterTheCutStillCounts(t *testing.T) {
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 4000}, []int{16000, 4000}
	noChecks(t, g.run()) // fires: the cut covers msg(0) and msg(1)
	// msg(2) is added here, with its own drop big enough to hold the cut where it is (not fire again),
	// so msg(2) itself stays after the cut.
	setup := g.nextBroken(500, 500, bigSummary("sum"))
	noChecks(t, setup)
	if rec := setup.BaselineCompaction; rec == nil || rec.Fired {
		t.Fatalf("setup: record %+v, want the cut held, not fired: msg(2) must stay after it", rec)
	}
	noChecks(t, g.next(500, 500)) // msg(2) is now cached normally, like any other message after the cut
	// A later rewrite shrinks msg(2), already cached: a real break, but msg(2) starts after the cut.
	g.fwdSize[2] = 50
	res := g.runBroken(rewrite("mask", "mask", "mask:1", msg(2), 500, 50))
	noChecks(t, res)
	if e := effect(t, res, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: msg(2) starts after the cut", e)
	}
}

// unpricedChainSetup fires and charges a break (the cut covers msg(0) and msg(1)), runs gap (a request
// that skips pricing), then a plain priced "recovery" request that grows enough to fire again on its
// own. It returns the growth and the recovery result.
//
// A request that skips pricing never runs the fire test, so phaseAndBoundary also starts its own next
// request from an unknown cache phase (nextState's skipsPricing branch resets Cache to CacheState{}):
// cacheEffects hits row 6 on that next request and adds no break at all, whatever gap did to the cut.
// The recovery request is that next request: it is priced normally, so it re-measures the baseline for
// its own Fired, but its BreakUsed still reads gap's stored cut through cutAlreadyUsed - carrying the
// corruption forward even though the recovery request classifies no break of its own. Only the request
// after the recovery one (built by the caller) can classify a break again, and that is where a bad gap
// shows up.
func unpricedChainSetup(t *testing.T, gap func(g *growth, fwd Body)) (*growth, Result) {
	t.Helper()
	g := newGrowth(20000, 0)
	g.msgs, g.fwdSize = []int{16000, 3000}, []int{16000, 3000}
	noChecks(t, g.run())
	setup := g.nextBroken(1000, 1000, bigSummary("sum"))
	noChecks(t, setup)
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || !bc.BreakUsed || !bc.Fired {
		t.Fatalf("setup: state %+v, want BreakUsed and Fired both true", bc)
	}
	fwd, _ := g.fwd()
	gap(g, fwd)
	g.n++
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || !bc.BreakUsed || !bc.Fired {
		t.Fatalf("after the gap request: state %+v, want BreakUsed and Fired still both true", bc)
	}
	recovery := g.nextBroken(16000, 16000) // growth alone fires the cut again: the chain stays unbroken
	noChecks(t, recovery)
	if rec := recovery.BaselineCompaction; rec == nil || !rec.Fired {
		t.Fatalf("recovery: record %+v, want fired", rec)
	}
	noEffects(t, recovery) // its own phase is unknown, right after the gap request: row 6 adds no break
	if bc := stateOf(g.ts, "main").baselineCut; bc == nil || !bc.BreakUsed || !bc.Fired {
		t.Fatalf("after recovery: state %+v, want BreakUsed and Fired both still true", bc)
	}
	return g, recovery
}

// A request with no usage never runs the fire test (baselineCompaction returns before it), so it cannot
// have measured the baseline below the point. It must keep the stored cut whole, Fired included: a later
// break in the same continuous firing chain must still count, not get a second free pass (accountant#264
// review, round 2).
func TestANoUsageRequestDoesNotBreakTheFiringChain(t *testing.T) {
	g, _ := unpricedChainSetup(t, func(g *growth, fwd Body) {
		req{at: t0.Add(time.Duration(g.n) * time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(2)),
			facts: exact5m, fwd: fwd, window: 20000}.run(g.ts)
	})
	g.fwdSize[1] = 2800
	res := g.nextBroken(16000, 16000, rewrite("s2", "summary", "s2:1", msg(1), 3000, 2800))
	noChecks(t, res)
	if e := effect(t, res, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: the no-usage request must not have reset Fired", e)
	}
}

// The same as above, with an invalid usage (a negative CacheRead) in place of no usage: validate fails
// (skipsPricing), so baselineCompaction returns early here too, for the same reason.
func TestAnInvalidUsageRequestDoesNotBreakTheFiringChain(t *testing.T) {
	g, _ := unpricedChainSetup(t, func(g *growth, fwd Body) {
		invalid := req{at: t0.Add(time.Duration(g.n) * time.Minute), client: g.client(), clientBPs: bps5(sys(0), msg(2)),
			facts: exact5m, fwd: fwd, window: 20000, usage: Usage{CacheRead: -1}}.run(g.ts)
		if len(invalid.Checks) == 0 {
			t.Fatalf("setup: want a failed check for a negative CacheRead")
		}
	})
	g.fwdSize[1] = 2800
	res := g.nextBroken(16000, 16000, rewrite("s2", "summary", "s2:1", msg(1), 3000, 2800))
	noChecks(t, res)
	if e := effect(t, res, EffectBreak); e.InBaseline {
		t.Fatalf("break %+v, want InBaseline false: the invalid-usage request must not have reset Fired", e)
	}
}

// A body with no messages cannot be built here: holds() requires the stored cut's flat index to be below
// client.Start[2] (the messages start), which equals len(client.Pos) when there are no messages, so no
// stored At can satisfy it. A client with no messages never holds a stored cut, so baselineCompaction's
// "last < c.client.Start[2]" early return is reached only with cutAt already -1 (the cut already dropped,
// not kept): there is nothing of this bug's shape to reach that way.
