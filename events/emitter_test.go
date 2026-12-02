package events

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/embedded"
)

// recordingLogger is a log.Logger that keeps every emitted record, for tests.
type recordingLogger struct {
	embedded.Logger
	records []log.Record
}

func (l *recordingLogger) Emit(_ context.Context, r log.Record)                { l.records = append(l.records, r) }
func (l *recordingLogger) Enabled(context.Context, log.EnabledParameters) bool { return true }

func testEmitter(t *testing.T, logger log.Logger, opts ...Option) *Emitter {
	t.Helper()
	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	p, err := NewProducer(testProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	e, err := New(logger, h, p, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

// int64Attr gives the int64 value of the attribute key in r, or -1 if r has no such attribute.
func int64Attr(r log.Record, key string) int64 {
	got := int64(-1)
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		if string(kv.Key) == key {
			got = kv.Value.AsInt64()
		}
		return true
	})
	return got
}

// stringAttr gives the string value of the attribute key in r, and whether r has it.
func stringAttr(r log.Record, key string) (string, bool) {
	var got string
	var ok bool
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		if string(kv.Key) == key {
			got, ok = kv.Value.AsString(), true
		}
		return true
	})
	return got, ok
}

func TestNewRejectsInvalidInputs(t *testing.T) {
	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	p, err := NewProducer(testProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	l := &recordingLogger{}

	if _, err := New(nil, h, p); err == nil {
		t.Errorf("New with nil logger: want error")
	}
	if _, err := New(l, nil, p); err == nil {
		t.Errorf("New with nil hasher: want error")
	}
	if _, err := New(l, h, Producer{}); err == nil {
		t.Errorf("New with zero Producer: want error")
	}
}

func TestEmitterRequestEmitsEnvelope(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	e.Request(Request{})
	e.Request(Request{})

	if len(l.records) != 2 {
		t.Fatalf("got %d records, want 2", len(l.records))
	}
	for i, r := range l.records {
		if r.EventName() != eventRequest {
			t.Errorf("record %d: EventName() = %q, want %q", i, r.EventName(), eventRequest)
		}
		if r.AttributesLen() == 0 {
			t.Errorf("record %d: no attributes", i)
		}
		// hash_key_id is on every record (docs/events/events.md §6.1), so a researcher can tell
		// which key made its hashes.
		if got, ok := stringAttr(r, "hash_key_id"); !ok || got != "study1" {
			t.Errorf("record %d: hash_key_id = %q, %v, want %q, true", i, got, ok, "study1")
		}
	}
}

func TestEmitterSeqIncrementsAcrossEventKinds(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	e.Request(Request{})
	e.Ping(Ping{})
	e.Signal(Signal{})
	e.Close()

	if len(l.records) != 4 {
		t.Fatalf("got %d records, want 4", len(l.records))
	}
	prev := int64(0)
	for i, r := range l.records {
		seq := int64Attr(r, "producer.seq")
		if seq != prev+1 {
			t.Errorf("record %d: producer.seq = %d, want %d", i, seq, prev+1)
		}
		prev = seq
	}
}

func TestWithExtraRejectsBadKeyAndDuplicate(t *testing.T) {
	h, _ := NewHasher(validKey(), "study1")
	p, _ := NewProducer(testProducerID(), "cortex", "1.2.3")
	l := &recordingLogger{}

	if _, err := New(l, h, p, WithExtra("Bad-Key", Int)); err == nil {
		t.Errorf("WithExtra with bad key: want error")
	}
	if _, err := New(l, h, p, WithExtra("tier", Enum("a", "Bad"))); err == nil {
		t.Errorf("WithExtra with bad enum value: want error")
	}
	if _, err := New(l, h, p, WithExtra("tier", Int), WithExtra("tier", Int)); err == nil {
		t.Errorf("WithExtra with duplicate key: want error")
	}
}

func TestWithStatsExtrasRejectsNil(t *testing.T) {
	h, _ := NewHasher(validKey(), "study1")
	p, _ := NewProducer(testProducerID(), "cortex", "1.2.3")
	l := &recordingLogger{}

	if _, err := New(l, h, p, WithStatsExtras(nil)); err == nil {
		t.Errorf("WithStatsExtras(nil): want error")
	}
}

func TestExportErrorHandlerCountsSeparatelyFromRefused(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	e.ExportErrorHandler().Handle(context.Canceled)

	if got := e.refused.Load(); got != 0 {
		t.Errorf("refused = %d, want 0: an export error is not a refused record", got)
	}
	if got := e.exportErrors.Load(); got != 1 {
		t.Errorf("exportErrors = %d, want 1", got)
	}
}

func TestWithNamesRejectsBadEnumValue(t *testing.T) {
	h, _ := NewHasher(validKey(), "study1")
	p, _ := NewProducer(testProducerID(), "cortex", "1.2.3")
	l := &recordingLogger{}

	_, err := New(l, h, p, WithNames(Names{
		Enums: map[string][]string{"cg.sweep.warm_gate": {"Bad Value"}},
	}))
	if err == nil {
		t.Errorf("WithNames with bad enum value: want error")
	}
}
