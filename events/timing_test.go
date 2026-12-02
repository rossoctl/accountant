package events

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// respPtr returns a pointer to v. The §6.4/§6.6/§6.6.1 facts use pointers for optional fields, so a
// test needs a pointer to a literal.
func respPtr[T any](v T) *T { return &v }

// hasAttr reports whether r has an attribute with the given key.
func hasAttr(r log.Record, key string) bool {
	var found bool
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		if string(kv.Key) == key {
			found = true
			return false
		}
		return true
	})
	return found
}

func TestEncodeTimingAllFieldsPresent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	host := TimingFacts{
		TZOffsetMin:   respPtr(-480),
		BodyReadMS:    12,
		PipelineMS:    respPtr(34),
		CGEngineMS:    respPtr(7),
		ConnectMS:     respPtr(21),
		TTFBMS:        respPtr(55),
		FirstTokenMS:  respPtr(60),
		ResponseEndMS: respPtr(900),
		TotalMS:       1000,
	}

	var rec log.Record
	e.encodeTiming(&rec, host)

	want := map[string]int64{
		"time.tz_offset_min":   -480,
		"time.body_read_ms":    12,
		"time.pipeline_ms":     34,
		"time.cg_engine_ms":    7,
		"time.connect_ms":      21,
		"time.ttfb_ms":         55,
		"time.first_token_ms":  60,
		"time.response_end_ms": 900,
		"time.total_ms":        1000,
	}
	for key, v := range want {
		if got := int64Attr(rec, key); got != v {
			t.Errorf("%s = %d, want %d", key, got, v)
		}
	}
}

func TestEncodeTimingOptionalFieldsAbsent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	// Only the two required fields are set; every optional pointer is nil.
	host := TimingFacts{BodyReadMS: 5, TotalMS: 50}

	var rec log.Record
	e.encodeTiming(&rec, host)

	if !hasAttr(rec, "time.body_read_ms") || !hasAttr(rec, "time.total_ms") {
		t.Fatalf("required timing fields missing")
	}
	optional := []string{
		"time.tz_offset_min", "time.pipeline_ms", "time.cg_engine_ms", "time.connect_ms",
		"time.ttfb_ms", "time.first_token_ms", "time.response_end_ms",
	}
	for _, key := range optional {
		if hasAttr(rec, key) {
			t.Errorf("%s present, want absent (E4: absent is unknown)", key)
		}
	}
}
