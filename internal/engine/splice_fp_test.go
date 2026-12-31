package engine

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// The splice fingerprint (accountant#200, Option B, step 2): a summary, a pure insertion or a pure removal
// that carries the hashes of its items ends by what the forwarded body holds. The shapes are the repros of
// accountant#203, #204 and #205. Each test with hashes has a twin without them that shows the old result.

// wantActive fails when the active changes of the thread are not ids.
func wantActive(t *testing.T, ts *Trackers, ids ...string) {
	t.Helper()
	got := spSort(activeIDs(ts))
	if !slices.Equal(got, spSort(slices.Clone(ids))) {
		t.Fatalf("Active = %v, want %v", got, ids)
	}
}

// resultsJSON is the results as JSON, to compare two sessions byte by byte.
func resultsJSON(t *testing.T, res []Result) string {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// accountant#203: the host stops a summary. The forwarded body is the client body again.
func TestAStoppedSummaryEnds(t *testing.T) {
	quiet(t)
	client := []spItem{{"m0", 3287}, {"m1", 1968}}
	sum := spItem{"s1", 150}
	for _, fp := range []bool{false, true} {
		ts, res := spSession(
			spStep{client: client, fwd: []spItem{sum}, ops: []Operation{spSum("c1", 0, client, sum, fp)}},
			spStep{client: client, fwd: client})
		if fp {
			noChecks(t, res[1])
			wantActive(t, ts)
		} else if !spHasChecks(res[1]) {
			t.Fatalf("without hashes the stopped summary used to fail the sum check; Checks = %+v", res[1].Checks)
		}
	}
}

func TestAStoppedInsertionEnds(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	ins := []spItem{{"x0", 600}, {"x1", 700}}
	fwd := []spItem{client[0], ins[0], ins[1], client[1], client[2]}
	ts, res := spSession(
		spStep{client: client, fwd: fwd, ops: []Operation{spIns("c1", 1, ins, true)}},
		spStep{client: client, fwd: fwd},
		spStep{client: client, fwd: client})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts)
}

func TestAStoppedRemovalEnds(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	fwd := []spItem{client[0], client[3]}
	ts, res := spSession(
		spStep{client: client, fwd: fwd, ops: []Operation{spRem("c1", 1, client[1:3], true)}},
		spStep{client: client, fwd: fwd},
		spStep{client: client, fwd: client})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts)
}

// A removal ends when one of its items is back in the forwarded body, also when the host now removes only
// another item with a new change.
func TestAPartlyRestoredRemovalEnds(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	ts, res := spSession(
		spStep{client: client, fwd: []spItem{client[0], client[3]}, ops: []Operation{spRem("c1", 1, client[1:3], true)}},
		spStep{client: client, fwd: []spItem{client[0], client[1], client[3]}, ops: []Operation{spRem("c2", 2, client[2:3], true)}},
		spStep{client: client, fwd: []spItem{client[0], client[1], client[3]}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "c2")
}

// A removal still applies while none of its items is in the forwarded body, and a later summary starts at
// the same index.
func TestARemovalStaysWhileItsItemsAreGone(t *testing.T) {
	quiet(t)
	client := spItems("m", 5, 1000)
	rm := spRem("c1", 1, client[1:2], true)
	fwd1 := []spItem{client[0], client[2], client[3], client[4]}
	sum := spItem{"s2", 100}
	sm := spSum("c2", 1, client[2:4], sum, true)
	ts, res := spSession(
		spStep{client: client, fwd: fwd1, ops: []Operation{rm}},
		spStep{client: client, fwd: []spItem{client[0], sum, client[4]}, ops: []Operation{sm}},
		spStep{client: client, fwd: []spItem{client[0], sum, client[4]}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "c1", "c2")
}

// accountant#204: a summary that starts at the first item after a pure insertion did not end the insertion.
func TestASummaryRightAfterAnInsertionKeepsIt(t *testing.T) {
	quiet(t)
	client := []spItem{{"m0", 4276}, {"m1", 2750}, {"m2", 1369}}
	ins := []spItem{{"x0", 922}, {"x1", 922}, {"x2", 922}}
	sum := spItem{"s2", 158}
	f1 := []spItem{client[0], client[1], ins[0], ins[1], ins[2], client[2]}
	f2 := []spItem{client[0], client[1], ins[0], ins[1], ins[2], sum}
	for _, fp := range []bool{false, true} {
		ts, res := spSession(
			spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 2, ins, fp)}},
			spStep{client: client, fwd: f2, ops: []Operation{spSum("c2", 5, client[2:], sum, fp)}},
			spStep{client: client, fwd: f2})
		if fp {
			for _, r := range res {
				noChecks(t, r)
			}
			wantActive(t, ts, "c1", "c2")
		} else if !spHasChecks(res[1]) {
			t.Fatalf("without hashes the insertion used to end; Checks = %+v", res[1].Checks)
		}
	}
}

