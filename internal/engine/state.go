package engine

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// ThreadState is kept between requests and replaced after each one (§6.1).
type ThreadState struct {
	Active    []Operation  // rewrite and setting operations still applied (§4.6)
	PrevPrint *Fingerprint // this thread's previous request; nil = none (§5.2)
	Cache     CacheState   // what the previous request left cached; zero value = unknown
	Version   uint64       // +1 at each replace; the optimistic lock (R53)
	// Requests is the count of this thread's requests that Compute stored. It is not Version: a
	// request that reports a change replaces the state twice (EndRequest and Compute).
	Requests uint64
	// FirstApplied maps the ChangeID of each operation in Active to the request (a value of Requests)
	// on which it entered Active. A reported operation that replaces an active one with its ChangeID
	// keeps the first value, so a change that the host reports again does not look new. Code makes a
	// new map for each new state and never changes a stored one.
	FirstApplied map[string]uint64
	// baselineCut is where the baseline compacted (R58); nil when it has not. Not part of the API.
	baselineCut *baselineCut
}

// withFirstApplied returns the FirstApplied map for active: the value in prev for a ChangeID that
// prev holds, else, when supersedes names an old ChangeID that prev holds for this one, that value,
// else n. It holds no other ChangeID, so an ended change is dropped and starts again at the request
// on which it comes back. It is nil when active is empty. supersedes may be nil.
func withFirstApplied(active []Operation, prev map[string]uint64, n uint64, supersedes map[string]string) map[string]uint64 {
	if len(active) == 0 {
		return nil
	}
	out := make(map[string]uint64, len(active))
	for _, op := range active {
		if first, ok := prev[op.ChangeID]; ok {
			out[op.ChangeID] = first
		} else if old, ok := supersedes[op.ChangeID]; ok {
			if first, ok := prev[old]; ok {
				out[op.ChangeID] = first
				continue
			}
			out[op.ChangeID] = n
		} else {
			out[op.ChangeID] = n
		}
	}
	return out
}

// activeAge is the count of active operations in s and the requests since the oldest of them entered
// Active (Result.ActiveOps and Result.OldestActiveTurns). Both are 0 when nothing is active.
func activeAge(s ThreadState) (count, oldest int) {
	if len(s.Active) == 0 {
		return 0, 0
	}
	first := s.Requests
	for _, op := range s.Active {
		if f, ok := s.FirstApplied[op.ChangeID]; ok && f < first {
			first = f
		}
	}
	return len(s.Active), int(s.Requests - first)
}

// Tracker keeps the state of one thread between requests.
type Tracker struct {
	mu    sync.Mutex
	state ThreadState
	// created is the At of the request that made this Tracker. The trim ages a thread by it while
	// the thread has no previous request (state.PrevPrint is nil).
	created time.Time
}

// lastSeen is the time trim ages the Tracker by: its previous request, else its creation.
func (t *Tracker) lastSeen() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.PrevPrint != nil {
		return t.state.PrevPrint.At
	}
	return t.created
}

// snapshot returns a copy of the thread's state. Callers must not share the slices.
func (t *Tracker) snapshot() ThreadState {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	s.Active = append([]Operation(nil), t.state.Active...)
	s.FirstApplied = maps.Clone(t.state.FirstApplied)
	return s
}

// maxThreads bounds the thread state the library keeps (design §6.1, "Memory"). Each Tracker holds a
// thread's previous fingerprint and its active changes. Over the cap, the threads seen longest ago
// are dropped down to maxThreads - maxThreads/10, so the sort runs once for each tenth of the cap.
//
// There is no idle timeout on purpose. A keep-alive ping keeps a cache entry alive after the last
// real request, and the library learns of a ping only at the thread's next EndRequest
// (EntryFacts.LastPing). A sweep by idle time would drop a thread whose pings kept it hot, and its
// next request would lose the rescue.
const maxThreads = 10000

// Trackers holds one Tracker for each thread. It is safe for concurrent use.
// It bounds its own memory: when more than maxThreads are held, BeginRequest drops the threads seen
// longest ago. A dropped thread loses its active changes (design §11, Q13).
type Trackers struct {
	mu sync.Mutex
	m  map[string]*Tracker
	// trimmed counts the threads trim has dropped (Trimmed).
	trimmed uint64
}

// NewTrackers returns an empty set: every thread starts with no history.
func NewTrackers() *Trackers { return &Trackers{m: map[string]*Tracker{}} }

// ThreadKey is the key of a thread's Tracker: the session and the thread ID.
func ThreadKey(session string, t Thread) string { return session + "\x00" + t.ID }

