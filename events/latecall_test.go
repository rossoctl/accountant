package events

import (
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

// lateCall is a priced late call of a declared reason, with usage, as a host builds it.
func lateCall() LateCall {
	return LateCall{
		Session:         "s1",
		Thread:          accountant.Thread{ID: "sub:1", Parent: "main"},
		ID:              "call-9",
		ParentRequestID: "req-3",
		At:              time.Date(2026, 12, 27, 14, 46, 0, 0, time.UTC),
		Call: accountant.ModelCall{Model: "claude-sonnet-4-5", Host: "api.example",
			Usage: accountant.CallUsage{Usage: accountant.Usage{Input: 900, CacheWrite: 5000, CacheWrite1h: 5000}, Output: 300}},
		Cost:      floatp(2.93),
		Currency:  "usd",
		Reason:    "retry_after_error",
		Component: "summarizer",
		Purpose:   "summary",
		Status:    200,
		LatencyMs: intp(812),
	}
}

// TestBuildLateCallEventFields checks the §6.15 fields of a late call, and that call.parent_request_hash
// equals the request_hash of the parent request event.
func TestBuildLateCallEventFields(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(callNames))
	e.Request(Request{Meta: accountant.RequestMeta{Session: "s1", RequestID: "req-3", At: time.Now()}})
	c := lateCall()
	built := BuildLateCall(c)
	if c.Call.Detached {
		t.Fatalf("BuildLateCall changed its input's Call")
	}
	e.Call(built)
	if len(l.records) != 2 {
		t.Fatalf("got %d records, want 2", len(l.records))
	}
	parent, call := l.records[0], l.records[1]
	reqHash, ok := stringAttr(parent, "request_hash")
	if !ok {
		t.Fatal("the parent request has no request_hash")
	}
	if got, _ := stringAttr(call, "call.parent_request_hash"); got != reqHash {
		t.Errorf("call.parent_request_hash = %q, want the parent's request_hash %q", got, reqHash)
	}
	for key, want := range map[string]string{
		"call.id":        e.hasher.idHash("call", "call-9"),
		"call.reason":    "retry_after_error",
		"call.component": "summarizer",
		"call.purpose":   "summary",
		"call.outcome":   "sent",
		"call.currency":  "usd",
	} {
		if got, ok := stringAttr(call, key); !ok || got != want {
			t.Errorf("%s = %q, %v, want %q", key, got, ok, want)
		}
	}
	if v, _ := findAttr(recordAttrs(call), "call.detached"); !v.AsBool() {
		t.Error("call.detached = false, want true")
	}
	if v, _ := findAttr(recordAttrs(call), "call.cost"); v.AsFloat64() != 2.93 {
		t.Errorf("call.cost = %v, want 2.93", v.AsFloat64())
	}
	if got := int64Attr(call, "call.status"); got != 200 {
		t.Errorf("call.status = %d, want 200", got)
	}
	if got := int64Attr(call, "call.latency_ms"); got != 812 {
		t.Errorf("call.latency_ms = %d, want 812", got)
	}
	for _, key := range []string{"call.error_kind", "call.keepalive.window", "request_hash", "thread.turn"} {
		if hasAttr(call, key) {
			t.Errorf("%s present, want absent", key)
		}
	}
	if !hasAttr(call, "call.tokens") {
		t.Error("call.tokens absent, want present")
	}
}

// TestBuildLateCallAbsentFields checks E4: an unpriced call with no usage, no status, no latency and no
// parent request has none of those fields, and no currency.
func TestBuildLateCallAbsentFields(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(callNames))
	c := lateCall()
	c.Call.Usage = accountant.CallUsage{}
	c.Cost, c.Status, c.LatencyMs, c.ParentRequestID = nil, 0, nil, ""
	e.Call(BuildLateCall(c))
	r := l.records[0]
	for _, key := range []string{"call.cost", "call.currency", "call.tokens", "call.status", "call.latency_ms",
		"call.parent_request_hash", "call.error_kind"} {
		if hasAttr(r, key) {
			t.Errorf("%s present, want absent", key)
		}
	}
	if got, _ := stringAttr(r, "call.outcome"); got != "sent" {
		t.Errorf("call.outcome = %q, want sent", got)
	}
}

// TestBuildLateCallFailure checks the outcome and the error kind of a failed call.
func TestBuildLateCallFailure(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		failure   Failure
		wantKind  string
		wantState string
	}{
		{"400", 400, FailureNone, "upstream_error", "failed"},
		{"500", 500, FailureNone, "upstream_error", "failed"},
		{"429", 429, FailureNone, "rate_limited", "failed"},
		{"timeout", 0, FailureUpstreamTimeout, "upstream_timeout", "failed"},
		{"200", 200, FailureNone, "", "sent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := lateCall()
			c.Status, c.Failure = tc.status, tc.failure
			got := BuildLateCall(c).Host.Fields
			if got.Outcome != tc.wantState || got.ErrorKind != tc.wantKind {
				t.Errorf("outcome %q, error kind %q; want %q, %q", got.Outcome, got.ErrorKind, tc.wantState, tc.wantKind)
			}
		})
	}
}

// TestBuildLateCallReasonNeedsNames checks that a reason the host did not declare becomes "other" (E1).
func TestBuildLateCallReasonNeedsNames(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)
	e.Call(BuildLateCall(lateCall()))
	if got, _ := stringAttr(l.records[0], "call.reason"); got != "other" {
		t.Errorf("call.reason = %q with no Names, want other", got)
	}
}

// TestCallCostOf checks the §6.9 cost rule: a stated cost wins only in US dollars.
func TestCallCostOf(t *testing.T) {
	stated := accountant.ModelCall{Usage: accountant.CallUsage{Usage: accountant.Usage{Input: 1}, CostUSD: 0.5}}
	none := accountant.ModelCall{Usage: accountant.CallUsage{Usage: accountant.Usage{Input: 1}}}
	priced := floatp(0.4)
	for _, tc := range []struct {
		name     string
		call     accountant.ModelCall
		priced   *float64
		currency string
		want     *float64
	}{
		{"stated usd", stated, priced, "usd", floatp(0.5)},
		{"stated credits", stated, priced, "credits", priced},
		{"stated usd, unpriced", stated, nil, "usd", floatp(0.5)},
		{"no stated", none, priced, "usd", priced},
		{"unpriced", none, nil, "usd", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := CallCostOf(tc.call, tc.priced, tc.currency)
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("CallCostOf = %v, want %v", got, tc.want)
			}
			if got != nil && got == tc.priced {
				t.Error("CallCostOf returned the caller's pointer, want a copy")
			}
		})
	}
}
