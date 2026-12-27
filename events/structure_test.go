package events

import (
	"strconv"
	"strings"
	"testing"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// attrsMap indexes a slice of attributes by key, for tests.
func attrsMap(kv []attribute.KeyValue) map[string]attribute.Value {
	m := make(map[string]attribute.Value, len(kv))
	for _, a := range kv {
		m[string(a.Key)] = a.Value
	}
	return m
}

func wantInt(t *testing.T, m map[string]attribute.Value, key string, want int64) {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Errorf("%s: absent, want %d", key, want)
		return
	}
	if got := v.AsInt64(); got != want {
		t.Errorf("%s = %d, want %d", key, got, want)
	}
}

// filled makes a position of n bytes, all byte tag. Distinct tags give distinct content, so NewBody
// gives distinct cumulative hashes.
func filled(tag byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = tag
	}
	return b
}

// TestEncodeBodyCountsWorkedExample reproduces the §6.5 example at docs/events/events.md lines 308-315:
// 3 tool declarations, 2 system blocks, 5 messages give Start = [0, 3, 5] and 10 positions.
func TestEncodeBodyCountsWorkedExample(t *testing.T) {
	blob := func(n int) [][]byte {
		out := make([][]byte, n)
		for i := range out {
			out[i] = []byte(`{"x":1}`)
		}
		return out
	}
	b := accountant.NewBody(blob(3), blob(2), blob(5))
	m := attrsMap(encodeBodyCounts("body.in", b))

	wantInt(t, m, "body.in.tools.count", 3)
	wantInt(t, m, "body.in.system.count", 2)
	wantInt(t, m, "body.in.messages.count", 5)
}

