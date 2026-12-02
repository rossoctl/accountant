package events

import (
	"testing"

	"github.com/rossoctl/accountant"
)

func bodyPtr() *accountant.Body {
	b := accountant.NewBody(nil, nil, nil)
	return &b
}

func TestThreadStateGetPut(t *testing.T) {
	s := newThreadState(8)
	if got := s.get(threadKey("sess", "main")); got != nil {
		t.Errorf("get of unknown thread = %v, want nil", got)
	}
	b := bodyPtr()
	s.put(threadKey("sess", "main"), b)
	if got := s.get(threadKey("sess", "main")); got != b {
		t.Errorf("get after put = %p, want %p", got, b)
	}
	// A second put replaces the stored body.
	b2 := bodyPtr()
	s.put(threadKey("sess", "main"), b2)
	if got := s.get(threadKey("sess", "main")); got != b2 {
		t.Errorf("get after replace = %p, want %p", got, b2)
	}
	if s.size() != 1 {
		t.Errorf("size = %d, want 1", s.size())
	}
}

func TestThreadStateForget(t *testing.T) {
	s := newThreadState(8)
	s.put(threadKey("sess", "t1"), bodyPtr())
	s.forget(threadKey("sess", "t1"))
	if got := s.get(threadKey("sess", "t1")); got != nil {
		t.Errorf("get after forget = %v, want nil", got)
	}
}

func TestThreadStateLRUEviction(t *testing.T) {
	s := newThreadState(2)
	s.put("a", bodyPtr())
	s.put("b", bodyPtr())
	// Touch "a" so "b" is now least recently used.
	_ = s.get("a")
	s.put("c", bodyPtr()) // evicts "b"

	if s.size() != 2 {
		t.Fatalf("size = %d, want 2 (bounded)", s.size())
	}
	if s.get("b") != nil {
		t.Errorf("b should have been evicted as least recently used")
	}
	if s.get("a") == nil || s.get("c") == nil {
		t.Errorf("a and c should both be present")
	}
}

func TestWithMaxThreadsRejectsNonPositive(t *testing.T) {
	h, _ := NewHasher(validKey(), "study1")
	p, _ := NewProducer(testProducerID(), "cortex", "1.2.3")
	l := &recordingLogger{}
	if _, err := New(l, h, p, WithMaxThreads(0)); err == nil {
		t.Errorf("WithMaxThreads(0): want error")
	}
}

func TestForgetThreadThroughEmitter(t *testing.T) {
	e := testEmitter(t, &recordingLogger{}, WithMaxThreads(4))
	key := threadKey("sess", "main")
	e.threads.put(key, bodyPtr())
	e.ForgetThread("sess", "main")
	if e.threads.get(key) != nil {
		t.Errorf("ForgetThread did not drop the thread state")
	}
}
