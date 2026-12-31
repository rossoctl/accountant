package engine

import (
	"slices"
	"testing"
	"time"
)

// TestSupersedeExcludesSettings is the repro for the round-1 review findings on accountant#249's PR:
// supersededByClaim compared no field that a KindSetting carries its identity in (At, SizeBefore,
// SizeAfter, the hashes and SetsTTL are all the zero value for a setting), so any reported setting of
// one Operator superseded any other active setting of that Operator. A host that uses one Operator for
// two setting keys (a router that reports both the model and the effort) must keep both active.
func TestSupersedeExcludesSettings(t *testing.T) {
	quiet(t)
	sysB := []blk{b("sys", 1000)}
	m := msgs(2, 500)
	ts := NewTrackers()

	from, to := "claude-haiku-4-5", "claude-sonnet-4-5"
	modelSetting := Operation{ID: "op1", Kind: KindSetting, Operator: "inference-router", ChangeID: "rt:model",
		Settings: map[string]SettingChange{"model": {From: &from, To: &to, At: ptr(sys(0))}}}
	res0 := req{at: t0, client: mk(nil, sysB, m), clientBPs: bps5(sys(0)), ops: []Operation{modelSetting},
		facts: exact5m, usage: Usage{CacheWrite: 2000}}.run(ts)
	noChecks(t, res0)

	high, low := "high", "low"
	effortSetting := Operation{ID: "op2", Kind: KindSetting, Operator: "inference-router", ChangeID: "rt:effort",
		Settings: map[string]SettingChange{"effort": {From: &high, To: &low, At: ptr(sys(0))}}}
	res1 := req{at: t0.Add(10 * time.Second), client: mk(nil, sysB, m), clientBPs: bps5(sys(0)),
		ops: []Operation{effortSetting}, facts: exact5m, usage: Usage{CacheWrite: 2000}}.run(ts)
	noChecks(t, res1)

	got := spSort(activeIDs(ts))
	want := spSort([]string{"rt:model", "rt:effort"})
	if !slices.Equal(got, want) {
		t.Fatalf("active IDs after a same-Operator effort setting = %v, want %v (a setting must not "+
			"supersede another setting of the same Operator)", got, want)
	}
}

// TestSupersedeComparesSpans is a near match that must NOT supersede: the active op and the newly
// reported op under another ChangeID have the same op-level totals (same At, SizeBefore, SizeAfter),
// but a different span split inside Section. The sum check sums by section, so equal section totals
// pass it even though the two splits price differently (one moves more bytes into span 2 than the
// other). supersededByClaim must tell them apart by Spans, not only by the op-level totals.
func TestSupersedeComparesSpans(t *testing.T) {
	quiet(t)
	m := msgs(3, 1000)
	client := mk(nil, nil, m)
	fwd := mk(nil, nil, m)

	old := rewrite("old", "mask", "mk:aaaa", msg(0), 2000, 2000)
	old.Spans = []Span{
		{Section: SectionMessages, From: 0, To: 0, SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 1000}},
		{Section: SectionMessages, From: 1, To: 1, SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 1000}},
	}

	// Same Operator, At, SizeBefore and SizeAfter as old, but the bytes are split differently across
	// the two spans (600/1400 instead of 1000/1000). The section total still matches.
	split := rewrite("split", "mask", "mk:bbbb", msg(0), 2000, 2000)
	split.Spans = []Span{
		{Section: SectionMessages, From: 0, To: 0, SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 600}},
		{Section: SectionMessages, From: 1, To: 1, SizeBefore: Size{Bytes: 1000}, SizeAfter: Size{Bytes: 1400}},
	}

	if n, ok := supersededByClaim(old, []Operation{split}); ok {
		t.Fatalf("supersededByClaim(old, [split]) = (%+v, true), want false: the span split differs", n)
	}

	ts := NewTrackers()
	req{at: t0, client: client, clientBPs: bps5(msg(0), msg(1)), ops: []Operation{old}, fwd: fwd,
		facts: exact5m, usage: Usage{CacheWrite: 3000}}.run(ts)

	res1 := req{at: t0.Add(10 * time.Second), client: client, clientBPs: bps5(msg(0), msg(1)),
		ops: []Operation{split}, fwd: fwd, facts: exact5m, usage: Usage{CacheWrite: 3000}}.run(ts)
	t.Logf("after request 1 active IDs: %v, checks: %+v", activeIDs(ts), res1.Checks)

	got := spSort(activeIDs(ts))
	want := spSort([]string{"mk:aaaa", "mk:bbbb"})
	if !slices.Equal(got, want) {
		t.Fatalf("active IDs after a span-split mismatch = %v, want %v (both must stay active)", got, want)
	}
}

// TestSysRelabelFormSwitchKeepsFirstApplied is the repro for the FirstApplied reset both reviews
// found: when supersededByClaim drops an active op for a new ChangeID, the new ID had no entry of its
// own in the previous FirstApplied map, so it looked like it had just started. This carries the old
// entry over, so a form switch does not reset OldestActiveTurns or make a later ping or break look at
// the change as if it were new (pingNeverSaw, compute.go).
func TestSysRelabelFormSwitchKeepsFirstApplied(t *testing.T) {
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
	fwdBPs := []Breakpoint{{Pos: sys(1), TTL: "1h"}, {Pos: sys(2), TTL: "1h"}}
	res0 := req{at: t0, client: mk(nil, client, nil), ops: []Operation{rlA, rlB}, fwd: mk(nil, fwdSys, nil),
		fwdBPs: fwdBPs, facts: EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}, usage: Usage{Input: 95 + 130 + 9078}}.run(ts)
	noChecks(t, res0)
	firstAfterReq0 := firstAppliedOf(ts, "headttl:aaaa")
	if firstAfterReq0 == 0 {
		t.Fatalf("FirstApplied[headttl:aaaa] after request 0 = 0, want it set")
	}

	res1 := req{at: t0.Add(10 * time.Second), client: mk(nil, client, nil), ops: []Operation{rlA2, rlB2},
		fwd: mk(nil, fwdSys, nil), fwdBPs: fwdBPs, facts: EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact},
		usage: Usage{Input: 95 + 130 + 9078}}.run(ts)
	noChecks(t, res1)

	if got := firstAppliedOf(ts, "headttl:1:aaaa"); got != firstAfterReq0 {
		t.Fatalf("FirstApplied[headttl:1:aaaa] after the form switch = %d, want %d (carried over from "+
			"headttl:aaaa, not reset to the request it switched on)", got, firstAfterReq0)
	}
	if res1.OldestActiveTurns == 0 {
		t.Fatalf("OldestActiveTurns after the form switch = 0, want > 0: the carried-over change must " +
			"not look like it just started")
	}
}

func firstAppliedOf(ts *Trackers, changeID string) uint64 {
	return ts.tracker(ThreadKey("s1", Thread{ID: "main"}), time.Time{}).snapshot().FirstApplied[changeID]
}
