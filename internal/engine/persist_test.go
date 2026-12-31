package engine

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

// A restart must not lose the active cut: the result after Snapshot and Restore equals the result
// with no restart, and a set made fresh (no Restore) does lose it.
func TestSnapshotRestoreKeepsTheActiveChange(t *testing.T) {
	tools := []blk{b("t0", 1000), b("t1", 1000), b("t2", 3000)}
	fwdTools := tools[:2]
	sysB := []blk{b("sys", 3000)}
	op := Operation{ID: "op1", Kind: KindRewrite, Operator: "tool-prune", ChangeID: "tp:x", At: tool(2),
		SizeBefore: Size{Bytes: 3000}}
	m0 := msgs(1, 1000)
	ts := NewTrackers()
	req{at: t0, client: mk(tools, sysB, m0), clientBPs: bps5(sys(0), msg(0)), ops: []Operation{op},
		fwd: mk(fwdTools, sysB, m0), facts: exact5m, usage: Usage{CacheWrite: 7000}}.run(ts)
	m1 := msgs(2, 1000)
	next := req{at: t0.Add(time.Minute), client: mk(tools, sysB, m1), clientBPs: bps5(sys(0), msg(1)),
		fwd: mk(fwdTools, sysB, m1), facts: exact5m, usage: Usage{CacheRead: 7000, CacheWrite: 1000}}

	restored := NewTrackers()
	snap := mustSnap(t, ts)
	if err := restored.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if string(mustSnap(t, restored)) != string(snap) {
		t.Fatal("Snapshot after Restore must give the same bytes")
	}
	want := next.run(ts)
	got := next.run(restored)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after restore: %+v\nwant: %+v", got, want)
	}
	if p := findOp(t, got, "active:tp:x"); p.Saved.CacheRead == 0 {
		t.Fatalf("saved %+v, want a cache read saving", p.Saved)
	}
	lost := next.run(NewTrackers())
	if len(lost.Ops) != 0 {
		t.Fatalf("a fresh set must not know the change: %+v", lost.Ops)
	}
}

func TestRestoreRefusesBadInputAndChangesNothing(t *testing.T) {
	ts := NewTrackers()
	seenAt(ts, "s", "a", t0)
	before := mustSnap(t, ts)
	for _, in := range []string{"", "{", `{"version":99}`, `{"version":1}`,
		`{"version":1,"threads":[{"key":""}]}`,
		`{"version":1,"threads":[{"key":"a"},{"key":"a"}]}`,
		`{"version":1,"threads":[{"key":"a","prevPrint":{"client":{"pos":[{"hash":"x"}]}}}]}`} {
		if ts.Restore([]byte(in)) == nil {
			t.Fatalf("Restore(%q) must fail", in)
		}
	}
	if string(mustSnap(t, ts)) != string(before) {
		t.Fatal("a failed Restore changed the state")
	}
}

// A snapshot made before BreakUsed and Fired existed (RulesVersion 3, accountant#250) has a cut with
// neither field. Restore must take both as true: before this PR an in-cut break was counted, so the
// cut's one real break may already have happened, and denying the free break (and treating the chain as
// continuous) can only lower a saving (R45), never raise one.
func TestARestoredV3CutDeniesTheFreeBreak(t *testing.T) {
	keyJSON, err := json.Marshal(ThreadKey("s1", Thread{ID: "main"}))
	if err != nil {
		t.Fatal(err)
	}
	in := fmt.Sprintf(`{"version":1,"threads":[{"key":%s,"created":"2024-01-01T00:00:00Z","cache":{},`+
		`"baselineCut":{"at":5,"hash":"123"}}]}`, keyJSON)
	ts := NewTrackers()
	if err := ts.Restore([]byte(in)); err != nil {
		t.Fatal(err)
	}
	bc := stateOf(ts, "main").baselineCut
	if bc == nil || bc.At != 5 || bc.Hash != 123 || !bc.BreakUsed || !bc.Fired {
		t.Fatalf("state %+v, want At 5, Hash 123, BreakUsed and Fired both true", bc)
	}
}

