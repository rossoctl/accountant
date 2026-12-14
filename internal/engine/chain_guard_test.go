package engine

import (
	"testing"
	"time"
)

// wire builds a body whose content hashes ignore the sizes, as when the client moves a cache mark: the
// message keeps its hash and changes its wire size.
func wire(ids []string, sizes []int) Body {
	msgs := make([][]byte, len(ids))
	for i, id := range ids {
		msgs[i] = []byte(id)
	}
	b := NewBody(nil, nil, msgs)
	for i := range b.Pos {
		b.Pos[i].Bytes = int32(sizes[i])
	}
	return Body{Start: b.Start, Pos: b.Pos} // without the cumulative cache that NewBody built from the content
}

// A stale relabel (headttl) on a message that two other changes edit in one request. The second change
// measured the first one's output, not the relabel's. That is no chain on the relabel, so the relabel must
// end and the sum check must pass (accountant#199).
func TestTakenOverEndsAStaleChangeWhenPartnersChainOnEachOther(t *testing.T) {
	ts := NewTrackers()
	c1 := wire([]string{"m0", "m1", "m2"}, []int{500, 500, 4189})
	sf := rewrite("sf", "searchfold", "sf:c", msg(2), 4189, 3830)
	rl := rewrite("rl", "headttl", "headttl:c", msg(2), 3830, 3841)
	f1 := wire([]string{"m0", "m1", "m2"}, []int{500, 500, 3841})
	req{at: t0, client: c1, clientBPs: bps5(msg(2)), facts: exact5m, ops: []Operation{sf, rl}, fwd: f1,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheWrite: 4841}}.run(ts)

	// The client moved its mark. The relabel is not reported again. Two changes edit m2.
	c2 := wire([]string{"m0", "m1", "m2", "m3"}, []int{500, 500, 4152, 337})
	sf2 := rewrite("sf2", "searchfold", "sf:c", msg(2), 4152, 3793)
	sf3 := rewrite("sf3", "searchfold", "sf:c2", msg(2), 3793, 3500)
	f2 := wire([]string{"m0", "m1", "m2", "m3"}, []int{500, 500, 3500, 337})
	res := req{at: t0.Add(10 * time.Second), client: c2, clientBPs: bps5(msg(3)), facts: exact5m,
		ops: []Operation{sf2, sf3}, fwd: f2, fwdBPs: bps5(msg(3)),
		usage: Usage{CacheRead: 1000, CacheWrite: 3837}}.run(ts)
	noSumFailure(t, res)
	for _, id := range activeIDs(ts) {
		if id == "headttl:c" {
			t.Fatalf("the stale relabel must end, active: %v", activeIDs(ts))
		}
	}
}

// A real chain: a later change measured the relabel's output (3841). The relabel stays. The sum and
// conservation checks of request 2 fail by construction here: the bodies do not hold the partner's claim.
// The test proves the active list only.
func TestTakenOverKeepsAChangeThatALaterChangeChainedOn(t *testing.T) {
	ts := NewTrackers()
	c1 := wire([]string{"m0", "m1", "m2"}, []int{500, 500, 4189})
	sf := rewrite("sf", "searchfold", "sf:c", msg(2), 4189, 3830)
	rl := rewrite("rl", "headttl", "headttl:c", msg(2), 3830, 3841)
	f1 := wire([]string{"m0", "m1", "m2"}, []int{500, 500, 3841})
	req{at: t0, client: c1, clientBPs: bps5(msg(2)), facts: exact5m, ops: []Operation{sf, rl}, fwd: f1,
		fwdBPs: bps5(msg(2)), usage: Usage{CacheWrite: 4841}}.run(ts)

	c2 := wire([]string{"m0", "m1", "m2", "m3"}, []int{500, 500, 4152, 337})
	sf2 := rewrite("sf2", "searchfold", "sf:c", msg(2), 4152, 3793)
	sf3 := rewrite("sf3", "other", "other:c", msg(2), 3841, 3500) // measured the relabel's output
	f2 := wire([]string{"m0", "m1", "m2", "m3"}, []int{500, 500, 3500, 337})
	req{at: t0.Add(10 * time.Second), client: c2, clientBPs: bps5(msg(3)), facts: exact5m,
		ops: []Operation{sf2, sf3}, fwd: f2, fwdBPs: bps5(msg(3)),
		usage: Usage{CacheRead: 1000, CacheWrite: 3837}}.run(ts)
	found := false
	for _, id := range activeIDs(ts) {
		found = found || id == "headttl:c"
	}
	if !found {
		t.Fatalf("the relabel must stay, active: %v", activeIDs(ts))
	}
}

func stays(t *testing.T, ts *Trackers, id string) {
	t.Helper()
	for _, got := range activeIDs(ts) {
		if got == id {
			return
		}
	}
	t.Fatalf("%s must stay, active: %v", id, activeIDs(ts))
}

