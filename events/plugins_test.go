package events

import (
	"encoding/json"
	"testing"
)

func TestEncodePluginsEmpty(t *testing.T) {
	if got := encodePlugins(nil, Names{}); got != nil {
		t.Errorf("encodePlugins(nil) = %v, want nil", got)
	}
}

func TestEncodePlugins(t *testing.T) {
	dur := 7
	names := Names{
		Plugins: []string{"guard"},
		Reasons: map[string][]string{"plugin:guard": {"policy"}},
	}
	plugins := []PluginFact{
		{
			Name: "guard", Direction: "inbound", Phase: "request",
			Action: "deny", Reason: "policy", Mutated: true, Shadow: false, Late: true, DurationMs: &dur,
		},
		{
			// unknown name -> "other"; bad direction/phase -> "other"; reason not in enum -> "other".
			Name: "mystery", Direction: "sideways", Phase: "later", Action: "allow", Reason: "whatever",
		},
	}
	attrs := encodePlugins(plugins, names)
	if len(attrs) != 1 {
		t.Fatalf("got %d attributes, want 1", len(attrs))
	}
	if string(attrs[0].Key) != "plugins" {
		t.Fatalf("attribute key = %q, want plugins", attrs[0].Key)
	}
	var out []map[string]any
	if err := json.Unmarshal([]byte(attrs[0].Value.AsString()), &out); err != nil {
		t.Fatalf("plugins JSON: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("got %d plugin entries, want 2", len(out))
	}

	first := out[0]
	if first["name"] != "guard" || first["direction"] != "inbound" || first["phase"] != "request" {
		t.Errorf("first entry enums wrong: %v", first)
	}
	if first["action"] != "deny" {
		t.Errorf("action = %v, want deny (kept verbatim)", first["action"])
	}
	if first["reason"] != "policy" {
		t.Errorf("reason = %v, want policy", first["reason"])
	}
	if first["mutated"] != true || first["late"] != true || first["shadow"] != false {
		t.Errorf("first entry bools wrong: %v", first)
	}
	if first["duration_ms"].(float64) != 7 {
		t.Errorf("duration_ms = %v, want 7", first["duration_ms"])
	}

	second := out[1]
	if second["name"] != "other" || second["direction"] != "other" || second["phase"] != "other" {
		t.Errorf("second entry should fall back to other: %v", second)
	}
	if second["action"] != "allow" {
		t.Errorf("action = %v, want allow (kept verbatim)", second["action"])
	}
	if second["reason"] != "other" {
		t.Errorf("reason = %v, want other (not in plugin enum)", second["reason"])
	}
	if _, has := second["duration_ms"]; has {
		t.Errorf("duration_ms should be absent when nil")
	}
}

// TestEncodePluginsActionDropsMalformedValue checks E1: action has no closed list, but still must
// match the enum-value format, or it is dropped rather than forwarded as an arbitrary host string.
func TestEncodePluginsActionDropsMalformedValue(t *testing.T) {
	plugins := []PluginFact{{Name: "guard", Direction: "inbound", Phase: "request", Action: "Deny Now!"}}
	attrs := encodePlugins(plugins, Names{Plugins: []string{"guard"}})
	var out []map[string]any
	if err := json.Unmarshal([]byte(attrs[0].Value.AsString()), &out); err != nil {
		t.Fatalf("plugins JSON: %v", err)
	}
	if _, has := out[0]["action"]; has {
		t.Errorf("action = %v, want absent (malformed value dropped)", out[0]["action"])
	}
}