// tracker returns the thread's Tracker, and makes one when there is none. at is the time of the
// request, for a new Tracker's age.
func (ts *Trackers) tracker(key string, at time.Time) *Tracker {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.trackerLocked(key, at)
}

func (ts *Trackers) trackerLocked(key string, at time.Time) *Tracker {
	t, ok := ts.m[key]
	if !ok {
		t = &Tracker{created: at}
		ts.m[key] = t
	}
	return t
}

// trim drops the threads seen longest ago when more than maxThreads are held. A thread's age is its
// previous request, else the At of the request that made its Tracker, so a late request (an At far
// before the others) makes a Tracker that is among the first to go. Equal ages drop in key order.
// A Request in flight is not affected: it holds its own copy of the state (EndRequest), and Compute
// looks the Tracker up again, so after a drop it makes a new, empty one, calculates against that
// (Result.Recomputed, phase unknown) and stores the next state there. Callers hold ts.mu.
func (ts *Trackers) trim() {
	if len(ts.m) <= maxThreads {
		return
	}
	type aged struct {
		key string
		at  time.Time
	}
	all := make([]aged, 0, len(ts.m))
	for k, t := range ts.m {
		all = append(all, aged{k, t.lastSeen()})
	}
	slices.SortFunc(all, func(a, b aged) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	})
	for _, a := range all[:len(ts.m)-(maxThreads-maxThreads/10)] {
		delete(ts.m, a.key)
		ts.trimmed++
	}
}

// Request is the record of one request. It is private to that request: two requests of one thread
// in flight each have their own (R53).
type Request struct {
	trackers *Trackers

	meta              RequestMeta
	client            Body
	clientBreakpoints []Breakpoint
	ops               []Operation // as reported, in pipeline order

	// Set by EndRequest.
	thread      Thread
	forwarded   Body
	breakpoints []Breakpoint
	// hostBreakpoints are the forwarded breakpoints as the host gave them to EndRequest. A downgrade lowers
	// breakpoints (LowerTTL, downgraded) for pricing; the TTL rule reads these, because the host's mark is a
	// fact about the body, and the downgrade is a fact about the bill.
	hostBreakpoints []Breakpoint
	facts           EntryFacts
	start           ThreadState // the thread's state when EndRequest ran; start.Version is the lock
	// observed holds the ChangeID of each change that was active in observe mode (DryRun) and that a report of this
	// request replaced: EndRequest stores the report over it, so only this record shows that the earlier request
	// did not apply the change. Set by EndRequest.
	observed map[string]bool
	// supersedes maps the ChangeID of a reported operation to the ChangeID of the active operation it
	// supersededByClaim replaced (not a DryRun one), so EndRequest can carry FirstApplied over to the new
	// ChangeID. Set by EndRequest (via withReported).
	supersedes map[string]string
	ended      bool
}

// BeginRequest opens a record that belongs to no thread yet: the thread is known only at the end of
// the pass (§6.1). Call it before the plugins, with the client body before any plugin.
func (ts *Trackers) BeginRequest(meta RequestMeta, client Body, clientBreakpoints []Breakpoint) *Request {
	ts.mu.Lock()
	ts.trim()
	ts.mu.Unlock()
	return &Request{trackers: ts, meta: meta, client: client, clientBreakpoints: clientBreakpoints}
}

// Add records one reported operation. The framework sets Operator and DryRun first.
func (r *Request) Add(op Operation) { r.ops = append(r.ops, op) }

// EndRequest names the thread, records the forwarded body, its breakpoints and the facts only the
// host knows, and takes a copy of the thread's ThreadState. Call it after the last plugin.
//
// It also stores the reported rewrite and setting operations in the ThreadState as active, with a
// Version bump (§4.6). A request can fail before the response, and then Compute never runs; the
// operator reports a change once, so the change would be lost. The fingerprint and the cache state
// change only in Compute, because they need the usage. Compute does not store the operations a
// second time: a reported operation replaces the active one with its ChangeID. When the stored list
// would not change (a retry that reports the same change), nothing is written and Version stays.
func (r *Request) EndRequest(thread Thread, forwarded Body, breakpoints []Breakpoint, facts EntryFacts) {
	r.thread = thread
	r.forwarded = forwarded
	r.breakpoints = breakpoints
	r.hostBreakpoints = breakpoints
	r.facts = facts
	r.ended = true
	t := r.trackers.tracker(ThreadKey(r.meta.Session, thread), r.meta.At)
	for {
		s := t.snapshot()
		active, changed := r.withReported(s)
		if !changed {
			r.start = s
			return
		}
		next := s
		next.Active = active
		// The request is not counted until Compute stores it, so it is request s.Requests + 1. A
		// request that fails before Compute keeps the record, and its change ages from here.
		next.FirstApplied = withFirstApplied(active, s.FirstApplied, s.Requests+1, r.supersedes)
		if t.replace(s.Version, next) {
			r.start = next
			r.start.Version = s.Version + 1
			r.start.Active = append([]Operation(nil), active...) // not the slice the Tracker holds
			return
		}
	}
}

