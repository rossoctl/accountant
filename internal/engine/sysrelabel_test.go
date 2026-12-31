package engine

import (
	"slices"
	"testing"
	"time"
)

// TestSysRelabelIDFormSwitch is the repro for accountant#249: a host that reports a system block
// headttl relabel under the bare form (headttl:<hash>) on one request and the indexed form
// (headttl:<index>:<hash>) on the next leaves the old change active (withReported only replaces an
// exact ChangeID match) and no end rule fires, so the sum check counts the same bytes twice.
func TestSysRelabelIDFormSwitch(t *testing.T) {
	quiet(t)
	s0, s1, s2 := b("s0", 95), b("s1", 119), b("s2", 9067)
	client := []blk{s0, s1, s2}
	fwdSys := []blk{s0, b("s1", 130), b("s2", 9078)}

	rlA := rewrite("rlA", "headttl", "headttl:aaaa", sys(1), 119, 130)
	rlA.SetsTTL = "1h"
	rlB := rewrite("rlB", "headttl", "headttl:bbbb", sys(2), 9067, 9078)
	rlB.SetsTTL = "1h"

	rlA2 := rewrite("rlA2", "headttl", "headttl:1:aaaa", sys(1), 119, 130)
	rlA2.SetsTTL = "1h"
	rlB2 := rewrite("rlB2", "headttl", "headttl:2:bbbb", sys(2), 9067, 9078)
	rlB2.SetsTTL = "1h"

	ts := NewTrackers()
	var res []Result
	for i, ops := range [][]Operation{{rlA, rlB}, {rlA2, rlB2}} {
		res = append(res, req{
			at:     t0.Add(time.Duration(i) * 10 * time.Second),
			client: mk(nil, client, nil),
			ops:    ops,
			fwd:    mk(nil, fwdSys, nil),
			fwdBPs: []Breakpoint{{Pos: sys(1), TTL: "1h"}, {Pos: sys(2), TTL: "1h"}},
			facts:  EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
			usage:  Usage{Input: 95 + 130 + 9078},
		}.run(ts))
		t.Logf("after request %d active IDs: %v, checks: %+v", i, activeIDs(ts), res[i].Checks)
	}
	noChecks(t, res[1])
	got := spSort(activeIDs(ts))
	want := spSort([]string{"headttl:1:aaaa", "headttl:2:bbbb"})
	if !slices.Equal(got, want) {
		t.Fatalf("active IDs after the form switch = %v, want %v (only the new forms, the old forms "+
			"must end)", got, want)
	}
}

// TestSysRelabelIDFormSwitchReverse is the reverse order: indexed form first, bare form second.
func TestSysRelabelIDFormSwitchReverse(t *testing.T) {
	quiet(t)
	s0, s1, s2 := b("s0", 95), b("s1", 119), b("s2", 9067)
	client := []blk{s0, s1, s2}
	fwdSys := []blk{s0, b("s1", 130), b("s2", 9078)}

	rlA2 := rewrite("rlA2", "headttl", "headttl:1:aaaa", sys(1), 119, 130)
	rlA2.SetsTTL = "1h"
	rlB2 := rewrite("rlB2", "headttl", "headttl:2:bbbb", sys(2), 9067, 9078)
	rlB2.SetsTTL = "1h"

	rlA := rewrite("rlA", "headttl", "headttl:aaaa", sys(1), 119, 130)
	rlA.SetsTTL = "1h"
	rlB := rewrite("rlB", "headttl", "headttl:bbbb", sys(2), 9067, 9078)
	rlB.SetsTTL = "1h"

	ts := NewTrackers()
	var res []Result
	for i, ops := range [][]Operation{{rlA2, rlB2}, {rlA, rlB}} {
		res = append(res, req{
			at:     t0.Add(time.Duration(i) * 10 * time.Second),
			client: mk(nil, client, nil),
			ops:    ops,
			fwd:    mk(nil, fwdSys, nil),
			fwdBPs: []Breakpoint{{Pos: sys(1), TTL: "1h"}, {Pos: sys(2), TTL: "1h"}},
			facts:  EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
			usage:  Usage{Input: 95 + 130 + 9078},
		}.run(ts))
		t.Logf("after request %d active IDs: %v, checks: %+v", i, activeIDs(ts), res[i].Checks)
	}
	noChecks(t, res[1])
	got := spSort(activeIDs(ts))
	want := spSort([]string{"headttl:aaaa", "headttl:bbbb"})
	if !slices.Equal(got, want) {
		t.Fatalf("active IDs after the reverse form switch = %v, want %v (only the new forms, the old "+
			"forms must end)", got, want)
	}
}

