package record

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

func sharedBody(msgs ...string) accountant.Body {
	var m [][]byte
	for _, s := range msgs {
		m = append(m, []byte(s))
	}
	return accountant.NewBody(nil, [][]byte{[]byte("sys")}, m)
}

func bpAt(sec accountant.Section, i int) []accountant.Breakpoint {
	return []accountant.Breakpoint{{Pos: accountant.Position{Section: sec, Index: i}, TTL: "5m"}}
}

// meta is a RequestMeta with just the fields SiblingStore reads.
func meta(session string, at time.Time) accountant.RequestMeta {
	return accountant.RequestMeta{Session: session, At: at}
}

func TestSharedWarm(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	ttl := 5 * time.Minute
	sys0 := accountant.Position{Section: accountant.SectionSystem, Index: 0}
	msg1 := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	for _, tc := range []struct {
		name    string
		sibAt   time.Duration
		sibBody accountant.Body
		sibBPs  []accountant.Breakpoint
		sibID   string
		want    *accountant.Position
	}{
		{"a sibling shares the system block", time.Minute, sharedBody("x"), bpAt(accountant.SectionSystem, 0), "sub", &sys0},
		{"a sibling shares two messages", time.Minute, sharedBody("a", "b", "z"), bpAt(accountant.SectionMessages, 1), "sub", &msg1},
		// A sibling with no breakpoint (automatic prefix caching) kept the whole shared prefix warm,
		// as the library's rule says (accountant design §5.1). A missing breakpoint must not credit
		// nothing.
		{"a sibling without breakpoints kept the shared prefix", time.Minute, sharedBody("a", "b", "z"), nil, "sub", &msg1},
		{"the sibling's mark is past the shared prefix", time.Minute, sharedBody("a", "z"), bpAt(accountant.SectionMessages, 1), "sub", nil},
		{"the sibling is older than its own ttl", -time.Minute, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), "sub", nil},
		{"the same thread is not a sibling", time.Minute, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), "main", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSiblingStore()
			sibAt := t0.Add(tc.sibAt)
			if tc.sibAt < 0 {
				sibAt = t0.Add(-ttl - time.Minute)
			}
			_ = s.SharedWarm(meta("s1", sibAt), tc.sibID, ttl, tc.sibBody, tc.sibBPs, true)
			at := t0.Add(2 * time.Minute)
			got := s.SharedWarm(meta("s1", at), "main", ttl, sharedBody("a", "b", "c"), bpAt(accountant.SectionMessages, 2), true)
			switch {
			case tc.want == nil && got != nil:
				t.Fatalf("SharedWarm %+v, want nil", *got)
			case tc.want != nil && (got == nil || *got != *tc.want):
				t.Fatalf("SharedWarm %v, want %+v", got, *tc.want)
			}
		})
	}
}

// A 1-hour breakpoint lives an hour regardless of a later reader's own (shorter) ttl: the sibling's
// OWN lifetime governs, not the reader's (R54, "own lifetime").
func TestSharedWarmOneHourBreakpointOutlivesReaderTTL(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	bps := []accountant.Breakpoint{{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 1}, TTL: "1h"}}
	// The sibling asked for 1h; 40 minutes later a reader with only a 5m ttl of its own still sees it.
	_ = s.SharedWarm(meta("s1", t0), "sib", time.Hour, sharedBody("a", "b", "z"), bps, true)
	at := t0.Add(40 * time.Minute)
	got := s.SharedWarm(meta("s1", at), "main", 5*time.Minute, sharedBody("a", "b", "c"), nil, true)
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	if got == nil || *got != want {
		t.Fatalf("SharedWarm = %v, want %+v (the sibling's own 1h lifetime, not the reader's 5m)", got, want)
	}

	// Same rule the other way: the sibling's OWN entry ttl is 5m (not 1h), but its breakpoint is
	// explicitly marked "1h" -- bpLife must use the breakpoint's own TTL string, not just whatever
	// the sibling wrote as its entry ttl. At 40 minutes (past the entry's 5m ttl, well inside the
	// breakpoint's 1h), it must still be live.
	s2 := NewSiblingStore()
	_ = s2.SharedWarm(meta("s1", t0), "sib", 5*time.Minute, sharedBody("a", "b", "z"), bps, true)
	got2 := s2.SharedWarm(meta("s1", at), "main", 5*time.Minute, sharedBody("a", "b", "c"), nil, true)
	if got2 == nil || *got2 != want {
		t.Fatalf("SharedWarm = %v, want %+v (the breakpoint's own 1h TTL, not the entry's 5m)", got2, want)
	}
}

