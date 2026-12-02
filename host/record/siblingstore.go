package record

import (
	"sync"
	"time"

	"github.com/rossoctl/accountant"
)

// siblingsMax bounds SiblingStore by session, and siblingThreadsMax by thread within a session. A
// session past the thread cap drops its oldest thread: a sibling that old is past any TTL anyway.
const (
	siblingsMax       = 4096
	siblingThreadsMax = 64
)

// SiblingStore remembers, per session, the last forwarded body each thread sent and when. It gives
// EntryFacts.SharedWarm: the prefix of a request's forwarded body that another thread of the session
// kept warm inside the TTL, which a keep-alive rescue must not credit (accountant R54). It holds the
// library's Body (hashes and sizes only, R2) and the breakpoints, never content.
//
// The store lock is held only to find or create a session; each session has its own lock, so
// requests of different sessions do not wait on each other's scans.
type SiblingStore struct {
	mu   sync.Mutex
	m    map[string]*siblingSession
	tick uint64 // a use counter, for least-recently-used eviction of sessions
}

type siblingSession struct {
	mu      sync.Mutex
	used    uint64 // the store's tick at the last use; read and written under the store lock
	threads map[string]siblingEntry
}

type siblingEntry struct {
	at  time.Time
	fwd accountant.Body
	bps []accountant.Breakpoint
}

func NewSiblingStore() *SiblingStore { return &SiblingStore{m: map[string]*siblingSession{}} }

// session returns the session's entry, creating it; at the cap it drops the least recently used
// session, which only loses that session's sibling facts.
func (s *SiblingStore) session(id string) *siblingSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tick++
	if ss, ok := s.m[id]; ok {
		ss.used = s.tick
		return ss
	}
	if len(s.m) >= siblingsMax {
		// found, not oldest == "", is the "no candidate yet" sentinel: a session id of "" would
		// otherwise collide with it and could be replaced unconditionally by the next entry seen,
		// evicting the wrong session (review of accountant#167).
		var oldest string
		var at uint64
		found := false
		for k, v := range s.m {
			if !found || v.used < at {
				oldest, at, found = k, v.used, true
			}
		}
		delete(s.m, oldest)
	}
	ss := &siblingSession{used: s.tick, threads: map[string]siblingEntry{}}
	s.m[id] = ss
	return ss
}

// SharedWarm returns the last position of fwd that a sibling of thread kept warm inside ttl before at,
// then records this request as the thread's last. The host chooses the siblings: another thread of the
// session, last seen inside the TTL and not after this request. The library decides where the shared
// prefix ends (accountant.SharedWarmFrom, R54). Nil when no sibling did.
func (s *SiblingStore) SharedWarm(session, thread string, at time.Time, ttl time.Duration,
	fwd accountant.Body, bps []accountant.Breakpoint) *accountant.Position {
	if s == nil || session == "" {
		return nil
	}
	ss := s.session(session)
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var sibs []accountant.Sibling
	for id, e := range ss.threads {
		if id == thread || at.Sub(e.at) > ttl || e.at.After(at) {
			continue
		}
		sibs = append(sibs, accountant.Sibling{Body: e.fwd, Breakpoints: e.bps})
	}
	if _, ok := ss.threads[thread]; !ok && len(ss.threads) >= siblingThreadsMax {
		// found, not oldest == "", is the sentinel, for the same reason as in session: the library's
		// primary thread id can be "" (a host maps it to "main" itself, not every host may), and that
		// must not collide with "no candidate yet" (review of accountant#167).
		var oldest string
		found := false
		for id, e := range ss.threads {
			if !found || e.at.Before(ss.threads[oldest].at) {
				oldest, found = id, true
			}
		}
		delete(ss.threads, oldest)
	}
	// fwd and bps are kept by reference: a caller that reuses or mutates the slice it passed after
	// this call changes what the store remembers for this thread (review of accountant#167). A host
	// gives SharedWarm a body and breakpoints it is done with for this request, as every known caller
	// does, so this is not copied here.
	ss.threads[thread] = siblingEntry{at: at, fwd: fwd, bps: bps}
	return accountant.SharedWarmFrom(fwd, sibs)
}
