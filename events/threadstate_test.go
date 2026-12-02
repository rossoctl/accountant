package events

import (
	"testing"

	"github.com/rossoctl/accountant"
)

// bodyWith builds a Body distinguishable from another by its one message's content, so a test can
// tell two stored bodies apart without relying on pointer identity: put now copies what it stores
// (docs/events/events.md §3, E6), so the returned *accountant.Body is never the caller's own value.
func bodyWith(s string) accountant.Body {
	return accountant.NewBody(nil, nil, [][]byte{[]byte(s)})
}

// sameBody reports whether got holds the same position hashes as want: the only thing threadState
// promises to preserve (commonPrefix reads nothing else from the stored side).
func sameBody(got *accountant.Body, want accountant.Body) bool {
	if got == nil {
		return false
	}
	if len(got.Pos) != len(want.Pos) {
		return false
	}
	for i := range got.Pos {
		if got.Pos[i].Hash != want.Pos[i].Hash {
			return false
		}
	}
	return true
}

func TestThreadStateGetPut(t *testing.T) {
	s := newThreadState(8)
	if got := s.get(threadKey("sess", "main")); got != nil {
		t.Errorf("get of unknown thread = %v, want nil", got)
	}
	b := bodyWith("one")
	s.put(threadKey("sess", "main"), b)
	if got := s.get(threadKey("sess", "main")); !sameBody(got, b) {
		t.Errorf("get after put = %v, want the body just stored", got)
	}
	// A second put replaces the stored body.
	b2 := bodyWith("two")
	s.put(threadKey("sess", "main"), b2)
	if got := s.get(threadKey("sess", "main")); !sameBody(got, b2) {
		t.Errorf("get after replace = %v, want the replacement body", got)
	}
	if s.size() != 1 {
		t.Errorf("size = %d, want 1", s.size())
	}
}

// TestThreadStatePutCopiesBody checks E6: put does not keep the caller's own Body.Pos slice. A
// mutation of the caller's slice after put must not change what get later returns.
func TestThreadStatePutCopiesBody(t *testing.T) {
	s := newThreadState(8)
	b := bodyWith("original")
	original := b.Pos[len(b.Pos)-1].Hash
	s.put(threadKey("sess", "main"), b)

	// Mutate the caller's own backing array, as a host that reuses its buffer might.
	b.Pos[len(b.Pos)-1].Hash = ^original

	got := s.get(threadKey("sess", "main"))
	if got == nil || got.Pos[len(got.Pos)-1].Hash != original {
		t.Errorf("stored body changed after the caller mutated its own slice: got %v, want hash %d", got, original)
	}
}

func TestThreadStateForget(t *testing.T) {
	s := newThreadState(8)
	s.put(threadKey("sess", "t1"), bodyWith("x"))
	s.forget(threadKey("sess", "t1"))
	if got := s.get(threadKey("sess", "t1")); got != nil {
		t.Errorf("get after forget = %v, want nil", got)
	}
}

func TestThreadStateLRUEviction(t *testing.T) {
	s := newThreadState(2)
	s.put("a", bodyWith("a"))
	s.put("b", bodyWith("b"))
	// Touch "a" so "b" is now least recently used.
	_ = s.get("a")
	s.put("c", bodyWith("c")) // evicts "b"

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
	e.threads.put(key, bodyWith("x"))
	e.ForgetThread("sess", "main")
	if e.threads.get(key) != nil {
		t.Errorf("ForgetThread did not drop the thread state")
	}
}
