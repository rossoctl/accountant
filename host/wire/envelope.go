package wire

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/rossoctl/accountant"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The envelope is the part of a request no context operation describes: the tools array, the system
// section, and the cache marks. A host changes it in several places -- it rewrites or drops tool
// declarations, relabels a mark to the one-hour tier, injects a declaration of its own -- and some
// of those changes report no operation. The engine's sum check then fails on the tools or system
// section, and the request books no saving.
//
// EnvelopeOps reports each change from the two bodies instead: the client body and the body that
// went upstream. A reporter that diffs the bodies cannot miss a rewrite that forgot to report
// itself, which is why it is one function here and not a report at each change site.
//
// A cachePoint (Bedrock) key on a tool or system entry is relabelled and booked like cache_control.
// A standalone cachePoint entry is no position, so toolsOps and systemOps never see its relabel;
// standaloneCachePointOps reports that one separately (accountant#216).
//
// The forms are the shared cases' (accountant test/cases):
//   - a declaration the forwarded body added is a rewrite at its forwarded index, SizeBefore 0;
//   - declarations it removed are one rewrite with a span for each, at the client indexes,
//     SizeAfter 0;
//   - a declaration both bodies carry with different bytes is a rewrite in place;
//   - a system block whose bytes changed in place (a ttl label, a moved mark) is a rewrite in place.
//
// Every ChangeID is derived from what changed, never from the turn, so the same change gets the
// same ChangeID on every request and the engine's "a reported operation replaces the active one
// with its ChangeID" keeps it applied once.

// Owner, when it returns ok=true for name, names the operator component of an ADDED tools
// declaration whose name is name -- a declaration a host's own injector added, which the default
// attribution (OpToolSchema for a rewrite, OpToolFilter for a removal) does not cover. A host with
// injectors like this gives their names and components here, so this package does not import the
// injector packages. A nil Owner means no host injector: every added declaration then gets the
// default attribution.
type Owner func(name string) (component string, ok bool)

// naming carries the host-specific strings EnvelopeOps cannot invent, so the helpers below need no
// extra arguments: the operator prefix the host books on every operator, the host's ChangeID
// namespace for the envelope ops, and the host's Owner for an added declaration.
type naming struct {
	operatorPrefix string
	changeNS       string
	owner          Owner
}

// EnvelopeOps lists the operations that explain the difference between the client body and the
// forwarded body, in the tools array, the system section, and the top-level cache_control TTL. It
// returns nil when either body has no conversation (no messages array). On the Responses wire the
// system section is instructions and the messages section is input.
//
// operatorPrefix is the host's own prefix on every booked operator: this package cannot name a host
// (accountant#150), so the host passes the prefix it books on its other operators, and EnvelopeOps
// puts it on each operator here too, so the engine groups the two alike. A metrics sink cuts it off
// again for the component label.
//
// changeNS is the host's ChangeID namespace for the envelope ops. It does not reach the one-hour
// relabel (OpHeadTTL): the engine keys that by its own prefix "headttl:" (design §4.4), the same on
// every host, so that op keeps the bare "headttl:" ChangeID whatever the namespace is.
//
// owner names the operator of a declaration a host injector added; see Owner.
func EnvelopeOps(client, forwarded []byte, operatorPrefix, changeNS string, owner Owner) []accountant.Operation {
	secCl, secFw := scan(client), scan(forwarded)
	if !secCl.messages.IsArray() || !secFw.messages.IsArray() {
		return nil
	}
	n := naming{operatorPrefix: operatorPrefix, changeNS: changeNS, owner: owner}
	ops := n.toolsOps(keptEntries(secCl.tools), keptEntries(secFw.tools))
	ops = append(ops, n.systemOps(systemBlocks(secCl), systemBlocks(secFw))...)
	ops = append(ops, n.standaloneCachePointOps(secCl, secFw)...)
	return append(ops, n.rootTTLOps(secCl, secFw, client, forwarded)...)
}

