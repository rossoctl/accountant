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
	bps []Breakpoint // the forwarded breakpoints: nil keeps the client's
	cli []Breakpoint // the client's breakpoints: nil is bps5(sys(0), msg(9))
	// unmarked is the block of message 2 without its cache mark. The test blocks have the mark in their size,
	// and a real host hashes the item without it, so this sets the item hash from the block that has no mark.
	unmarked *blk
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
		if st.unmarked != nil {
			fb.Pos[fb.Start[2]+2].Item = fpHash(*st.unmarked)
		}
		if noItems {
			for j := range fb.Pos {
				fb.Pos[j].Item = 0
			}
		}
		cbps := st.cli
		if cbps == nil {
			cbps = bps5(sys(0), msg(9))
		}
		out = append(out, req{at: t0.Add(time.Duration(i) * 10 * time.Second), client: mk(nil, ex2Sys, client),
			clientBPs: cbps, ops: st.ops, fwd: fb, fwdBPs: st.bps, facts: EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}, usage: Usage{CacheWrite: 40000, CacheWrite1h: 40000}}.run(ts))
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
	ts, res := fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: nil, m2: b("f2x", 5148)}, fpStep{ops: nil, m2: b("f2x", 5148)})
	noChecks(t, res[2])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:x"}) {
		t.Fatalf("Active = %v, want ch:x", got)
	}
}

// The client's own item is back: the host stopped the change.
func TestFingerprintRestoreEnds(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	ts, res := fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: nil, m2: b("c2", 5302)})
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
	steps := []fpStep{{ops: []Operation{x}, m2: b("f2x", 5148)}, {ops: []Operation{z}, m2: b("zzz", 5148)}}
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
	ts, res := fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: []Operation{y}, m2: b("f2y", 299)}, fpStep{ops: nil, m2: b("f2y", 299)})
	noChecks(t, res[2])
	if got := activeIDs(ts); len(got) != 2 {
		t.Fatalf("chain forwarded: Active = %v, want x and y", got)
	}
	// The host stops y: the item is x's output again. x stays, y ends.
	ts, res = fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: []Operation{y}, m2: b("f2y", 299)}, fpStep{ops: nil, m2: b("f2x", 5148)})
	noChecks(t, res[2])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:x"}) {
		t.Fatalf("y stopped: Active = %v, want only ch:x", got)
	}
	// The host stops both: the client's item is back.
	ts, _ = fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: []Operation{y}, m2: b("f2y", 299)}, fpStep{ops: nil, m2: b("c2", 5302)})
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
	ts, _ := fpSession(t, false, fpStep{ops: []Operation{op}, m2: first}, fpStep{m2: second})
	return activeIDs(ts)
}

// Without fingerprints, or with a forwarded body that has no Item, the size rules run as before.
func TestFingerprintOffKeepsTheSizeRules(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	// A forwarded body with no Item: the coincidence is not seen, the change stays.
	z := rewrite("z", "op.z", "ch:z", msg(2), 5302, 5148)
	ts, _ := fpSession(t, true, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: []Operation{z}, m2: b("zzz", 5148)})
	if got := activeIDs(ts); !slices.Contains(got, "ch:x") {
		t.Fatalf("no Item on the forwarded body: Active = %v, want ch:x kept", got)
	}
	// One hash only: not a fingerprint.
	x.BeforeHash = 0
	ts, _ = fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)}, fpStep{ops: []Operation{z}, m2: b("zzz", 5148)})
	if got := activeIDs(ts); !slices.Contains(got, "ch:x") {
		t.Fatalf("one hash only: Active = %v, want ch:x kept", got)
	}
}

// A snapshot keeps the fingerprint of an active change and the Item of the saved bodies.
func TestFingerprintSurvivesASnapshot(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	ts, _ := fpSession(t, false, fpStep{ops: []Operation{x}, m2: b("f2x", 5148)})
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
	// SetsTTL goes through the same document.
	rl := relabel1h("rl", 5302, 5313)
	ts, _ = fpSession(t, false, fpStep{ops: []Operation{rl}, m2: b("c2", 5313), bps: mark2at1h})
	if data, err = ts.Snapshot(); err != nil {
		t.Fatal(err)
	}
	back = NewTrackers()
	if err := back.Restore(data); err != nil {
		t.Fatal(err)
	}
	act = back.tracker(ThreadKey("s1", Thread{ID: "main"}), time.Time{}).snapshot().Active
	if len(act) != 1 || act[0].SetsTTL != "1h" {
		t.Fatalf("restored Active = %+v, want SetsTTL 1h", act)
	}
}

// ---- the TTL rule reads the mark the host sent, not the mark that a downgrade lowered for pricing