// TestSysRelabelSameFormTwice is the existing, unaffected case: the host reports the same ChangeID
// form on both requests. withReported already replaces an active op on an exact ChangeID match, and
// supersededByClaim must not change that.
func TestSysRelabelSameFormTwice(t *testing.T) {
	quiet(t)
	s0, s1, s2 := b("s0", 95), b("s1", 119), b("s2", 9067)
	client := []blk{s0, s1, s2}
	fwdSys := []blk{s0, b("s1", 130), b("s2", 9078)}

	rlA := rewrite("rlA", "headttl", "headttl:aaaa", sys(1), 119, 130)
	rlA.SetsTTL = "1h"
	rlB := rewrite("rlB", "headttl", "headttl:bbbb", sys(2), 9067, 9078)
	rlB.SetsTTL = "1h"

	ts := NewTrackers()
	var res []Result
	for i, ops := range [][]Operation{{rlA, rlB}, {rlA, rlB}} {
		res = append(res, req{
			at:     t0.Add(time.Duration(i) * 10 * time.Second),
			client: mk(nil, client, nil),
			ops:    ops,
			fwd:    mk(nil, fwdSys, nil),
			fwdBPs: []Breakpoint{{Pos: sys(1), TTL: "1h"}, {Pos: sys(2), TTL: "1h"}},
			facts:  EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
			usage:  Usage{Input: 95 + 130 + 9078},
		}.run(ts))
		t.Logf("after request %d active IDs: %v, checks: %+v", i, activeIDs(ts), res[i].Checks)
	}
	noChecks(t, res[1])
	if n := len(activeIDs(ts)); n != 2 {
		t.Fatalf("active ops after same-form retry = %d, want 2 (no duplicate, no drop)", n)
	}
}

// TestSysRelabelNearMatchSizeDiffers is a near match that must NOT supersede: the new ChangeID form
// claims a different SizeAfter than the active op. The two spans are not the same claim, so both must
// stay active and the sum check must catch the mismatch -- superseding here would hide a real bug.
func TestSysRelabelNearMatchSizeDiffers(t *testing.T) {
	quiet(t)
	s0, s1, s2 := b("s0", 95), b("s1", 119), b("s2", 9067)
	client := []blk{s0, s1, s2}
	fwdSys0 := []blk{s0, b("s1", 130), b("s2", 9078)}
	fwdSys1 := []blk{s0, b("s1", 131), b("s2", 9078)} // s1 relabeled to a different size on request 1

	rlA := rewrite("rlA", "headttl", "headttl:aaaa", sys(1), 119, 130)
	rlA.SetsTTL = "1h"
	rlB := rewrite("rlB", "headttl", "headttl:bbbb", sys(2), 9067, 9078)
	rlB.SetsTTL = "1h"

	rlA2 := rewrite("rlA2", "headttl", "headttl:1:aaaa", sys(1), 119, 131) // same ChangeID shape, different SizeAfter
	rlA2.SetsTTL = "1h"
	rlB2 := rewrite("rlB2", "headttl", "headttl:2:bbbb", sys(2), 9067, 9078)
	rlB2.SetsTTL = "1h"

	ts := NewTrackers()
	res0 := req{
		at:     t0,
		client: mk(nil, client, nil),
		ops:    []Operation{rlA, rlB},
		fwd:    mk(nil, fwdSys0, nil),
		fwdBPs: []Breakpoint{{Pos: sys(1), TTL: "1h"}, {Pos: sys(2), TTL: "1h"}},
		facts:  EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
		usage:  Usage{Input: 95 + 130 + 9078},
	}.run(ts)
	t.Logf("after request 0 active IDs: %v, checks: %+v", activeIDs(ts), res0.Checks)

	res1 := req{
		at:     t0.Add(10 * time.Second),
		client: mk(nil, client, nil),
		ops:    []Operation{rlA2, rlB2},
		fwd:    mk(nil, fwdSys1, nil),
		fwdBPs: []Breakpoint{{Pos: sys(1), TTL: "1h"}, {Pos: sys(2), TTL: "1h"}},
		facts:  EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
		usage:  Usage{Input: 95 + 131 + 9078},
	}.run(ts)
	t.Logf("after request 1 active IDs: %v, checks: %+v", activeIDs(ts), res1.Checks)

	if n, ok := supersededByClaim(rlA, []Operation{rlA2}); ok {
		t.Fatalf("supersededByClaim(rlA, [rlA2]) = (%+v, true), want false: SizeAfter differs (130 vs 131)", n)
	}

	got := spSort(activeIDs(ts))
	want := spSort([]string{"headttl:aaaa", "headttl:1:aaaa", "headttl:2:bbbb"})
	if !slices.Equal(got, want) {
		t.Fatalf("active IDs after the near-match = %v, want %v: rlA (not superseded) and rlA2 (newly "+
			"reported) must both stay active, and rlB2 must replace rlB (it is a true match)", got, want)
	}
	sumFailed := false
	for _, c := range res1.Checks {
		if c.Check == CheckSum {
			sumFailed = true
		}
	}
	if !sumFailed {
		t.Fatalf("res1.Checks = %+v, want a sum check failure: rlA and rlA2 both claim system[1], so the "+
			"byte totals must not add up", res1.Checks)
	}
}
