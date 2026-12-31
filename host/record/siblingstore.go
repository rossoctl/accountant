package record

import (
	"sort"
	"sync"
	"time"

	"github.com/rossoctl/accountant"
)

// siblingsMax bounds SiblingStore by entries across every session and thread, and siblingsTrimTo is
// what a write trims down to once a new entry would push the store past siblingsMax -- the same
// 10%-trim-down shape PingStore uses (pingstore.go), for the same reason: it amortizes the
// sort-and-delete pass across many writes instead of paying it on every one once the store is full.
// siblingThreadsMax additionally bounds one session's own threads, so one busy session cannot push
// out every other session's siblings before the global trim ever runs.
const (
	siblingsMax       = 10000
	siblingsTrimTo    = siblingsMax - siblingsMax/10 // 9000
	siblingThreadsMax = 64
	// oneHourTTL is how long a breakpoint that asked for the 1-hour tier lives, whatever its own
	// entry's ttl says: a sibling's 1-hour write still warms the cache for an hour even if the
	// reader's own tier, or the thread's later tier, is 5 minutes (accountant design R54, "own
	// lifetime").
	oneHourTTL = time.Hour
)

// SiblingRef names one request's entry in the store, so the request can take it out again (Forget),
// or correct it (LowerOneHour), once its own usage is known. ok is false when the write never
// landed (a later request of the same thread already wrote, or the store had no session to write
// into): Forget and LowerOneHour are then no-ops.
type SiblingRef struct {
	session, thread string
	seq             uint64
	ok              bool
}

// SiblingStore remembers, per session and thread, the last forwarded body a thread sent, its
// breakpoints, and when. It gives accountant.EntryFacts.SharedWarm: the prefix of a request's
// forwarded body that another thread of the session kept warm inside the SIBLING's OWN cache
// lifetime, never the reader's -- a keep-alive rescue must not credit that prefix (R54). It holds
// the library's Body (hashes and sizes only, R2) and the breakpoints, never content.
//
// The store is bounded two ways: siblingThreadsMax per session (a session past it drops its oldest
// thread, which can still be inside its own lifetime -- a missed sibling then, which overstates the
// rescue, the same as before this store existed), and siblingsMax overall, trimmed by age to
// siblingsTrimTo once exceeded.
type SiblingStore struct {
	mu       sync.Mutex
	sessions map[string]map[string]siblingEntry
	n        int // the entries over all sessions
	seq      uint64
}

// siblingEntry is a thread's last request. ttl is the lifetime THIS entry has (the tier its own
// write asked for), never a later reader's. prev is the entry this one replaced, one level deep: a
// Forget or LowerOneHour still in flight when a third write lands finds nothing of its own to
// correct and is a no-op -- only one level of rollback is kept.
type siblingEntry struct {
	at    time.Time
	model string
	scope string
	fwd   accountant.Body
	bps   []accountant.Breakpoint
	ttl   time.Duration
	seq   uint64
	prev  *siblingEntry
}

// bpLife is how long the cache entry that ends at breakpoint bp lives, counted from its own
// request's time (e.at). It mirrors the engine's own segTTL (internal/engine/compute.go): "1h"
// lives an hour and "5m" lives 5 minutes, each regardless of the entry's own ttl; any other string
// (empty, or a typo) falls back to the entry's ttl, with no warning, the same as segTTL.
func (e siblingEntry) bpLife(bp accountant.Breakpoint) time.Duration {
	switch bp.TTL {
	case "1h":
		return oneHourTTL
	case "5m":
		return 5 * time.Minute
	}
	return e.ttl
}

// modelKey is the string Enter compares two requests' models by: RequestMeta.ModelKey when the host
// gave one, else Model as written -- the same rule the library's own engine compares models by.
func modelKey(m accountant.RequestMeta) string {
	if m.ModelKey != "" {
		return m.ModelKey
	}
	return m.Model
}

// cacheScopesDiffer reports whether a and b name different, non-empty provider caches: the same
// rule the engine uses for RequestMeta.CacheScope (internal/engine/types.go, accountant#262
// follow-up) -- unexported there too, so this package keeps its own copy. An empty scope on either
// side never excludes a sibling on its own -- an unknown scope can only lower a saving. Keep the two
// comments in step.
func cacheScopesDiffer(a, b string) bool { return a != "" && b != "" && a != b }