// A request that the provider billed at 5m (a 1h ask, a write, no read, no 1h write, the host says 5m) lowers
// every 1h breakpoint for pricing. The host's mark is still 1h at the item, so the relabel stays.
func TestRelabelTTLSurvivesADowngradedRequest(t *testing.T) {
	rl := relabel1h("rl", 5302, 5313)
	ts := NewTrackers()
	client := with(msgs(9, 3000), b("m9", 3000))
	client[2] = b("c2", 5302)
	fwd := slices.Clone(client)
	fwd[2] = b("c2", 5313)
	var res []Result
	for i, st := range []struct {
		ops   []Operation
		facts EntryFacts
		usage Usage
	}{
		{[]Operation{rl}, EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}, Usage{CacheWrite: 40000, CacheWrite1h: 40000}},
		{nil, EntryFacts{TTL: 5 * time.Minute, Lifetime: LifetimeExact}, Usage{CacheWrite: 40000}}, // billed at 5m
	} {
		res = append(res, req{at: t0.Add(time.Duration(i) * 10 * time.Second), client: mk(nil, ex2Sys, client),
			clientBPs: bps5(sys(0), msg(9)), ops: st.ops, fwd: mk(nil, ex2Sys, fwd), fwdBPs: mark2at1h, facts: st.facts, usage: st.usage}.run(ts))
	}
	noChecks(t, res[1])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("downgraded request: Active = %v, want ch:rl", got)
	}
}

// The host learns the downgrade after EndRequest and calls LowerTTL. The mark it sent is the same.
func TestRelabelTTLSurvivesLowerTTL(t *testing.T) {
	rl := relabel1h("rl", 5302, 5313)
	ts := NewTrackers()
	client := with(msgs(9, 3000), b("m9", 3000))
	client[2] = b("c2", 5302)
	fwd := slices.Clone(client)
	fwd[2] = b("c2", 5313)
	q := req{at: t0, client: mk(nil, ex2Sys, client), clientBPs: bps5(sys(0), msg(9)), ops: []Operation{rl},
		fwd: mk(nil, ex2Sys, fwd), fwdBPs: mark2at1h, facts: EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}, usage: Usage{CacheWrite: 40000, CacheWrite1h: 40000}}
	q.run(ts)
	q.at, q.ops = t0.Add(10*time.Second), nil
	r := q.begin(ts)
	r.LowerTTL(5 * time.Minute)
	res := r.Compute(Usage{CacheWrite: 40000})
	noChecks(t, res)
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("after LowerTTL: Active = %v, want ch:rl", got)
	}
}

// A pure insertion puts an item at the slot of a client item. A relabel on the inserted item has the same
// client slot as the shifted client item, so the mapped position may be the wrong item: the size rules decide.
func TestRelabelTTLOnAnInsertedItem(t *testing.T) {
	ins := Operation{ID: "ins", Kind: KindRewrite, Operator: "ins", ChangeID: "ch:ins", At: msg(2), SizeAfter: Size{Bytes: 400},
		MessageSplice: &MessageSplice{At: 2, Removed: 0, Inserted: 1}}
	rl := relabel1h("rl", 400, 411) // on the inserted item, at forwarded message 2
	ts := NewTrackers()
	client := with(msgs(9, 3000), b("m9", 3000))
	fwd := slices.Insert(slices.Clone(client), 2, b("ins0", 411))
	var res []Result
	for i, ops := range [][]Operation{{ins, rl}, nil, nil} {
		res = append(res, req{at: t0.Add(time.Duration(i) * 10 * time.Second), client: mk(nil, ex2Sys, client),
			clientBPs: bps5(sys(0), msg(9)), ops: ops, fwd: mk(nil, ex2Sys, fwd),
			fwdBPs: []Breakpoint{{Pos: msg(2), TTL: "1h"}, {Pos: msg(10), TTL: "5m"}},
			facts:  EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}, usage: Usage{CacheWrite: 40000, CacheWrite1h: 40000}}.run(ts))
	}
	noChecks(t, res[2])
	if got := activeIDs(ts); len(got) != 2 {
		t.Fatalf("Active = %v, want the insertion and the relabel", got)
	}
}

// ---- step 1b: a change of the cache mark names the TTL it sets (Operation.SetsTTL)

func relabel1h(id string, from, to int) Operation {
	op := rewrite(id, "headttl", "ch:"+id, msg(2), from, to)
	op.SetsTTL = "1h"
	return op
}