// accountant#205: the host stops a 1-hour relabel on an item that a new summary replaces. The summary read the item
// without the relabel, and its list of sizes shows it. The relabel on the item at the end is new and read.
func TestAStoppedRelabelInsideASummaryEnds(t *testing.T) {
	quiet(t)
	m2, m2r := spItem{"m2", 4295}, spItem{"m2", 4306}
	c1 := []spItem{{"m0", 1480}, {"m1", 2001}, m2}
	c2 := append(slices.Clone(c1), spItem{"m3", 2402}, spItem{"m4", 3110})
	m4r := spItem{"m4", 3121}
	sum := spItem{"s5", 191}
	read := []spItem{m2, c2[3], m4r}
	rl4 := spInPlace("rl-m4", 4, c2[4], m4r, "1h")
	rl4.BeforeHash = spHash("m4")
	rl4.AfterHash = rl4.BeforeHash
	rl2 := spInPlace("rl-m2", 2, m2, m2r, "1h")
	rl2.AfterHash = rl2.BeforeHash
	sm := spSum("c5", 2, read, sum, true)
	bp := bps5(msg(4))
	_ = bp
	ts, res := spSession(
		spStep{client: c1, fwd: []spItem{c1[0], c1[1], m2r}, ops: []Operation{rl2}},
		spStep{client: c2, fwd: []spItem{c1[0], c1[1], sum}, ops: []Operation{rl4, sm}},
		spStep{client: c2, fwd: []spItem{c1[0], c1[1], sum}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "rl-m4", "c5")
}

// A carried relabel inside a summary stays when the summary read it.
func TestARelabelThatTheSummaryReadStays(t *testing.T) {
	quiet(t)
	m1, m1r := spItem{"m1", 2000}, spItem{"m1", 2011}
	c := []spItem{{"m0", 1000}, m1, {"m2", 1000}}
	rl := spInPlace("rl-m1", 1, m1, m1r, "1h")
	rl.AfterHash = rl.BeforeHash
	sum := spItem{"s2", 100}
	sm := spSum("c2", 0, []spItem{c[0], m1r}, sum, true)
	ts, res := spSession(
		spStep{client: c, fwd: []spItem{c[0], m1r, c[2]}, ops: []Operation{rl}},
		spStep{client: c, fwd: []spItem{sum, c[2]}, ops: []Operation{rl, sm}},
		spStep{client: c, fwd: []spItem{sum, c[2]}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "rl-m1", "c2")
}

// A summary of a summary: the second reads the output of the first. The first is not ended when its output is
// not in the forwarded body, and it ends when the second stops and the output is gone.
func TestASummaryOfASummaryKeepsTheFirst(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	a := spItem{"sa", 200}
	b := spItem{"sb", 100}
	opA := spSum("ca", 0, client[:2], a, true)
	opB := spSum("cb", 0, []spItem{a, client[2]}, b, true)
	f1 := []spItem{a, client[2], client[3]}
	f2 := []spItem{b, client[3]}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{opA}},
		spStep{client: client, fwd: f2, ops: []Operation{opB}},
		spStep{client: client, fwd: f2},
		spStep{client: client, fwd: f1}, // the host stops the second summary: the first applies again
		spStep{client: client, fwd: client})
	for i, r := range res[:4] {
		if spHasChecks(r) {
			t.Fatalf("request %d: Checks = %+v", i, r.Checks)
		}
	}
	if spHasChecks(res[4]) {
		t.Fatalf("request 4: Checks = %+v", res[4].Checks)
	}
	wantActive(t, ts)
}

func TestASummaryOfASummaryStaysActiveWhileTheSecondApplies(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	a, b := spItem{"sa", 200}, spItem{"sb", 100}
	f1 := []spItem{a, client[2], client[3]}
	f2 := []spItem{b, client[3]}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{spSum("ca", 0, client[:2], a, true)}},
		spStep{client: client, fwd: f2, ops: []Operation{spSum("cb", 0, []spItem{a, client[2]}, b, true)}},
		spStep{client: client, fwd: f2},
		spStep{client: client, fwd: f2})
	for i, r := range res {
		if spHasChecks(r) {
			t.Fatalf("request %d: Checks = %+v", i, r.Checks)
		}
	}
	wantActive(t, ts, "ca", "cb")
}

// A summary that read a part of an insertion: the insertion keeps the rest of its run.
func TestAPartlyConsumedInsertionRunStays(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	ins := []spItem{{"x0", 500}, {"x1", 500}, {"x2", 500}}
	sum := spItem{"s2", 100}
	f1 := []spItem{client[0], ins[0], ins[1], ins[2], client[1], client[2]}
	f2 := []spItem{client[0], sum, ins[2], client[1], client[2]}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 1, ins, true)}},
		spStep{client: client, fwd: f2, ops: []Operation{spSum("c2", 1, ins[:2], sum, true)}},
		spStep{client: client, fwd: f2})
	for i, r := range res {
		if spHasChecks(r) {
			t.Fatalf("request %d: Checks = %+v", i, r.Checks)
		}
	}
	wantActive(t, ts, "c1", "c2")
}

// A duplicate: the inserted item is a copy of a client item. Presence in the forwarded body proves nothing,
// so the old rules decide and the result is the one without hashes.
func TestADuplicateItemKeepsTheOldRules(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	ins := []spItem{client[2]} // the same bytes as m2
	f1 := []spItem{client[0], client[1], ins[0], client[2]}
	run := func(fp bool) string {
		_, res := spSession(
			spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 2, ins, fp)}},
			spStep{client: client, fwd: client}, // stopped: the copy is gone, m2 stays
			spStep{client: client, fwd: client})
		return resultsJSON(t, res)
	}
	if run(true) != run(false) {
		t.Fatal("a duplicate item: the result with hashes differs from the result without")
	}
}

// A list with the wrong length, a zero hash or a wrong sum is not set. The result is the one with that list
// left out, and the other lists still work.
func TestAWrongListIsNotSet(t *testing.T) {
	quiet(t)
	client := []spItem{{"m0", 3287}, {"m1", 1968}}
	sum := spItem{"s1", 150}
	for _, c := range []struct {
		name  string
		bad   func(*Operation)
		strip func(*Operation)
	}{
		{"inserted too long", func(o *Operation) { o.InsertedHashes = append(o.InsertedHashes, 7) }, func(o *Operation) { o.InsertedHashes = nil }},
		{"inserted zero", func(o *Operation) { o.InsertedHashes = []uint64{0} }, func(o *Operation) { o.InsertedHashes = nil }},
		{"removed too short", func(o *Operation) { o.RemovedHashes = o.RemovedHashes[:1] }, func(o *Operation) { o.RemovedHashes = nil }},
		{"removed zero", func(o *Operation) { o.RemovedHashes[1] = 0 }, func(o *Operation) { o.RemovedHashes = nil }},
		{"sizes too short", func(o *Operation) { o.RemovedSizes = o.RemovedSizes[:1] }, func(o *Operation) { o.RemovedSizes = nil }},
		{"sizes wrong sum", func(o *Operation) { o.RemovedSizes[0]++ }, func(o *Operation) { o.RemovedSizes = nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := func(mut func(*Operation)) string {
				op := spSum("c1", 0, client, sum, true)
				mut(&op)
				_, res := spSession(
					spStep{client: client, fwd: []spItem{sum}, ops: []Operation{op}},
					spStep{client: client, fwd: client}) // the host stops the summary
				return resultsJSON(t, res)
			}
			if run(c.bad) != run(c.strip) {
				t.Fatal("a bad list changed the result: it must act as if it were not set")
			}
		})
	}
}

