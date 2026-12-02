package events

import "testing"

func testProducerID() string { return "0123456789abcdef0123456789abcdef" }

func TestNewProducer(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		kind    string
		version string
		wantErr bool
	}{
		{"ok", testProducerID(), "context-guru-proxy", "1.2.3", false},
		{"ok prerelease", testProducerID(), "cortex", "1.2.3-rc.1", false},
		{"bad id not hex", "not-hex-not-hex-not-hex-not-hexxx", "cortex", "1.2.3", true},
		{"bad id too short", "0123456789abcdef", "cortex", "1.2.3", true},
		{"bad id uppercase", "0123456789ABCDEF0123456789ABCDEF", "cortex", "1.2.3", true},
		{"empty kind", testProducerID(), "", "1.2.3", true},
		{"bad version", testProducerID(), "cortex", "v1.2.3", true},
		{"bad version two parts", testProducerID(), "cortex", "1.2", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewProducer(tc.id, tc.kind, tc.version)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NewProducer(%q, %q, %q): want error, got nil", tc.id, tc.kind, tc.version)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewProducer(%q, %q, %q): %v", tc.id, tc.kind, tc.version, err)
			}
			if p.RunID == "" {
				t.Errorf("RunID is empty")
			}
		})
	}
}

func TestNewProducerRunIDChangesEachCall(t *testing.T) {
	p1, err := NewProducer(testProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	p2, err := NewProducer(testProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	if p1.RunID == p2.RunID {
		t.Fatalf("two NewProducer calls gave the same RunID: %q", p1.RunID)
	}
}

func TestResourceAttributes(t *testing.T) {
	p, err := NewProducer(testProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	attrs := ResourceAttributes(p)
	got := map[string]bool{}
	for _, a := range attrs {
		got[string(a.Key)] = true
	}
	// producer.accountant.version is not in this list: under this repo's pinned Go version
	// (1.26.x), accountantVersion always returns "" inside this module's own test binary (see
	// version.go), so the attribute is always absent here, not a sign of a bug.
	for _, want := range []string{
		"service.instance.id", "producer.run_id", "service.name", "service.version",
	} {
		if !got[want] {
			t.Errorf("ResourceAttributes missing %q", want)
		}
	}
	if got["cg.engine.version"] {
		t.Errorf("ResourceAttributes sent cg.engine.version with no EngineVersion set")
	}

	p.EngineVersion = "2.0.0"
	attrs = ResourceAttributes(p)
	found := false
	for _, a := range attrs {
		if string(a.Key) == "cg.engine.version" {
			found = true
		}
	}
	if !found {
		t.Errorf("ResourceAttributes did not send cg.engine.version with EngineVersion set")
	}
}

func TestResourceAttributesDropsInvalidFields(t *testing.T) {
	// A hand-built Producer can skip NewProducer's checks. ResourceAttributes must not send an
	// invalid field in clear: it drops it instead (docs/events/events.md §8, E4).
	p := Producer{ID: "not-hex", Kind: "cortex", Version: "not-a-version", RunID: "r1"}
	attrs := ResourceAttributes(p)
	got := map[string]bool{}
	for _, a := range attrs {
		got[string(a.Key)] = true
	}
	if got["service.instance.id"] {
		t.Errorf("ResourceAttributes sent service.instance.id with a bad id")
	}
	if got["service.version"] {
		t.Errorf("ResourceAttributes sent service.version with a bad version")
	}
	if !got["service.name"] {
		t.Errorf("ResourceAttributes dropped a valid service.name")
	}
	if !got["producer.run_id"] {
		t.Errorf("ResourceAttributes dropped a valid producer.run_id")
	}
}
