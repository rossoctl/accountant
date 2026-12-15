package engine

import (
	"testing"
	"time"
)

// accountant#149: a pure removal at the tail of the message list was stored one message past its range. A
// request with the same client body then ended it, the sum check failed, and no saving was booked.
func TestATailPureRemovalSurvivesASameBodyRequest(t *testing.T) {
	client := spItems("m", 4, 1000)
	fwd := client[:2]
	rm := Operation{ID: "o1", Kind: KindRewrite, Operator: "A", ChangeID: "rm:1", At: msg(2),
		SizeBefore: Size{Bytes: 2000}, MessageSplice: &MessageSplice{At: 2, Removed: 2}}
	ts, res := spSession(spStep{client: client, fwd: fwd, ops: []Operation{rm}}, spStep{client: client, fwd: fwd}, spStep{client: client, fwd: fwd})
	for i, r := range res {
		noChecks(t, r)
		if got := spSaved(r); got != 2000 {
			t.Errorf("request %d booked %d tokens, want 2000", i, got)
		}
	}
	if got := activeIDs(ts); len(got) != 1 || got[0] != "rm:1" {
		t.Fatalf("Active = %v, want [rm:1]", got)
	}
}

// The stored place of a pure removal is the start of its range, so an in-place change after the range maps
// through it as before.
func TestAPureRemovalIsStoredAtTheStartOfItsRange(t *testing.T) {
	client := spItems("m", 5, 1000)
	rm := Operation{ID: "o1", Kind: KindRewrite, Operator: "A", ChangeID: "rm:1", At: msg(1),
		SizeBefore: Size{Bytes: 2000}, MessageSplice: &MessageSplice{At: 1, Removed: 2}}
	ts, _ := spSession(spStep{client: client, fwd: []spItem{client[0], client[3], client[4]}, ops: []Operation{rm}})
	snap := ts.tracker(ThreadKey("s1", Thread{ID: "main"}), time.Time{}).snapshot()
	if len(snap.Active) != 1 || snap.Active[0].At != msg(1) {
		t.Fatalf("Active = %+v, want one change at message 1 (the start of the range)", snap.Active)
	}
}

// accountant#149: the saving of a pure removal is priced at the tier of its range, not at the tier of the
// message after it. The range was cached (read at 1,000 per message in the baseline). The message after it is
// new and is written.
func TestAPureRemovalIsPricedAtTheTierOfItsRange(t *testing.T) {
	c1 := spItems("m", 4, 1000)
	c2 := append(append([]spItem(nil), c1...), spItem{"m4", 1000})
	rm := Operation{ID: "o1", Kind: KindRewrite, Operator: "A", ChangeID: "rm:1", At: msg(2),
		SizeBefore: Size{Bytes: 2000}, MessageSplice: &MessageSplice{At: 2, Removed: 2}}
	_, res := spSession(
		spStep{client: c1, fwd: c1, cbp: bps5(msg(3)), fbp: bps5(msg(3)), usage: &Usage{CacheWrite: 4000}},
		spStep{client: c2, fwd: []spItem{c1[0], c1[1], c2[4]}, ops: []Operation{rm}, cbp: bps5(msg(4)), fbp: bps5(msg(1), msg(2)),
			usage: &Usage{CacheRead: 2000, CacheWrite: 1000}})
	noChecks(t, res[1])
	var saved TierTokens
	for _, op := range res[1].Ops {
		saved = saved.Add(op.Saved)
	}
	if saved.CacheRead != 2000 || saved.Input != 0 || saved.CacheWrite5m != 0 {
		t.Fatalf("Saved = %+v, want 2000 cache-read tokens (the tier of the range)", saved)
	}
}