// The accessors set a list only when it is well-formed.
func TestSpliceListAccessors(t *testing.T) {
	client := []spItem{{"m0", 3287}, {"m1", 1968}}
	op := spSum("c1", 0, client, spItem{"s1", 150}, true)
	if op.insertedHashes() == nil || op.removedHashes() == nil || op.removedSizes() == nil {
		t.Fatal("a well-formed splice must keep its lists")
	}
	for name, mut := range map[string]func(*Operation){
		"inserted length": func(o *Operation) { o.InsertedHashes = append(o.InsertedHashes, 1) },
		"inserted zero":   func(o *Operation) { o.InsertedHashes[0] = 0 },
		"removed length":  func(o *Operation) { o.RemovedHashes = o.RemovedHashes[:1] },
		"removed zero":    func(o *Operation) { o.RemovedHashes[0] = 0 },
		"sizes length":    func(o *Operation) { o.RemovedSizes = o.RemovedSizes[:1] },
		"sizes sum":       func(o *Operation) { o.RemovedSizes[0] += 1 },
		"sizes negative":  func(o *Operation) { o.RemovedSizes[0] = -3287; o.RemovedSizes[1] = 3287 + 1968 },
		"dry run":         func(o *Operation) { o.DryRun = true },
		"no splice":       func(o *Operation) { o.MessageSplice = nil },
	} {
		o := spSum("c1", 0, client, spItem{"s1", 150}, true)
		mut(&o)
		ins, rem, sz := o.insertedHashes(), o.removedHashes(), o.removedSizes()
		switch {
		case name == "dry run" || name == "no splice":
			if ins != nil || rem != nil || sz != nil {
				t.Errorf("%s: every list must be unset", name)
			}
		case name[:3] == "ins":
			if ins != nil || rem == nil || sz == nil {
				t.Errorf("%s: only InsertedHashes must be unset", name)
			}
		case name[:3] == "rem":
			if rem != nil || ins == nil {
				t.Errorf("%s: only RemovedHashes must be unset", name)
			}
		default:
			if sz != nil || ins == nil || rem == nil {
				t.Errorf("%s: only RemovedSizes must be unset", name)
			}
		}
	}
}

// The host stops a summary and, in the same request, adds a change on an item after the old range. The change
// was placed through the summary, one item too far, and ended on the next request. An ended splice is no
// longer counted when the reported changes are placed.
func TestAChangeReportedWithAStoppedSummaryIsPlacedWithoutIt(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	sum := spItem{"s1", 150}
	small := spItem{"m3", 400}
	ts, res := spSession(
		spStep{client: client, fwd: []spItem{sum, client[2], client[3]}, ops: []Operation{spSum("c1", 0, client[:2], sum, true)}},
		spStep{client: client, fwd: []spItem{client[0], client[1], client[2], small}, ops: []Operation{spInPlace("c2", 3, client[3], small, "")}},
		spStep{client: client, fwd: []spItem{client[0], client[1], client[2], small}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "c2")
}

// A later change took an item as its input that a removal removed. The removal did not remove it.
func TestARemovalEndsWhenALaterChangeTakesItsItem(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	small := spItem{"m1", 300}
	ts, res := spSession(
		spStep{client: client, fwd: []spItem{client[0], client[2]}, ops: []Operation{spRem("c1", 1, client[1:2], true)}},
		spStep{client: client, fwd: []spItem{client[0], small, client[2]}, ops: []Operation{spInPlace("c2", 1, client[1], small, "")}},
		spStep{client: client, fwd: []spItem{client[0], small, client[2]}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "c2")
}

// A change on an inserted item. Its hash is a link of the insertion's slot, so the run holds while the
// change applies, and the change ends with the insertion.
func TestAChangeOnAnInsertedItemKeepsTheInsertion(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	ins := []spItem{{"x0", 600}, {"x1", 700}}
	small := spItem{"x1/c2", 300}
	f1 := []spItem{client[0], ins[0], ins[1], client[1], client[2]}
	f2 := []spItem{client[0], ins[0], small, client[1], client[2]}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 1, ins, true)}},
		spStep{client: client, fwd: f2, ops: []Operation{spIns("c1", 1, ins, true), spInPlace("c2", 2, ins[1], small, "")}},
		spStep{client: client, fwd: f2},
		spStep{client: client, fwd: client}) // both stop
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts)
}

// A summary that read the whole run of an insertion keeps the insertion, although none of its items is in the
// forwarded body.
func TestAnInsertionReadWholeByASummaryStays(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	ins := []spItem{{"x0", 500}, {"x1", 500}}
	sum := spItem{"s2", 100}
	f1 := []spItem{client[0], ins[0], ins[1], client[1], client[2]}
	f2 := []spItem{client[0], sum, client[1], client[2]}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 1, ins, true)}},
		spStep{client: client, fwd: f2, ops: []Operation{spSum("c2", 1, ins, sum, true)}},
		spStep{client: client, fwd: f2})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "c1", "c2")
}

// A forwarded body without PosHash.Item keeps the old rules, also when the lists are set.
func TestListsAreIgnoredWithoutItemHashesInTheBody(t *testing.T) {
	quiet(t)
	client := []spItem{{"m0", 3287}, {"m1", 1968}}
	sum := spItem{"s1", 150}
	run := func(items bool) string {
		ts := NewTrackers()
		var out []Result
		for i, st := range []spStep{
			{client: client, fwd: []spItem{sum}, ops: []Operation{spSum("c1", 0, client, sum, true)}},
			{client: client, fwd: client}} {
			r := ts.BeginRequest(RequestMeta{RequestID: "r" + itoa(i), Session: "s1", At: t0.Add(timeStep(i))}, spBody(st.client), nil)
			for _, op := range st.ops {
				r.Add(op)
			}
			fb := spBody(st.fwd)
			if !items {
				for j := range fb.Pos {
					fb.Pos[j].Item = 0
				}
			}
			r.EndRequest(Thread{ID: "main"}, fb, nil, EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact})
			out = append(out, r.Compute(Usage{Input: spBytes(st.fwd)}))
		}
		return resultsJSON(t, out)
	}
	if run(true) == run(false) {
		t.Fatal("the lists must change the result when the body has item hashes")
	}
	var plain []Result
	_, plain = spSession(
		spStep{client: client, fwd: []spItem{sum}, ops: []Operation{spSum("c1", 0, client, sum, false)}},
		spStep{client: client, fwd: client})
	if run(false) != resultsJSON(t, plain) {
		t.Fatal("with no item hashes in the body the result must be the one without lists")
	}
}

