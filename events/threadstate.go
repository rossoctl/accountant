package events

import (
	"container/list"
	"fmt"
	"sync"

	"github.com/rossoctl/accountant"
)

// defaultMaxThreads is the default bound of per-thread state (docs/events/events.md §8).
const defaultMaxThreads = 1024

// WithMaxThreads bounds how many threads' common_prefix state the Emitter keeps
// (docs/events/events.md §6.5, §8). When a new thread would exceed n, the Emitter drops the
// least-recently-used thread; that thread's next request has no common_prefix. The default is 1024.
func WithMaxThreads(n int) Option {
	return func(e *Emitter) error {
		if n <= 0 {
			return fmt.Errorf("events: max threads must be positive, got %d", n)
		}
		e.maxThreads = n
		return nil
	}
}

// threadKey is the per-thread state key. session and thread are the request's own session and thread
// id. The key never leaves the module, so it holds the raw values; the request integration builds the
// key from the same RequestMeta.Session and Thread.ID, and ForgetThread from the same two, so the two
// always match without this file duplicating the identity group's §5 hashing.
func threadKey(session, thread string) string {
	return session + "\x00" + thread
}

type threadEntry struct {
	key  string
	body *accountant.Body
}

// threadState keeps, for each thread, the previous forwarded accountant.Body, so Emitter.Request can
// compute common_prefix against it (docs/events/events.md §6.5, §8). It is bounded by max: a put past
// the bound drops the least-recently-used thread. It is safe for concurrent use and holds its lock
// only for the map and list operations, never across I/O (E5).
//
// put stores a copy of body.Pos, not the caller's own slice: §3 says "the module does not keep slices
// of the Result or of the Body after an emit method returns," and the caller's Body.Pos aliases its own
// backing array, which it may reuse or mutate once Request returns. commonPrefix reads only Pos[i].Hash
// from the stored side, so the copy need not include the unexported cumulative fields.
type threadState struct {
	mu  sync.Mutex
	max int
	ll  *list.List // most recently used at the front
	m   map[string]*list.Element
}

// newThreadState builds a threadState bounded by max. A non-positive max falls back to the default.
func newThreadState(max int) *threadState {
	if max <= 0 {
		max = defaultMaxThreads
	}
	return &threadState{max: max, ll: list.New(), m: make(map[string]*list.Element)}
}

// get returns the thread's previous forwarded body, or nil when the Emitter has none: the first
// request of the thread, the first after a restart, or after eviction. It marks the thread most
// recently used.
func (s *threadState) get(key string) *accountant.Body {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.m[key]
	if !ok {
		return nil
	}
	s.ll.MoveToFront(el)
	return el.Value.(*threadEntry).body
}

// put stores a module-owned copy of body as the thread's previous forwarded body, and marks the thread
// most recently used. If the store then holds more than max threads, put drops the least-recently-used
// one. The copy decouples the stored state from the caller's own backing array (see the type doc).
func (s *threadState) put(key string, body accountant.Body) {
	owned := body
	owned.Pos = append(body.Pos[:0:0], body.Pos...) // a fresh backing array, same element type

	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.m[key]; ok {
		el.Value.(*threadEntry).body = &owned
		s.ll.MoveToFront(el)
		return
	}
	s.m[key] = s.ll.PushFront(&threadEntry{key: key, body: &owned})
	if s.ll.Len() > s.max {
		if oldest := s.ll.Back(); oldest != nil {
			s.ll.Remove(oldest)
			delete(s.m, oldest.Value.(*threadEntry).key)
		}
	}
}

// forget drops one thread's state.
func (s *threadState) forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.m[key]; ok {
		s.ll.Remove(el)
		delete(s.m, key)
	}
}

// size is the number of threads the store holds (for tests).
func (s *threadState) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}

// ForgetThread drops the Emitter's common_prefix state for one thread. The host calls it when it drops
// the thread from its own stores (docs/events/events.md §8). session and thread are the request's own
// RequestMeta.Session and Thread.ID, the same values the request integration keys the state on.
func (e *Emitter) ForgetThread(session, thread string) {
	if e.threads != nil {
		e.threads.forget(threadKey(session, thread))
	}
}