// NewSiblingStore returns an empty store.
func NewSiblingStore() *SiblingStore { return &SiblingStore{} }

// SharedWarm is Enter without the reference, for a caller with no later use for it (a test, or a
// host that never corrects an entry once written).
func (s *SiblingStore) SharedWarm(meta accountant.RequestMeta, thread string, ttl time.Duration,
	fwd accountant.Body, bps []accountant.Breakpoint, want bool) *accountant.Position {
	pos, _ := s.Enter(meta, thread, ttl, fwd, bps, want)
	return pos
}

// Enter returns the last position of fwd that a sibling of thread kept warm before meta.At, inside
// the SIBLING's OWN lifetime (never this request's), then records this request as the thread's
// last, living ttl (a breakpoint asking for 1 hour lives 1 hour regardless, bpLife).
//
// want is true only when a host's own keep-alive ping kept this thread's entry alive: a thread no
// ping kept warm gets no SharedWarm credit even when a live sibling exists, the same rule a host's
// own pre-move keep-alive logic has used. A request with no ping never reaches a Compute rescue
// that would read the credit anyway (rescue/rescueTail/rescuedSpan all require EntryFacts.LastPing
// set, which a host sets together with the condition want keys on), so the gate changes no booked
// figure through Recorder.End -- it exists for parity with that host logic and so a host's
// shared_warm telemetry is not reported for a request that could never have earned it. This
// request's own write always lands regardless of want; only the scan for siblings is gated.
//
// The host chooses the siblings: another thread of the session, on the same model (meta's ModelKey
// when set, else Model; an unknown model on either side still counts -- that can only lower a
// saving, R54) and the same provider cache (meta's CacheScope; an unknown scope on either side
// still counts, for the same reason), whose own request was not after this one.
// accountant.SharedWarmFrom decides where the shared prefix ends.
//
// meta.At is the request's own time, not the time this runs: records end on their own goroutines,
// in any order. A sibling whose record has not ended yet is missed, and the rescue is then
// overstated, as before this store. The returned reference lets this request leave the store again
// (Forget) once it is known to have never written the cache, or correct its own entry
// (LowerOneHour) once its usage shows a lower tier than it asked for -- a host that corrects an
// entry must do so before the NEXT reader of this thread or its siblings calls End (which is what
// reads this entry into a SharedWarm position), the same ordering a host's own billed-tier
// correction needs.
//
// fwd and bps are kept by reference: a caller that reuses or mutates the slice it passed after this
// call changes what the store remembers for this thread (review of accountant#167). A host gives
// Enter a body and breakpoints it is done with for this request, as every known caller does, so
// this is not copied here.
func (s *SiblingStore) Enter(meta accountant.RequestMeta, thread string, ttl time.Duration,
	fwd accountant.Body, bps []accountant.Breakpoint, want bool) (*accountant.Position, SiblingRef) {
	if s == nil || meta.Session == "" {
		return nil, SiblingRef{}
	}
	session, at, model, scope := meta.Session, meta.At, modelKey(meta), meta.CacheScope
	s.mu.Lock()
	defer s.mu.Unlock()
	var sibs []accountant.Sibling
	if want {
		for id, e := range s.sessions[session] {
			if id == thread || e.at.After(at) || (model != "" && e.model != "" && e.model != model) ||
				cacheScopesDiffer(e.scope, scope) {
				continue
			}
			age := at.Sub(e.at)
			if len(e.bps) == 0 { // no breakpoint: automatic prefix caching, the whole prefix lives e.ttl
				if age <= e.ttl {
					sibs = append(sibs, accountant.Sibling{Body: e.fwd})
				}
				continue
			}
			var live []accountant.Breakpoint // an expired breakpoint is left out; none left means no sibling
			for _, bp := range e.bps {
				if age <= e.bpLife(bp) {
					live = append(live, bp)
				}
			}
			if len(live) > 0 {
				sibs = append(sibs, accountant.Sibling{Body: e.fwd, Breakpoints: live})
			}
		}
	}
	ref := s.putLocked(session, thread, siblingEntry{at: at, model: model, scope: scope, fwd: fwd, bps: bps, ttl: ttl})
	if len(sibs) == 0 {
		return nil, ref
	}
	return accountant.SharedWarmFrom(fwd, sibs), ref
}

