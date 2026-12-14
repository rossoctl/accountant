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

// A real chain: a later change measured the relabel's output (3841). The relabel stays.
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