// ownerOf names the operator component of a tools change. An injector adds a declaration under a
// name only it uses, which the Owner callback names; every other tools change is the envelope
// rewrite a host attributes to OpToolSchema (a rewrite in place) or OpToolFilter (a removal).
func (n naming) ownerOf(name string, added, removed bool) string {
	if added && n.owner != nil {
		if component, ok := n.owner(name); ok {
			return component
		}
	}
	if removed {
		return OpToolFilter
	}
	return OpToolSchema
}

// rootTTLOps reports the relabel of the TOP-LEVEL cache_control to the one-hour tier (automatic
// caching). The root mark sits in no section, so no section diff finds it: the relabel changes it
// and nothing else reports it, and the engine would book neither the 1h premium nor the rescue.
//
// The change moves no section bytes, so the operation is anchored on the LAST element of the LAST
// section that has one, checked in order messages, system, tools: the position the automatic-
// caching breakpoint itself maps to, with the same size before and after, which keeps the sum check
// whole. A context operator reports positions in its own output (design §4.3); the envelope ops run
// last in a host's pipeline, so this operator's own output is the FORWARDED body, and the anchor
// must come from secFw, not secCl. Anchoring on the client body instead would misplace a carried
// relabel across any request that also carries a message splice before it: the engine maps a
// reported position through the splices before it (design §4.3, checked §4.5 rule 2), and a client
// position the splice already moved no longer names the item this op meant (accountant#228 review
// round 2).
//
// The ChangeID is NOT keyed on that anchor: the last message changes every turn, which would churn
// the ChangeID. It is keyed on the FIRST element of the FIRST section that has one instead, order
// system, tools, messages, so the ChangeID stays stable across turns while the anchor itself moves
// (accountant#223). The ChangeID is a string, not a position a splice ever remaps, so it may still
// read the client body: the client's first element and the forwarded body's agree whenever nothing
// upstream of this position has changed it, which is the common case this id is meant to catch.
func (n naming) rootTTLOps(secCl, secFw sections, client, forwarded []byte) []accountant.Operation {
	if !headTTLRelabelled(string(client), string(forwarded)) {
		return nil
	}
	fwTools := keptEntries(secFw.tools)
	fwSys := systemBlocks(secFw)
	fwMsgs := secFw.messages.Array()

	var at accountant.Position
	var anchor string
	switch {
	case len(fwMsgs) > 0:
		at, anchor = accountant.Position{Section: accountant.SectionMessages, Index: len(fwMsgs) - 1}, fwMsgs[len(fwMsgs)-1].Raw
	case len(fwSys) > 0:
		at, anchor = accountant.Position{Section: accountant.SectionSystem, Index: len(fwSys) - 1}, fwSys[len(fwSys)-1]
	case len(fwTools) > 0:
		at, anchor = accountant.Position{Section: accountant.SectionTools, Index: len(fwTools) - 1}, fwTools[len(fwTools)-1].Raw
	default:
		return nil
	}

	clTools := keptEntries(secCl.tools)
	clSys := systemBlocks(secCl)
	clMsgs := secCl.messages.Array()
	var id string
	switch {
	case len(clSys) > 0:
		id = clSys[0]
	case len(clTools) > 0:
		id = clTools[0].Raw
	case len(clMsgs) > 0:
		id = clMsgs[0].Raw
	default:
		// The client body has nothing in any section (degenerate, since the host already checked the
		// forwarded body has the anchor above): fall back to the anchor itself, so this still gets a
		// stable id instead of indexing an empty slice.
		id = anchor
	}

	op := n.relabelOp(OpHeadTTL, at, len(anchor), len(anchor), anchor, "1h", ContentChangeID("headttl:root:", json.RawMessage(id)))
	return []accountant.Operation{op}
}