// HeadLifetimeOneHour reports whether a cache write billed its HEAD at the one-hour tier, from
// cacheWrite (the tokens the response wrote, as the provider reports them) and cacheWrite1h (the
// subset of cacheWrite billed at the one-hour tier, never an addition to it, matching
// Usage.CacheWrite1h's own doc). On a write, this is the same test HeadTier uses (CacheWrite1h >
// 0); if this rule ever needs to change, change that one with it. A write is sequential --
// breakpoints apply from the start of the context -- so a write that mixes a one-hour breakpoint
// with a five-minute one has a one-hour HEAD and a five-minute tail: the tokens before the later
// breakpoint, which the next request that reads this entry reads first, were written at one hour
// regardless of what the tail got. So cacheWrite1h > 0 is enough, not cacheWrite1h == cacheWrite.
//
// A response that wrote nothing (cacheWrite == 0) has no tier of its own to report: it answers
// prev, the lifetime the host itself remembers from the thread's last write, or true when the
// host has no earlier write to remember (a read-only turn before any write keeps the asked
// tier). The host decides what prev means; this function only applies the rule once cacheWrite
// and cacheWrite1h are known.
//
// A host uses this, together with its own memory of the thread's last write, to decide what to
// pass [Request.LowerTTL]: HeadLifetimeOneHour(cacheWrite, cacheWrite1h, prev) == false means a
// one-hour ask billed at five minutes, so the host calls LowerTTL(5 * time.Minute).
func HeadLifetimeOneHour(cacheWrite, cacheWrite1h int, prev bool) bool {
	if cacheWrite > 0 {
		return cacheWrite1h > 0
	}
	return prev
}

// LowerTTL tells the library that the response billed a shorter cache lifetime than the request asked
// for, when the host learns it after EndRequest: a gateway that bills a 1h ask as 5m. Call it before
// Compute. It lowers EntryFacts.TTL to ttl and, for a ttl below one hour, sets every 1h breakpoint to
// 5m, in the forwarded body and in the client body alike: the library judges each part of an entry by
// the TTL of the breakpoint that wrote it, and the client body is billed through the same gateway
// (accountant#56). A ttl between 5m and 1h counts as 5m for the breakpoints, because the engine knows
// only 5m and 1h. A lower TTL can move a saving in either direction (design §4.4), so
// the host calls it only for a downgrade it has proved. The host's own breakpoint slices are not changed.
// It does nothing before EndRequest, for a ttl that is not shorter than the TTL in EntryFacts, or for a
// ttl of 0 or less: it only lowers. It leaves EntryFacts.Lifetime alone, so the host passes
// LifetimeExact for a lifetime it read from the bill.
func (r *Request) LowerTTL(ttl time.Duration) {
	if !r.ended || ttl <= 0 || ttl >= r.facts.TTL {
		return
	}
	r.facts.TTL = ttl
	if ttl >= time.Hour {
		return
	}
	r.breakpoints = lowerOneHour(r.breakpoints)
	r.clientBreakpoints = lowerOneHour(r.clientBreakpoints)
}

// lowerOneHour returns a copy of bps with every 1h breakpoint set to 5m.
func lowerOneHour(bps []Breakpoint) []Breakpoint {
	out := append([]Breakpoint(nil), bps...)
	for i := range out {
		if out[i].TTL == "1h" {
			out[i].TTL = "5m"
		}
	}
	return out
}

