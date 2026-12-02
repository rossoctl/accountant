// Package usage reads the billed token tiers out of a provider's `usage` block, and merges them
// across a stream's events into one set.
//
// One rule, one place. Two hosts need it (a provider-API proxy's own request path and its
// keep-alive/cheap-model paths), and each used to keep its own copy, in different dialects — a
// gap showed up as a silent zero, not as an error.
package usage

import "github.com/tidwall/gjson"

// Tiers is one response's billed token counts.
//
// FreshInput, CacheRead and CacheWrite are disjoint. CacheWrite1h is a SUBSET of CacheWrite,
// never an addition to it.
type Tiers struct {
	FreshInput   int64
	CacheRead    int64
	CacheWrite   int64
	CacheWrite1h int64
	Output       int64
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
//	                 prompt_tokens_details.cache_write_tokens or a bare cache_write_tokens
//	Output only      output_tokens alone, or together with the Anthropic cache fields above with
//	                 no input_tokens: Anthropic's streaming message_delta carries exactly this on
//	                 the plain path (output_tokens alone), and the split cache counts on the
//	                 ?beta=true path, which defers them from message_start without repeating
//	                 input_tokens.
//
// OpenAI counts cached tokens INSIDE its input total, so fresh is the difference. Anthropic
// reports the tiers apart. Reading one as the other double-counts the whole transcript.
func Parse(u gjson.Result) (t Tiers, hasInput, ok bool) {
	switch {
	case u.Get("input_tokens").Exists():
		input := u.Get("input_tokens").Int()
		hasInput = input != 0
		t.Output = u.Get("output_tokens").Int()
		if u.Get("input_tokens_details.cached_tokens").Exists() || u.Get("input_tokens_details.cache_write_tokens").Exists() ||
			u.Get("cache_write_tokens").Exists() {
			// Responses includes both cache tiers in input_tokens. The third condition routes here
			// even when the write is reported bare with no details object at all (no read, write
			// only); an Anthropic block never carries a top-level cache_write_tokens (its write
			// field is cache_creation_input_tokens), so this cannot misroute an Anthropic block.
			t.CacheRead = u.Get("input_tokens_details.cached_tokens").Int()
			t.CacheWrite = cacheWriteTokens(u, "input_tokens_details")
			t.FreshInput = max(input-t.CacheRead-t.CacheWrite, 0)
		} else {
			t.CacheRead = u.Get("cache_read_input_tokens").Int()
			t.FreshInput = input
			t.CacheWrite = u.Get("cache_creation_input_tokens").Int()
		}
		t.CacheWrite1h = cacheWrite1h(u, t.CacheWrite)
	case u.Get("prompt_tokens").Exists():
		prompt := u.Get("prompt_tokens").Int()
		hasInput = prompt != 0
		t.Output = u.Get("completion_tokens").Int()
		t.CacheRead = u.Get("prompt_tokens_details.cached_tokens").Int()
		// A write is still inside the prompt total (accountant.go's documented OpenAI conversion
		// treats prompt_tokens and input_tokens as one rule) and must come out of FreshInput, or it
		// bills at the fresh rate instead of the write rate.
		t.CacheWrite = cacheWriteTokens(u, "prompt_tokens_details")
		t.FreshInput = max(prompt-t.CacheRead-t.CacheWrite, 0)
	case u.Get("output_tokens").Exists() || u.Get("cache_read_input_tokens").Exists() || u.Get("cache_creation_input_tokens").Exists():
		// No input_tokens: an output-only event (the Anthropic plain streaming path), or the
		// Anthropic ?beta=true path's deferred cache split, or both together. Either way there is
		// no fresh-input count to report, and hasInput stays false.
		t.Output = u.Get("output_tokens").Int()
		t.CacheRead = u.Get("cache_read_input_tokens").Int()
		t.CacheWrite = u.Get("cache_creation_input_tokens").Int()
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
// that does not silently reads a write as a fresh-rate zero.
func cacheWriteTokens(u gjson.Result, detailsPath string) int64 {
	if v := u.Get(detailsPath + ".cache_write_tokens"); v.Exists() {
		return v.Int()
	}
	return u.Get("cache_write_tokens").Int()
}

// cacheWrite1h reads cache_creation.ephemeral_1h_input_tokens, checked against this same block's
// own cacheWrite total: a value over that total is not a breakdown of it, so it is dropped rather
// than reported as a count larger than the thing it is a subset of.
func cacheWrite1h(u gjson.Result, cacheWrite int64) int64 {
	v := u.Get("cache_creation.ephemeral_1h_input_tokens").Int()
	if v > cacheWrite {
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
// This matches a host's proven-correct stream merge; see the wiring document in docs/, section W6.6.
type Merger struct {
	tiers Tiers
	any   bool
}

// Add folds one event's tiers into the merge. hasInput is Parse's second return for this event.
func (m *Merger) Add(t Tiers, hasInput bool) {
	m.any = true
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