var (
	mark2at1h = []Breakpoint{{Pos: msg(2), TTL: "1h"}, {Pos: msg(9), TTL: "5m"}}
	mark9at1h = []Breakpoint{{Pos: msg(2), TTL: "5m"}, {Pos: msg(9), TTL: "1h"}}
)

// An active relabel stays while the forwarded mark at its item has the TTL.
func TestRelabelTTLStillApplied(t *testing.T) {
	rl := relabel1h("rl", 5302, 5313)
	ts, _ := fpSession(t, false,
		fpStep{ops: []Operation{rl}, m2: b("c2", 5313), bps: mark2at1h},
		fpStep{m2: b("c2", 5313), bps: mark2at1h},
		fpStep{m2: b("c2", 5313), bps: mark2at1h})
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("Active = %v, want ch:rl", got)
	}
}

// The mark moves to a newer message (the live shape of accountant#194 and #199). The item keeps the size of
// the relabel, so the size rules keep the change. The TTL rule ends it.
func TestRelabelTTLEndsWhenTheMarkMoves(t *testing.T) {
	rl := relabel1h("rl", 5302, 5313)
	steps := []fpStep{{ops: []Operation{rl}, m2: b("c2", 5313), bps: mark2at1h}, {m2: b("c2", 5313), bps: mark9at1h}}
	ts, _ := fpSession(t, false, steps...)
	if got := activeIDs(ts); len(got) != 0 {
		t.Fatalf("with SetsTTL: Active = %v, want none", got)
	}
	rl.SetsTTL = ""
	steps[0].ops = []Operation{rl}
	ts, _ = fpSession(t, false, steps...)
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("without SetsTTL the size rule keeps the change (old behaviour): Active = %v", got)
	}
}

// A mark at the item with another TTL does not keep the change.
func TestRelabelTTLEndsOnAnotherTTL(t *testing.T) {
	rl := relabel1h("rl", 5302, 5313)
	ts, _ := fpSession(t, false,
		fpStep{ops: []Operation{rl}, m2: b("c2", 5313), bps: mark2at1h},
		fpStep{m2: b("c2", 5302), bps: bps5(msg(2), msg(9))}) // the host stopped it: the mark is 5m again
	if got := activeIDs(ts); len(got) != 0 {
		t.Fatalf("Active = %v, want none", got)
	}
}

// The client sends the same TTL on its own mark. The relabel stays while that mark is at the item: the
// library cannot tell the client's mark from the relabel's, and the host would not report a no-op.
func TestRelabelTTLWhenTheClientSendsTheSameTTL(t *testing.T) {
	rl := relabel1h("rl", 5302, 5313)
	ts, res := fpSession(t, false,
		fpStep{ops: []Operation{rl}, m2: b("c2", 5313), bps: mark2at1h, cli: mark2at1h},
		fpStep{m2: b("c2", 5313), bps: mark2at1h, cli: mark2at1h})
	noChecks(t, res[1])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:rl"}) {
		t.Fatalf("Active = %v, want ch:rl", got)
	}
}

// A relabel on an item that an in-place change with a fingerprint also rewrote. The hash of the item does not
// change with the mark, so the two rules do not meet: each change is decided on its own proof.
func TestRelabelTTLNextToAChain(t *testing.T) {
	x := fpOp("x", b("c2", 5302), b("f2x", 5148))
	y := fpOp("y", b("f2x", 5148), b("f2y", 299))
	rl := relabel1h("rl", 299, 310)
	rl.BeforeHash, rl.AfterHash = fpHash(b("f2y", 299)), fpHash(b("f2y", 299))
	f2y := b("f2y", 299)
	ts, res := fpSession(t, false,
		fpStep{ops: []Operation{x}, m2: b("f2x", 5148), bps: mark9at1h},
		fpStep{ops: []Operation{y, rl}, m2: b("f2y", 310), bps: mark2at1h, unmarked: &f2y},
		fpStep{m2: b("f2y", 310), bps: mark2at1h, unmarked: &f2y})
	noChecks(t, res[1])
	noChecks(t, res[2])
	if got := activeIDs(ts); len(got) != 3 {
		t.Fatalf("all applied: Active = %v, want x, y, rl", got)
	}
	// The host stops the relabel only: the mark leaves the item, the chain stays.
	ts, res = fpSession(t, false,
		fpStep{ops: []Operation{x}, m2: b("f2x", 5148), bps: mark9at1h},
		fpStep{ops: []Operation{y, rl}, m2: b("f2y", 310), bps: mark2at1h, unmarked: &f2y},
		fpStep{m2: b("f2y", 299), bps: mark9at1h})
	noChecks(t, res[2])
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:x", "ch:y"}) {
		t.Fatalf("relabel stopped: Active = %v, want x and y", got)
	}
}
