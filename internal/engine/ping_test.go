package engine

import (
	"testing"
	"time"
)

func TestPingOpsMakesOneSpendWithTheWindowChangeID(t *testing.T) {
	at := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	win := at.Add(-4 * time.Minute)
	ops, facts := PingOps(Ping{
		Session: "s1", ThreadID: "", Model: "m", Host: "h",
		Usage: CallUsage{Usage: Usage{CacheRead: 1000, Input: 10}, Output: 1},
		At:    at, Window: win,
	}, Billing{Mode: BillingAPI})

	if ops.Thread.ID != "main" {
		t.Fatalf("thread = %q, want main", ops.Thread.ID)
	}
	if ops.Session != "s1" || ops.Model != "m" || !ops.At.Equal(at) || ops.Billing.Mode != BillingAPI {
		t.Fatalf("request fields = %+v", ops)
	}
	if len(ops.Ops) != 1 || ops.Ops[0].Kind != KindSpend || ops.Ops[0].Call == nil {
		t.Fatalf("want one spend with a call, got %+v", ops.Ops)
	}
	if ops.Ops[0].Operator != PingOperator {
		t.Fatalf("Operator = %q, want PingOperator (%q)", ops.Ops[0].Operator, PingOperator)
	}
	if c := ops.Ops[0].Call; c.Host != "h" || c.Model != "m" || c.Usage.CacheRead != 1000 || c.Usage.Output != 1 {
		t.Fatalf("call = %+v", c)
	}
	wantID := "ka:main:" + win.UTC().Format(time.RFC3339)
	if ops.Ops[0].ChangeID != wantID || facts.PingWindow != wantID {
		t.Fatalf("ChangeID = %q, PingWindow = %q, want %q", ops.Ops[0].ChangeID, facts.PingWindow, wantID)
	}
	if !facts.LastPing.Equal(at) {
		t.Fatalf("LastPing = %v, want %v", facts.LastPing, at)
	}
}

// PingOps carries Ping.PromptTokens onto the ping's own ModelCall, for a host that split one provider
// call into this ping (reduced usage) and a later spend (the rest): the pricer must pick the rate
// tier at the whole call's prompt size, not the ping's own smaller usage.
func TestPingOpsCarriesPromptTokensOntoTheCall(t *testing.T) {
	ops, _ := PingOps(Ping{
		Session: "s1", Model: "m",
		Usage:        CallUsage{Usage: Usage{CacheRead: 1000}},
		PromptTokens: 200_600,
	}, Billing{})
	if c := ops.Ops[0].Call; c.PromptTokens != 200_600 {
		t.Fatalf("Call.PromptTokens = %d, want 200600", c.PromptTokens)
	}
}

// A named thread keeps its ID, and a window in another zone gives the same ChangeID (UTC).
func TestPingOpsKeepsANamedThreadAndNormalizesTheWindowToUTC(t *testing.T) {
	zone := time.FixedZone("x", 3*3600)
	win := time.Date(2026, 10, 28, 15, 0, 0, 0, zone)
	ops, facts := PingOps(Ping{Session: "s", ThreadID: "side", Window: win}, Billing{})
	if ops.Thread.ID != "side" {
		t.Fatalf("thread = %q, want side", ops.Thread.ID)
	}
	if want := "ka:side:2026-10-28T12:00:00Z"; facts.PingWindow != want {
		t.Fatalf("PingWindow = %q, want %q", facts.PingWindow, want)
	}
}

// The ping prices as a standalone spend with no ThreadState.
func TestPingOpsPricesStandaloneWithoutAnyThreadState(t *testing.T) {
	at := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	ops, _ := PingOps(Ping{Session: "s", Model: "m", At: at, Window: at,
		Usage: CallUsage{Usage: Usage{CacheRead: 500}, Output: 1}}, Billing{Mode: BillingAPI})
	res := ComputeStandalone(ops)
	if len(res.Ops) != 1 || res.Ops[0].Call == nil || res.Ops[0].Call.Usage.CacheRead != 500 || res.Ops[0].ChangeID == "" {
		t.Fatalf("result = %+v, want the spend with its call, for the host to price", res.Ops)
	}
	if len(res.Unpriced) != 0 {
		t.Fatalf("unpriced = %+v", res.Unpriced)
	}
}

// PingWindowID is the one rule for the window id: it equals what PingOps gives, for the primary
// thread ("" becomes "main") and a named thread, with a window in a non-UTC zone.
func TestPingWindowIDEqualsPingOpsWindow(t *testing.T) {
	win := time.Date(2026, 10, 28, 15, 0, 0, 0, time.FixedZone("x", 3*3600))
	for _, thread := range []string{"", "main", "side"} {
		ops, facts := PingOps(Ping{Session: "s", ThreadID: thread, Window: win}, Billing{})
		got := PingWindowID(thread, win)
		if got != facts.PingWindow || got != ops.Ops[0].ChangeID {
			t.Fatalf("thread %q: PingWindowID = %q, PingWindow = %q, ChangeID = %q",
				thread, got, facts.PingWindow, ops.Ops[0].ChangeID)
		}
	}
	if got, want := PingWindowID("", win), "ka:main:2026-10-28T12:00:00Z"; got != want {
		t.Fatalf("PingWindowID(\"\") = %q, want %q", got, want)
	}
}