// TestEncodeBodyCountsBytesAndMedia checks the A-sourced bytes/media_bytes/max_bytes math and the §6.5
// example's messages.media_bytes = 80000 (docs/events/events.md lines 335-358). The image is a base64
// block whose "data" string is 80000 bytes, which NewBody counts as media.
func TestEncodeBodyCountsBytesAndMedia(t *testing.T) {
	img := []byte(`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + strings.Repeat("A", 80000) + `"}}`)
	imgLen := len(img)

	b := accountant.NewBody(
		[][]byte{filled('t', 100)},     // 1 tool, 100 bytes
		[][]byte{filled('s', 200)},     // 1 system, 200 bytes
		[][]byte{img, filled('m', 50)}, // 2 messages: the image, then 50 bytes
	)
	m := attrsMap(encodeBodyCounts("body.in", b))

	wantInt(t, m, "body.in.tools.count", 1)
	wantInt(t, m, "body.in.tools.bytes", 100)
	wantInt(t, m, "body.in.tools.max_bytes", 100)
	wantInt(t, m, "body.in.tools.media_bytes", 0)

	wantInt(t, m, "body.in.messages.count", 2)
	wantInt(t, m, "body.in.messages.bytes", int64(imgLen+50))
	wantInt(t, m, "body.in.messages.media_bytes", 80000)
	wantInt(t, m, "body.in.messages.max_bytes", int64(imgLen))
}

// TestEncodeMessageShapeWorkedExample reproduces the H-sourced counts of the §6.5 example at
// docs/events/events.md lines 348-357. The host counts the shape; the module emits the numbers only.
func TestEncodeMessageShapeWorkedExample(t *testing.T) {
	shape := MessageShape{
		Parsed:             true,
		UserMessages:       3,
		AssistantMessages:  2,
		TextBlocks:         4,
		ThinkingBlocks:     1,
		ToolUseBlocks:      2,
		ToolResultBlocks:   2,
		ImageBase64:        1,
		ToolResultBytes:    5400,
		ToolResultMaxBytes: 4800,
		OpaqueBytes:        1200,
	}
	m := attrsMap(encodeMessageShape("body.in", shape))

	wantInt(t, m, "body.in.msg.user", 3)
	wantInt(t, m, "body.in.msg.assistant", 2)
	wantInt(t, m, "body.in.blk.text", 4)
	wantInt(t, m, "body.in.blk.thinking", 1)
	wantInt(t, m, "body.in.blk.tool_use", 2)
	wantInt(t, m, "body.in.blk.tool_result", 2)
	wantInt(t, m, "body.in.blk.image.base64", 1)
	wantInt(t, m, "body.in.tool_result.bytes", 5400)
	wantInt(t, m, "body.in.tool_result.max_bytes", 4800)
	wantInt(t, m, "body.in.opaque_bytes", 1200)
}

// TestEncodeMessageShapeUnparsedEmitsNothing checks E4: an unparsed shape emits no field, so storage
// never sees a zero the host did not count.
func TestEncodeMessageShapeUnparsedEmitsNothing(t *testing.T) {
	if kv := encodeMessageShape("body.in", MessageShape{}); len(kv) != 0 {
		t.Errorf("unparsed shape: got %d attributes, want 0", len(kv))
	}
}

// TestEncodeStructureFactsTokensOptional checks the H-sourced per-section tokens and tokens_basis: only
// what the host gave is emitted, and an unlisted basis becomes "other" (E1).
func TestEncodeStructureFactsTokensOptional(t *testing.T) {
	tok := 1234
	m := attrsMap(encodeStructureFacts("body.in", StructureFacts{
		MessagesTokens: &tok,
		TokensBasis:    "provider",
	}))
	wantInt(t, m, "body.in.messages.tokens", 1234)
	if _, ok := m["body.in.tools.tokens"]; ok {
		t.Errorf("body.in.tools.tokens: present, want absent")
	}
	if got := m["body.in.tokens_basis"].AsString(); got != "provider" {
		t.Errorf("tokens_basis = %q, want %q", got, "provider")
	}

	m2 := attrsMap(encodeStructureFacts("body.in", StructureFacts{TokensBasis: "wild_guess"}))
	if got := m2["body.in.tokens_basis"].AsString(); got != "other" {
		t.Errorf("unlisted tokens_basis = %q, want %q", got, "other")
	}
}

// TestCommonPrefix covers the four cases of docs/events/events.md §6.5 common_prefix: first request
// (nil prev), a full match, a partial match, and no match. Each message is 10 bytes, so the shared
// bytes are a multiple of 10. The bodies are messages-only, so every shared end maps to the messages
// section.
func TestCommonPrefix(t *testing.T) {
	a, b, c, d := filled('a', 10), filled('b', 10), filled('c', 10), filled('d', 10)
	fwd := accountant.NewBody(nil, nil, [][]byte{a, b, c, d})

	if cp := commonPrefix(nil, fwd); cp != nil {
		t.Errorf("first request: got %+v, want nil", cp)
	}

	full := accountant.NewBody(nil, nil, [][]byte{a, b, c, d})
	if cp := commonPrefix(&full, fwd); cp == nil || cp.Bytes != 40 || cp.Index != 3 {
		t.Errorf("full match: got %+v, want index 3 bytes 40", cp)
	}

	partial := accountant.NewBody(nil, nil, [][]byte{a, b, filled('x', 10), filled('y', 10)})
	if cp := commonPrefix(&partial, fwd); cp == nil || cp.Index != 1 || cp.Bytes != 20 {
		t.Errorf("partial match: got %+v, want index 1 bytes 20", cp)
	}

	none := accountant.NewBody(nil, nil, [][]byte{filled('z', 10), filled('w', 10)})
	if cp := commonPrefix(&none, fwd); cp != nil {
		t.Errorf("no match: got %+v, want nil", cp)
	}
}

// TestCommonPrefixSectionMapping checks that the shared-prefix end maps back to the right
// {section, index}: a match that ends on the first message reports section "messages", index 0.
func TestCommonPrefixSectionMapping(t *testing.T) {
	tool, sys, m0 := filled('t', 10), filled('s', 10), filled('0', 10)
	prev := accountant.NewBody([][]byte{tool}, [][]byte{sys}, [][]byte{m0, filled('1', 10)})
	fwd := accountant.NewBody([][]byte{tool}, [][]byte{sys}, [][]byte{m0, filled('9', 10)})

	cp := commonPrefix(&prev, fwd)
	if cp == nil {
		t.Fatalf("got nil, want a common prefix")
	}
	// Shared through the tool, the system block and the first message: section "messages", index 0,
	// bytes 30 (3 positions of 10 bytes).
	if cp.Section != accountant.SectionMessages || cp.Index != 0 || cp.Bytes != 30 {
		t.Errorf("got %+v, want {messages 0 30}", cp)
	}
}

// TestBodyPosIndexRejectsIndexPastItsOwnSection checks that a breakpoint whose index is past the end
// of its own section is rejected, even when the flat index it would compute still falls inside
// b.Pos as a whole because a later section continues there. A body with one tools position and two
// messages positions has len(b.Pos) == 3; {tools, 1} computes flat index 1, which is messages[0], not
// a tools position, so it must be rejected rather than silently read as a tools position.
func TestBodyPosIndexRejectsIndexPastItsOwnSection(t *testing.T) {
	b := accountant.NewBody([][]byte{filled('t', 4)}, nil, [][]byte{filled('a', 4), filled('b', 4)})
	if _, ok := bodyPosIndex(b, accountant.Position{Section: accountant.SectionTools, Index: 1}); ok {
		t.Errorf("bodyPosIndex(tools, 1) = ok, want rejected (tools has only index 0)")
	}
	// The real messages position at the same flat index is still reachable through its own section.
	if idx, ok := bodyPosIndex(b, accountant.Position{Section: accountant.SectionMessages, Index: 0}); !ok || idx != 1 {
		t.Errorf("bodyPosIndex(messages, 0) = %d, %v, want 1, true", idx, ok)
	}
}

// TestEncodeCommonPrefix checks the per-member attributes, and that a nil prefix emits nothing.
func TestEncodeCommonPrefix(t *testing.T) {
	if kv := encodeCommonPrefix("body.out", nil); len(kv) != 0 {
		t.Errorf("nil common prefix: got %d attributes, want 0", len(kv))
	}
	m := attrsMap(encodeCommonPrefix("body.out", &CommonPrefix{Section: accountant.SectionMessages, Index: 4, Bytes: 900}))
	if got := m["body.out.common_prefix.section"].AsString(); got != "messages" {
		t.Errorf("section = %q, want %q", got, "messages")
	}
	wantInt(t, m, "body.out.common_prefix.index", 4)
	wantInt(t, m, "body.out.common_prefix.bytes", 900)
}

// TestEncodePrefixAtBreakpoints checks that a breakpoint hashes the cumulative prefix hash at its
// position, and that an out-of-range breakpoint is skipped.
func TestEncodePrefixAtBreakpoints(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	b := accountant.NewBody(nil, nil, [][]byte{filled('a', 10), filled('b', 10)})
	bps := []accountant.Breakpoint{
		{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 1}, TTL: "5m"},
		{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 50}, TTL: "1h"}, // out of range: skipped
	}
	kv := e.encodePrefixAtBreakpoints("body.in", b, bps)
	if len(kv) != 1 {
		t.Fatalf("got %d attributes, want 1", len(kv))
	}
	var list []string
	if err := unmarshalString(kv[0].Value.AsString(), &list); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d hashes, want 1 (the in-range breakpoint)", len(list))
	}
	// The hash is a direct id_hash of position index 1's cumulative prefix hash, formatted base-16.
	want := e.hasher.idHash("prefix", strconv.FormatUint(b.Pos[1].Hash, 16))
	if list[0] != want {
		t.Errorf("prefix hash = %q, want %q", list[0], want)
	}
}

