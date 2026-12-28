package events

import "fmt"

// Names is every name the host may send in clear. A name outside its list becomes "other" (E1,
// docs/events/events.md §8).
type Names struct {
	// Operators are acct.ops[].operator, failed_checks[].operator and cg.expand.by_origin[].origin
	// values (§6.9).
	Operators []string
	// Components are cg.components[].name values (§6.9.2).
	Components []string
	// Plugins are plugins[].name values (§6.9.4).
	Plugins []string
	// BuiltinTools are tools.decl[].name values (§6.5.2).
	BuiltinTools []string
	// Presets are cg.preset values (§6.9.1).
	Presets []string
	// Reasons is the reason enum of each component and plugin, keyed "component:<name>" or
	// "plugin:<name>", so the two never collide.
	Reasons map[string][]string
	// Enums is the values of every other host enum, keyed by field name: "cg.sweep.warm_gate",
	// "cg.defer.client_search_disabled", "cg.defer.probe", "cg.ka.strategy", "cg.ka.skip_reason",
	// "cache.host_miss_reason", "acct.ops.call.rejection", "call.reason". The list of "call.reason" also
	// serves acct.ops[].call.reason; the module adds the built-in value "keepalive" to it (§6.15).
	Enums map[string][]string
}

// validate reports an error for a value of Reasons or Enums that does not match the enum-value format of
// §6.12 (docs/events/events.md §8). The Operators, Components, Plugins, BuiltinTools and Presets lists
// hold names, not enum values, and are not checked against that format here.
func (n Names) validate() error {
	for key, values := range n.Reasons {
		if err := checkEnumValues(values); err != nil {
			return fmt.Errorf("events: Names.Reasons[%q]: %w", key, err)
		}
	}
	for key, values := range n.Enums {
		if err := checkEnumValues(values); err != nil {
			return fmt.Errorf("events: Names.Enums[%q]: %w", key, err)
		}
	}
	return nil
}
