package events

import (
	"math"
	"time"

	"github.com/rossoctl/accountant"
)

// LateCall is one late host call: a model call that the host made after the operations of the request
// that started it were sealed (held until the response, run in the background, or a retry after an
// upstream error). It is in no request's acct.ops, so its accountant.call event is its only record
// (docs/events/events.md §6.15). BuildLateCall turns it into a Call.
type LateCall struct {
	// Session and Thread are the session and the thread of the call.
	Session string
	Thread  accountant.Thread
	// ID is the host's id of the call, unique in the session (Call.ID).
	ID string
	// ParentRequestID is the RequestMeta.RequestID of the request that started the call, "" if none.
	ParentRequestID string
	// At is the time the call started.
	At time.Time

	// Call is the call as the accountant sees it: model, upstream host and usage, as the response billed
	// it. BuildLateCall sets Detached.
	Call accountant.ModelCall

	// Cost is the host's price of the call, in Currency: accountant.CallCost(...).Cost(). nil means
	// unpriced, and call.cost is absent.
	Cost *float64
	// Currency is the unit of the host's rates: "usd", "credits" or "other".
	Currency string

	// Reason is call.reason, from Names.Enums["call.reason"]. Component and Purpose are call.component
	// and call.purpose.
	Reason, Component, Purpose string
	// Status is the upstream status, 0 when the call got no response.
	Status int
	// Failure is the host's class of a failure of the call, FailureNone if none (see ErrorKind).
	Failure Failure
	// Error is the provider error class of a 4xx (providerfacts.ClassifyProviderError), nil if none.
	Error *ErrorClassFacts
	// LatencyMs is send to last byte, nil when unknown.
	LatencyMs *int

	// Identity, ConfigJSON and Extra are as in Call.
	Identity   IdentityFacts
	ConfigJSON string
	Extra      map[string]any
}

// BuildLateCall builds the accountant.call event of one late host call. The host sends the result with
// Emitter.Call. It sets only what follows from the facts; every value comes from l:
//
//   - call.detached is true.
//   - call.tokens is present when the call has usage (any CallUsage field is not 0).
//   - call.outcome is "failed" when Failure is not FailureNone or Status is 400 or above, else "sent".
//   - call.status is Status when it is above 0.
//   - call.error_kind is ErrorKind(Status, Failure).
//   - call.cost is CallCostOf(Call, Cost, Currency), and call.currency is Currency when call.cost is
//     present.
func BuildLateCall(l LateCall) Call {
	call := l.Call
	call.Detached = true
	outcome := "sent"
	if l.Failure != FailureNone || l.Status >= 400 {
		outcome = "failed"
	}
	var status *int
	if l.Status > 0 {
		v := l.Status
		status = &v
	}
	cost := CallCostOf(call, l.Cost, l.Currency)
	currency := ""
	if cost != nil {
		currency = l.Currency
	}
	return Call{
		Session:         l.Session,
		Thread:          l.Thread,
		ID:              l.ID,
		ParentRequestID: l.ParentRequestID,
		At:              l.At,
		Call:            call,
		UsagePresent:    call.Usage != (accountant.CallUsage{}),
		Host: CallHostFacts{
			Identity: l.Identity,
			Fields: CallHostFields{
				Reason:    l.Reason,
				Component: l.Component,
				Purpose:   l.Purpose,
				Outcome:   outcome,
				Status:    status,
				ErrorKind: ErrorKind(l.Status, l.Failure),
				Error:     l.Error,
				LatencyMs: l.LatencyMs,
				Cost:      cost,
				Currency:  currency,
			},
			ConfigJSON: l.ConfigJSON,
		},
		Extra: l.Extra,
	}
}

// CallCostOf is the cost of one host call, by the rule of acct.ops[].call.cost and call.cost
// (docs/events/events.md §6.9): the cost the response stated (CallUsage.CostUSD, in US dollars) when
// it states one, finite and above 0, and currency is "usd", else priced, the host's own price in currency
// (accountant.CallCost(...).Cost()). nil means unknown. A host uses it for CallFacts.Cost of an inline
// call too, so an inline call and a late call of the same usage get the same cost.
func CallCostOf(c accountant.ModelCall, priced *float64, currency string) *float64 {
	if c.Usage.CostUSD > 0 && !math.IsInf(c.Usage.CostUSD, 0) && currency == "usd" {
		v := c.Usage.CostUSD
		return &v
	}
	if priced == nil {
		return nil
	}
	v := *priced
	return &v
}
