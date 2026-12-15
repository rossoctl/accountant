package engine

import (
	"slices"
	"testing"
	"time"
)

// The fingerprint rule (accountant#200, Option B, step 1): an in-place change that carries BeforeHash and
// AfterHash ends by what the forwarded body holds, not by a guess from sizes.

// fpHash is the ItemHash of a test block, as NewBody keeps it.
func fpHash(x blk) uint64 { return ItemHash(content([]blk{x})[0]) }

// fpOp is an in-place change of message 2 from the block "from" to the block "to", with its fingerprint.
func fpOp(id string, from, to blk) Operation {
	op := rewrite(id, "op."+id, "ch:"+id, msg(2), from.n, to.n)
	op.BeforeHash, op.AfterHash = fpHash(from), fpHash(to)
	return op
}

// fpStep is one request: the changes reported on it, and the block that the host forwards at message 2.
type fpStep struct {
	ops []Operation
	m2  blk
}

// fpSession plays the steps over a client body whose message 2 is the block c2 (5302 bytes). With
// noItems, the forwarded bodies have no PosHash.Item, as if the host built them by hand.
func fpSession(t *testing.T, noItems bool, steps ...fpStep) (*Trackers, []Result) {
	t.Helper()
	ts := NewTrackers()
	client := with(msgs(9, 3000), b("m9", 3000))
	client[2] = b("c2", 5302)
	var out []Result
	for i, st := range steps {
		fwd := slices.Clone(client)
		fwd[2] = st.m2
		fb := mk(nil, ex2Sys, fwd)
		if noItems {
			for j := range fb.Pos {
				fb.Pos[j].Item = 0
			}
		}
		out = append(out, req{at: t0.Add(time.Duration(i) * 10 * time.Second), client: mk(nil, ex2Sys, client),
			clientBPs: bps5(sys(0), msg(9)), ops: st.ops, fwd: fb, facts: exact5m, usage: Usage{CacheWrite: 40000}}.run(ts))
	}
	return ts, out
}

func TestItemHashIsTheHashOfTheItemAlone(t *testing.T) {
	a := mk(nil, nil, []blk{b("m0", 100), b("m1", 100)})
	c := mk(nil, nil, []blk{b("x0", 100), b("m1", 100)})
	if a.Pos[1].Hash == c.Pos[1].Hash {
		t.Fatal("the prefix hash must differ")
	}
	if a.Pos[1].Item != c.Pos[1].Item || a.Pos[1].Item != fpHash(b("m1", 100)) {
		t.Fatalf("Item = %d and %d, want the hash of m1 alone", a.Pos[1].Item, c.Pos[1].Item)
	}
	if a.Pos[0].Item == a.Pos[1].Item || a.Pos[0].Item == 0 {
		t.Fatal("Item must tell items apart and never be 0")
	}
}

// A carried change stays while the forwarded item has its AfterHash.
func TestFingerprintStillApplied(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	ts, res := fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{nil, b("f2x", 5148)}, fpStep{nil, b("f2x", 5148)})
	noChecks(t, res[2])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:x"}) {
		t.Fatalf("Active = %v, want ch:x", got)
	}
}

// The client's own item is back: the host stopped the change.
func TestFingerprintRestoreEnds(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	ts, res := fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{nil, b("c2", 5302)})
	noChecks(t, res[1])
	if got := activeIDs(ts); len(got) != 0 {
		t.Fatalf("Active = %v, want none", got)
	}
}

// Another operator rewrites the item to the same size as the change's output. The size rule keeps the change
// (the item has its AfterHash size, so it looks the same), and the sum check then counts the bytes twice.
// The hash rule ends the change.
func TestFingerprintEndsOnASizeCoincidence(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	z := rewrite("z", "op.z", "ch:z", msg(2), 5302, 5148) // another operator, the same size
	steps := []fpStep{{[]Operation{x}, b("f2x", 5148)}, {[]Operation{z}, b("zzz", 5148)}}
	ts, res := fpSession(t, false, steps...)
	noChecks(t, res[1])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:z"}) {
		t.Fatalf("with the fingerprint: Active = %v, want only ch:z", got)
	}
	x.BeforeHash, x.AfterHash = 0, 0
	steps[0].ops = []Operation{x}
	ts, _ = fpSession(t, false, steps...)
	if got := activeIDs(ts); !slices.Contains(got, "ch:x") {
		t.Fatalf("without it the size rule keeps the change (old behaviour): Active = %v", got)
	}
}

