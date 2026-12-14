// Package usage reads the billed token tiers out of a provider's `usage` block, and merges them
// across a stream's events into one set.
//
// One rule, one place. Two hosts need it (a provider-API proxy's own request path and its
// keep-alive/cheap-model paths), and each used to keep its own copy, in different dialects — a
// gap showed up as a silent zero, not as an error.
package usage

import (
	"math"

	"github.com/tidwall/gjson"
)

// Kind is a bitmask naming which of Tiers' counting fields the wire actually carried for this
// event, as opposed to a field this package reports as a benign zero because that dialect's
// event did not carry it at all. A zero on a set bit means the field was on the wire — a
// reported zero, or (for FreshInput on the OpenAI dialects) a value clamped to zero because the
// read and write tiers already covered the whole input total; either way, the field was there. A
// zero on an unset bit means "not on the wire" — the same distinction a host's own PresentKinds
// keeps, and the reason this type exists: a caller that apportions cost only when a field was
// actually reported, or that persists this bitmask into a billing record, needs the two told
// apart.
//
// CacheWrite1h has no bit of its own: it is a SUBSET of CacheWrite (see Tiers), never an
// addition to it, so it rides on KindCacheWrite, which Parse already sets whenever the cache
// tier it is a breakdown of is itself reported.
type Kind uint8

const (
	KindFreshInput Kind = 1 << iota
	KindCacheRead
	KindCacheWrite
	KindOutput
)

// Tiers is one response's billed token counts.
//
// FreshInput, CacheRead and CacheWrite are disjoint. CacheWrite1h is a SUBSET of CacheWrite,
// never an addition to it.
//
// Present names which of FreshInput, CacheRead, CacheWrite and Output this block's dialect
// actually reported a field for; see Kind.
type Tiers struct {
	FreshInput   int64
	CacheRead    int64
	CacheWrite   int64
	CacheWrite1h int64
	Output       int64
	Present      Kind
}

// Zero reports whether every count is zero.
func (t Tiers) Zero() bool {
	return t.FreshInput|t.CacheRead|t.CacheWrite|t.CacheWrite1h|t.Output == 0
}

