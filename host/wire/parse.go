// Package wire reads a provider's inference request body into the shape github.com/rossoctl/accountant
// hashes: tools, then system, then messages, one []byte per position, in the provider's cache
// order. Every host built on accountant parsed a provider's request body this way on its own
// before this package existed (accountant#150); this is their shared logic, with these rules:
// a body with no messages array is read as a Responses body, by its input array or string,
// when it has one; a top-level cache_control (Anthropic's automatic caching) counts as a mark and
// gives a breakpoint; only cache_control keys in cache-metadata locations leave the hash, so a
// tool parameter named cache_control stays in it; a mark nested inside a tool_result's own
// content is still found and still a mark, at any depth up to maxContentDepth; a null
// cache_control is not a mark; and an escaped cache_control key ("cache_control") is still
// caught, because gjson decodes it the same as the literal key.
//
// Bedrock Converse marks a breakpoint with a cachePoint object ({"cachePoint":{"type":"default",
// "ttl":"1h"}}) where Anthropic writes cache_control. It is a mark only as an object, with the same
// TTL rule (1h, else 5m). It sits on a tool or system entry (a standalone entry, or a key on a
// content entry) or on a content block of any entry; a message itself holds cache_control only. A
// cachePoint leaves the hash like cache_control and is counted by AllMarksAsk1h. A standalone entry
// of tools or system is not a position: it leaves the body, and its mark protects the last position
// before it (nothing, when none comes before). A content block that is only a cachePoint leaves the
// message's hashed content. The size keeps the bytes of a mark on a position that stays.
//
// Format and FormatOf stay with each host: Parse does not need Format to pick which top-level
// fields it reads (it detects the body's own shape), and a host's own endpoint-to-dialect mapping
// is a host concept, not a generic one (accountant#157).
package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/rossoctl/accountant"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// clamp32 saturates n at math.MaxInt32, the same way the engine's own NewBody sizes a position,
// so a position over 2 GiB does not wrap negative (review of accountant#158: the wire size
// overwrite below used to skip this guard, unlike every other path into PosHash.Bytes).
func clamp32(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n)
}

// errNotJSON is wrapped into the error Parse returns for a body that is not valid JSON.
var errNotJSON = errors.New("wire: body is not valid JSON")

// sections are the top-level values scan reads, found in one pass over the body. instructions and
// input are the Responses wire's system and messages; responsesSections folds them in only when
// the body has no messages array.
type sections struct {
	tools, system, messages gjson.Result
	instructions, input     gjson.Result
	// auto is the body's top-level cache_control: Anthropic's automatic caching, which puts one
	// breakpoint on the last cacheable block of the request.
	auto gjson.Result
}

// Parse splits raw into the sections accountant.NewBody wants, and lists its cache breakpoints.
// It returns an error only when raw is not valid JSON; a body that parses but has no messages (or
// input) array gives an empty accountant.Body.
//
// The size of each position keeps the cache_control bytes; only the hash leaves them out
// (accountant#21): the provider's own cache key ignores the marks, and a client moves its marks
// every turn, so a hash that included them would never find a common prefix with the previous
// request.
//
// Parse detects the body's own shape (does it have a messages array, or an input array/string
// instead), not the endpoint it arrived on: a body whose shape does not match the dialect its
// path would suggest is still read by its actual shape, which is what the provider itself will
// read.
func Parse(raw []byte) (accountant.Body, []accountant.Breakpoint, error) {
	return ParseCounted(raw, nil)
}

