package events

import "go.opentelemetry.io/otel/attribute"

// This file encodes §6.5.1 Trigger (docs/events/events.md): what made the client send this request. Every
// field is H: the host derives it from the structure of the client body and the previous request, and
// reads no text. The module only validates the enums and shapes the attributes.

// triggerKinds is the closed allowlist of trigger.kind values (docs/events/events.md §6.5.1, the table at
// lines 386-400). The host needs no declaration for it; a value outside it becomes "other" (E1).
var triggerKinds = []string{
	"retry", "compaction", "subagent_start", "side_call", "background",
	"teammate", "tool_result", "user_prompt", "mixed", "continuation", "other",
}

// triggerBases is the allowlist of trigger.basis values (docs/events/events.md §6.5.1). A value outside
// it becomes "other" (E1).
var triggerBases = []string{"structure", "header", "heuristic", "other"}

// TriggerFacts is the H-sourced §6.5.1 trigger of one request. The host fills it; the module encodes it.
type TriggerFacts struct {
	// Kind is trigger.kind (enum, triggerKinds). "" encodes as "other".
	Kind string
	// Basis is trigger.basis (enum, triggerBases). "" encodes as "other".
	Basis string
	// ToolResultsBy is trigger.tool_results_by: tool_result blocks in the last user message, by tool key
	// (§6.5.2). Empty when the last user message has no tool_result. The total is the sum of the map.
	ToolResultsBy map[string]int
	// ToolErrors is trigger.tool_errors (optional): of those, how many have is_error set. Nil is absent.
	ToolErrors *int
	// ToolResultBytes is trigger.tool_result_bytes (optional): bytes of those blocks. Nil is absent.
	ToolResultBytes *int
	// Parallel is trigger.parallel (optional): the previous response asked for more than one tool call,
	// and this request returns them together. Nil is absent.
	Parallel *bool
}

// encodeTrigger encodes t into trigger.* attributes. trigger.kind and trigger.basis are always present
// (an unlisted or empty value becomes "other", E1). The optional fields emit only when the host gave
// them (E4), and trigger.tool_results_by emits only when non-empty, as one JSON-string attribute
// (jsonStringAttr; the collector reads the tool-key map one level later, §9.1), keyed by tool key
// (§6.5.2, resolved against decls) rather than the host's raw tool names.
func (e *Emitter) encodeTrigger(t TriggerFacts, decls []ToolDecl) []attribute.KeyValue {
	kv := []attribute.KeyValue{
		attribute.String("trigger.kind", enumOrOther(t.Kind, triggerKinds...)),
		attribute.String("trigger.basis", enumOrOther(t.Basis, triggerBases...)),
	}
	if len(t.ToolResultsBy) > 0 {
		if a, ok := jsonStringAttr("trigger.tool_results_by", e.toolKeyMap(t.ToolResultsBy, decls)); ok {
			kv = append(kv, a)
		}
	}
	if t.ToolErrors != nil {
		kv = append(kv, attribute.Int("trigger.tool_errors", *t.ToolErrors))
	}
	if t.ToolResultBytes != nil {
		kv = append(kv, attribute.Int("trigger.tool_result_bytes", *t.ToolResultBytes))
	}
	if t.Parallel != nil {
		kv = append(kv, attribute.Bool("trigger.parallel", *t.Parallel))
	}
	return kv
}
