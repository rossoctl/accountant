package events

import (
	"context"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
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
	t.Cleanup(func() { e.Close() }) // New always starts the stats ticker now; Close is idempotent.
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

// TestEmitterRequestTimestampIsRequestTimeNotEmitTime checks §6: Timestamp is the wall time the event
// describes (a request's t0, Request.Meta.At), not the time Emitter.Request runs, which can be much
// later (the host calls Request after the response finishes). ObservedTimestamp is the emit time.
func TestEmitterRequestTimestampIsRequestTimeNotEmitTime(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	t0 := time.Now().Add(-5 * time.Minute) // the request started 5 minutes before the response finished
	before := time.Now()
	e.Request(Request{Meta: accountant.RequestMeta{At: t0}})
	after := time.Now()

	rec := l.records[0]
	if !rec.Timestamp().Equal(t0) {
		t.Errorf("Timestamp() = %v, want %v (Request.Meta.At)", rec.Timestamp(), t0)
	}
	if rec.ObservedTimestamp().Before(before) || rec.ObservedTimestamp().After(after) {
		t.Errorf("ObservedTimestamp() = %v, want between %v and %v (the emit time)", rec.ObservedTimestamp(), before, after)
	}
}

// TestEmitterPingTimestampIsPingTime checks the same rule as the request test above, for a ping:
// Timestamp is Ping.Ping.At (when the ping started), not the time Emitter.Ping runs.
func TestEmitterPingTimestampIsPingTime(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	at := time.Now().Add(-1 * time.Minute)
	e.Ping(Ping{Ping: accountant.Ping{At: at}})

	rec := l.records[0]
	if !rec.Timestamp().Equal(at) {
		t.Errorf("Timestamp() = %v, want %v (Ping.Ping.At)", rec.Timestamp(), at)
	}
}

// TestEmitterPingCarriesThreadParent checks that a ping with a parent thread emits thread.parent,
// hashed the same way as a request's: Emitter.Ping previously built the identity thread with no
// Parent at all, so a subagent's ping was indistinguishable in parentage from a top-level thread's.
// The parent here is not "main" (the one value threadID does not hash), so this proves the hash path,
// not just that the attribute is present.
func TestEmitterPingCarriesThreadParent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	e.Ping(Ping{
		Ping:           accountant.Ping{Session: "s1", ThreadID: "sub-1"},
		ParentThreadID: "parent-1",
	})

	rec := l.records[0]
	want := e.hasher.idHash("thread", "parent-1")
	if got, ok := stringAttr(rec, "thread.parent"); !ok || got != want {
		t.Errorf("thread.parent = %q, %v, want %q, true", got, ok, want)
	}
}

// TestEmitterPingWithNoParentOmitsThreadParent checks the other side of the same fix: a ping with no
// parent (the common case) still emits no thread.parent at all, as a request with no parent does.
func TestEmitterPingWithNoParentOmitsThreadParent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	e.Ping(Ping{Ping: accountant.Ping{Session: "s1", ThreadID: "main"}})

	rec := l.records[0]
	if hasAttr(rec, "thread.parent") {
		t.Errorf("thread.parent present, want absent for a ping with no parent")
	}
}

// TestEmitterRequestDeniedSkipsBodyOutAndThreadState checks §6.5/§6.6: a denied response (the request
// did not go upstream) skips body.out, common_prefix and the per-thread state update.
func TestEmitterRequestDeniedSkipsBodyOutAndThreadState(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	denied := "denied"
	e.Request(Request{
		Meta:      accountant.RequestMeta{Session: "s1"},
		Thread:    accountant.Thread{ID: "main"},
		Forwarded: accountant.NewBody(nil, nil, [][]byte{[]byte("would have been forwarded")}),
		Host:      HostFacts{Response: ResponseFacts{ErrorKind: &denied}},
	})

	rec := l.records[0]
	for _, key := range []string{"body.out.tools.count", "body.out.common_prefix.section"} {
		if hasAttr(rec, key) {
			t.Errorf("%s present on a denied request, want absent", key)
		}
	}
	if e.threads.get(threadKey("s1", "main")) != nil {
		t.Errorf("thread state was updated for a denied request, want untouched")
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
