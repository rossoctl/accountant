package events

import (
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/log"
)

func TestEncodeResponseAllFieldsPresent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	host := ResponseFacts{
		Status:      200,
		ErrorKind:   respPtr("upstream_timeout"),
		StopReason:  respPtr("end_turn"),
		Bytes:       respPtr(4096),
		BlkText:     respPtr(3),
		BlkThinking: respPtr(1),
		ToolUseBy:   map[string]int{"Read": 1},
		SSEBuffered: respPtr(true),
	}

	var rec log.Record
	e.encodeResponse(&rec, host, nil)

	if got := int64Attr(rec, "resp.status"); got != 200 {
		t.Errorf("resp.status = %d, want 200", got)
	}
	if a, ok := stringAttr(rec, "resp.tool_use_by"); ok {
		var by map[string]int
		if err := unmarshalString(a, &by); err != nil {
			t.Fatalf("unmarshal resp.tool_use_by: %v", err)
		}
		// "Read" is not declared allowlisted in this test's Names, so it resolves to a hashed tool key,
		// not the raw name (E1, anti-goal 1): see TestEncodeResponseToolUseByHashesUnallowlistedNames.
		if _, ok := by["Read"]; ok {
			t.Errorf("resp.tool_use_by leaked the raw tool name %q", "Read")
		}
	} else {
		t.Errorf("resp.tool_use_by missing")
	}
	if got, ok := stringAttr(rec, "resp.error_kind"); !ok || got != "upstream_timeout" {
		t.Errorf("resp.error_kind = %q, %v, want upstream_timeout, true", got, ok)
	}
	if got, ok := stringAttr(rec, "resp.stop_reason"); !ok || got != "end_turn" {
		t.Errorf("resp.stop_reason = %q, %v, want end_turn, true", got, ok)
	}
	if got := int64Attr(rec, "resp.bytes"); got != 4096 {
		t.Errorf("resp.bytes = %d, want 4096", got)
	}
	if got := int64Attr(rec, "resp.blk.text"); got != 3 {
		t.Errorf("resp.blk.text = %d, want 3", got)
	}
	if got := int64Attr(rec, "resp.blk.thinking"); got != 1 {
		t.Errorf("resp.blk.thinking = %d, want 1", got)
	}
	if got, ok := boolAttr(rec, "resp.sse_buffered"); !ok || got != true {
		t.Errorf("resp.sse_buffered = %v, %v, want true, true", got, ok)
	}
}

func TestEncodeResponseOptionalFieldsAbsent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	host := ResponseFacts{Status: 503}

	var rec log.Record
	e.encodeResponse(&rec, host, nil)

	if !hasAttr(rec, "resp.status") {
		t.Fatalf("resp.status missing")
	}
	optional := []string{
		"resp.error_kind", "resp.stop_reason", "resp.bytes", "resp.blk.text",
		"resp.blk.thinking", "resp.tool_use_by", "resp.sse_buffered",
	}
	for _, key := range optional {
		if hasAttr(rec, key) {
			t.Errorf("%s present, want absent (E4: absent is unknown)", key)
		}
	}
}

func TestEncodeResponseEnumFallbackToOther(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	// A value outside the declared list becomes "other" (E1).
	host := ResponseFacts{
		Status:     200,
		ErrorKind:  respPtr("teapot"),
		StopReason: respPtr("made_up_reason"),
	}

	var rec log.Record
	e.encodeResponse(&rec, host, nil)

	if got, ok := stringAttr(rec, "resp.error_kind"); !ok || got != "other" {
		t.Errorf("resp.error_kind = %q, %v, want other, true", got, ok)
	}
	if got, ok := stringAttr(rec, "resp.stop_reason"); !ok || got != "other" {
		t.Errorf("resp.stop_reason = %q, %v, want other, true", got, ok)
	}
}

