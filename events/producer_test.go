package events

import "testing"

func validProducerID() string { return "0123456789abcdef0123456789abcdef" }

func TestNewProducer(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		kind    string
		version string
		wantErr bool
	}{
		{"ok", validProducerID(), "context-guru-proxy", "1.2.3", false},
		{"ok prerelease", validProducerID(), "cortex", "1.2.3-rc.1", false},
		{"bad id not hex", "not-hex-not-hex-not-hex-not-hexxx", "cortex", "1.2.3", true},
		{"bad id too short", "0123456789abcdef", "cortex", "1.2.3", true},
		{"bad id uppercase", "0123456789ABCDEF0123456789ABCDEF", "cortex", "1.2.3", true},
		{"empty kind", validProducerID(), "", "1.2.3", true},
		{"bad version", validProducerID(), "cortex", "v1.2.3", true},
		{"bad version two parts", validProducerID(), "cortex", "1.2", true},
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
	p1, err := NewProducer(validProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	p2, err := NewProducer(validProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	if p1.RunID == p2.RunID {
		t.Fatalf("two NewProducer calls gave the same RunID: %q", p1.RunID)
	}
}

func TestResourceAttributes(t *testing.T) {
	p, err := NewProducer(validProducerID(), "cortex", "1.2.3")
	if err != nil {
		t.Fatalf("NewProducer: %v", err)
	}
	attrs := ResourceAttributes(p)
	got := map[string]bool{}
	for _, a := range attrs {
		got[string(a.Key)] = true
	}
	for _, want := range []string{
		"service.instance.id", "producer.run_id", "service.name",
		"service.version", "producer.accountant.version",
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