// The lists name what a summary read. Two changes of a part of an item (so no one item to hash) shrink one item and grow another by the same
// number of bytes, so the summary reads as many bytes as the client sent. The size guess reads that as "the
// summary saw the client's own items" and ends both changes. The lists show that it saw the changed items.
func TestTheListsTellWhatASummaryRead(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	small, big := spItem{"m0c1", 700}, spItem{"m1c2", 1300}
	sum := spItem{"s", 100}
	span := func(id string, at, before, after int) Operation {
		return Operation{ID: "o-" + id, Kind: KindRewrite, Operator: "op." + id, ChangeID: id, At: msg(at),
			SizeBefore: Size{Bytes: before}, SizeAfter: Size{Bytes: after},
			Spans: []Span{{Section: SectionMessages, From: at, To: at, SizeBefore: Size{Bytes: before}, SizeAfter: Size{Bytes: after}}}}
	}
	c1, c2 := span("c1", 0, 1000, 700), span("c2", 1, 1000, 1300)
	f1 := []spItem{small, big, client[2]}
	f2 := []spItem{sum, client[2]}
	for _, fp := range []bool{false, true} {
		ts, res := spSession(
			spStep{client: client, fwd: f1, ops: []Operation{c1, c2}},
			spStep{client: client, fwd: f2, ops: []Operation{spSum("c3", 0, []spItem{small, big}, sum, fp)}},
			spStep{client: client, fwd: f2})
		if fp {
			for _, r := range res {
				noChecks(t, r)
			}
			wantActive(t, ts, "c1", "c2", "c3")
		} else if got := spSort(activeIDs(ts)); !slices.Equal(got, []string{"c3"}) {
			t.Fatalf("without lists the size guess used to end both changes: Active = %v, want [c3]", got)
		}
	}
}

// Without a splice list in the request, a relabel at the slot of an insertion keeps the step 1 rules: the item hash
// does not place it. Here the host stopped the relabel and the library keeps it, as the size rules decide.
func TestARelabelIsNotPlacedByHashWithoutASpliceList(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	x := spItem{"x0", 500}
	xr := spItem{"x0", 511}
	rl := spInPlace("rl", 2, x, xr, "1h")
	rl.AfterHash = rl.BeforeHash
	f1 := []spItem{client[0], client[1], xr, client[2]}
	f2 := []spItem{client[0], client[1], x, client[2]}
	ts, _ := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 2, []spItem{x}, false), rl}, cbp: bps5(msg(2)), fbp: []Breakpoint{{Pos: msg(2), TTL: "1h"}}},
		spStep{client: client, fwd: f2, cbp: bps5(msg(2)), fbp: bps5(msg(2))})
	wantActive(t, ts, "c1", "rl")
}

// stripLists returns a copy of op without the three lists.
func stripLists(op Operation) Operation {
	op.InsertedHashes, op.RemovedHashes, op.RemovedSizes = nil, nil, nil
	return op
}

// round1 of accountant#218, finding 1: a host that sends the lists but no item hashes in the bodies keeps the old
// rules. The shrink inside the summary was kept by the size route of readOf, and both stopped.
func TestListsWithoutBodyItemHashesKeepTheOldRulesForAChangeInsideARange(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	small := spItem{"m1", 400}
	sum := spItem{"s", 100}
	shrink := Operation{ID: "o-c1", Kind: KindRewrite, Operator: "op.c1", ChangeID: "c1", At: msg(1), SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 400}}
	run := func(strip bool) (string, []string) {
		sm := spSum("c2", 0, []spItem{client[0], small}, sum, true)
		if strip {
			sm = stripLists(sm)
		}
		ts, res := spSession(
			spStep{client: client, fwd: []spItem{client[0], small, client[2]}, ops: []Operation{shrink}, noClientItems: true, noFwdItems: true},
			spStep{client: client, fwd: []spItem{sum, client[2]}, ops: []Operation{sm}, noClientItems: true, noFwdItems: true},
			spStep{client: client, fwd: client, noClientItems: true, noFwdItems: true})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(false)
	wantR, wantA := run(true)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("with no item hashes in the bodies the lists must change nothing: Active %v, want %v", gotA, wantA)
	}
}

// round1, finding 2: a reader that is not proven applied does not prove that a change inside its range was read.
// The summary's output has the hash of a client message (a duplicate), so its verdict is unknown. The host stops the
// summary and the shrink inside its range. The old rules decide.
func TestAnUnprovenReaderLeavesAChangeToTheOldRules(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	small := spItem{"m1/c1", 400}
	sum := spItem{"m3", 150} // the same text as client message 3: a duplicate hash
	shrink := spInPlace("c1", 1, client[1], small, "")
	run := func(strip bool) (string, []string) {
		sm := spSum("c2", 0, []spItem{client[0], small}, sum, true)
		if strip {
			sm = stripLists(sm)
		}
		ts, res := spSession(
			spStep{client: client, fwd: []spItem{client[0], small, client[2], client[3]}, ops: []Operation{shrink}},
			spStep{client: client, fwd: []spItem{sum, client[2], client[3]}, ops: []Operation{sm}},
			spStep{client: client, fwd: client})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(false)
	wantR, wantA := run(true)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("an unproven reader changed the result: Active %v, want %v", gotA, wantA)
	}
}

// round1, finding 3: the lists decide who read whom only when both are there. With hashes alone, a relabel inside the
// range of the summary (same hash, 11 more bytes) must not read as "the summary saw the client's own items".
func TestHashesAloneDoNotSayThatASummarySawTheClientItems(t *testing.T) {
	quiet(t)
	m1, m1r := spItem{"m1", 1000}, spItem{"m1", 1011}
	c := []spItem{{"m0", 1000}, m1, {"m2", 1000}}
	rl := spInPlace("rl", 1, m1, m1r, "1h")
	rl.AfterHash = rl.BeforeHash
	sum := spItem{"s", 100}
	sm := spSum("c2", 0, []spItem{c[0], m1r}, sum, true)
	sm.RemovedSizes = nil // hashes only
	ts, res := spSession(
		spStep{client: c, fwd: []spItem{c[0], m1r, c[2]}, ops: []Operation{rl}},
		spStep{client: c, fwd: []spItem{sum, c[2]}, ops: []Operation{sm}},
		spStep{client: c, fwd: []spItem{sum, c[2]}})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "rl", "c2")
}

