package events

import "testing"

func TestEncodeKeeperNilReturnsNil(t *testing.T) {
	e := namedEmitter(t)
	if got := e.encodeKeeper(nil); got != nil {
		t.Errorf("encodeKeeper(nil) = %v, want nil", got)
	}
}

func TestEncodeKeeperEnumsAndOptionals(t *testing.T) {
	e := namedEmitter(t)
	timeout := 30000
	ka := &KeeperFacts{
		WaitCause:     "own_tool",
		WaitTimeoutMs: &timeout,
		Strategy:      "ping",
		SkipReason:    "no_such_reason", // not allowlisted -> other
	}
	attrs := e.encodeKeeper(ka)
	if v, ok := findAttr(attrs, "cg.ka.wait_cause"); !ok || v.AsString() != "own_tool" {
		t.Errorf("cg.ka.wait_cause = %q (present %v), want own_tool", v.AsString(), ok)
	}
	if v, ok := findAttr(attrs, "cg.ka.wait_timeout_ms"); !ok || v.AsInt64() != 30000 {
		t.Errorf("cg.ka.wait_timeout_ms = %d (present %v), want 30000", v.AsInt64(), ok)
	}
	if v, ok := findAttr(attrs, "cg.ka.strategy"); !ok || v.AsString() != "ping" {
		t.Errorf("cg.ka.strategy = %q (present %v), want ping", v.AsString(), ok)
	}
	if v, ok := findAttr(attrs, "cg.ka.skip_reason"); !ok || v.AsString() != "other" {
		t.Errorf("cg.ka.skip_reason = %q (present %v), want other", v.AsString(), ok)
	}
	// An absent optional stays absent (E4).
	if _, ok := findAttr(attrs, "cg.ka.wake_due_ms"); ok {
		t.Errorf("cg.ka.wake_due_ms present, want absent")
	}
}

func TestEncodeKeeperPlannedOffsets(t *testing.T) {
	e := namedEmitter(t)
	// Set but empty: no ping is planned, a real fact.
	attrs := e.encodeKeeper(&KeeperFacts{PlannedOffsetsSet: true})
	if v, ok := findAttr(attrs, "cg.ka.planned_offsets_ms"); !ok || len(v.AsInt64Slice()) != 0 {
		t.Errorf("empty planned offsets: present %v, slice %v, want present and empty", ok, v.AsInt64Slice())
	}
	// Not set: absent (E4).
	attrs = e.encodeKeeper(&KeeperFacts{})
	if _, ok := findAttr(attrs, "cg.ka.planned_offsets_ms"); ok {
		t.Errorf("unset planned offsets present, want absent")
	}
	// Set with values: a native int slice.
	attrs = e.encodeKeeper(&KeeperFacts{PlannedOffsetsSet: true, PlannedOffsetsMs: []int{1000, 5000}})
	v, _ := findAttr(attrs, "cg.ka.planned_offsets_ms")
	got := v.AsInt64Slice()
	if len(got) != 2 || got[0] != 1000 || got[1] != 5000 {
		t.Errorf("planned offsets = %v, want [1000 5000]", got)
	}
}
