package record

import (
	"bytes"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/rossoctl/accountant"
	"github.com/rossoctl/accountant/host/skip"
	"github.com/rossoctl/accountant/host/thinkcount"
	"github.com/rossoctl/accountant/host/wire"
)

// ReasonComputePanicked is the PriceOut.NoResult a request gets when the library panicked while it
// priced the request. It is a host reason, not a skip.Reason: a panic is the result of the Compute
// call, not a fact known before it (see skip's doc comment, and ComputeSafe).
const ReasonComputePanicked = "compute_panicked"

// Usage is what one response billed, in tokens.
type Usage struct {
	FreshInput, CacheRead, CacheWrite, CacheWrite1h int64
}

// Accountant is the usage in the library's type. It is the one conversion: every host site that
// builds an accountant.Usage from a billed usage calls it.
func (u Usage) Accountant() accountant.Usage {
	return accountant.Usage{Input: int(u.FreshInput), CacheRead: int(u.CacheRead),
		CacheWrite: int(u.CacheWrite), CacheWrite1h: int(u.CacheWrite1h)}
}

// Recorder runs the accountant calls around one request. It holds the one accountant.Trackers of a
// host, so a thread's state lives there between requests, plus the three bounded stores of this
// package and the thinking-count table. A host builds one with NewRecorder and calls Begin, End and
// Price for each request. It keeps no files, logs or metrics of its own; a host wires those around
// it.
//
// The Recorder knows no host concept. It takes the thread id the library sees ("main" for the first
// thread); a host maps its own primary-thread name onto it before it calls Begin, End or ThreadOf,
// because that mapping depends on the host's own thread identifiers (see the package doc and
// PingKey).
type Recorder struct {
	// Trackers holds each thread's state. Exported so a host test can break it on purpose.
	Trackers *accountant.Trackers
	// Siblings holds each thread's last forwarded body, for accountant.EntryFacts.SharedWarm.
	Siblings *SiblingStore
	// Tiers is the tier each thread's last write was billed at, for the host's downgraded-TTL rule.
	Tiers *TierStore
	// Thinking holds the token count of each thinking block a response made, by its signature's key,
	// so a block the client sends back is priced at its own count (accountant design D16). Saved with
	// the host's state.
	Thinking *thinkcount.Table
	// Clients holds the hash of each open request's client body, by request, from Begin to End.
	Clients sync.Map // *accountant.Request -> clientHash
	// TrackRequests turns on the per-request state: from End until Price or Drop, the Recorder keeps
	// each request's forwarded body, thread, facts and sibling ref. With it on, Drop and a Price with a
	// rejected status call Siblings.Forget for the request, Price lets the usage overrule a sibling
	// credit the request disproves (see overruleSibling), and RatioFor and RatioTextFor have the body
	// they read. LowerTTL runs with it off too; only its Siblings.LowerOneHour call is skipped. Off
	// (the default), none of the rest runs and the Recorder behaves as before.
	// Set it before the first Begin.
	TrackRequests bool
	// OnEnd, when set, is called with each record after End. Tests only.
	OnEnd func(*accountant.Request, EndRecord)

	// open holds the state of each ended request while TrackRequests is set.
	open sync.Map // *accountant.Request -> openRequest

	// rescueFactsMissing counts a request that passed the gate (see Price), followed keep-alive
	// pings, and found no ping facts for its thread -- whether it then priced or panicked. A
	// request the gate stops first (rejected, unplaced, multi-round) keeps its facts for the next
	// one and never reaches this counter.
	rescueFactsMissing atomic.Int64
}

// NewRecorder returns a Recorder with empty state.
func NewRecorder() *Recorder {
	return &Recorder{Trackers: accountant.NewTrackers(), Siblings: NewSiblingStore(), Tiers: NewTierStore(),
		Thinking: thinkcount.NewTable(0)}
}

// RecordThinking stores the thinking counts of one billed response. Nil-safe.
func (s *Recorder) RecordThinking(r thinkcount.Response) {
	if s != nil {
		s.Thinking.Record(r)
	}
}

// NoteRescueFactsMissing counts one priced request that followed pings and found no ping facts. Nil-safe.
func (s *Recorder) NoteRescueFactsMissing() {
	if s != nil {
		s.rescueFactsMissing.Add(1)
	}
}

// RescueFactsMissing is the count NoteRescueFactsMissing keeps. Nil-safe.
func (s *Recorder) RescueFactsMissing() int64 {
	if s == nil {
		return 0
	}
	return s.rescueFactsMissing.Load()
}

