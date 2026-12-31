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
		Currency: "usd",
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
	if v, _ := attrString(attrs, "cg.ping.currency"); v != "usd" {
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

// TestEncodePingCurrencyFallsBackToOther checks that cg.ping.currency is checked against its enum
// (usd | credits | other), the same as cost.currency (§6.7), rather than sent verbatim (E1).
func TestEncodePingCurrencyFallsBackToOther(t *testing.T) {
	e := testEmitter(t, &recordingLogger{})
	cost := 1.0
	f := PingHostFields{Cost: &cost, Currency: "USD"} // wrong case: not in the enum
	attrs := flattenStrings(e.encodePing("", accountant.CallUsage{}, f))
	if v, _ := attrString(attrs, "cg.ping.currency"); v != "other" {
		t.Errorf("cg.ping.currency = %q, want other", v)
	}
}

// TestEncodePingSummaryRefresh checks that cg.ping.summary_refresh carries each enum value, is
// absent when empty (E4), and falls back to "other" on an unknown value, the same as every other
// ping enum. The refresh decision moved here from the request's cg.summary.refresh: see
// docs/events/events.md §6.9.1, §6.10.
func TestEncodePingSummaryRefresh(t *testing.T) {
	e := testEmitter(t, &recordingLogger{})
	for _, v := range []string{"paid", "not_worth_it", "other"} {
		attrs := flattenStrings(e.encodePing("", accountant.CallUsage{}, PingHostFields{SummaryRefresh: v}))
		if got, ok := attrString(attrs, "cg.ping.summary_refresh"); !ok || got != v {
			t.Errorf("SummaryRefresh %q: cg.ping.summary_refresh = %q, %v, want %q", v, got, ok, v)
		}
	}
	attrs := flattenStrings(e.encodePing("", accountant.CallUsage{}, PingHostFields{SummaryRefresh: "guessed"}))
	if got, _ := attrString(attrs, "cg.ping.summary_refresh"); got != "other" {
		t.Errorf("cg.ping.summary_refresh = %q, want other", got)
	}
	attrs = flattenStrings(e.encodePing("", accountant.CallUsage{}, PingHostFields{}))
	if _, ok := attrString(attrs, "cg.ping.summary_refresh"); ok {
		t.Errorf("cg.ping.summary_refresh present on an empty value, want absent")
	}
}