// ParseCounted is Parse with the token count of each thinking block the host saw a model make
// (accountant design D16): count is looked up by each thinking signature's accountant.OpaqueKey,
// so a block the client sends back is priced at its own count, not a fixed one. A nil count gives
// every block the fixed price, which is exactly what Parse does. The hashes, sizes and breakpoints
// do not depend on count.
func ParseCounted(raw []byte, count accountant.OpaqueCount) (accountant.Body, []accountant.Breakpoint, error) {
	if !json.Valid(raw) {
		return accountant.Body{}, nil, fmt.Errorf("%w", errNotJSON)
	}
	sec := scan(raw)
	if !sec.messages.IsArray() {
		return accountant.NewBody(nil, nil, nil), nil, nil
	}
	var tools, system, msgs [][]byte
	var sizes []int // the wire size of each position, in hash order
	add := func(dst *[][]byte, v gjson.Result, isMsg bool) {
		*dst = append(*dst, withoutCacheMarks(raw, v, isMsg))
		sizes = append(sizes, len(v.Raw))
	}
	// A standalone cachePoint entry of tools or system is a mark, not content: it is not a position
	// (see isStandaloneCachePoint).
	addKept := func(dst *[][]byte, v gjson.Result) bool {
		if !isStandaloneCachePoint(v) {
			add(dst, v, false)
		}
		return true
	}
	sec.tools.ForEach(func(_, v gjson.Result) bool { return addKept(&tools, v) })
	if sec.system.IsArray() {
		sec.system.ForEach(func(_, v gjson.Result) bool { return addKept(&system, v) })
	} else if sec.system.Exists() {
		add(&system, sec.system, false)
	}
	sec.messages.ForEach(func(_, v gjson.Result) bool { add(&msgs, v, true); return true })

	built := accountant.NewBodyCounted(tools, system, msgs, count)
	for i := range built.Pos {
		built.Pos[i].Bytes = clamp32(sizes[i])
	}
	// Built again from Start and Pos only: this drops the unexported cumulative-bytes table
	// NewBody built from the mark-free input, so every byte count the library reads afterward is
	// the wire size, consistent with the operation sizes a context operator reports.
	body := accountant.Body{Start: built.Start, Pos: built.Pos}
	return body, breakpointsOf(sec), nil
}

// scan reads the six top-level fields a body may carry, in one pass, then folds the Responses
// pair (instructions, input) into (system, messages) where that applies. Like gjson.Get, the
// first key of a name wins. scan stops early only when tools, system, cache_control and a
// messages ARRAY are all seen: a body like that has nothing left for responsesSections to
// change, since it only acts when messages is not an array. A messages value that is not an
// array (null, say) does not stop the scan, so an input after it is still read.
func scan(raw []byte) sections {
	var sec sections
	root := gjson.ParseBytes(raw)
	if !root.IsObject() {
		return sec
	}
	var seen [6]bool
	root.ForEach(func(k, v gjson.Result) bool {
		var i int
		var dst *gjson.Result
		switch k.String() {
		case "tools":
			i, dst = 0, &sec.tools
		case "system":
			i, dst = 1, &sec.system
		case "messages":
			i, dst = 2, &sec.messages
		case "instructions":
			i, dst = 3, &sec.instructions
		case "input":
			i, dst = 4, &sec.input
		case "cache_control":
			i, dst = 5, &sec.auto
		default:
			return true
		}
		if !seen[i] {
			seen[i], *dst = true, v
		}
		return !(seen[0] && seen[1] && seen[2] && seen[5] && sec.messages.IsArray())
	})
	return sec.responsesSections()
}

// responsesSections reads a Responses body: with no messages array and an input (an array of
// items, or one string), instructions is the system section and input the messages section. A
// string input is one position, wrapped as a one-element array so it hashes like any other
// message. system is preferred over instructions when a body states both (a hybrid gateway that
// speaks both dialects at once): only an absent system falls back to instructions.
func (sec sections) responsesSections() sections {
	if sec.messages.IsArray() || !(sec.input.IsArray() || sec.input.Type == gjson.String) {
		return sec
	}
	if !sec.system.Exists() {
		sec.system = sec.instructions
	}
	sec.messages = sec.input
	if sec.input.Type == gjson.String {
		sec.messages = gjson.Parse("[" + sec.input.Raw + "]")
	}
	return sec
}

