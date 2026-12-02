package events

import (
	"encoding/json"
	"testing"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// findAttr returns the value of key in attrs, and whether it is present. A later test group reuses it.
func findAttr(attrs []attribute.KeyValue, key string) (attribute.Value, bool) {
	for _, kv := range attrs {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

// decodeList unmarshals the JSON string attribute key as a list of maps. It fails the test when the
// attribute is absent or is not valid JSON.
func decodeList(t *testing.T, attrs []attribute.KeyValue, key string) []map[string]any {
	t.Helper()
	v, ok := findAttr(attrs, key)
	if !ok {
		t.Fatalf("attribute %q: absent", key)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(v.AsString()), &list); err != nil {
		t.Fatalf("attribute %q: %v", key, err)
	}
	return list
}

// namedEmitter builds an Emitter whose Names declare one of each name and enum this group validates.
func namedEmitter(t *testing.T) *Emitter {
	t.Helper()
	return testEmitter(t, &recordingLogger{}, WithNames(Names{
		Operators:  []string{"context-guru.sweep"},
		Components: []string{"sweep"},
		Presets:    []string{"balanced"},
		Reasons:    map[string][]string{"component:sweep": {"below_threshold"}},
		Enums: map[string][]string{
			"acct.ops.call.rejection":         {"low_value"},
			"cg.sweep.warm_gate":              {"ref_rate"},
			"cg.defer.client_search_disabled": {"no_capability"},
			"cg.defer.probe":                  {"hit"},
			"cg.ka.strategy":                  {"ping"},
			"cg.ka.skip_reason":               {"below_floor"},
		},
	}))
}

func TestEncodeOpsEmptyReturnsNil(t *testing.T) {
	e := namedEmitter(t)
	if got := e.encodeOps(nil, nil, OpsHostFacts{}); got != nil {
		t.Errorf("encodeOps(nil) = %v, want nil", got)
	}
}

func TestEncodeOpsKindAndOperatorFallback(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{
		{OpID: "op1", Kind: accountant.KindRewrite, Operator: "context-guru.sweep"},
		{OpID: "op2", Kind: accountant.Kind("bogus"), Operator: "unknown.operator"},
	}
	attrs := e.encodeOps(ops, nil, OpsHostFacts{})
	list := decodeList(t, attrs, "acct.ops")
	if list[0]["kind"] != "rewrite" {
		t.Errorf("op1 kind = %v, want rewrite", list[0]["kind"])
	}
	if list[0]["operator"] != "context-guru.sweep" {
		t.Errorf("op1 operator = %v, want context-guru.sweep", list[0]["operator"])
	}
	if list[1]["kind"] != "other" {
		t.Errorf("op2 kind = %v, want other (unknown kind)", list[1]["kind"])
	}
	if list[1]["operator"] != "other" {
		t.Errorf("op2 operator = %v, want other (not allowlisted)", list[1]["operator"])
	}
}

func TestEncodeOpsReappliedHidesSizesAndPosition(t *testing.T) {
	e := namedEmitter(t)
	inputs := []accountant.Operation{
		{ID: "op1", At: accountant.Position{Section: accountant.SectionMessages, Index: 3},
			SizeBefore: accountant.Size{Bytes: 100}, SizeAfter: accountant.Size{Bytes: 40}},
		{ID: "active:op2", At: accountant.Position{Section: accountant.SectionTools, Index: 1},
			SizeBefore: accountant.Size{Bytes: 200}, SizeAfter: accountant.Size{Bytes: 50}},
	}
	ops := []accountant.PricedOp{
		{OpID: "op1", Kind: accountant.KindRewrite},
		{OpID: "active:op2", Kind: accountant.KindRewrite},
	}
	list := decodeList(t, e.encodeOps(ops, inputs, OpsHostFacts{}), "acct.ops")

	// op1 is not reapplied: it has size_before, size_after and at.
	if list[0]["reapplied"] != false {
		t.Errorf("op1 reapplied = %v, want false", list[0]["reapplied"])
	}
	if _, ok := list[0]["size_before"]; !ok {
		t.Errorf("op1: size_before absent, want present")
	}
	if _, ok := list[0]["at"]; !ok {
		t.Errorf("op1: at absent, want present")
	}
	// active:op2 is reapplied: size_before, size_after and at are absent even though an input exists.
	if list[1]["reapplied"] != true {
		t.Errorf("op2 reapplied = %v, want true", list[1]["reapplied"])
	}
	for _, k := range []string{"size_before", "size_after", "at"} {
		if _, ok := list[1][k]; ok {
			t.Errorf("reapplied op: %q present, want absent", k)
		}
	}
}

func TestEncodeOpsCallOnlyForSpend(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{
		{OpID: "r1", Kind: accountant.KindRewrite},
		{OpID: "s1", Kind: accountant.KindSpend, Call: &accountant.ModelCall{
			Model: "claude-x", Host: "api.anthropic.com",
			Usage: accountant.CallUsage{Usage: accountant.Usage{Input: 10, CacheRead: 5}, Output: 7},
		}},
	}
	hf := OpsHostFacts{Calls: map[string]CallFacts{"s1": {Component: "sweep", Purpose: "sweep_question"}}}
	list := decodeList(t, e.encodeOps(ops, nil, hf), "acct.ops")

	if _, ok := list[0]["call"]; ok {
		t.Errorf("rewrite op: call present, want absent (spend only)")
	}
	call, ok := list[1]["call"].(map[string]any)
	if !ok {
		t.Fatalf("spend op: call absent or wrong type")
	}
	if call["model"] != "claude-x" {
		t.Errorf("call model = %v, want claude-x", call["model"])
	}
	route, _ := call["route"].(map[string]any)
	if route == nil || route["host_hash"] == "" || route["host_hash"] == "api.anthropic.com" {
		t.Errorf("call route.host_hash = %v, want a hash, never the raw host", route)
	}
	tokens, _ := call["tokens"].(map[string]any)
	if tokens["output"] != float64(7) {
		t.Errorf("call tokens.output = %v, want 7", tokens["output"])
	}
	if call["component"] != "sweep" || call["purpose"] != "sweep_question" {
		t.Errorf("call component/purpose = %v/%v", call["component"], call["purpose"])
	}
}

func TestEncodeOpsRejectionAndPurposeFallback(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{{OpID: "s1", Kind: accountant.KindSpend, Call: &accountant.ModelCall{Model: "m"}}}
	hf := OpsHostFacts{Calls: map[string]CallFacts{"s1": {
		Purpose:   "no_such_purpose", // not in the fixed list -> other
		Rejection: "no_such_reason",  // not allowlisted -> other
	}}}
	list := decodeList(t, e.encodeOps(ops, nil, hf), "acct.ops")
	call := list[0]["call"].(map[string]any)
	if call["purpose"] != "other" {
		t.Errorf("purpose = %v, want other", call["purpose"])
	}
	if call["rejection"] != "other" {
		t.Errorf("rejection = %v, want other", call["rejection"])
	}
}

func TestEncodeOpsChangeHashAndMarkerBytes(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{{OpID: "op1", Kind: accountant.KindRewrite, ChangeID: "chg-1"}}
	hf := OpsHostFacts{MarkerBytes: map[string]int{"op1": 42}}
	list := decodeList(t, e.encodeOps(ops, nil, hf), "acct.ops")
	if h, _ := list[0]["change"].(string); h == "" || h == "chg-1" {
		t.Errorf("change = %v, want a hash, never the raw ChangeID", list[0]["change"])
	}
	if list[0]["marker_bytes"] != float64(42) {
		t.Errorf("marker_bytes = %v, want 42", list[0]["marker_bytes"])
	}
}

// TestEncodeOpsSavedCausedAlwaysWriteEveryTier checks E4: saved and caused are Source A (the library
// always computes all four tiers), so every tier is always written, including a real zero, the same
// convention as cache.effects (cacheacct.go's tierMap).
func TestEncodeOpsSavedCausedAlwaysWriteEveryTier(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{{OpID: "op1", Kind: accountant.KindRewrite,
		Saved:  accountant.TierTokens{Input: 5},
		Caused: accountant.TierTokens{}, // all zero
	}}
	list := decodeList(t, e.encodeOps(ops, nil, OpsHostFacts{}), "acct.ops")
	saved, ok := list[0]["saved"].(map[string]any)
	if !ok {
		t.Fatalf("saved absent, want a tier map")
	}
	for _, key := range []string{"input", "cache_write_5m", "cache_write_1h", "cache_read"} {
		if _, ok := saved[key]; !ok {
			t.Errorf("saved.%s absent, want present (zero is a real value)", key)
		}
	}
	caused, ok := list[0]["caused"].(map[string]any)
	if !ok {
		t.Fatalf("caused absent, want a tier map (all-zero is still a real value)")
	}
	if caused["cache_write_5m"] != float64(0) {
		t.Errorf("caused.cache_write_5m = %v, want 0", caused["cache_write_5m"])
	}
}

// TestEncodeOpsCallAbsentWhenNothingToReport checks E4/E6: a spend op with no model call and no host
// CallFacts reports no call map at all, rather than a map of fabricated "other"/zero values.
func TestEncodeOpsCallAbsentWhenNothingToReport(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{{OpID: "s1", Kind: accountant.KindSpend}}
	list := decodeList(t, e.encodeOps(ops, nil, OpsHostFacts{}), "acct.ops")
	if _, ok := list[0]["call"]; ok {
		t.Errorf("call = %v, want absent (nothing to report)", list[0]["call"])
	}
}

// TestEncodeOpsCallModelFormatCheck checks E1: call.model is checked against the §6.3 model-id format,
// the same as model.requested/model.sent, instead of sent verbatim.
func TestEncodeOpsCallModelFormatCheck(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{{OpID: "s1", Kind: accountant.KindSpend,
		Call: &accountant.ModelCall{Model: "a model a user typed, not a catalogue id"}}}
	list := decodeList(t, e.encodeOps(ops, nil, OpsHostFacts{}), "acct.ops")
	call := list[0]["call"].(map[string]any)
	if call["model"] != "other" {
		t.Errorf("call.model = %v, want other (fails the model-id format)", call["model"])
	}
}

// TestEncodeOpsCallComponentPurposeAbsentWhenEmpty checks E4: component and purpose are optional H
// fields, absent (not "other") when the host gave nothing.
func TestEncodeOpsCallComponentPurposeAbsentWhenEmpty(t *testing.T) {
	e := namedEmitter(t)
	ops := []accountant.PricedOp{{OpID: "s1", Kind: accountant.KindSpend, Call: &accountant.ModelCall{Model: "m"}}}
	list := decodeList(t, e.encodeOps(ops, nil, OpsHostFacts{}), "acct.ops")
	call := list[0]["call"].(map[string]any)
	for _, k := range []string{"component", "purpose"} {
		if _, ok := call[k]; ok {
			t.Errorf("call.%s = %v, want absent (host gave nothing)", k, call[k])
		}
	}
}

func TestEncodeOpsRepeatedIDMatchesNothing(t *testing.T) {
	e := namedEmitter(t)
	inputs := []accountant.Operation{
		{ID: "dup", SizeBefore: accountant.Size{Bytes: 10}},
		{ID: "dup", SizeBefore: accountant.Size{Bytes: 20}},
	}
	ops := []accountant.PricedOp{{OpID: "dup", Kind: accountant.KindRewrite}}
	list := decodeList(t, e.encodeOps(ops, inputs, OpsHostFacts{}), "acct.ops")
	if _, ok := list[0]["size_before"]; ok {
		t.Errorf("repeated id: size_before present, want absent")
	}
}