func TestTrimmedCountsDroppedThreads(t *testing.T) {
	ts := NewTrackers()
	if ts.Trimmed() != 0 {
		t.Fatal("a new set has trimmed nothing")
	}
	for i := range maxThreads + 5 {
		seenAt(ts, "s", fmt.Sprint("t", i), t0.Add(time.Duration(i)*time.Millisecond))
	}
	trimOnce(ts)
	if want := uint64(maxThreads + 5 - (maxThreads - maxThreads/10)); ts.Trimmed() != want {
		t.Fatalf("Trimmed = %d, want %d", ts.Trimmed(), want)
	}
}

func mustSnap(t *testing.T, ts *Trackers) []byte {
	t.Helper()
	b, err := ts.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The splices of the saved fingerprint map Cached back into client space. Drop them and the hot
// request after a summary prices differently.
func TestSnapshotRestoreKeepsTheSplices(t *testing.T) {
	tools, sysB := []blk{b("t", 4000)}, []blk{b("sys", 4000)}
	client := []blk{b("m0", 4000), b("m1", 3000), b("m2", 3000), b("m3", 1500), b("m4", 1500)}
	fwd := []blk{b("S", 500), b("m3", 1500), b("m4", 1500)}
	sum := rewrite("op2", "context-guru.summarize", "cg:summarize:5d21", msg(0), 10000, 500)
	sum.MessageSplice = &MessageSplice{At: 0, Removed: 3, Inserted: 1}
	ts := NewTrackers()
	req{at: t0, client: mk(tools, sysB, client), clientBPs: bps5(sys(0), msg(4)), facts: exact5m,
		usage: Usage{CacheWrite: 21000}}.run(ts)
	req{at: t0.Add(time.Minute), client: mk(tools, sysB, client), clientBPs: bps5(sys(0), msg(4)),
		ops: []Operation{sum}, fwd: mk(tools, sysB, fwd), fwdBPs: bps5(sys(0), msg(2)), facts: exact5m,
		usage: Usage{CacheRead: 8000, CacheWrite: 3500}}.run(ts)
	restored := NewTrackers()
	if err := restored.Restore(mustSnap(t, ts)); err != nil {
		t.Fatal(err)
	}
	clientB, fwdB := with(client, b("m5", 500)), with(fwd, b("m5", 500))
	next := req{at: t0.Add(2 * time.Minute), client: mk(tools, sysB, clientB), clientBPs: bps5(sys(0), msg(5)),
		fwd: mk(tools, sysB, fwdB), fwdBPs: bps5(sys(0), msg(3)), facts: exact5m,
		usage: Usage{CacheRead: 11500, CacheWrite: 500}}
	want := next.run(ts)
	got := next.run(restored)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after restore: %+v\nwant: %+v", got, want)
	}
	if p := findOp(t, got, "active:cg:summarize:5d21"); p.Saved.CacheRead != 9500 {
		t.Fatalf("saved %+v, want 9500 read", p.Saved)
	}
}

// Threads made in two orders give the same bytes.
func TestSnapshotIsTheSameForAnyBuildOrder(t *testing.T) {
	a, b2 := NewTrackers(), NewTrackers()
	for i := range 20 {
		seenAt(a, "s", fmt.Sprint("t", i), t0.Add(time.Duration(i)*time.Second))
	}
	for i := 19; i >= 0; i-- {
		seenAt(b2, "s", fmt.Sprint("t", i), t0.Add(time.Duration(i)*time.Second))
	}
	if string(mustSnap(t, a)) != string(mustSnap(t, b2)) {
		t.Fatal("build order changed the bytes")
	}
}

func TestSnapshotReturnsAnErrorForAnUnencodableTime(t *testing.T) {
	ts := NewTrackers()
	seenAt(ts, "s", "a", time.Date(12000, 1, 1, 0, 0, 0, 0, time.UTC))
	if _, err := ts.Snapshot(); err == nil {
		t.Fatal("want an error for a year past 9999")
	}
}