// withReported returns s.Active with this request's reported rewrite and setting operations in it,
// in client space (§4.3), and whether that differs from s.Active. A reported operation replaces the
// active one with its ChangeID. It also replaces an active rewrite with another ChangeID when the
// two claim the same span (supersededByClaim): a host can report one relabel under two ChangeID forms
// across requests (accountant#249), and without this the old form never ends, so both stay active
// and double the span. Any other active operation stays: whether it ended is for Compute.
//
// A supersede is driven only by this request's reported ops (claimCandidates below), never by an op
// s.Active already held and this request did not touch. Without that restriction, a state that
// already holds two ops claiming the same span (reachable only from a pre-fix build or a restored
// snapshot, never from this code's own sequential replace) would each match the other on every later
// request, even one that reports an unrelated change, and drop both: a silent loss of the claim. See
// the claimCandidates comment for the trade-off this choice makes.
//
// When a drop by supersede replaces old with a new ChangeID, and old was not a DryRun, it also
// records old's ChangeID in r.supersedes under the new one, so EndRequest can carry old's
// FirstApplied entry over: the change did not just start, and an observe-mode change should still
// look new (mirrors how an exact-ChangeID replace already keeps FirstApplied). When two old ops both
// match the same new one, r.supersedes keeps the old op with the earliest FirstApplied.
func (r *Request) withReported(s ThreadState) ([]Operation, bool) {
	reported := map[string]bool{}
	l := r.limits(s)
	for _, op := range r.ops {
		if isChange(op, l) {
			reported[op.ChangeID] = true
		}
	}
	r.observed = nil
	r.supersedes = nil
	if len(reported) == 0 {
		return nil, false
	}
	newOps := r.newCalc(s, r.items(s), Usage{}).activeOps()
	// claimCandidates is newOps restricted to the ops this request actually reported. A supersede
	// must be driven only by what this request reported, not by an op newOps merely carries over
	// from s.Active unchanged: were old matched against the full newOps, two active ops that already
	// claim the same span (accountant#249 twins -- reachable only from a state a pre-fix build left
	// behind, or a restored snapshot) would each find the other in newOps and both would be dropped,
	// losing the claim with no check to catch it when the sizes do not differ. Restricting the
	// candidates to reported ops means a request that reports an unrelated change leaves both twins
	// active instead: the claim is not lost, and if the twins' sizes differ the sum check still
	// catches the double count on a later request, which is a loud failure, not a silent one.
	var claimCandidates []Operation
	for _, op := range newOps {
		if reported[op.ChangeID] {
			claimCandidates = append(claimCandidates, op)
		}
	}
	var out []Operation
	for _, op := range s.Active {
		if reported[op.ChangeID] {
			if op.DryRun {
				if r.observed == nil {
					r.observed = map[string]bool{}
				}
				r.observed[op.ChangeID] = true
			}
			continue
		}
		if n, ok := supersededByClaim(op, claimCandidates); ok {
			if !op.DryRun {
				if r.supersedes == nil {
					r.supersedes = map[string]string{}
				}
				// When two old ops both match n (both claim n's span), keep the one with the
				// earliest FirstApplied, so the carry in withFirstApplied keeps the oldest
				// value, not whichever old op s.Active happened to hold last.
				if cur, dup := r.supersedes[n.ChangeID]; !dup || s.FirstApplied[op.ChangeID] < s.FirstApplied[cur] {
					r.supersedes[n.ChangeID] = op.ChangeID
				}
			}
			continue
		}
		out = append(out, op)
	}
	for _, op := range newOps {
		if reported[op.ChangeID] {
			out = append(out, op)
		}
	}
	return out, !reflect.DeepEqual(out, s.Active)
}

