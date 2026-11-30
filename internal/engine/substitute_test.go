package engine

import (
	"math"
	"testing"
	"time"
)

type flatPricer struct{}

func (flatPricer) PriceAt(_ string, _ time.Time, t Tier, _ int64) (float64, bool) {
	switch t {
	case TierInput:
		return 3e-6, false
	case TierCacheRead:
		return 0.3e-6, false
	case TierCacheWrite5m:
		return 3.75e-6, false
	case TierCacheWrite1h:
		return 6e-6, false
	case TierOutput:
		return 15e-6, false
	}
	return 0, true
}

func sub(u, r *CallUsage) Substitute {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := Substitute{Session: "s", Model: "m", Host: "h", Operator: "sweep",
		At: at, Window: at.Add(-4 * time.Minute), TTL: 5 * time.Minute, Replaced: r}
	if u != nil {
		s.Usage = *u
	}
	return s
}

func sum(ops []Operation) (total CallUsage) {
	for _, op := range ops {
		c := op.Call.Usage
		total.Input += c.Input
		total.CacheRead += c.CacheRead
		total.CacheWrite += c.CacheWrite
		total.CacheWrite1h += c.CacheWrite1h
		total.Output += c.Output
	}
	return total
}

func opFor(ops []Operation, operator string) *Operation {
	for i := range ops {
		if ops[i].Operator == operator {
			return &ops[i]
		}
	}
	return nil
}

// A substitute that replaced a 5-minute ping: the ping's read stays with the keeper, the rest is the sweep's.
func TestSubstituteReplacingA5mPingSplitsReadFromTheRest(t *testing.T) {
	call := CallUsage{Usage: Usage{Input: 800, CacheRead: 270000, CacheWrite: 1200}, Output: 300}
	ping := CallUsage{Usage: Usage{Input: 10, CacheRead: 270000}, Output: 1}
	s := sub(&call, &ping)
	ops, facts := SubstituteOps(s, Billing{Mode: BillingAPI}, nil)

	k, c := opFor(ops.Ops, "keeper"), opFor(ops.Ops, s.Operator)
	if k == nil || c == nil || len(ops.Ops) != 2 {
		t.Fatalf("want a keeper spend and a component spend, got %+v", ops.Ops)
	}
	if k.Call.Usage.CacheRead != 270000 || k.Call.Usage.Input != 10 || k.Call.Usage.Output != 1 || k.Call.Usage.CacheWrite != 0 {
		t.Fatalf("keeper part = %+v", k.Call.Usage)
	}
	if c.Call.Usage.CacheRead != 0 || c.Call.Usage.Input != 790 || c.Call.Usage.CacheWrite != 1200 || c.Call.Usage.Output != 299 {
		t.Fatalf("component part = %+v", c.Call.Usage)
	}
	if k.ChangeID != PingWindowID("", s.Window) || facts.PingWindow != k.ChangeID || c.ChangeID != "" {
		t.Fatalf("change ids: keeper %q facts %q component %q", k.ChangeID, facts.PingWindow, c.ChangeID)
	}
	if facts.PingUsage != call.Usage || facts.PingTTL != 5*time.Minute || !facts.LastPing.Equal(s.At) {
		t.Fatalf("facts = %+v", facts)
	}
	res := ComputeStandalone(ops)
	if len(res.Unpriced) != 0 || len(res.Ops) != 2 {
		t.Fatalf("result = %+v", res)
	}
}

// A substitute that replaced a 1-hour ping: the ping's write at 1 hour stays with the keeper.
func TestSubstituteReplacingA1hPingKeepsTheOneHourWriteWithTheKeeper(t *testing.T) {
	call := CallUsage{Usage: Usage{Input: 800, CacheRead: 100000, CacheWrite: 171200, CacheWrite1h: 171200}, Output: 300}
	ping := CallUsage{Usage: Usage{Input: 10, CacheRead: 100000, CacheWrite: 170000, CacheWrite1h: 170000}, Output: 1}
	s := sub(&call, &ping)
	s.TTL = time.Hour
	ops, facts := SubstituteOps(s, Billing{}, nil)
	k, c := opFor(ops.Ops, "keeper"), opFor(ops.Ops, s.Operator)
	if k == nil || c == nil {
		t.Fatalf("ops = %+v", ops.Ops)
	}
	if k.Call.Usage.CacheWrite != 170000 || k.Call.Usage.CacheWrite1h != 170000 || k.Call.Usage.CacheRead != 100000 {
		t.Fatalf("keeper part = %+v", k.Call.Usage)
	}
	if c.Call.Usage.CacheWrite != 1200 || c.Call.Usage.CacheWrite1h != 1200 || c.Call.Usage.CacheRead != 0 {
		t.Fatalf("component part = %+v", c.Call.Usage)
	}
	if facts.PingTTL != time.Hour {
		t.Fatalf("PingTTL = %v", facts.PingTTL)
	}
	if got := sum(ops.Ops); got != (CallUsage{Usage: call.Usage, Output: call.Output}) {
		t.Fatalf("parts add to %+v, want %+v", got, call)
	}
}

