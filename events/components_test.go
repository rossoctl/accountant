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

// TestEncodeComponentsGatesDropsMalformedKeys checks E1: a gates key with no closed list to check
// against must still match the enum-value format, or it is dropped rather than forwarded.
func TestEncodeComponentsGatesDropsMalformedKeys(t *testing.T) {
	e := namedEmitter(t)
	comps := []ComponentFact{{Name: "sweep", Action: "acted",
		Gates: map[string]int{"warm": 1, "Not-A-Valid-Key!": 2}}}
	list := decodeList(t, e.encodeComponents(comps), "cg.components")
	gates, ok := list[0]["gates"].(map[string]any)
	if !ok {
		t.Fatalf("gates absent, want {warm:1}")
	}
	if _, bad := gates["Not-A-Valid-Key!"]; bad {
		t.Errorf("gates kept a malformed key: %v", gates)
	}
	if gates["warm"] != float64(1) || len(gates) != 1 {
		t.Errorf("gates = %v, want only warm:1", gates)
	}
}