// AllMarksAsk1h reports whether raw has at least one cache_control mark and every one of them
// asks for the 1h tier. It counts raw marks, not merged positions: a position with two marks (a
// 5m one and a 1h one) counts as two marks here, unlike breakpointsOf's one merged Breakpoint per
// position. That is why this exists apart from the Breakpoint slice Parse returns: it must see a
// lone 5m mark even when it shares a position with a 1h one and the merged Breakpoint says "1h".
//
// A mark is what eachMark finds: a cache_control object on a tool, system block or message, or on
// a content block at any depth (a block inside a tool_result's content). It is also what
// eachCachePoint finds: a Bedrock cachePoint object on a tool or system entry, or on a direct
// content block of any entry (never on a message itself), with the same 1h rule. This agrees with
// breakpointsOf and with the marks WithoutCacheMarks strips from the hash. A null cache_control or
// cachePoint is not a mark.
//
// The top-level cache_control (automatic caching) is one more mark: a body whose only mark is a
// top-level 1h one asks for 1h, and a top-level 5m mark next to 1h block marks makes this false.
//
// Anthropic-only in the common case, but not always: some gateways send cache_control on Chat
// Completions content blocks for a Claude model behind them. A Chat or Responses body shaped that
// way still raises marks here, even when a host's own provider classification gives it OpenAI
// cache facts regardless. No Format parameter is needed to gate this function; it only reads
// cache_control or cachePoint, whichever wire format carries it.
func AllMarksAsk1h(raw []byte) bool {
	if !json.Valid(raw) {
		return false
	}
	total, extended := 0, 0
	count := func(cc gjson.Result) {
		total++
		if cc.Get("ttl").String() == "1h" {
			extended++
		}
	}
	// scan folds a Responses body's instructions/input into system/messages (review of
	// accountant#158: reading the raw top-level tools/system/messages keys directly, as this used
	// to, misses every mark of a Responses body, whose content sits in input instead -- the exact
	// shape Parse already reads marks from, through breakpointsOf).
	sec := scan(raw)
	if sec.auto.IsObject() {
		count(sec.auto)
	}
	for i, arr := range []gjson.Result{sec.tools, sec.system, sec.messages} {
		if arr.IsArray() {
			isMsg := i == 2
			arr.ForEach(func(_, el gjson.Result) bool {
				eachMark(el, count)
				eachCachePoint(el, isMsg, count)
				return true
			})
		}
	}
	return total > 0 && total == extended
}

// maxContentDepth bounds how many levels of nested "content" arrays eachMark and FindCacheMark
// descend into. On the wire, content nests at most two levels below a position (message ->
// tool_result -> text/image block); this leaves slack above that for a provider variant without
// inventing an unbounded one. Without this bound, a body whose content nests far deeper than the
// wire ever does (a crafted tool_result wrapped in tool_result wrapped in ...) costs O(depth ×
// size) in each of these functions, because gjson's ForEach rescans the remaining bytes of a
// value to find each child's boundary, at every level of the walk. A limit this small still
// finds every mark the wire actually produces.
const maxContentDepth = 8

// mayMarkCacheControl is a cheap, conservative check for whether raw could hold a cache_control
// or a cachePoint key (the walks in eachMark, eachCachePoint, isStandaloneCachePoint and
// FindCacheMark all gate on it; the \u case covers an escaped spelling of either). It skips the
// ForEach walk entirely for a value that plainly cannot contain one. It cannot rule a value out from the literal text alone,
// because gjson decodes JSON escapes when it reads a key (so "cache_control" is still the
// key "cache_control" to ForEach). Only a \u escape can hide it, though: every other JSON escape
// (\", \\, \/, \b, \f, \n, \r, \t) decodes to a character that cache_control does not contain, so
// it cannot be part of that key however it is split across them, and raw is valid JSON by the
// time this is called (Parse's json.Valid, AllMarksAsk1h's own check), which rules out any other
// escape sequence. A value with neither the literal text nor a \u escape cannot name
// cache_control no matter how it is decoded. This matters because real message text routinely
// holds \n or \" with no mark at all; treating every backslash as suspect would send almost all
// of it down the slow path.
func mayMarkCacheControl(raw string) bool {
	return strings.Contains(raw, "cache_control") || strings.Contains(raw, "cachePoint") || strings.Contains(raw, `\u`)
}