// Forget takes a request's own write out of the store again: it turned out not to have written the
// cache (a rejected response), so it is no sibling. The thread gets its earlier entry back, if it
// had one. A ref whose write already lost the race (ok false), or whose entry a trim or a later
// write has since removed or replaced, changes nothing.
func (s *SiblingStore) Forget(ref SiblingRef) {
	s.editLocked(ref, func(threads map[string]siblingEntry, e siblingEntry) {
		switch {
		case e.seq == ref.seq && e.prev != nil:
			threads[ref.thread] = *e.prev
		case e.seq == ref.seq:
			delete(threads, ref.thread)
			s.n--
			if len(threads) == 0 {
				delete(s.sessions, ref.session)
			}
		case e.prev != nil && e.prev.seq == ref.seq:
			e.prev = nil
			threads[ref.thread] = e
		}
	})
}

// LowerOneHour sets the 1-hour breakpoints of a request's own entry to 5 minutes, and its ttl to at
// most 5 minutes: the reader's own usage showed the gateway billed no 1-hour write, so a sibling
// must not credit the hour this entry asked for but never got. A ref whose entry is gone, as
// Forget's comment describes, changes nothing.
func (s *SiblingStore) LowerOneHour(ref SiblingRef) {
	lower := func(e *siblingEntry) {
		bps := append([]accountant.Breakpoint(nil), e.bps...)
		for i := range bps {
			if bps[i].TTL == "1h" {
				bps[i].TTL = "5m"
			}
		}
		e.bps = bps
		e.ttl = min(e.ttl, 5*time.Minute)
	}
	s.editLocked(ref, func(threads map[string]siblingEntry, e siblingEntry) {
		switch {
		case e.seq == ref.seq:
			lower(&e)
			threads[ref.thread] = e
		case e.prev != nil && e.prev.seq == ref.seq:
			p := *e.prev
			lower(&p)
			e.prev = &p
			threads[ref.thread] = e
		}
	})
}

// editLocked runs f on ref's thread, under the store lock, when the ref is live (ok, and its
// session and thread are still in the store). f's threads argument is the ref's session's thread
// map, so f can replace or delete the entry in place.
func (s *SiblingStore) editLocked(ref SiblingRef, f func(threads map[string]siblingEntry, e siblingEntry)) {
	if s == nil || !ref.ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	threads := s.sessions[ref.session]
	if threads == nil {
		return
	}
	e, ok := threads[ref.thread]
	if !ok {
		return
	}
	f(threads, e)
}

// putLocked keeps e as thread's last request, unless the thread already has a later one, trims a
// session past siblingThreadsMax threads, and trims the whole store past siblingsMax entries.
func (s *SiblingStore) putLocked(session, thread string, e siblingEntry) SiblingRef {
	if s.sessions == nil {
		s.sessions = map[string]map[string]siblingEntry{}
	}
	threads := s.sessions[session]
	if threads == nil {
		threads = map[string]siblingEntry{}
		s.sessions[session] = threads
	}
	old, had := threads[thread]
	if had && old.at.After(e.at) {
		return SiblingRef{} // a later request of the thread ended first
	}
	if !had {
		if len(threads) >= siblingThreadsMax {
			// found, not oldest == "", is the "no candidate yet" sentinel: a thread id of "" (the
			// library's own primary-thread id, before a host maps it) would otherwise collide with
			// it and could be evicted or kept for the wrong reason (review of accountant#167).
			var oldest string
			var found bool
			for id, t := range threads {
				if !found || t.at.Before(threads[oldest].at) {
					oldest, found = id, true
				}
			}
			delete(threads, oldest)
			s.n--
		}
		s.n++
	}
	s.seq++
	e.seq = s.seq
	if had {
		o := old
		o.prev = nil
		e.prev = &o
	}
	threads[thread] = e
	if s.n > siblingsMax {
		s.trimLocked()
	}
	return SiblingRef{session: session, thread: thread, seq: e.seq, ok: true}
}

