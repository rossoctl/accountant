package events

import "testing"

// TestRestartGivesNewRunIDAndResetsSeq is the §11 checklist fixture "restart/new run_id": a producer
// restart gets a new producer.run_id (docs/events/events.md §6.1: "A restart gives a new RunID, and
// producer.seq starts again at 1"), while service.instance.id (the persisted per-install id) can stay
// the same. Two Emitters, each built on its own Producer, must not share a run id, and each Emitter's
// own producer.seq must start at 1 regardless of what the other already emitted.
func TestRestartGivesNewRunIDAndResetsSeq(t *testing.T) {
	id := testProducerID() // the persisted per-install id: unchanged across a restart

	p1, err := NewProducer(id, "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer (first start): %v", err)
	}
	p2, err := NewProducer(id, "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer (restart): %v", err)
	}
	if p1.RunID == "" || p2.RunID == "" {
		t.Fatalf("RunID must not be empty: p1=%q p2=%q", p1.RunID, p2.RunID)
	}
	if p1.RunID == p2.RunID {
		t.Fatalf("two independent starts got the same RunID %q, want different", p1.RunID)
	}

	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}

	l1 := &recordingLogger{}
	e1, err := New(l1, h, p1)
	if err != nil {
		t.Fatalf("New (first start): %v", err)
	}
	e1.Request(Request{})
	e1.Request(Request{})

	l2 := &recordingLogger{}
	e2, err := New(l2, h, p2)
	if err != nil {
		t.Fatalf("New (restart): %v", err)
	}
	e2.Request(Request{})

	// Each Emitter's own producer.seq starts at 1, independent of the other Emitter: a restart does
	// not inherit the previous process's sequence.
	if got := int64Attr(l1.records[1], "producer.seq"); got != 2 {
		t.Errorf("first start, second record: producer.seq = %d, want 2", got)
	}
	if got := int64Attr(l2.records[0], "producer.seq"); got != 1 {
		t.Errorf("restart, first record: producer.seq = %d, want 1 (not 3)", got)
	}

	// service.instance.id is the same (same persisted install); producer.run_id differs.
	attrs1 := attrsMap(ResourceAttributes(p1))
	attrs2 := attrsMap(ResourceAttributes(p2))
	if attrs1["service.instance.id"].AsString() != attrs2["service.instance.id"].AsString() {
		t.Errorf("service.instance.id changed across a restart, want unchanged")
	}
	if attrs1["producer.run_id"].AsString() == attrs2["producer.run_id"].AsString() {
		t.Errorf("producer.run_id did not change across a restart, want a new value")
	}
}
