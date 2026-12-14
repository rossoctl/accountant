package engine

import (
	"testing"
	"time"
)

// When the host silently stops forwarding a pure insertion and the change on top of its inserted
// item, with no new splice reported, both must end: the insertion first (messageInsertionGone), which
// then lets the change on its inserted item end through the normal restored check (accountant#198).
func TestInsertionAndItsChangeEndWhenTheHostStopsForwardingBoth(t *testing.T) {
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
		t.Fatalf("both changes must still be active while the host keeps forwarding them, got %v", got)
	}

	// The host reverts the forwarded body to exactly the client's own, with no new splice reported.
	res2 := req{at: t0.Add(20 * time.Second), client: client, clientBPs: bpc, facts: exact5m,
		fwd: client, fwdBPs: bpc, usage: Usage{CacheRead: 500}}.run(ts)
	noSumFailure(t, res2)
	if got := activeIDs(ts); len(got) != 0 {
		t.Fatalf("both changes must end once the host stops forwarding either, got %v", got)
	}

	// The sum check must stay clean on a later request too, not just the one where it ends.
	res3 := req{at: t0.Add(30 * time.Second), client: client, clientBPs: bpc, facts: exact5m,
		fwd: client, fwdBPs: bpc, usage: Usage{CacheRead: 500}}.run(ts)
	noSumFailure(t, res3)
}

// A second active insertion later in the messages section makes the section-wide comparison unsound,
// so messageInsertionGone must not fire: the change stays, matching every other proof-only rule here.
func TestInsertionKeepsAChangeWithAnotherActiveInsertionInTheSection(t *testing.T) {
	ts := NewTrackers()
	client := mk(nil, nil, []blk{b("m0", 500), b("m1", 500), b("m2", 500)})
	bpc := bps5(msg(2))
	ins1 := Operation{ID: "i1", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:1", At: msg(1),
		SizeAfter: Size{Bytes: 25000}, MessageSplice: &MessageSplice{At: 1, Removed: 0, Inserted: 1}}
	ins2 := Operation{ID: "i2", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:2", At: msg(3),
		SizeAfter: Size{Bytes: 300}, MessageSplice: &MessageSplice{At: 3, Removed: 0, Inserted: 1}}
	f1 := mk(nil, nil, []blk{b("m0", 500), b("ins1", 25000), b("m1", 500), b("m2", 500), b("ins2", 300)})
	req{at: t0, client: client, clientBPs: bpc, facts: exact5m, ops: []Operation{ins1, ins2}, fwd: f1,
		fwdBPs: bps5(msg(4)), usage: Usage{CacheWrite: 26300}}.run(ts)

	// The host stops forwarding ins1 only; ins2 keeps going. ins1 must stay active (no proof fires
	// with ins2 still active in the same section), so the host's own under-reporting still shows up
	// as the loud, safe sum failure the issue describes, not as a silently wrong ended=true.
	f2 := mk(nil, nil, []blk{b("m0", 500), b("m1", 500), b("m2", 500), b("ins2", 300)})
	req{at: t0.Add(10 * time.Second), client: client, clientBPs: bpc, facts: exact5m, fwd: f2,
		fwdBPs: bps5(msg(3)), usage: Usage{CacheRead: 300}}.run(ts)
	if got := activeIDs(ts); len(got) != 2 {
		t.Fatalf("ins1 must stay active with ins2 still active in the same section, got %v", got)
	}
}
