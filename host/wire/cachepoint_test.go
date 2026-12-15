package wire

import (
	"testing"

	"github.com/rossoctl/accountant"
)

func bps(t *testing.T, body string) []accountant.Breakpoint {
	t.Helper()
	_, b, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func eqBps(t *testing.T, got, want []accountant.Breakpoint) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func pos(s accountant.Section, i int) accountant.Position {
	return accountant.Position{Section: s, Index: i}
}

// The expected values are hard-coded from context-guru's accwire rule (accwire/body.go
// breakpointsOf with schema.EachMark): a mark on a tool or system entry sits at its own index, a
// content-block mark at its message, ttl "1h" else "5m". They were not produced by this parser.
func TestParse_BedrockCachePoint(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []accountant.Breakpoint
	}{
		{"system, standalone entry marks its own index",
			`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":[{"text":"hi"}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionSystem, 1), TTL: "5m"}}},
		{"messages, content block marks its message, ttl 1h",
			`{"messages":[{"role":"user","content":[{"text":"hi"},{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionMessages, 0), TTL: "1h"}}},
		{"tools, standalone entry marks its own index",
			`{"tools":[{"name":"a"},{"name":"b"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":"x"}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionTools, 2), TTL: "5m"}}},
		{"two marks, as the Bedrock body of #1742",
			`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":[{"text":"hi","cachePoint":{"type":"default","ttl":"5m"}}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionSystem, 1), TTL: "5m"}, {Pos: pos(accountant.SectionMessages, 0), TTL: "5m"}}},
		{"two marks on one position merge, 1h wins",
			`{"messages":[{"role":"user","content":[{"cachePoint":{"type":"default"}},{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionMessages, 0), TTL: "1h"}}},
		{"a cachePoint on a message itself is not a mark",
			`{"messages":[{"role":"user","cachePoint":{"type":"default"},"content":"x"}]}`,
			nil},
		{"a null or a string cachePoint is not a mark",
			`{"messages":[{"role":"user","content":[{"cachePoint":null},{"cachePoint":"default"}]}]}`,
			nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { eqBps(t, bps(t, c.body), c.want) })
	}
}

// Nothing else moved: the other provider shapes give the same breakpoints as before, and a body
// with no cachePoint is unchanged whether or not it mentions the word.
func TestParse_CachePointLeavesOtherShapesAlone(t *testing.T) {
	anthropic := `{"system":[{"type":"text","text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
	eqBps(t, bps(t, anthropic), []accountant.Breakpoint{
		{Pos: pos(accountant.SectionSystem, 0), TTL: "1h"}, {Pos: pos(accountant.SectionMessages, 0), TTL: "5m"}})
	auto := `{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":"x"}]}`
	eqBps(t, bps(t, auto), []accountant.Breakpoint{{Pos: pos(accountant.SectionMessages, 0), TTL: "5m"}})
	plain := `{"messages":[{"role":"user","content":"x"}]}`
	eqBps(t, bps(t, plain), nil)
	// The word in message text is not a mark.
	eqBps(t, bps(t, `{"messages":[{"role":"user","content":[{"text":"a cachePoint key"}]}]}`), nil)
	// Mixed: cache_control and cachePoint on one position give one breakpoint.
	mixed := `{"messages":[{"role":"user","content":[{"text":"x","cache_control":{"type":"ephemeral"}},{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`
	eqBps(t, bps(t, mixed), []accountant.Breakpoint{{Pos: pos(accountant.SectionMessages, 0), TTL: "1h"}})
}
