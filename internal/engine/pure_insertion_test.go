package engine

import (
	"testing"
	"time"
)

// A pure insertion (Removed 0) puts item ins at 1. D trims ins in place and is reported once. Later
// requests replay both. Another change Y shapes m1, the item the insertion shifted (accountant#195, round 2).
func pureInsertionScenario(t *testing.T) (ts *Trackers, res Result) {
	t.Helper()
	ts = NewTrackers()
	client := mk(nil, nil, []blk{b("m0", 500), b("m1", 500)})
	bpc := bps5(msg(1))
	ins := Operation{ID: "i", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:1", At: msg(1),
		SizeBefore: Size{Bytes: 0}, SizeAfter: Size{Bytes: 25000}, MessageSplice: &MessageSplice{At: 1, Removed: 0, Inserted: 1}}
	d := rewrite("d", "filter", "filter:ins", msg(1), 25000, 5000)
	f1 := mk(nil, nil, []blk{b("m0", 500), b("ins", 5000), b("m1", 500)})
	req{at: t0, client: client, clientBPs: bpc, facts: exact5m, ops: []Operation{ins, d}, fwd: f1,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheWrite: 6000}}.run(ts)
	ops := []Operation{rewrite("y", "shaper", "shaper:m1", msg(2), 500, 400)}
	f2 := mk(nil, nil, []blk{b("m0", 500), b("ins", 5000), b("m1", 400)})
	res = req{at: t0.Add(10 * time.Second), client: client, clientBPs: bpc, facts: exact5m, ops: ops, fwd: f2,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheRead: 6000}}.run(ts)
	return ts, res
}

func TestAPureInsertionKeepsAChangeOnItsInsertedItemWhenAnotherShapesTheShiftedItem(t *testing.T) {
	ts, res := pureInsertionScenario(t)
	noSumFailure(t, res)
	if got := activeIDs(ts); !slicesContain(got, "filter:ins") {
		t.Fatalf("Active = %v, want filter:ins kept", got)
	}
}