// A 1-hour token that does not fit in the component part goes back to the keeper, so no token is lost.
func TestSubstituteKeepsEveryOneHourToken(t *testing.T) {
	call := CallUsage{Usage: Usage{CacheRead: 1000, CacheWrite: 100, CacheWrite1h: 100}}
	ping := CallUsage{Usage: Usage{CacheRead: 1000, CacheWrite: 50}}
	ops, _ := SubstituteOps(sub(&call, &ping), Billing{}, nil)
	got := sum(ops.Ops)
	if got.CacheWrite1h != 100 || got.CacheWrite != 100 {
		t.Fatalf("sum = %+v", got)
	}
	for _, op := range ops.Ops {
		if u := op.Call.Usage; u.CacheWrite1h > u.CacheWrite {
			t.Fatalf("%s part has 1h %d above write %d", op.Operator, u.CacheWrite1h, u.CacheWrite)
		}
	}
}

// A substitute that replaced no ping: all of it is the component's spend, and there are no ping facts.
func TestSubstituteReplacingNoPingIsAllTheComponents(t *testing.T) {
	call := CallUsage{Usage: Usage{Input: 800, CacheRead: 270000}, Output: 300}
	s := sub(&call, nil)
	ops, facts := SubstituteOps(s, Billing{}, nil)
	if len(ops.Ops) != 1 || ops.Ops[0].Operator != s.Operator || ops.Ops[0].Call.Usage != call {
		t.Fatalf("ops = %+v", ops.Ops)
	}
	if facts != (PingFacts{}) {
		t.Fatalf("facts = %+v, want none", facts)
	}
}

// The two parts add up to the call, in tokens and in dollars (within float rounding).
func TestSubstitutePartsAddUpToTheCall(t *testing.T) {
	cases := []struct{ call, ping CallUsage }{
		{CallUsage{Usage: Usage{Input: 800, CacheRead: 270000, CacheWrite: 1200}, Output: 300}, CallUsage{Usage: Usage{Input: 10, CacheRead: 270000}, Output: 1}},
		{CallUsage{Usage: Usage{Input: 5, CacheRead: 100}, Output: 2}, CallUsage{Usage: Usage{Input: 10, CacheRead: 270000}, Output: 1}}, // ping larger than the call
		{CallUsage{Usage: Usage{CacheRead: 100, CacheWrite: 7, CacheWrite1h: 7}}, CallUsage{Usage: Usage{CacheRead: 100}}},
	}
	for i, tc := range cases {
		tc.call.CostUSD = 0.05
		ops, _ := SubstituteOps(sub(&tc.call, &tc.ping), Billing{}, flatPricer{})
		want := CallUsage{Usage: tc.call.Usage, Output: tc.call.Output}
		if got := sum(ops.Ops); got != want {
			t.Fatalf("case %d: tokens %+v, want %+v", i, got, want)
		}
		var usd, tok float64
		for _, op := range ops.Ops {
			usd += op.Call.Usage.CostUSD
			c := op.Call.Usage
			d, _ := RequestCost(RequestCostInput{Model: "m", Billed: c.Usage, Output: c.Output, PromptTokens: op.Call.PromptTokens}, flatPricer{})
			tok += d
		}
		if math.Abs(usd-0.05) > 1e-12 {
			t.Fatalf("case %d: stated cost split sums to %v, want 0.05", i, usd)
		}
		d, _ := RequestCost(RequestCostInput{Model: "m", Billed: tc.call.Usage, Output: tc.call.Output}, flatPricer{})
		if math.Abs(tok-d) > 1e-12 {
			t.Fatalf("case %d: priced parts %v, priced call %v", i, tok, d)
		}
	}
}