// A later change on the same item whose BeforeHash is the AfterHash of the first is a chain. The first stays
// while the end of the chain is forwarded, and ends when neither link is.
func TestFingerprintChain(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	y := fpOp("y", b("f2x", 5148), b("f2y", 299))
	ts, res := fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{[]Operation{y}, b("f2y", 299)}, fpStep{nil, b("f2y", 299)})
	noChecks(t, res[2])
	if got := activeIDs(ts); len(got) != 2 {
		t.Fatalf("chain forwarded: Active = %v, want x and y", got)
	}
	// The host stops y: the item is x's output again. x stays, y ends.
	ts, res = fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{[]Operation{y}, b("f2y", 299)}, fpStep{nil, b("f2x", 5148)})
	noChecks(t, res[2])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:x"}) {
		t.Fatalf("y stopped: Active = %v, want only ch:x", got)
	}
	// The host stops both: the client's item is back.
	ts, _ = fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{[]Operation{y}, b("f2y", 299)}, fpStep{nil, b("c2", 5302)})
	if got := activeIDs(ts); len(got) != 0 {
		t.Fatalf("both stopped: Active = %v, want none", got)
	}
}

// A change of the cache mark only has equal hashes. The hash cannot see a mark, so the size rules decide:
// the rule must not read "the AfterHash is there" as "the change applies".
func TestFingerprintRelabelKeepsTheSizeRules(t *testing.T) {
	rl := rewrite("rl", "headttl", "ch:rl", msg(2), 5302, 5313)
	rl.BeforeHash, rl.AfterHash = fpHash(b("c2", 5302)), fpHash(b("c2", 5302))
	if got := activeAfter(t, rl, b("c2", 5313), b("c2", 5313)); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("relabel still applied: Active = %v, want ch:rl", got)
	}
	// Stopped: the item is the client's own again. The hash is the same as before, so only the size shows it.
	if got := activeAfter(t, rl, b("c2", 5313), b("c2", 5302)); len(got) != 0 {
		t.Fatalf("relabel stopped: Active = %v, want none", got)
	}
}

func activeAfter(t *testing.T, op Operation, first, second blk) []string {
	t.Helper()
	ts, _ := fpSession(t, false, fpStep{[]Operation{op}, first}, fpStep{nil, second})
	return activeIDs(ts)
}

// Without fingerprints, or with a forwarded body that has no Item, the size rules run as before.
func TestFingerprintOffKeepsTheSizeRules(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	// A forwarded body with no Item: the coincidence is not seen, the change stays.
	z := rewrite("z", "op.z", "ch:z", msg(2), 5302, 5148)
	ts, _ := fpSession(t, true, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{[]Operation{z}, b("zzz", 5148)})
	if got := activeIDs(ts); !slices.Contains(got, "ch:x") {
		t.Fatalf("no Item on the forwarded body: Active = %v, want ch:x kept", got)
	}
	// One hash only: not a fingerprint.
	x.BeforeHash = 0
	ts, _ = fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)}, fpStep{[]Operation{z}, b("zzz", 5148)})
	if got := activeIDs(ts); !slices.Contains(got, "ch:x") {
		t.Fatalf("one hash only: Active = %v, want ch:x kept", got)
	}
}

// A snapshot keeps the fingerprint of an active change and the Item of the saved bodies.
func TestFingerprintSurvivesASnapshot(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	ts, _ := fpSession(t, false, fpStep{[]Operation{x}, b("f2x", 5148)})
	data, err := ts.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	back := NewTrackers()
	if err := back.Restore(data); err != nil {
		t.Fatal(err)
	}
	act := back.tracker(ThreadKey("s1", Thread{ID: "main"}), time.Time{}).snapshot().Active
	if len(act) != 1 || act[0].BeforeHash != x.BeforeHash || act[0].AfterHash != x.AfterHash {
		t.Fatalf("restored Active = %+v, want the fingerprint of x", act)
	}
}