// toolsOps matches declarations by toolDeclName, the name the inventory and the removal use: the
// function name on any wire, else a connector's server, else its type. An unnamed declaration is
// matched by its position among the unnamed ones. A name that repeats is matched by its occurrence:
// the second "x" of the client body is the second "x" of the forwarded body, so an append or an
// in-place rewrite keeps matching the bytes. A removal among repeated names cannot be placed (the
// declarations are indistinguishable, so which one went is unknown), and the reporter returns nil:
// the sum check then sends the event to the no-saving fallback, as for any change it cannot explain.
func (n naming) toolsOps(cl, fw []gjson.Result) []accountant.Operation {
	repeated := false
	key := func(arr []gjson.Result) ([]string, map[string]int) {
		keys, at := make([]string, len(arr)), map[string]int{}
		seen := map[string]int{}
		for i, d := range arr {
			base := toolDeclName(d)
			if base == "" {
				base = "\x00" // unnamed declarations share one counter
			}
			// The first occurrence keeps the bare name, so the owner check and the ChangeID hash see
			// the name as before; a repeat gets its occurrence number.
			k := base
			if m := seen[base]; m > 0 {
				k = base + "\x00" + strconv.Itoa(m)
			}
			seen[base]++
			repeated = repeated || seen[base] > 1
			keys[i] = k
			at[k] = i
		}
		return keys, at
	}
	ck, cat := key(cl)
	fk, fat := key(fw)
	var ops []accountant.Operation
	var removed []accountant.Span
	removedBytes, removedNames := 0, []string(nil)
	for i, k := range ck {
		if _, ok := fat[k]; ok {
			continue
		}
		b := len(cl[i].Raw)
		removed = append(removed, accountant.Span{Section: accountant.SectionTools, From: i, To: i,
			SizeBefore: accountant.Size{Bytes: b}, SizeAfter: accountant.Size{Bytes: 0}})
		removedBytes += b
		removedNames = append(removedNames, k)
	}
	if len(removed) > 0 && repeated {
		return nil
	}
	if len(removed) > 0 {
		op := n.op(OpToolFilter, accountant.Position{Section: accountant.SectionTools, Index: removed[0].From},
			removedBytes, 0, TextChangeID("decl-removed:", strings.Join(removedNames, "\x00")+"\x00"))
		if len(removed) > 1 {
			op.Spans = removed
		}
		ops = append(ops, op)
	}
	for i, k := range fk {
		j, inClient := cat[k]
		switch {
		case !inClient:
			ops = append(ops, n.op(n.ownerOf(k, true, false),
				accountant.Position{Section: accountant.SectionTools, Index: i}, 0, len(fw[i].Raw), TextChangeID("decl-added:", k)))
		case cl[j].Raw != fw[i].Raw:
			at := accountant.Position{Section: accountant.SectionTools, Index: j}
			// A host rewrites the declaration first and relabels its mark to 1h last, so the rewrite
			// ends at the forwarded bytes without the ttl. Reported as one operation, the relabel would
			// carry no "headttl:" ChangeID and the engine would not book its premium.
			if mid, ok := withoutHeadTTL(cl[j].Raw, fw[i].Raw); ok {
				if mid != cl[j].Raw {
					ops = append(ops, fingerprinted(n.op(n.ownerOf(k, false, false), at, len(cl[j].Raw), len(mid),
						TextChangeID("decl-rewritten:", k)), cl[j].Raw, mid, false))
				}
				ops = append(ops, n.relabelOp(OpHeadTTL, at, len(mid), len(fw[i].Raw), mid, "1h", TextChangeID("headttl:", k)))
				continue
			}
			ops = append(ops, fingerprinted(n.op(n.ownerOf(k, false, false), at, len(cl[j].Raw), len(fw[i].Raw),
				TextChangeID("decl-rewritten:", k)), cl[j].Raw, fw[i].Raw, false))
		}
	}
	return ops
}