// parse reads a request body with the thinking counts the Recorder keeps (design D16). An invalid
// body gives an empty accountant.Body, the same as a body with no messages, and the error
// wire.ParseCounted gave. End always drops it, because a request the proxy forwarded still ends and
// must be recorded; Begin drops it too, BeginErr gives it to the caller.
func (s *Recorder) parse(raw []byte) (accountant.Body, []accountant.Breakpoint, error) {
	return wire.ParseCounted(raw, s.Thinking.Lookup)
}

// clientHash is what Begin built from the client body, kept until End so a request that was
// forwarded unchanged does not hash the same bytes again. Hashing a 600 KB body costs 3 to 4 ms.
type clientHash struct {
	meta accountant.RequestMeta // the library keeps its record private, so End reads the meta from here
	raw  []byte
	body accountant.Body
	bps  []accountant.Breakpoint
}

// EndRecord is what End gave accountant.Request.EndRequest. The library keeps its record in
// unexported fields, so a test that checks the bodies the library saw reads them here. Sibling is
// the reference End's own SiblingStore.Enter call returned, so a host can later call
// Siblings.Forget(rec.Sibling) (a rejected response) or Siblings.LowerOneHour(rec.Sibling) (its own
// usage showed a lower tier than this entry asked for) -- before it calls Compute for the request
// the correction is about. SharedWarm is the same credit End passed into EntryFacts.SharedWarm --
// nil when Enter's want gate found no ping facts, or found no live sibling even when it looked.
//
// Thread and Facts are exactly what End passed to accountant.Request.EndRequest (Facts.SharedWarm
// already resolved from Siblings.Enter). A host whose own usage disproves a fact End guessed at --
// the one case today is a SharedWarm credit a sibling's body matched but the response's real usage
// shows was not actually read from cache -- corrects it by calling
// req.EndRequest(rec.Thread, rec.Forwarded, rec.Breakpoints, correctedFacts) again, with one field of
// rec.Facts changed, before it calls Compute or Price for the request the correction is about. With
// Recorder.TrackRequests on, Price does this SharedWarm correction itself (overruleSibling).
// EndRequest is safe to call twice this way, PROVIDED the host calls Add for every reported
// operation before the first EndRequest and does not call Add again before the second: with the
// same ops reported both times, the second call's active-operation bookkeeping is unchanged, so
// nothing is counted again; only the facts (and so what Compute prices) change.
//
// Sibling is this request's own entry in the sibling store (what End's Enter call registered this
// request as, for another thread's later request to match against) -- not the other thread's entry
// that earned the wrong SharedWarm credit here. A SharedWarm correction does not need Sibling at
// all, since Compute never reads the store; call Siblings.Forget(rec.Sibling) or
// Siblings.LowerOneHour(rec.Sibling) only when this request's own usage also disproves what ITS
// entry promises a later sibling (a rejected response, a lower billed tier) -- a stale entry on the
// OTHER thread, the one whose SharedWarm is being corrected here, is fixed by that thread's own
// Sibling reference, from its own EndRecord.
type EndRecord struct {
	Client, Forwarded accountant.Body
	Breakpoints       []accountant.Breakpoint
	Thread            accountant.Thread
	Facts             accountant.EntryFacts
	Sibling           SiblingRef
	SharedWarm        *accountant.Position
}

// Drop forgets the client hash of a request that will never end: a panic between Begin and End makes
// the host send the original body, and End is the only other place that removes the entry. Nil-safe.
func (s *Recorder) Drop(req *accountant.Request) {
	if s != nil && req != nil {
		s.Clients.Delete(req)
		// A request that ends here without a Price got no usage: it did not write the cache, so the
		// sibling store forgets it. Price releases the state first for a priced request, so this does
		// nothing for it.
		if o, ok := s.release(req); ok {
			s.Siblings.Forget(o.ref)
		}
	}
}

// Begin opens the request record with the client body, before any component ran. The Trackers bound
// their own memory (accountant design §6.1, Memory), so there is nothing to sweep here. An invalid
// client body gives an empty accountant.Body; Begin drops the parse error, the same as parse always
// has. A host that must know about the error calls BeginErr instead.
func (s *Recorder) Begin(meta accountant.RequestMeta, client []byte) *accountant.Request {
	req, _ := s.BeginErr(meta, client)
	return req
}

