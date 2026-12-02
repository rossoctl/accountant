package events

import "go.opentelemetry.io/otel/attribute"

// PluginFact is one entry of the §6.9.4 plugins list: one plugin invocation, inbound or outbound
// (docs/events/events.md §6.9.4). The plugins list is request-only. The final
// request integration adds a Plugins []PluginFact field to HostFacts (request.go) and passes it to
// encodePlugins; this file defines the entry type and the encoder only.
type PluginFact struct {
	// Name is Invocation.Plugin, kept only if it is in the host allowlist (Names.Plugins), else "other".
	Name string
	// Direction is "inbound" | "outbound".
	Direction string
	// Phase is "request" | "response".
	Phase string
	// Action is Invocation.Action, host-reported (including "deny"). See the note on encodePlugins for
	// why it is kept verbatim rather than mapped to "other".
	Action string
	// Reason is Invocation.Reason, kept only if it is in the plugin's declared enum
	// (Names.Reasons["plugin:"+Name]), else "other". Absent when empty.
	Reason string
	// Mutated is true when the plugin wrote the body.
	Mutated bool
	// Shadow is Invocation.Shadow.
	Shadow bool
	// Late is Invocation.Late.
	Late bool
	// DurationMs is the plugin's reported duration, when it reports one. Absent when nil (E4).
	DurationMs *int
}

// encodePlugins builds the §6.9.4 "plugins" attribute: a JSON list, one object per entry. It returns
// no attribute for an empty list (E4). names supplies the plugin-name allowlist and each plugin's
// declared reason enum.
//
// Judgment call on `action` (docs/events/events.md §6.9.4 row): the spec row is
// "`action` | enum | `Invocation.Action`, including `deny`." It names the type "enum" but gives no
// closed list, and marks the value host-reported. There is no list to validate against and no basis to
// fall back to "other", but E1 still holds: action is kept only when it matches the enum-value format
// (extraKeyPattern, the same format a declared Names.Enums value must match), and dropped otherwise,
// so an arbitrary host string never reaches the collector. If a deployment later wants this tightened
// to a closed list, it declares one (for example Names.Enums["plugins.action"]) and this encoder
// validates against it, the same way reason is validated now.
func encodePlugins(plugins []PluginFact, names Names) []attribute.KeyValue {
	if len(plugins) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(plugins))
	for _, p := range plugins {
		m := map[string]any{
			"name":      nameOrOther(p.Name, names.Plugins),
			"direction": enumOrOther(p.Direction, "inbound", "outbound"),
			"phase":     enumOrOther(p.Phase, "request", "response"),
			"mutated":   p.Mutated,
			"shadow":    p.Shadow,
			"late":      p.Late,
		}
		if p.Action != "" && extraKeyPattern.MatchString(p.Action) {
			m["action"] = p.Action // host-reported, format-checked, no closed list (see doc above)
		}
		if p.Reason != "" {
			// The reason enum is keyed by the host's real plugin name, so an unallowlisted plugin (whose
			// name becomes "other") has no enum and its reason becomes "other" too.
			m["reason"] = nameOrOther(p.Reason, names.Reasons["plugin:"+p.Name])
		}
		if p.DurationMs != nil {
			m["duration_ms"] = *p.DurationMs
		}
		out = append(out, m)
	}
	s, ok := jsonAttr(out)
	if !ok {
		return nil
	}
	return []attribute.KeyValue{attribute.String("plugins", s)}
}
