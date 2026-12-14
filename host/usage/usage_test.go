package usage

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

// TestParse covers every dialect, adapted for the three-return signature (t, hasInput, ok).
// The dialect cases are ported from a host's own usage-parser test. hasInput is true only
// when the block reported a nonzero input or prompt count.
func TestParse(t *testing.T) {
	for name, tc := range map[string]struct {
		in       string
		want     Tiers
		hasInput bool
		ok       bool
	}{
		"anthropic": {`{"input_tokens":3,"cache_read_input_tokens":10,"cache_creation_input_tokens":20,"output_tokens":4}`,
			Tiers{FreshInput: 3, CacheRead: 10, CacheWrite: 20, Output: 4,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		"anthropic 1h": {`{"input_tokens":3,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":15},"output_tokens":4}`,
			Tiers{FreshInput: 3, CacheWrite: 20, CacheWrite1h: 15, Output: 4,
				Present: KindFreshInput | KindCacheWrite | KindOutput}, true, true},
		// A 1h count larger than its own frame's cache-write total is not a breakdown of it, so it
		// is dropped to 0 rather than reported as larger than the thing it is a subset of.
		"anthropic 1h oversized in its own block": {`{"input_tokens":3,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":50},"output_tokens":4}`,
			Tiers{FreshInput: 3, CacheWrite: 20, CacheWrite1h: 0, Output: 4,
				Present: KindFreshInput | KindCacheWrite | KindOutput}, true, true},
		"responses": {`{"input_tokens":100,"input_tokens_details":{"cached_tokens":60,"cache_write_tokens":30},"output_tokens":5}`,
			Tiers{FreshInput: 10, CacheRead: 60, CacheWrite: 30, Output: 5,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		"responses clamps": {`{"input_tokens":10,"input_tokens_details":{"cached_tokens":60},"output_tokens":5}`,
			Tiers{CacheRead: 60, Output: 5,
				Present: KindFreshInput | KindCacheRead | KindOutput}, true, true},
		"chat": {`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80}}`,
			Tiers{FreshInput: 20, CacheRead: 80, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindOutput}, true, true},
		"chat clamps": {`{"prompt_tokens":10,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80}}`,
			Tiers{CacheRead: 80, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindOutput}, true, true},
		// cache_write_tokens is reported the same way on the chat dialect as on Responses
		// (accountant.go's OpenAI conversion treats prompt_tokens and input_tokens as one rule): a
		// write is still inside prompt_tokens and must come out of FreshInput, or it bills at the
		// fresh rate instead of the write rate.
		"chat with cache write": {`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":10}}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// The write path is not yet confirmed from the wire (accountant.go documents it bare, with
		// no details-object parent, unlike its sibling cached_tokens). A corpus that reports it bare
		// must not read as a silent zero.
		"chat with bare cache write": {`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80},"cache_write_tokens":10}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// A gateway fronting an Anthropic model while presenting a chat-shaped reply reports the
		// cache split under Anthropic's own field names instead of the nested cached_tokens this
		// dialect normally uses.
		"chat with litellm-anthropic cache fields": {`{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":80,"cache_creation_input_tokens":10}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// Only the read half reported this way, no write at all.
		"chat with litellm-anthropic cache read only": {`{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":80}`,
			Tiers{FreshInput: 20, CacheRead: 80, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindOutput}, true, true},
		// Only the write half reported this way, no read at all.
		"chat with litellm-anthropic cache write only": {`{"prompt_tokens":100,"completion_tokens":7,"cache_creation_input_tokens":10}`,
			Tiers{FreshInput: 90, CacheWrite: 10, Output: 7,
				Present: KindFreshInput | KindCacheWrite | KindOutput}, true, true},
		// The hybrid can carry Anthropic's own 1h breakdown of the write alongside the two fields
		// above, the same way the Responses and output-only branches already read it (round-1
		// review finding: the first pass of this fallback missed this call).
		"chat with litellm-anthropic 1h write": {
			`{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":80,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_1h_input_tokens":8}}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, CacheWrite1h: 8, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// A 1h count larger than its own block's cache-write total is not a breakdown of it, same
		// rule as the plain Anthropic branch.
		"chat with litellm-anthropic 1h oversized in its own block": {
			`{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":80,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_1h_input_tokens":50}}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, CacheWrite1h: 0, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// When both the OpenAI-shaped nested field and the Anthropic-named one are on the wire,
		// the OpenAI-shaped one wins (it is this dialect's own confirmed field).
		"chat prefers the nested cached_tokens over the anthropic-named field": {
			`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80},"cache_read_input_tokens":999}`,
			Tiers{FreshInput: 20, CacheRead: 80, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindOutput}, true, true},
		// Same precedence for the write half: the nested/bare OpenAI-shaped field wins over the
		// Anthropic-named one.
		"chat prefers the openai-shaped cache write over the anthropic-named field": {
			`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":10},"cache_creation_input_tokens":999}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, Output: 7,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		"responses with bare cache write": {`{"input_tokens":100,"input_tokens_details":{"cached_tokens":60},"cache_write_tokens":30,"output_tokens":5}`,
			Tiers{FreshInput: 10, CacheRead: 60, CacheWrite: 30, Output: 5,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// No details object at all: a write with no read, reported entirely bare. The branch
		// detection must route here on the bare field alone, or this falls to the Anthropic
		// else-branch and reads CacheWrite as 0 (round-3 review finding).
		"responses with only a bare cache write, no details object": {`{"input_tokens":100,"cache_write_tokens":30,"output_tokens":5}`,
			Tiers{FreshInput: 70, CacheWrite: 30, Output: 5,
				Present: KindFreshInput | KindCacheWrite | KindOutput}, true, true},
		// When both paths are present, the nested one wins (it matches the confirmed sibling field).
		"responses prefers the nested cache write over a bare one": {
			`{"input_tokens":100,"input_tokens_details":{"cached_tokens":60,"cache_write_tokens":30},"cache_write_tokens":999,"output_tokens":5}`,
			Tiers{FreshInput: 10, CacheRead: 60, CacheWrite: 30, Output: 5,
				Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}, true, true},
		// Anthropic's plain streaming message_delta: output only, no input count.
		"output only": {`{"output_tokens":42}`, Tiers{Output: 42, Present: KindOutput}, false, true},
		// A zero input count is not a reported input: hasInput stays false so a merge does not
		// replace an earlier real FreshInput with this block's zero. The field was still ON the
		// wire, though, so KindFreshInput is set even though the value and hasInput are both false —
		// the distinction Present exists for.
		"zero input": {`{"input_tokens":0,"output_tokens":5}`,
			Tiers{Output: 5, Present: KindFreshInput | KindOutput}, false, true},
		// The ?beta=true path: a later event repeats no input_tokens but carries the deferred cache
		// split. The output-only branch must still read the cache fields (a host bug, #1610).
		"output only with deferred cache (beta path)": {`{"output_tokens":7,"cache_read_input_tokens":10,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":15}}`,
			Tiers{CacheRead: 10, CacheWrite: 20, CacheWrite1h: 15, Output: 7,
				Present: KindCacheRead | KindCacheWrite | KindOutput}, false, true},
		// A chat-dialect event that reports completion_tokens with no prompt_tokens: a stream's
		// trailing usage chunk can do this, the input side having already been reported by an
		// earlier event. Without this, the whole block fell to default (ok=false), and the
		// completion_tokens count was silently dropped — the output-only branch only recognized
		// Anthropic's own field name, output_tokens, not this dialect's.
		"chat output only, no prompt_tokens": {`{"completion_tokens":5,"total_tokens":5}`,
			Tiers{Output: 5, Present: KindOutput}, false, true},
		// Same gap, with completion_tokens_details present too (Reasoning is read by the caller
		// from the same raw bytes, not by this package, but the block must still not fall to
		// default just because completion_tokens_details is there instead of prompt_tokens).
		"chat output only with reasoning details, no prompt_tokens": {
			`{"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":3}}`,
			Tiers{Output: 5, Present: KindOutput}, false, true},
		"unknown": {`{"inputTokens":3}`, Tiers{}, false, false},
		"empty":   {`{}`, Tiers{}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, hasInput, ok := Parse(gjson.Parse(tc.in))
			if ok != tc.ok || hasInput != tc.hasInput || got != tc.want {
				t.Fatalf("Parse = %+v, hasInput=%v, ok=%v; want %+v, %v, %v",
					got, hasInput, ok, tc.want, tc.hasInput, tc.ok)
			}
		})
	}
}

// merge feeds each JSON event through Parse and a Merger, in order, and returns the result.
func merge(t *testing.T, events ...string) Tiers {
	t.Helper()
	var m Merger
	for _, e := range events {
		tiers, hasInput, ok := Parse(gjson.Parse(e))
		if !ok {
			t.Fatalf("Parse(%s) ok=false, want true", e)
		}
		m.Add(tiers, hasInput)
	}
	got, any := m.Result()
	if !any {
		t.Fatal("Result any=false after adding events")
	}
	return got
}

// TestMergerFixesHostBug1610 pins the bug this package fixes (#1610). The ?beta=true path reports
// the prompt in message_start, then defers the cache split to a later event that repeats no
// input_tokens and carries a LARGER cache_creation_input_tokens. A host's streamed usage parser
// dropped that deferred cache entirely, so CacheWrite read as the message_start value (or 0). The
// merge must take the larger, later CacheWrite.
func TestMergerFixesHostBug1610(t *testing.T) {
	got := merge(t,
		`{"input_tokens":3,"cache_read_input_tokens":10,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":15}}`,
		`{"output_tokens":7,"cache_creation_input_tokens":50}`,
	)
	want := Tiers{FreshInput: 3, CacheRead: 10, CacheWrite: 50, CacheWrite1h: 15, Output: 7,
		Present: KindFreshInput | KindCacheRead | KindCacheWrite | KindOutput}
	if got != want {
		t.Fatalf("merge = %+v, want %+v", got, want)
	}
	if got.CacheWrite != 50 {
		t.Fatalf("CacheWrite = %d, want the larger later value 50", got.CacheWrite)
	}
}

// TestMergerReplacesInputNotMax pins the #2253 LiteLLM double-count guard. One event carries
// a bare prompt TOTAL and no cache fields; a later event carries the true split (fresh + cache
// read). The merge must REPLACE FreshInput with the later split, not keep the stale total and not
// sum. If FreshInput were maxed (7373) while CacheRead were taken (6656), billed input would be
// 14029 for a prompt of 7373 — the read counted twice.
func TestMergerReplacesInputNotMax(t *testing.T) {
	got := merge(t,
		`{"input_tokens":7373,"output_tokens":0}`,
		`{"input_tokens":717,"cache_read_input_tokens":6656,"output_tokens":5}`,
	)
	if got.FreshInput != 717 {
		t.Fatalf("FreshInput = %d, want 717 (later split, not the stale total 7373)", got.FreshInput)
	}
	if got.CacheRead != 6656 {
		t.Fatalf("CacheRead = %d, want 6656 (not double counted)", got.CacheRead)
	}
	if total := got.FreshInput + got.CacheRead; total != 7373 {
		t.Fatalf("FreshInput+CacheRead = %d, want 7373 (no double count)", total)
	}
}

// TestMergerDropsA1hCountAboveItsOwnFrameTotal mirrors a host's own
// stream-drops-an-oversized-1h-count test. A first event reports a cache-write total
// and a 1h breakdown; a second event raises the cache-write total with no 1h breakdown of its own.
//   - oversized: the first event's 1h exceeds its own total, so it is dropped to 0 in that block,
//     and nothing later restores it.
//   - fits: the first event's 1h fits its own total, so it is kept, and the second event raising the
//     total without a 1h breakdown must NOT drop it back to 0 — CacheWrite1h is maxed on its own.
func TestMergerDropsA1hCountAboveItsOwnFrameTotal(t *testing.T) {
	for _, c := range []struct {
		name           string
		total1, n1h    int
		total2, want1h int64
	}{
		{"oversized in its frame", 100, 200, 300, 0},
		{"fits in its frame", 100, 60, 300, 60},
	} {
		t.Run(c.name, func(t *testing.T) {
			start := fmt.Sprintf(
				`{"input_tokens":10,"cache_creation_input_tokens":%d,"cache_creation":{"ephemeral_1h_input_tokens":%d}}`,
				c.total1, c.n1h)
			delta := fmt.Sprintf(`{"output_tokens":5,"cache_creation_input_tokens":%d}`, c.total2)
			got := merge(t, start, delta)
			if got.CacheWrite != 300 || got.CacheWrite1h != c.want1h {
				t.Fatalf("CacheWrite=%d CacheWrite1h=%d, want 300/%d",
					got.CacheWrite, got.CacheWrite1h, c.want1h)
			}
		})
	}
}

// TestCacheWrite1hRejectsMalformedValues ports a host's own pinning test for
// cache_creation.ephemeral_1h_input_tokens: a value that is not a non-negative whole number reads
// as absent (0), the same as the field not being there at all, rather than being coerced or
// truncated into a count that was never actually reported.
func TestCacheWrite1hRejectsMalformedValues(t *testing.T) {
	for _, c := range []struct {
		raw    string
		want1h int64
	}{
		{`null`, 0},
		{`{"ephemeral_1h_input_tokens":60}`, 60},
		{`{"ephemeral_1h_input_tokens":60.0}`, 60},
		// Any JSON number with no fraction counts, not only a decimal literal.
		{`{"ephemeral_1h_input_tokens":6e1}`, 60},
		{`{"ephemeral_1h_input_tokens":60.5}`, 0},
		{`{"ephemeral_1h_input_tokens":-1}`, 0},
		{`{"ephemeral_1h_input_tokens":"60"}`, 0},
		{`0`, 0},
		{`[]`, 0},
		{`"x"`, 0},
		// A whole number outside int64's range must not reach the conversion: on amd64,
		// int64(1e300) is the platform's negative "integer indefinite" value, not an error, so the
		// bound against cacheWrite (100) has to run on the float, before any conversion happens.
		{`{"ephemeral_1h_input_tokens":1e19}`, 0},
		{`{"ephemeral_1h_input_tokens":1e300}`, 0},
		{`{"ephemeral_1h_input_tokens":1e999}`, 0},
		{`{"ephemeral_1h_input_tokens":9223372036854775808}`, 0},
	} {
		t.Run(c.raw, func(t *testing.T) {
			in := `{"input_tokens":10,"cache_creation_input_tokens":100,"output_tokens":5,"cache_creation":` + c.raw + `}`
			got, _, ok := Parse(gjson.Parse(in))
			if !ok {
				t.Fatalf("Parse reported !ok for %q", in)
			}
			if got.CacheWrite != 100 {
				t.Fatalf("CacheWrite = %d, want 100 (unaffected by the malformed 1h field)", got.CacheWrite)
			}
			if got.CacheWrite1h != c.want1h {
				t.Errorf("CacheWrite1h = %d, want %d", got.CacheWrite1h, c.want1h)
			}
		})
	}
}

// TestCacheWrite1hRejectsNearMaxInt64Window pins a 1h count at int64's top end. Its parent
// cache_write_tokens is the largest exact integer lenientInt accepts (2^53-1), so the 1h count
// would also fail the over-parent check. lenientInt's exact-integer bound rejects the 1h field
// first, so the comparison never sees a value this size. A parent past that bound is itself
// rejected, the same as every other cache field.
func TestCacheWrite1hRejectsNearMaxInt64Window(t *testing.T) {
	in := `{"input_tokens":10,"input_tokens_details":{"cache_write_tokens":9007199254740991},"output_tokens":5,` +
		`"cache_creation":{"ephemeral_1h_input_tokens":9223372036854775807}}`
	got, _, ok := Parse(gjson.Parse(in))
	if !ok {
		t.Fatalf("Parse reported !ok for %q", in)
	}
	if got.CacheWrite != 9007199254740991 {
		t.Fatalf("CacheWrite = %d, want 9007199254740991 (the exact-integer bound, still accepted)", got.CacheWrite)
	}
	if got.CacheWrite1h != 0 {
		t.Errorf("CacheWrite1h = %d, want 0 (rejected by the exact-integer bound, not converted or compared)", got.CacheWrite1h)
	}

	over := `{"input_tokens":10,"input_tokens_details":{"cache_write_tokens":9223372036854775807},"output_tokens":5}`
	got, _, _ = Parse(gjson.Parse(over))
	if got.CacheWrite != 0 || got.Present&KindCacheWrite != 0 {
		t.Errorf("CacheWrite past 2^53-1 = %d (Present %04b), want 0 and no KindCacheWrite", got.CacheWrite, got.Present)
	}
}

// lenientFieldCases is the shared malformed-value table for cache_read_input_tokens/
// cache_creation_input_tokens, reused across every branch that reads them through lenientInt
// (the chat dialect's litellm-anthropic fallback, the plain-Anthropic branch, and the
// output-only branch — reviewer finding: the first pass of this fix only covered the chat
// fallback, leaving the identical fields coercive on the other two branches that read the exact
// same field names). A wrong-typed or negative value reads as absent, not coerced or defaulted to
// a reported zero.
var lenientFieldCases = []struct {
	raw     string
	wantSet bool
	want    int64
}{
	{`60`, true, 60},
	{`60.0`, true, 60},
	{`6e1`, true, 60},
	{`0`, true, 0},
	{`-1`, false, 0}, // rejected: a negative tier would inflate FreshInput past the input total.
	{`60.5`, false, 0},
	{`"60"`, false, 0},
	{`true`, false, 0},
	{`null`, false, 0},
	{`[]`, false, 0},
	{`{}`, false, 0},
	{`1e300`, false, 0},
	{`9223372036854775808`, false, 0},
}

// TestLenientChatFieldsRejectMalformedValues pins the malformed-value rejection (see
// lenientFieldCases) for the chat dialect's litellm-anthropic fallback fields, and that a
// rejected (absent) value leaves FreshInput at the full prompt total — pinning the exact failure
// a negative value used to cause before lenientInt gained its own non-negative bound: FreshInput
// computed larger than the prompt it is a subset of.
func TestLenientChatFieldsRejectMalformedValues(t *testing.T) {
	for _, c := range lenientFieldCases {
		t.Run(c.raw, func(t *testing.T) {
			in := `{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":` + c.raw +
				`,"cache_creation_input_tokens":` + c.raw + `}`
			got, _, ok := Parse(gjson.Parse(in))
			if !ok {
				t.Fatalf("Parse reported !ok for %q", in)
			}
			wantPresent := Kind(0)
			wantFresh := int64(100)
			if c.wantSet {
				wantPresent = KindCacheRead | KindCacheWrite
				wantFresh = max(100-2*c.want, 0)
			}
			if got.Present&(KindCacheRead|KindCacheWrite) != wantPresent {
				t.Errorf("Present&(read|write) = %v, want %v", got.Present&(KindCacheRead|KindCacheWrite), wantPresent)
			}
			if got.CacheRead != c.want {
				t.Errorf("CacheRead = %d, want %d", got.CacheRead, c.want)
			}
			if got.CacheWrite != c.want {
				t.Errorf("CacheWrite = %d, want %d", got.CacheWrite, c.want)
			}
			if got.FreshInput != wantFresh {
				t.Errorf("FreshInput = %d, want %d", got.FreshInput, wantFresh)
			}
		})
	}
}

// TestLenientAnthropicFieldsRejectMalformedValues ports the same table to the plain-Anthropic
// branch (input_tokens present, no details object) — the same two field names, same lenientInt
// call, same reviewer finding as the chat-branch test above.
func TestLenientAnthropicFieldsRejectMalformedValues(t *testing.T) {
	for _, c := range lenientFieldCases {
		t.Run(c.raw, func(t *testing.T) {
			in := `{"input_tokens":100,"output_tokens":7,"cache_read_input_tokens":` + c.raw +
				`,"cache_creation_input_tokens":` + c.raw + `}`
			got, _, ok := Parse(gjson.Parse(in))
			if !ok {
				t.Fatalf("Parse reported !ok for %q", in)
			}
			wantPresent := Kind(0)
			if c.wantSet {
				wantPresent = KindCacheRead | KindCacheWrite
			}
			if got.Present&(KindCacheRead|KindCacheWrite) != wantPresent {
				t.Errorf("Present&(read|write) = %v, want %v", got.Present&(KindCacheRead|KindCacheWrite), wantPresent)
			}
			if got.CacheRead != c.want {
				t.Errorf("CacheRead = %d, want %d", got.CacheRead, c.want)
			}
			if got.CacheWrite != c.want {
				t.Errorf("CacheWrite = %d, want %d", got.CacheWrite, c.want)
			}
		})
	}
}

// TestLenientOutputOnlyFieldsRejectMalformedValues ports the same table to the output-only
// branch (the Anthropic ?beta=true deferred-cache-split path) — same fields, same finding.
func TestLenientOutputOnlyFieldsRejectMalformedValues(t *testing.T) {
	for _, c := range lenientFieldCases {
		t.Run(c.raw, func(t *testing.T) {
			in := `{"output_tokens":7,"cache_read_input_tokens":` + c.raw +
				`,"cache_creation_input_tokens":` + c.raw + `}`
			got, _, ok := Parse(gjson.Parse(in))
			if !ok {
				t.Fatalf("Parse reported !ok for %q", in)
			}
			wantPresent := Kind(0)
			if c.wantSet {
				wantPresent = KindCacheRead | KindCacheWrite
			}
			if got.Present&(KindCacheRead|KindCacheWrite) != wantPresent {
				t.Errorf("Present&(read|write) = %v, want %v", got.Present&(KindCacheRead|KindCacheWrite), wantPresent)
			}
			if got.CacheRead != c.want {
				t.Errorf("CacheRead = %d, want %d", got.CacheRead, c.want)
			}
			if got.CacheWrite != c.want {
				t.Errorf("CacheWrite = %d, want %d", got.CacheWrite, c.want)
			}
		})
	}
}

// TestLenientOpenAIFieldsRejectMalformedValues ports the same table to the OpenAI-shaped cache
// fields: cached_tokens and cache_write_tokens under input_tokens_details (Responses) and
// prompt_tokens_details (chat), and the bare cache_write_tokens. These fields are subtracted from
// the input total, so a negative value would inflate FreshInput above it.
func TestLenientOpenAIFieldsRejectMalformedValues(t *testing.T) {
	shapes := []struct {
		name, in string
	}{
		{"responses nested", `{"input_tokens":100,"output_tokens":7,"input_tokens_details":{"cached_tokens":%s,"cache_write_tokens":%s}}`},
		{"responses bare write", `{"input_tokens":100,"output_tokens":7,"input_tokens_details":{"cached_tokens":%s},"cache_write_tokens":%s}`},
		{"chat nested", `{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":%s,"cache_write_tokens":%s}}`},
		{"chat bare write", `{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":%s},"cache_write_tokens":%s}`},
	}
	for _, sh := range shapes {
		for _, c := range lenientFieldCases {
			t.Run(sh.name+"/"+c.raw, func(t *testing.T) {
				in := strings.Replace(strings.Replace(sh.in, "%s", c.raw, 1), "%s", c.raw, 1)
				got, _, ok := Parse(gjson.Parse(in))
				if !ok {
					t.Fatalf("Parse reported !ok for %q", in)
				}
				wantPresent := Kind(0)
				wantFresh := int64(100)
				if c.wantSet {
					wantPresent = KindCacheRead | KindCacheWrite
					wantFresh = max(100-2*c.want, 0)
				}
				if got.Present&(KindCacheRead|KindCacheWrite) != wantPresent {
					t.Errorf("Present&(read|write) = %v, want %v", got.Present&(KindCacheRead|KindCacheWrite), wantPresent)
				}
				if got.CacheRead != c.want || got.CacheWrite != c.want {
					t.Errorf("CacheRead/CacheWrite = %d/%d, want %d/%d", got.CacheRead, got.CacheWrite, c.want, c.want)
				}
				if got.FreshInput != wantFresh {
					t.Errorf("FreshInput = %d, want %d (never above the input total)", got.FreshInput, wantFresh)
				}
			})
		}
	}
}

// TestLenientOpenAIFieldsFallBack pins that a malformed OpenAI-shaped field reads as absent, so the
// next field in the same precedence order is read, as when the field is not on the wire at all.
func TestLenientOpenAIFieldsFallBack(t *testing.T) {
	for _, tc := range []struct {
		name, in         string
		wantRead, wantWr int64
	}{
		{"chat: malformed cached_tokens falls back to cache_read_input_tokens",
			`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":-5},"cache_read_input_tokens":40}`, 40, 0},
		{"chat: malformed nested write falls back to the bare write",
			`{"prompt_tokens":100,"prompt_tokens_details":{"cache_write_tokens":"9"},"cache_write_tokens":9}`, 0, 9},
		{"chat: malformed writes fall back to cache_creation_input_tokens",
			`{"prompt_tokens":100,"prompt_tokens_details":{"cache_write_tokens":-1},"cache_write_tokens":"x","cache_creation_input_tokens":30}`, 0, 30},
		{"responses: malformed nested write falls back to the bare write",
			`{"input_tokens":100,"input_tokens_details":{"cached_tokens":10,"cache_write_tokens":-50},"cache_write_tokens":20}`, 10, 20},
	} {
		got, _, _ := Parse(gjson.Parse(tc.in))
		if got.CacheRead != tc.wantRead || got.CacheWrite != tc.wantWr || got.FreshInput != 100-tc.wantRead-tc.wantWr {
			t.Errorf("%s: got %+v, want CacheRead %d, CacheWrite %d, FreshInput %d",
				tc.name, got, tc.wantRead, tc.wantWr, 100-tc.wantRead-tc.wantWr)
		}
	}
}

// TestLenientChatFieldsPrecedence covers how the malformed-vs-absent distinction on the
// litellm-anthropic fallback fields interacts with this dialect's existing OpenAI-shaped-wins
// precedence (see "chat prefers the ... over the anthropic-named field" in TestParse).
func TestLenientChatFieldsPrecedence(t *testing.T) {
	// The OpenAI-shaped nested field wins even when the Anthropic-named fallback is malformed:
	// once a valid nested field exists, the fallback is never consulted, so its own malformed
	// state (tested here) cannot matter. A malformed NESTED field is covered by
	// TestLenientOpenAIFieldsRejectMalformedValues and TestLenientOpenAIFieldsFallBack.
	t.Run("openai-shaped field wins over a malformed anthropic-named field", func(t *testing.T) {
		in := `{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":10},` +
			`"cache_read_input_tokens":"bad","cache_creation_input_tokens":"bad"}`
		got, _, ok := Parse(gjson.Parse(in))
		if !ok {
			t.Fatalf("Parse reported !ok for %q", in)
		}
		if got.CacheRead != 80 || got.CacheWrite != 10 {
			t.Errorf("CacheRead/CacheWrite = %d/%d, want 80/10 (the openai-shaped fields, unaffected by the malformed fallback)",
				got.CacheRead, got.CacheWrite)
		}
		if got.Present&(KindCacheRead|KindCacheWrite) != KindCacheRead|KindCacheWrite {
			t.Errorf("Present&(read|write) = %v, want both set from the openai-shaped fields", got.Present&(KindCacheRead|KindCacheWrite))
		}
	})
	// With no OpenAI-shaped field at all, a malformed fallback reads as fully absent: no count,
	// no Present bit — the same as the field never having been on the wire.
	t.Run("malformed anthropic-named field with no openai-shaped field reads as absent", func(t *testing.T) {
		in := `{"prompt_tokens":100,"completion_tokens":7,"cache_read_input_tokens":"bad","cache_creation_input_tokens":"bad"}`
		got, _, ok := Parse(gjson.Parse(in))
		if !ok {
			t.Fatalf("Parse reported !ok for %q", in)
		}
		if got.CacheRead != 0 || got.CacheWrite != 0 {
			t.Errorf("CacheRead/CacheWrite = %d/%d, want 0/0", got.CacheRead, got.CacheWrite)
		}
		if got.Present&(KindCacheRead|KindCacheWrite) != 0 {
			t.Errorf("Present&(read|write) = %v, want neither set (field absent, not a reported zero)", got.Present&(KindCacheRead|KindCacheWrite))
		}
		if got.FreshInput != 100 {
			t.Errorf("FreshInput = %d, want 100 (the full prompt, with no cache tier taken out of it)", got.FreshInput)
		}
	})
}

// TestZero covers every field, including CacheWrite1h: Zero's doc says "every count", and the
// bitwise OR must name all five fields or a hand-built Tiers (not just one that came through
// Parse, which keeps CacheWrite1h <= CacheWrite) can report Zero()==true with a real 1h count.
func TestZero(t *testing.T) {
	for name, tc := range map[string]struct {
		in   Tiers
		want bool
	}{
		"all zero":            {Tiers{}, true},
		"fresh input":         {Tiers{FreshInput: 1}, false},
		"cache read":          {Tiers{CacheRead: 1}, false},
		"cache write":         {Tiers{CacheWrite: 1}, false},
		"output":              {Tiers{Output: 1}, false},
		"1h only, hand-built": {Tiers{CacheWrite1h: 5}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.in.Zero(); got != tc.want {
				t.Errorf("Zero() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestMergerAllZeroStream covers a stream whose every event is benign-zero: Result must still
// report any=true (an event was seen), with every count at 0. Present is NOT the zero Kind here:
// input_tokens and output_tokens were both on the wire, just reported as 0, and Present must say
// so rather than claim those fields were never there at all.
func TestMergerAllZeroStream(t *testing.T) {
	got := merge(t, `{"input_tokens":0,"output_tokens":0}`, `{"output_tokens":0}`)
	want := Tiers{Present: KindFreshInput | KindOutput}
	if got != want {
		t.Fatalf("merge = %+v, want %+v (every count 0, but FreshInput/Output were reported, not absent)", got, want)
	}
}

// TestMergerLaterZeroInputDoesNotClobber pins the "a reported zero cannot [clobber]" half of
// Add's contract: a real FreshInput, followed by an event whose input_tokens reads 0 (hasInput
// false), must leave FreshInput at the real value.
func TestMergerLaterZeroInputDoesNotClobber(t *testing.T) {
	got := merge(t,
		`{"input_tokens":717,"cache_read_input_tokens":6656}`,
		`{"input_tokens":0,"output_tokens":5}`,
	)
	if got.FreshInput != 717 {
		t.Fatalf("FreshInput = %d, want 717 (a later reported zero must not clobber it)", got.FreshInput)
	}
	if got.Output != 5 {
		t.Fatalf("Output = %d, want 5", got.Output)
	}
}

// TestMergerResultAnyFalseBeforeAnyAdd pins Result's any=false path: a Merger that never had Add
// called reports no event seen, with the zero Tiers.
func TestMergerResultAnyFalseBeforeAnyAdd(t *testing.T) {
	var m Merger
	got, any := m.Result()
	if any {
		t.Fatalf("Result any=%v, want false before any Add", any)
	}
	if got != (Tiers{}) {
		t.Fatalf("Result tiers = %+v, want the zero Tiers", got)
	}
}

// TestPresentIsTrueOnlyForAnObjectWithAField is ported from providerusage_test.go. A null or an
// empty object is absent, not a block in an unknown dialect.
func TestPresentIsTrueOnlyForAnObjectWithAField(t *testing.T) {
	for in, want := range map[string]bool{
		`{"prompt_tokens":1}`: true,
		`{"x":null}`:          true,
		`{}`:                  false,
		`null`:                false,
		`[1]`:                 false,
		`3`:                   false,
		`"usage"`:             false,
	} {
		if got := Present(gjson.Parse(in)); got != want {
			t.Errorf("Present(%s) = %v, want %v", in, got, want)
		}
	}
	if Present(gjson.Get(`{}`, "usage")) {
		t.Error("Present(missing path) = true, want false")
	}
}

// TestPresentBitsDistinguishAbsentFromReportedZero pins Kind's whole reason for existing: a field
// absent from the wire and a field reported as a literal zero must read differently in Present,
// even though both leave the same Tiers count at 0 — the distinction a caller that persists this
// bitmask into a billing record, or apportions cost only when a field was actually reported, needs.
func TestPresentBitsDistinguishAbsentFromReportedZero(t *testing.T) {
	absent, _, ok := Parse(gjson.Parse(`{"input_tokens":5,"output_tokens":1}`))
	if !ok {
		t.Fatal("ok = false")
	}
	if absent.Present&KindCacheRead != 0 {
		t.Error("Present has KindCacheRead set for a block with no cache_read_input_tokens field at all")
	}
	reportedZero, _, ok := Parse(gjson.Parse(`{"input_tokens":5,"output_tokens":1,"cache_read_input_tokens":0}`))
	if !ok {
		t.Fatal("ok = false")
	}
	if reportedZero.Present&KindCacheRead == 0 {
		t.Error("Present has no KindCacheRead for a block that explicitly reported cache_read_input_tokens:0")
	}
	if absent.CacheRead != reportedZero.CacheRead {
		t.Fatalf("CacheRead values differ (%d vs %d); only Present should differ, not the count",
			absent.CacheRead, reportedZero.CacheRead)
	}
}

// TestPresenceDiffersBetweenChatWithAndWithoutCacheWrite pins that the not-yet-wire-confirmed
// cache_write_tokens path (see cacheWriteTokens) sets KindCacheWrite only when the wire actually
// carried a cache-write field — not just because the chat dialect in general sometimes carries
// one. This covers the nested path only; TestParse's "chat with bare cache write" and "responses
// with only a bare cache write" cases cover the bare path documented in accountant.go.
func TestPresenceDiffersBetweenChatWithAndWithoutCacheWrite(t *testing.T) {
	without, _, ok := Parse(gjson.Parse(`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80}}`))
	if !ok {
		t.Fatal("ok = false")
	}
	if without.Present&KindCacheWrite != 0 {
		t.Error("Present has KindCacheWrite set with no cache-write field on the wire at all")
	}
	with, _, ok := Parse(gjson.Parse(`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":10}}`))
	if !ok {
		t.Fatal("ok = false")
	}
	if with.Present&KindCacheWrite == 0 {
		t.Error("Present has no KindCacheWrite set with a nested cache_write_tokens on the wire")
	}
}

// TestMergerUnionsPresenceAcrossFrames pins Present's union rule: once a field is observed on the
// wire, a later event that omits it must not clear the bit — even though, for a different field
// (FreshInput), the VALUE a later event carries replaces rather than maxes the running total. The
// bit and the value follow different rules on purpose; see Merger's doc comment.
func TestMergerUnionsPresenceAcrossFrames(t *testing.T) {
	got := merge(t,
		`{"input_tokens":3,"cache_read_input_tokens":10}`,
		`{"output_tokens":7}`,
	)
	want := KindFreshInput | KindCacheRead | KindOutput
	if got.Present != want {
		t.Fatalf("Present = %b, want %b (union across both frames, not just the last one)", got.Present, want)
	}
}
