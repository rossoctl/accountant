package events

import (
	"sort"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// runStats emits an accountant.stats snapshot every statsInterval until statsStop is closed
// (docs/events/events.md §6.11). New starts it when statsInterval > 0; Close stops it.
func (e *Emitter) runStats() {
	defer close(e.statsDone)
	t := time.NewTicker(e.statsInterval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			e.emitStats()
		case <-e.statsStop:
			return
		}
	}
}

// emitStats emits one accountant.stats event: the run's own counters since run_id started, and the
// declarations of this run's extras (docs/events/events.md §6.11). The ticker calls it on each tick,
// and Close calls it once for the final snapshot.
func (e *Emitter) emitStats() {
	e.emit(eventStats, func(rec *log.Record) {
		rec.AddAttributes(
			attribute.Int64("stats.emitted", int64(e.emitted.Load())),
			attribute.Int64("stats.refused", int64(e.refused.Load())),
			attribute.Int64("stats.export_errors", int64(e.exportErrors.Load())),
			attribute.Int64("stats.uptime_s", int64(time.Since(e.started).Seconds())),
			// stats.extra_dropped counts values the §6.12 extras-value path drops. That path is not wired
			// yet, so no value is dropped and 0 is the true count. It is a module counter, always present
			// (not a host value), so 0 here is not an E4 violation. The integration that adds extras-value
			// encoding reads its counter in place of this literal.
			attribute.Int64("stats.extra_dropped", 0),
		)
		if s, ok := encodeExtras(e.extras); ok {
			rec.AddAttributes(attribute.String("extras", s))
		}
	})
}

// encodeExtras builds the §6.11 "extras" attribute: the declarations of this run, one object per
// declared extra, {key, type, enum?, unit?}. The list is sorted by key so the snapshot is stable
// across runs. It returns ok false when the run declared no extras (E4).
func encodeExtras(extras map[string]ExtraType) (string, bool) {
	if len(extras) == 0 {
		return "", false
	}
	keys := make([]string, 0, len(extras))
	for k := range extras {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		t := extras[k]
		m := map[string]any{"key": k, "type": extraTypeName(t.kind)}
		if t.kind == extraEnum {
			m["enum"] = t.values
		}
		if u := extraUnit(t.kind); u != "" {
			m["unit"] = u
		}
		out = append(out, m)
	}
	return jsonAttr(out)
}

// extraTypeName gives the "type" string of an extra declaration (docs/events/events.md §6.12.3).
func extraTypeName(k extraKind) string {
	switch k {
	case extraInt:
		return "int"
	case extraFloat:
		return "float"
	case extraBool:
		return "bool"
	case extraDuration:
		return "duration"
	case extraEnum:
		return "enum"
	case extraHashed:
		return "hashed"
	default:
		return otherValue
	}
}

// extraUnit gives the "unit" of an extra declaration, when its type implies one. Only Duration has a
// unit: it is sent as int milliseconds (docs/events/events.md §6.12.3). ExtraType carries no explicit
// unit field, so the unit is derived from the type. This is a judgment call: the spec's extras list is
// "{key, type, enum?, unit?}", and the only unit any declared type has today is Duration's "ms".
func extraUnit(k extraKind) string {
	if k == extraDuration {
		return "ms"
	}
	return ""
}
