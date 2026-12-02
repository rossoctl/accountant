package events

import (
	"testing"

	"github.com/rossoctl/accountant"
)

// TestFailedSumCheckWithNumbersRoundTripsThroughRequest is the §11 checklist fixture "a failed sum
// check with its numbers": a Result.Checks entry naming accountant.CheckSum, which carries the typed
// number fields of accountant.CheckFailure (#90), round-tripped through the full Emitter.Request path
// (not just encodeFailedChecks directly, which failedchecks_test.go already exercises in depth) into
// the acct.failed_checks JSON attribute (docs/events/events.md §6.8.1).
func TestFailedSumCheckWithNumbersRoundTripsThroughRequest(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	res := &accountant.Result{
		Checks: []accountant.CheckFailure{
			{
				Check:   accountant.CheckSum,
				Section: accountant.SectionMessages,
				Want:    ptrInt(12000),
				Got:     ptrInt(13285),
				Claims:  ptrInt(1),
			},
		},
	}
	e.Request(Request{Result: res})

	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1", len(l.records))
	}
	rec := l.records[0]
	s, ok := stringAttr(rec, "acct.failed_checks")
	if !ok {
		t.Fatalf("acct.failed_checks absent")
	}
	var items []map[string]any
	if err := unmarshalString(s, &items); err != nil {
		t.Fatalf("acct.failed_checks is not valid JSON: %v (%q)", err, s)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	m := items[0]
	if m["name"] != "sum" {
		t.Errorf("name = %v, want sum", m["name"])
	}
	if m["fatal"] != true {
		t.Errorf("fatal = %v, want true", m["fatal"])
	}
	if m["section"] != "messages" {
		t.Errorf("section = %v, want messages", m["section"])
	}
	if got := m["want"]; got == nil || got.(float64) != 12000 {
		t.Errorf("want = %v, want 12000", got)
	}
	if got := m["got"]; got == nil || got.(float64) != 13285 {
		t.Errorf("got = %v, want 13285", got)
	}
	if got := m["claims"]; got == nil || got.(float64) != 1 {
		t.Errorf("claims = %v, want 1", got)
	}
}

// TestMCPToolRequestHidesRawNameAndJoinsToolKey is the §11 checklist fixture "one request with one
// MCP tool (its name is not sent)": a request whose tools.decl includes an MCP-sourced declaration,
// and whose trigger.tool_results_by / resp.tool_use_by reference that tool by its raw name. The raw
// name must never reach an attribute (tools.decl[].name is allowlisted only); trigger.tool_results_by
// and resp.tool_use_by must key on the same resolved tool key tools.decl[].id uses, so the two groups
// join without the raw name ever appearing (docs/events/events.md §6.5.1, §6.5.2, §6.6).
func TestMCPToolRequestHidesRawNameAndJoinsToolKey(t *testing.T) {
	const mcpToolName = "mcp__secret__search" // not in any BuiltinTools allowlist
	schema := `{"type":"object"}`

	l := &recordingLogger{}
	e := testEmitter(t, l) // no BuiltinTools declared: the MCP name is never allowlisted

	decls := []ToolDecl{
		{Name: mcpToolName, SchemaJSON: schema, Kind: "mcp", Bytes: 40, State: "sent"},
	}
	wantKey := e.hasher.idHash("tool", mcpToolName+"\x00"+schema)

	e.Request(Request{
		Host: HostFacts{
			ToolDecls:      decls,
			ToolDeclsKnown: true,
			Trigger: TriggerFacts{
				Kind:          "tool_result",
				Basis:         "structure",
				ToolResultsBy: map[string]int{mcpToolName: 1},
			},
			Response: ResponseFacts{
				Status:    200,
				ToolUseBy: map[string]int{mcpToolName: 2},
			},
		},
	})

	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1", len(l.records))
	}
	rec := l.records[0]

	// tools.decl: the raw name is absent, the id is the resolved key.
	declJSON, ok := stringAttr(rec, "tools.decl")
	if !ok {
		t.Fatalf("tools.decl absent")
	}
	var decl []map[string]any
	if err := unmarshalString(declJSON, &decl); err != nil {
		t.Fatalf("tools.decl is not valid JSON: %v (%q)", err, declJSON)
	}
	if len(decl) != 1 {
		t.Fatalf("got %d decl entries, want 1", len(decl))
	}
	if _, has := decl[0]["name"]; has {
		t.Errorf("tools.decl[0].name present, want absent (the raw MCP name must never leave in clear)")
	}
	if got := decl[0]["id"]; got != wantKey {
		t.Errorf("tools.decl[0].id = %v, want %q", got, wantKey)
	}

	// trigger.tool_results_by keys on the same resolved tool key, never the raw name.
	trigJSON, ok := stringAttr(rec, "trigger.tool_results_by")
	if !ok {
		t.Fatalf("trigger.tool_results_by absent")
	}
	var trig map[string]int
	if err := unmarshalString(trigJSON, &trig); err != nil {
		t.Fatalf("trigger.tool_results_by is not valid JSON: %v (%q)", err, trigJSON)
	}
	if _, has := trig[mcpToolName]; has {
		t.Errorf("trigger.tool_results_by keys on the raw name, want the resolved tool key")
	}
	if got, ok := trig[wantKey]; !ok || got != 1 {
		t.Errorf("trigger.tool_results_by[%q] = %v, %v, want 1, true", wantKey, got, ok)
	}

	// resp.tool_use_by keys on the same resolved tool key too, so the two groups join tools.decl's id.
	respJSON, ok := stringAttr(rec, "resp.tool_use_by")
	if !ok {
		t.Fatalf("resp.tool_use_by absent")
	}
	var resp map[string]int
	if err := unmarshalString(respJSON, &resp); err != nil {
		t.Fatalf("resp.tool_use_by is not valid JSON: %v (%q)", err, respJSON)
	}
	if _, has := resp[mcpToolName]; has {
		t.Errorf("resp.tool_use_by keys on the raw name, want the resolved tool key")
	}
	if got, ok := resp[wantKey]; !ok || got != 2 {
		t.Errorf("resp.tool_use_by[%q] = %v, %v, want 2, true", wantKey, got, ok)
	}
}

