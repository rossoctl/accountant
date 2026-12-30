package events

import (
	"encoding/json"
	"testing"
	"time"
)

func TestEmitStatsCounters(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	e.Request(Request{})
	e.Request(Request{})
	e.Close() // final stats snapshot

	if len(l.records) != 3 {
		t.Fatalf("got %d records, want 3 (2 requests + 1 stats)", len(l.records))
	}
	last := l.records[2]
	if last.EventName() != eventStats {
		t.Fatalf("last record is %q, want %q", last.EventName(), eventStats)
	}
	if got := int64Attr(last, "stats.emitted"); got != 2 {
		t.Errorf("stats.emitted = %d, want 2 (the two requests, not the snapshot itself)", got)
	}
	if got := int64Attr(last, "stats.refused"); got != 0 {
		t.Errorf("stats.refused = %d, want 0", got)
	}
	if got := int64Attr(last, "stats.export_errors"); got != 0 {
		t.Errorf("stats.export_errors = %d, want 0", got)
	}
	if got := int64Attr(last, "stats.extra_dropped"); got != 0 {
		t.Errorf("stats.extra_dropped = %d, want 0", got)
	}
	if got := int64Attr(last, "stats.uptime_s"); got < 0 {
		t.Errorf("stats.uptime_s = %d, want >= 0", got)
	}
}

func TestEmitStatsExtrasDeclarations(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l,
		WithExtra("sweep_ms", Duration),
		WithExtra("tier", Enum("a", "b")),
		WithExtra("tenant", Hashed),
	)
	e.Close()

	last := l.records[len(l.records)-1]
	raw, ok := stringAttr(last, "extras")
	if !ok {
		t.Fatalf("extras attribute absent")
	}
	var decls []map[string]any
	if err := json.Unmarshal([]byte(raw), &decls); err != nil {
		t.Fatalf("extras JSON: %v", err)
	}
	if len(decls) != 3 {
		t.Fatalf("got %d declarations, want 3", len(decls))
	}
	// Sorted by key: sweep_ms, tenant, tier.
	if decls[0]["key"] != "sweep_ms" || decls[0]["type"] != "duration" || decls[0]["unit"] != "ms" {
		t.Errorf("sweep_ms declaration wrong: %v", decls[0])
	}
	if decls[1]["key"] != "tenant" || decls[1]["type"] != "hashed" {
		t.Errorf("tenant declaration wrong: %v", decls[1])
	}
	if decls[2]["key"] != "tier" || decls[2]["type"] != "enum" {
		t.Errorf("tier declaration wrong: %v", decls[2])
	}
	enum, ok := decls[2]["enum"].([]any)
	if !ok || len(enum) != 2 || enum[0] != "a" || enum[1] != "b" {
		t.Errorf("tier enum values wrong: %v", decls[2]["enum"])
	}
}

func TestPeriodicStatsEmitsBeyondClose(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithStatsInterval(2*time.Millisecond))

	time.Sleep(30 * time.Millisecond) // let several ticks fire
	e.Close()                         // waits for the goroutine, then the final snapshot

	n := 0
	for _, r := range l.records {
		if r.EventName() == eventStats {
			n++
		}
	}
	if n < 2 {
		t.Fatalf("got %d accountant.stats records, want >= 2 (at least one periodic tick plus the Close snapshot)", n)
	}
}

func TestDefaultStatsInterval(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l) // no WithStatsInterval

	if e.statsInterval != defaultStatsInterval {
		t.Fatalf("statsInterval = %s, want default %s", e.statsInterval, defaultStatsInterval)
	}
	if e.statsStop == nil {
		t.Fatalf("statsStop is nil, want New to start the ticker by default")
	}

	e.Close()

	select {
	case <-e.statsDone:
	default:
		t.Fatalf("statsDone not closed after Close: the ticker goroutine did not stop")
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithStatsInterval(5*time.Millisecond))
	e.Close()
	e.Close() // must not panic on the already-closed stop channel
}
