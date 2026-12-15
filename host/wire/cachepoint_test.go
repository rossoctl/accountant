package wire

import (
	"fmt"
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

// A mark on a tool or system entry that holds content sits at that entry, a content-block mark at
// its message, ttl "1h" else "5m". A standalone cachePoint entry is no position (it leaves the
// body), so its mark sits on the last kept position before it. An earlier host-side parser gave
// the entry its own index; that is the one deliberate difference.
func TestParse_BedrockCachePoint(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []accountant.Breakpoint
	}{
		{"system, a standalone entry marks the last kept position",
			`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":[{"text":"hi"}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionSystem, 0), TTL: "5m"}}},
		{"messages, content block marks its message, ttl 1h",
			`{"messages":[{"role":"user","content":[{"text":"hi"},{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionMessages, 0), TTL: "1h"}}},
		{"tools, a standalone entry marks the last kept position",
			`{"tools":[{"name":"a"},{"name":"b"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":"x"}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionTools, 1), TTL: "5m"}}},
		{"two marks, as the Bedrock body of #1742",
			`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":[{"text":"hi","cachePoint":{"type":"default","ttl":"5m"}}]}]}`,
			[]accountant.Breakpoint{{Pos: pos(accountant.SectionSystem, 0), TTL: "5m"}, {Pos: pos(accountant.SectionMessages, 0), TTL: "5m"}}},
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

func hashes(t *testing.T, body string) []string {
	t.Helper()
	b, _, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range b.Pos {
		out = append(out, fmt.Sprint(p.Hash))
	}
	return out
}

func sameHashes(t *testing.T, a, b string) {
	t.Helper()
	x, y := hashes(t, a), hashes(t, b)
	if len(x) != len(y) {
		t.Fatalf("positions %d vs %d", len(x), len(y))
	}
	for i := range x {
		if x[i] != y[i] {
			t.Fatalf("position %d hash differs", i)
		}
	}
}

func TestParse_CachePointLeavesTheHash(t *testing.T) {
	// A standalone entry is not a position, so a moved mark gives the same hashes.
	sameHashes(t,
		`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}},{"text":"b"}],"messages":[{"role":"user","content":"x"}]}`,
		`{"system":[{"text":"a"},{"text":"b"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":"x"}]}`)
	sameHashes(t,
		`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":"x"}]}`,
		`{"system":[{"text":"a"}],"messages":[{"role":"user","content":"x"}]}`)
	sameHashes(t,
		`{"tools":[{"name":"a"},{"cachePoint":{"type":"default"}},{"name":"b"}],"messages":[{"role":"user","content":"x"}]}`,
		`{"tools":[{"name":"a"},{"name":"b"}],"messages":[{"role":"user","content":"x"}]}`)
	// A content-block mark, standalone or as a key, leaves the message hash.
	sameHashes(t,
		`{"messages":[{"role":"user","content":[{"text":"hi"},{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"text":"hi"}]}]}`)
	sameHashes(t,
		`{"messages":[{"role":"user","content":[{"text":"hi","cachePoint":{"type":"default"}}]}]}`,
		`{"messages":[{"role":"user","content":[{"text":"hi"}]}]}`)
	sameHashes(t,
		`{"system":[{"text":"a","cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":"x"}]}`,
		`{"system":[{"text":"a"}],"messages":[{"role":"user","content":"x"}]}`)
	// A null cachePoint is not a mark: it stays in the hash.
	a, b := hashes(t, `{"messages":[{"role":"user","content":[{"text":"hi","cachePoint":null}]}]}`),
		hashes(t, `{"messages":[{"role":"user","content":[{"text":"hi"}]}]}`)
	if a[0] == b[0] {
		t.Fatal("a null cachePoint should stay in the hash")
	}
	// A mark with nothing before it protects nothing.
	eqBps(t, bps(t, `{"system":[{"cachePoint":{"type":"default"}},{"text":"a"}],"messages":[{"role":"user","content":"x"}]}`), nil)
	// The size keeps the mark bytes of a key-form mark.
	body, _, _ := Parse([]byte(`{"messages":[{"role":"user","content":[{"text":"hi","cachePoint":{"type":"default"}}]}]}`))
	if int(body.Pos[0].Bytes) != len(`{"role":"user","content":[{"text":"hi","cachePoint":{"type":"default"}}]}`) {
		t.Fatalf("size %d", body.Pos[0].Bytes)
	}
}

func TestAllMarksAsk1h_CachePoint(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{`{"messages":[{"role":"user","content":[{"text":"a"},{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`, true},
		{`{"messages":[{"role":"user","content":[{"text":"a"},{"cachePoint":{"type":"default"}}]}]}`, false},
		{`{"system":[{"text":"a"},{"cachePoint":{"type":"default","ttl":"1h"}}],"messages":[{"role":"user","content":[{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`, true},
		{`{"system":[{"text":"a"},{"cachePoint":{"type":"default"}}],"messages":[{"role":"user","content":[{"cachePoint":{"type":"default","ttl":"1h"}}]}]}`, false},
		{`{"messages":[{"role":"user","cachePoint":{"type":"default"},"content":"x"}]}`, false},
		{`{"messages":[{"role":"user","content":[{"text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}},{"cachePoint":{"type":"default"}}]}]}`, false},
	}
	for _, c := range cases {
		if got := AllMarksAsk1h([]byte(c.body)); got != c.want {
			t.Errorf("%s: got %v want %v", c.body, got, c.want)
		}
	}
}

// The hash walk and the mark walk agree: a cachePoint key leaves the hash exactly where
// eachCachePoint counts it as a mark, and stays as data elsewhere.
func TestCachePoint_HashAndMarkWalkAgree(t *testing.T) {
	hashOf := func(body string) []string { return hashes(t, body) }
	// (a) A cachePoint key on a message itself is data: it stays in the hash, and is no breakpoint.
	withKey := `{"messages":[{"role":"user","cachePoint":{"type":"default"},"content":"x"}]}`
	without := `{"messages":[{"role":"user","content":"x"}]}`
	if hashOf(withKey)[0] == hashOf(without)[0] {
		t.Error("a cachePoint key on a message left the hash")
	}
	eqBps(t, bps(t, withKey), nil)
	// (b) An escaped key is treated like the literal one: it leaves the hash and is a breakpoint,
	// and an escaped standalone entry is no position.
	// The raw strings below hold the JSON escape for P inside the key, so only a gate that decodes escapes finds it.
	esc := `{"system":[{"text":"a","cache\u0050oint":{"type":"default","ttl":"1h"}}],"messages":[{"role":"user","content":"x"}]}`
	plain := `{"system":[{"text":"a"}],"messages":[{"role":"user","content":"x"}]}`
	sameHashes(t, esc, plain)
	eqBps(t, bps(t, esc), []accountant.Breakpoint{{Pos: pos(accountant.SectionSystem, 0), TTL: "1h"}})
	if !AllMarksAsk1h([]byte(esc)) {
		t.Error("an escaped 1h cachePoint key is not counted by AllMarksAsk1h")
	}
	escEntry := `{"system":[{"text":"a"},{"cache\u0050oint":{"type":"default"}}],"messages":[{"role":"user","content":"x"}]}`
	sameHashes(t, escEntry, plain)
	eqBps(t, bps(t, escEntry), []accountant.Breakpoint{{Pos: pos(accountant.SectionSystem, 0), TTL: "5m"}})
	// (c) A cachePoint key on a block inside a tool_result's own content is data: it stays in the
	// hash, and is no breakpoint.
	nested := `{"messages":[{"role":"user","content":[{"toolResult":{},"content":[{"text":"r","cachePoint":{"type":"default"}}]}]}]}`
	nestedPlain := `{"messages":[{"role":"user","content":[{"toolResult":{},"content":[{"text":"r"}]}]}]}`
	if hashOf(nested)[0] == hashOf(nestedPlain)[0] {
		t.Error("a nested cachePoint key left the hash")
	}
	eqBps(t, bps(t, nested), nil)
	if AllMarksAsk1h([]byte(nested)) {
		t.Error("a nested cachePoint was counted")
	}
}
