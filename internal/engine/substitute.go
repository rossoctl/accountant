package engine

import (
	"math"
	"time"
)

// Substitute is a model call that went out IN PLACE OF a planned keep-alive ping: the sweep question,
// or the summary call. Its bill splits in two. The part the replaced ping would have cost stays with
// the keeper (cache management). Only the rest counts against Operator, the component that asked. The
// host gives facts only: the call's own usage and the usage of the ping it replaced. The library
// computes the split, so every host books the same figures.
type Substitute struct {
	Session, ThreadID, Model, Host string
	// Operator is the component that asked for the call (for example a sweep component).
	Operator string
	// Usage is what the call billed, as its response states it.
	Usage CallUsage
	At    time.Time // when the call started
	// Window is the start of the idle gap the call served. It is the window of the replaced ping.
	Window time.Time
	// TTL is the TTL the call asked on its breakpoints (5m or 1h). 0 = not known.
	TTL time.Duration
	// Replaced is the usage the replaced ping would have billed, in tokens: the prefix it reads, the
	// cache write it makes (with its 1-hour part, when it switches the entry to 1 hour), and its output.
	// nil means the call replaced no ping: all of its cost is the component's spend. A Replaced that is
	// not a valid usage (negative, above the cap, CacheWrite1h above CacheWrite) counts as nil.
	Replaced *CallUsage
}

// splitUsage splits call into the keeper part and the component part. Each field of the keeper part is
// the smaller of the call's field and the replaced ping's field. The component part is the rest, so
// the two parts add up to call in every field, and the 1-hour part of each stays within its write.
func splitUsage(call, replaced CallUsage) (keeper, rest CallUsage) {
	keeper.Input = min(call.Input, replaced.Input)
	keeper.CacheRead = min(call.CacheRead, replaced.CacheRead)
	keeper.CacheWrite = min(call.CacheWrite, replaced.CacheWrite)
	keeper.Output = min(call.Output, replaced.Output)
	keeper.CacheWrite1h = min(call.CacheWrite1h, replaced.CacheWrite1h, keeper.CacheWrite)

	rest.Input = call.Input - keeper.Input
	rest.CacheRead = call.CacheRead - keeper.CacheRead
	rest.CacheWrite = call.CacheWrite - keeper.CacheWrite
	rest.Output = call.Output - keeper.Output
	rest.CacheWrite1h = min(call.CacheWrite1h-keeper.CacheWrite1h, rest.CacheWrite)
	// A 1-hour token that did not fit in the rest goes back to the keeper, which has room for it.
	keeper.CacheWrite1h += call.CacheWrite1h - keeper.CacheWrite1h - rest.CacheWrite1h
	return keeper, rest
}

func validReplaced(u CallUsage) bool {
	return !badUsage(u.Usage) && u.Output >= 0 && int64(u.Output) <= maxTierTokens
}

// SubstituteOps turns a substitute call into a RequestOps and returns the facts for the thread's next
// real request. Price the RequestOps with ComputeStandalone.
//
//   - With a valid Replaced: two spends. The keeper's spend (Operator "keeper", ChangeID
//     PingWindowID(thread, Window)) holds the part the ping would have billed. The component's spend
//     (Operator s.Operator, empty ChangeID) holds the rest. A component part with no tokens is left out.
//     PingFacts are those of the call, as PingOps gives them: the call renewed the entry as a ping does.
//   - With no Replaced: one spend of the whole call, for s.Operator. The PingFacts are zero, because
//     no ping happened.
//   - With a Usage that is all zero (no response to read): one spend for s.Operator with that empty
//     usage, which Compute marks as unknown. The keeper gets no part, because its share is not known.
//   - With a Usage that is not valid: the whole call goes to s.Operator, and Compute flags it (check 8).
//
// Both parts carry PromptTokens, the size of the whole call, so the host picks the price tier of the
// call, not of each part. When Usage.CostUSD is above 0 and the call is split, p divides it by the
// dollars of the two parts (priced with [RequestCost]). With p nil, or with parts that price to 0, both
// parts have CostUSD 0 and the host prices them from their tokens.
func SubstituteOps(s Substitute, b Billing, p SizedPricer) (RequestOps, PingFacts) {
	id := pingThread(s.ThreadID)
	out := RequestOps{
		Version: 1,
		Session: s.Session,
		Thread:  Thread{ID: id},
		Model:   s.Model,
		At:      s.At,
		Billing: b,
	}
	comp := func(u CallUsage, prompt int64) Operation {
		return Operation{Kind: KindSpend, Operator: s.Operator,
			Call: &ModelCall{Host: s.Host, Model: s.Model, Usage: u, PromptTokens: prompt}}
	}
	whole := func() (RequestOps, PingFacts) {
		out.Ops = []Operation{comp(s.Usage, 0)}
		return out, PingFacts{}
	}
	u := s.Usage
	bad := badCall(Operation{Kind: KindSpend, Call: &ModelCall{Usage: u}})
	if s.Replaced == nil || u == (CallUsage{}) || bad || !validReplaced(*s.Replaced) || *s.Replaced == (CallUsage{}) {
		return whole()
	}
	keeper, rest := splitUsage(u, *s.Replaced)
	prompt := int64(u.Input) + int64(u.CacheRead) + int64(u.CacheWrite)
	if u.CostUSD > 0 && p != nil && !math.IsNaN(u.CostUSD) {
		kd, _ := RequestCost(RequestCostInput{Model: s.Model, At: s.At, Billed: keeper.Usage, Output: keeper.Output, PromptTokens: prompt}, p)
		rd, _ := RequestCost(RequestCostInput{Model: s.Model, At: s.At, Billed: rest.Usage, Output: rest.Output, PromptTokens: prompt}, p)
		if kd+rd > 0 {
			keeper.CostUSD = u.CostUSD * kd / (kd + rd)
			rest.CostUSD = u.CostUSD - keeper.CostUSD
		}
	}
	change := PingWindowID(s.ThreadID, s.Window)
	k := Operation{Kind: KindSpend, Operator: "keeper", ChangeID: change,
		Call: &ModelCall{Host: s.Host, Model: s.Model, Usage: keeper, PromptTokens: prompt}}
	out.Ops = []Operation{k}
	if rest != (CallUsage{}) {
		out.Ops = append(out.Ops, comp(rest, prompt))
	}
	return out, PingFacts{LastPing: s.At, PingWindow: change, PingUsage: u.Usage, PingTTL: s.TTL}
}
