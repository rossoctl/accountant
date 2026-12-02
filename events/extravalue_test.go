package events

import (
	"math"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// TestEncodeExtraValuesEachType checks the §6.12.3 types: Int, Float, Bool and Duration sent as-is
// under the x.<service.name>.<key> namespace, Enum normalized to its list (E1), and Hashed sent as
// id_hash("x."+key, value), never the raw value.
func TestEncodeExtraValuesEachType(t *testing.T) {
	e := testEmitter(t, &recordingLogger{},
		WithExtra("restart_grace", Bool),
		WithExtra("sweep_ms", Duration),
		WithExtra("billed_token_factor", Float),
		WithExtra("lost_credit", Int),
		WithExtra("acc_fallback", Enum("observe", "unpriced")),
		WithExtra("tenant", Hashed),
	)
	kv := e.encodeExtraValues(map[string]any{
		"restart_grace":       true,
		"sweep_ms":            250 * time.Millisecond,
		"billed_token_factor": 1.6857,
		"lost_credit":         int64(3),
		"acc_fallback":        "something_undeclared",
		"tenant":              "acme-corp",
	})
	attrs := make(map[string]attribute.Value, len(kv))
	for _, a := range kv {
		attrs[string(a.Key)] = a.Value
	}
	prefix := "x." + e.producer.Kind + "."
	if v, ok := attrs[prefix+"restart_grace"]; !ok || !v.AsBool() {
		t.Errorf("%srestart_grace = %v, %v, want true, true", prefix, v, ok)
	}
	if v, ok := attrs[prefix+"sweep_ms"]; !ok || v.AsInt64() != 250 {
		t.Errorf("%ssweep_ms = %v, %v, want 250, true", prefix, v, ok)
	}
	if v, ok := attrs[prefix+"billed_token_factor"]; !ok || v.AsFloat64() != 1.6857 {
		t.Errorf("%sbilled_token_factor = %v, %v, want 1.6857, true", prefix, v, ok)
	}
	if v, ok := attrs[prefix+"lost_credit"]; !ok || v.AsInt64() != 3 {
		t.Errorf("%slost_credit = %v, %v, want 3, true", prefix, v, ok)
	}
	if v, ok := attrs[prefix+"acc_fallback"]; !ok || v.AsString() != "other" {
		t.Errorf("%sacc_fallback = %v, %v, want other, true (E1)", prefix, v, ok)
	}
	v, ok := attrs[prefix+"tenant"]
	if !ok {
		t.Fatalf("%stenant absent", prefix)
	}
	if v.AsString() == "acme-corp" {
		t.Errorf("%stenant sent the raw value in clear, want id_hash", prefix)
	}
	if want := e.hasher.idHash("x.tenant", "acme-corp"); v.AsString() != want {
		t.Errorf("%stenant = %q, want %q", prefix, v.AsString(), want)
	}
}

// TestEncodeExtraValuesDropsUndeclaredAndMismatched checks §6.12 rule 6: a value whose key is
// undeclared, whose type does not match its declaration, or which is not finite, is dropped and
// counted in e.extraDropped, and the rest of the event still goes out.
func TestEncodeExtraValuesDropsUndeclaredAndMismatched(t *testing.T) {
	e := testEmitter(t, &recordingLogger{},
		WithExtra("declared_bool", Bool),
		WithExtra("declared_float", Float),
		WithExtra("declared_int", Int),
	)
	before := e.extraDropped.Load()
	kv := e.encodeExtraValues(map[string]any{
		"declared_bool":  true,           // good: kept
		"undeclared_key": 1,              // dropped: no declaration
		"declared_float": "not a float",  // dropped: type mismatch
		"declared_int":   int64(1) << 60, // dropped: over 2^53
	})
	if len(kv) != 1 {
		t.Fatalf("got %d attributes, want 1 (only declared_bool)", len(kv))
	}
	if got := e.extraDropped.Load() - before; got != 3 {
		t.Errorf("extraDropped increased by %d, want 3", got)
	}
}

// TestEncodeExtraValuesFloatNotFiniteDropped checks that NaN/Inf are dropped (§6.12 rule 3: "finite").
func TestEncodeExtraValuesFloatNotFiniteDropped(t *testing.T) {
	e := testEmitter(t, &recordingLogger{}, WithExtra("f", Float))
	kv := e.encodeExtraValues(map[string]any{"f": math.NaN()})
	if len(kv) != 0 {
		t.Errorf("got %d attributes, want 0 (NaN dropped)", len(kv))
	}
}

// TestEmitterStatsExtraDroppedCountsRealDrops checks that stats.extra_dropped reflects real drops
// from Request/Ping extras, not a hardcoded 0.
func TestEmitterStatsExtraDroppedCountsRealDrops(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithExtra("declared", Bool))

	e.Request(Request{Extra: map[string]any{"declared": true, "undeclared": 1}})
	e.Close()

	var stats *log.Record
	for i := range l.records {
		if l.records[i].EventName() == eventStats {
			stats = &l.records[i]
		}
	}
	if stats == nil {
		t.Fatalf("no accountant.stats record")
	}
	if got := int64Attr(*stats, "stats.extra_dropped"); got != 1 {
		t.Errorf("stats.extra_dropped = %d, want 1", got)
	}
}

// TestEmitterStatsExtrasCalledAtSnapshot checks that WithStatsExtras's function is actually called
// and its values encoded, not silently ignored.
func TestEmitterStatsExtrasCalledAtSnapshot(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l,
		WithExtra("lost_credit", Int),
		WithStatsExtras(func() map[string]any { return map[string]any{"lost_credit": int64(5)} }),
	)
	e.Close()

	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1 (the final stats snapshot)", len(l.records))
	}
	key := "x." + e.producer.Kind + ".lost_credit"
	if got := int64Attr(l.records[0], key); got != 5 {
		t.Errorf("%s = %d, want 5", key, got)
	}
}