// systemOps explains the system section. The forwarded body has the client's blocks, any block
// possibly relabelled in place (headttl) or rewritten. Nothing in a host changes the system block
// count, so a count change is one this reporter cannot explain: the sum check says so.
func (n naming) systemOps(cl, fw []string) []accountant.Operation {
	if len(fw) != len(cl) {
		return nil
	}
	var ops []accountant.Operation
	for i := range cl {
		pos := accountant.Position{Section: accountant.SectionSystem, Index: i}
		switch {
		case cl[i] == fw[i]:
		case relabelKey(cl[i], fw[i]) != "":
			// The engine finds the head by the prefix "headttl:" (design §4.4); the block index goes
			// right after it, so two blocks with the same text keep two ChangeIDs. The system block
			// count never changes (see the func comment), so the index is stable across requests.
			ops = append(ops, n.relabelOp(OpHeadTTL, pos, len(cl[i]), len(fw[i]), cl[i], "1h", TextChangeID("headttl:"+strconv.Itoa(i)+":", textOf(cl[i]))))
		default:
			// An in-place edit that is no relabel: a declaration filter taking a listing out of the
			// system section (the Responses wire keeps that listing there). The block index keeps two
			// blocks with the same text apart, as for the relabel case above.
			ops = append(ops, fingerprinted(n.op(OpToolFilter, pos, len(cl[i]), len(fw[i]), TextChangeID("system-rewritten:"+strconv.Itoa(i)+":", textOf(cl[i]))), cl[i], fw[i], false))
		}
	}
	return ops
}

// standaloneCachePointOps reports the relabel of a standalone cachePoint entry (Bedrock) in tools or
// system to the one-hour tier. Such an entry is a mark, not content (isStandaloneCachePoint): it is
// no position, so keptEntries drops it from both bodies before toolsOps and systemOps ever compare
// them, and the relabel is otherwise invisible.
//
// The op is anchored on the position the entry's breakpoint itself maps to: the last kept position
// before it, the same rule breakpointsOf uses. A mark with nothing before it (the first entry of
// its section) protects nothing and reports no op, the same limit breakpointsOf has. The anchor's
// size before and after is equal (the anchor itself does not change), which keeps the sum check
// whole; the ChangeID still starts with "headttl:" (design §4.4) and is keyed on the anchor's
// position and content (without its own marks, as every content-derived ChangeID is) and on the
// occurrence of this mark among the marks that share the anchor, so it survives a reorder after the
// anchor and two marks at one anchor still get two ChangeIDs (breakpointsOf itself merges them into
// one breakpoint, but the engine's unique-change check needs one id per reported operation).
//
// Scope: only a section whose entry count (standalone marks included) is the same on both bodies is
// read, and only while every index of the section agrees on which side is a standalone mark, so an
// insertion, a removal or a mark swapped for content elsewhere in the section does not misalign one
// entry against the wrong one; such a request falls back to the pre-existing limit.
func (n naming) standaloneCachePointOps(secCl, secFw sections) []accountant.Operation {
	var ops []accountant.Operation
	read := func(s accountant.Section, cl, fw gjson.Result) {
		if !cl.IsArray() || !fw.IsArray() {
			return
		}
		clArr, fwArr := cl.Array(), fw.Array()
		if len(clArr) != len(fwArr) {
			return
		}
		var lastKept string
		haveLast, k, occurrence := false, 0, 0
		for i := range clArr {
			c, f := clArr[i], fwArr[i]
			cStandalone, fStandalone := isStandaloneCachePoint(c), isStandaloneCachePoint(f)
			if cStandalone != fStandalone {
				return // a mark swapped for content, or the reverse: the shape this reporter trusts is gone
			}
			if cStandalone {
				if haveLast && relabelKey(c.Raw, f.Raw) == "cachePoint" {
					ops = append(ops, n.relabelOp(OpHeadTTL, accountant.Position{Section: s, Index: k - 1},
						len(lastKept), len(lastKept), lastKept, "1h",
						ContentChangeID("headttl:cachepoint:"+string(s)+":"+strconv.Itoa(k-1)+":"+strconv.Itoa(occurrence)+":", json.RawMessage(lastKept))))
				}
				occurrence++
				continue
			}
			lastKept, haveLast, occurrence = c.Raw, true, 0
			k++
		}
	}
	read(accountant.SectionTools, secCl.tools, secFw.tools)
	read(accountant.SectionSystem, secCl.system, secFw.system)
	return ops
}

// keptEntries is the elements of a tools or system array that Parse keeps as positions: it skips a
// standalone cachePoint entry (isStandaloneCachePoint), which is a mark and not content.
func keptEntries(arr gjson.Result) []gjson.Result {
	var out []gjson.Result
	arr.ForEach(func(_, v gjson.Result) bool {
		if !isStandaloneCachePoint(v) {
			out = append(out, v)
		}
		return true
	})
	return out
}