// round2, finding 1: a client body without item hashes keeps the old rules for a relabel at an insertion slot, also
// when a splice carries its list.
func TestARelabelAtAnInsertionSlotKeepsTheOldRulesWithoutClientItemHashes(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	x, xr := spItem{"x0", 500}, spItem{"x0", 511}
	rl := spInPlace("rl", 2, x, xr, "1h")
	rl.AfterHash = rl.BeforeHash
	f1 := []spItem{client[0], client[1], xr, client[2]}
	f2 := []spItem{client[0], client[1], x, client[2]}
	run := func(strip bool) (string, []string) {
		ins := spIns("c1", 2, []spItem{x}, true)
		if strip {
			ins = stripLists(ins)
		}
		ts, res := spSession(
			spStep{client: client, fwd: f1, ops: []Operation{ins, rl}, noClientItems: true, cbp: bps5(msg(2)), fbp: []Breakpoint{{Pos: msg(2), TTL: "1h"}}},
			spStep{client: client, fwd: f2, noClientItems: true, cbp: bps5(msg(2)), fbp: bps5(msg(2))})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(false)
	wantR, wantA := run(true)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("a client body without item hashes must keep the old rules: Active %v, want %v", gotA, wantA)
	}
}

// A change of a part of the same item (Spans) moves the size, so the sum of the changes that a summary read is
// unknown, and the size route must not decide a relabel on it. Here the host applied a span change (-11) and a
// relabel (+11) on one item. The summary read the item at its client size. The relabel was read.
func TestASpanChangeOnTheSameItemMakesTheSizeSumUnknown(t *testing.T) {
	quiet(t)
	c := spItems("m", 3, 1000)
	z := spInPlace("z", 0, c[0], spItem{"m0", 800}, "")
	z.BeforeHash, z.AfterHash = 0, 0
	y := Operation{ID: "o-y", Kind: KindRewrite, Operator: "op.y", ChangeID: "y", At: msg(1), SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 989},
		Spans: []Span{{Section: SectionMessages, From: 1, To: 1, SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 989}}}}
	rl := spInPlace("rl", 1, spItem{"m1", 989}, spItem{"m1", 1000}, "1h")
	rl.BeforeHash, rl.AfterHash = 0, 0
	sum := spItem{"s", 100}
	sm := spSum("c3", 0, []spItem{{"m0", 800}, {"m1", 1000}}, sum, true)
	ts, _ := spSession(
		spStep{client: c, fwd: []spItem{{"m0", 800}, {"m1", 1000}, c[2]}, ops: []Operation{z, y, rl}},
		spStep{client: c, fwd: []spItem{sum, c[2]}, ops: []Operation{sm}},
		spStep{client: c, fwd: []spItem{sum, c[2]}})
	wantActive(t, ts, "z", "y", "rl", "c3")
}

// round2, finding 1: a relabel on an inserted copy of a client message has the client's hash, and the mapped position
// holds the anchor, the client's own message. The hash gives no verdict then. A summary without lists read the copy with the
// relabel, so the relabel stays, although the forwarded body holds no mark at the client's message.
func TestARelabelOnAnInsertedCopyOfAClientItemGetsNoHashVerdict(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	copyItem, copyR := spItem{"m2", 500}, spItem{"m2", 511}
	rl := spInPlace("rl", 2, copyItem, copyR, "1h")
	rl.AfterHash = rl.BeforeHash
	sum := spItem{"s", 100}
	ts, _ := spSession(
		spStep{client: client, fwd: []spItem{client[0], client[1], copyR, client[2]}, ops: []Operation{spIns("c1", 2, []spItem{copyItem}, true), rl}},
		spStep{client: client, fwd: []spItem{client[0], client[1], sum, client[2]}, ops: []Operation{spSum("c2", 2, []spItem{copyR}, sum, false)}},
		spStep{client: client, fwd: []spItem{client[0], client[1], sum, client[2]}})
	wantActive(t, ts, "c1", "rl", "c2")
}

// round2 and round3 of accountant#218: the summary's output has the hash of client message 3, so the summary is not
// clean. It and the insertion that it read use the old rules only. The host stops both. The lists decide nothing: the
// result is the one without lists. (Round 2 asked for the insertion to end. Only the hashes could tell this case from
// the one where both apply, and they are the hashes that a duplicate makes ambiguous. See the next test.)
func TestAnUnprovenSummaryDoesNotKeepTheInsertionItRead(t *testing.T) {
	quiet(t)
	client := spItems("m", 4, 1000)
	x := spItem{"x0", 600}
	s := spItem{"m3", 150} // the same text as client message 3
	f1 := []spItem{client[0], x, client[1], client[2], client[3]}
	f2 := []spItem{client[0], s, client[1], client[2], client[3]}
	run := func(fp bool) (string, []string) {
		ts, res := spSession(
			spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 1, []spItem{x}, fp)}},
			spStep{client: client, fwd: f2, ops: []Operation{spSum("c2", 1, []spItem{x}, s, fp)}},
			spStep{client: client, fwd: client})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("a splice that is not clean must use the old rules: Active %v, want %v", gotA, wantA)
	}
}

// round2: every hash of the chain is checked against the client body, not only the first. The relabel sits on an item
// that a shrink rewrote into a copy of client message 2. A summary without lists read that item. The only forwarded
// item with the hash is the client's own message 2, and it has no mark: that is no proof about the relabel.
func TestARelabelWhoseItemBecameACopyOfAClientItemGetsNoHashVerdict(t *testing.T) {
	quiet(t)
	c := spItems("m", 3, 1000)
	y := spInPlace("y", 1, c[1], spItem{"m2", 800}, "")
	rl := spInPlace("rl", 1, spItem{"m2", 800}, spItem{"m2", 811}, "1h")
	rl.AfterHash = rl.BeforeHash
	x := spItem{"x", 100}
	sum := spItem{"s", 100}
	ts, _ := spSession(
		spStep{client: c, fwd: []spItem{c[0], {"m2", 811}, c[2]}, ops: []Operation{y, rl, spIns("c9", 3, []spItem{x}, true)}},
		spStep{client: c, fwd: []spItem{c[0], sum, c[2], x}, ops: []Operation{spSum("c2", 1, []spItem{{"m2", 811}}, sum, false)}},
		spStep{client: c, fwd: []spItem{c[0], sum, c[2], x}})
	wantActive(t, ts, "y", "rl", "c9", "c2")
}

