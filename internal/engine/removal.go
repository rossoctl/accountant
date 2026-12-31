package engine

import (
	"math"
	"time"
)

// HeadTier is the tier the head of a request's prefix was billed at. Any cache read means the head was
// read. Else any cache write means the request created it, at the one-hour rate when CacheWrite1h is
// above 0 (CacheWrite1h is part of CacheWrite, never an addition to it). Else the head was fresh input.
//
// Why 1h on a mixed write: the provider's constraint is that longer lifetimes come before shorter ones in
// prompt order (tools, system, messages; docs/cached-prefix.md). So when any 1h tokens were written,
// the first breakpoint, which ends the head, is 1h. See docs/design.md §6.6. HeadLifetimeOneHour answers
// the same question about a write (CacheWrite1h > 0), for a host deciding what to pass Request.LowerTTL;
// if this rule ever needs to change, change that one with it.
//
// A change that takes tokens out of the head, such as a tool declaration, saves them at this tier.
func HeadTier(u Usage) Tier {
	switch {
	case u.CacheRead > 0:
		return TierCacheRead
	case u.CacheWrite > 0 && u.CacheWrite1h > 0:
		return TierCacheWrite1h
	case u.CacheWrite > 0:
		return TierCacheWrite5m
	}
	return TierInput
}

// RemovalInput is one change that took tokens out of the head of a request, and maybe put some back
// (a list of names that stands for the removed definitions).
type RemovalInput struct {
	Model string
	At    time.Time
	// Tier is the tier the head was billed at: [HeadTier] of the usage of the request sent.
	Tier Tier
	// Prompt is the billed size of the request sent: input plus cache read plus cache write. 0 means
	// the host does not know it.
	Prompt int64
	// Removed is the tokens the change took out, in the host's own tokenizer units.
	Removed int
	// Added is the tokens the change put back at the same tier. 0 for a plain removal.
	Added int
	// Factor is the host's tokenizer correction: the ratio of the provider's token count to the
	// host's. The figure applies it once, to Removed and to Added, in size and in dollars. 0 or less
	// means 1. The library knows no tokenizer, so the host gives it.
	Factor float64
	// RemovedBytes and AddedBytes are the bytes of text the change took out and put back. They are used
	// only when Ratio is set.
	RemovedBytes, AddedBytes int
	// Ratio is the request ratio of the request sent: [Result.Ratio], or one rebuilt with
	// [RatioFromText]. When it is set, Removed and Added are Ratio.Tokens of the two byte counts, in the
	// provider's own tokens, the same conversion as [Compute]. Removed, Added and Factor are then
	// ignored: the factor is 1. A rebuilt ratio ([RatioFromText]) prices TEXT bytes only: it holds no media or opaque state, so pass the bytes of text. A capped ratio makes the figure Estimated. When it is nil, nothing changes: Removed, Added and Factor apply.
	Ratio *Ratio
	// Unsized says that the host has no prompt size. The pricer then gets size 0, the rate of a small
	// request, for both sides.
	Unsized bool
	// Endpoint is the upstream endpoint the request was billed on, for a host whose rates are keyed by
	// endpoint. It is passed to the pricer in [RequestContext].Endpoint, unchanged. "" (the default)
	// means the model alone decides the rate, as before.
	Endpoint string
}

// RemovalFigure is [RemovalSaving] in money.
type RemovalFigure struct {
	// SavedUSD is the Removed tokens at the size without the change: Prompt plus the net tokens removed.
	SavedUSD float64
	// AddedUSD is the Added tokens at the billed size (the size of the request sent).
	AddedUSD float64
	// NetUSD is SavedUSD minus AddedUSD.
	NetUSD float64
	// PerTokenUSD is the price of one removed token at the size without the
	// change. With a nil Ratio it is the host's token with the factor included. With a Ratio it is the provider's
	// token and the factor is 1. A host that splits a removal between names uses it. It does not depend on Removed, except
	// through the size.
	PerTokenUSD float64
	// Tier is the tier the tokens were priced at.
	Tier Tier
	// Estimated is true when a rate the pricer gave is an estimate, or the Ratio is capped.
	Estimated bool
	// Version is RulesVersion, the version of the rules that made the figure (R46). A host that records the
	// figure stores it as OpsVersion.
	Version int
}

// RulesVersion is the version of the accountant rules (R46). Result.Version and RemovalFigure.Version carry it. It is 4:
// 2: the cache split effect was removed, so a request with a cache-split item prices differently (see design §6.6).
// 3: Option B (accountant#200): a carried change can end by item fingerprints, and a pure removal is stored at the start of its range (accountant#149). The Ratio API did not change it: the Ratio
// path is opt-in, and a nil Ratio changes no figure.
// 4: R58 (accountant#250): a break whose rewrite span starts in the baseline cut is charged InBaseline once for each
// cut, because the baseline's own compaction would also have caused it.
const RulesVersion = 4

// RemovalSaving prices a change that took tokens out of the head of a request. It is the one formula for
// a tool declaration filter and for tool deferral, so a host never prices such a saving itself.
//
// The tokens are Removed times Factor. With a Ratio, they are the Ratio's tokens of RemovedBytes, and the
// factor is 1. They are priced at the tier the head was billed at. The size
// that picks the rate is the billed size plus the net tokens removed, rounded up: the request without
// the change. Rounding up errs to the larger size, so a token at a price line is never put in the
// cheaper side. Added tokens price at the billed size, because the request sent carried them.
//
// It is deterministic and does no I/O. A model the pricer does not know gives rate 0 and Estimated.
func RemovalSaving(in RemovalInput, p SizedPricer) RemovalFigure {
	f := in.Factor
	if f <= 0 {
		f = 1
	}
	if in.Ratio != nil {
		in.Removed, in.Added, f = in.Ratio.Tokens(in.RemovedBytes), in.Ratio.Tokens(in.AddedBytes), 1
	}
	var billed, without int64
	if !in.Unsized {
		billed = max(in.Prompt, 0)
		without = max(billed+int64(math.Ceil(f*float64(in.Removed)-f*float64(in.Added))), 0)
	}
	out := RemovalFigure{Tier: in.Tier, Version: RulesVersion}
	rs, es := p.PriceAt(in.Model, in.At, in.Tier, RequestContext{PromptTokens: without, Endpoint: in.Endpoint})
	out.SavedUSD = f * float64(in.Removed) * rs
	out.Estimated = es
	out.PerTokenUSD = f * rs
	if in.Added > 0 {
		ra, ea := p.PriceAt(in.Model, in.At, in.Tier, RequestContext{PromptTokens: billed, Endpoint: in.Endpoint})
		out.AddedUSD = f * float64(in.Added) * ra
		out.Estimated = out.Estimated || ea
	}
	if in.Ratio != nil && in.Ratio.Capped() {
		out.Estimated = true // a capped ratio is a floor (§5.3): the tokens it gives are an estimate
	}
	out.NetUSD = out.SavedUSD - out.AddedUSD
	return out
}