// prefixAtMessagesEntry mirrors the {hash, bytes} shape encodePrefixAtMessages marshals, for tests.
type prefixAtMessagesEntry struct {
	Hash  string `json:"hash"`
	Bytes int    `json:"bytes"`
}

// TestEncodePrefixAtMessages checks that encodePrefixAtMessages emits one {hash, bytes} entry per
// message position, with hash equal to the direct id_hash of that position's cumulative prefix hash
// (same as encodePrefixAtBreakpoints), and bytes equal to the cumulative byte count of the whole body
// -- tools, then system, then messages -- not only of the messages seen so far.
func TestEncodePrefixAtMessages(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	tool, sys := filled('t', 4), filled('s', 4)
	m0, m1 := filled('a', 10), filled('b', 10)
	b := accountant.NewBody([][]byte{tool}, [][]byte{sys}, [][]byte{m0, m1})

	kv := e.encodePrefixAtMessages("body.out", b)
	if len(kv) != 1 {
		t.Fatalf("got %d attributes, want 1", len(kv))
	}
	var list []prefixAtMessagesEntry
	if err := unmarshalString(kv[0].Value.AsString(), &list); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d entries, want 2 (one per message)", len(list))
	}

	messagesStart, _ := sectionBounds(b, 2)
	wantHash0 := e.hasher.idHash("prefix", strconv.FormatUint(b.Pos[messagesStart].Hash, 16))
	wantHash1 := e.hasher.idHash("prefix", strconv.FormatUint(b.Pos[messagesStart+1].Hash, 16))
	if list[0].Hash != wantHash0 {
		t.Errorf("entry 0 hash = %q, want %q", list[0].Hash, wantHash0)
	}
	if list[1].Hash != wantHash1 {
		t.Errorf("entry 1 hash = %q, want %q", list[1].Hash, wantHash1)
	}

	// bytes is cumulative across all three sections: tool (4) + system (4) + message 0 (10) = 18;
	// then + message 1 (10) = 28.
	if list[0].Bytes != 18 {
		t.Errorf("entry 0 bytes = %d, want 18", list[0].Bytes)
	}
	if list[1].Bytes != 28 {
		t.Errorf("entry 1 bytes = %d, want 28", list[1].Bytes)
	}
}

// TestEncodePrefixAtMessagesEmptyMessages checks that a body with no messages emits nothing.
func TestEncodePrefixAtMessagesEmptyMessages(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	b := accountant.NewBody([][]byte{filled('t', 4)}, [][]byte{filled('s', 4)}, nil)
	if kv := e.encodePrefixAtMessages("body.out", b); len(kv) != 0 {
		t.Errorf("got %d attributes, want 0 (no messages)", len(kv))
	}
}
