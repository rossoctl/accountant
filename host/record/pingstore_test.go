package record

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

var pingT0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func TestPingStoreTakeDeletesAndOverwriteKeepsLatest(t *testing.T) {
	s := NewPingStore()
	s.Put("k", accountant.PingFacts{PingWindow: "a"}, pingT0)
	s.Put("k", accountant.PingFacts{PingWindow: "b"}, pingT0)
	f, ok := s.Take("k")
	if !ok || f.PingWindow != "b" {
		t.Fatalf("%+v %v", f, ok)
	}
	if _, ok := s.Take("k"); ok {
		t.Fatal("take must delete")
	}
	var nilStore *PingStore
	nilStore.Put("k", accountant.PingFacts{}, pingT0)
	if _, ok := nilStore.Take("k"); ok {
		t.Fatal("nil store")
	}
	if nilStore.Len() != 0 || nilStore.Priced() != 0 {
		t.Fatal("nil store must read empty")
	}
}

func TestPingStoreNotePricedCounts(t *testing.T) {
	s := NewPingStore()
	if s.Priced() != 0 {
		t.Fatalf("Priced = %d, want 0", s.Priced())
	}
	s.NotePriced()
	s.NotePriced()
	if s.Priced() != 2 {
		t.Fatalf("Priced = %d, want 2", s.Priced())
	}
	var nilStore *PingStore
	nilStore.NotePriced() // must not panic
}

func TestPingStoreIsBounded(t *testing.T) {
	s := NewPingStore()
	for i := 0; i < PingStoreMax+500; i++ {
		s.Put(fmt.Sprint("k", i), accountant.PingFacts{PingWindow: "w"}, pingT0.Add(time.Duration(i)*time.Second))
	}
	if s.Len() > PingStoreMax {
		t.Fatalf("len %d > %d", s.Len(), PingStoreMax)
	}
	if _, ok := s.Take(fmt.Sprint("k", PingStoreMax+499)); !ok {
		t.Fatal("the newest entry must survive")
	}
}

// TestPingStoreEvictsOldestFirst pins the fix for the accountant#150 plan's PingStore eviction
// review: once full, Put must trim the entries with the oldest at first, down to PingStoreTrimTo,
// not an arbitrary map-order evict. It plants one entry per key at a distinct, increasing at, fills
// past the cap with a final newcomer, and checks that exactly the oldest-by-at entries are gone and
// every entry at or after the trim boundary survives.
func TestPingStoreEvictsOldestFirst(t *testing.T) {
	s := NewPingStore()
	for i := 0; i < PingStoreMax; i++ {
		s.Put(fmt.Sprint("k", i), accountant.PingFacts{PingWindow: "w"}, pingT0.Add(time.Duration(i)*time.Second))
	}
	if s.Len() != PingStoreMax {
		t.Fatalf("len = %d, want %d before the trim", s.Len(), PingStoreMax)
	}
	// One more key pushes the store over the cap; this must trim down to PingStoreTrimTo, dropping
	// exactly the PingStoreMax+1-PingStoreTrimTo oldest-at entries (k0 .. k<that count-1>).
	s.Put("newcomer", accountant.PingFacts{PingWindow: "w"}, pingT0.Add(time.Duration(PingStoreMax)*time.Second))
	if got, want := s.Len(), PingStoreTrimTo; got != want {
		t.Fatalf("len after trim = %d, want %d", got, want)
	}
	trimmed := PingStoreMax + 1 - PingStoreTrimTo
	for i := 0; i < trimmed; i++ {
		if _, ok := s.Take(fmt.Sprint("k", i)); ok {
			t.Fatalf("k%d is older than the trim boundary and must be gone", i)
		}
	}
	for i := trimmed; i < PingStoreMax; i++ {
		if _, ok := s.Take(fmt.Sprint("k", i)); !ok {
			t.Fatalf("k%d is at or after the trim boundary and must survive", i)
		}
	}
	if _, ok := s.Take("newcomer"); !ok {
		t.Fatal("the newcomer must survive: it is the newest entry")
	}
}

// TestPingStoreTrimBoundary checks the trim's edge: exactly at PingStoreMax it does not trim, one
// past it trims down to exactly PingStoreTrimTo.
func TestPingStoreTrimBoundary(t *testing.T) {
	s := NewPingStore()
	for i := 0; i < PingStoreMax; i++ {
		s.Put(fmt.Sprint("k", i), accountant.PingFacts{}, pingT0.Add(time.Duration(i)*time.Second))
	}
	if s.Len() != PingStoreMax {
		t.Fatalf("at the cap: len = %d, want %d (no trim yet)", s.Len(), PingStoreMax)
	}
	// Overwriting an existing key must never trigger a trim: it is not a new key.
	s.Put("k0", accountant.PingFacts{PingWindow: "overwritten"}, pingT0.Add(time.Hour))
	if s.Len() != PingStoreMax {
		t.Fatalf("overwrite at the cap: len = %d, want %d (overwrite is not growth)", s.Len(), PingStoreMax)
	}
	s.Put("newcomer", accountant.PingFacts{}, pingT0.Add(2*time.Hour))
	if s.Len() != PingStoreTrimTo {
		t.Fatalf("one new key past the cap: len = %d, want %d", s.Len(), PingStoreTrimTo)
	}
}

