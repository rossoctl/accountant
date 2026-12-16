package engine

import (
	"io"
	"log/slog"
	"testing"
)

// Named scripts for the splice fingerprint. Each one is the smallest script that the random run found for a
// rule of splice_fp.go. With the in-place and splice fingerprints on (FP and FPSplice), each must pass. The
// log shows the result by default and with in-place fingerprints only.
var spliceFPScripts = []struct {
	Name   string
	Script propScript
}{
	// Duplicate hashes (Dup): an item that a splice inserts has the text of a client message.
	{"dup: a stopped removal, and a summary with a duplicate hash that read the item that the removal removed",
		propScript{Dup: true, Init: []int{1550, 1030, 631, 2110, 3014, 3792}, Steps: []propStep{
			{Add: []propChange{{ID: "c3", Kind: "remove", Op: "C", Target: "m4", N: 1}}},
			{Stop: []string{"c3"}, Add: []propChange{{ID: "c4", Kind: "summary", Op: "C", Target: "m3", N: 3, Size: 113}}},
			{},
		}}},
	{"dup: a clean insertion, a shrink on its item, and a summary with a duplicate hash that read the shrunk item (the summary read a later link)",
		propScript{Dup: true, Init: []int{1635, 1587}, Steps: []propStep{
			{Add: []propChange{{ID: "c3", Kind: "insert", Op: "B", Target: "m0", N: 1, Size: 200}}},
			{Add: []propChange{{ID: "c6", Kind: "shrink", Op: "B", Target: "ic3.0", Frac: 72}}},
			{Add: []propChange{{ID: "c7", Kind: "summary", Op: "A", Target: "ic3.0", N: 2, Size: 184}}},
			{},
		}}},
	{"dup: a relabel at the slot of an insertion that a summary with a duplicate hash read (the relabel is not decided by its hash)",
		propScript{Dup: true, Init: []int{1143, 2949, 2298, 1329, 3822}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m4", Kind: "relabel", Op: "headttl", Target: "m4"}, {ID: "c1", Kind: "insert", Op: "B", Target: "m2", N: 2, Size: 527}}},
			{Add: []propChange{{ID: "c2", Kind: "summary", Op: "B", Target: "m3", N: 2, Size: 126}}},
			{},
		}}},
	{"dup: a summary of the last client message whose output has its hash, and a stopped summary with the same hash (accountant#218 gap D, case 2)",
		propScript{Dup: true, Init: []int{3722, 463, 2826, 3895, 3444, 4036}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "summary", Op: "C", Target: "m5", N: 1, Size: 189}, {ID: "c2", Kind: "summary", Op: "C", Target: "m0", N: 2, Size: 107}}},
			{Stop: []string{"c2"}, Add: []propChange{{ID: "c3", Kind: "remove", Op: "A", Target: "m0", N: 1}}},
			{},
		}}},
	{"dup: a relabel on a client item and a relabel on an inserted copy of it, and a summary that reads both (accountant#218 gap D)",
		propScript{Dup: true, Init: []int{2020, 3672, 1167, 2007, 1893}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m4", Kind: "relabel", Op: "headttl", Target: "m4"}, {ID: "c1", Kind: "shrink", Op: "B", Target: "m1", Frac: 37}, {ID: "c2", Kind: "insert", Op: "C", Target: "m4", N: 1, Size: 565}}},
			{Rereport: []string{"c1"}, Add: []propChange{{ID: "c3", Kind: "summary", Op: "B", Target: "m3", N: 3, Size: 131}}},
			{},
		}}},
	{"dup: a summary whose output has the hash of an item it removed is not its own proof of an ended run",
		propScript{Dup: true, Init: []int{3920, 3099, 1370}, Steps: []propStep{
			{Append: []int{2201}, Add: []propChange{{ID: "c3", Kind: "summary", Op: "B", Target: "m1", N: 2, Size: 119}}},
			{Append: []int{2268}, Add: []propChange{{ID: "c6", Kind: "insert", Op: "C", Target: "m4", N: 1, Size: 366}}},
		}}},
	{"dup: a relabel inside a summary whose output has the hash of the relabel's item",
		propScript{Dup: true, Init: []int{2493, 1736}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m1", Kind: "relabel", Op: "headttl", Target: "m1"}}},
			{Add: []propChange{{ID: "c1", Kind: "summary", Op: "C", Target: "m0", N: 2, Size: 158}}},
			{},
		}}},
	{"dup: a shrink next to a summary of a summary whose output has the hash of the shrink's client item",
		propScript{Dup: true, Init: []int{2063, 2490, 348}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "shrink", Op: "C", Target: "m2", Frac: 37}, {ID: "c2", Kind: "summary", Op: "A", Target: "m2", N: 1, Size: 120}}},
			{Add: []propChange{{ID: "c7", Kind: "summary", Op: "A", Target: "m1", N: 2, Size: 128}}},
			{},
		}}},
	{"dup: a stopped shrink, and a summary that removes an inserted item with the hash of the shrink's client item",
		propScript{Dup: true, Init: []int{2381, 1362, 2291}, Steps: []propStep{
			{Add: []propChange{{ID: "c2", Kind: "shrink", Op: "A", Target: "m2", Frac: 44}}},
			{Add: []propChange{{ID: "c3", Kind: "shrink", Op: "A", Target: "m2", Frac: 51}, {ID: "c4", Kind: "insert", Op: "A", Target: "m2", N: 3, Size: 713}}},
			{Stop: []string{"c2"}, Add: []propChange{{ID: "c5", Kind: "summary", Op: "C", Target: "ic4.0", N: 1, Size: 141}}},
			{},
		}}},
	{"a stopped relabel under a summary, after a shrink and an insertion (a change on a client item at the slot of an insertion)",
		propScript{Init: []int{345, 1023, 1096}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}, {ID: "c1", Kind: "shrink", Op: "C", Target: "m2", Frac: 37}}},
			{Add: []propChange{{ID: "c3", Kind: "insert", Op: "B", Target: "m2", N: 2, Size: 807}}},
			{Append: []int{3205}, Add: []propChange{{ID: "c4", Kind: "shrink", Op: "B", Target: "m2", Frac: 58}, {ID: "c5", Kind: "summary", Op: "A", Target: "m2", N: 1, Size: 138}}},
			{},
		}}},
	{"a stopped shrink on an inserted item, and a summary elsewhere",
		propScript{Init: []int{1426, 839, 1617, 2434}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "B", Target: "m3", N: 2, Size: 375}}},
			{Add: []propChange{{ID: "c2", Kind: "summary", Op: "A", Target: "m2", N: 1, Size: 136}, {ID: "c3", Kind: "shrink", Op: "B", Target: "ic1.1", Frac: 51}}},
			{Stop: []string{"c3"}},
		}}},
	{"an insertion inside the run of another insertion, then a summary of both",
		propScript{Init: []int{3187, 1046}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "B", Target: "m1", N: 3, Size: 732}}},
			{Append: []int{1996, 2784}, Add: []propChange{{ID: "c3", Kind: "insert", Op: "A", Target: "ic1.1", N: 1, Size: 467}}},
			{Add: []propChange{{ID: "c4", Kind: "summary", Op: "A", Target: "m1", N: 3, Size: 121}}},
			{},
		}}},
	{"a removal of one item of an insertion, then the insertion stops",
		propScript{Init: []int{1181, 3266, 2572}, Steps: []propStep{
			{Add: []propChange{{ID: "c3", Kind: "insert", Op: "C", Target: "m2", N: 3, Size: 534}}},
			{Add: []propChange{{ID: "c5", Kind: "remove", Op: "A", Target: "ic3.1", N: 1}}},
			{Stop: []string{"c3"}},
		}}},
	{"a summary stops and a change is added in the same request",
		propScript{Init: []int{531, 3575, 3180}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "summary", Op: "A", Target: "m0", N: 2, Size: 155}}},
			{Append: []int{2675, 2040}, Stop: []string{"c1"}, Add: []propChange{{ID: "rl-m4", Kind: "relabel", Op: "headttl", Target: "m4"}}},
			{},
		}}},
	{"a removal stops and a change takes its item",
		propScript{Init: []int{3752, 3962}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "remove", Op: "C", Target: "m1", N: 1}}},
			{Stop: []string{"c1"}, Add: []propChange{{ID: "c2", Kind: "shrink", Op: "A", Target: "m1", Frac: 44}}},
			{},
		}}},
	{"a removal stops and a new removal takes the same item",
		propScript{Init: []int{3036, 334}, Steps: []propStep{
			{Append: []int{727, 1589}, Add: []propChange{{ID: "c1", Kind: "remove", Op: "A", Target: "m3", N: 1}}},
			{Stop: []string{"c1"}, Add: []propChange{{ID: "c2", Kind: "remove", Op: "A", Target: "m3", N: 1}}},
			{},
		}}},
	{"a stopped shrink, and a new shrink of the same item that a summary then reads (2 branches)",
		propScript{Init: []int{1075, 4220, 2043, 3477, 3199, 1801}, Steps: []propStep{
			{Add: []propChange{{ID: "c3", Kind: "shrink", Op: "A", Target: "m5", Frac: 51}, {ID: "c4", Kind: "shrink", Op: "B", Target: "m5", Frac: 58}}},
			{Stop: []string{"c3"}, Add: []propChange{{ID: "c5", Kind: "summary", Op: "C", Target: "m5", N: 1, Size: 171}}},
			{},
		}}},
	{"a summary that starts inside an insertion, then a summary of the item after it",
		propScript{Init: []int{1160, 3848, 3336, 2806}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "A", Target: "m2", N: 3, Size: 739}, {ID: "c2", Kind: "summary", Op: "C", Target: "m0", N: 3, Size: 136}}},
			{Add: []propChange{{ID: "c8", Kind: "summary", Op: "A", Target: "m2", N: 1, Size: 129}}},
			{},
		}}},
	{"a stopped shrink on an inserted item, a new shrink of the item, and a summary that reads it (2 branches at an insertion slot)",
		propScript{Init: []int{1000, 2000, 3000}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "B", Target: "m1", N: 2, Size: 500}, {ID: "c2", Kind: "shrink", Op: "A", Target: "ic1.0", Frac: 50}}},
			{Stop: []string{"c2"}, Add: []propChange{{ID: "c4", Kind: "shrink", Op: "C", Target: "ic1.0", Frac: 70}, {ID: "c5", Kind: "summary", Op: "A", Target: "ic1.0", N: 3, Size: 100}}},
			{},
		}}},
	{"a stopped relabel on a client item at the slot of an insertion, inside a later summary",
		propScript{Init: []int{1136, 3807, 3566}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "C", Target: "m2", N: 2, Size: 712}, {ID: "c2", Kind: "shrink", Op: "C", Target: "m2", Frac: 44}}},
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}}},
			{Append: []int{1222}, Add: []propChange{{ID: "c5", Kind: "summary", Op: "C", Target: "m2", N: 2, Size: 196}}},
			{},
		}}},
	{"a stopped relabel and a stopped shrink of one item, and a summary that reads the item with a new shrink",
		propScript{Init: []int{2936, 1824}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m1", Kind: "relabel", Op: "headttl", Target: "m1"}, {ID: "c1", Kind: "shrink", Op: "B", Target: "m1", Frac: 37}, {ID: "c2", Kind: "shrink", Op: "B", Target: "m1", Frac: 44}}},
			{Append: []int{2705}, Stop: []string{"c1"}, Add: []propChange{{ID: "c3", Kind: "summary", Op: "B", Target: "m0", N: 2, Size: 180}}},
			{},
		}}},
	{"a stopped relabel at an insertion slot after a shrink of the inserted run, and a summary that reads the item",
		propScript{Init: []int{1732, 965, 407}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}, {ID: "c1", Kind: "insert", Op: "B", Target: "m2", N: 3, Size: 297}}},
			{Add: []propChange{{ID: "c3", Kind: "shrink", Op: "B", Target: "ic1.1", Frac: 51}}},
			{Append: []int{2625}, Stop: []string{"c1"}, Add: []propChange{{ID: "rl-m3", Kind: "relabel", Op: "headttl", Target: "m3"}, {ID: "c5", Kind: "summary", Op: "C", Target: "m2", N: 2, Size: 159}}},
			{},
		}}},
	{"a relabel on an inserted item and a relabel on a client item: the stopped insertion takes only its own",
		propScript{Init: []int{3632, 1160}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m1", Kind: "relabel", Op: "headttl", Target: "m1"}, {ID: "c1", Kind: "insert", Op: "C", Target: "m1", N: 1, Size: 528}}},
			{Append: []int{2420}, Stop: []string{"c1"}, Add: []propChange{{ID: "c2", Kind: "shrink", Op: "A", Target: "m1", Frac: 44}, {ID: "c3", Kind: "summary", Op: "B", Target: "m1", N: 1, Size: 119}}},
			{},
		}}},
	{"an insertion stops after a relabel on its item, and a summary reads the relabeled client item next to it",
		propScript{Init: []int{1257, 3588}, Steps: []propStep{
			{Append: []int{822, 1641}, Add: []propChange{{ID: "rl-m3", Kind: "relabel", Op: "headttl", Target: "m3"}, {ID: "c3", Kind: "insert", Op: "A", Target: "m3", N: 2, Size: 257}}},
			{Stop: []string{"c3"}, Add: []propChange{{ID: "c4", Kind: "summary", Op: "A", Target: "m1", N: 3, Size: 124}}},
			{},
		}}},
}

