package engine

import (
	"strings"
	"testing"
	"time"
)

// accountant#194: a relabel (+11 bytes on the client's mark) stays active after the client moves its mark
// away, while a message splice is active and another operator also changed the same item. Neither
// restored (the item has another size) nor takenOver (a splice is active) ended it, so the sum check
// claimed 11 bytes the body does not have.

// wired builds a body whose items hash the mark-free content and have the given wire sizes. The sizes
// differ from the content length on purpose: a host measures the wire size, which holds the cache mark.
func wired(hashes []string, wire []int) Body {
	ms := make([][]byte, len(hashes))
	for i, h := range hashes {
		ms[i] = []byte(h)
	}
	bd := NewBody(nil, nil, ms)
	for i := range bd.Pos {
		bd.Pos[i].Bytes = int32(wire[i])
	}
	bd.buildPrefix()
	return bd
}

func staleChangeScenario(t *testing.T, withSplice bool) (ts *Trackers, res1, res2 Result) {
	t.Helper()
	ts = NewTrackers()
	facts := EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}
	bp := func(i int) []Breakpoint { return []Breakpoint{{Pos: msg(i), TTL: "1h"}} }
	const mark, ttl = 37, 11
	cHash := strings.Repeat("x", 4152)
	cIdx := 2
	var splice *MessageSplice
	if withSplice {
		cIdx, splice = 1, &MessageSplice{At: 0, Removed: 2, Inserted: 1}
	}
	summ := func(id string) Operation {
		return Operation{ID: id, Kind: KindRewrite, Operator: "summ", ChangeID: "summ:1", At: msg(0),
			SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 100}, MessageSplice: splice}
	}

	// Request 1: the client marks c. The summarizer folds a+b into S, searchfold shrinks c, the relabel adds the ttl.
	c1 := wired([]string{"a", "b", cHash}, []int{500, 500, 4152 + mark})
	f1 := wired([]string{"a", "b", cHash}, []int{500, 500, 3830 + ttl})
	if withSplice {
		f1 = wired([]string{"S", cHash}, []int{100, 3830 + ttl})
	}
	r1 := ts.BeginRequest(RequestMeta{RequestID: "r1", Session: "s1", At: t0}, c1, bp(2))
	if withSplice {
		r1.Add(summ("o1"))
	}
	r1.Add(rewrite("o2", "searchfold", "sf:c", msg(cIdx), 4152+mark, 3830))
	r1.Add(rewrite("o3", "headttl", "headttl:c", msg(cIdx), 3830, 3830+ttl))
	r1.EndRequest(Thread{ID: "main"}, f1, bp(cIdx), facts)
	res1 = r1.Compute(Usage{CacheWrite: 5000, CacheWrite1h: 5000})

	// Request 2: the client moves its mark from c to the new message d. The relabel covers d only.
	c2 := wired([]string{"a", "b", cHash, "d"}, []int{500, 500, 4152, 300 + mark})
	f2 := wired([]string{"a", "b", cHash, "d"}, []int{500, 500, 3793, 300 + mark + ttl})
	if withSplice {
		f2 = wired([]string{"S", cHash, "d"}, []int{100, 3830 - mark, 300 + mark + ttl})
	}
	r2 := ts.BeginRequest(RequestMeta{RequestID: "r2", Session: "s1", At: t0.Add(10 * time.Second)}, c2, bp(3))
	if withSplice {
		r2.Add(summ("p1"))
	}
	r2.Add(rewrite("p2", "searchfold", "sf:c", msg(cIdx), 4152, 3793))
	r2.Add(rewrite("p3", "headttl", "headttl:d", msg(cIdx+1), 300+mark, 300+mark+ttl))
	r2.EndRequest(Thread{ID: "main"}, f2, bp(cIdx+1), facts)
	res2 = r2.Compute(Usage{CacheRead: 4000, CacheWrite: 500, CacheWrite1h: 500})
	return ts, res1, res2
}

func TestAStaleRelabelEndsWhileASpliceIsActive(t *testing.T) {
	ts, res1, res2 := staleChangeScenario(t, true)
	noChecks(t, res1)
	noChecks(t, res2)
	if got := activeIDs(ts); slicesContain(got, "headttl:c") {
		t.Fatalf("Active = %v, want headttl:c ended", got)
	}
}

func TestTheSameScenarioWithoutASplicePasses(t *testing.T) {
	_, res1, res2 := staleChangeScenario(t, false)
	noChecks(t, res1)
	noChecks(t, res2)
}