// Parse reads a `usage` object. ok is false when the object has no field of a known dialect.
// hasInput reports whether this block carried a nonzero input or prompt token count — the signal
// a stream merge uses to decide whether this event's FreshInput replaces the running total
// (see Merger).
//
// Dialects:
//
//	Anthropic        input_tokens (fresh only), cache_read_input_tokens,
//	                 cache_creation_input_tokens, cache_creation.ephemeral_1h_input_tokens
//	OpenAI Responses input_tokens (includes cache), input_tokens_details.cached_tokens,
//	                 input_tokens_details.cache_write_tokens or a bare cache_write_tokens
//	                 (see cacheWriteTokens; the path is not yet confirmed from the wire)
//	OpenAI chat      prompt_tokens (includes cache), prompt_tokens_details.cached_tokens,
//	                 prompt_tokens_details.cache_write_tokens or a bare cache_write_tokens;
//	                 a gateway re-shaping an Anthropic reply into this dialect's body reports
//	                 the same cache split under the Anthropic field names instead
//	                 (cache_read_input_tokens, cache_creation_input_tokens) — read as a
//	                 fallback, after the OpenAI-shaped fields, when those are absent. The
//	                 wire fact this relies on: that gateway still folds both tiers INTO
//	                 prompt_tokens the OpenAI way, not apart from it the plain Anthropic
//	                 way — confirmed against a reference host's own working conversion of
//	                 this exact hybrid shape, which subtracts the same two fields from its
//	                 prompt_tokens before using the remainder as the fresh count. Also reads
//	                 cache_creation.ephemeral_1h_input_tokens when the hybrid carries it,
//	                 same as the two branches above.
//	Output only      output_tokens alone, or together with the Anthropic cache fields above with
//	                 no input_tokens: Anthropic's streaming message_delta carries exactly this on
//	                 the plain path (output_tokens alone), and the split cache counts on the
//	                 ?beta=true path, which defers them from message_start without repeating
//	                 input_tokens. Also fires on completion_tokens with no prompt_tokens: an
//	                 OpenAI chat dialect stream's trailing usage chunk, which confirms the output
//	                 count after an earlier event already reported the input side.
//
// OpenAI counts cached tokens INSIDE its input total, so fresh is the difference. Anthropic
// reports the tiers apart. Reading one as the other double-counts the whole transcript.
func Parse(u gjson.Result) (t Tiers, hasInput, ok bool) {
	switch {
	case u.Get("input_tokens").Exists():
		input := u.Get("input_tokens").Int()
		hasInput = input != 0
		t.Present |= KindFreshInput
		if out := u.Get("output_tokens"); out.Exists() {
			t.Output = out.Int()
			t.Present |= KindOutput
		}
		if u.Get("input_tokens_details.cached_tokens").Exists() || u.Get("input_tokens_details.cache_write_tokens").Exists() ||
			u.Get("cache_write_tokens").Exists() {
			// Responses includes both cache tiers in input_tokens. The third condition routes here
			// even when the write is reported bare with no details object at all (no read, write
			// only); an Anthropic block never carries a top-level cache_write_tokens (its write
			// field is cache_creation_input_tokens), so this cannot misroute an Anthropic block.
			if cr, ok := lenientInt(u.Get("input_tokens_details.cached_tokens")); ok {
				t.CacheRead = cr
				t.Present |= KindCacheRead
			}
			if w, present := cacheWriteTokens(u, "input_tokens_details"); present {
				t.CacheWrite = w
				t.Present |= KindCacheWrite
			}
			t.FreshInput = max(input-t.CacheRead-t.CacheWrite, 0)
		} else {
			if rd, ok := lenientInt(u.Get("cache_read_input_tokens")); ok {
				t.CacheRead = rd
				t.Present |= KindCacheRead
			}
			t.FreshInput = input
			if wr, ok := lenientInt(u.Get("cache_creation_input_tokens")); ok {
				t.CacheWrite = wr
				t.Present |= KindCacheWrite
			}
		}
		t.CacheWrite1h = cacheWrite1h(u, t.CacheWrite)
	case u.Get("prompt_tokens").Exists():
		prompt := u.Get("prompt_tokens").Int()
		hasInput = prompt != 0
		t.Present |= KindFreshInput
		if out := u.Get("completion_tokens"); out.Exists() {
			t.Output = out.Int()
			t.Present |= KindOutput
		}
		if cr, ok := lenientInt(u.Get("prompt_tokens_details.cached_tokens")); ok {
			t.CacheRead = cr
			t.Present |= KindCacheRead
		} else if cr, ok := lenientInt(u.Get("cache_read_input_tokens")); ok {
			// A gateway fronting an Anthropic model while presenting an OpenAI chat-shaped
			// reply reports the split under Anthropic's own field name instead of the nested
			// cached_tokens this dialect normally uses, but still folds both tiers INTO
			// prompt_tokens the OpenAI way (a reference host's own conversion of this same
			// hybrid reply subtracts both the read and the write count from prompt_tokens
			// before using it as the fresh count — it is not reported apart, the way a plain
			// Anthropic block reports it). The OpenAI-shaped field wins when both are on the
			// wire, matching the sibling write check below. The relaying gateway has been seen
			// to pass a wrong-typed value through from a malformed upstream count; that reads
			// as absent, the same as the field never being there, rather than a coerced or
			// defaulted-to-zero count with Present wrongly asserted — see lenientInt.
			t.CacheRead = cr
			t.Present |= KindCacheRead
		}
		// A write is still inside the prompt total (accountant.go's documented OpenAI conversion
		// treats prompt_tokens and input_tokens as one rule) and must come out of FreshInput, or it
		// bills at the fresh rate instead of the write rate.
		if w, present := cacheWriteTokens(u, "prompt_tokens_details"); present {
			t.CacheWrite = w
			t.Present |= KindCacheWrite
		} else if wr, ok := lenientInt(u.Get("cache_creation_input_tokens")); ok {
			t.CacheWrite = wr
			t.Present |= KindCacheWrite
		}
		t.FreshInput = max(prompt-t.CacheRead-t.CacheWrite, 0)
		t.CacheWrite1h = cacheWrite1h(u, t.CacheWrite)
	case u.Get("output_tokens").Exists() || u.Get("completion_tokens").Exists() ||
		u.Get("cache_read_input_tokens").Exists() || u.Get("cache_creation_input_tokens").Exists():
		// No input_tokens and no prompt_tokens: an output-only event. Either the Anthropic plain
		// streaming path (output_tokens alone), the Anthropic ?beta=true path's deferred cache
		// split, or an OpenAI chat dialect event that reports completion_tokens without the
		// prompt_tokens it is normally paired with — a stream's trailing usage chunk can do this
		// (a Merger's later event only confirms the output count, the input side having already
		// been reported). Any mix of these reads here too. Either way there is no fresh-input
		// count to report, and hasInput stays false.
		if out := u.Get("output_tokens"); out.Exists() {
			t.Output = out.Int()
			t.Present |= KindOutput
		} else if out := u.Get("completion_tokens"); out.Exists() {
			t.Output = out.Int()
			t.Present |= KindOutput
		}
		if rd, ok := lenientInt(u.Get("cache_read_input_tokens")); ok {
			t.CacheRead = rd
			t.Present |= KindCacheRead
		}
		if wr, ok := lenientInt(u.Get("cache_creation_input_tokens")); ok {
			t.CacheWrite = wr
			t.Present |= KindCacheWrite
		}
		t.CacheWrite1h = cacheWrite1h(u, t.CacheWrite)
	default:
		return Tiers{}, false, false
	}
	return t, hasInput, true
}

