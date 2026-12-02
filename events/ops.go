package events

import (
	"encoding/json"
	"strings"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// This file encodes the §6.9 group of docs/events/events.md: acct.ops, one map per accountant.PricedOp,
// and the call map of a spend operation. The helpers opsInList and opsEnumOr are shared by every file of
// this group (§6.9, §6.9.1, §6.9.2, §6.9.3); their names carry the ops prefix so they do not collide with
// a sibling group's own helper.

// opsInList reports whether v is one of list.
func opsInList(v string, list []string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// opsEnumOr returns v when v is in list, else "other" (E1, docs/events/events.md §7). It serves both an
// enum value and an allowlisted name, because both fall back to "other" the same way.
func opsEnumOr(v string, list []string) string {
	if opsInList(v, list) {
		return v
	}
	return "other"
}

// opsOptionalEnum resolves an optional enum field. It returns ("", false) when v is empty (absent, E4),
// else the allowlisted value or "other" (E1).
func opsOptionalEnum(v string, list []string) (string, bool) {
	if v == "" {
		return "", false
	}
	return opsEnumOr(v, list), true
}

// Fixed enum value lists of this group (docs/events/events.md §6.9, §6.9.1-§6.9.3). A fixed list is in the
// spec text, not in Names, so it is not host-configurable.
var (
	opsKindValues    = []string{string(accountant.KindRewrite), string(accountant.KindSpend), string(accountant.KindSetting)}
	opsPurposeValues = []string{"summary", "sweep_question", "extract", "other"}
	opsSectionValues = []string{string(accountant.SectionTools), string(accountant.SectionSystem), string(accountant.SectionMessages)}
)

// activeOpPrefix marks an active operation applied again: its OpID starts with "active:"
// (docs/events/events.md §6.9 reapplied).
const activeOpPrefix = "active:"

// OpsHostFacts holds the host-sourced (H) fields of §6.9 acct.ops. A later integration pass adds it to the
// one HostFacts struct (docs/events/events.md §8); this group defines it on its own so the groups build in
// parallel.
type OpsHostFacts struct {
	// MarkerBytes maps an operation's ID (accountant.Operation.ID, the same id acct.ops matches on) to the
	// bytes of the marker the operation left in the body (acct.ops[].marker_bytes). Absent keys stay absent.
	MarkerBytes map[string]int
	// Calls holds the H fields of acct.ops[].call, keyed by the operation's ID (docs/events/events.md §6.9).
	Calls map[string]CallFacts
}

// CallFacts holds the host-sourced (H) fields of acct.ops[].call for one spend operation
// (docs/events/events.md §6.9). The accountant gives the A fields (model, route.host_hash, tokens,
// detached) from accountant.PricedOp.Call; the host gives these.
type CallFacts struct {
	Component       string   // the component that made the call; allowlisted vs Names.Components, else "other"
	Purpose         string   // summary | sweep_question | extract | other (fixed list)
	Cold            *bool    // the cache was cold when the call was made
	Escalated       *bool    // the call went to a larger model after a first attempt
	CandidateTokens *int     // tokens the call could remove
	Accepted        *bool    // the answer was used
	Rejection       string   // why the answer was not used; Names.Enums["acct.ops.call.rejection"], else "other"
	LatencyMs       *int     // call latency
	Cost            *float64 // what the call cost, in cost.currency
}

// encodeOps encodes the §6.9 acct.ops list. ops are Result.Ops, inputs are Request.Ops (matched by id for
// sizes and positions), and hf is the host's §6.9 facts. The list is a JSON-encoded string attribute
// (acct.ops), because OTel's attribute package has no list-of-maps kind, and the collector extracts the
// nested keys one level later with JSONExtract (docs/events/events.md §7 E3). Returns nil when ops is empty.
func (e *Emitter) encodeOps(ops []accountant.PricedOp, inputs []accountant.Operation, hf OpsHostFacts) []attribute.KeyValue {
	if len(ops) == 0 {
		return nil
	}
	index := indexOperations(inputs)
	list := make([]map[string]any, 0, len(ops))
	for _, op := range ops {
		list = append(list, e.opMap(op, index, hf))
	}
	return []attribute.KeyValue{opsJSONAttr("acct.ops", list)}
}

// indexOperations maps an operation ID to its input accountant.Operation. An empty or repeated ID maps to
// nil, so acct.ops matches nothing for it and its size and position fields stay absent
// (docs/events/events.md §6.9, §8).
func indexOperations(inputs []accountant.Operation) map[string]*accountant.Operation {
	index := make(map[string]*accountant.Operation, len(inputs))
	seen := make(map[string]bool, len(inputs))
	for i := range inputs {
		id := inputs[i].ID
		if id == "" {
			continue
		}
		if seen[id] {
			index[id] = nil // repeated id matches nothing
			continue
		}
		seen[id] = true
		index[id] = &inputs[i]
	}
	return index
}

// opMap builds one acct.ops entry for one PricedOp.
func (e *Emitter) opMap(op accountant.PricedOp, index map[string]*accountant.Operation, hf OpsHostFacts) map[string]any {
	reapplied := strings.HasPrefix(op.OpID, activeOpPrefix)
	m := map[string]any{
		"kind":      opsEnumOr(string(op.Kind), opsKindValues),
		"operator":  opsEnumOr(op.Operator, e.names.Operators),
		"reapplied": reapplied,
		"dry_run":   op.DryRun,
		"estimated": op.Estimated,
	}
	if op.ChangeID != "" {
		m["change"] = e.hasher.idHash("change", op.ChangeID)
	}
	if saved := opsTierMap(op.Saved); len(saved) > 0 {
		m["saved"] = saved
	}
	if caused := opsTierMap(op.Caused); len(caused) > 0 {
		m["caused"] = caused
	}
	if mb, ok := hf.MarkerBytes[op.OpID]; ok {
		m["marker_bytes"] = mb
	}
	// size_before, size_after and at come from the matching input Operation. They are absent when
	// reapplied: a re-applied operation has no input in this request (docs/events/events.md §6.9).
	if !reapplied {
		if in := index[op.OpID]; in != nil {
			if sb := sizeMap(in.SizeBefore); sb != nil {
				m["size_before"] = sb
			}
			if sa := sizeMap(in.SizeAfter); sa != nil {
				m["size_after"] = sa
			}
			m["at"] = positionMap(in.At)
		}
	}
	if op.Kind == accountant.KindSpend {
		m["call"] = e.callMap(op.Call, hf.Calls[op.OpID])
	}
	return m
}

// callMap builds the acct.ops[].call map of a spend operation (docs/events/events.md §6.9). mc is the
// accountant's A fields (nil when the spend carried no model call); cf is the host's H fields.
func (e *Emitter) callMap(mc *accountant.ModelCall, cf CallFacts) map[string]any {
	m := map[string]any{}
	if mc != nil {
		if mc.Model != "" {
			m["model"] = mc.Model
		}
		if mc.Host != "" {
			m["route"] = map[string]any{"host_hash": e.hasher.idHash("host", mc.Host)}
		}
		if tokens := opsUsageTierMap(mc.Usage); len(tokens) > 0 {
			m["tokens"] = tokens
		}
		m["detached"] = mc.Detached
	}
	// H fields.
	m["component"] = opsEnumOr(cf.Component, e.names.Components)
	m["purpose"] = opsEnumOr(cf.Purpose, opsPurposeValues)
	if cf.Cold != nil {
		m["cold"] = *cf.Cold
	}
	if cf.Escalated != nil {
		m["escalated"] = *cf.Escalated
	}
	if cf.CandidateTokens != nil {
		m["candidate_tokens"] = *cf.CandidateTokens
	}
	if cf.Accepted != nil {
		m["accepted"] = *cf.Accepted
	}
	if v, ok := opsOptionalEnum(cf.Rejection, e.names.Enums["acct.ops.call.rejection"]); ok {
		m["rejection"] = v
	}
	if cf.LatencyMs != nil {
		m["latency_ms"] = *cf.LatencyMs
	}
	if cf.Cost != nil {
		m["cost"] = *cf.Cost
	}
	return m
}

// tierMap encodes an accountant.TierTokens as a nested object. A zero tier is left out (E4: absent is
// unknown). The keys are the schema's tier names; the §6.7 token group uses the same names, to reconcile
// in the integration pass.
func opsTierMap(t accountant.TierTokens) map[string]any {
	m := map[string]any{}
	if t.Input != 0 {
		m["input"] = t.Input
	}
	if t.CacheWrite5m != 0 {
		m["cache_write_5m"] = t.CacheWrite5m
	}
	if t.CacheWrite1h != 0 {
		m["cache_write_1h"] = t.CacheWrite1h
	}
	if t.CacheRead != 0 {
		m["cache_read"] = t.CacheRead
	}
	return m
}

// usageTierMap encodes a call's accountant.CallUsage as a tier map plus output (docs/events/events.md
// §6.9 call.tokens). The five-minute write is CacheWrite minus its one-hour part, the same split the
// accountant books. A zero tier is left out (E4).
func opsUsageTierMap(u accountant.CallUsage) map[string]any {
	m := map[string]any{}
	if u.Input != 0 {
		m["input"] = u.Input
	}
	if cw5 := u.CacheWrite - u.CacheWrite1h; cw5 != 0 {
		m["cache_write_5m"] = cw5
	}
	if u.CacheWrite1h != 0 {
		m["cache_write_1h"] = u.CacheWrite1h
	}
	if u.CacheRead != 0 {
		m["cache_read"] = u.CacheRead
	}
	if u.Output != 0 {
		m["output"] = u.Output
	}
	return m
}

// sizeMap encodes an accountant.Size as {bytes, tokens?, media_bytes} (docs/events/events.md §6.9). tokens
// and media_bytes are left out when zero (E4). Returns nil when the size has no bytes, tokens or media: an
// empty size carries nothing.
func sizeMap(s accountant.Size) map[string]any {
	if s.Bytes == 0 && s.Tokens == 0 && s.MediaBytes == 0 {
		return nil
	}
	m := map[string]any{"bytes": s.Bytes}
	if s.Tokens != 0 {
		m["tokens"] = s.Tokens
	}
	if s.MediaBytes != 0 {
		m["media_bytes"] = s.MediaBytes
	}
	return m
}

// positionMap encodes an accountant.Position as {section, index} (docs/events/events.md §6.9 at). The
// section is one of the fixed section names, else "other".
func positionMap(p accountant.Position) map[string]any {
	return map[string]any{
		"section": opsEnumOr(string(p.Section), opsSectionValues),
		"index":   p.Index,
	}
}

// jsonAttr marshals v and returns it as a string attribute under key. A value the collector cannot
// materialize is dropped one level later (docs/events/events.md §7 E3). jsonAttr returns an empty-string
// attribute on a marshal error, which the collector also drops.
func opsJSONAttr(key string, v any) attribute.KeyValue {
	b, err := json.Marshal(v)
	if err != nil {
		return attribute.String(key, "")
	}
	return attribute.String(key, string(b))
}
