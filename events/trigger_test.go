package events

import (
	"testing"
)

// TestEncodeTriggerKindTable checks one row per docs/events/events.md §6.5.1 trigger.kind value, plus an
// unlisted value that must become "other" (E1).
func TestEncodeTriggerKindTable(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"retry", "retry"},
		{"compaction", "compaction"},
		{"subagent_start", "subagent_start"},
		{"side_call", "side_call"},
		{"background", "background"},
		{"teammate", "teammate"},
		{"tool_result", "tool_result"},
		{"user_prompt", "user_prompt"},
		{"mixed", "mixed"},
		{"continuation", "continuation"},
		{"other", "other"},
		{"something_new", "other"}, // unlisted: E1
		{"", "other"},              // unset: E1
	}
	for _, c := range cases {
		m := attrsMap(encodeTrigger(TriggerFacts{Kind: c.in, Basis: "structure"}))
		if got := m["trigger.kind"].AsString(); got != c.want {
			t.Errorf("trigger.kind for %q = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestEncodeTriggerBasis checks the trigger.basis enum, including the unlisted-to-other rule.
func TestEncodeTriggerBasis(t *testing.T) {
	for in, want := range map[string]string{
		"structure": "structure",
		"header":    "header",
		"heuristic": "heuristic",
		"other":     "other",
		"guesswork": "other",
		"":          "other",
	} {
		m := attrsMap(encodeTrigger(TriggerFacts{Kind: "tool_result", Basis: in}))
		if got := m["trigger.basis"].AsString(); got != want {
			t.Errorf("trigger.basis for %q = %q, want %q", in, got, want)
		}
	}
}

// TestEncodeTriggerWorkedExample reproduces the §6.5.1 example at docs/events/events.md lines 405-411.
func TestEncodeTriggerWorkedExample(t *testing.T) {
	errs := 1
	bytes := 5400
	par := true
	kv := encodeTrigger(TriggerFacts{
		Kind:            "tool_result",
		Basis:           "structure",
		ToolResultsBy:   map[string]int{"Read": 1, "Bash": 1},
		ToolErrors:      &errs,
		ToolResultBytes: &bytes,
		Parallel:        &par,
	})
	m := attrsMap(kv)

	if got := m["trigger.kind"].AsString(); got != "tool_result" {
		t.Errorf("trigger.kind = %q, want tool_result", got)
	}
	wantInt(t, m, "trigger.tool_errors", 1)
	wantInt(t, m, "trigger.tool_result_bytes", 5400)
	if got := m["trigger.parallel"]; !got.AsBool() {
		t.Errorf("trigger.parallel = false, want true")
	}
	var by map[string]int
	a, ok := m["trigger.tool_results_by"]
	if !ok {
		t.Fatalf("trigger.tool_results_by: absent")
	}
	if err := unmarshalString(a.AsString(), &by); err != nil {
		t.Fatalf("unmarshal tool_results_by: %v", err)
	}
	if by["Read"] != 1 || by["Bash"] != 1 {
		t.Errorf("tool_results_by = %v, want {Read:1 Bash:1}", by)
	}
}

// TestEncodeTriggerOptionalAbsent checks E4: the optional trigger fields emit nothing when the host gave
// them not, and an empty tool_results_by emits no attribute.
func TestEncodeTriggerOptionalAbsent(t *testing.T) {
	m := attrsMap(encodeTrigger(TriggerFacts{Kind: "user_prompt", Basis: "structure"}))
	for _, key := range []string{"trigger.tool_results_by", "trigger.tool_errors", "trigger.tool_result_bytes", "trigger.parallel"} {
		if _, ok := m[key]; ok {
			t.Errorf("%s: present, want absent", key)
		}
	}
}
