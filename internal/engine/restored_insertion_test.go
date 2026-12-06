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
}