// round2: a summary read an inserted copy of a client message, with the size that the relabel had before. The relabel is
// on the client's own message, which is still forwarded with its mark. A hash that an inserted item shares with a client
// message gives no verdict on the relabel.
func TestASummaryThatReadACopyDoesNotEndTheRelabelOfTheClientItem(t *testing.T) {
	quiet(t)
	c := spItems("m", 3, 1000)
	c[0] = spItem{"m0", 1200} // not the size of the copy
	m1r := spItem{"m1", 1011}
	rl := spInPlace("rl", 2, c[1], m1r, "1h")
	rl.AfterHash = rl.BeforeHash
	cp := spItem{"m1", 1000} // an inserted copy of client message 1
	sum := spItem{"s", 100}
	ts, _ := spSession(
		spStep{client: c, fwd: []spItem{cp, c[0], m1r, c[2]}, ops: []Operation{spIns("c1", 0, []spItem{cp}, true), rl}, fbp: []Breakpoint{{Pos: msg(2), TTL: "1h"}}},
		spStep{client: c, fwd: []spItem{sum, c[0], m1r, c[2]}, ops: []Operation{spSum("c2", 0, []spItem{cp}, sum, true)}, fbp: []Breakpoint{{Pos: msg(2), TTL: "1h"}}},
		spStep{client: c, fwd: []spItem{sum, c[0], m1r, c[2]}, fbp: []Breakpoint{{Pos: msg(2), TTL: "1h"}}})
	got := spSort(activeIDs(ts))
	if !slices.Contains(got, "rl") {
		t.Fatalf("Active = %v: the relabel of the client's own message must stay", got)
	}
}

// round3 of accountant#218, finding 1: the mirror of the stopped variant. The summary's output has the hash of client
// message 2, so the summary is not clean. The host keeps both applied. The insertion that the summary read must stay:
// with no list for the summary, the old rules keep it, as without lists.
func TestAnUnprovenSummaryDoesNotEndTheInsertionItReadWhenBothApply(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	x := spItem{"x0", 600}
	s := spItem{"m2", 150} // the same text as client message 2
	f1 := []spItem{client[0], x, client[1], client[2]}
	f2 := []spItem{client[0], s, client[1], client[2]}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{spIns("c1", 1, []spItem{x}, true)}},
		spStep{client: client, fwd: f2, ops: []Operation{spSum("c2", 1, []spItem{x}, s, true)}},
		spStep{client: client, fwd: f2},
		spStep{client: client, fwd: f2})
	for i, r := range res {
		if spHasChecks(r) {
			t.Fatalf("request %d: Checks = %+v", i, r.Checks)
		}
	}
	wantActive(t, ts, "c1", "c2")
}

// round3: a removal whose hash is also the hash of another client message is not clean. The copy that stays in the
// forwarded body is not a sign that the removal ended.
func TestARemovalWithAHashThatTheClientHasTwiceKeepsTheOldRules(t *testing.T) {
	quiet(t)
	a, b := spItem{"a", 1000}, spItem{"b", 1000}
	client := []spItem{a, b, a}
	f := []spItem{b, a}
	run := func(fp bool) (string, []string) {
		ts, res := spSession(
			spStep{client: client, fwd: f, ops: []Operation{spRem("c1", 0, client[:1], fp)}},
			spStep{client: client, fwd: f},
			spStep{client: client, fwd: f})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) || !slices.Contains(gotA, "c1") {
		t.Fatalf("a removal with a duplicate hash must use the old rules (and stay): Active %v, want %v", gotA, wantA)
	}
}

// round4, finding 1 (reviewer 1): two splices that insert the same hash both name 2 items. The summary's output has the
// bytes of the other splice's item. The host stops the summary and the shrink inside its range and keeps the
// insertion. The lists must change nothing: the old rules end the summary and the shrink.
func TestTwoSplicesThatInsertTheSameHashUseTheOldRules(t *testing.T) {
	quiet(t)
	c := spItems("m", 3, 1000)
	small := spItem{"m1", 400}
	y, s := spItem{"y", 600}, spItem{"y", 150}
	k := spInPlace("k", 1, c[1], small, "")
	run := func(fp bool) (string, []string) {
		ts, res := spSession(
			spStep{client: c, fwd: []spItem{c[0], small, c[2]}, ops: []Operation{k}},
			spStep{client: c, fwd: []spItem{c[0], s, y, c[2]}, ops: []Operation{spIns("c3", 2, []spItem{y}, fp), spSum("c2", 1, []spItem{small}, s, fp)}},
			spStep{client: c, fwd: []spItem{c[0], c[1], y, c[2]}})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("two splices with one inserted hash must use the old rules: Active %v, want %v", gotA, wantA)
	}
	if slices.Contains(gotA, "k") {
		t.Fatalf("Active = %v: the stopped shrink k must end", gotA)
	}
}

// round4, finding 2 (reviewer 2): the lists are all or nothing. A summary with lists reads a copy of client message 2
// that an insertion without lists made. The host still applies the relabel on the client's message 2. With a splice
// without lists in the thread, the list rules are off for the whole request: the result is the one without lists.
func TestASpliceWithoutListsTurnsTheListRulesOff(t *testing.T) {
	quiet(t)
	c := spItems("m", 3, 1000)
	m2r := spItem{"m2", 1011}
	rl := spInPlace("rl", 2, c[2], m2r, "1h")
	rl.AfterHash = rl.BeforeHash
	cp := spItem{"m2", 1000}
	s := spItem{"s", 100}
	run := func(fp bool) (string, []string) {
		bp := func(i int) []Breakpoint { return []Breakpoint{{Pos: msg(i), TTL: "1h"}} }
		ts, res := spSession(
			spStep{client: c, fwd: []spItem{c[0], c[1], m2r}, ops: []Operation{rl}, fbp: bp(2)},
			spStep{client: c, fwd: []spItem{c[0], c[1], s, m2r}, ops: []Operation{spIns("i", 2, []spItem{cp}, false), spSum("s", 2, []spItem{cp}, s, fp)}, fbp: bp(3)},
			spStep{client: c, fwd: []spItem{c[0], c[1], s, m2r}, fbp: bp(3)})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) || !slices.Contains(gotA, "rl") {
		t.Fatalf("a splice without lists must turn the list rules off: Active %v, want %v (rl must stay)", gotA, wantA)
	}
}