// TestEncodeResponseToolUseByHashesUnallowlistedNames checks that resp.tool_use_by, like
// trigger.tool_results_by, never sends a raw tool name outside Names.BuiltinTools in clear (E1,
// anti-goal 1, §6.5.2).
func TestEncodeResponseToolUseByHashesUnallowlistedNames(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(Names{BuiltinTools: []string{"Bash"}}))

	host := ResponseFacts{Status: 200, ToolUseBy: map[string]int{"Bash": 1, "mcp__acme__search": 2}}
	decls := []ToolDecl{{Name: "mcp__acme__search", SchemaJSON: `{"a":1}`, Kind: "mcp"}}

	var rec log.Record
	e.encodeResponse(&rec, host, decls)

	a, ok := stringAttr(rec, "resp.tool_use_by")
	if !ok {
		t.Fatalf("resp.tool_use_by: absent")
	}
	if strings.Contains(a, "mcp__acme__search") {
		t.Errorf("resp.tool_use_by leaked the raw tool name: %s", a)
	}
	var by map[string]int
	if err := unmarshalString(a, &by); err != nil {
		t.Fatalf("unmarshal resp.tool_use_by: %v", err)
	}
	if by["Bash"] != 1 {
		t.Errorf("tool_use_by[Bash] = %d, want 1 (allowlisted name kept)", by["Bash"])
	}
	wantID := e.hasher.idHash("tool", "mcp__acme__search"+"\x00"+`{"a":1}`)
	if by[wantID] != 2 {
		t.Errorf("tool_use_by[%s] = %d, want 2 (declared MCP tool hashed by id)", wantID, by[wantID])
	}
}

func TestEncodeLimitsAllFieldsPresent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	reset5h := time.Unix(1700000000, 0)
	reset7d := time.Unix(1700600000, 0)
	host := LimitFacts{
		APITokensLeftPct:   respPtr(42),
		APIRequestsLeftPct: respPtr(77),
		Sub5hUtilPct:       respPtr(55),
		Sub5hResetAt:       &reset5h,
		Sub5hStatus:        respPtr("allowed_warning"),
		Sub7dUtilPct:       respPtr(80),
		Sub7dResetAt:       &reset7d,
		Sub7dStatus:        respPtr("rejected"),
		BudgetUsedPct:      respPtr(90),
	}

	var rec log.Record
	e.encodeLimits(&rec, host)

	wantInt := map[string]int64{
		"limit.api.tokens_left_pct":   42,
		"limit.api.requests_left_pct": 77,
		"limit.sub.5h.util_pct":       55,
		"limit.sub.5h.reset_at":       1700000000,
		"limit.sub.7d.util_pct":       80,
		"limit.sub.7d.reset_at":       1700600000,
		"limit.budget.used_pct":       90,
	}
	for key, v := range wantInt {
		if got := int64Attr(rec, key); got != v {
			t.Errorf("%s = %d, want %d", key, got, v)
		}
	}
	if got, ok := stringAttr(rec, "limit.sub.5h.status"); !ok || got != "allowed_warning" {
		t.Errorf("limit.sub.5h.status = %q, %v, want allowed_warning, true", got, ok)
	}
	if got, ok := stringAttr(rec, "limit.sub.7d.status"); !ok || got != "rejected" {
		t.Errorf("limit.sub.7d.status = %q, %v, want rejected, true", got, ok)
	}
}

func TestEncodeLimitsOptionalFieldsAbsent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	var rec log.Record
	e.encodeLimits(&rec, LimitFacts{})

	// Every field in §6.6.1 is optional, so an empty LimitFacts writes nothing.
	if rec.AttributesLen() != 0 {
		t.Errorf("AttributesLen() = %d, want 0 for empty LimitFacts (E4)", rec.AttributesLen())
	}
}

func TestEncodeLimitsStatusFallbackToOther(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	host := LimitFacts{
		Sub5hStatus: respPtr("throttled"),
		Sub7dStatus: respPtr(""),
	}

	var rec log.Record
	e.encodeLimits(&rec, host)

	if got, ok := stringAttr(rec, "limit.sub.5h.status"); !ok || got != "other" {
		t.Errorf("limit.sub.5h.status = %q, %v, want other, true", got, ok)
	}
	if got, ok := stringAttr(rec, "limit.sub.7d.status"); !ok || got != "other" {
		t.Errorf("limit.sub.7d.status = %q, %v, want other, true", got, ok)
	}
}
