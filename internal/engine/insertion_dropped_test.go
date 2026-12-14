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

// messageInsertionGone must tolerate an in-place change elsewhere in the section when it drops an
// insertion, the same as addedContentGone does for tools/system (accountant#96): a client message the
// insertion did not touch can still carry its own active change's size, not the client's own.
func TestInsertionEndsWithAnUnrelatedInPlaceChangeStillActive(t *testing.T) {
	ts := NewTrackers()
	client := mk(nil, nil, []blk{b("m0", 500), b("m1", 500)})
	bpc := bps5(msg(1))
	ins := Operation{ID: "i", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:1", At: msg(1),
		SizeAfter: Size{Bytes: 5000}, MessageSplice: &MessageSplice{At: 1, Removed: 0, Inserted: 1}}
	e := rewrite("e", "shrink", "shrink:e", msg(2), 500, 800)
	f := mk(nil, nil, []blk{b("m0", 500), b("ins", 5000), b("m1", 800)})
	req{at: t0, client: client, clientBPs: bpc, facts: exact5m, ops: []Operation{ins, e}, fwd: f,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheWrite: 5300}}.run(ts)
	if got := activeIDs(ts); len(got) != 2 {
		t.Fatalf("setup: both changes must be active, got %v", got)
	}

	// The host stops forwarding the insertion, but e's own in-place change on m1 keeps going.
	f2 := mk(nil, nil, []blk{b("m0", 500), b("m1", 800)})
	res := req{at: t0.Add(10 * time.Second), client: client, clientBPs: bpc, facts: exact5m, fwd: f2,
		fwdBPs: bps5(msg(1)), usage: Usage{CacheRead: 300}}.run(ts)
	noSumFailure(t, res)
	if got := activeIDs(ts); len(got) != 1 || got[0] != "shrink:e" {
		t.Fatalf("the insertion must end and e must stay active, got %v", got)
	}
}

// A second active splice in the section can make the item count and every item's size coincidentally
// match the client's even while the insertion under test is still really forwarded: here, an inserted
// item the same size as the item another splice removed shifts every later size check onto the next
// item of the same size, so a naive count+size comparison cannot tell the two situations apart. The
// guard over c.splicers must be what keeps messageInsertionGone from reading this as proof. White-box,
// like TestSpliceWithSpansKeepsItsSpanRange, to isolate the guard from the full request/sum-check
// machinery a hand-built removal splice cannot drive cleanly (accountant#198 review finding).
func TestMessageInsertionGoneGuardsOnAnotherActiveSplice(t *testing.T) {
	ins := &item{op: Operation{MessageSplice: &MessageSplice{At: 1, Removed: 0, Inserted: 1}}}
	other := &item{op: Operation{MessageSplice: &MessageSplice{At: 3, Removed: 1, Inserted: 0}}}
	c := &calcState{
		items:    []*item{ins, other},
		splicers: []int{0, 1},
		client:   mk(nil, nil, []blk{b("m0", 500), b("m1", 500), b("m2", 500)}),
		fwd:      mk(nil, nil, []blk{b("m0", 500), b("ins", 500), b("m1", 500)}),
	}
	// Count (3 == 3) and every size (500 == 500) already coincidentally match, as if ins's own
	// insertion had been dropped. With other still active, the guard must keep ins anyway.
	if got := c.messageInsertionGone(0, ins); got {
		t.Fatalf("messageInsertionGone = true with another active splice in the section, want false")
	}
	// Once the other splice is no longer active, the same count+size match is real proof: the host
	// stopped forwarding ins's own inserted item.
	other.ended = true
	if got := c.messageInsertionGone(0, ins); !got {
		t.Fatalf("messageInsertionGone = false with no other active splice and a real count+size match, want true")
	}
}
