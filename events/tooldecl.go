package events

import "go.opentelemetry.io/otel/attribute"

// This file encodes §6.5.2 Tool declarations (docs/events/events.md). tools.decl is one list: one map per
// declaration in the client body, in order, then one map per declaration the host added. The forwarded
// body has no list of its own; each entry's state says what happened to it upstream, so one list shows
// both bodies.

// declKinds is the allowlist of tools.decl[].kind values (docs/events/events.md §6.5.2). A value outside
// it becomes "other" (E1).
var declKinds = []string{"builtin", "mcp", "custom", "other"}

// declStates is the allowlist of tools.decl[].state values (docs/events/events.md §6.5.2). The spec's
// table lists no "other", but E1 (§7) turns any enum outside its list into "other", so a state the host
// did not set encodes as "other" rather than leaking an unlisted value.
var declStates = []string{"sent", "deferred", "removed", "added"}

// ToolDecl is one entry of tools.decl (docs/events/events.md §6.5.2). The host fills it; the module
// hashes the id and checks the name against the built-in allowlist.
type ToolDecl struct {
	// Name is the real tool name. It is used to compute id, and, only when it is in Names.BuiltinTools,
	// emitted as tools.decl[].name. For every other tool the name field is absent (not "other"): an MCP
	// or custom name is chosen by a user or a server and never leaves in clear (anti-goal 1).
	Name string
	// SchemaJSON is the canonical JSON of the declaration's input schema, supplied by the host (the module
	// does not parse JSON). It is used only to compute id and is never emitted.
	SchemaJSON string
	// Kind is tools.decl[].kind (enum, declKinds).
	Kind string
	// Bytes is tools.decl[].bytes: the size of the declaration.
	Bytes int
	// Tokens is tools.decl[].tokens (optional): measured tokens of the declaration. Nil is absent.
	Tokens *int
	// State is tools.decl[].state (enum, declStates): sent | deferred | removed | added.
	State string
	// Search is tools.decl[].search: the declaration is a tool-search tool.
	Search bool
}

// encodeToolDecls encodes §6.5.2 into two attributes: tools.decl_known (bool) and, when decls is
// non-empty, tools.decl (one JSON-string attribute, a list of maps; see jsonStringAttr). An empty decls
// with declKnown true means "no tools", which tools.decl_known alone carries (§6.5.2, §9.1), so no empty
// tools.decl is emitted.
//
// Each map holds one key per present field: id (H->M, id_hash("tool", name + "\x00" + canonical JSON of
// the input schema)), name (only when allowlisted), kind, bytes, state, search, and tokens when the host
// gave it. The id uses the real name even when the name itself is not emitted, so the same declaration
// keeps one id across requests and users.
func (e *Emitter) encodeToolDecls(decls []ToolDecl, declKnown bool) []attribute.KeyValue {
	kv := []attribute.KeyValue{attribute.Bool("tools.decl_known", declKnown)}
	if len(decls) == 0 {
		return kv
	}
	list := make([]map[string]any, 0, len(decls))
	for _, d := range decls {
		m := map[string]any{
			"id":     e.hasher.idHash("tool", d.Name+"\x00"+d.SchemaJSON),
			"kind":   enumOrOther(d.Kind, declKinds...),
			"bytes":  d.Bytes,
			"state":  enumOrOther(d.State, declStates...),
			"search": d.Search,
		}
		if e.allowedToolName(d.Name) {
			m["name"] = d.Name
		}
		if d.Tokens != nil {
			m["tokens"] = *d.Tokens
		}
		list = append(list, m)
	}
	if a, ok := jsonStringAttr("tools.decl", list); ok {
		kv = append(kv, a)
	}
	return kv
}

// allowedToolName reports whether name is in the host's built-in tool allowlist (Names.BuiltinTools,
// docs/events/events.md §6.5.2). Only an allowlisted name is emitted in clear.
func (e *Emitter) allowedToolName(name string) bool {
	for _, n := range e.names.BuiltinTools {
		if n == name {
			return true
		}
	}
	return false
}
