package engine

import "time"

// ReasonNoRate is the [CallPrice].Unpriced reason when the pricer has no rate for the call's model:
// every rate it gave for a tier with tokens was 0 and estimated, the [SizedPricer] form of an unknown
// model. Only [CallCost] gives it. It is never in [Result].Unpriced.
const ReasonNoRate = "no_rate"

// CallPriceInput is one model call that the host made, for [CallCost].
type CallPriceInput struct {
	// Call is the call as the accountant sees it: its model and its usage, as the provider billed it.
	Call ModelCall
	// Model is the model to price at when Call.Model is "". It is the same fallback as
	// [FigureInput].Model gives a spend operation of a request.
	Model string
	// At is the time that picks the rate, for a rate that changes with time. [Figure] prices an inline
	// call at its request's At, so give the parent request's At for the same bits as an inline call.
	At time.Time
	// Endpoint is the endpoint key the host passes to the pricer, as [FigureInput].Endpoint. For a call
	// that a request started, give the endpoint that request gives [Figure], so an inline call and a late
	// call of the same usage get the same rates. "" means the model alone decides the rate.
	Endpoint string
}

// CallPrice is the price of one model call that [CallCost] gives.
type CallPrice struct {
	// Amount is the price in the unit of the host's rate table. The library knows no currency: the
	// host names it. Amount is 0 when Unpriced is not "".
	Amount float64
	// Estimated is true when a rate the pricer gave is a fallback or a guess.
	Estimated bool
	// Unpriced is "" when the call is priced. Otherwise it is the reason:
	//   - [ReasonPingResultUnknown]: the call has no usage (every CallUsage field is 0), as
	//     [ComputeStandalone] says for the same spend;
	//   - [ReasonBadUsage]: a usage count is negative or above the cap, CacheWrite1h is above
	//     CacheWrite, or CostUSD is negative, NaN or infinite (check 8);
	//   - [ReasonNoRate]: the pricer has no rate for the model.
	Unpriced string
}

// Cost is Amount as an optional value: nil when the call is unpriced, so a host sends no cost field
// (absent is unknown, not 0).
func (p CallPrice) Cost() *float64 {
	if p.Unpriced != "" {
		return nil
	}
	v := p.Amount
	return &v
}

// CallCost prices one model call that the host made, with the host's pricer. It uses the rule that
// [Figure] uses for the call of a spend operation, so an inline call (a spend operation of a request)
// and a late call (made after the request's operations were sealed) of the same usage cost the same:
//
//   - the rates are at the call's own model (Call.Model, else Model) and at the call's own prompt size,
//     Input + CacheRead + CacheWrite, never the size of the request that started it -- unless
//     Call.PromptTokens is set, when the rate tier is picked at that size instead (the whole provider
//     call's size, for a call a host split into more than one ledger entry);
//   - each tier is priced at its own rate: Input, CacheRead, CacheWrite minus CacheWrite1h at the
//     5-minute write rate, CacheWrite1h at the 1-hour write rate, and Output;
//   - a tier with no tokens makes no price call, so it cannot mark the price estimated;
//   - Call.Usage.CostUSD is not read. A host that prefers a cost the response stated applies its own
//     rule on top (docs/events/events.md §6.9).
//
// Amount equals [USDFigure].CallUSD of a request whose only priced operation is a spend with the same
// call, at the same At and Endpoint. CallCost is deterministic and does no I/O.
func CallCost(in CallPriceInput, p SizedPricer) CallPrice {
	op := Operation{Kind: KindSpend, Call: &in.Call}
	switch {
	case resultUnknown(op):
		return CallPrice{Unpriced: ReasonPingResultUnknown}
	case badCall(op):
		return CallPrice{Unpriced: ReasonBadUsage}
	}
	model := in.Call.Model
	if model == "" {
		model = in.Model
	}
	fp := figurePricer{p: p, model: model, at: in.At, endpoint: in.Endpoint}
	b := priceCall(&fp, in.Call)
	out := CallPrice{Estimated: b.estimated}
	for i := range tierOrder {
		if b.has[i] {
			out.Amount += b.usd[i]
		}
	}
	if b.asked && !b.rated {
		return CallPrice{Estimated: true, Unpriced: ReasonNoRate}
	}
	return out
}

// callBill is the price of a call's usage, tier by tier, in tierOrder. [Figure] and [CallCost] both
// read it, so the two give the same figure for the same call.
type callBill struct {
	usd       [len(tierOrder)]float64 // the price of each tier, rounded on its own
	has       [len(tierOrder)]bool    // the tier has tokens
	estimated bool                    // a rate is a fallback or a guess
	asked     bool                    // at least one tier had tokens
	rated     bool                    // at least one rate was not the (0, estimated) of a model with no rates
}

// priceCall prices each tier of call.Usage that has tokens. The rate tier is picked at call.PromptTokens
// when it is above 0: the prompt size of the WHOLE provider call, for a call a host split into more than
// one ledger entry (for example a keep-alive ping and a spend). Otherwise the size is the call's own
// usage, as before.
func priceCall(fp *figurePricer, call ModelCall) callBill {
	u := call.Usage
	n := [len(tierOrder)]int{u.Input, u.CacheRead, max(u.CacheWrite-u.CacheWrite1h, 0), u.CacheWrite1h, u.Output}
	size := callSize(u)
	if call.PromptTokens > 0 {
		size = call.PromptTokens
	}
	var b callBill
	for i, t := range tierOrder {
		if n[i] <= 0 {
			continue
		}
		rate, est := fp.rate(t, size)
		// An explicit conversion rounds the product, so a CPU that fuses a multiply and an add gives the
		// same last bit in both callers.
		b.usd[i] = float64(rate * float64(n[i]))
		b.has[i] = true
		b.asked = true
		b.estimated = b.estimated || est
		b.rated = b.rated || rate != 0 || !est
	}
	return b
}
