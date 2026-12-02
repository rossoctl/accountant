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
