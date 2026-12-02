package events

import "go.opentelemetry.io/otel/attribute"

// encodeSignal builds the §6.13 signal.* attributes from the Signal's fixed closed enums (event, kind,
// effect). These lists are fixed by the spec, not host-declared, so an unlisted value becomes "other"
// (E1). An empty field is left absent (E4).
//
// A signal carries §6.1 (envelope, in emit) and §6.2 without request_hash and thread.* (§6.13). Those
// identity fields are the identity group's job: Emitter.Signal, once that group lands, adds them and
// then these signal.* fields. encodeSignal adds only the signal.* fields.
func encodeSignal(s Signal) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	if s.Event != "" {
		attrs = append(attrs, attribute.String("signal.event",
			enumOrOther(s.Event, "session_start", "session_end", "notification")))
	}
	if s.Kind != "" {
		attrs = append(attrs, attribute.String("signal.kind", signalKind(s.Event, s.Kind)))
	}
	if s.Effect != "" {
		attrs = append(attrs, attribute.String("signal.effect",
			enumOrOther(s.Effect, "retired", "recorded")))
	}
	return attrs
}

// signalKind validates kind against the closed list the spec gives for the signal's event
// (docs/events/events.md §6.13). A kind under an unknown event becomes "other".
func signalKind(event, kind string) string {
	switch event {
	case "session_end":
		return enumOrOther(kind, "clear", "resume", "logout", "prompt_input_exit")
	case "session_start":
		return enumOrOther(kind, "startup", "resume", "clear", "fork", "compact")
	case "notification":
		return enumOrOther(kind, "permission_prompt", "elicitation_dialog", "idle_prompt")
	default:
		return otherValue
	}
}
