package engine

import (
	"slices"
	"testing"
	"time"
)

// fingerprintApplies (the fingerprint rule for an in-place content change, BeforeHash != AfterHash)
// searches the rewrite's OWN section (compute.go, sectionIndex(sp.from.Section)), not messages only:
// unlike markByHash (the equal-hash relabel rule), which is messages-only by design. This file checks
// that directly at a tools position, the same way fingerprint_rule_test.go checks it at a messages
// position, so a change that made fingerprintApplies messages-only too would fail a test here instead
// of only going unnoticed in a host.

// TestFingerprintEndsOnASizeCoincidenceInTools is TestFingerprintEndsOnASizeCoincidence
// (fingerprint_rule_test.go) at a tools position instead of a messages one: a rewrite x applies with
// a fingerprint; a later operator z reports the SAME before/after byte counts at the same position,
// but to different (same-size) content. The size rule alone cannot tell z's output from x's output
// still sitting there by coincidence; only the hash can, and only if the engine's fingerprint rule
// reaches a tools position at all.
func TestFingerprintEndsOnASizeCoincidenceInTools(t *testing.T) {
	before := b("decl-old-content", 200)
	after := b("decl-new-content!", 180)
	coincidence := b("decl-other-value", 180) // same byte count as after, different hash

	client := mk([]blk{before}, nil, msgs(2, 100))
	fwd1 := mk([]blk{after}, nil, msgs(2, 100))
	fwd2 := mk([]blk{coincidence}, nil, msgs(2, 100))

	x := rewrite("x", "op.x", "ch:x", tool(0), before.n, after.n)
	x.BeforeHash, x.AfterHash = fpHash(before), fpHash(after)
	z := rewrite("z", "op.z", "ch:z", tool(0), before.n, after.n) // claims the same transition as x, no hash

	ts := NewTrackers()
	r1 := req{at: t0, client: client, ops: []Operation{x}, fwd: fwd1, facts: exact5m}.run(ts)
	noChecks(t, r1)
	r2 := req{at: t0.Add(10 * time.Second), client: client, ops: []Operation{z}, fwd: fwd2, facts: exact5m}.run(ts)
	noChecks(t, r2)
	if got := activeIDs(ts); !slices.Equal(got, []string{"ch:z"}) {
		t.Fatalf("with the fingerprint: Active = %v, want only ch:z (x must end by hash, not survive a same-size coincidence outside messages)", got)
	}

	// Without the fingerprint (hashes zeroed, the behaviour before this fix), the size rule alone
	// cannot tell x's output from z's and keeps x active too: the gap this PR closes.
	x.BeforeHash, x.AfterHash = 0, 0
	ts2 := NewTrackers()
	r1b := req{at: t0, client: client, ops: []Operation{x}, fwd: fwd1, facts: exact5m}.run(ts2)
	noChecks(t, r1b)
	// The sum check itself double-counts this step (the size rule keeps x active AND z claims the
	// same bytes): exactly the coincidence this test means to show, so its Checks are not asserted
	// here, the same as fingerprint_rule_test.go's TestFingerprintEndsOnASizeCoincidence does for the
	// no-fingerprint case.
	_ = req{at: t0.Add(10 * time.Second), client: client, ops: []Operation{z}, fwd: fwd2, facts: exact5m}.run(ts2)
	if got := activeIDs(ts2); !slices.Contains(got, "ch:x") {
		t.Fatalf("without the fingerprint the size rule keeps x active too (old behaviour): Active = %v", got)
	}
}
