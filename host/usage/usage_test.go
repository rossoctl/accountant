package usage

import (
	"fmt"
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
			Tiers{FreshInput: 3, CacheRead: 10, CacheWrite: 20, Output: 4}, true, true},
		"anthropic 1h": {`{"input_tokens":3,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":15},"output_tokens":4}`,
			Tiers{FreshInput: 3, CacheWrite: 20, CacheWrite1h: 15, Output: 4}, true, true},
		// A 1h count larger than its own frame's cache-write total is not a breakdown of it, so it
		// is dropped to 0 rather than reported as larger than the thing it is a subset of.
		"anthropic 1h oversized in its own block": {`{"input_tokens":3,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":50},"output_tokens":4}`,
			Tiers{FreshInput: 3, CacheWrite: 20, CacheWrite1h: 0, Output: 4}, true, true},
		"responses": {`{"input_tokens":100,"input_tokens_details":{"cached_tokens":60,"cache_write_tokens":30},"output_tokens":5}`,
			Tiers{FreshInput: 10, CacheRead: 60, CacheWrite: 30, Output: 5}, true, true},
		"responses clamps": {`{"input_tokens":10,"input_tokens_details":{"cached_tokens":60},"output_tokens":5}`,
			Tiers{CacheRead: 60, Output: 5}, true, true},
		"chat": {`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80}}`,
			Tiers{FreshInput: 20, CacheRead: 80, Output: 7}, true, true},
		"chat clamps": {`{"prompt_tokens":10,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80}}`,
			Tiers{CacheRead: 80, Output: 7}, true, true},
		// cache_write_tokens is reported the same way on the chat dialect as on Responses
		// (accountant.go's OpenAI conversion treats prompt_tokens and input_tokens as one rule): a
		// write is still inside prompt_tokens and must come out of FreshInput, or it bills at the
		// fresh rate instead of the write rate.
		"chat with cache write": {`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":10}}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, Output: 7}, true, true},
		// The write path is not yet confirmed from the wire (accountant.go documents it bare, with
		// no details-object parent, unlike its sibling cached_tokens). A corpus that reports it bare
		// must not read as a silent zero.
		"chat with bare cache write": {`{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":80},"cache_write_tokens":10}`,
			Tiers{FreshInput: 10, CacheRead: 80, CacheWrite: 10, Output: 7}, true, true},
		"responses with bare cache write": {`{"input_tokens":100,"input_tokens_details":{"cached_tokens":60},"cache_write_tokens":30,"output_tokens":5}`,
			Tiers{FreshInput: 10, CacheRead: 60, CacheWrite: 30, Output: 5}, true, true},
		// No details object at all: a write with no read, reported entirely bare. The branch
		// detection must route here on the bare field alone, or this falls to the Anthropic
		// else-branch and reads CacheWrite as 0 (round-3 review finding).
		"responses with only a bare cache write, no details object": {`{"input_tokens":100,"cache_write_tokens":30,"output_tokens":5}`,
			Tiers{FreshInput: 70, CacheWrite: 30, Output: 5}, true, true},
		// When both paths are present, the nested one wins (it matches the confirmed sibling field).
		"responses prefers the nested cache write over a bare one": {
			`{"input_tokens":100,"input_tokens_details":{"cached_tokens":60,"cache_write_tokens":30},"cache_write_tokens":999,"output_tokens":5}`,
			Tiers{FreshInput: 10, CacheRead: 60, CacheWrite: 30, Output: 5}, true, true},
		// Anthropic's plain streaming message_delta: output only, no input count.
		"output only": {`{"output_tokens":42}`, Tiers{Output: 42}, false, true},
		// A zero input count is not a reported input: hasInput stays false so a merge does not
		// replace an earlier real FreshInput with this block's zero.
		"zero input": {`{"input_tokens":0,"output_tokens":5}`, Tiers{Output: 5}, false, true},
		// The ?beta=true path: a later event repeats no input_tokens but carries the deferred cache
		// split. The output-only branch must still read the cache fields (a host bug, #1610).
		"output only with deferred cache (beta path)": {`{"output_tokens":7,"cache_read_input_tokens":10,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_1h_input_tokens":15}}`,
			Tiers{CacheRead: 10, CacheWrite: 20, CacheWrite1h: 15, Output: 7}, false, true},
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
	want := Tiers{FreshInput: 3, CacheRead: 10, CacheWrite: 50, CacheWrite1h: 15, Output: 7}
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
// report any=true (an event was seen), with every tier at 0.
func TestMergerAllZeroStream(t *testing.T) {
	got := merge(t, `{"input_tokens":0,"output_tokens":0}`, `{"output_tokens":0}`)
	if got != (Tiers{}) {
		t.Fatalf("merge = %+v, want the zero Tiers", got)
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
