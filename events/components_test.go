package events

import "testing"

func TestEncodeComponentsEmptyReturnsNil(t *testing.T) {
	e := namedEmitter(t)
	if got := e.encodeComponents(nil); got != nil {
		t.Errorf("encodeComponents(nil) = %v, want nil", got)
	}
}

func TestEncodeComponentsActionAndReasonEnums(t *testing.T) {
	e := namedEmitter(t)
	comps := []ComponentFact{
		{Name: "sweep", Action: "gated", Reason: "below_threshold", Mutated: false},
		{Name: "unknown", Action: "flipped", Reason: "whatever", Mutated: true},
	}
	list := decodeList(t, e.encodeComponents(comps), "cg.components")

	if list[0]["name"] != "sweep" || list[0]["action"] != "gated" || list[0]["reason"] != "below_threshold" {
		t.Errorf("component[0] = %v, want sweep/gated/below_threshold", list[0])
	}
	// name not allowlisted -> other; action not in the fixed list -> other; reason has no declared
	// list for "unknown" -> other.
	if list[1]["name"] != "other" {
		t.Errorf("component[1] name = %v, want other", list[1]["name"])
	}
	if list[1]["action"] != "other" {
		t.Errorf("component[1] action = %v, want other", list[1]["action"])
	}
	if list[1]["reason"] != "other" {
		t.Errorf("component[1] reason = %v, want other", list[1]["reason"])
	}
}

func TestEncodeComponentsOptionalFieldsAbsent(t *testing.T) {
	e := namedEmitter(t)
	// A component that skipped with no reason: reason, first, saved_* and duration stay absent (E4).
	comps := []ComponentFact{{Name: "sweep", Action: "skipped"}}
	list := decodeList(t, e.encodeComponents(comps), "cg.components")
	for _, k := range []string{"reason", "first", "saved_gross", "saved_unique", "duration_ms", "gates"} {
		if _, ok := list[0][k]; ok {
			t.Errorf("skipped component: %q present, want absent", k)
		}
	}
}

func TestEncodeComponentsGates(t *testing.T) {
	e := namedEmitter(t)
	first := true
	comps := []ComponentFact{{Name: "sweep", Action: "acted", Mutated: true, First: &first,
		Gates: map[string]int{"warm": 2, "cold": 1}}}
	list := decodeList(t, e.encodeComponents(comps), "cg.components")
	gates, ok := list[0]["gates"].(map[string]any)
	if !ok || gates["warm"] != float64(2) || gates["cold"] != float64(1) {
		t.Errorf("gates = %v, want warm:2 cold:1", list[0]["gates"])
	}
	if list[0]["first"] != true {
		t.Errorf("first = %v, want true", list[0]["first"])
	}
}