// eachMark calls fn once for each cache_control mark under v (cachePoint marks are eachCachePoint's): a cache_control object on v
// itself, or on a block of a content array at any depth of content nesting (a text block inside
// a tool_result block's own content), down to maxContentDepth. It walks the same keys
// FindCacheMark walks, so every mark here also leaves the hash -- but not the reverse: a
// cache_control key in a cache-metadata location leaves the hash whatever its value, but is a
// mark here only when that value is an object. A null (a cache-metadata location, not an object)
// still leaves the hash, but is not a mark here or a breakpoint: the Anthropic schema allows
// "cache_control": null, and a null asks for nothing. A tool parameter named cache_control is a
// different case: it is not in a cache-metadata location at all, so it stays in the hash.
// When v has a key twice, only the first one counts, as gjson's Get reads it.
func eachMark(v gjson.Result, fn func(cc gjson.Result)) {
	eachMarkDepth(v, fn, 0)
}

func eachMarkDepth(v gjson.Result, fn func(cc gjson.Result), depth int) {
	if depth > maxContentDepth || !v.IsObject() || !mayMarkCacheControl(v.Raw) {
		return
	}
	var gotCC, gotContent bool
	v.ForEach(func(k, c gjson.Result) bool {
		switch k.String() {
		case "cache_control":
			if !gotCC {
				gotCC = true
				if c.IsObject() {
					fn(c)
				}
			}
		case "content":
			if !gotContent {
				gotContent = true
				if c.IsArray() {
					c.ForEach(func(_, blk gjson.Result) bool { eachMarkDepth(blk, fn, depth+1); return true })
				}
			}
		}
		return !(gotCC && gotContent)
	})
}

// WithoutCacheMarks is one position's JSON without its cache_control marks: its own, the ones on
// its content blocks, and ones nested deeper (a mark inside a tool_result block's own content
// array). It also removes Bedrock cachePoint marks, but only where eachCachePoint counts one: a
// cachePoint key on the position itself (not for a message, which Parse passes as such), a
// cachePoint key on a direct content block, and a content block that is only a cachePoint, which
// is deleted whole. A cachePoint key elsewhere is data and stays. This exported form treats the
// position as a tool or system entry. A key named cache_control anywhere else is data, not a mark, and stays (see
// FindCacheMark). A position with none is returned as it is, byte for byte, so the common case
// costs no allocation. The fast path's check is mayMarkCacheControl, not a plain literal-text
// search: a block holding "cache_control":{"ttl":"1h"} has no literal "cache_control"
// substring, but gjson decodes the escape when it reads the key, so eachMark still reports it as
// a mark. Leaving a block like that in the hash would make adding or moving that metadata look
// like a prefix change.
func WithoutCacheMarks(body []byte, v gjson.Result) []byte {
	return withoutCacheMarks(body, v, false)
}

// withoutCacheMarks is WithoutCacheMarks for a position of a known kind: isMessage says the
// position is a message, which holds cache_control only, so a cachePoint key on it is data.
func withoutCacheMarks(body []byte, v gjson.Result, isMessage bool) []byte {
	raw := v.Raw
	zeroCopy := func() []byte {
		if i := v.Index; i > 0 && i+len(raw) <= len(body) && string(body[i:i+len(raw)]) == raw {
			return body[i : i+len(raw) : i+len(raw)]
		}
		return []byte(raw)
	}
	if !mayMarkCacheControl(raw) {
		return zeroCopy()
	}
	out := raw
	for n := 0; n < 64; n++ { // a position has at most a few marks on the wire
		path := findCacheMarkDepth(gjson.Parse(out), "", 0, isMessage)
		if path == "" {
			break
		}
		next, err := sjson.Delete(out, path)
		if err != nil {
			break
		}
		out = next
	}
	if out == raw {
		// mayMarkCacheControl's \u case: a position with an escape but no actual mark. No
		// deletion ran, so out is still the untouched input; return it the same zero-copy way as
		// the fast path above, instead of a needless copy.
		return zeroCopy()
	}
	return []byte(out)
}

