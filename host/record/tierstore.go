package record

import (
	"sort"
	"sync"
	"time"
)

// TierStoreMax bounds TierStore, and TierStoreTrimTo is what Set trims down to once a new key
// would push the store past TierStoreMax. It is keyed like the ping store (PingKey). The 10%-trim-
// down shape amortizes the sort-and-delete pass across many Set calls instead of paying it on
// every one once the store is full — the same shape as PingStore's own bound.
const (
	TierStoreMax    = 10000
	TierStoreTrimTo = TierStoreMax - TierStoreMax/10 // 9000
)

// tierEntry is one TierStore value: the remembered tier, and when Set stored it, for the trim.
type tierEntry struct {
	oneHour bool
	at      time.Time
}

// TierStore remembers, per thread, whether its last write was billed at the one-hour tier. It is
// keyed like the ping store (PingKey) and holds one bool per thread: no content.
type TierStore struct {
	mu sync.Mutex
	m  map[string]tierEntry
}

func NewTierStore() *TierStore { return &TierStore{m: map[string]tierEntry{}} }

// Get returns the remembered tier and whether the thread has one. Nil-safe.
func (s *TierStore) Get(key string) (oneHour, ok bool) {
	if s == nil {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	return e.oneHour, ok
}

// Set remembers the tier, stored at at. at is the caller's own clock reading, not derived from
// oneHour, so the trim order does not depend on what a host happens to pass (determinism, R26's
// spirit, same as PingStore.Put's own at parameter). Once the store passes TierStoreMax, this
// trims the oldest-by-at entries down to TierStoreTrimTo (ties on at break by key, so the trim is
// deterministic even for a batch written from one clock reading), instead of resetting the whole
// map: a full reset forgets every thread's tier at once, costing every one of them the asked-tier
// fallback on its next read-only turn for a reason unrelated to how stale its own entry was.
// Nil-safe.
func (s *TierStore) Set(key string, oneHour bool, at time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = tierEntry{oneHour: oneHour, at: at}
	if len(s.m) <= TierStoreMax {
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
	for _, a := range all[:len(s.m)-TierStoreTrimTo] {
		delete(s.m, a.key)
	}
}