// trimLocked drops the oldest entries down to siblingsTrimTo, so the sort runs once for each tenth
// of the cap. Ties on at break by session then thread, so the trim is deterministic.
func (s *SiblingStore) trimLocked() {
	type aged struct {
		session, thread string
		at              time.Time
	}
	all := make([]aged, 0, s.n)
	for sess, threads := range s.sessions {
		for id, e := range threads {
			all = append(all, aged{sess, id, e.at})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].at.Equal(all[j].at) {
			return all[i].at.Before(all[j].at)
		}
		if all[i].session != all[j].session {
			return all[i].session < all[j].session
		}
		return all[i].thread < all[j].thread
	})
	for _, a := range all[:len(all)-siblingsTrimTo] {
		threads := s.sessions[a.session]
		delete(threads, a.thread)
		if len(threads) == 0 {
			delete(s.sessions, a.session)
		}
	}
	s.n = siblingsTrimTo
}

// Len is how many entries the store holds, over all sessions. Nil-safe. Tests only.
func (s *SiblingStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// SiblingWire is one thread's entry in a host's snapshot file: hashes, sizes, times and lifetimes,
// never content (R2). The prev chain is not saved: a restart loses the one level of rollback a
// Forget or LowerOneHour still in flight at save time would have used -- only that one request's
// own correction is lost, never another's.
type SiblingWire struct {
	At    time.Time               `json:"at"`
	Model string                  `json:"model,omitempty"`
	Scope string                  `json:"scope,omitempty"`
	Fwd   accountant.Body         `json:"fwd"`
	BPs   []accountant.Breakpoint `json:"bps,omitempty"`
	TTL   time.Duration           `json:"ttl"`
}

// Export returns the store for a host's snapshot file, session by session and thread by thread, at
// now (the host's own clock). An entry no breakpoint could still credit -- its age is already past
// oneHourTTL, the longest any breakpoint lives (bpLife) -- is left out: it could never be a live
// sibling again, and keeping it would only cost the file bytes. Nil-safe: a host that snapshots
// without a sibling store gets nil.
func (s *SiblingStore) Export(now time.Time) map[string]map[string]SiblingWire {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) == 0 {
		return nil
	}
	out := make(map[string]map[string]SiblingWire, len(s.sessions))
	for sess, threads := range s.sessions {
		var th map[string]SiblingWire
		for id, e := range threads {
			if now.Sub(e.at) > oneHourTTL {
				continue
			}
			if th == nil {
				th = make(map[string]SiblingWire, len(threads))
			}
			th[id] = SiblingWire{At: e.at, Model: e.model, Scope: e.scope, Fwd: e.fwd, BPs: e.bps, TTL: e.ttl}
		}
		if len(th) > 0 {
			out[sess] = th
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Import replaces the store with what Export made, at now (the host's own clock at restore). It
// drops an entry that died between the save and this restore (the same oneHourTTL rule Export's own
// comment describes), and keeps the same bounds as the live store otherwise: at most siblingsMax
// entries overall and siblingThreadsMax threads of one session (the newest ones) -- only a
// hand-edited file can exceed either, because Export never does.
func (s *SiblingStore) Import(in map[string]map[string]SiblingWire, now time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// seq starts past the live store's own counter, not at 0: a SiblingRef issued before this
	// Import (seq at most the old s.seq) must never equal an imported entry's seq, or Forget and
	// LowerOneHour would find a seq match and edit the wrong, just-imported entry instead of doing
	// nothing, as their own contract requires for a ref an import (or any other write) replaced.
	seq := s.seq
	sessions := map[string]map[string]siblingEntry{}
	n := 0
sessionLoop:
	for sess, th := range in {
		threads := map[string]siblingEntry{}
		for id, w := range th {
			if now.Sub(w.At) > oneHourTTL {
				continue
			}
			seq++
			threads[id] = siblingEntry{at: w.At, model: w.Model, scope: w.Scope, fwd: w.Fwd, bps: w.BPs, ttl: w.TTL, seq: seq}
			n++
			if len(threads) > siblingThreadsMax {
				var oldest string
				var found bool
				for tid, e := range threads {
					if !found || e.at.Before(threads[oldest].at) {
						oldest, found = tid, true
					}
				}
				delete(threads, oldest)
				n--
			}
			// Checked inside the thread loop, not only after a whole session is added: the overall
			// bound must hold within one entry of siblingsMax, not within one session's worth of it
			// (review finding).
			if n > siblingsMax {
				if len(threads) > 0 {
					sessions[sess] = threads
				}
				break sessionLoop // Export never gives more entries than fit; only a hand-edited file does
			}
		}
		if len(threads) > 0 {
			sessions[sess] = threads
		}
	}
	s.sessions, s.n, s.seq = sessions, n, seq
}