// With no pricer the stated cost cannot be split, so both parts drop it and the host prices the tokens.
func TestSubstituteWithoutAPricerDropsTheStatedCostOfBothParts(t *testing.T) {
	call := CallUsage{Usage: Usage{Input: 800, CacheRead: 1000}, Output: 3, CostUSD: 0.01}
	ping := CallUsage{Usage: Usage{CacheRead: 1000}}
	ops, _ := SubstituteOps(sub(&call, &ping), Billing{}, nil)
	for _, op := range ops.Ops {
		if op.Call.Usage.CostUSD != 0 {
			t.Fatalf("%s kept CostUSD %v", op.Operator, op.Call.Usage.CostUSD)
		}
	}
}

// A call that equals its ping leaves the component nothing, so it books no component spend.
func TestSubstituteEqualToItsPingBooksOnlyTheKeeper(t *testing.T) {
	u := CallUsage{Usage: Usage{Input: 10, CacheRead: 5000}, Output: 1}
	ops, _ := SubstituteOps(sub(&u, &u), Billing{}, nil)
	if len(ops.Ops) != 1 || ops.Ops[0].Operator != "keeper" {
		t.Fatalf("ops = %+v", ops.Ops)
	}
}

// Fail-safe: missing usage is one unknown spend for the component and nothing for the keeper.
func TestSubstituteWithMissingUsageIsOneUnknownComponentSpend(t *testing.T) {
	ping := CallUsage{Usage: Usage{CacheRead: 5000}}
	s := sub(nil, &ping)
	ops, facts := SubstituteOps(s, Billing{}, flatPricer{})
	if len(ops.Ops) != 1 || ops.Ops[0].Operator != s.Operator {
		t.Fatalf("ops = %+v", ops.Ops)
	}
	if facts != (PingFacts{}) {
		t.Fatalf("facts = %+v", facts)
	}
	res := ComputeStandalone(ops)
	if len(res.Unpriced) != 1 || res.Unpriced[0].Reason != ReasonPingResultUnknown {
		t.Fatalf("unpriced = %+v", res.Unpriced)
	}
}

// Fail-safe: a bad replaced usage or a bad call usage never makes the keeper take a guess.
func TestSubstituteWithBadUsageGoesWholeToTheComponent(t *testing.T) {
	call := CallUsage{Usage: Usage{Input: 5, CacheRead: 1000}, Output: 1}
	bad := CallUsage{Usage: Usage{CacheRead: -1}}
	ops, _ := SubstituteOps(sub(&call, &bad), Billing{}, nil)
	if len(ops.Ops) != 1 || ops.Ops[0].Operator == "keeper" || ops.Ops[0].Call.Usage != call {
		t.Fatalf("bad replaced: ops = %+v", ops.Ops)
	}
	over := CallUsage{Usage: Usage{CacheWrite: 1, CacheWrite1h: 2}}
	ops, _ = SubstituteOps(sub(&call, &over), Billing{}, nil)
	if len(ops.Ops) != 1 || ops.Ops[0].Operator == "keeper" {
		t.Fatalf("1h above write: ops = %+v", ops.Ops)
	}
	badCallU := CallUsage{Usage: Usage{CacheRead: -5}, Output: 1}
	ping := CallUsage{Usage: Usage{CacheRead: 1}}
	ops, _ = SubstituteOps(sub(&badCallU, &ping), Billing{}, nil)
	if len(ops.Ops) != 1 || ops.Ops[0].Operator == "keeper" {
		t.Fatalf("bad call: ops = %+v", ops.Ops)
	}
	res := ComputeStandalone(ops)
	if len(res.Checks) != 1 || res.Checks[0].Check != CheckBadUsage {
		t.Fatalf("checks = %+v", res.Checks)
	}
	// A replaced ping with no tokens at all is no ping.
	ops, _ = SubstituteOps(sub(&call, &CallUsage{}), Billing{}, nil)
	if len(ops.Ops) != 1 || ops.Ops[0].Operator == "keeper" {
		t.Fatalf("empty replaced: ops = %+v", ops.Ops)
	}
}

// A named thread keeps its ID in the keeper's change.
func TestSubstituteOnANamedThread(t *testing.T) {
	call := CallUsage{Usage: Usage{CacheRead: 100, Input: 5}, Output: 1}
	ping := CallUsage{Usage: Usage{CacheRead: 100}}
	s := sub(&call, &ping)
	s.ThreadID = "side"
	ops, facts := SubstituteOps(s, Billing{}, nil)
	if ops.Thread.ID != "side" || facts.PingWindow != PingWindowID("side", s.Window) {
		t.Fatalf("thread %q window %q", ops.Thread.ID, facts.PingWindow)
	}
}
