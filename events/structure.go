package events

import (
	"encoding/json"
	"strconv"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// This file encodes the §6.5 request body structure (docs/events/events.md). Two copies: "body.in" is
// the client body, "body.out" is the forwarded body. The caller passes the prefix and the matching
// accountant.Body / breakpoints; it omits "body.out" when the request did not go upstream.
//
// The §6.5 fields split by source:
//   - A (computable from accountant.Body / Breakpoint alone): per-section count/bytes/media_bytes/
//     max_bytes, and the breakpoint list. encodeBodyCounts and encodeBreakpoints read the Body directly,
//     with no host facts.
//   - A->M: prefix_at_breakpoints, the id_hash of the cumulative prefix hash at each breakpoint.
//   - M: common_prefix, the longest prefix shared with the thread's previous forwarded body.
//   - H (host supplies): per-section tokens, tokens_basis, and the whole message-shape breakdown
//     (msg.*, blk.*, tool_result.*, opaque_bytes). accountant hashes bytes only; it has no API that
//     parses message JSON into block types, so the host counts the shape. StructureFacts carries them.

// bodySections is the fixed section order of an accountant.Body: tools, then system, then messages
// (docs/events/events.md §6.5). The index into Body.Start matches the index here.
var bodySections = [3]accountant.Section{accountant.SectionTools, accountant.SectionSystem, accountant.SectionMessages}

// tokensBases is the allowlist of <copy>.tokens_basis values (docs/events/events.md §6.5). A value
// outside it becomes "other" (E1).
var tokensBases = []string{"provider", "estimate", "other"}

// StructureFacts carries the H-sourced §6.5 pieces of one body copy: the per-section token counts, the
// tokens_basis, and the message-shape breakdown. accountant counts none of these, because it hashes
// bytes and never parses message JSON into block types. A host fills what it counted; an absent value
// is not emitted (E4).
type StructureFacts struct {
	// ToolsTokens, SystemTokens, MessagesTokens are <copy>.S.tokens (H, optional). Nil is absent.
	ToolsTokens, SystemTokens, MessagesTokens *int
	// TokensBasis is <copy>.tokens_basis (H, optional enum): provider | estimate | other. "" is absent.
	TokensBasis string
	// Shape is the message-shape breakdown (<copy>.msg.*, .blk.*, .tool_result.*, .opaque_bytes).
	Shape MessageShape
}

// MessageShape is the H-sourced message-shape breakdown of one body copy (docs/events/events.md §6.5,
// counts only). Parsed says the host counted the shape: when false the encoder emits nothing (E4: absent
// is unknown); when true every count is a real number, so a 0 is a real zero.
type MessageShape struct {
	// Parsed is true when the host counted the message shape. It gates every field below.
	Parsed bool

	UserMessages      int // <copy>.msg.user
	AssistantMessages int // <copy>.msg.assistant

	TextBlocks       int // <copy>.blk.text
	ToolUseBlocks    int // <copy>.blk.tool_use
	ToolResultBlocks int // <copy>.blk.tool_result
	ThinkingBlocks   int // <copy>.blk.thinking

	ImageBase64 int // <copy>.blk.image.base64
	ImageURL    int // <copy>.blk.image.url
	ImageFile   int // <copy>.blk.image.file

	DocumentBase64 int // <copy>.blk.document.base64
	DocumentURL    int // <copy>.blk.document.url
	DocumentFile   int // <copy>.blk.document.file
	DocumentText   int // <copy>.blk.document.text

	ToolResultBytes    int // <copy>.tool_result.bytes
	ToolResultMaxBytes int // <copy>.tool_result.max_bytes

	OpaqueBytes int // <copy>.opaque_bytes
}

// CommonPrefix is <copy>.common_prefix (docs/events/events.md §6.5): the end of the longest prefix that
// this forwarded body shares with the thread's previous forwarded body. Section and Index are the
// position of the last shared entry; Bytes is the cumulative bytes of the shared prefix.
type CommonPrefix struct {
	Section accountant.Section
	Index   int
	Bytes   int
}

// encodeBodyCounts encodes the A-sourced §6.5 count/bytes/media_bytes/max_bytes of each section of b,
// under prefix ("body.in" or "body.out"). It reads the accountant.Body directly, with no host facts:
// count is the span of the section in Body.Start, bytes and media_bytes sum PosHash.Bytes and .Media,
// and max_bytes is the largest position (docs/events/events.md §6.5, example lines 308-315 and 335-358).
func encodeBodyCounts(prefix string, b accountant.Body) []attribute.KeyValue {
	kv := make([]attribute.KeyValue, 0, len(bodySections)*4)
	for i, section := range bodySections {
		start, end := sectionBounds(b, i)
		count := end - start
		var sumBytes, sumMedia, maxBytes int
		for j := start; j < end; j++ {
			p := b.Pos[j]
			sumBytes += int(p.Bytes)
			sumMedia += int(p.Media)
			if int(p.Bytes) > maxBytes {
				maxBytes = int(p.Bytes)
			}
		}
		base := prefix + "." + string(section)
		kv = append(kv,
			attribute.Int(base+".count", count),
			attribute.Int(base+".bytes", sumBytes),
			attribute.Int(base+".media_bytes", sumMedia),
			attribute.Int(base+".max_bytes", maxBytes),
		)
	}
	return kv
}

// sectionBounds gives the [start, end) index range of section i (0=tools, 1=system, 2=messages) in b,
// clamped to the bounds of b.Pos. The next section's Body.Start is the end, or len(Body.Pos) for the
// last section (docs/events/events.md §6.5).
func sectionBounds(b accountant.Body, i int) (int, int) {
	start := b.Start[i]
	end := len(b.Pos)
	if i+1 < len(b.Start) {
		end = b.Start[i+1]
	}
	if start < 0 {
		start = 0
	}
	if end > len(b.Pos) {
		end = len(b.Pos)
	}
	if end < start {
		end = start
	}
	return start, end
}

// encodeStructureFacts encodes the H-sourced §6.5 pieces of f under prefix: the per-section tokens, the
// tokens_basis, and the message shape. It emits only what the host gave (E4).
func encodeStructureFacts(prefix string, f StructureFacts) []attribute.KeyValue {
	var kv []attribute.KeyValue
	if f.ToolsTokens != nil {
		kv = append(kv, attribute.Int(prefix+".tools.tokens", *f.ToolsTokens))
	}
	if f.SystemTokens != nil {
		kv = append(kv, attribute.Int(prefix+".system.tokens", *f.SystemTokens))
	}
	if f.MessagesTokens != nil {
		kv = append(kv, attribute.Int(prefix+".messages.tokens", *f.MessagesTokens))
	}
	if f.TokensBasis != "" {
		kv = append(kv, attribute.String(prefix+".tokens_basis", enumOrOther(f.TokensBasis, tokensBases...)))
	}
	return append(kv, encodeMessageShape(prefix, f.Shape)...)
}

// encodeMessageShape encodes the message-shape counts of s under prefix. When s.Parsed is false it emits
// nothing (E4). When true it emits every count, because a 0 is then a real zero
// (docs/events/events.md §6.5, example lines 335-358).
func encodeMessageShape(prefix string, s MessageShape) []attribute.KeyValue {
	if !s.Parsed {
		return nil
	}
	return []attribute.KeyValue{
		attribute.Int(prefix+".msg.user", s.UserMessages),
		attribute.Int(prefix+".msg.assistant", s.AssistantMessages),
		attribute.Int(prefix+".blk.text", s.TextBlocks),
		attribute.Int(prefix+".blk.tool_use", s.ToolUseBlocks),
		attribute.Int(prefix+".blk.tool_result", s.ToolResultBlocks),
		attribute.Int(prefix+".blk.thinking", s.ThinkingBlocks),
		attribute.Int(prefix+".blk.image.base64", s.ImageBase64),
		attribute.Int(prefix+".blk.image.url", s.ImageURL),
		attribute.Int(prefix+".blk.image.file", s.ImageFile),
		attribute.Int(prefix+".blk.document.base64", s.DocumentBase64),
		attribute.Int(prefix+".blk.document.url", s.DocumentURL),
		attribute.Int(prefix+".blk.document.file", s.DocumentFile),
		attribute.Int(prefix+".blk.document.text", s.DocumentText),
		attribute.Int(prefix+".tool_result.bytes", s.ToolResultBytes),
		attribute.Int(prefix+".tool_result.max_bytes", s.ToolResultMaxBytes),
		attribute.Int(prefix+".opaque_bytes", s.OpaqueBytes),
	}
}

// encodeBreakpoints encodes <copy>.breakpoints under prefix: the A-sourced list of {section, index, ttl}
// of each Breakpoint (docs/events/events.md §6.5). It is one JSON-string attribute (see jsonStringAttr).
// An empty list emits nothing; storage keeps an absent list as empty (§9.1).
func encodeBreakpoints(prefix string, bps []accountant.Breakpoint) []attribute.KeyValue {
	if len(bps) == 0 {
		return nil
	}
	list := make([]map[string]any, 0, len(bps))
	for _, bp := range bps {
		list = append(list, map[string]any{
			"section": string(bp.Pos.Section),
			"index":   bp.Pos.Index,
			"ttl":     bp.TTL,
		})
	}
	if a, ok := jsonStringAttr(prefix+".breakpoints", list); ok {
		return []attribute.KeyValue{a}
	}
	return nil
}

// encodePrefixAtBreakpoints encodes <copy>.prefix_at_breakpoints under prefix: for each breakpoint,
// id_hash("prefix", PosHash.Hash) at that breakpoint's position, as a list of hashes (A->M,
// docs/events/events.md §6.5). PosHash.Hash is a uint64, so it is formatted base-16 before hashing. Equal
// values mean an equal prefix across requests and users. It skips a breakpoint whose position is out of
// its own section's range (bodyPosIndex). An empty result emits nothing.
func (e *Emitter) encodePrefixAtBreakpoints(prefix string, b accountant.Body, bps []accountant.Breakpoint) []attribute.KeyValue {
	if len(bps) == 0 {
		return nil
	}
	hashes := make([]string, 0, len(bps))
	for _, bp := range bps {
		idx, ok := bodyPosIndex(b, bp.Pos)
		if !ok {
			continue
		}
		hashes = append(hashes, e.hasher.idHash("prefix", strconv.FormatUint(b.Pos[idx].Hash, 16)))
	}
	if len(hashes) == 0 {
		return nil
	}
	if a, ok := jsonStringAttr(prefix+".prefix_at_breakpoints", hashes); ok {
		return []attribute.KeyValue{a}
	}
	return nil
}

// encodePrefixAtMessages encodes <copy>.prefix_at_messages under prefix: for every position of b's
// messages section, {hash, bytes} where hash is id_hash("prefix", PosHash.Hash) at that position (the
// same hashing as encodePrefixAtBreakpoints) and bytes is the cumulative byte count of the whole body
// -- tools, system and messages, in that order -- from position 0 up to and including that position
// (docs/events/events.md §6.5, prefix_at_messages). Unlike encodePrefixAtBreakpoints this is message
// granularity, not only at breakpoints, so a reader can find where two requests stop matching anywhere
// in the messages section. It sums over the whole of b.Pos and only appends an entry once the running
// index reaches the messages section, so bytes always counts the full prefix, not only the messages
// seen so far. An empty messages section emits nothing.
func (e *Emitter) encodePrefixAtMessages(prefix string, b accountant.Body) []attribute.KeyValue {
	start, end := sectionBounds(b, 2) // 2 = messages (bodySections)
	if start >= end {
		return nil
	}
	list := make([]map[string]any, 0, end-start)
	cumBytes := 0
	for i := 0; i < len(b.Pos); i++ {
		cumBytes += int(b.Pos[i].Bytes)
		if i < start {
			continue
		}
		if i >= end {
			break
		}
		list = append(list, map[string]any{
			"hash":  e.hasher.idHash("prefix", strconv.FormatUint(b.Pos[i].Hash, 16)),
			"bytes": cumBytes,
		})
	}
	if len(list) == 0 {
		return nil
	}
	if a, ok := jsonStringAttr(prefix+".prefix_at_messages", list); ok {
		return []attribute.KeyValue{a}
	}
	return nil
}

// encodeCommonPrefix encodes <copy>.common_prefix under prefix as one attribute per member (section,
// index, bytes), matching the per-member Nullable columns of storage (docs/events/events.md §6.5, §9.1).
// A nil cp emits nothing: common_prefix is absent on the first request of a thread.
func encodeCommonPrefix(prefix string, cp *CommonPrefix) []attribute.KeyValue {
	if cp == nil {
		return nil
	}
	return []attribute.KeyValue{
		attribute.String(prefix+".common_prefix.section", string(cp.Section)),
		attribute.Int(prefix+".common_prefix.index", cp.Index),
		attribute.Int(prefix+".common_prefix.bytes", cp.Bytes),
	}
}

// commonPrefix finds the longest prefix fwd shares with prev, the previous forwarded accountant.Body of
// the same thread (nil on the first request of a thread, or after a restart). It compares PosHash.Hash
// at each index up to the shorter of the two; nil when no index matches (docs/events/events.md §6.5,
// common_prefix).
//
// The cumulative hash of a position covers its whole prefix, so an equal hash at index i implies every
// earlier index is equal too: the shared prefix is contiguous from index 0. Bytes sums the shared
// positions' PosHash.Bytes. The function is stateless: it reads prev only through this parameter, and
// the per-thread-state worker passes the stored previous body.
func commonPrefix(prev *accountant.Body, fwd accountant.Body) *CommonPrefix {
	if prev == nil {
		return nil
	}
	n := len(prev.Pos)
	if len(fwd.Pos) < n {
		n = len(fwd.Pos)
	}
	k := 0
	bytes := 0
	for i := 0; i < n; i++ {
		if prev.Pos[i].Hash != fwd.Pos[i].Hash {
			break
		}
		k++
		bytes += int(fwd.Pos[i].Bytes)
	}
	if k == 0 {
		return nil
	}
	pos := bodyIndexToPosition(fwd, k-1)
	return &CommonPrefix{Section: pos.Section, Index: pos.Index, Bytes: bytes}
}

// bodyPosIndex maps a Position to its index in b.Pos, using b.Start for the section offset. ok is
// false when the section is unknown, or the index falls outside that section's own bounds (not just
// outside b.Pos as a whole): a breakpoint at {tools, n} past the end of the tools section must not
// read a position that actually belongs to system or messages, which follow it in the same flat
// b.Pos array.
func bodyPosIndex(b accountant.Body, pos accountant.Position) (int, bool) {
	s := sectionOrdinal(pos.Section)
	if s < 0 || pos.Index < 0 {
		return 0, false
	}
	start, end := sectionBounds(b, s)
	idx := start + pos.Index // pos.Index >= 0 (checked above), so idx is never below start
	if idx >= end {
		return 0, false
	}
	return idx, true
}

// bodyIndexToPosition maps an index in b.Pos back to a {section, index} Position, using b.Start to find
// the section it falls in.
func bodyIndexToPosition(b accountant.Body, m int) accountant.Position {
	sec := 0
	for i := range b.Start {
		if b.Start[i] <= m {
			sec = i
		}
	}
	return accountant.Position{Section: bodySections[sec], Index: m - b.Start[sec]}
}

// sectionOrdinal maps a Section to its index in bodySections (0=tools, 1=system, 2=messages), or -1 for
// an unknown value.
func sectionOrdinal(s accountant.Section) int {
	switch s {
	case accountant.SectionTools:
		return 0
	case accountant.SectionSystem:
		return 1
	case accountant.SectionMessages:
		return 2
	}
	return -1
}

// jsonStringAttr encodes v as one string-valued OTel attribute, marshaled with encoding/json. The OTel
// attribute package has no list-of-maps or map value type, and the central collector receives nested
// groups (tools.decl, the tool-key maps, the breakpoint lists) as JSON text (docs/events/events.md §9.1:
// "nested groups arrive as JSON text"), where the materialized views extract the known keys with
// JSONExtract (E3). So every list- or map-valued field of §6.5, §6.5.1 and §6.5.2 goes through this one
// helper. encoding/json sorts map keys, so the output is deterministic. ok is false only on a marshal
// error, which cannot happen for the value shapes used here.
func jsonStringAttr(key string, v any) (attribute.KeyValue, bool) {
	data, err := json.Marshal(v)
	if err != nil {
		return attribute.KeyValue{}, false
	}
	return attribute.String(key, string(data)), true
}