// systemBlocks is the system section as accountant.NewBody hashes it: a string system prompt is one
// block, and a standalone cachePoint entry of an array is no block (Parse drops it). On the Responses wire instructions stand in for system, as scan already folds them.
func systemBlocks(sec sections) []string {
	s := sec.system
	switch {
	case s.IsArray():
		var out []string
		for _, v := range keptEntries(s) {
			out = append(out, v.Raw)
		}
		return out
	case s.Exists():
		return []string{s.Raw}
	}
	return nil
}

// toolDeclName is the name a tools[] element goes by, on any wire: a function name (a top-level
// "name" on Anthropic and Responses, nested under "function" on Chat Completions), else a
// connector's "mcp_server_name" or "server_label", else its "type" (a provider tool such as
// web_search). It is the one string the inventory shows, the removal matches, and the ChangeID
// keys on. The two name places never both hold a name on one wire, so the reader needs no wire
// argument.
func toolDeclName(t gjson.Result) string {
	if nm := t.Get("name").String(); nm != "" {
		return nm
	}
	if nm := t.Get("function.name").String(); nm != "" {
		return nm
	}
	if nm := t.Get("mcp_server_name").String(); nm != "" {
		return nm
	}
	if nm := t.Get("server_label").String(); nm != "" {
		return nm
	}
	return t.Get("type").String()
}

// withHeadTTL is client with its cache mark relabelled to 1h, when forwarded carries a 1h mark and
// the client's did not: the bytes a 1h relabel leaves a block before anything else rewrites it. It
// is client itself when there is no relabel to explain.
//
// It relies on a host only ever relabelling a mark the client already sent. If a host learns to ADD
// a mark where the client had none, headTTLRelabelled is false for it, the relabel is absorbed into
// the split or the rewrite, and the engine never books the 1h premium. Change both together.
func withHeadTTL(client, forwarded string) string {
	if relabelKey(client, forwarded) == "" {
		return client
	}
	key := relabelKey(client, forwarded)
	out, err := sjson.Set(client, key+".ttl", "1h")
	if err != nil {
		return client
	}
	return out
}

// withoutHeadTTL splits a tools declaration's change at the relabel: mid is the forwarded
// declaration without the 1h label, the bytes the declaration's own rewrite produced. ok is false
// when the forwarded declaration carries no relabel. When relabelling the client's declaration
// gives the forwarded one exactly, mid is the client's, and the change is the relabel alone.
func withoutHeadTTL(client, forwarded string) (mid string, ok bool) {
	key := relabelKey(client, forwarded)
	if key == "" {
		return "", false
	}
	if withHeadTTL(client, forwarded) == forwarded {
		return client, true
	}
	mid, err := sjson.Delete(forwarded, key+".ttl")
	if err != nil {
		return "", false
	}
	return mid, true
}

// relabelKey names the key of an element's own mark that a host relabelled to 1h: "cache_control",
// or Bedrock's "cachePoint" in its key form (a key on the tool or system entry itself). It is ""
// when the element has no relabel. The client's mark must be an object that did not ask for 1h,
// and the forwarded one must ask for 1h at the same key.
//
// It also names a STANDALONE cachePoint entry's own relabel ({"cachePoint":{...}} alone in tools or
// system): client and forwarded are then the entry itself, not its enclosing position.
// standaloneCachePointOps calls it that way, since such an entry is no position (accountant#216).
func relabelKey(client, forwarded string) string {
	if headTTLRelabelled(client, forwarded) {
		return "cache_control"
	}
	cp := gjson.Get(client, "cachePoint")
	if cp.IsObject() && cp.Get("ttl").String() != "1h" && gjson.Get(forwarded, "cachePoint.ttl").String() == "1h" {
		return "cachePoint"
	}
	return ""
}

// headTTLRelabelled is true when the forwarded cache_control asks for 1h and the client's did not.
// It is the check for the top-level mark (rootTTLOps); an element also goes through relabelKey.
func headTTLRelabelled(client, forwarded string) bool {
	cc := gjson.Get(client, "cache_control")
	return cc.IsObject() && cc.Get("ttl").String() != "1h" && gjson.Get(forwarded, "cache_control.ttl").String() == "1h"
}

