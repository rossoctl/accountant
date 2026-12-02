package events

import (
	"math"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

// maxSafeInt is the largest Int extra value storage keeps exactly: 2^53, the integer precision limit
// of a float64 column (docs/events/events.md §6.12 rule 3).
const maxSafeInt = 1 << 53

// encodeExtraValues builds the x.<service.name>.<key> attributes for one event's extra values
// (docs/events/events.md §6.12 rules 2, 3, 5, 6, 8). A value whose key is undeclared, whose type does
// not match its declaration, which is not finite, or past the 64-values-per-event limit, is dropped
// and counted in e.extraDropped; the rest of the event still goes out. An undeclared key cannot be
// told apart from one over the per-event limit by the counter alone; both are host mistakes the spec
// asks to count, not to diagnose from stats alone.
func (e *Emitter) encodeExtraValues(values map[string]any) []attribute.KeyValue {
	if len(values) == 0 {
		return nil
	}
	var kv []attribute.KeyValue
	for key, v := range values {
		if len(kv) >= maxExtras {
			e.extraDropped.Add(1)
			continue
		}
		t, declared := e.extras[key]
		if !declared {
			e.extraDropped.Add(1)
			continue
		}
		attr, ok := e.encodeExtraValue(key, t, v)
		if !ok {
			e.extraDropped.Add(1)
			continue
		}
		kv = append(kv, attr)
	}
	return kv
}

// encodeExtraValue encodes one extra value under its namespaced key, x.<service.name>.<key>
// (docs/events/events.md §6.12 rule 5), checked against t's declared type (rule 3). ok is false when v
// does not match t's Go type, or is not finite (Float), or (Int) is over maxSafeInt in magnitude.
func (e *Emitter) encodeExtraValue(key string, t ExtraType, v any) (attribute.KeyValue, bool) {
	name := "x." + e.producer.Kind + "." + key
	switch t.kind {
	case extraInt:
		n, ok := extraInt64(v)
		if !ok || n > maxSafeInt || n < -maxSafeInt {
			return attribute.KeyValue{}, false
		}
		return attribute.Int64(name, n), true
	case extraFloat:
		f, ok := v.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return attribute.KeyValue{}, false
		}
		return attribute.Float64(name, f), true
	case extraBool:
		b, ok := v.(bool)
		if !ok {
			return attribute.KeyValue{}, false
		}
		return attribute.Bool(name, b), true
	case extraDuration:
		d, ok := v.(time.Duration)
		if !ok {
			return attribute.KeyValue{}, false
		}
		return attribute.Int64(name, d.Milliseconds()), true
	case extraEnum:
		s, ok := v.(string)
		if !ok {
			return attribute.KeyValue{}, false
		}
		return attribute.String(name, enumOrOther(s, t.values...)), true
	case extraHashed:
		s, ok := v.(string)
		if !ok {
			return attribute.KeyValue{}, false
		}
		return attribute.String(name, e.hasher.idHash("x."+key, s)), true
	default:
		return attribute.KeyValue{}, false
	}
}

// extraInt64 accepts the Go integer types a host naturally uses for an Int extra.
func extraInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	default:
		return 0, false
	}
}