// BeginErr is Begin, and also returns the client body's parse error: wire.ParseCounted's one error,
// the body is not valid JSON. It still opens the record and stores the empty-body fallback even when
// err is non-nil -- parse already made that fallback, the same one Begin uses, so a caller that
// ignores err keeps Begin's exact behavior.
//
// A host that wants the stricter rule -- no record at all for an invalid body, so a later
// forwarded body is never diffed against an empty "before" and reported as all-fresh -- checks err
// itself: on a non-nil err, call Drop(req) to remove the client hash this call stored, and do not
// call End or Price on req. The Request this call returns is then unused and can be discarded; it
// holds no thread state (BeginRequest opens no thread), so leaving it unused costs nothing beyond
// the one allocation already made.
func (s *Recorder) BeginErr(meta accountant.RequestMeta, client []byte) (*accountant.Request, error) {
	body, bps, err := s.parse(client)
	req := s.Trackers.BeginRequest(meta, body, bps)
	s.Clients.Store(req, clientHash{meta: meta, raw: client, body: body, bps: bps})
	return req, err
}

// End records the operations, then the thread and the forwarded body. Every op is added, replays
// included: the library replaces an active change by the reported op with the same ChangeID, so a
// change is priced once and unique_change never fires. Skipping a replay here would lose the op
// whenever Compute ends the change on this request.
func (s *Recorder) End(req *accountant.Request, th accountant.Thread, forwarded []byte, ops []accountant.Operation, facts accountant.EntryFacts) EndRecord {
	for _, op := range ops {
		req.Add(op)
	}
	var fwd accountant.Body
	var bps []accountant.Breakpoint
	var client accountant.Body
	var meta accountant.RequestMeta
	if v, ok := s.Clients.LoadAndDelete(req); ok {
		client, meta = v.(clientHash).body, v.(clientHash).meta
		if bytes.Equal(v.(clientHash).raw, forwarded) {
			fwd, bps = client, v.(clientHash).bps
		} else {
			fwd, bps, _ = s.parse(forwarded)
		}
	} else {
		fwd, bps, _ = s.parse(forwarded)
	}
	// want is true only when a keep-alive ping kept this thread's entry alive: facts.PingWindow is
	// non-empty exactly when a host's PingFacts.Apply ran before End, which also sets LastPing --
	// the one condition Compute's own rescue (internal/engine/compute.go) requires to read
	// SharedWarm at all. A request with no ping prices the same whether SharedWarm is set or nil;
	// the gate exists for parity with a host's own pre-move keep-alive logic (SiblingStore.Enter's
	// own doc comment) and so the shared_warm telemetry attribute (events/cacheacct.go) is not
	// reported for a request that could never have earned it.
	pos, ref := s.Siblings.Enter(meta, th.ID, facts.TTL, fwd, bps, facts.PingWindow != "")
	facts.SharedWarm = pos
	req.EndRequest(th, fwd, bps, facts)
	s.keep(req, openRequest{forwarded: fwd, thread: th, bps: bps, facts: facts, ref: ref, at: meta.At})
	rec := EndRecord{Client: client, Forwarded: fwd, Breakpoints: bps, Thread: th, Facts: facts, Sibling: ref, SharedWarm: pos}
	if s.OnEnd != nil {
		s.OnEnd(req, rec)
	}
	return rec
}

// ThreadOf is the library thread for a thread id and, when the thread continues another by content,
// its parent. A continuing thread starts with no state of its own: accountant carries Thread.Parent
// and does not read it (design §4.1). The ids are the ones the library sees; a host maps its own
// primary-thread name onto "main" before it calls this (see the package doc).
func ThreadOf(id string, parent string, hasParent bool) accountant.Thread {
	t := accountant.Thread{ID: id}
	if hasParent {
		t.Parent = parent
	}
	return t
}

// Compute prices the request. It stores the new ThreadState (so a shadow run still advances it).
func (s *Recorder) Compute(req *accountant.Request, u Usage) accountant.Result {
	return req.Compute(u.Accountant())
}

// ComputeSafe is Compute for the request path. The library asks the host to wrap Compute, and the
// rule is to fail open: a panic here would unwind through the host's finish and lose the log line
// and the dashboard row of a request that was already forwarded. It reports ok=false instead, the
// request is recorded with no saving (the host falls back with ReasonComputePanicked), and the panic
// is logged. Tests call Compute, so a panic still fails them.
func (s *Recorder) ComputeSafe(req *accountant.Request, u Usage) (res accountant.Result, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("accountant: Compute panicked; the request is recorded with no saving", "panic", r)
			res, ok = accountant.Result{}, false
		}
	}()
	return s.Compute(req, u), true
}