// want=false (no keep-alive ping kept this thread's entry alive) must credit no sibling even when
// a live one exists. The request's own write still lands: a later, pinged request of another
// thread of the same session still sees it as a sibling.
func TestSharedWarmWithoutWantCreditsNothing(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_ = s.SharedWarm(meta("s1", t0), "sib", time.Hour, sharedBody("a", "b", "z"), bpAt(accountant.SectionMessages, 1), true)
	at := t0.Add(time.Minute)
	if got := s.SharedWarm(meta("s1", at), "main", time.Hour, sharedBody("a", "b", "c"), bpAt(accountant.SectionMessages, 1), false); got != nil {
		t.Fatalf("SharedWarm %+v with want=false, want nil (no ping, no credit)", *got)
	}
	// The write still landed: a later, pinged reader of "main" sees it as a sibling.
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	later := t0.Add(2 * time.Minute)
	if got := s.SharedWarm(meta("s1", later), "other", time.Hour, sharedBody("a", "b", "c"), nil, true); got == nil || *got != want {
		t.Fatalf("SharedWarm = %v, want %+v (the want=false entry must still be recorded)", got, want)
	}
}

// A sibling on a different model is never credited: the provider caches each model apart.
func TestSharedWarmModelMismatchIsNotASibling(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	m1 := accountant.RequestMeta{Session: "s1", At: t0, Model: "a"}
	m2 := accountant.RequestMeta{Session: "s1", At: t0.Add(time.Minute), Model: "b"}
	_ = s.SharedWarm(m1, "sib", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	if got := s.SharedWarm(m2, "main", time.Hour, sharedBody("a", "b", "c"), nil, true); got != nil {
		t.Fatalf("SharedWarm %+v across models, want nil", *got)
	}
}

// An unknown model on either side still counts as a candidate sibling (that can only lower a
// saving, never inflate one).
func TestSharedWarmUnknownModelStillCounts(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	m1 := accountant.RequestMeta{Session: "s1", At: t0, Model: "a"}
	m2 := accountant.RequestMeta{Session: "s1", At: t0.Add(time.Minute)} // no model
	_ = s.SharedWarm(m1, "sib", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	if got := s.SharedWarm(m2, "main", time.Hour, sharedBody("a", "b", "c"), nil, true); got == nil || *got != want {
		t.Fatalf("SharedWarm = %v, want %+v", got, want)
	}
}

// accountant#262 follow-up: two threads on the same model but a different, non-empty CacheScope
// (for example a different upstream endpoint) do not share a provider cache, so one is never a
// sibling of the other.
func TestSharedWarmCacheScopeMismatchIsNotASibling(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	m1 := accountant.RequestMeta{Session: "s1", At: t0, Model: "a", CacheScope: "ep1"}
	m2 := accountant.RequestMeta{Session: "s1", At: t0.Add(time.Minute), Model: "a", CacheScope: "ep2"}
	_ = s.SharedWarm(m1, "sib", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	if got := s.SharedWarm(m2, "main", time.Hour, sharedBody("a", "b", "c"), nil, true); got != nil {
		t.Fatalf("SharedWarm %+v across cache scopes, want nil", *got)
	}
}

// An unknown CacheScope on either side still counts as a candidate sibling, the same rule an
// unknown model follows (that can only lower a saving, never inflate one).
func TestSharedWarmUnknownCacheScopeStillCounts(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	m1 := accountant.RequestMeta{Session: "s1", At: t0, Model: "a", CacheScope: "ep1"}
	m2 := accountant.RequestMeta{Session: "s1", At: t0.Add(time.Minute), Model: "a"} // no scope
	_ = s.SharedWarm(m1, "sib", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	if got := s.SharedWarm(m2, "main", time.Hour, sharedBody("a", "b", "c"), nil, true); got == nil || *got != want {
		t.Fatalf("SharedWarm = %v, want %+v", got, want)
	}
}

// Another session's thread is never a sibling.
func TestSharedWarmIsPerSession(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_ = s.SharedWarm(meta("other", t0), "sub", 5*time.Minute, sharedBody("a"), bpAt(accountant.SectionSystem, 0), true)
	if got := s.SharedWarm(meta("s1", t0.Add(time.Minute)), "main", 5*time.Minute, sharedBody("a"), nil, true); got != nil {
		t.Fatalf("SharedWarm %+v across sessions", *got)
	}
}

// A nil store and an empty session are no-ops.
func TestSharedWarmNilAndNoSession(t *testing.T) {
	var s *SiblingStore
	t0 := time.Unix(1_700_000_000, 0)
	if got := s.SharedWarm(meta("s1", t0), "main", time.Minute, sharedBody("a"), nil, true); got != nil {
		t.Fatal("nil store must return nil")
	}
	live := NewSiblingStore()
	if got := live.SharedWarm(meta("", t0), "main", time.Minute, sharedBody("a"), nil, true); got != nil {
		t.Fatal("empty session must return nil")
	}
}

// A session keeps at most siblingThreadsMax threads: the oldest goes first.
func TestSharedWarmBoundsThreadsPerSession(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < siblingThreadsMax+10; i++ {
		s.SharedWarm(meta("s1", t0.Add(time.Duration(i)*time.Second)), fmt.Sprintf("t%03d", i), time.Hour, sharedBody("a"), nil, true)
	}
	ss := s.sessions["s1"]
	if n := len(ss); n != siblingThreadsMax {
		t.Fatalf("threads = %d, want %d", n, siblingThreadsMax)
	}
	if _, ok := ss["t000"]; ok {
		t.Fatal("the oldest thread was kept")
	}
	if _, ok := ss[fmt.Sprintf("t%03d", siblingThreadsMax+9)]; !ok {
		t.Fatal("the newest thread was dropped")
	}
}

// A thread id of "" (the library's own primary-thread id, before a host maps it) must not collide
// with the "no candidate yet" sentinel the eviction scan used to use: when "" is the OLDEST entry,
// it must still be the one evicted, and when it is not the oldest, it must survive (review of
// accountant#167).
func TestSharedWarmThreadEvictionHandlesEmptyThreadID(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	// "" is the oldest: fill the cap with "" first, then siblingThreadsMax more, newest last.
	s.SharedWarm(meta("s1", t0), "", time.Hour, sharedBody("a"), nil, true)
	for i := 0; i < siblingThreadsMax; i++ {
		s.SharedWarm(meta("s1", t0.Add(time.Duration(i+1)*time.Second)), fmt.Sprintf("t%03d", i), time.Hour, sharedBody("a"), nil, true)
	}
	ss := s.sessions["s1"]
	if _, ok := ss[""]; ok {
		t.Fatal(`"" was the oldest thread and must have been evicted`)
	}
	if _, ok := ss[fmt.Sprintf("t%03d", siblingThreadsMax-1)]; !ok {
		t.Fatal("the newest thread was dropped instead")
	}
}

// The store keeps at most siblingsMax entries over every session, and trims the oldest down to
// siblingsTrimTo once a write pushes it past the cap -- the same global, age-sorted bound
// PingStore uses, not a per-session LRU.
func TestSharedWarmBoundsTotalEntriesAndTrims(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < siblingsMax; i++ {
		s.SharedWarm(meta(fmt.Sprintf("s%d", i), t0.Add(time.Duration(i)*time.Second)), "main", time.Hour, sharedBody("a"), nil, true)
	}
	if n := s.Len(); n != siblingsMax {
		t.Fatalf("Len = %d, want %d before the cap is crossed", n, siblingsMax)
	}
	// One more entry crosses the cap and trims down to siblingsTrimTo, dropping the oldest first.
	s.SharedWarm(meta("new", t0.Add(time.Duration(siblingsMax)*time.Second)), "main", time.Hour, sharedBody("a"), nil, true)
	if n := s.Len(); n != siblingsTrimTo {
		t.Fatalf("Len = %d, want %d after the trim", n, siblingsTrimTo)
	}
	if _, ok := s.sessions["s0"]; ok {
		t.Fatal("the oldest session's entry was kept")
	}
	if _, ok := s.sessions["new"]; !ok {
		t.Fatal("the newest entry was dropped")
	}
}

// Exactly at the boundary (siblingsMax entries, no more), no trim runs yet.
func TestSharedWarmNoTrimAtExactCap(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < siblingsMax; i++ {
		s.SharedWarm(meta(fmt.Sprintf("s%d", i), t0), "main", time.Hour, sharedBody("a"), nil, true)
	}
	if n := s.Len(); n != siblingsMax {
		t.Fatalf("Len = %d, want %d exactly at the cap", n, siblingsMax)
	}
	if _, ok := s.sessions["s0"]; !ok {
		t.Fatal("an entry was dropped before the cap was crossed")
	}
}

// Forget removes a rejected request's own write and restores the thread's earlier entry.
func TestForgetRestoresThePriorEntry(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_, ref1 := s.Enter(meta("s1", t0), "main", time.Hour, sharedBody("a"), bpAt(accountant.SectionMessages, 0), true)
	if !ref1.ok {
		t.Fatal("ref1 should be live")
	}
	_, ref2 := s.Enter(meta("s1", t0.Add(time.Minute)), "main", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	if !ref2.ok {
		t.Fatal("ref2 should be live")
	}
	s.Forget(ref2)
	// The thread's entry should now be back to ref1's, read by a sibling check from another thread.
	want := accountant.Position{Section: accountant.SectionMessages, Index: 0}
	got := s.SharedWarm(meta("s1", t0.Add(2*time.Minute)), "other", time.Hour, sharedBody("a", "x"), bpAt(accountant.SectionMessages, 0), true)
	if got == nil || *got != want {
		t.Fatalf("after Forget, SharedWarm = %v, want %+v (ref1's entry restored)", got, want)
	}
}

// Forget on the only entry for a thread removes it entirely, and drops the empty session too.
func TestForgetRemovesTheOnlyEntry(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_, ref := s.Enter(meta("s1", t0), "main", time.Hour, sharedBody("a"), nil, true)
	s.Forget(ref)
	if n := s.Len(); n != 0 {
		t.Fatalf("Len = %d, want 0 after forgetting the only entry", n)
	}
	if _, ok := s.sessions["s1"]; ok {
		t.Fatal("the emptied session should have been dropped")
	}
}

// A ref whose write lost the race (an older request landing after a newer one) is a no-op.
func TestForgetOnLosingRefIsNoop(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_, _ = s.Enter(meta("s1", t0.Add(time.Minute)), "main", time.Hour, sharedBody("a"), nil, true)
	_, losing := s.Enter(meta("s1", t0), "main", time.Hour, sharedBody("older"), nil, true) // older: loses the race
	if losing.ok {
		t.Fatal("an older write racing a newer one should not be live")
	}
	s.Forget(losing) // must not panic or disturb the live entry
	want := accountant.Position{Section: accountant.SectionMessages, Index: 0}
	got := s.SharedWarm(meta("s1", t0.Add(2*time.Minute)), "other", time.Hour, sharedBody("a", "x"), bpAt(accountant.SectionMessages, 0), true)
	if got == nil || *got != want {
		t.Fatalf("after a no-op Forget, SharedWarm = %v, want %+v (the newer entry untouched)", got, want)
	}
}

// LowerOneHour turns a 1h breakpoint into a 5m one, and lowers the entry's ttl: a sibling then only
// credits the shorter window the gateway actually billed.
func TestLowerOneHourShortensTheEntry(t *testing.T) {
	bps := []accountant.Breakpoint{{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 1}, TTL: "1h"}}
	t0 := time.Unix(1_700_000_000, 0)
	newLowered := func() *SiblingStore {
		s := NewSiblingStore()
		_, ref := s.Enter(meta("s1", t0), "main", time.Hour, sharedBody("a", "b", "z"), bps, true)
		s.LowerOneHour(ref)
		return s
	}
	// Before 5m: still a sibling, now under the lowered (not the original 1h) lifetime. A fresh
	// store isolates this check from the one below: SharedWarm's own read also writes an entry for
	// "other", which must not become a second sibling for the later check.
	got := newLowered().SharedWarm(meta("s1", t0.Add(2*time.Minute)), "other", time.Hour, sharedBody("a", "b", "c"), nil, true)
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	if got == nil || *got != want {
		t.Fatalf("within 5m after LowerOneHour, SharedWarm = %v, want %+v", got, want)
	}
	// Past 5m (but still well inside the original, un-lowered 1h): no longer a sibling.
	if got := newLowered().SharedWarm(meta("s1", t0.Add(10*time.Minute)), "other2", time.Hour, sharedBody("a", "b", "c"), nil, true); got != nil {
		t.Fatalf("past the lowered 5m window, SharedWarm = %+v, want nil", *got)
	}
}

// LowerOneHour on a ref a later write already replaced still corrects the entry through prev, one
// level deep (the same rule Forget documents).
func TestLowerOneHourCorrectsThroughPrev(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	bps := []accountant.Breakpoint{{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 0}, TTL: "1h"}}
	_, ref1 := s.Enter(meta("s1", t0), "main", time.Hour, sharedBody("a"), bps, true)
	_, ref2 := s.Enter(meta("s1", t0.Add(time.Second)), "main", time.Hour, sharedBody("a", "b"), nil, true)
	if !ref2.ok {
		t.Fatal("ref2 should be live")
	}
	s.LowerOneHour(ref1) // ref1 is now only reachable through ref2's prev
	s.Forget(ref2)       // restores ref1's (now-lowered) entry as the thread's current one
	if got := s.SharedWarm(meta("s1", t0.Add(10*time.Minute)), "other", time.Hour, sharedBody("a", "x"), nil, true); got != nil {
		t.Fatalf("past the lowered window, SharedWarm = %+v, want nil", *got)
	}
}

// Export/Import round-trips a store's entries, and both drop an entry already past oneHourTTL by
// the given "now".
func TestSiblingStoreExportImportRoundTrips(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	s.SharedWarm(meta("s1", t0), "main", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 0), true)

	now := t0.Add(90 * time.Minute) // "main" entry is 90m old: past oneHourTTL, must not export
	// The only entry is stale, so the session itself has nothing left to export (the same rule
	// Export's own doc comment describes: an entry no breakpoint could still credit is left out
	// entirely, and an emptied session is left out too).
	if out := s.Export(now); out != nil {
		t.Fatalf("Export = %v, want nil: the only entry is past oneHourTTL", out)
	}

	fresh := NewSiblingStore()
	fresh.SharedWarm(meta("s1", t0), "warm", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 0), true)
	out2 := fresh.Export(t0.Add(time.Minute))
	fresh2 := NewSiblingStore()
	fresh2.Import(out2, t0.Add(time.Minute))
	want := accountant.Position{Section: accountant.SectionMessages, Index: 0}
	got := fresh2.SharedWarm(meta("s1", t0.Add(2*time.Minute)), "other", time.Hour, sharedBody("a", "b", "c"), nil, true)
	if got == nil || *got != want {
		t.Fatalf("after Import, SharedWarm = %v, want %+v", got, want)
	}
}

// Import drops an entry that died (past oneHourTTL) between the export and the import.
func TestSiblingStoreImportDropsStaleEntries(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	s.SharedWarm(meta("s1", t0), "main", time.Hour, sharedBody("a"), nil, true)
	wire := s.Export(t0.Add(time.Minute))
	restored := NewSiblingStore()
	restored.Import(wire, t0.Add(2*time.Hour)) // 2h later: past oneHourTTL since t0
	if n := restored.Len(); n != 0 {
		t.Fatalf("Len = %d, want 0: the entry died before this restore", n)
	}
}

// Import keeps at most siblingThreadsMax threads of one session, the newest ones.
func TestSiblingStoreImportBoundsThreadsPerSession(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	wire := map[string]map[string]SiblingWire{"s1": {}}
	for i := 0; i < siblingThreadsMax+5; i++ {
		wire["s1"][fmt.Sprintf("t%03d", i)] = SiblingWire{At: t0.Add(time.Duration(i) * time.Second), Fwd: sharedBody("a")}
	}
	s := NewSiblingStore()
	s.Import(wire, t0.Add(time.Duration(siblingThreadsMax+5)*time.Second))
	if n := len(s.sessions["s1"]); n != siblingThreadsMax {
		t.Fatalf("threads = %d, want %d", n, siblingThreadsMax)
	}
	if _, ok := s.sessions["s1"]["t000"]; ok {
		t.Fatal("the oldest thread should have been dropped on import")
	}
}

// A nil store's Import, Forget, LowerOneHour, Export and Len are safe no-ops.
func TestSiblingStoreNilSafety(t *testing.T) {
	var s *SiblingStore
	s.Import(nil, time.Now()) // must not panic
	s.Forget(SiblingRef{ok: true})
	s.LowerOneHour(SiblingRef{ok: true})
	if got := s.Export(time.Now()); got != nil {
		t.Fatalf("Export on a nil store = %v, want nil", got)
	}
	if got := s.Len(); got != 0 {
		t.Fatalf("Len on a nil store = %d, want 0", got)
	}
}

// A "5m" breakpoint lives 5 minutes, even when the entry it belongs to has a longer ttl (the same
// rule the engine's own segTTL applies to a stored segment): a mixed-TTL body must not let a 5m
// breakpoint ride the entry's 1h ttl.
func TestSharedWarmFiveMinuteBreakpointDoesNotRideEntryTTL(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	// EntryFacts.TTL is "from the breakpoint that wrote it": a body with both a 5m and a later 1h
	// breakpoint gets an entry ttl of 1h, but the 5m breakpoint itself must still die at 5m.
	bps := []accountant.Breakpoint{
		{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 0}, TTL: "5m"},
		{Pos: accountant.Position{Section: accountant.SectionMessages, Index: 2}, TTL: "1h"},
	}
	_ = s.SharedWarm(meta("s1", t0), "sib", time.Hour, sharedBody("a", "b", "c", "z"), bps, true)
	at := t0.Add(40 * time.Minute) // past the 5m breakpoint's own life, well inside the entry's 1h ttl
	if got := s.SharedWarm(meta("s1", at), "main", time.Hour, sharedBody("a", "x"), nil, true); got != nil {
		t.Fatalf("SharedWarm = %+v, want nil: the 5m breakpoint must not live as long as the entry's 1h ttl", *got)
	}
}

