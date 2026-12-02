package events

import "go.opentelemetry.io/otel/attribute"

// This file encodes the §6.9.2 group of docs/events/events.md: cg.components, one map per engine component
// that ran. The list also shows a component that skipped, was gated, reverted, or acted with no operation,
// so it is wider than acct.ops, which lists only priced operations.

// cgComponentActionValues is the fixed enum of cg.components[].action (docs/events/events.md §6.9.2).
var cgComponentActionValues = []string{"acted", "skipped", "gated", "reverted", "error"}

// ComponentFact holds the host-sourced (H) fields of one cg.components entry (docs/events/events.md
// §6.9.2). The whole §6.9.1 cg.* group is H.
type ComponentFact struct {
	Name        string         // allowlisted vs Names.Components, else "other"
	Action      string         // acted | skipped | gated | reverted | error
	Reason      string         // skip, gate or error reason; Names.Reasons["component:"+Name], else "other". Never error text.
	Mutated     bool           // the component changed the body
	First       *bool          // a fresh act, not a replay of an earlier one
	SavedGross  *int           // engine tokens
	SavedUnique *int           // engine tokens
	DurationMs  *int           //
	Gates       map[string]int // how many times each gate fired, keyed by gate enum value
}

// encodeComponents encodes cg.components as a JSON-encoded string attribute (list-of-maps; see encodeOps
// for why). Returns nil when comps is empty.
func (e *Emitter) encodeComponents(comps []ComponentFact) []attribute.KeyValue {
	if len(comps) == 0 {
		return nil
	}
	list := make([]map[string]any, 0, len(comps))
	for _, c := range comps {
		list = append(list, e.componentMap(c))
	}
	return []attribute.KeyValue{opsJSONAttr("cg.components", list)}
}

// componentMap builds one cg.components entry. The reason enum is looked up by the host's raw component
// name under "component:<name>" in Names.Reasons (docs/events/events.md §8), so a component whose name is
// not allowlisted still resolves its own reason when the host declared one.
func (e *Emitter) componentMap(c ComponentFact) map[string]any {
	m := map[string]any{
		"name":    opsEnumOr(c.Name, e.names.Components),
		"action":  opsEnumOr(c.Action, cgComponentActionValues),
		"mutated": c.Mutated,
	}
	if v, ok := opsOptionalEnum(c.Reason, e.names.Reasons["component:"+c.Name]); ok {
		m["reason"] = v
	}
	if c.First != nil {
		m["first"] = *c.First
	}
	if c.SavedGross != nil {
		m["saved_gross"] = *c.SavedGross
	}
	if c.SavedUnique != nil {
		m["saved_unique"] = *c.SavedUnique
	}
	if c.DurationMs != nil {
		m["duration_ms"] = *c.DurationMs
	}
	if len(c.Gates) > 0 {
		// gates keys are a map enum -> int with no closed list (docs/events/events.md §6.9.2); E1 still
		// applies, so a key is kept only when it matches the enum-value format (extraKeyPattern), and
		// dropped otherwise rather than forwarded as an arbitrary host string.
		gates := make(map[string]any, len(c.Gates))
		for k, v := range c.Gates {
			if extraKeyPattern.MatchString(k) {
				gates[k] = v
			}
		}
		if len(gates) > 0 {
			m["gates"] = gates
		}
	}
	return m
}