// textOf is the text of a block: the block itself when it is a plain string, else its "text" field.
func textOf(raw string) string {
	r := gjson.Parse(raw)
	if r.Type == gjson.String {
		return r.String()
	}
	return r.Get("text").String()
}

// op is one rewrite whose ChangeID is the host's namespace, the component, and the key:
// <changeNS><component>:<key>.
func (n naming) op(component string, at accountant.Position, before, after int, key string) accountant.Operation {
	return n.opID(component, at, before, after, n.changeNS+component+":"+key)
}

// opID is one rewrite with a ready ChangeID, for the one-hour relabel whose ChangeID is keyed by its
// own "headttl:" prefix, not the host namespace.
func (n naming) opID(component string, at accountant.Position, before, after int, changeID string) accountant.Operation {
	return accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   n.operatorPrefix + component,
		At:         at,
		SizeBefore: accountant.Size{Bytes: before},
		SizeAfter:  accountant.Size{Bytes: after},
		ChangeID:   changeID,
	}
}

// relabelOp is one cache-mark relabel: a change of the mark only, never of the item's own content.
// raw is the item's own bytes, mark included, as read off the wire.
//
// The engine compares BeforeHash and AfterHash against PosHash.Item, which Parse always gives it
// WITHOUT the item's cache marks (design Q12). relabelOp strips them the same way before it
// hashes, with itemHash, so the two sides agree.
//
// The engine's hash-based end rule (markByHash) searches the MESSAGES section only (it is built
// for a splice, which only ever touches messages); a relabel anchored in tools or system has no
// hash it can ever find there. Fingerprinting one anyway would make the engine call the item gone
// the next time a splice with hash lists runs, and end a relabel that is still forwarded. So only
// a relabel anchored AT a message gets BeforeHash/AfterHash/SetsTTL; every other anchor keeps the
// plain op this package reported before accountant#223, and the size rules alone decide it.
//
// This restriction is markByHash's alone: it does not reach fingerprinted below, which the engine's
// fingerprintApplies searches for section-generically (internal/engine/compute.go), because a real
// content rewrite gives BeforeHash and AfterHash that differ -- the engine's other, section-generic
// fingerprint rule -- while a relabel gives equal hashes, which only markByHash's messages-only
// search ever resolves.
func (n naming) relabelOp(component string, at accountant.Position, before, after int, raw, ttl, changeID string) accountant.Operation {
	op := n.opID(component, at, before, after, changeID)
	if at.Section != accountant.SectionMessages {
		return op
	}
	h := itemHash(raw, true)
	op.BeforeHash, op.AfterHash = h, h
	op.SetsTTL = ttl
	return op
}

// fingerprinted sets op's BeforeHash and AfterHash from before and after, an item's own bytes
// before and after an in-place content rewrite (never a relabel, which keeps equal hashes and
// goes through relabelOp instead). isMessage is the hashed item's own kind, as withoutCacheMarks
// needs it: false for a tools declaration or a system block, true for a message. Every call in
// this file today passes false (only toolsOps and systemOps call it); the parameter stays for
// symmetry with itemHash's other caller, relabelOp, which passes true, and so a message-level
// in-place rewrite reporter added later needs no change here.
//
// Unlike relabelOp's SectionMessages gate (see its comment), this applies in every section: a
// content rewrite gives hashes that differ, which the engine's fingerprintApplies resolves by
// searching the rewrite's own section, not messages only.
func fingerprinted(op accountant.Operation, before, after string, isMessage bool) accountant.Operation {
	op.BeforeHash, op.AfterHash = itemHash(before, isMessage), itemHash(after, isMessage)
	return op
}

// itemHash is the fingerprint hash of one item's own bytes (design Q12), with its own cache marks
// stripped first, with withoutCacheMarks, so a relabel on top of unchanged content does not move
// it.
func itemHash(raw string, isMessage bool) uint64 {
	return accountant.ItemHash(withoutCacheMarks([]byte(raw), gjson.Parse(raw), isMessage))
}
