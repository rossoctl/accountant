package record

import (
	"time"

	"github.com/rossoctl/accountant"
	"github.com/rossoctl/accountant/host/providerfacts"
)

// BaseTTL is the 5-minute cache lifetime, from providerfacts.
const BaseTTL = providerfacts.AnthropicTTL5m

// sharedWriteMargin is the allowance for the byte-to-token estimate of the shared prefix, as a
// divisor: the reader must have read less than the prefix by more than 1/16 of it to count as having
// written it. Clearing the sibling credit RAISES the saving, so a wrong clear books too much, and a
// wrong keep books too little. The margin biases to keep the credit, the safe direction.
const sharedWriteMargin = 16

// openRequest is what End keeps for Price, from End until Price or Drop, when Recorder.TrackRequests
// is set. It holds hashes, sizes, times and the parsed forwarded body the library already holds.
type openRequest struct {
	forwarded accountant.Body
	thread    accountant.Thread
	bps       []accountant.Breakpoint
	facts     accountant.EntryFacts
	ref       SiblingRef
	at        time.Time // the request's own time (meta.At), for the tier store's trim
}

// OpenRequests is the number of requests End kept state for that Price or Drop has not yet released.
// It is 0 when TrackRequests is off. A test uses it to check that nothing leaks. Nil-safe.
func (s *Recorder) OpenRequests() (n int) {
	if s == nil {
		return 0
	}
	s.open.Range(func(any, any) bool { n++; return true })
	return n
}

// keep stores the state of an ended request, when TrackRequests is set.
func (s *Recorder) keep(req *accountant.Request, o openRequest) {
	if s.TrackRequests {
		s.open.Store(req, o)
	}
}

// release removes the state of a request. It returns the state, when there was any.
func (s *Recorder) release(req *accountant.Request) (openRequest, bool) {
	v, ok := s.open.LoadAndDelete(req)
	if !ok {
		return openRequest{}, false
	}
	return v.(openRequest), true
}

// BilledTTL decides the entry TTL after the response, when a gateway billed a lower tier than the
// request asked for (1 hour). It returns lower=true when the caller must set the facts' TTL to
// BaseTTL and lower the TTL of every 1-hour breakpoint of the record with it. It also teaches tiers
// the tier of this write.
//
// The rule is accountant.HeadLifetimeOneHour: a write lives 1 hour when any token of it was billed
// at 1 hour. A turn that wrote nothing bills none and keeps the thread's last billed tier. A thread
// with no earlier write has none to keep, so the asked tier stands. Only an exact lifetime has a TTL
// that can be lowered. key is the thread's PingKey. at is the request's own time: tiers trims by it.
func BilledTTL(tiers *TierStore, key string, f accountant.EntryFacts, cacheWrite, cacheWrite1h int64, at time.Time) (lower bool) {
	if f.Lifetime != accountant.LifetimeExact {
		return false
	}
	if f.TTL <= BaseTTL {
		// The ask was already at or below the 5-minute tier, so there is no 1-hour TTL to lower: lower
		// stays false, as it always has here. But the entry TTL is 5m even for a mixed write (a 1h
		// head, a 5m tail: providerfacts.For gives TTL 1h only when every breakpoint asks it), so a
		// write here can still bill its HEAD at 1h, and that still has to reach tiers: without this,
		// a later 1h-ask read-only turn on the same thread keeps reading a stale tier from an earlier
		// write (accountant#234). cacheWrite1h > 0 is HeadLifetimeOneHour's own write-side test.
		if cacheWrite > 0 {
			tiers.Set(key, cacheWrite1h > 0, at)
		}
		return false
	}
	prev, known := tiers.Get(key)
	if !known {
		prev = true // no earlier write: the asked tier stands on a read-only turn
	}
	oneHour := accountant.HeadLifetimeOneHour(int(cacheWrite), int(cacheWrite1h), prev)
	if cacheWrite > 0 || oneHour {
		tiers.Set(key, oneHour, at) // a write, or a read-only turn on a 1h tier, stores it; a read-only turn on 5m leaves it
	}
	return !oneHour
}

// LowerTTL sets the entry TTL to the tier the response billed, when a gateway billed a lower tier
// than the request asked for, and returns the facts. It applies BilledTTL to Tiers, lowers the
// request with Request.LowerTTL, and lowers the request's entry in Siblings (LowerOneHour) when
// TrackRequests kept it. key is the thread's PingKey. It runs after the usage arrives and before
// Compute, which reads the facts' TTL. A host calls it only after Price starts (inside BeforeCompute):
// when the overrule fires, its second EndRequest passes the breakpoints as they were at End, so a
// lowering made before Price is lost. Nil-safe: a nil request changes nothing.
func (s *Recorder) LowerTTL(req *accountant.Request, key string, f accountant.EntryFacts, cacheWrite, cacheWrite1h int64) accountant.EntryFacts {
	if s == nil || req == nil {
		return f
	}
	var at time.Time // a request with no End state has no time; the tier store then trims it first
	o, tracked := s.open.Load(req)
	if tracked {
		at = o.(openRequest).at
	}
	if BilledTTL(s.Tiers, key, f, cacheWrite, cacheWrite1h, at) {
		f.TTL = BaseTTL
		req.LowerTTL(BaseTTL)
		if tracked {
			s.Siblings.LowerOneHour(o.(openRequest).ref)
		}
	}
	return f
}

