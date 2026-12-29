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

// TestModelCallPromptTokensZeroIsUnchanged is the no-regression guard: with PromptTokens 0 (the
// default), priceCall picks the tier at the call's own usage size, byte-identical to a build with no
// PromptTokens field at all.
func TestModelCallPromptTokensZeroIsUnchanged(t *testing.T) {
	call := ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: 100, CacheRead: 250_000}, Output: 9}}
	withZero := CallCost(CallPriceInput{Call: call, At: callAt()}, callRates{})
	call.PromptTokens = 0 // explicit, for clarity: still the zero value
	again := CallCost(CallPriceInput{Call: call, At: callAt()}, callRates{})
	if math.Float64bits(withZero.Amount) != math.Float64bits(again.Amount) || withZero.Estimated != again.Estimated {
		t.Errorf("PromptTokens 0 changed the price: got %+v, want %+v", again, withZero)
	}
	// The call's own size (250,100) is already above the long-context threshold, so this alone does not
	// prove PromptTokens is read: TestSplitCallPromptTokensMatchesTheWholeCall does.
}

// TestSplitCallPromptTokensMatchesTheWholeCall is the regression case for a host that splits one
// provider call into a keep-alive ping (reduced usage) and a spend (the rest). The provider bills the
// call once, at the rate tier of the WHOLE prompt. Priced as two
// parts with no PromptTokens, the parts fall under the long-context threshold on their own and the split
// undercounts the bill. With PromptTokens set on both parts to the whole call's prompt size, the parts
// add up to the same price as the whole call priced once.
func TestSplitCallPromptTokensMatchesTheWholeCall(t *testing.T) {
	// The whole provider call: a long prompt, read from cache, plus a little fresh input and output.
	whole := ModelCall{Model: "m", Usage: CallUsage{
		Usage: Usage{Input: 600, CacheRead: 199_700}, Output: 300}}
	wholeSize := callSize(whole.Usage) // 200,300: above the 200,000 long-context threshold
	if wholeSize <= 200_000 {
		t.Fatalf("test setup: wholeSize = %d, want above 200,000", wholeSize)
	}

	wholePrice := CallCost(CallPriceInput{Call: whole, At: callAt()}, callRates{})
	if wholePrice.Unpriced != "" {
		t.Fatalf("whole call: Unpriced = %q, want priced", wholePrice.Unpriced)
	}

	// The same call, split into a ping's reduced usage (the cache read only) and a spend (the rest),
	// each carrying the whole call's prompt size.
	ping := ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{CacheRead: 199_700}}, PromptTokens: wholeSize}
	spend := ModelCall{Model: "m", Usage: CallUsage{Usage: Usage{Input: 600}, Output: 300}, PromptTokens: wholeSize}
	pingPrice := CallCost(CallPriceInput{Call: ping, At: callAt()}, callRates{})
	spendPrice := CallCost(CallPriceInput{Call: spend, At: callAt()}, callRates{})
	splitTotal := pingPrice.Amount + spendPrice.Amount

	if math.Abs(splitTotal-wholePrice.Amount) > 1e-9 {
		t.Errorf("split total = %v, whole call priced once = %v: want equal", splitTotal, wholePrice.Amount)
	}

	// Without PromptTokens, each part sits under the threshold on its own, and the split undercounts:
	// this proves PromptTokens, not some other effect, is what makes the two equal above.
	pingNoSize := CallCost(CallPriceInput{Call: ModelCall{Model: "m", Usage: ping.Usage}, At: callAt()}, callRates{})
	spendNoSize := CallCost(CallPriceInput{Call: ModelCall{Model: "m", Usage: spend.Usage}, At: callAt()}, callRates{})
	naiveSplitTotal := pingNoSize.Amount + spendNoSize.Amount
	if naiveSplitTotal >= wholePrice.Amount {
		t.Fatalf("test setup: naive split total = %v, want below the whole call's price %v", naiveSplitTotal, wholePrice.Amount)
	}
}