// cacheWriteTokens reads an OpenAI cache-write count. accountant.go documents it, for a host doing
// its own conversion, as a bare `usage.cache_write_tokens` with no details-object parent — unlike
// its sibling `cached_tokens`, which that same doc (and docs/cached-prefix.md) gives a full,
// confirmed path for. accountant.go also flags the write path as not yet confirmed from the wire.
// Until it is, this reads both the nested path (matching the confirmed sibling field, and preferred
// when both are present) and the documented bare one, so neither a corpus that nests it nor one
// that does not silently reads a write as a fresh-rate zero. present reports whether either path
// existed on the wire, for Parse's Present bit — distinct from the value being zero. Each path is
// read with lenientInt, so a malformed value reads as absent and the next path is tried.
func cacheWriteTokens(u gjson.Result, detailsPath string) (value int64, present bool) {
	if v, ok := lenientInt(u.Get(detailsPath + ".cache_write_tokens")); ok {
		return v, true
	}
	if v, ok := lenientInt(u.Get("cache_write_tokens")); ok {
		return v, true
	}
	return 0, false
}

// lenientInt reads a JSON value as a plain, non-negative integer: a value of the wrong type (a
// string, a bool, an array, an object, null, or simply absent), a negative number, a number with
// a fractional part, or a number past float64's exact-integer range, reads as not there at all —
// the same way an absent field reads as zero elsewhere in this package. gjson's own .Int() would
// otherwise coerce a quoted "60" or truncate 60.5 into a count that was never actually on the
// wire, silently feeding a wrong figure into billing. Every caller needs the non-negative bound
// too, not just cacheWrite1h's own original caller: a negative tier count run through
// FreshInput's own subtraction (see Parse) would inflate it ABOVE the input total it is meant to
// be a subset of, the same wrong-direction error the "not there at all" rule exists to prevent,
// just arrived at from the other sign.
//
// The exact-integer bound (2^53-1, the same one gjson's own safeInt uses) is checked on the float,
// before any int64 conversion: past that bound, float64 can no longer represent every integer
// exactly, and converting a float64 outside int64's range is implementation-dependent on its own
// (the Go spec says so) -- on amd64 a huge value such as 1e300 lands on a negative int64 rather
// than erroring. No real token count comes anywhere near 2^53-1, so this costs nothing.
func lenientInt(v gjson.Result) (value int64, ok bool) {
	const maxExactInt = 1<<53 - 1
	if v.Type != gjson.Number || v.Num < 0 || v.Num != math.Trunc(v.Num) || v.Num > maxExactInt {
		return 0, false
	}
	return int64(v.Num), true
}

