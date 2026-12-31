package engine

import (
	"encoding/json"
	"os"
	"testing"
)

// The golden test of backward compatibility (accountant#200, Option B, step 2): a splice that carries none of the
// new lists gives exactly the result that the library gave before the fields existed. The scenarios use only
// the old fields. The golden file was first made from the code of origin/main, before the splice fingerprint and
// before the fix of accountant#149 (the scenarios hold no pure removal at the tail of the body). It was then
// regenerated at RulesVersion 3, and again at RulesVersion 4 (accountant#250): each time only the Version lines
// moved, no figure. Make it again only when the rules change on purpose: ACCT_UPDATE_GOLDEN=1, and read the diff.

type goldenRun struct {
	Results []Result
	Active  []string
}

func goldenScenarios() map[string]goldenRun {
	out := map[string]goldenRun{}
	add := func(name string, steps ...spStep) {
		ts, res := spSession(steps...)
		out[name] = goldenRun{Results: res, Active: spSort(activeIDs(ts))}
	}
	op := func(id string, at, before, after int, sp *MessageSplice) Operation {
		return Operation{ID: "o-" + id, Kind: KindRewrite, Operator: "op." + id, ChangeID: id, At: msg(at),
			SizeBefore: Size{Bytes: before}, SizeAfter: Size{Bytes: after}, MessageSplice: sp}
	}
	c4 := spItems("m", 4, 1000)
	c3 := spItems("m", 3, 1000)
	sum := spItem{"s", 150}
	// a summary, carried, then stopped
	add("summary-carried-then-stopped",
		spStep{client: c4, fwd: []spItem{sum, c4[2], c4[3]}, ops: []Operation{op("c1", 0, 2000, 150, &MessageSplice{At: 0, Removed: 2, Inserted: 1})}},
		spStep{client: c4, fwd: []spItem{sum, c4[2], c4[3]}},
		spStep{client: c4, fwd: c4})
	// a pure insertion, carried, then stopped
	ins := []spItem{{"x0", 600}, {"x1", 700}}
	fi := []spItem{c3[0], ins[0], ins[1], c3[1], c3[2]}
	add("insertion-carried-then-stopped",
		spStep{client: c3, fwd: fi, ops: []Operation{op("c1", 1, 0, 1300, &MessageSplice{At: 1, Inserted: 2})}},
		spStep{client: c3, fwd: fi},
		spStep{client: c3, fwd: c3})
	// accountant#204: a summary right after an insertion
	f2 := []spItem{c3[0], ins[0], ins[1], sum, c3[2]}
	add("insertion-then-summary",
		spStep{client: c3, fwd: fi, ops: []Operation{op("c1", 1, 0, 1300, &MessageSplice{At: 1, Inserted: 2})}},
		spStep{client: c3, fwd: f2, ops: []Operation{op("c2", 3, 1000, 150, &MessageSplice{At: 3, Removed: 1, Inserted: 1})}},
		spStep{client: c3, fwd: f2})
	// a pure removal in the middle, carried
	add("removal-middle-carried",
		spStep{client: c4, fwd: []spItem{c4[0], c4[3]}, ops: []Operation{op("c1", 1, 2000, 0, &MessageSplice{At: 1, Removed: 2})}},
		spStep{client: c4, fwd: []spItem{c4[0], c4[3]}},
		spStep{client: c4, fwd: c4})
	// a summary of a summary
	a, b := spItem{"sa", 200}, spItem{"sb", 100}
	add("summary-of-summary",
		spStep{client: c4, fwd: []spItem{a, c4[2], c4[3]}, ops: []Operation{op("ca", 0, 2000, 200, &MessageSplice{At: 0, Removed: 2, Inserted: 1})}},
		spStep{client: c4, fwd: []spItem{b, c4[3]}, ops: []Operation{op("cb", 0, 1200, 100, &MessageSplice{At: 0, Removed: 2, Inserted: 1})}},
		spStep{client: c4, fwd: []spItem{b, c4[3]}})
	// an in-place shrink, with and without a summary over it
	small := spItem{"m1", 400}
	add("shrink-then-summary",
		spStep{client: c4, fwd: []spItem{c4[0], small, c4[2], c4[3]}, ops: []Operation{op("c1", 1, 1000, 400, nil)}},
		spStep{client: c4, fwd: []spItem{c4[0], sum, c4[3]}, ops: []Operation{op("c1", 1, 1000, 400, nil), op("c2", 1, 1400, 150, &MessageSplice{At: 1, Removed: 2, Inserted: 1})}},
		spStep{client: c4, fwd: []spItem{c4[0], sum, c4[3]}})
	// accountant#205: a relabel stopped inside a summarized range
	rl := spItem{"m1", 1011}
	add("relabel-stopped-in-summary",
		spStep{client: c4, fwd: []spItem{c4[0], rl, c4[2], c4[3]}, ops: []Operation{op("rl1", 1, 1000, 1011, nil)}},
		spStep{client: c4, fwd: []spItem{c4[0], sum, c4[3]}, ops: []Operation{op("c2", 1, 2000, 150, &MessageSplice{At: 1, Removed: 2, Inserted: 1})}},
		spStep{client: c4, fwd: []spItem{c4[0], sum, c4[3]}})
	// accountant#198: a change on an inserted item
	fs := []spItem{c3[0], ins[0], {"x1", 300}, c3[1], c3[2]}
	add("change-on-inserted-item",
		spStep{client: c3, fwd: fi, ops: []Operation{op("c1", 1, 0, 1300, &MessageSplice{At: 1, Inserted: 2})}},
		spStep{client: c3, fwd: fs, ops: []Operation{op("c1", 1, 0, 1300, &MessageSplice{At: 1, Inserted: 2}), op("c2", 2, 700, 300, nil)}},
		spStep{client: c3, fwd: fs},
		spStep{client: c3, fwd: fi})
	return out
}

func TestSpliceWithoutListsGivesTheOldResult(t *testing.T) {
	quiet(t)
	got, err := json.MarshalIndent(goldenScenarios(), "", " ")
	if err != nil {
		t.Fatal(err)
	}
	const path = "testdata/splice_nolists_golden.json"
	if os.Getenv("ACCT_UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("a splice without lists gives another result than the golden file (%s): compare with git diff after ACCT_UPDATE_GOLDEN=1", path)
	}
}
