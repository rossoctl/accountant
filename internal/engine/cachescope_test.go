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

// runModelScope is runModel (modelswitch_test.go) with a CacheScope on the request, so a test can
// hold the model fixed and move only the scope.
func runModelScope(ts *Trackers, model, scope string, q req) Result {
	r := ts.BeginRequest(RequestMeta{RequestID: "r", Session: "s1", Model: model, CacheScope: scope, At: q.at}, q.client, q.clientBPs)
	for _, op := range q.ops {
		r.Add(op)
	}
	fwd := q.fwd
	if fwd.Pos == nil {
		fwd = q.client
	}
	r.EndRequest(Thread{ID: "main"}, fwd, q.clientBPs, q.facts)
	return r.Compute(q.usage)
}

// A "model" setting's To is compared with the model only, never the scope (modelSettingEnded,
// modelSetting and pluginModelChange: the setting says what model the client asked for, which the
// endpoint does not change). So when a request moves only the scope and the model stays the same, no
// "model" setting explains the loss, however that setting shows up on the request: still active,
// re-reported, or reported but unpriced. Each of the three must book the plain model-change break
// (Cause model_changed, in the baseline, no ChangeID), not the setting's own break.

// (a) An active "model" setting does not end, and does not pay, when only the scope changes.
func TestAnActiveModelSettingDoesNotPayForAScopeOnlyChange(t *testing.T) {
	small, large := "claude-haiku-4-5", "claude-sonnet-4-5"
	m := msgs(4, 8000)
	ts := NewTrackers()
	runModelScope(ts, small, "ep1", req{at: t0, client: mk(nil, msSys, m), clientBPs: bps5(sys(0), msg(3)),
		ops: []Operation{msRoute("op1", "rt:model", large, small)}, facts: exact5m, usage: Usage{CacheWrite: 33000}})
	q := req{at: t0.Add(time.Minute), client: mk(nil, msSys, with(m, b("m4", 1000))), clientBPs: bps5(sys(0), msg(4)),
		facts: exact5m, usage: Usage{CacheWrite: 34000}}
	br := effect(t, runModelScope(ts, small, "ep2", q), EffectBreak)
	if !br.InBaseline || br.Cause != CauseModelChanged || br.ChangeID != "" {
		t.Fatalf("break %+v: want in the baseline, Cause %q, no ChangeID", br, CauseModelChanged)
	}
	st := ts.tracker(ThreadKey("s1", Thread{ID: "main"}), time.Time{}).snapshot()
	active := false
	for _, op := range st.Active {
		if op.ChangeID == "rt:model" {
			active = true
		}
	}
	if !active {
		t.Fatalf("Active = %v, want rt:model still active", st.Active)
	}
}

// (b) A "model" setting re-reported, unchanged, on the scope-change request does not pay for the
// break either: it changed nothing (From and To are the same as before), so it is not the cause.
func TestAReReportedModelSettingDoesNotPayForAScopeOnlyChange(t *testing.T) {
	small, large := "claude-haiku-4-5", "claude-sonnet-4-5"
	m := msgs(4, 8000)
	ts := NewTrackers()
	runModelScope(ts, small, "ep1", req{at: t0, client: mk(nil, msSys, m), clientBPs: bps5(sys(0), msg(3)),
		ops: []Operation{msRoute("op1", "rt:model", large, small)}, facts: exact5m, usage: Usage{CacheWrite: 33000}})
	q := req{at: t0.Add(time.Minute), client: mk(nil, msSys, with(m, b("m4", 1000))), clientBPs: bps5(sys(0), msg(4)),
		ops: []Operation{msRoute("op2", "rt:model", large, small)}, facts: exact5m, usage: Usage{CacheWrite: 34000}}
	br := effect(t, runModelScope(ts, small, "ep2", q), EffectBreak)
	if !br.InBaseline || br.Cause != CauseModelChanged || br.ChangeID != "" {
		t.Fatalf("break %+v: want in the baseline, Cause %q, no ChangeID", br, CauseModelChanged)
	}
}

// (c) A reported "model" setting that fails a check, on a scope-only change, still keeps the break in
// the baseline with Cause model_changed: the setting cannot be priced, but it also did not change the
// model, so it is not charged for the loss either (contrast TestABadModelSettingKeepsTheBreakOutOfTheBaseline,
// where the model itself changes and the setting is charged for an ended change instead).
func TestABadModelSettingDoesNotPayForAScopeOnlyChange(t *testing.T) {
	small, large := "claude-haiku-4-5", "claude-sonnet-4-5"
	m := msgs(4, 8000)
	ts := NewTrackers()
	runModelScope(ts, small, "ep1", req{at: t0, client: mk(nil, msSys, m), clientBPs: bps5(sys(0), msg(3)),
		facts: exact5m, usage: Usage{CacheWrite: 33000}})
	route := msRoute("op2", "rt:model", large, small)
	route.SizeBefore = Size{Bytes: -1} // a negative size: the operation cannot be priced
	q := req{at: t0.Add(time.Minute), client: mk(nil, msSys, with(m, b("m4", 1000))), clientBPs: bps5(sys(0), msg(4)),
		ops: []Operation{route}, facts: exact5m, usage: Usage{CacheWrite: 34000}}
	res := runModelScope(ts, small, "ep2", q)
	br := effect(t, res, EffectBreak)
	if !br.InBaseline || br.Cause != CauseModelChanged || br.ChangeID != "" {
		t.Fatalf("break %+v: want in the baseline, Cause %q, no ChangeID", br, CauseModelChanged)
	}
	if !hasUnpricedOp(res, "op2", ReasonNegativeSize) {
		t.Fatalf("unpriced %+v: want op2 %s", res.Unpriced, ReasonNegativeSize)
	}
}