// cacheWrite1h reads cache_creation.ephemeral_1h_input_tokens, leniently (see lenientInt), with
// one more check of its own: a value over this same block's own cacheWrite total is dropped
// rather than reported as a count larger than the thing it is a subset of.
func cacheWrite1h(u gjson.Result, cacheWrite int64) int64 {
	v, ok := lenientInt(u.Get("cache_creation.ephemeral_1h_input_tokens"))
	if !ok || v > cacheWrite {
		return 0
	}
	return v
}

// Present reports whether a usage block is there: an object with at least one field. A JSON null
// or `{}` is absent, not a block in an unknown dialect.
func Present(v gjson.Result) bool {
	if !v.IsObject() {
		return false
	}
	empty := true
	v.ForEach(func(gjson.Result, gjson.Result) bool {
		empty = false
		return false // one field is enough
	})
	return !empty
}

// Merger folds a stream's events into one set of tiers.
//
// FreshInput is REPLACED by the last event whose Parse reported hasInput. A LiteLLM gateway
// streaming an Anthropic-shaped response has been seen to put the TOTAL prompt in one event (no
// cache fields) and the true split in a later one. Maxing the input field there kept the stale
// total and double-counted the cache read on top of it, so the latest reported input is the one to
// trust (a host bug, #2253). An event with no input count leaves FreshInput alone, so a real
// Anthropic message_delta (output only) does not clobber message_start's value, and a reported zero
// cannot either.
//
// CacheRead, CacheWrite and CacheWrite1h each keep the MAXIMUM seen, independently. Each starts at
// 0 (never reported), so a plain max against a later real count is correct on its own with no
// grouping to FreshInput. This is what fixes a host bug (#1610): the ?beta=true path defers the
// cache split from message_start to a later event that repeats no input count, and that event's
// larger cache counts must still raise the running total. CacheWrite1h is maxed on its OWN, not
// tied to CacheWrite: a later event that raises CacheWrite with no 1h breakdown of its own must not
// drop an earlier, valid 1h count to zero (a host's "fits in its frame" case).
//
// Output always keeps the maximum seen, since the wire reports it cumulatively.
//
// Present is a UNION across every event added, independent of the value-merge rules above: once a
// field is observed on the wire, a later event that omits it must not clear the bit. This holds
// even for FreshInput, whose VALUE is replaced rather than maxed — the bit and the value follow
// different rules on purpose, the same split a host's own proven-correct stream merge keeps.
//
// This matches a host's proven-correct stream merge; see the wiring document in docs/, section W6.6.
type Merger struct {
	tiers Tiers
	any   bool
}

// Add folds one event's tiers into the merge. hasInput is Parse's second return for this event.
func (m *Merger) Add(t Tiers, hasInput bool) {
	m.any = true
	m.tiers.Present |= t.Present
	if hasInput {
		m.tiers.FreshInput = t.FreshInput
	}
	if t.CacheRead > m.tiers.CacheRead {
		m.tiers.CacheRead = t.CacheRead
	}
	if t.CacheWrite > m.tiers.CacheWrite {
		m.tiers.CacheWrite = t.CacheWrite
	}
	if t.CacheWrite1h > m.tiers.CacheWrite1h {
		m.tiers.CacheWrite1h = t.CacheWrite1h
	}
	m.tiers.Output = max(m.tiers.Output, t.Output)
}

// Result is the merged tiers, and whether any event was added.
func (m *Merger) Result() (Tiers, bool) {
	return m.tiers, m.any
}