// A zero cutoff keeps every thread, the same bytes as Snapshot.
func TestSnapshotSinceWithAZeroCutoffMatchesSnapshot(t *testing.T) {
	ts := NewTrackers()
	seenAt(ts, "s", "a", t0)
	seenAt(ts, "s", "b", t0.Add(time.Hour))
	since, err := ts.SnapshotSince(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if string(since) != string(mustSnap(t, ts)) {
		t.Fatal("a zero cutoff must give the same bytes as Snapshot")
	}
}

// A thread last seen before cutoff is absent from SnapshotSince but still held in memory, and
// Restore(SnapshotSince(...)) round-trips the rest.
func TestSnapshotSinceDropsOnlyThreadsOlderThanCutoff(t *testing.T) {
	ts := NewTrackers()
	seenAt(ts, "s", "old", t0)
	seenAt(ts, "s", "new", t0.Add(time.Hour))
	since, err := ts.SnapshotSince(t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !has(ts, "s", "old") || !has(ts, "s", "new") {
		t.Fatal("SnapshotSince must not drop a thread from memory, only from the saved bytes")
	}
	restored := NewTrackers()
	if err := restored.Restore(since); err != nil {
		t.Fatal(err)
	}
	if has(restored, "s", "old") {
		t.Fatal("a thread older than the cutoff must be absent from the restored set")
	}
	if !has(restored, "s", "new") {
		t.Fatal("a thread at or after the cutoff must be in the restored set")
	}
}

// A thread's age for the cutoff is its previous request's At, the same rule trim uses — not its
// Created, once it has had one.
func TestSnapshotSinceAgesByThePreviousRequestNotCreation(t *testing.T) {
	ts := NewTrackers()
	ts.tracker(ThreadKey("s", Thread{ID: "a"}), t0).state = ThreadState{PrevPrint: &Fingerprint{At: t0.Add(time.Hour)}}
	since, err := ts.SnapshotSince(t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	restored := NewTrackers()
	if err := restored.Restore(since); err != nil {
		t.Fatal(err)
	}
	if !has(restored, "s", "a") {
		t.Fatal("a thread whose previous request is after the cutoff must be kept, even if Created is before it")
	}
}

// A thread with no previous request ages by Created, the same rule trim uses for a thread that has
// not yet had one.
func TestSnapshotSinceAgesANewThreadByCreated(t *testing.T) {
	ts := NewTrackers()
	ts.tracker(ThreadKey("s", Thread{ID: "old"}), t0) // no state: ages by Created = t0
	since, err := ts.SnapshotSince(t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	restored := NewTrackers()
	if err := restored.Restore(since); err != nil {
		t.Fatal(err)
	}
	if has(restored, "s", "old") {
		t.Fatal("a never-requested thread created before the cutoff must be absent from the restored set")
	}
}

// A zero cutoff must keep every thread, including one whose age is in year 0 — a time that would
// otherwise compare Before a zero time.Time{}, since time.Time{} is 0001-01-01, not the year 0.
func TestSnapshotSinceWithAZeroCutoffKeepsAYearZeroThread(t *testing.T) {
	ts := NewTrackers()
	seenAt(ts, "s", "ancient", time.Date(0, 6, 1, 0, 0, 0, 0, time.UTC))
	since, err := ts.SnapshotSince(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	restored := NewTrackers()
	if err := restored.Restore(since); err != nil {
		t.Fatal(err)
	}
	if !has(restored, "s", "ancient") {
		t.Fatal("a zero cutoff must keep a thread whose age is in year 0, the same as Snapshot")
	}
}

// SnapshotSince races safely against concurrent requests: a stored ThreadState is only ever
// replaced, never mutated in place, so reading it with no lock held during the sort/encode phase
// is safe. Run with -race.
func TestSnapshotSinceIsSafeAgainstConcurrentRequests(t *testing.T) {
	ts := NewTrackers()
	body := mk(nil, nil, msgs(3, 100))
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				at := t0.Add(time.Duration(i) * time.Hour)
				th := Thread{ID: fmt.Sprint("t", g, "-", i%5)}
				r := ts.BeginRequest(RequestMeta{Session: "s", At: at, Billing: Billing{Mode: BillingAPI}}, body, nil)
				r.EndRequest(th, body, nil, EntryFacts{TTL: 5 * time.Minute})
				r.Compute(Usage{Input: 300})
			}
		}()
	}
	for range 200 {
		if _, err := ts.SnapshotSince(t0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}
