package engine

import (
	"math"
	"testing"
	"time"
)

// callRates is a pricer whose rate depends on the model, the tier, the prompt size and the endpoint, so
// a test sees when any of them is wrong. Model "unknown" has no rates: (0, estimated). Model "guess" has
// a fallback rate: (rate, estimated).
type callRates struct{}

func (callRates) PriceAt(model string, _ time.Time, t Tier, req RequestContext) (float64, bool) {
	if model == "unknown" {
		return 0, true
	}
	rate := map[Tier]float64{TierInput: 3e-6, TierCacheRead: 0.3e-6, TierCacheWrite5m: 3.75e-6,
		TierCacheWrite1h: 6e-6, TierOutput: 15e-6}[t]
	if model == "big" {
		rate *= 5
	}
	if req.PromptTokens > 200_000 { // a long-context premium on every token
		rate *= 2
	}
	if req.Endpoint == "gw" {
		rate *= 1.1
	}
	return rate, model == "guess"
}

func callAt() time.Time { return time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC) }

// inlineCallUSD prices call as a spend operation of a request, through Figure.
func inlineCallUSD(t *testing.T, reqModel, endpoint string, call ModelCall) (float64, bool) {
	t.Helper()
	res := Result{Ops: []PricedOp{{OpID: "s1", Kind: KindSpend, Operator: "op", Call: &call}}}
	f := Figure(FigureInput{Model: reqModel, At: callAt(), Endpoint: endpoint, Result: res,
		Billed: Usage{Input: 1000}}, callRates{})
	return f.CallUSD, f.Estimated
}

func TestCallCostEqualsTheInlineSpendOfTheSameUsage(t *testing.T) {
	cases := []struct {
		name     string
		reqModel string
		endpoint string
		call     ModelCall
	}{
		{"all tiers", "m", "", ModelCall{Model: "m", Usage: CallUsage{
			Usage: Usage{Input: 1234, CacheRead: 50_000, CacheWrite: 7_000, CacheWrite1h: 3_000}, Output: 777}}},
		{"own model", "m", "", ModelCall{Model: "big", Usage: CallUsage{Usage: Usage{Input: 10, CacheWrite: 9}, Output: 3}}},
		{"no model: the request's", "big", "", ModelCall{Usage: CallUsage{Usage: Usage{Input: 10}, Output: 3}}},
		{"long context at its own size", "m", "", ModelCall{Model: "m", Usage: CallUsage{
			Usage: Usage{Input: 100, CacheRead: 250_000}, Output: 9}}},
		{"endpoint", "m", "gw", ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: 99, CacheWrite1h: 0, CacheWrite: 1}, Output: 1}}},
		{"estimated rate", "m", "", ModelCall{Model: "guess", Usage: CallUsage{Usage: Usage{Input: 5}, Output: 5}}},
		{"output only", "m", "", ModelCall{Model: "m", Usage: CallUsage{Output: 42}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inline, inEst := inlineCallUSD(t, c.reqModel, c.endpoint, c.call)
			late := CallCost(CallPriceInput{Call: c.call, Model: c.reqModel, At: callAt(), Endpoint: c.endpoint}, callRates{})
			if late.Unpriced != "" {
				t.Fatalf("Unpriced = %q, want priced", late.Unpriced)
			}
			if math.Float64bits(late.Amount) != math.Float64bits(inline) {
				t.Errorf("late Amount = %v, inline CallUSD = %v: want the same bits", late.Amount, inline)
			}
			if late.Estimated != inEst {
				t.Errorf("late Estimated = %v, inline = %v", late.Estimated, inEst)
			}
			if late.Amount <= 0 {
				t.Errorf("Amount = %v, want above 0", late.Amount)
			}
		})
	}
}

func TestCallCostTiersAndOwnSize(t *testing.T) {
	call := ModelCall{Model: "m", Usage: CallUsage{
		Usage: Usage{Input: 1000, CacheRead: 2000, CacheWrite: 3000, CacheWrite1h: 1000}, Output: 500}}
	got := CallCost(CallPriceInput{Call: call, At: callAt()}, callRates{})
	want := 1000*3e-6 + 2000*0.3e-6 + 2000*3.75e-6 + 1000*6e-6 + 500*15e-6
	if math.Abs(got.Amount-want) > 1e-12 || got.Estimated || got.Unpriced != "" {
		t.Errorf("CallCost = %+v, want Amount %v, not estimated, priced", got, want)
	}
	if c := got.Cost(); c == nil || *c != got.Amount {
		t.Errorf("Cost() = %v, want a pointer to %v", c, got.Amount)
	}
}

func TestCallCostUnpriced(t *testing.T) {
	cases := []struct {
		name string
		call ModelCall
		want string
	}{
		{"zero usage", ModelCall{Model: "m"}, ReasonPingResultUnknown},
		{"negative count", ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: -1}}}, ReasonBadUsage},
		{"1h above write", ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{CacheWrite: 1, CacheWrite1h: 2}}}, ReasonBadUsage},
		{"NaN stated cost", ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: 1}, CostUSD: math.NaN()}}, ReasonBadUsage},
		{"unknown model", ModelCall{Model: "unknown", Usage: CallUsage{Usage: Usage{Input: 10}, Output: 1}}, ReasonNoRate},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CallCost(CallPriceInput{Call: c.call, At: callAt()}, callRates{})
			if got.Unpriced != c.want || got.Amount != 0 || got.Cost() != nil {
				t.Errorf("CallCost = %+v (Cost %v), want Unpriced %q, Amount 0, Cost nil", got, got.Cost(), c.want)
			}
		})
	}
	if got := CallCost(CallPriceInput{Call: ModelCall{Model: "unknown", Usage: CallUsage{Output: 1}}}, callRates{}); !got.Estimated {
		t.Errorf("unknown model: Estimated = false, want true")
	}
}

// A free rate (0, not estimated) is a real price of 0, not an unknown model.
type freeRates struct{}

func (freeRates) PriceAt(string, time.Time, Tier, RequestContext) (float64, bool) { return 0, false }

func TestCallCostFreeRateIsPricedAtZero(t *testing.T) {
	got := CallCost(CallPriceInput{Call: ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: 10}}}}, freeRates{})
	if got.Unpriced != "" || got.Amount != 0 || got.Estimated || got.Cost() == nil {
		t.Errorf("CallCost = %+v, want priced at 0, not estimated", got)
	}
}

// A stated cost does not change the price: CallCost prices the tokens at the rates, never CostUSD.
func TestCallCostDoesNotReadCostUSD(t *testing.T) {
	got := CallCost(CallPriceInput{Call: ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: 10}, CostUSD: 99}}}, callRates{})
	if math.Abs(got.Amount-10*3e-6) > 1e-15 {
		t.Errorf("Amount = %v, want the rate price %v", got.Amount, 10*3e-6)
	}
}
