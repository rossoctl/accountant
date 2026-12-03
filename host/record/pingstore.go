package record

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rossoctl/accountant"
)

// PingStoreMax bounds PingStore, and PingStoreTrimTo is what Put trims down to once a new key
// would push the store past PingStoreMax. It is keyed by session and thread, so without a bound a
// long-running proxy would hold one entry per thread that was ever pinged and never asked again.
// The 10%-trim-down shape amortizes the sort-and-delete pass across many Put calls instead of
// paying it on every one once the store is full.
const (
	PingStoreMax    = 10000
	PingStoreTrimTo = PingStoreMax - PingStoreMax/10 // 9000
)

// pingEntry is one PingStore value: the facts, and when Put stored them, for the trim.
type pingEntry struct {
	facts accountant.PingFacts
	at    time.Time
}

// PingStore remembers, per session and thread, the facts of the latest keep-alive ping until the
// thread's next real request takes them. A host gives the same instance to its ping emitter (writer)
// and to its request path (reader). A nil *PingStore is a no-op.
type PingStore struct {
	mu sync.Mutex
	m  map[string]pingEntry
	// priced counts the pings the host priced (its pricing returned ok).
	priced atomic.Int64
}

// NewPingStore returns an empty store holding at most PingStoreMax threads.
func NewPingStore() *PingStore { return &PingStore{m: map[string]pingEntry{}} }

// NotePriced counts one priced ping. Nil-safe. A host calls it from its own pricing path, once a
// ping's facts (read via Peek, then dropped once the outcome is known) actually priced a request —
// the count this package keeps is the metric a host exposes for "pings that earned a saving".
func (s *PingStore) NotePriced() {
	if s != nil {
		s.priced.Add(1)
	}
}

// Priced is how many pings the host priced. Nil-safe: a host with no store reads 0.
func (s *PingStore) Priced() int64 {
	if s == nil {
		return 0
	}
	return s.priced.Load()
}

// Put keeps the latest facts for key, stored at at; a second ping overwrites the first (keeping
// the new at, since the facts themselves are newer too). at is the caller's own clock reading,
// not read from f, so the trim order does not depend on what a host happens to put in PingFacts
// (determinism, R26's spirit, same as SiblingStore.SharedWarm's own at parameter). Once the store
// passes PingStoreMax, this trims the oldest-by-at entries down to PingStoreTrimTo (ties on at
// break by key, so the trim is deterministic even for a batch read from one clock reading),
// amortizing the sort-and-delete pass across many Put calls, instead of an arbitrary map-order
// evict: evicting by
// map order can drop a thread's still-live ping credit before its next request, costing that
// thread its LastPing gap for a reason unrelated to how stale the ping actually was.
func (s *PingStore) Put(key string, f accountant.PingFacts, at time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = pingEntry{facts: f, at: at}
	if len(s.m) <= PingStoreMax {
		return
	}
	type aged struct {
		key string
		at  time.Time
	}
	all := make([]aged, 0, len(s.m))
	for k, e := range s.m {
		all = append(all, aged{k, e.at})
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].at.Equal(all[j].at) {
			return all[i].at.Before(all[j].at)
		}
		return all[i].key < all[j].key // a stable tiebreak: two equal at values sort by key
	})
	for _, a := range all[:len(s.m)-PingStoreTrimTo] {
		delete(s.m, a.key)
	}
}

// Peek returns the facts for key and keeps them. A request reads them before it is sent; it takes
// them (Drop) only once it is priced, so a request that books nothing leaves them for the next one.
func (s *PingStore) Peek(key string) (accountant.PingFacts, bool) {
	if s == nil {
		return accountant.PingFacts{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	return e.facts, ok
}

// Take reads and removes the facts for key in one critical section. Unlike Peek+Drop, it removes
// them whatever the caller does next with them, so it is for a caller that will not price the
// request from them (a test, or a host's own unconditional cleanup) — a request's own read-then-
// price flow should use Peek, then Drop(key, window) only once it knows the outcome (review of
// accountant#167: a Peek-then-Drop pair done across two locks let a Put racing between them be
// deleted by a taker that never saw it, through Drop's own empty-window wildcard rule; this reads
// and removes under one lock instead, so a race either takes the one entry that was there or takes
// nothing, never removes an entry a concurrent Put just wrote).
func (s *PingStore) Take(key string) (accountant.PingFacts, bool) {
	if s == nil {
		return accountant.PingFacts{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	if ok {
		delete(s.m, key)
	}
	return e.facts, ok
}

// Drop deletes the facts for key: they belong to the next priced request only. window is the
// PingWindow the request read; facts with another window are a newer ping, put after the request
// read, and stay for the next request. An empty window drops whatever is there.
func (s *PingStore) Drop(key, window string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.m[key]; ok && (window == "" || e.facts.PingWindow == window) {
		delete(s.m, key)
	}
}

// Len is how many threads the store holds. Nil-safe.
func (s *PingStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}