// supersededByClaim reports whether old, still active under its own ChangeID, is claimed again by one
// of newOps under another ChangeID, and that op when it is. The caller (withReported) passes only
// this request's reported ops as newOps, never an op newOps merely carries over unchanged from
// s.Active: an old op must never be matched, and so dropped, by another op nobody reported this
// request (see the comment on claimCandidates in withReported). It is scoped to KindRewrite: the same
// Kind, the same Operator, the same span (At, Spans, SizeBefore, SizeAfter), the same BeforeHash and
// AfterHash, and the same SetsTTL (accountant#249). A reported op with a different ChangeID normally
// leaves old active until an end rule fires (a size mismatch or a lost mark); this closes the one
// case where a host reports the identical relabel again under a new ChangeID form, so the old and the
// new claim would otherwise both count the same bytes and fail the sum check.
//
// Only KindRewrite is in scope. A setting (KindSetting, the other kind EndRequest keeps active,
// state.go, isChange) carries its identity in Settings, which this match does not read: At,
// SizeBefore, SizeAfter, the hashes and SetsTTL are always their zero value for a setting (it has no
// position or bytes of its own), so every setting of one Operator would match every other. Excluding
// KindSetting here is not a loss for accountant#249, which is a relabel (a rewrite that only sets
// SetsTTL).
//
// The match also requires len(Spans) and each Span (Section, From, To, SizeBefore, SizeAfter) to be
// equal, as storedCopy (used for the sum-check bounds) requires of a report that is the stored copy
// of an active op. Without it, two rewrites with equal op-level totals but a different span split
// (the bytes moved between spans of one section) would match and replace each other, even though they
// price differently and the sum check, which sums by section, would not catch it.
//
// The match requires BeforeHash and AfterHash to be equal, including when both are 0 (not set): two
// unrelated changes that both leave the hashes unset could in principle match on the rest, but they
// would also need the same Operator, position, spans and before/after sizes, which in practice means
// the same change. Treating an unset hash as a wildcard would widen that risk for no known benefit, so
// this requires the literal values to be equal, not treats either as a wildcard.
func supersededByClaim(old Operation, newOps []Operation) (Operation, bool) {
	if old.Kind != KindRewrite {
		return Operation{}, false
	}
	for _, n := range newOps {
		if n.ChangeID == old.ChangeID {
			continue
		}
		if n.Kind == old.Kind && n.Operator == old.Operator && n.At == old.At &&
			n.SizeBefore == old.SizeBefore && n.SizeAfter == old.SizeAfter &&
			n.BeforeHash == old.BeforeHash && n.AfterHash == old.AfterHash && n.SetsTTL == old.SetsTTL &&
			slices.Equal(n.Spans, old.Spans) && sameMessageSplice(n.MessageSplice, old.MessageSplice) {
			return n, true
		}
	}
	return Operation{}, false
}

// sameMessageSplice reports whether a and b are both nil, or both non-nil and equal by value
// (At, Removed, Inserted). supersededByClaim uses it so a rewrite that is also a message-list
// splice does not match one with the same span but different splice geometry (a different number
// of items removed or inserted at the point the splice touches).
func sameMessageSplice(a, b *MessageSplice) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// replace stores next only if the state is still at version, and gives it version + 1 (R53).
func (t *Tracker) replace(version uint64, next ThreadState) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.Version != version {
		return false
	}
	next.Version = version + 1
	t.state = next
	return true
}

// seededFromParent returns s, or, for a thread that has no previous request and names a Parent, a copy
// that starts from the parent's fingerprint and cache state (design §5.2), and true. A fork reads the
// entry its parent wrote, so it is not a first turn. It reads the parent's Tracker as it is at this
// call (spec R26, R54). It seeds only when all of these hold, so a seed can only give a hot phase:
//   - the fork's At is not before the parent's last request, and the gap is within the TTL;
//   - the fork's forwarded body keeps the parent's whole cached extent (equal hashes up to it);
//   - the fork uses the parent's model and the parent's cache scope (RequestMeta.CacheScope):
//     the two must name the same provider cache, not only the same model (accountant#262 follow-up).
//
// Otherwise the thread stays unknown, and a read in the usage still makes it hot. The active operations
// are not inherited.
func (r *Request) seededFromParent(s ThreadState) (ThreadState, bool) {
	if s.PrevPrint != nil || r.thread.Parent == "" || r.thread.Parent == r.thread.ID || r.facts.TTL <= 0 {
		return s, false
	}
	r.trackers.mu.Lock()
	pt := r.trackers.m[ThreadKey(r.meta.Session, Thread{ID: r.thread.Parent})]
	r.trackers.mu.Unlock()
	if pt == nil {
		return s, false
	}
	ps := pt.snapshot()
	p := ps.PrevPrint
	if p == nil || ps.Cache.Extent == nil {
		return s, false
	}
	pScope, pModel := p.cacheID()
	curScope, curModel := r.meta.cacheID()
	if pModel != curModel || cacheScopesDiffer(pScope, curScope) {
		return s, false
	}
	ttl := ps.Cache.EntryTTL // the parent's entry lives as long as the parent wrote it for
	if ttl <= 0 {
		ttl = r.facts.TTL
	}
	if ps.Cache.Extent != nil { // the longest part decides, as in phaseAndBoundary: a 1h head outlives a 5m tail
		for _, sg := range entrySegs(ps, ttl) {
			ttl = max(ttl, sg.ttl)
		}
	}
	if gap := r.meta.At.Sub(p.At); gap < 0 || gap > ttl {
		return s, false
	}
	i, ok := p.Forwarded.flat(*ps.Cache.Extent)
	if !ok || firstDiff(p.Forwarded, r.forwarded) <= i {
		return s, false
	}
	s.PrevPrint, s.Cache = p, ps.Cache
	return s, true
}
