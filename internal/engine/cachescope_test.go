package engine

import (
	"testing"
	"time"
)

// accountant#262 follow-up: ModelKeyOf merges ids across the provider endpoint, but each endpoint
// keeps its own cache. RequestMeta.CacheScope names that endpoint, so the library can tell the two
// caches apart even when the model (or ModelKey) is the same. See docs/design.md §6.3.

// scopeRun runs the second request of ex2 (nothing read) after a first one made with scope1, both on
// the same model. The usage reports nothing read, so a model-change (or scope-change) break only shows
// through Cause, never through the usage.
func scopeRun(t *testing.T, ts *Trackers, scope1, scope2 string, first bool) Result {
	t.Helper()
	rs := ex2Requests()
	q := rs[0]
	if !first {
		q = rs[2]
		q.at = t0.Add(10 * time.Second)
		q.usage = Usage{CacheWrite: 31500} // nothing read: the entry is lost
	}
	scope := scope1
	if !first {
		scope = scope2
	}
	r := ts.BeginRequest(RequestMeta{RequestID: "r", Session: "s1", Model: "claude-sonnet-4-5", CacheScope: scope, At: q.at}, q.client, q.clientBPs)
	fwd := q.fwd
	if fwd.Pos == nil {
		fwd = q.client
	}
	r.EndRequest(Thread{ID: "main"}, fwd, q.clientBPs, q.facts)
	return r.Compute(q.usage)
}

// TestACacheScopeChangeIsAModelChangeBreak: the same model, a different CacheScope, books the same
// break and Cause a model change would (modelChangeBreak compares the pair). The same scope on both
// requests, or an empty scope on either side, changes nothing.
func TestACacheScopeChangeIsAModelChangeBreak(t *testing.T) {
	for _, c := range []struct {
		name       string
		s1, s2     string
		wantChange bool
	}{
		{"same scope", "bedrock-us", "bedrock-us", false},
		{"different scope", "bedrock-us", "anthropic-direct", true},
		{"scope on one side only", "bedrock-us", "", false},
		{"no scope on either side: today's behavior", "", "", false},
	} {
		ts := NewTrackers()
		scopeRun(t, ts, c.s1, c.s2, true)
		br := effect(t, scopeRun(t, ts, c.s1, c.s2, false), EffectBreak)
		if got := br.Cause == CauseModelChanged; got != c.wantChange {
			t.Errorf("%s: Cause = %q, want model_changed = %v", c.name, br.Cause, c.wantChange)
		}
	}
}

// The scope is part of the stored fingerprint: a restart does not lose it.
func TestACacheScopeSurvivesSnapshotAndRestore(t *testing.T) {
	ts := NewTrackers()
	scopeRun(t, ts, "bedrock-us", "anthropic-direct", true)
	restored := NewTrackers()
	if err := restored.Restore(mustSnap(t, ts)); err != nil {
		t.Fatal(err)
	}
	br := effect(t, scopeRun(t, restored, "bedrock-us", "anthropic-direct", false), EffectBreak)
	if br.Cause != CauseModelChanged {
		t.Fatalf("Cause = %q after restore, want model_changed: the scope was lost", br.Cause)
	}
}

// A fork on the same model but another CacheScope than its parent is not seeded: the two scopes do
// not share a provider cache, even though the model is the same.
func TestAForkOnAnotherCacheScopeIsNotSeeded(t *testing.T) {
	run := func(parentScope, forkScope string) Result {
		ts := NewTrackers()
		body := mk(nil, nil, msgs(6, 1000))
		r := ts.BeginRequest(RequestMeta{RequestID: "p", Session: "s1", At: t0, Model: "claude-sonnet-4-5", CacheScope: parentScope}, body, bps5(msg(5)))
		r.EndRequest(Thread{ID: "main"}, body, bps5(msg(5)), exact5m)
		r.Compute(Usage{CacheWrite: 6000})
		fb := mk(nil, nil, msgs(7, 1000))
		f := ts.BeginRequest(RequestMeta{RequestID: "f", Session: "s1", At: t0.Add(time.Second), Model: "claude-sonnet-4-5", CacheScope: forkScope}, fb, bps5(msg(6)))
		f.EndRequest(Thread{ID: "sub", Parent: "main"}, fb, bps5(msg(6)), exact5m)
		return f.Compute(Usage{CacheWrite: 7000})
	}
	if res := run("bedrock-us", "bedrock-us"); res.Phase != PhaseHot {
		t.Fatalf("same scope: phase %q, want hot", res.Phase)
	}
	if res := run("bedrock-us", "anthropic-direct"); res.Phase != PhaseUnknown {
		t.Fatalf("different scope: phase %q, want unknown", res.Phase)
	}
	if res := run("", ""); res.Phase != PhaseHot { // no scope either side: today's behavior
		t.Fatalf("no scope: phase %q, want hot", res.Phase)
	}
}

// A "model" setting's To is compared with the model only, never the scope: the setting says what
// model the client asked for, which the endpoint does not change. A scope-only change does not end
// an active "model" setting, and modelSettingEnded still reports the model alone.
func TestAModelSettingIsCompairedByModelNotScope(t *testing.T) {
	ts := NewTrackers()
	body := mk(nil, nil, msgs(6, 1000))
	r := ts.BeginRequest(RequestMeta{RequestID: "p", Session: "s1", At: t0, Model: "claude-sonnet-4-5", CacheScope: "bedrock-us"}, body, bps5(msg(5)))
	r.EndRequest(Thread{ID: "main"}, body, bps5(msg(5)), exact5m)
	r.Compute(Usage{CacheWrite: 6000})

	fb := mk(nil, nil, msgs(7, 1000))
	f := ts.BeginRequest(RequestMeta{RequestID: "f", Session: "s1", At: t0.Add(time.Second), Model: "claude-sonnet-4-5", CacheScope: "anthropic-direct"}, fb, bps5(msg(6)))
	f.EndRequest(Thread{ID: "main"}, fb, bps5(msg(6)), exact5m)
	res := f.Compute(Usage{CacheWrite: 7000})
	// A scope-only change is booked as a model-change break (no settings involved), never as a
	// "model" setting ending: Cause is model_changed and there is no ChangeID.
	br := effect(t, res, EffectBreak)
	if br.Cause != CauseModelChanged {
		t.Fatalf("Cause = %q, want model_changed", br.Cause)
	}
	if br.ChangeID != "" {
		t.Fatalf("ChangeID = %q, want none: nobody reported the change", br.ChangeID)
	}
}
