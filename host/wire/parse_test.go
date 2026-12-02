package wire

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rossoctl/accountant"
)

// want is the golden shape of one fixture: the positions of each section (by their wire byte
// size, in hash order) and the breakpoints Parse must find.
type want struct {
	Tools       []int       `json:"tools"`
	System      []int       `json:"system"`
	Messages    []int       `json:"messages"`
	Breakpoints []wantBreak `json:"breakpoints"`
}

type wantBreak struct {
	Section string `json:"section"`
	Index   int    `json:"index"`
	TTL     string `json:"ttl"`
}

// loadWant decodes a fixture's sibling .want.json by hand, because the Tools/System/Messages
// fields above do not share one array under one json tag.
func loadWant(t *testing.T, path string) want {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var w struct {
		Tools       []int       `json:"tools"`
		System      []int       `json:"system"`
		Messages    []int       `json:"messages"`
		Breakpoints []wantBreak `json:"breakpoints"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return want{Tools: w.Tools, System: w.System, Messages: w.Messages, Breakpoints: w.Breakpoints}
}

func TestParse_Golden(t *testing.T) {
	cases := []string{
		"anthropic_basic",
		"anthropic_cache_control",
		"anthropic_system_array",
		"chat_basic",
		"chat_system_msg",
		"responses_basic",
		// system is preferred over instructions when a body states both.
		"responses_system_over_instructions",
		// A body shaped like Responses (input, no messages): Parse goes by the body's own shape,
		// which is the only input it has -- there is no format parameter to go by instead.
		"responses_shape_ignores_path",
		// The rest of this list is the accountant#150 phase 0 corpus: cases carried over from a
		// host's own equivalence test for its own copy of this logic, merged here so the corpus
		// persists in one place instead of a throwaway diff script.
		"tools_and_marks",
		"message_level_mark",
		"block_level_marks",
		"nested_tool_result_mark",
	}
	for _, file := range cases {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", file+".json"))
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			w := loadWant(t, filepath.Join("testdata", file+".want.json"))

			body, bps, err := Parse(raw)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}

			gotTools := sectionSizes(body, accountant.SectionTools)
			gotSystem := sectionSizes(body, accountant.SectionSystem)
			gotMessages := sectionSizes(body, accountant.SectionMessages)
			assertSizes(t, "tools", gotTools, w.Tools)
			assertSizes(t, "system", gotSystem, w.System)
			assertSizes(t, "messages", gotMessages, w.Messages)

			if len(bps) != len(w.Breakpoints) {
				t.Fatalf("got %d breakpoints, want %d: %+v", len(bps), len(w.Breakpoints), bps)
			}
			for i, wb := range w.Breakpoints {
				got := bps[i]
				if string(got.Pos.Section) != wb.Section || got.Pos.Index != wb.Index || got.TTL != wb.TTL {
					t.Errorf("breakpoint %d: got %+v, want section=%s index=%d ttl=%s", i, got, wb.Section, wb.Index, wb.TTL)
				}
			}
		})
	}
}

// sectionSizes reads the wire byte size of every position of one section, in position order.
func sectionSizes(b accountant.Body, s accountant.Section) []int {
	start, end := sectionBounds(b, s)
	var out []int
	for i := start; i < end; i++ {
		out = append(out, int(b.Pos[i].Bytes))
	}
	return out
}

func sectionBounds(b accountant.Body, s accountant.Section) (int, int) {
	idx := map[accountant.Section]int{accountant.SectionTools: 0, accountant.SectionSystem: 1, accountant.SectionMessages: 2}[s]
	start := b.Start[idx]
	end := len(b.Pos)
	if idx < 2 {
		end = b.Start[idx+1]
	}
	return start, end
}

func assertSizes(t *testing.T, name string, got, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %d positions %v, want %d %v", name, len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s[%d]: got %d bytes, want %d", name, i, got[i], want[i])
		}
	}
}

// TestParse_CacheControlStrippedFromHash: the hash leaves out cache_control, so two bodies that
// differ only by a cache_control mark on an otherwise identical block hash equal at that
// position.
func TestParse_CacheControlStrippedFromHash(t *testing.T) {
	plain, err := os.ReadFile(filepath.Join("testdata", "anthropic_basic.json"))
	if err != nil {
		t.Fatal(err)
	}
	marked, err := os.ReadFile(filepath.Join("testdata", "anthropic_cache_control.json"))
	if err != nil {
		t.Fatal(err)
	}
	bodyA, _, err := Parse(plain)
	if err != nil {
		t.Fatal(err)
	}
	bodyB, _, err := Parse(marked)
	if err != nil {
		t.Fatal(err)
	}
	startA, _ := sectionBounds(bodyA, accountant.SectionSystem)
	startB, _ := sectionBounds(bodyB, accountant.SectionSystem)
	if bodyA.Pos[startA].Hash != bodyB.Pos[startB].Hash {
		t.Errorf("system position hash differs with and without cache_control: %d != %d", bodyA.Pos[startA].Hash, bodyB.Pos[startB].Hash)
	}
	// The sizes must still differ: the size keeps the cache_control bytes.
	if bodyA.Pos[startA].Bytes == bodyB.Pos[startB].Bytes {
		t.Errorf("sizes should differ (marks count toward wire size), both are %d", bodyA.Pos[startA].Bytes)
	}
}

// TestWithoutCacheMarks_EscapedKeyStripped: an escaped cache_control key (e.g. "cache_control")
// has no literal "cache_control" substring in the position's raw bytes, but gjson decodes the
// escape when it reads the key, so eachMark still counts it as a mark. The literal-text fast path
// in WithoutCacheMarks must not keep it in the hash: a position with only an escaped mark must
// hash the same as the identical block with no mark at all.
func TestWithoutCacheMarks_EscapedKeyStripped(t *testing.T) {
	plain := []byte(`{"system":[{"type":"text","text":"a"}],"messages":[{"role":"user","content":"hi"}]}`)
	escaped := []byte(`{"system":[{"type":"text","text":"a","cache\u005fcontrol":{"ttl":"1h"}}],"messages":[{"role":"user","content":"hi"}]}`)

	plainBody, _, err := Parse(plain)
	if err != nil {
		t.Fatal(err)
	}
	escapedBody, bps, err := Parse(escaped)
	if err != nil {
		t.Fatal(err)
	}
	if len(bps) != 1 {
		t.Fatalf("got %d breakpoints for a body with one escaped mark, want 1: %+v", len(bps), bps)
	}
	startA, _ := sectionBounds(plainBody, accountant.SectionSystem)
	startB, _ := sectionBounds(escapedBody, accountant.SectionSystem)
	if plainBody.Pos[startA].Hash != escapedBody.Pos[startB].Hash {
		t.Error("an escaped cache_control key was left in the hash: it differs from the same block with no mark at all")
	}
}

// TestWithoutCacheMarks_NullStillLeavesTheHash: a null cache_control is not a mark (it is not a
// breakpoint, and AllMarksAsk1h does not count it), but the key still leaves the hash, the same
// as any other cache_control in a cache-metadata location, whatever its value -- a client that
// clears its mark to null must not look like a content edit, or the common prefix with the
// previous request is lost.
func TestWithoutCacheMarks_NullStillLeavesTheHash(t *testing.T) {
	plain := []byte(`{"system":[{"type":"text","text":"a"}],"messages":[{"role":"user","content":"hi"}]}`)
	withNull := []byte(`{"system":[{"type":"text","text":"a","cache_control":null}],"messages":[{"role":"user","content":"hi"}]}`)

	plainBody, _, err := Parse(plain)
	if err != nil {
		t.Fatal(err)
	}
	nullBody, bps, err := Parse(withNull)
	if err != nil {
		t.Fatal(err)
	}
	if len(bps) != 0 {
		t.Fatalf("got %d breakpoints for a body with only a null cache_control, want 0: %+v", len(bps), bps)
	}
	startA, _ := sectionBounds(plainBody, accountant.SectionSystem)
	startB, _ := sectionBounds(nullBody, accountant.SectionSystem)
	if plainBody.Pos[startA].Hash != nullBody.Pos[startB].Hash {
		t.Error("a null cache_control was left in the hash: it should match the same block with no mark at all")
	}
}

// nestedToolResultContent builds one user message whose content is a tool_result wrapped in a
// tool_result, depth times, with mark (empty, or a cache_control member) on the innermost text
// block. It is the same content/tool_result shape TestParse_ToolParamNamedCacheControlStaysInHash
// nests once, just far deeper, to exercise the maxContentDepth bound.
func nestedToolResultContent(depth int, mark string) []byte {
	block := `{"type":"text","text":"x"` + mark + `}`
	for i := 0; i < depth; i++ {
		block = `{"type":"tool_result","tool_use_id":"x","content":[` + block + `]}`
	}
	return []byte(`{"messages":[{"role":"user","content":[` + block + `]}]}`)
}

// TestDeepContentNesting_StaysBounded pins the maxContentDepth bound: gjson's ForEach rescans the
// rest of a value at every level it descends, so without a bound, eachMark and FindCacheMark cost
// grows with nesting depth. 4000 levels is far past anything the wire itself produces (two levels
// below a position). A mark past the bound is out of reach: that is the bound's point, so it is
// correctly not stripped from the hash, not counted as a breakpoint, and not seen by
// AllMarksAsk1h either.
func TestDeepContentNesting_StaysBounded(t *testing.T) {
	const depth = 4000
	noMark := nestedToolResultContent(depth, "")
	if _, _, err := Parse(noMark); err != nil {
		t.Error(err)
	}
	if AllMarksAsk1h(noMark) {
		t.Error("AllMarksAsk1h: no mark anywhere, want false")
	}

	deepMark := nestedToolResultContent(depth, `,"cache_control":{"type":"ephemeral"}`)
	_, bps, err := Parse(deepMark)
	if err != nil {
		t.Error(err)
	}
	if AllMarksAsk1h(deepMark) {
		t.Error("AllMarksAsk1h: mark past maxContentDepth is out of reach, want false")
	}
	if len(bps) != 0 {
		t.Errorf("mark past maxContentDepth: got %d breakpoints, want 0 (out of reach)", len(bps))
	}
}

func TestParse_RejectsNonJSON(t *testing.T) {
	_, _, err := Parse([]byte("not json"))
	if err == nil {
		t.Fatal("Parse of non-JSON: want an error, got nil")
	}
}

// TestParse_StructuralEdgeCases is the rest of the accountant#150 phase 0 corpus: a host's own
// equivalence test's cases that pin a shape or an error, not a set of positions, so they do not
// fit TestParse_Golden's want.json format.
func TestParse_StructuralEdgeCases(t *testing.T) {
	big := strings.Repeat("x", 2000)
	cases := []struct {
		name    string
		raw     string
		wantErr bool
		// wantEmpty is true when raw parses but has no messages/input array, so Parse gives an
		// empty body and no breakpoints.
		wantEmpty bool
		// wantTools, wantSystem, wantMessages pin the parsed sizes for a case that is neither an
		// error nor empty: a wrong rule (last-key-wins, reading into a string, stopping early)
		// must change one of these, or the case does not test what its comment claims.
		wantTools, wantSystem, wantMessages []int
	}{
		{name: "empty", raw: ``, wantErr: true},
		{name: "invalid", raw: `{"messages":[{"role":"user"`, wantErr: true},
		{name: "not object", raw: `[1,2,3]`, wantEmpty: true},
		{name: "no messages", raw: `{"system":"s","tools":[{"name":"a"}]}`, wantEmpty: true},
		{name: "messages object", raw: `{"messages":{"a":1}}`, wantEmpty: true},
		{name: "nested only", raw: `{"x":{"messages":[{"role":"user"}]}}`, wantEmpty: true},
		{
			// scan's first-key-wins rule (the same rule gjson.Get itself follows) must hold for
			// every section, not just one: a duplicate system or messages key is read from its
			// first occurrence, the second (and its own message) is ignored, not merged with it.
			// The two occurrences of each key are given different lengths, so a last-key-wins
			// bug, or one that merges both arrays, changes the size this pins.
			name:         "duplicate keys",
			raw:          `{"messages":[{"role":"user","content":"aaaa"}],"messages":[{"role":"user","content":"b"}],"system":"x","system":"yyy"}`,
			wantSystem:   []int{3},
			wantMessages: []int{32},
		},
		{
			name:         "whitespace",
			raw:          " \n{ \"messages\" : [ { \"role\" : \"user\" } ] , \"system\" : [ \"s\" ] }",
			wantSystem:   []int{3},
			wantMessages: []int{19},
		},
		{
			// A content string that happens to contain the literal text of a JSON object plus a
			// "messages" key must not be read as a real top-level field: scan reads the root
			// object's own keys, not text that merely looks like JSON. A scan that read
			// nested.messages instead would give one 1-byte position (the "1" of [1]) here.
			name:         "escaped key text",
			raw:          `{"messages":[{"role":"user","content":"a\"messages\":[]"}],"nested":{"messages":[1]}}`,
			wantMessages: []int{44},
		},
		{
			// field order must not change the body: a large first message must not change how a
			// later system or tools field is read.
			name:         "messages first",
			raw:          `{"messages":[{"role":"user","content":"` + big + `"}],"system":"s","tools":[{"name":"t"}]}`,
			wantTools:    []int{12},
			wantSystem:   []int{3},
			wantMessages: []int{2028},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, bps, err := Parse([]byte(c.raw))
			if c.wantErr {
				if err == nil {
					t.Fatal("want an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if c.wantEmpty {
				if len(body.Pos) != 0 || len(bps) != 0 {
					t.Errorf("want an empty body and no breakpoints, got %+v, %+v", body, bps)
				}
				return
			}
			assertSizes(t, "tools", sectionSizes(body, accountant.SectionTools), c.wantTools)
			assertSizes(t, "system", sectionSizes(body, accountant.SectionSystem), c.wantSystem)
			assertSizes(t, "messages", sectionSizes(body, accountant.SectionMessages), c.wantMessages)
		})
	}
}

// TestParse_SubstringNotKey: the literal text "cache_control" inside a content string is not a
// cache_control key, so it must not be stripped from the hash or counted as a mark.
// mayMarkCacheControl's substring check sends this position down WithoutCacheMarks's slow path
// (the text matches), but FindCacheMark's precise check (a real object key, not a substring) must
// still find nothing to delete there.
func TestParse_SubstringNotKey(t *testing.T) {
	elem := `{"role":"user","content":"cache_control in text"}`
	raw := []byte(`{"messages":[` + elem + `]}`)

	body, bps, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(bps) != 0 {
		t.Errorf("got %d breakpoints for a content string that only contains the text \"cache_control\", want 0: %+v", len(bps), bps)
	}
	// Bytes alone cannot catch a wrongly stripped mark: Parse sizes every position from the
	// untouched element regardless of what WithoutCacheMarks returns (parse.go's sizes/add). Only
	// the hash reflects WithoutCacheMarks's output, so the hash is what must match the untouched
	// element's own hash for this to prove nothing was deleted.
	want := accountant.NewBody(nil, nil, [][]byte{[]byte(elem)})
	if body.Pos[0].Hash != want.Pos[0].Hash {
		t.Error("the hash differs from the untouched element's own hash: the text was wrongly treated as a mark and stripped")
	}
}

// TestClamp32 pins review of accountant#158: Parse's wire-size overwrite used to skip the same
// saturation NewBody applies to every other path into PosHash.Bytes, so a position's raw JSON
// over 2 GiB would wrap its Bytes negative, corrupting every later byte count and price for that
// body.
func TestClamp32(t *testing.T) {
	for _, c := range []struct {
		name string
		n    int
		want int32
	}{
		{"zero", 0, 0},
		{"ordinary size", 1000, 1000},
		{"at the boundary", math.MaxInt32, math.MaxInt32},
		{"one over the boundary", math.MaxInt32 + 1, math.MaxInt32},
		{"far over the boundary", math.MaxInt32 * 4, math.MaxInt32},
	} {
		if got := clamp32(c.n); got != c.want {
			t.Errorf("%s: clamp32(%d) = %d, want %d", c.name, c.n, got, c.want)
		}
	}
}

// TestAllMarksAsk1h pins the "every raw mark, not merged positions" rule: a position whose merged
// Breakpoint would read "1h" (because one of its marks does) must still make this false when
// another mark at that same position asked "5m".
func TestAllMarksAsk1h(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			"every mark asks 1h",
			`{"system":[{"type":"text","text":"a","cache_control":{"ttl":"1h"}}],"messages":[{"role":"user","content":"hi"}]}`,
			true,
		},
		{
			"one of two marks asks 1h",
			`{"system":[{"type":"text","text":"a","cache_control":{"ttl":"5m"}},{"type":"text","text":"b","cache_control":{"ttl":"1h"}}],"messages":[{"role":"user","content":"hi"}]}`,
			false,
		},
		{
			"no marks at all",
			`{"system":"a","messages":[{"role":"user","content":"hi"}]}`,
			false,
		},
		{
			// One message carries both its own 5m mark and a nested content-block 1h mark: the
			// merged Breakpoint for this position would read "1h" (breakpointsOf's "1h wins"
			// rule), but AllMarksAsk1h must still see the 5m mark and answer false.
			"element mark and nested content mark disagree on one message",
			`{"system":"a","messages":[{"role":"user","cache_control":{"ttl":"5m"},"content":[{"type":"text","text":"hi","cache_control":{"ttl":"1h"}}]}]}`,
			false,
		},
		{
			"only a top-level automatic-caching mark, asking 1h",
			`{"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[{"role":"user","content":"hi"}]}`,
			true,
		},
		{
			"a top-level 5m mark next to a 1h block mark",
			`{"cache_control":{"type":"ephemeral"},"system":[{"type":"text","text":"a","cache_control":{"ttl":"1h"}}],"messages":[{"role":"user","content":"hi"}]}`,
			false,
		},
		{
			// A 5m mark inside a tool_result's content is a mark too: it must make this false
			// even though the only top-level-of-content mark asks 1h.
			"a nested tool_result mark asks 5m next to a 1h tool mark",
			`{"tools":[{"name":"t","input_schema":{},"cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":[{"type":"text","text":"r","cache_control":{"type":"ephemeral"}}]}]}]}`,
			false,
		},
		{
			"a null cache_control is not a mark",
			`{"system":[{"type":"text","text":"a","cache_control":{"ttl":"1h"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":null}]}]}`,
			true,
		},
		{
			"an OpenAI-shaped body has no cache_control fields to find",
			`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`,
			false,
		},
		{
			// review of accountant#158: a Responses body's marks sit on its input items, not on a
			// top-level messages array. AllMarksAsk1h must fold the body the same way Parse does
			// (responsesSections), or it misses them and answers false while breakpointsOf finds
			// the same mark.
			"a Responses body's mark, on an input item, asking 1h",
			`{"instructions":"s","input":[{"role":"user","content":[{"type":"input_text","text":"a","cache_control":{"ttl":"1h"}}]}]}`,
			true,
		},
		{
			"a Responses body's mark, on an input item, asking 5m",
			`{"instructions":"s","input":[{"role":"user","content":[{"type":"input_text","text":"a","cache_control":{"ttl":"5m"}}]}]}`,
			false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AllMarksAsk1h([]byte(c.raw)); got != c.want {
				t.Errorf("AllMarksAsk1h(%s) = %v, want %v", c.name, got, c.want)
			}
		})
	}
}

// TestParse_InputAfterNonArrayMessages: a messages value that is not an array must not stop the
// scan before a later Responses input, so field order does not change the body.
func TestParse_InputAfterNonArrayMessages(t *testing.T) {
	for _, raw := range []string{
		`{"tools":[],"system":"s","messages":null,"input":"hi"}`,
		`{"input":"hi","tools":[],"system":"s","messages":null}`,
	} {
		body, _, err := Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		assertSizes(t, raw+" system", sectionSizes(body, accountant.SectionSystem), []int{3})
		assertSizes(t, raw+" messages", sectionSizes(body, accountant.SectionMessages), []int{4})
	}
}

// TestParse_ToolParamNamedCacheControlStaysInHash: only cache-metadata locations are marks. A
// tool parameter named cache_control is part of the tool definition, so a change to it changes
// the hash, while the tool's own mark still leaves it.
func TestParse_ToolParamNamedCacheControlStaysInHash(t *testing.T) {
	tool := func(typ, mark string) []byte {
		return []byte(`{"tools":[{"name":"t","input_schema":{"type":"object","properties":{"cache_control":{"type":"` +
			typ + `"}}}` + mark + `}],"messages":[{"role":"user","content":"hi"}]}`)
	}
	hash := func(raw []byte) uint64 {
		t.Helper()
		body, _, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return uint64(body.Pos[0].Hash)
	}
	if hash(tool("string", "")) == hash(tool("number", "")) {
		t.Error("a tool parameter named cache_control was stripped from the hash")
	}
	if hash(tool("string", "")) != hash(tool("string", `,"cache_control":{"type":"ephemeral"}`)) {
		t.Error("the tool's own cache_control mark is still in the hash")
	}
	// A tool_use input value named cache_control is data too.
	use := func(v string) []byte {
		return []byte(`{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"x","name":"t","input":{"cache_control":"` + v + `"}}]}]}`)
	}
	if hash(use("a")) == hash(use("b")) {
		t.Error("a tool_use input value named cache_control was stripped from the hash")
	}
	// A mark on a block nested in a tool_result's content still leaves the hash.
	nested := func(mark string) []byte {
		return []byte(`{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":[{"type":"text","text":"r"` + mark + `}]}]}]}`)
	}
	if hash(nested("")) != hash(nested(`,"cache_control":{"type":"ephemeral"}`)) {
		t.Error("a nested tool_result block's mark is still in the hash")
	}
}

// TestParse_AutomaticCachingBreakpoint: a top-level cache_control puts one breakpoint on the
// body's last position, merged with an explicit mark already there.
func TestParse_AutomaticCachingBreakpoint(t *testing.T) {
	cases := []struct {
		name, raw string
		want      []wantBreak
	}{
		{
			"one user message",
			`{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":"hi"}]}`,
			[]wantBreak{{"messages", 0, "5m"}},
		},
		{
			"1h, after messages",
			`{"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}],"cache_control":{"type":"ephemeral","ttl":"1h"}}`,
			[]wantBreak{{"messages", 1, "1h"}},
		},
		{
			"explicit system mark plus automatic",
			`{"cache_control":{"type":"ephemeral"},"system":[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]}`,
			[]wantBreak{{"system", 0, "5m"}, {"messages", 0, "5m"}},
		},
		{
			"explicit mark on the last message is not listed twice",
			`{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`,
			[]wantBreak{{"messages", 0, "5m"}},
		},
		{
			"no messages positions",
			`{"cache_control":{"type":"ephemeral"},"system":"s","messages":[]}`,
			[]wantBreak{{"system", 0, "5m"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, bps, err := Parse([]byte(c.raw))
			if err != nil {
				t.Fatal(err)
			}
			if len(bps) != len(c.want) {
				t.Fatalf("got %+v, want %+v", bps, c.want)
			}
			for i, w := range c.want {
				if g := bps[i]; string(g.Pos.Section) != w.Section || g.Pos.Index != w.Index || g.TTL != w.TTL {
					t.Errorf("breakpoint %d: got %+v, want %+v", i, g, w)
				}
			}
		})
	}
}

// TestParse_MarkBreakpoints: which cache_control values give a breakpoint. A null is not a mark,
// the same as in AllMarksAsk1h; a mark nested inside a tool_result's content names its enclosing
// position, the same marks WithoutCacheMarks strips from the hash.
func TestParse_MarkBreakpoints(t *testing.T) {
	cases := []struct {
		name, raw string
		want      []wantBreak
	}{
		{
			"null on a content block",
			`{"messages":[{"role":"user","content":[{"type":"text","text":"a","cache_control":null}]}]}`,
			nil,
		},
		{
			"null on a position",
			`{"system":[{"type":"text","text":"s","cache_control":null}],"messages":[{"role":"user","content":"hi"}]}`,
			nil,
		},
		{
			"mark nested in a tool_result's content",
			`{"tools":[{"name":"t","input_schema":{},"cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[{"role":"user","content":"q"},{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":[{"type":"text","text":"r","cache_control":{"type":"ephemeral"}}]}]}]}`,
			[]wantBreak{{"tools", 0, "1h"}, {"messages", 1, "5m"}},
		},
		{
			"a tool param named cache_control is not a mark",
			`{"tools":[{"name":"t","input_schema":{"properties":{"cache_control":{"type":"string"}}}}],"messages":[{"role":"user","content":"hi"}]}`,
			nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, bps, err := Parse([]byte(c.raw))
			if err != nil {
				t.Fatal(err)
			}
			if len(bps) != len(c.want) {
				t.Fatalf("got %+v, want %+v", bps, c.want)
			}
			for i, w := range c.want {
				if g := bps[i]; string(g.Pos.Section) != w.Section || g.Pos.Index != w.Index || g.TTL != w.TTL {
					t.Errorf("breakpoint %d: got %+v, want %+v", i, g, w)
				}
			}
		})
	}
}

// ParseCounted prices a returned thinking block at its own token count (design D16), the one
// thing Parse itself cannot do (it always passes a nil count).
func TestParseCountedPricesAThinkingBlockAtItsOwnCount(t *testing.T) {
	sig := strings.Repeat("S", 3000)
	count := func(key uint64) (int, bool) {
		if key == accountant.OpaqueKey(sig) {
			return 1000, true
		}
		return 0, false
	}
	msg := `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"` + sig + `"}]}`
	raw := []byte(`{"messages":[` + msg + `]}`)
	body, _, err := ParseCounted(raw, count)
	if err != nil {
		t.Fatal(err)
	}
	p := body.Pos[0]
	if p.OpaqueCounted != 3000 || p.OpaqueTokens != 1000 {
		t.Fatalf("position %+v, want 3000 counted bytes at 1000 tokens", p)
	}
	if nilBody, _, _ := Parse(raw); nilBody.Pos[0].OpaqueTokens != 0 {
		t.Fatalf("Parse (nil count) must not price the block at the table's count: %+v", nilBody.Pos[0])
	}
}