// Enter compares models by RequestMeta.ModelKey, not by Model, when ModelKey is set -- the same
// rule the library's own engine uses. Two requests with the same ModelKey but different Model
// spellings are still siblings; without this rule they would wrongly mismatch.
func TestSharedWarmModelKeyOverridesModelSpelling(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	m1 := accountant.RequestMeta{Session: "s1", At: t0, Model: "claude-sonnet-4-5-20250929", ModelKey: "sonnet"}
	m2 := accountant.RequestMeta{Session: "s1", At: t0.Add(time.Minute), Model: "claude-sonnet-4-5", ModelKey: "sonnet"}
	_ = s.SharedWarm(m1, "sib", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	if got := s.SharedWarm(m2, "main", time.Hour, sharedBody("a", "b", "c"), nil, true); got == nil || *got != want {
		t.Fatalf("SharedWarm = %v, want %+v: same ModelKey, different Model spelling, still a sibling", got, want)
	}
}

// A sibling whose own request started after the reader's is never credited: it cannot have warmed
// anything the reader's own request could see yet.
func TestSharedWarmSiblingStartedAfterReaderIsNotCredited(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_ = s.SharedWarm(meta("s1", t0.Add(time.Minute)), "sib", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true)
	if got := s.SharedWarm(meta("s1", t0), "main", time.Hour, sharedBody("a", "b", "c"), nil, true); got != nil {
		t.Fatalf("SharedWarm %+v, want nil: the sibling's own request started after the reader's", *got)
	}
}

// A SiblingRef issued before an Import must never match an entry Import just wrote: Import must
// keep the seq counter monotonic across the replacement, or a stale ref can land on, and corrupt,
// an unrelated freshly-imported entry (the exact bug this test pins).
func TestImportKeepsSeqMonotonicSoAStaleRefCannotCorruptAnImportedEntry(t *testing.T) {
	s := NewSiblingStore()
	t0 := time.Unix(1_700_000_000, 0)
	_, refA := s.Enter(meta("s1", t0), "main", time.Hour, sharedBody("a"), nil, true) // request A
	if !refA.ok {
		t.Fatal("refA should be live")
	}
	_, refB := s.Enter(meta("s1", t0.Add(time.Minute)), "main", time.Hour, sharedBody("a", "b"), bpAt(accountant.SectionMessages, 1), true) // request B replaces A
	if !refB.ok {
		t.Fatal("refB should be live")
	}
	// A snapshot taken after B, then reloaded onto the live store (a restart or a reload, not a
	// fresh store): B's entry is re-imported, and without the fix gets a seq that collides with
	// refA's.
	wire := s.Export(t0.Add(2 * time.Minute))
	s.Import(wire, t0.Add(2*time.Minute))
	// A's own (now very stale) correction arrives after the reload. It must do nothing: A's entry
	// was replaced by B long before the import.
	s.Forget(refA)
	want := accountant.Position{Section: accountant.SectionMessages, Index: 1}
	got := s.SharedWarm(meta("s1", t0.Add(3*time.Minute)), "other", time.Hour, sharedBody("a", "b", "c"), nil, true)
	if got == nil || *got != want {
		t.Fatalf("after Import then a stale Forget(refA), SharedWarm = %v, want %+v (B's imported entry must survive)", got, want)
	}
}

// Import's snapshot wire format round-trips through real JSON (the shape a host's state file
// actually uses), not just the in-memory Go values.
func TestSiblingWireRoundTripsThroughJSON(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	w := SiblingWire{At: t0, Model: "m", Scope: "ep1", Fwd: sharedBody("a", "b"), BPs: bpAt(accountant.SectionMessages, 0), TTL: time.Hour}
	raw, err := json.Marshal(map[string]map[string]SiblingWire{"s1": {"main": w}})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var back map[string]map[string]SiblingWire
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	got := back["s1"]["main"]
	if !got.At.Equal(w.At) || got.Model != w.Model || got.Scope != w.Scope || got.TTL != w.TTL || len(got.BPs) != 1 {
		t.Fatalf("round-tripped SiblingWire = %+v, want %+v", got, w)
	}
	s := NewSiblingStore()
	s.Import(back, t0.Add(time.Minute))
	if n := s.Len(); n != 1 {
		t.Fatalf("Len after importing the round-tripped wire = %d, want 1", n)
	}
}