// PriceIn is what Price needs of one finished request.
type PriceIn struct {
	Status, Rounds int
	// NoResult is the reason an earlier step gave for booking no figure (a body rewrite that could not
	// be placed, skip.ReasonDeferralUnplaced). "" if none.
	NoResult string
	Usage    Usage
	// BeforeCompute, when set, runs once, just before the library prices the request and only when it
	// will. A host uses it to set the entry's billed tier on its facts, which Compute reads.
	BeforeCompute func()
	// AfterCompute, when set, runs once with the result, right after the library priced the request and
	// before the rescue counter and the ping-facts drop. It does not run when the request books no
	// figure. A host books the result here (event, metrics), so those side effects keep their order.
	AfterCompute func(accountant.Result)
	// Session and Thread are the ping store's key. KaPings is how many pings went out in the gap this
	// request ended. PingWindow is the window of the ping facts the request read when it opened, "" if
	// it read none.
	Session, Thread string
	KaPings         int
	PingWindow      string
	Pings           *PingStore
}

// PriceOut is what Price decided. NoResult is PriceIn.NoResult, or the reason the request books no
// figure.
type PriceOut struct {
	Result   accountant.Result
	Priced   bool // Result is set
	NoResult string
	// SharedWarmOverruled is true when the request's own usage disproved a SharedWarm credit End
	// gave it (overruleSibling): the request wrote part of the prefix a sibling claimed to have kept
	// warm for it, so Price cleared the credit before Compute priced the request. A host that
	// captured EndRecord.Facts at End time -- for example to report cache.shared_warm.* in an event
	// -- must clear SharedWarm in its own copy when this is true, because Compute did not price that
	// credit (accountant#235).
	SharedWarmOverruled bool
}

// Price prices one finished request, or says why it books no figure. It gates on the structural
// reasons that remain once a record is open (gate below): a rejected status, a body rewrite that
// could not be placed, several upstream rounds, and a panic in the library. It also counts a request
// that followed pings but found no ping facts, and spends the ping facts it read: they belong to the
// next priced request only.
func (s *Recorder) Price(req *accountant.Request, in PriceIn) PriceOut {
	out := PriceOut{NoResult: in.NoResult}
	// The state served BeforeCompute (RatioFor, LowerTTL) and the overrule; nothing reads it after Price.
	open, tracked := s.open.Load(req)
	defer s.open.Delete(req)
	if why, compute := gate(in.Status, in.Rounds, in.NoResult); !compute {
		if tracked && skip.Rejected(in.Status) { // a refused request wrote nothing: it is no sibling
			s.Siblings.Forget(open.(openRequest).ref)
		}
		out.NoResult = why
		return out
	}
	if tracked {
		out.SharedWarmOverruled = s.overruleSibling(req, open.(openRequest), in.Usage)
	}
	if in.BeforeCompute != nil {
		in.BeforeCompute()
	}
	if res, ok := s.ComputeSafe(req, in.Usage); ok {
		out.Result, out.Priced = res, true
		if in.AfterCompute != nil {
			in.AfterCompute(res)
		}
		// The ping facts were read for this request; now that it is priced they are spent. A request
		// that panics books no figure, so PingStore's own rule applies: it leaves them for the next one.
		in.Pings.Drop(PingKey(in.Session, in.Thread), in.PingWindow)
	} else {
		out.NoResult = ReasonComputePanicked
	}
	// Pings went out in the gap this request ended, yet no ping facts were found for its thread: the
	// credit for them is lost. Count it, so a host that does not wire the ping side shows.
	if in.KaPings > 0 && in.PingWindow == "" {
		s.NoteRescueFactsMissing()
	}
	return out
}

// gate repeats the structural rule that remains for a finished request that already opened a record:
// price it (compute true), or the reason it books no figure (compute false). It is the last three
// tests of skip.Reason, in the same order, and reuses skip.Rejected and skip's reason strings:
//
//  1. a rejected status (the provider billed none of the request), which replaces the earlier reason;
//  2. a body rewrite that could not be placed (skip.ReasonDeferralUnplaced), set by an earlier step;
//  3. more than one upstream round (one usage does not describe one forwarded body).
//
// It does NOT call skip.Reason, for three reasons. First, skip.Reason also tests whether there is a
// session and whether the provider holds the prompt history; by the time Price runs, Begin opened the
// record, so a session exists and server-held history was already decided upstream -- both are moot
// here. Second, skip.Reason's multi-round branch returns "upstream_rounds=N"; Price leaves the earlier
// reason unchanged for a multi-round request, and a later host step names the round count. Third, a
// panic is a host reason (ComputeSafe), not a skip.Input fact.
func gate(status, rounds int, noResult string) (reason string, compute bool) {
	switch {
	case skip.Rejected(status):
		return skip.ReasonRejectedStatus, false
	case noResult == skip.ReasonDeferralUnplaced:
		return noResult, false
	case rounds > 1:
		return noResult, false
	}
	return noResult, true
}
