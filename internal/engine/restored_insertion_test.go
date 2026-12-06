package engine

import (
	"testing"
	"time"
)

// A change that edits the item a pure insertion added has no client position. undo stores it at the
// insertion's start, the slot of the item the insertion shifted. restored must not read that client item
// as the one the change edited (accountant#196).
func TestRestoredKeepsAChangeOnAPureInsertionsInsertedItem(t *testing.T) {
	ts := NewTrackers()
	client := mk(nil, nil, []blk{b("m0", 500), b("m1", 500)})
	bpc := bps5(msg(1))
	ins := Operation{ID: "i", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:1", At: msg(1),
		SizeAfter: Size{Bytes: 25000}, MessageSplice: &MessageSplice{At: 1, Removed: 0, Inserted: 1}}
	d := rewrite("d", "filter", "filter:ins", msg(1), 25000, 5000)
	f := mk(nil, nil, []blk{b("m0", 500), b("ins", 5000), b("m1", 500)})
	req{at: t0, client: client, clientBPs: bpc, facts: exact5m, ops: []Operation{ins, d}, fwd: f,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheWrite: 6000}}.run(ts)
	res := req{at: t0.Add(10 * time.Second), client: client, clientBPs: bpc, facts: exact5m, fwd: f,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheRead: 6000}}.run(ts)
	noSumFailure(t, res)
	if got := activeIDs(ts); len(got) != 2 {
		t.Fatalf("both changes must stay active, got %v", got)
	}
}

// A change k that runs before a pure insertion edits the item the insertion shifts, not the item it
// inserts. That item has a client position, so restored must still end k when the host stops applying
// it, also when k chained on an earlier change (k did not measure the client's own bytes).
func TestRestoredEndsAChainedChangeBeforeALaterPureInsertion(t *testing.T) {
	ts := NewTrackers()
	client := mk(nil, nil, []blk{b("m0", 500), b("m1", 5000)})
	bpc := bps5(msg(1))
	e := rewrite("e", "shrink", "shrink:e", msg(1), 5000, 3000)
	k := rewrite("k", "filter", "filter:k", msg(1), 3000, 1000)
	f1 := mk(nil, nil, []blk{b("m0", 500), b("m1", 1000)})
	req{at: t0, client: client, clientBPs: bpc, facts: exact5m, ops: []Operation{e, k}, fwd: f1,
		fwdBPs: bps5(msg(1)), usage: Usage{CacheWrite: 1500}}.run(ts)
	ins := Operation{ID: "i", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:1", At: msg(1),
		SizeAfter: Size{Bytes: 300}, MessageSplice: &MessageSplice{At: 1, Removed: 0, Inserted: 1}}
	f2 := mk(nil, nil, []blk{b("m0", 500), b("ins", 300), b("m1", 1000)})
	req{at: t0.Add(10 * time.Second), client: client, clientBPs: bpc, facts: exact5m, ops: []Operation{ins}, fwd: f2,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheRead: 1500, CacheWrite: 300}}.run(ts)
	f3 := mk(nil, nil, []blk{b("m0", 500), b("ins", 300), b("m1", 5000)})
	res := req{at: t0.Add(20 * time.Second), client: client, clientBPs: bpc, facts: exact5m, fwd: f3,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheRead: 800, CacheWrite: 5000}}.run(ts)
	noSumFailure(t, res)
}