// TestEncodeSignalEveryKind is the §11 checklist fixture "each signal": one case for every (event,
// kind) pair signalKind recognizes (signal_encode.go), confirming encodeSignal resolves each to
// itself rather than falling back to "other" (docs/events/events.md §6.13). Unlike
// TestEncodeSignal (signal_encode_test.go), which checks the "unknown becomes other" rule, this test
// is the positive case: every listed kind, under its own event, round-trips unchanged.
func TestEncodeSignalEveryKind(t *testing.T) {
	cases := []struct{ event, kind string }{
		{"session_end", "clear"},
		{"session_end", "resume"},
		{"session_end", "logout"},
		{"session_end", "prompt_input_exit"},
		{"session_start", "startup"},
		{"session_start", "resume"},
		{"session_start", "clear"},
		{"session_start", "fork"},
		{"session_start", "compact"},
		{"notification", "permission_prompt"},
		{"notification", "elicitation_dialog"},
		{"notification", "idle_prompt"},
	}
	for _, c := range cases {
		t.Run(c.event+"/"+c.kind, func(t *testing.T) {
			s := Signal{Event: c.event, Kind: c.kind}
			attrs := flattenStrings(encodeSignal(s))
			if got, ok := attrString(attrs, "signal.event"); !ok || got != c.event {
				t.Errorf("signal.event = %q, %v, want %q, true", got, ok, c.event)
			}
			if got, ok := attrString(attrs, "signal.kind"); !ok || got != c.kind {
				t.Errorf("signal.kind = %q, %v, want %q, true (not other)", got, ok, c.kind)
			}
		})
	}
}

// TestPluginDeniedRequestHasNoComputeButPluginEncodes is the §11 checklist fixture "a request a
// plugin denied (no Compute)": Result is nil because Compute never ran, Host.Plugins still records
// the deny, and Host.Response.ErrorKind is "denied". acct.computed must be false, and the deny must
// still encode through encodePlugins even though no cache/acct result exists for this request
// (docs/events/events.md §6.8, §6.9.4).
func TestPluginDeniedRequestHasNoComputeButPluginEncodes(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(Names{
		Plugins: []string{"a-plugin"},
		Reasons: map[string][]string{"plugin:a-plugin": {"policy"}},
	}))

	denied := "denied"
	e.Request(Request{
		// Result is nil: the plugin denied the request before Compute ran.
		Result: nil,
		Host: HostFacts{
			Response: ResponseFacts{Status: 403, ErrorKind: &denied},
			Plugins: []PluginFact{
				{Name: "a-plugin", Direction: "inbound", Phase: "request", Action: "deny", Reason: "policy"},
			},
		},
	})

	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1", len(l.records))
	}
	rec := l.records[0]

	if got, ok := boolAttr(rec, "acct.computed"); !ok || got {
		t.Errorf("acct.computed = %v, %v, want false, true (Compute never ran)", got, ok)
	}

	s, ok := stringAttr(rec, "plugins")
	if !ok {
		t.Fatalf("plugins absent, want the deny to still encode")
	}
	var plugins []map[string]any
	if err := unmarshalString(s, &plugins); err != nil {
		t.Fatalf("plugins is not valid JSON: %v (%q)", err, s)
	}
	if len(plugins) != 1 {
		t.Fatalf("got %d plugin entries, want 1", len(plugins))
	}
	if got := plugins[0]["name"]; got != "a-plugin" {
		t.Errorf("plugins[0].name = %v, want a-plugin", got)
	}
	if got := plugins[0]["action"]; got != "deny" {
		t.Errorf("plugins[0].action = %v, want deny", got)
	}
	if got := plugins[0]["reason"]; got != "policy" {
		t.Errorf("plugins[0].reason = %v, want policy", got)
	}

	if got, ok := stringAttr(rec, "resp.error_kind"); !ok || got != "denied" {
		t.Errorf("resp.error_kind = %q, %v, want %q, true", got, ok, "denied")
	}
}

// TestHostEnumWithNoDeclaredListFallsThroughToOther is the §11 checklist fixture "a host enum with no
// declared list": a host reports cache.host_miss_reason without ever declaring
// Names.Enums["cache.host_miss_reason"] (an empty allowlist, the zero value of Names). E1
// (docs/events/events.md §7) says a value outside its list becomes "other", and an empty list makes
// every value outside it.
func TestHostEnumWithNoDeclaredListFallsThroughToOther(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l) // no WithNames option at all: Names.Enums is nil

	e.Request(Request{
		Host: HostFacts{
			Cache: CacheHostFacts{HostMissReason: "some_host_specific_reason"},
		},
	})

	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1", len(l.records))
	}
	rec := l.records[0]
	if got, ok := stringAttr(rec, "cache.host_miss_reason"); !ok || got != "other" {
		t.Errorf("cache.host_miss_reason = %q, %v, want %q, true (no declared list, E1)", got, ok, "other")
	}
}
