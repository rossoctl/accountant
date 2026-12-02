package events

import "encoding/json"

// otherValue is the fallback an enum field takes for a value outside its list (E1,
// docs/events/events.md §7).
const otherValue = "other"

// enumOr returns v if it equals one of allowed, else "other" (E1). Use it for the fixed closed lists
// the spec gives literally (ping kind/outcome/refuse_reason, signal event/kind/effect, plugin
// direction/phase). The caller leaves the field absent for an empty v (E4: absent is unknown).
func enumOr(v string, allowed ...string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return otherValue
}

// enumOrOther returns v when v is one of allowed, else "other" (E1, docs/events/events.md §7). It is
// the one shared copy of the "else other" rule for a closed enum whose values the schema fixes (for
// example cache.phase, trigger.kind, resp.error_kind): several spec-group encoders need it, so it lives
// here rather than in any one group's file.
func enumOrOther(v string, allowed ...string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return otherValue
}

// nameOr returns v if it is in list, else "other". Use it for host allowlists of names (plugins,
// per-plugin reasons), which are declared through WithNames rather than fixed in the spec.
func nameOr(v string, list []string) string {
	for _, a := range list {
		if v == a {
			return v
		}
	}
	return otherValue
}

// jsonAttr marshals v to a compact JSON string for a nested attribute. The OTel attribute value type
// has no map, so the module stores every nested value (plugins, tier maps, the extras declarations) as
// JSON; the central collector's materialized views read it with typed JSONExtract calls
// (docs/events/events.md §9). jsonAttr returns ok false for a nil, empty list or empty map value, so
// the caller leaves the field absent (E4).
func jsonAttr(v any) (string, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	s := string(b)
	if s == "null" || s == "[]" || s == "{}" {
		return "", false
	}
	return s, true
}