// TestPingStoreEvictsTiedAtByKey pins the tiebreak the round-1 review asked for: among entries
// that share the exact same at (a host that reads its clock once for a whole batch), the trim must
// still pick a deterministic, not an arbitrary, subset — ties break by key, so the same input is
// trimmed to the same survivors on every run.
func TestPingStoreEvictsTiedAtByKey(t *testing.T) {
	s := NewPingStore()
	for i := 0; i < PingStoreMax; i++ {
		s.Put(fmt.Sprint("k", fmt.Sprintf("%05d", i)), accountant.PingFacts{}, pingT0) // all tied at pingT0
	}
	s.Put("newcomer", accountant.PingFacts{}, pingT0.Add(time.Second))
	if got, want := s.Len(), PingStoreTrimTo; got != want {
		t.Fatalf("len after trim = %d, want %d", got, want)
	}
	trimmed := PingStoreMax + 1 - PingStoreTrimTo
	// Ties break by key, ascending, so the lexicographically-smallest keys are the ones trimmed.
	for i := 0; i < trimmed; i++ {
		if _, ok := s.Take(fmt.Sprint("k", fmt.Sprintf("%05d", i))); ok {
			t.Fatalf("k%05d has the lowest tied key and must be gone", i)
		}
	}
	for i := trimmed; i < PingStoreMax; i++ {
		if _, ok := s.Take(fmt.Sprint("k", fmt.Sprintf("%05d", i))); !ok {
			t.Fatalf("k%05d has a higher tied key and must survive", i)
		}
	}
}

func TestPingStoreDropKeepsANewerWindow(t *testing.T) {
	s := NewPingStore()
	s.Put("k", accountant.PingFacts{PingWindow: "w2"}, pingT0)
	s.Drop("k", "w1") // the request read w1; w2 is a newer ping
	if _, ok := s.Peek("k"); !ok {
		t.Fatal("a newer ping's facts must stay")
	}
	s.Drop("k", "")
	if _, ok := s.Peek("k"); ok {
		t.Fatal("an empty window drops whatever is there")
	}
}

// TestPingStoreTakeOnAbsentKeyTouchesNothing pins the fix for accountant#167 round 1: Take on an
// absent key must not call Drop and so must not remove a Put that races in right after the read.
func TestPingStoreTakeOnAbsentKeyTouchesNothing(t *testing.T) {
	s := NewPingStore()
	if _, ok := s.Take("k"); ok {
		t.Fatal("Take on an empty store must report ok=false")
	}
	// A Put that lands after the failed Take must survive: Take must not have deleted it.
	s.Put("k", accountant.PingFacts{PingWindow: "w1"}, pingT0)
	f, ok := s.Peek("k")
	if !ok || f.PingWindow != "w1" {
		t.Fatalf("Peek = %+v, %v; want w1, true (a racing Put must survive an absent-key Take)", f, ok)
	}
}

// TestPingStoreTakeRemovesWhatItReturns pins Take's one-critical-section contract: it must remove
// exactly the entry it read, atomically, not re-derive a window to pass to Drop.
func TestPingStoreTakeRemovesWhatItReturns(t *testing.T) {
	s := NewPingStore()
	s.Put("k", accountant.PingFacts{PingWindow: "w1"}, pingT0)
	f, ok := s.Take("k")
	if !ok || f.PingWindow != "w1" {
		t.Fatalf("Take = %+v, %v; want w1, true", f, ok)
	}
	if _, ok := s.Peek("k"); ok {
		t.Fatal("Take must remove the entry it returned")
	}
}

// TestPingStoreTakeIsExclusive pins the race both reviewers found in a two-lock Take (Peek, then a
// separate Drop): many concurrent takers of the same key must never let more than one see ok=true.
// A Peek-then-Drop implementation lets a second goroutine's Peek run before the first's Drop, so
// both read the same facts; this stress test, run with -race, reliably reproduces that interleaving
// against the old shape and must find exactly one winner against the fixed one-lock Take.
func TestPingStoreTakeIsExclusive(t *testing.T) {
	const tries = 200
	for i := 0; i < tries; i++ {
		s := NewPingStore()
		s.Put("k", accountant.PingFacts{PingWindow: "w1"}, pingT0)
		var wins atomic.Int64
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, ok := s.Take("k"); ok {
					wins.Add(1)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("try %d: %d goroutines won Take(\"k\"), want exactly 1", i, wins.Load())
		}
	}
}

// TestPingStorePutUnderConcurrencyStaysConsistent runs concurrent Put/Peek/Take against the trim
// path with -race: the trim's sort-and-delete pass must stay correct (no double-delete, no missed
// entry) even while other goroutines read and take concurrently. Half the goroutines never take
// their own keys, so the store actually crosses PingStoreMax and the sort-and-delete block in Put
// runs while the other half's Peek/Take calls race it (review of PR #181 round 1: an earlier
// version of this test Took every key it Put in the same iteration, so the store never held more
// than 16 entries and the trim block never ran).
func TestPingStorePutUnderConcurrencyStaysConsistent(t *testing.T) {
	s := NewPingStore()
	var wg sync.WaitGroup
	const perGoroutine = PingStoreMax/8 + 100 // 8 writers alone cross PingStoreMax
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				key := fmt.Sprint("g", g, "k", i)
				s.Put(key, accountant.PingFacts{PingWindow: "w"}, pingT0.Add(time.Duration(g*perGoroutine+i)*time.Millisecond))
				if g%2 == 0 {
					// Half the goroutines also Peek/Take a key, concurrently with Puts (from this
					// goroutine and others) that may be mid-trim.
					s.Peek(key)
					s.Take(key)
				}
			}
		}(g)
	}
	wg.Wait()
}