func TestSpliceFingerprintScripts(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	for _, c := range spliceFPScripts {
		t.Run(c.Name, func(t *testing.T) {
			fp, fps := c.Script, c.Script
			fp.FP = true
			fps.FP, fps.FPSplice = true, true
			base, f, f2 := c.Script.play(), fp.play(), fps.play()
			t.Logf("default fails=%v, FP fails=%v, FP+splices fails=%v", base != nil, f != nil, f2 != nil)
			if f2 != nil {
				t.Fatalf("fails with splice fingerprints: %s at request %d: %s", f2.Prop, f2.Req, f2.Detail)
			}
		})
	}
}

// round2, finding 2: the Match of #204 tests the anchor relation. A summary that starts elsewhere than at the item
// after a removal does not match, and nothing matches in the splice mode, where the shape is fixed.
func TestTheMatchOfShape204TestsTheAnchor(t *testing.T) {
	var match func(propScript, *propFailure) bool
	for _, k := range propShapes {
		if k.Issue == "accountant#204" {
			match = k.Match
		}
	}
	far := propScript{Init: []int{1000, 1000, 1000, 1000, 1000, 1000}, Steps: []propStep{
		{Add: []propChange{{ID: "c1", Kind: "remove", Op: "A", Target: "m0", N: 1}, {ID: "c2", Kind: "summary", Op: "B", Target: "m5", N: 1, Size: 50}}}}}
	near := far
	near.Steps = []propStep{{Add: []propChange{{ID: "c1", Kind: "remove", Op: "A", Target: "m0", N: 1}, {ID: "c2", Kind: "summary", Op: "B", Target: "m1", N: 1, Size: 50}}}}
	if match(far, nil) {
		t.Error("a summary far from the removal must not match")
	}
	if !match(near, nil) {
		t.Error("a summary at the item after the removal must match")
	}
	near.FPSplice = true
	if match(near, nil) {
		t.Error("nothing may match in the splice mode")
	}
}
