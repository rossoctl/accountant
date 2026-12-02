package events

import (
	"encoding/json"
	"testing"

	"go.opentelemetry.io/otel/attribute"
)

// unmarshalString decodes a JSON-string attribute value into v.
func unmarshalString(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// unmarshalAttr decodes a JSON-string attribute into v.
func unmarshalAttr(t *testing.T, kv attribute.KeyValue, v any) error {
	t.Helper()
	return json.Unmarshal([]byte(kv.Value.AsString()), v)
}

// toolDeclList encodes decls with an emitter whose allowlist is Bash and Read, and returns the parsed
// tools.decl list and the whole attribute map.
func toolDeclList(t *testing.T, decls []ToolDecl, declKnown bool) ([]map[string]any, map[string]attribute.Value) {
	t.Helper()
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(Names{BuiltinTools: []string{"Bash", "Read"}}))
	kv := e.encodeToolDecls(decls, declKnown)
	m := attrsMap(kv)
	var list []map[string]any
	if a, ok := m["tools.decl"]; ok {
		if err := unmarshalString(a.AsString(), &list); err != nil {
			t.Fatalf("unmarshal tools.decl: %v", err)
		}
	}
	return list, m
}

// TestEncodeToolDeclsStates covers the four §6.5.2 states and checks each entry's state in order.
func TestEncodeToolDeclsStates(t *testing.T) {
	decls := []ToolDecl{
		{Name: "Read", Kind: "builtin", Bytes: 100, State: "sent"},
		{Name: "big-tool", Kind: "custom", Bytes: 200, State: "deferred"},
		{Name: "noisy-tool", Kind: "custom", Bytes: 300, State: "removed"},
		{Name: "host-search", Kind: "builtin", Bytes: 50, State: "added", Search: true},
	}
	list, m := toolDeclList(t, decls, true)

	if got := m["tools.decl_known"]; !got.AsBool() {
		t.Errorf("tools.decl_known = false, want true")
	}
	if len(list) != 4 {
		t.Fatalf("got %d entries, want 4", len(list))
	}
	wantStates := []string{"sent", "deferred", "removed", "added"}
	for i, w := range wantStates {
		if got := list[i]["state"]; got != w {
			t.Errorf("entry %d state = %v, want %q", i, got, w)
		}
	}
	if list[3]["search"] != true {
		t.Errorf("entry 3 search = %v, want true", list[3]["search"])
	}
}

// TestEncodeToolDeclsNameAllowlist checks that only an allowlisted name is emitted, and a non-allowlisted
// name is absent (not "other"): an MCP or custom name never leaves in clear (docs/events/events.md §6.5.2).
func TestEncodeToolDeclsNameAllowlist(t *testing.T) {
	decls := []ToolDecl{
		{Name: "Bash", Kind: "builtin", Bytes: 10, State: "sent"},
		{Name: "mcp__secret__do_thing", Kind: "mcp", Bytes: 20, State: "sent"},
	}
	list, _ := toolDeclList(t, decls, true)

	if got, ok := list[0]["name"]; !ok || got != "Bash" {
		t.Errorf("entry 0 name = %v (ok=%v), want %q", got, ok, "Bash")
	}
	if _, ok := list[1]["name"]; ok {
		t.Errorf("entry 1 name: present, want absent (non-allowlisted name never in clear)")
	}
	// The hashed id is still present for the non-allowlisted tool, so it joins across requests.
	if _, ok := list[1]["id"]; !ok {
		t.Errorf("entry 1 id: absent, want present")
	}
}

// TestEncodeToolDeclsIDStable checks that the id is id_hash("tool", name + "\x00" + schema) and is stable
// for the same name and schema, across the allowlist boundary (same id whether or not name is emitted).
func TestEncodeToolDeclsIDStable(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(Names{BuiltinTools: []string{"Read"}}))

	d := ToolDecl{Name: "Read", SchemaJSON: `{"type":"object"}`, Kind: "builtin", Bytes: 10, State: "sent"}
	want := e.hasher.idHash("tool", "Read\x00"+`{"type":"object"}`)

	var list []map[string]any
	m := attrsMap(e.encodeToolDecls([]ToolDecl{d}, true))
	_ = unmarshalString(m["tools.decl"].AsString(), &list)
	if got := list[0]["id"]; got != want {
		t.Errorf("id = %v, want %v", got, want)
	}

	// A different schema gives a different id.
	d2 := d
	d2.SchemaJSON = `{"type":"string"}`
	var list2 []map[string]any
	m2 := attrsMap(e.encodeToolDecls([]ToolDecl{d2}, true))
	_ = unmarshalString(m2["tools.decl"].AsString(), &list2)
	if list2[0]["id"] == want {
		t.Errorf("a changed schema kept the same id %v", want)
	}
}

// TestEncodeToolDeclsTokensOptionalAndKindOther checks the optional tokens field and the kind enum's
// unlisted-to-other rule (E1).
func TestEncodeToolDeclsTokensOptionalAndKindOther(t *testing.T) {
	tok := 42
	decls := []ToolDecl{
		{Name: "Read", Kind: "builtin", Bytes: 10, State: "sent", Tokens: &tok},
		{Name: "x", Kind: "weird_kind", Bytes: 5, State: "sent"},
	}
	list, _ := toolDeclList(t, decls, true)

	if got, ok := list[0]["tokens"]; !ok || got.(float64) != 42 {
		t.Errorf("entry 0 tokens = %v (ok=%v), want 42", got, ok)
	}
	if _, ok := list[1]["tokens"]; ok {
		t.Errorf("entry 1 tokens: present, want absent")
	}
	if got := list[1]["kind"]; got != "other" {
		t.Errorf("entry 1 kind = %v, want other", got)
	}
}

// TestEncodeToolDeclsEmptyKnown checks the §6.5.2, §9.1 "no tools vs unknown" rule: an empty decls with
// declKnown true emits tools.decl_known = true and no tools.decl list.
func TestEncodeToolDeclsEmptyKnown(t *testing.T) {
	list, m := toolDeclList(t, nil, true)
	if got := m["tools.decl_known"]; !got.AsBool() {
		t.Errorf("tools.decl_known = false, want true")
	}
	if _, ok := m["tools.decl"]; ok {
		t.Errorf("tools.decl: present, want absent for an empty known list")
	}
	if len(list) != 0 {
		t.Errorf("got %d entries, want 0", len(list))
	}
}