// RatioFor is the request ratio of an ended request, before Compute: the provider's billed tokens of
// the forwarded text (accountant.NewRatio), the same ratio Compute builds. A host uses it to convert
// the bytes of a cost it reports as an operation, so the operation and the figure share one ratio. It
// is nil when TrackRequests kept no forwarded body for the request, the usage bills nothing, or the
// ratio is out of range (accountant check 9): the host keeps its own fallback. Nil-safe.
func (s *Recorder) RatioFor(req *accountant.Request, u Usage) *accountant.Ratio {
	if s == nil || req == nil {
		return nil
	}
	v, ok := s.open.Load(req)
	if !ok {
		return nil
	}
	return ratioOf(v.(openRequest).forwarded, u)
}

func ratioOf(fwd accountant.Body, u Usage) *accountant.Ratio {
	a := u.Accountant()
	billed := a.Input + a.CacheRead + a.CacheWrite
	if billed <= 0 {
		return nil
	}
	r := accountant.NewRatio(billed, fwd)
	if !r.InRange() {
		return nil // Compute would refuse this ratio (check 9) and set no Result.Ratio
	}
	return &r
}

// RatioTextFor is the text counts of the request ratio that a thread keeps for its next turn: the
// provider's billed tokens of the forwarded text, and its bytes. It is the rule for which ratio a
// thread keeps, so a host only calls it. It returns 0, 0 (keep none) when the request books no figure
// (a rejected status, or several upstream rounds, where the body is the first round's and the usage
// is the last's), when RatioFor has no ratio, or when the ratio is capped (its text ratio is a
// floor). It takes no NoResult reason: Price's earlier-step reasons (an unplaced rewrite) are the
// host's to check. Nil-safe.
func (s *Recorder) RatioTextFor(req *accountant.Request, u Usage, status, rounds int) (tokens, bytes int) {
	if _, compute := gate(status, rounds, ""); !compute {
		return 0, 0
	}
	return ratioTextOf(s.RatioFor(req, u))
}

// RatioTextOf is the text counts of the request ratio res was priced with: the provider's billed
// tokens of the forwarded text, and its bytes. It returns 0, 0 when res has no ratio (nothing was
// priced, or the ratio was out of range) or the ratio is capped (its text ratio is then only a
// floor). It applies none of RatioTextFor's own status/rounds gate: a caller that computes outside
// Price checks that itself. A host that keeps no Recorder with TrackRequests calls it directly on
// the Result Compute returned, instead of RatioTextFor's own open-request lookup.
func RatioTextOf(res accountant.Result) (tokens, bytes int) {
	return ratioTextOf(res.Ratio)
}

func ratioTextOf(r *accountant.Ratio) (tokens, bytes int) {
	if r == nil || r.Capped() {
		return 0, 0
	}
	return r.Text()
}

// overruleSibling lets the usage overrule the sibling store. The store said a sibling kept a prefix
// of the request warm (EntryFacts.SharedWarm), and the library takes that prefix off the ping rescue.
// If the response shows that the request WROTE part of that prefix (it read less of it than the
// prefix holds), the sibling's write was not readable to it (the two started almost together) and the
// request paid for the prefix itself. Then the sibling reduces nothing: SharedWarm is cleared and the
// library gets the request again, with the same thread, body, breakpoints and facts. It runs before
// the host's BeforeCompute, which lowers the TTL on the record. EndRequest takes a new copy of the
// thread's state, which is the state at this call, and the replace is guarded by its version as before.
// fired is true when the credit was cleared this way: Price passes it on as PriceOut.SharedWarmOverruled,
// because the open state this clears is the only place SharedWarm's correction is visible -- a host
// that captured EndRecord.Facts at End time has no other way to learn its own copy is now stale
// (accountant#235).
func (s *Recorder) overruleSibling(req *accountant.Request, o openRequest, u Usage) (fired bool) {
	if o.facts.SharedWarm == nil || u.CacheWrite <= 0 {
		return false
	}
	shared, ok := sharedTokens(o, u)
	if !ok || u.CacheRead >= shared-shared/sharedWriteMargin {
		return false
	}
	o.facts.SharedWarm = nil
	req.EndRequest(o.thread, o.forwarded, o.bps, o.facts)
	return true
}

// sharedTokens is the size, in billed tokens, of the prefix the sibling credit covers. ok is false
// when the credit has no place in the body or the usage gives no ratio.
func sharedTokens(o openRequest, u Usage) (tokens int64, ok bool) {
	w, fwd := o.facts.SharedWarm, o.forwarded
	if w == nil {
		return 0, false
	}
	ratio := ratioOf(fwd, u)
	if ratio == nil {
		return 0, false
	}
	var idx int
	switch w.Section {
	case accountant.SectionTools:
		idx = 0
	case accountant.SectionSystem:
		idx = 1
	case accountant.SectionMessages:
		idx = 2
	default:
		return 0, false
	}
	last := fwd.Start[idx] + w.Index
	if w.Index < 0 || last >= len(fwd.Pos) {
		return 0, false
	}
	// text leaves out the media and the opaque bytes, so shared is below the billed tokens of the
	// prefix. That biases the overrule to "keep the credit" (the safe direction).
	text := 0
	for _, p := range fwd.Pos[:last+1] {
		text += int(p.Bytes - p.Media - p.Opaque)
	}
	// On a small prefix, shared/16 can be smaller than one 128-token read step, so a warm read short by
	// one step can be judged a miss. A false clear then books the whole rescue, min(ping read,
	// CacheRead), not one read step.
	return int64(ratio.Tokens(text)), true
}
