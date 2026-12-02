package events

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
)

type attrKV struct{ k, v string }

// attrString finds the string value of key in attrs.
func attrString(attrs []attrKV, key string) (string, bool) {
	for _, kv := range attrs {
		if kv.k == key {
			return kv.v, true
		}
	}
	return "", false
}

// flattenStrings pulls the string attributes out of an attribute list for assertions.
func flattenStrings(attrs []attribute.KeyValue) []attrKV {
	out := make([]attrKV, 0, len(attrs))
	for _, kv := range attrs {
		out = append(out, attrKV{string(kv.Key), kv.Value.AsString()})
	}
	return out
}

func TestEncodeSignal(t *testing.T) {
	tests := []struct {
		name                string
		s                   Signal
		wantEvent, wantKind string
		wantEffect          string
		wantKindPresent     bool
		wantEffectPresent   bool
	}{
		{
			name:            "session_end clear",
			s:               Signal{Event: "session_end", Kind: "clear", Effect: "retired"},
			wantEvent:       "session_end",
			wantKind:        "clear",
			wantKindPresent: true,
			wantEffect:      "retired", wantEffectPresent: true,
		},
		{
			name:            "unknown kind under known event becomes other",
			s:               Signal{Event: "session_start", Kind: "teleport", Effect: "recorded"},
			wantEvent:       "session_start",
			wantKind:        "other",
			wantKindPresent: true,
			wantEffect:      "recorded", wantEffectPresent: true,
		},
		{
			name:            "unknown event, kind becomes other",
			s:               Signal{Event: "mystery", Kind: "clear"},
			wantEvent:       "other",
			wantKind:        "other",
			wantKindPresent: true,
		},
		{
			name:      "empty fields absent",
			s:         Signal{Event: "notification"},
			wantEvent: "notification",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := flattenStrings(encodeSignal(tc.s))
			if v, ok := attrString(got, "signal.event"); !ok || v != tc.wantEvent {
				t.Errorf("signal.event = %q, %v, want %q", v, ok, tc.wantEvent)
			}
			v, ok := attrString(got, "signal.kind")
			if ok != tc.wantKindPresent || (ok && v != tc.wantKind) {
				t.Errorf("signal.kind = %q, present %v, want %q present %v", v, ok, tc.wantKind, tc.wantKindPresent)
			}
			ev, ok := attrString(got, "signal.effect")
			if ok != tc.wantEffectPresent || (ok && ev != tc.wantEffect) {
				t.Errorf("signal.effect = %q, present %v, want %q present %v", ev, ok, tc.wantEffect, tc.wantEffectPresent)
			}
		})
	}
}
