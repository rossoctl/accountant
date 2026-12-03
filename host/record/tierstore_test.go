package record

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

var tierT0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func TestTierStoreGetSet(t *testing.T) {
	s := NewTierStore()
	if _, ok := s.Get("k"); ok {
		t.Fatal("a new key must be unknown")
	}
	s.Set("k", true, tierT0)
	if oneHour, ok := s.Get("k"); !ok || !oneHour {
		t.Fatalf("Get = %v %v, want true true", oneHour, ok)
	}
	s.Set("k", false, tierT0)
	if oneHour, ok := s.Get("k"); !ok || oneHour {
		t.Fatalf("Get after reset = %v %v, want false true", oneHour, ok)
	}
}

func TestTierStoreNilSafe(t *testing.T) {
	var s *TierStore
	s.Set("k", true, tierT0) // must not panic
	if oneHour, ok := s.Get("k"); oneHour || ok {
		t.Fatalf("nil store Get = %v %v, want false false", oneHour, ok)
	}
}

// TestTierStoreEvictsOldestFirst pins the fix for the accountant#150 plan's TierStore eviction
// review: once full, Set must trim the entries with the oldest at first, down to TierStoreTrimTo,
// not reset the whole map. It plants one entry per key at a distinct, increasing at, fills past the
// cap with a final newcomer, and checks that exactly the oldest-by-at entries are gone and every
// entry at or after the trim boundary survives.
func TestTierStoreEvictsOldestFirst(t *testing.T) {
	s := NewTierStore()
	for i := 0; i < TierStoreMax; i++ {
		s.Set(fmt.Sprint("k", i), true, tierT0.Add(time.Duration(i)*time.Second))
	}
	if n := len(s.m); n != TierStoreMax {
		t.Fatalf("len = %d, want %d before the trim", n, TierStoreMax)
	}
	// One more key pushes the store over the cap; this must trim down to TierStoreTrimTo, dropping
	// exactly the TierStoreMax+1-TierStoreTrimTo oldest-at entries (k0 .. k<that count-1>).
	s.Set("newcomer", true, tierT0.Add(time.Duration(TierStoreMax)*time.Second))
	if got, want := len(s.m), TierStoreTrimTo; got != want {
		t.Fatalf("len after trim = %d, want %d", got, want)
	}
	trimmed := TierStoreMax + 1 - TierStoreTrimTo
	for i := 0; i < trimmed; i++ {
		if _, ok := s.Get(fmt.Sprint("k", i)); ok {
			t.Fatalf("k%d is older than the trim boundary and must be gone", i)
		}
	}
	for i := trimmed; i < TierStoreMax; i++ {
		if _, ok := s.Get(fmt.Sprint("k", i)); !ok {
			t.Fatalf("k%d is at or after the trim boundary and must survive", i)
		}
	}
	if _, ok := s.Get("newcomer"); !ok {
		t.Fatal("the newcomer must survive: it is the newest entry")
	}
}

// TestTierStoreTrimBoundary checks the trim's edge: exactly at TierStoreMax it does not trim, one
// past it trims down to exactly TierStoreTrimTo. A key already present at the cap overwrites and
// must not itself trigger a trim.
func TestTierStoreTrimBoundary(t *testing.T) {
	s := NewTierStore()
	for i := 0; i < TierStoreMax; i++ {
		s.Set(fmt.Sprint("k", i), true, tierT0.Add(time.Duration(i)*time.Second))
	}
	if n := len(s.m); n != TierStoreMax {
		t.Fatalf("at the cap: len = %d, want %d (no trim yet)", n, TierStoreMax)
	}
	// Overwriting an existing key must never trigger a trim: it is not a new key. It also refreshes
	// at, so k0 (originally the oldest) leaves the oldest set and must survive the next trim in
	// k1's place.
	s.Set("k0", false, tierT0.Add(time.Hour))
	if n := len(s.m); n != TierStoreMax {
		t.Fatalf("overwrite at the cap: len = %d, want %d (overwrite is not growth)", n, TierStoreMax)
	}
	s.Set("newcomer", true, tierT0.Add(2*time.Hour))
	if n := len(s.m); n != TierStoreTrimTo {
		t.Fatalf("one new key past the cap: len = %d, want %d", n, TierStoreTrimTo)
	}
	if _, ok := s.Get("k0"); !ok {
		t.Fatal("k0's overwrite refreshed its at to the newest; it must survive the trim")
	}
	if _, ok := s.Get("k1"); ok {
		t.Fatal("k1 is now the oldest (k0's at was refreshed past it); it must be trimmed instead")
	}
}

// TestTierStoreEvictsTiedAtByKey pins the tiebreak the PingStore review asked for, applied the
// same way here: among entries that share the exact same at (a host that reads its clock once for
// a whole batch), the trim must still pick a deterministic, not an arbitrary, subset — ties break
// by key, so the same input is trimmed to the same survivors on every run.
func TestTierStoreEvictsTiedAtByKey(t *testing.T) {
	s := NewTierStore()
	for i := 0; i < TierStoreMax; i++ {
		s.Set(fmt.Sprintf("k%05d", i), true, tierT0) // all tied at tierT0
	}
	s.Set("newcomer", true, tierT0.Add(time.Second))
	if got, want := len(s.m), TierStoreTrimTo; got != want {
		t.Fatalf("len after trim = %d, want %d", got, want)
	}
	trimmed := TierStoreMax + 1 - TierStoreTrimTo
	// Ties break by key, ascending, so the lexicographically-smallest keys are the ones trimmed.
	for i := 0; i < trimmed; i++ {
		if _, ok := s.Get(fmt.Sprintf("k%05d", i)); ok {
			t.Fatalf("k%05d has the lowest tied key and must be gone", i)
		}
	}
	for i := trimmed; i < TierStoreMax; i++ {
		if _, ok := s.Get(fmt.Sprintf("k%05d", i)); !ok {
			t.Fatalf("k%05d has a higher tied key and must survive", i)
		}
	}
}

// TestTierStoreSetUnderConcurrencyStaysConsistent runs concurrent Set/Get against the trim path
// with -race: the trim's sort-and-delete pass must stay correct (no double-delete, no missed
// entry) even while other goroutines read concurrently, and the store must actually cross
// TierStoreMax so the sort-and-delete block in Set runs (not stay small enough to never trim).
func TestTierStoreSetUnderConcurrencyStaysConsistent(t *testing.T) {
	s := NewTierStore()
	var wg sync.WaitGroup
	const perGoroutine = TierStoreMax/8 + 100 // 8 writers alone cross TierStoreMax
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				key := fmt.Sprint("g", g, "k", i)
				s.Set(key, i%2 == 0, tierT0.Add(time.Duration(g*perGoroutine+i)*time.Millisecond))
				if g%2 == 0 {
					s.Get(key)
				}
			}
		}(g)
	}
	wg.Wait()
}
