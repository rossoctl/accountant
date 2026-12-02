package events

import (
	"encoding/json"
	"testing"

	"github.com/rossoctl/accountant"
)

func TestEncodePingSentWithTokens(t *testing.T) {
	e := testEmitter(t, &recordingLogger{})
	idx := 1
	cost := 0.0123
	f := PingHostFields{
		Kind:     "sweep_question",
		Index:    &idx,
		Outcome:  "sent",
		Cost:     &cost,
		Currency: "USD",
	}
	usage := accountant.CallUsage{
		Usage:  accountant.Usage{Input: 10, CacheRead: 8000, CacheWrite: 1200, CacheWrite1h: 1000},
		Output: 42,
	}
	attrs := flattenStrings(e.encodePing("ka:main:2026-01-01T00:00:00Z", usage, f))

	window, ok := attrString(attrs, "cg.ping.window")
	if !ok || len(window) != 32 {
		t.Errorf("cg.ping.window = %q (len %d), want a 32-char hash", window, len(window))
	}
	if v, _ := attrString(attrs, "cg.ping.kind"); v != "sweep_question" {
		t.Errorf("cg.ping.kind = %q", v)
	}
	if v, _ := attrString(attrs, "cg.ping.outcome"); v != "sent" {
		t.Errorf("cg.ping.outcome = %q", v)
	}
	if v, _ := attrString(attrs, "cg.ping.currency"); v != "USD" {
		t.Errorf("cg.ping.currency = %q", v)
	}
	tokens, ok := attrString(attrs, "cg.ping.tokens")
	if !ok {
		t.Fatalf("cg.ping.tokens absent on a sent ping")
	}
	var m map[string]int
	if err := json.Unmarshal([]byte(tokens), &m); err != nil {
		t.Fatalf("tokens JSON: %v", err)
	}
	if m["input"] != 10 || m["cache_read"] != 8000 || m["cache_write_1h"] != 1000 || m["cache_write_5m"] != 200 || m["output"] != 42 {
		t.Errorf("tokens tier map wrong: %v", m)
	}
}

func TestEncodePingRefusedNoTokens(t *testing.T) {
	e := testEmitter(t, &recordingLogger{})
	f := PingHostFields{
		Kind:         "plain",
		Outcome:      "refused",
		RefuseReason: "evicted", // accepted (earlier host form), not "other"
	}
	usage := accountant.CallUsage{Usage: accountant.Usage{Input: 5}}
	attrs := flattenStrings(e.encodePing("ka:main:x", usage, f))

	if _, ok := attrString(attrs, "cg.ping.tokens"); ok {
		t.Errorf("cg.ping.tokens must be absent on a refused ping")
	}
	if v, _ := attrString(attrs, "cg.ping.refuse_reason"); v != "evicted" {
		t.Errorf("cg.ping.refuse_reason = %q, want evicted", v)
	}
}

func TestEncodePingUnknownEnumsBecomeOther(t *testing.T) {
	e := testEmitter(t, &recordingLogger{})
	f := PingHostFields{
		Kind:         "teleport",
		Outcome:      "maybe",
		RefuseReason: "because",
		ErrorKind:    "denied", // excluded from a ping's list -> other
	}
	attrs := flattenStrings(e.encodePing("", accountant.CallUsage{}, f))
	if v, _ := attrString(attrs, "cg.ping.kind"); v != "other" {
		t.Errorf("cg.ping.kind = %q, want other", v)
	}
	if v, _ := attrString(attrs, "cg.ping.outcome"); v != "other" {
		t.Errorf("cg.ping.outcome = %q, want other", v)
	}
	if v, _ := attrString(attrs, "cg.ping.refuse_reason"); v != "other" {
		t.Errorf("cg.ping.refuse_reason = %q, want other", v)
	}
	if v, _ := attrString(attrs, "cg.ping.error_kind"); v != "other" {
		t.Errorf("cg.ping.error_kind = %q, want other (denied excluded)", v)
	}
	if _, ok := attrString(attrs, "cg.ping.window"); ok {
		t.Errorf("cg.ping.window must be absent for an empty window")
	}
}