// FindCacheMark returns the gjson path of the first cache-control mark under v (a cachePoint
// counts where WithoutCacheMarks says it does), or "" when there is none. A mark is a cache_control key on v itself or on a block of a content array, at any
// depth of content nesting (a tool_result block's own content), down to maxContentDepth. It
// descends only through "content" arrays, so a cache_control key anywhere else stays in the
// hash: a tool's input_schema.properties.cache_control parameter, or a tool_use block's input
// value, is part of what the provider caches, and a change to it must change the hash.
func FindCacheMark(v gjson.Result, prefix string) string {
	return findCacheMarkDepth(v, prefix, 0, false)
}

func findCacheMarkDepth(v gjson.Result, prefix string, depth int, isMessage bool) string {
	if depth > maxContentDepth || !v.IsObject() || !mayMarkCacheControl(v.Raw) {
		return ""
	}
	join := func(k string) string {
		if prefix == "" {
			return k
		}
		return prefix + "." + k
	}
	if depth == 1 && isStandaloneCachePoint(v) {
		return prefix // a content block that is only a cachePoint: the block leaves the hash
	}
	var found string
	v.ForEach(func(k, c gjson.Result) bool {
		switch k.String() {
		case "cache_control":
			found = join("cache_control")
		case "cachePoint":
			// Only where eachCachePoint counts one: on a tool or system entry itself, or on a
			// direct content block of any entry. Elsewhere the key is data and stays.
			if c.IsObject() && ((depth == 0 && !isMessage) || depth == 1) {
				found = join("cachePoint")
			}
		case "content":
			if !c.IsArray() {
				return true
			}
			i := 0
			c.ForEach(func(_, blk gjson.Result) bool {
				found = findCacheMarkDepth(blk, join("content."+strconv.Itoa(i)), depth+1, isMessage)
				i++
				return found == ""
			})
		}
		return found == ""
	})
	return found
}

// breakpointsOf lists the cache_control and Bedrock cachePoint marks of sec, one per position, in the same space as
// Parse's Body. A mark on the position itself and a mark on one of its content blocks can both
// name one position; it is listed once, with the longer TTL (1h over 5m), because the provider
// keeps the entry for the longest TTL asked for at it. ttl defaults to "5m". A mark on a block
// nested deeper (inside a tool_result's content) names its enclosing position too; see eachMark.
// A null cache_control is not a mark.
//
// A top-level cache_control (automatic caching) adds one breakpoint at the body's last position,
// which holds the request's last cacheable block. When an explicit mark already names that
// position it is not listed twice. The provider walks back past a last block it cannot cache;
// this does not, because a position here is a whole message, not one block of it.
func breakpointsOf(sec sections) []accountant.Breakpoint {
	if !sec.messages.IsArray() {
		return nil
	}
	var out []accountant.Breakpoint
	at := map[accountant.Position]int{}
	add := func(p accountant.Position, ttl string) {
		if i, ok := at[p]; ok {
			if ttl == "1h" {
				out[i].TTL = "1h"
			}
			return
		}
		at[p] = len(out)
		out = append(out, accountant.Breakpoint{Pos: p, TTL: ttl})
	}
	ttl := func(cc gjson.Result) string {
		if cc.Get("ttl").String() == "1h" {
			return "1h"
		}
		return "5m"
	}
	scanSection := func(s accountant.Section, arr gjson.Result) {
		k := 0 // the index of the next kept position: a standalone cachePoint entry is not one
		arr.ForEach(func(_, el gjson.Result) bool {
			if s != accountant.SectionMessages && isStandaloneCachePoint(el) {
				// The mark closes the prefix before it: it protects the last kept position. A
				// mark with nothing before it protects nothing.
				if k > 0 {
					eachCachePoint(el, false, func(cp gjson.Result) {
						add(accountant.Position{Section: s, Index: k - 1}, ttl(cp))
					})
				}
				return true
			}
			eachMark(el, func(cc gjson.Result) {
				add(accountant.Position{Section: s, Index: k}, ttl(cc))
			})
			eachCachePoint(el, s == accountant.SectionMessages, func(cp gjson.Result) {
				add(accountant.Position{Section: s, Index: k}, ttl(cp))
			})
			k++
			return true
		})
	}
	scanSection(accountant.SectionTools, sec.tools)
	if sec.system.IsArray() {
		scanSection(accountant.SectionSystem, sec.system)
	}
	scanSection(accountant.SectionMessages, sec.messages)
	if sec.auto.IsObject() {
		if p, ok := lastPosition(sec); ok {
			add(p, ttl(sec.auto))
		}
	}
	return out
}