// accountant#248: an inserted hash that equals the AfterHash of an active in-place change on another item names
// 2 items, the same as a client message or another splice's insertion. Without the fix, markDirty missed this, so
// the summary's output could be confused with the in-place change's output and the splice fingerprint kept the
// summary applied on a wrong proof. The fix marks the summary dirty, which turns its lists off: the result is the
// one that the old rules (compute.go) give, same as with no lists at all. The old rules do not end the stopped
// summary in this shape either (see TestAStoppedSummaryEnds), so the sum and conservation checks still fail: the
// fix does not make the checks pass, it only makes the lists-on path agree with the lists-off path.
type dirtyCollisionShape struct {
	name   string
	client []spItem
	z, c   Operation
	f1, f2 []spItem
}

func TestASummaryDirtiedByAnInPlaceChangesOutputUsesTheOldRules(t *testing.T) {
	quiet(t)
	X := spItem{"X", 150}
	c3a := spItems("m", 3, 1000) // "summary of 1 item"
	c4 := spItems("m", 4, 1000)  // "summary of 2 items"
	c3b := spItems("m", 3, 1000) // "z before c's range"
	for _, shape := range []dirtyCollisionShape{
		{
			name:   "summary of 1 item",
			client: c3a,
			z:      spInPlace("z", 2, c3a[2], X, ""),
			c:      spSum("c", 0, []spItem{c3a[0]}, X, true),
			f1:     []spItem{X, c3a[1], X},
			f2:     []spItem{c3a[0], c3a[1], X},
		},
		{
			name:   "summary of 2 items",
			client: c4,
			z:      spInPlace("z", 3, c4[3], X, ""),
			c:      spSum("c", 0, c4[:2], X, true),
			f1:     []spItem{X, c4[2], X},
			f2:     append(slices.Clone(c4[:3]), X),
		},
		{
			name:   "z before c's range",
			client: c3b,
			z:      spInPlace("z", 0, c3b[0], X, ""),
			c:      spSum("c", 1, []spItem{c3b[1]}, X, true),
			f1:     []spItem{X, X, c3b[2]},
			f2:     []spItem{X, c3b[1], c3b[2]},
		},
	} {
		t.Run(shape.name, func(t *testing.T) {
			run := func(fp bool) (string, []string) {
				c := shape.c
				if !fp {
					c = stripLists(c)
				}
				// The host applies both changes, then stops the summary: it is not reported again, and the
				// in-place change is not reported again either (it carries over as active, accountant#248's
				// repro needs it active when markDirty runs on the second request).
				ts, res := spSession(
					spStep{client: shape.client, fwd: shape.f1, ops: []Operation{shape.z, c}},
					spStep{client: shape.client, fwd: shape.f2})
				return resultsJSON(t, res), spSort(activeIDs(ts))
			}
			gotR, gotA := run(true)
			wantR, wantA := run(false)
			if gotR != wantR || !slices.Equal(gotA, wantA) {
				t.Fatalf("a summary dirtied by an in-place change's output must use the old rules: Active %v, want %v", gotA, wantA)
			}
			if !slices.Equal(spSort(gotA), []string{"c", "z"}) {
				t.Fatalf("Active = %v, want [c z]: the old rules do not end the stopped summary in this shape either", gotA)
			}
			_, res := spSession(
				spStep{client: shape.client, fwd: shape.f1, ops: []Operation{shape.z, shape.c}},
				spStep{client: shape.client, fwd: shape.f2})
			if !spHasChecks(res[1]) {
				t.Fatalf("request 1: Checks = %+v, want the sum and conservation checks to fail, as without lists", res[1].Checks)
			}
		})
	}
}

// accountant#248: when the in-place change's output differs from the summary's output, there is no hash
// collision, so markDirty leaves the summary clean and the splice fingerprint still ends it correctly.
func TestASummaryWithADifferentOutputThanTheInPlaceChangeStillEnds(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	X, Y := spItem{"X", 150}, spItem{"Y", 150}
	z := spInPlace("z", 2, client[2], X, "")
	c := spSum("c", 0, []spItem{client[0]}, Y, true)
	f1 := []spItem{Y, client[1], X}
	f2 := []spItem{client[0], client[1], X}
	ts, res := spSession(
		spStep{client: client, fwd: f1, ops: []Operation{z, c}},
		spStep{client: client, fwd: f2})
	for _, r := range res {
		noChecks(t, r)
	}
	wantActive(t, ts, "z")
}

