package events

import "testing"

func TestEncodeCGEngineNilSkipsWholeGroup(t *testing.T) {
	e := namedEmitter(t)
	if got := e.encodeCGEngine(nil); got != nil {
		t.Errorf("encodeCGEngine(nil) = %v, want nil: the whole cg.* group does not apply with no engine", got)
	}
}

func TestEncodeCGEnginePresetAllowlistPlusLiterals(t *testing.T) {
	e := namedEmitter(t)
	cases := map[string]string{
		"balanced": "balanced", // a declared preset
		"custom":   "custom",   // literal: no preset
		"other":    "other",    // literal
		"made_up":  "other",    // not declared, not a literal -> other
	}
	for in, want := range cases {
		attrs := e.encodeCGEngine(&CGEngineFacts{Mode: "enforce", Preset: in})
		v, ok := findAttr(attrs, "cg.preset")
		if !ok || v.AsString() != want {
			t.Errorf("cg.preset for %q = %q (present %v), want %q", in, v.AsString(), ok, want)
		}
	}
}

func TestEncodeCGEngineModeFallbackAndScalars(t *testing.T) {
	e := namedEmitter(t)
	attrs := e.encodeCGEngine(&CGEngineFacts{Mode: "bogus", Applied: true, TokensBefore: 100, TokensAfter: 60})
	if v, _ := findAttr(attrs, "cg.mode"); v.AsString() != "other" {
		t.Errorf("cg.mode = %q, want other", v.AsString())
	}
	if v, _ := findAttr(attrs, "cg.tokens_after"); v.AsInt64() != 60 {
		t.Errorf("cg.tokens_after = %d, want 60", v.AsInt64())
	}
}

func TestEncodeCGEngineFallbackReasonGating(t *testing.T) {
	e := namedEmitter(t)
	// applied true: fallback_reason does not apply.
	attrs := e.encodeCGEngine(&CGEngineFacts{Mode: "enforce", Applied: true, FallbackReason: "panic"})
	if _, ok := findAttr(attrs, "cg.fallback_reason"); ok {
		t.Errorf("cg.fallback_reason present with applied true, want absent")
	}
	// observe mode: does not apply.
	attrs = e.encodeCGEngine(&CGEngineFacts{Mode: "observe", FallbackReason: "panic"})
	if _, ok := findAttr(attrs, "cg.fallback_reason"); ok {
		t.Errorf("cg.fallback_reason present in observe mode, want absent")
	}
	// enforce and not applied: present.
	attrs = e.encodeCGEngine(&CGEngineFacts{Mode: "enforce", Applied: false, FallbackReason: "panic"})
	if v, ok := findAttr(attrs, "cg.fallback_reason"); !ok || v.AsString() != "panic" {
		t.Errorf("cg.fallback_reason = %q (present %v), want panic", v.AsString(), ok)
	}
}

func TestEncodeCGEngineSweepAndWarmGate(t *testing.T) {
	e := namedEmitter(t)
	attrs := e.encodeCGEngine(&CGEngineFacts{Mode: "enforce", Sweep: &SweepFacts{
		AppliedCold: 2, AppliedWarm: 1, WarmGate: "ref_rate",
	}})
	if v, _ := findAttr(attrs, "cg.sweep.applied_cold"); v.AsInt64() != 2 {
		t.Errorf("cg.sweep.applied_cold = %d, want 2", v.AsInt64())
	}
	if v, ok := findAttr(attrs, "cg.sweep.warm_gate"); !ok || v.AsString() != "ref_rate" {
		t.Errorf("cg.sweep.warm_gate = %q (present %v), want ref_rate", v.AsString(), ok)
	}
	// A sweep is absent when the pointer is nil.
	attrs = e.encodeCGEngine(&CGEngineFacts{Mode: "enforce"})
	if _, ok := findAttr(attrs, "cg.sweep.applied_cold"); ok {
		t.Errorf("cg.sweep.applied_cold present with nil Sweep, want absent")
	}
}

func TestEncodeCGEngineExpandByOrigin(t *testing.T) {
	e := namedEmitter(t)
	attrs := e.encodeCGEngine(&CGEngineFacts{Mode: "enforce", Expand: &ExpandFacts{
		Calls: 3, ByOrigin: []ExpandOrigin{
			{Origin: "context-guru.sweep", Calls: 2, Tokens: 50, First: true},
			{Origin: "not.allowed", Calls: 1, Tokens: 10},
		},
	}})
	list := decodeList(t, attrs, "cg.expand.by_origin")
	if list[0]["origin"] != "context-guru.sweep" {
		t.Errorf("by_origin[0] origin = %v, want context-guru.sweep", list[0]["origin"])
	}
	if list[1]["origin"] != "other" {
		t.Errorf("by_origin[1] origin = %v, want other (not allowlisted)", list[1]["origin"])
	}
}

func TestEncodeCGEngineSplitTailHashed(t *testing.T) {
	e := namedEmitter(t)
	attrs := e.encodeCGEngine(&CGEngineFacts{Mode: "enforce", Split: &SplitFacts{StableTokens: 10, TailHash: "raw-cumhash"}})
	v, ok := findAttr(attrs, "cg.split.tail_hash")
	if !ok || v.AsString() == "" || v.AsString() == "raw-cumhash" {
		t.Errorf("cg.split.tail_hash = %q, want a hash, never the raw value", v.AsString())
	}
}