// cachePointOf returns the Bedrock Converse cachePoint object of el ({"cachePoint":{"type":
// "default","ttl":"1h"}}), or a missing result when el has none or its value is not an object.
// Like cache_control it is a mark only as an object; "1h" is the only ttl that is not 5m.
func cachePointOf(el gjson.Result) gjson.Result {
	if !el.IsObject() || !mayMarkCacheControl(el.Raw) {
		return gjson.Result{}
	}
	if cp := el.Get("cachePoint"); cp.IsObject() {
		return cp
	}
	return gjson.Result{}
}

// isStandaloneCachePoint reports whether el is an entry of tools or system, or a content block,
// that holds nothing but a cachePoint object: {"cachePoint":{"type":"default"}}. Such an entry is a
// mark, not content, so it is not a position and it leaves the hash. It is only a mark when its
// value is an object, as for cache_control.
func isStandaloneCachePoint(el gjson.Result) bool {
	if !el.IsObject() || !cachePointOf(el).Exists() {
		return false
	}
	only := true
	el.ForEach(func(k, _ gjson.Result) bool {
		only = k.String() == "cachePoint"
		return only
	})
	return only
}

// eachCachePoint calls fn once for each Bedrock cachePoint mark that belongs to el: the cachePoint
// object on el itself (not on a message, which holds cache_control only), and the one on each
// direct block of el's content array. It is the one walk breakpointsOf and AllMarksAsk1h share.
func eachCachePoint(el gjson.Result, isMessage bool, fn func(cp gjson.Result)) {
	if !el.IsObject() || !mayMarkCacheControl(el.Raw) {
		return
	}
	if !isMessage {
		if cp := cachePointOf(el); cp.Exists() {
			fn(cp)
		}
	}
	if content := el.Get("content"); content.IsArray() {
		content.ForEach(func(_, blk gjson.Result) bool {
			if cp := cachePointOf(blk); cp.Exists() {
				fn(cp)
			}
			return true
		})
	}
}

// lastPosition is the last position of the body Parse builds from sec: the last message, else
// the last system position, else the last tool. ok is false when the body has no positions.
func lastPosition(sec sections) (accountant.Position, bool) {
	count := func(v gjson.Result) int {
		n := 0
		if v.IsArray() {
			v.ForEach(func(_, el gjson.Result) bool {
				if !isStandaloneCachePoint(el) {
					n++
				}
				return true
			})
		}
		return n
	}
	if n := len(sec.messages.Array()); sec.messages.IsArray() && n > 0 {
		return accountant.Position{Section: accountant.SectionMessages, Index: n - 1}, true
	}
	n := count(sec.system)
	if !sec.system.IsArray() && sec.system.Exists() {
		n = 1
	}
	if n > 0 {
		return accountant.Position{Section: accountant.SectionSystem, Index: n - 1}, true
	}
	if n := count(sec.tools); n > 0 {
		return accountant.Position{Section: accountant.SectionTools, Index: n - 1}, true
	}
	return accountant.Position{}, false
}