// accountant#248 round1 finding A (both reviewers), round2 finding 1 (reviewer 2): the collision also happens
// when the in-place change is reported on the very request that stops the splice, not only when it is
// carried as active. markDirty's afterH loop required it.active, so a reported-now change's AfterHash never
// joined afterH: the splice stayed clean and the splice fingerprint proved it applied on the reported
// change's output.
//
// Round2 finding 1 (reviewer 2): the Result JSON and the Active set of a summary do not fail without the
// fix here, because the summary's own position and size rules happen to end it either way in that shape.
// This version uses a pure insertion for c instead: a pure insertion's own fpApplied gates its ending
// directly (compute.go's forwardPositions, the "added content" branch: `!(it.fpApplied && ...MessageSplice
// != nil)`). With the fix, markDirty dirties c, spliceVerdict has nothing to prove (its lists are off) and
// fpApplied stays false, so the host stopping c ends it, same as TestAStoppedInsertionEnds. Without the
// fix, c stays clean, the fingerprint wrongly matches z's output against c's slot, fpApplied is wrongly set,
// and that exemption blocks the ending: c wrongly stays active. This is observable directly in the Active
// set (c is in it only without the fix), with no extra construction needed.
func TestASummaryDirtiedByAnInPlaceChangeReportedOnTheStoppingRequest(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	X := spItem{"X", 150}
	z := spInPlace("z", 2, client[2], X, "")
	c := spSum("c", 0, []spItem{client[0]}, X, true)
	f0 := []spItem{X, client[1], client[2]}
	f1 := []spItem{client[0], client[1], X}
	run := func(fp bool) (string, []string) {
		cc := c
		if !fp {
			cc = stripLists(c)
		}
		// Request 0 applies the summary. Request 1 stops it (c is not reported again) and, in the same
		// request, reports z for the first time: z is "active": false, not carried.
		ts, res := spSession(
			spStep{client: client, fwd: f0, ops: []Operation{cc}},
			spStep{client: client, fwd: f1, ops: []Operation{z}})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("a summary dirtied by a reported-now in-place change's output must use the old rules: Active %v, want %v", gotA, wantA)
	}
	if !slices.Equal(spSort(gotA), []string{"c", "z"}) {
		t.Fatalf("Active = %v, want [c z]: the old rules do not end the stopped summary in this shape either", gotA)
	}
	// Round2 finding 1 (reviewer 2): the Active set and Result JSON above do not fail without the fix (both
	// consumers of c's wrong "clean" state in this shape happen to agree either way; see the PR reply and
	// docs/testing.md). This is a direct, white-box check of the exact rule the fix changed: markDirty must
	// turn c dirty (listsOff) because z, reported this very request (not carried: it.active is false), has a
	// live AfterHash (X) in the forwarded body that c also claims to have inserted. Before c8fb616, afterH's
	// loop required it.active, so z never joined afterH and c stayed clean here.
	zItem, cItem := &item{op: z}, &item{op: c, active: true}
	cs := &calcState{items: []*item{zItem, cItem}, client: spBody(client), fwd: spBody([]spItem{client[0], client[1], X})}
	for j, it := range cs.items {
		if it.op.MessageSplice != nil {
			cs.splicers = append(cs.splicers, j)
		}
	}
	cs.markDirty()
	if !cItem.listsOff {
		t.Fatalf("markDirty must dirty c: a reported-now in-place change's AfterHash collided with c's InsertedHashes")
	}
}

// accountant#248 round1 finding B (reviewer 2): the collision reaches one chain link further. z1 (active,
// carried) first gave an item the hash X. z2 (reported now) rewrites that same item again, X -> Y. A summary
// c inserted X and the host stopped it: X is no longer in the forwarded body (the item now shows Y), so the
// bare-AfterHash check misses it, but chainFrom(X) includes Y, and Y is forwarded. markDirty must count that
// chain, or the splice fingerprint matches Y against c's slot and proves c applied.
func TestASummaryDirtiedByAChainedInPlaceChangeOutput(t *testing.T) {
	quiet(t)
	client := spItems("m", 3, 1000)
	X, Y := spItem{"X", 150}, spItem{"Y", 150}
	z1 := spInPlace("z1", 2, client[2], X, "")
	z2 := spInPlace("z2", 2, X, Y, "")
	c := spSum("c", 0, []spItem{client[0]}, X, true)
	f0 := []spItem{X, client[1], X}
	f1 := []spItem{client[0], client[1], Y}
	run := func(fp bool) (string, []string) {
		cc := c
		if !fp {
			cc = stripLists(c)
		}
		// Request 0 applies z1 and the summary. Request 1 stops the summary and reports z2, which chains
		// from z1's output (BeforeHash == X); z1 itself is not reported again, so it carries over as active.
		ts, res := spSession(
			spStep{client: client, fwd: f0, ops: []Operation{z1, cc}},
			spStep{client: client, fwd: f1, ops: []Operation{z2}})
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("a summary dirtied by a chained in-place change's output must use the old rules: Active %v, want %v", gotA, wantA)
	}
	if !slices.Equal(spSort(gotA), []string{"c", "z1", "z2"}) {
		t.Fatalf("Active = %v, want [c z1 z2]: the old rules do not end the stopped summary in this shape either", gotA)
	}
	// Round2 finding 1 (reviewer 2): as in the test above, the Active set and Result JSON here do not fail
	// without the fix (both consumers of c's wrong "clean" state happen to agree either way). This is a
	// direct, white-box check of the exact rule the fix changed: markDirty must turn c dirty (listsOff)
	// because z1's chain (chainFrom(X) = [X, Y], since z2 rewrites X to Y) has a live link (Y) in the
	// forwarded body, even though the bare AfterHash (X) is not. Before c8fb616, the check was the bare
	// slices.Contains(fwdH, op.AfterHash), which misses this.
	z1Item, z2Item, cItem := &item{op: z1, active: true}, &item{op: z2}, &item{op: c, active: true}
	cs := &calcState{items: []*item{z1Item, z2Item, cItem}, client: spBody(client), fwd: spBody([]spItem{client[0], client[1], Y})}
	for j, it := range cs.items {
		if it.op.MessageSplice != nil {
			cs.splicers = append(cs.splicers, j)
		}
	}
	cs.markDirty()
	if !cItem.listsOff {
		t.Fatalf("markDirty must dirty c: a chained in-place change's output collided with c's InsertedHashes")
	}
}

// round4: a pure removal without its RemovedHashes is a splice without lists. The lists are all or nothing, so the
// insertion with lists keeps the old rules too: a stopped insertion stays while another splice is active, as without
// lists.
func TestARemovalWithoutListsTurnsTheListRulesOff(t *testing.T) {
	quiet(t)
	client := spItems("m", 5, 1000)
	ins := []spItem{{"x0", 600}}
	fwd := []spItem{client[0], ins[0], client[1], client[3], client[4]}
	run := func(fp bool) (string, []string) {
		rm := spRem("c2", 2, client[2:3], true)
		rm.RemovedHashes, rm.RemovedSizes = nil, nil // a removal without lists
		if !fp {
			rm = stripLists(rm)
		}
		ts, res := spSession(
			spStep{client: client, fwd: fwd, ops: []Operation{spIns("c1", 1, ins, fp), rm}},
			spStep{client: client, fwd: []spItem{client[0], client[1], client[3], client[4]}}) // the host stops the insertion
		return resultsJSON(t, res), spSort(activeIDs(ts))
	}
	gotR, gotA := run(true)
	wantR, wantA := run(false)
	if gotR != wantR || !slices.Equal(gotA, wantA) {
		t.Fatalf("a splice without lists must turn the list rules off: Active %v, want %v", gotA, wantA)
	}
	if !slices.Contains(gotA, "c1") {
		t.Fatalf("Active = %v: the old rules keep the insertion while another splice is active", gotA)
	}
}
