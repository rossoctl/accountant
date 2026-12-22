package engine

import (
	"slices"
	"testing"
	"time"
)

// TestRelabelTTLOnToolsSurvivesAMessageSplice is the regression for accountant#233: markByHash
// (splice_fp.go) is the engine's hash-based end rule for a relabel (equal BeforeHash/AfterHash,
// SetsTTL set). Before the fix it searched the MESSAGES section for the relabel's hash no matter
// which section the relabel itself was anchored in, because it was built for a splice, and a splice
// only ever touches messages. A relabel anchored in tools has its hash nowhere in messages, so
// itemGone (also messages-only) reported it gone the first time a splice with hash lists ran in the
// same request -- wrongly ending a relabel that is still forwarded. markByHash now reasons about a
// messages relabel only; a tools or system one falls through to the position rule instead (the same
// rule that already decides a messages relabel when the host sends no splice lists at all), which
// this test shows keeps it active across a real message splice.
func TestRelabelTTLOnToolsSurvivesAMessageSplice(t *testing.T) {
	quiet(t)
	toolA := b("toolA", 200)
	m0, m1, m2, m3 := b("m0", 1000), b("m1", 1000), b("m2", 1000), b("m3", 1000)
	client := []blk{m0, m1, m2, m3}
	fwd := []blk{m0, m3} // a pure removal of m1, m2

	rl := rewrite("rl", "headttl", "ch:rl", tool(0), 200, 200)
	rl.BeforeHash, rl.AfterHash = fpHash(toolA), fpHash(toolA)
	rl.SetsTTL = "1h"

	rm := rewrite("rm", "drop", "ch:rm", msg(1), 2000, 0)
	rm.MessageSplice = &MessageSplice{At: 1, Removed: 2}
	rm.RemovedHashes = []uint64{fpHash(m1), fpHash(m2)}
	rm.RemovedSizes = []int32{1000, 1000}

	ts := NewTrackers()
	var res []Result
	for i, ops := range [][]Operation{{rl, rm}, nil, nil} {
		res = append(res, req{
			at:        t0.Add(time.Duration(i) * 10 * time.Second),
			client:    mk([]blk{toolA}, nil, client),
			clientBPs: []Breakpoint{{Pos: tool(0), TTL: "5m"}, {Pos: msg(3), TTL: "5m"}},
			ops:       ops,
			fwd:       mk([]blk{toolA}, nil, fwd),
			fwdBPs:    []Breakpoint{{Pos: tool(0), TTL: "1h"}, {Pos: msg(1), TTL: "5m"}},
			facts:     EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
			usage:     Usage{Input: 2200},
		}.run(ts))
	}
	noChecks(t, res[2])
	if got := activeIDs(ts); !slices.Contains(got, "ch:rl") {
		t.Fatalf("Active = %v, want ch:rl kept across the message splice (accountant#233)", got)
	}
}

// TestRelabelTTLOnToolsEndsWhenTheMarkLosesItsTTL is the other half of the position rule that
// decides a tools or system relabel (review round 1 on accountant#233's own PR): the rule must also
// END a relabel, not just keep it. The host stops the relabel, and the forwarded tools mark is back
// at 5m.
func TestRelabelTTLOnToolsEndsWhenTheMarkLosesItsTTL(t *testing.T) {
	quiet(t)
	toolA := b("toolA", 200)
	client := mk([]blk{toolA}, nil, msgs(3, 1000))

	rl := rewrite("rl", "headttl", "ch:rl", tool(0), 200, 200)
	rl.BeforeHash, rl.AfterHash = fpHash(toolA), fpHash(toolA)
	rl.SetsTTL = "1h"

	ts := NewTrackers()
	r0 := req{at: t0, client: client, clientBPs: []Breakpoint{{Pos: tool(0), TTL: "5m"}, {Pos: msg(2), TTL: "5m"}},
		ops: []Operation{rl}, fwd: client, fwdBPs: []Breakpoint{{Pos: tool(0), TTL: "1h"}, {Pos: msg(2), TTL: "5m"}},
		facts: EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}, usage: Usage{Input: 3200}}.run(ts)
	noChecks(t, r0)
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("Active = %v, want ch:rl kept", got)
	}

	r1 := req{at: t0.Add(10 * time.Second), client: client,
		clientBPs: []Breakpoint{{Pos: tool(0), TTL: "5m"}, {Pos: msg(2), TTL: "5m"}},
		fwd:       client, fwdBPs: []Breakpoint{{Pos: tool(0), TTL: "5m"}, {Pos: msg(2), TTL: "5m"}}, // the host stopped it
		facts: exact5m, usage: Usage{Input: 3200}}.run(ts)
	noChecks(t, r1)
	if got := activeIDs(ts); len(got) != 0 {
		t.Fatalf("Active = %v, want none (the tools mark lost its 1h TTL)", got)
	}
}
