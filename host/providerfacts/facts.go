// Package providerfacts gives the accountant.EntryFacts a provider's prompt cache has for a
// model: the cache lifetime its wire dialect promises, from one table (accountant#150). Every
// host built on accountant wrote this table on its own before this package existed. One host's
// own copy explains why it stayed duplicated instead of shared from the start: some hosts must not
// import another host's own library, and a host's own provider type is a host dependency this
// table does not need -- it only needs to know the wire dialect, not which company serves it.
//
// ClassifyProviderError (providererror.go) is the second fact this package reads from a provider: the
// fixed class and the numbers of a 4xx error body, never its text.
//
// Classify (choosing a Provider from a request) stays with each host: it is whichever host's own
// routing already decided -- an endpoint path's wire dialect, or a provider value its own request
// pipeline set -- not a generic concept this package can read for itself.
package providerfacts

import (
	"strings"
	"time"

	"github.com/rossoctl/accountant"
)

// Provider is the wire dialect a request's prompt cache follows: which rule decides the entry's
// lifetime, not which company serves it. A gateway that fronts several companies behind one wire
// dialect (Bedrock or Vertex serving Claude on an Anthropic-shaped wire, LiteLLM or OpenRouter
// forwarding a Chat body) still gets that dialect's rule.
type Provider int

const (
	// Unknown is a provider this table has no row for: its cache lifetime is not known, so the
	// caller must never treat a gap in traffic as proof the entry expired.
	Unknown Provider = iota
	// Anthropic is the Messages API wire: explicit cache_control breakpoints, an exact TTL (5
	// minutes, or 1 hour when every one of the body's marks asks for it).
	Anthropic
	// OpenAI is Chat Completions or the Responses API wire: no breakpoints, a provider-managed
	// cache the request never states a TTL for.
	OpenAI
)

// Anthropic's two breakpoint lifetimes, and OpenAI's one documented minimum retention
// (GPT-5.6 and later). An earlier OpenAI model's retention is undocumented and variable, so no
// constant names it; For gives LifetimeUnknown there instead.
const (
	AnthropicTTL5m   = 5 * time.Minute
	AnthropicTTL1h   = time.Hour
	OpenAIMinimumTTL = 30 * time.Minute
)

// For returns the accountant.EntryFacts a request to provider p, model model, made: TTL and
// Lifetime only, the only two fields this table knows. allMarksAsk1h is whether EVERY raw
// cache_control mark of the forwarded body asked for the 1h tier (wire.AllMarksAsk1h over the raw
// body -- never derived from a merged accountant.Breakpoint, which can merge a 5m mark and a 1h
// mark into one Breakpoint{TTL:"1h"} and so overstate the entry's lifetime).
//
// For does not know about a keep-alive ping, a session floor, or a billed-tier correction after
// the response: those are a host's own facts, applied on top of what For returns
// (accountant.PingFacts.Apply, the host's own HeadLifetimeOneHour-based correction).
func For(p Provider, model string, allMarksAsk1h bool) accountant.EntryFacts {
	switch p {
	case Anthropic:
		return anthropicFacts(allMarksAsk1h)
	case OpenAI:
		return openAIFacts(model)
	default:
		return unknownFacts()
	}
}

// anthropicFacts is Anthropic's row: the TTL is 1h only when every raw mark of the body asked for
// it, not when at least one position's merged mark did -- a 1h head over a 5m tail only keeps the
// tail alive for five minutes, so "any" would overstate the entry's lifetime.
func anthropicFacts(allMarksAsk1h bool) accountant.EntryFacts {
	if allMarksAsk1h {
		return accountant.EntryFacts{TTL: AnthropicTTL1h, Lifetime: accountant.LifetimeExact}
	}
	return accountant.EntryFacts{TTL: AnthropicTTL5m, Lifetime: accountant.LifetimeExact}
}

// openAIFacts is OpenAI's row: GPT-5.6 and later get the documented 30-minute minimum retention;
// every other OpenAI model has an undocumented, variable one and stays Unknown, the same as a
// provider this table has no row for at all.
func openAIFacts(model string) accountant.EntryFacts {
	if GPT56OrLater(model) {
		return accountant.EntryFacts{TTL: OpenAIMinimumTTL, Lifetime: accountant.LifetimeMinimum}
	}
	return unknownFacts()
}

// unknownFacts is the starting value a caller may fold its own facts into (a ping, a floor) when
// this table has no row to improve on: a 5-minute TTL that LifetimeUnknown already says must not
// be trusted to prove an expiry.
func unknownFacts() accountant.EntryFacts {
	return accountant.EntryFacts{TTL: AnthropicTTL5m, Lifetime: accountant.LifetimeUnknown}
}

// GPT56OrLater reports whether an OpenAI model id names GPT-5.6 or later, the one gate For needs.
// A routed model id (azure/gpt-5.6-luna) is supported: the match is the LAST "gpt-" substring,
// because a routing prefix may itself name an older GPT model and the final token is the one the
// request actually selects.
func GPT56OrLater(model string) bool {
	m := strings.ToLower(model)
	i := strings.LastIndex(m, "gpt-")
	if i < 0 {
		return false
	}
	major, rest, ok := leadingInt(m[i+4:])
	if !ok {
		return false
	}
	if major != 5 {
		return major > 5
	}
	if rest == "" || rest[0] != '.' {
		return false
	}
	minor, _, ok := leadingInt(rest[1:])
	return ok && minor >= 6
}

// leadingInt reads the run of decimal digits at the start of s. ok is false when s has none.
func leadingInt(s string) (n int, rest string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		n = n*10 + int(s[i]-'0')
		i++
	}
	return n, s[i:], i > 0
}