// The item order is the order of the last report, not the run order. K is re-reported and moves behind J,
// which measured K's output. K must stay when nothing is reported (accountant#199, review round 1).
func TestTakenOverReadsAPartnerThatSitsBeforeTheChangeInItemOrder(t *testing.T) {
	ts := NewTrackers()
	client := wire([]string{"m0", "m1"}, []int{100, 1000})
	fwd := func(n int) Body { return wire([]string{"m0", "m1"}, []int{100, n}) }
	K := rewrite("k", "opk", "k:m1", msg(1), 1000, 900)
	J := rewrite("j", "opj", "j:m1", msg(1), 900, 800)
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 10 * time.Second) }
	req{at: at(0), client: client, clientBPs: bps5(msg(1)), facts: exact5m, ops: []Operation{K}, fwd: fwd(900),
		usage: Usage{CacheWrite: 1000}}.run(ts)
	noSumFailure(t, req{at: at(1), client: client, clientBPs: bps5(msg(1)), facts: exact5m, ops: []Operation{J},
		fwd: fwd(800), usage: Usage{CacheRead: 900, CacheWrite: 0}}.run(ts))
	noSumFailure(t, req{at: at(2), client: client, clientBPs: bps5(msg(1)), facts: exact5m, ops: []Operation{K},
		fwd: fwd(800), usage: Usage{CacheRead: 900}}.run(ts))
	noSumFailure(t, req{at: at(3), client: client, clientBPs: bps5(msg(1)), facts: exact5m,
		fwd: fwd(800), usage: Usage{CacheRead: 900}}.run(ts))
	stays(t, ts, "k:m1")
}

// A partner with one span over added content and the item maps to one position in client space. Its
// SizeBefore is the sum of 2 items, so it is no whole-item partner and counts as a chain (review round 1).
func TestTakenOverCountsAPartnerSpanThatCollapsesOverAddedTools(t *testing.T) {
	ts := NewTrackers()
	tools := []blk{b("t0", 100), b("t1", 100), b("t2", 100)}
	ms := []blk{b("m0", 1000)}
	m := rewrite("m", "adder", "adder:t", tool(2), 0, 50)
	K := rewrite("k", "opk", "k:t2", tool(3), 100, 90)
	req{at: t0, client: mk(tools, nil, ms), clientBPs: bps5(msg(0)), facts: exact5m, ops: []Operation{m, K},
		fwd: mk([]blk{b("t0", 100), b("t1", 100), b("a", 50), b("t2", 90)}, nil, ms), usage: Usage{CacheWrite: 1340}}.run(ts)
	J := Operation{ID: "j", Kind: KindRewrite, Operator: "opj", ChangeID: "j:t", At: tool(2),
		Spans:      []Span{{Section: SectionTools, From: 2, To: 3, SizeBefore: Size{Bytes: 140}, SizeAfter: Size{Bytes: 60}}},
		SizeBefore: Size{Bytes: 140}, SizeAfter: Size{Bytes: 60}}
	res := req{at: t0.Add(10 * time.Second), client: mk(tools, nil, ms), clientBPs: bps5(msg(0)), facts: exact5m,
		ops: []Operation{J}, fwd: mk([]blk{b("t0", 100), b("t1", 100), b("a", 30), b("t2", 30)}, nil, ms),
		usage: Usage{CacheRead: 1300}}.run(ts)
	noSumFailure(t, res)
	stays(t, ts, "k:t2")
}

// A pure insertion before the item and a partner span over the inserted items and the item: in client space
// both ends of the span map to one position (review round 1).
func TestTakenOverCountsAPartnerSpanThatCollapsesOverAPureInsertion(t *testing.T) {
	ts := NewTrackers()
	client := wire([]string{"m0", "m1", "m2"}, []int{500, 500, 4189})
	rl := rewrite("rl", "headttl", "headttl:m2", msg(2), 4189, 3841)
	S := Operation{ID: "s", Kind: KindRewrite, Operator: "retrieve", ChangeID: "ret:1", At: msg(2),
		SizeAfter: Size{Bytes: 300}, MessageSplice: &MessageSplice{At: 2, Removed: 0, Inserted: 2}}
	f1 := wire([]string{"m0", "m1", "i1", "i2", "m2"}, []int{500, 500, 100, 200, 3841})
	req{at: t0, client: client, clientBPs: bps5(msg(2)), facts: exact5m, ops: []Operation{rl, S}, fwd: f1,
		fwdBPs: bps5(msg(4)), usage: Usage{CacheWrite: 5141}}.run(ts)
	P := Operation{ID: "p", Kind: KindRewrite, Operator: "opp", ChangeID: "p:x", At: msg(3),
		Spans:      []Span{{Section: SectionMessages, From: 3, To: 4, SizeBefore: Size{Bytes: 4041}, SizeAfter: Size{Bytes: 3000}}},
		SizeBefore: Size{Bytes: 4041}, SizeAfter: Size{Bytes: 3000}}
	f2 := wire([]string{"m0", "m1", "i1", "i2", "m2"}, []int{500, 500, 100, 200, 2800})
	res := req{at: t0.Add(10 * time.Second), client: client, clientBPs: bps5(msg(2)), facts: exact5m, ops: []Operation{P},
		fwd: f2, fwdBPs: bps5(msg(4)), usage: Usage{CacheRead: 5000}}.run(ts)
	noSumFailure(t, res)
	stays(t, ts, "headttl:m2")
}
