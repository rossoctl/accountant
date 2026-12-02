package record

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rossoctl/accountant"
)

func TestPingStoreTakeDeletesAndOverwriteKeepsLatest(t *testing.T) {
	s := NewPingStore()
	s.Put("k", accountant.PingFacts{PingWindow: "a"})
	s.Put("k", accountant.PingFacts{PingWindow: "b"})
	f, ok := s.Take("k")
	if !ok || f.PingWindow != "b" {
		t.Fatalf("%+v %v", f, ok)
	}
	if _, ok := s.Take("k"); ok {
		t.Fatal("take must delete")
	}
	var nilStore *PingStore
	nilStore.Put("k", accountant.PingFacts{})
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
		s.Put(fmt.Sprint("k", i), accountant.PingFacts{PingWindow: "w"})
	}
	if s.Len() > PingStoreMax {
		t.Fatalf("len %d > %d", s.Len(), PingStoreMax)
	}
	if _, ok := s.Take(fmt.Sprint("k", PingStoreMax+499)); !ok {
		t.Fatal("the newest entry must survive")
	}
}

func TestPingStoreDropKeepsANewerWindow(t *testing.T) {
	s := NewPingStore()
	s.Put("k", accountant.PingFacts{PingWindow: "w2"})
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
	s.Put("k", accountant.PingFacts{PingWindow: "w1"})
	f, ok := s.Peek("k")
	if !ok || f.PingWindow != "w1" {
		t.Fatalf("Peek = %+v, %v; want w1, true (a racing Put must survive an absent-key Take)", f, ok)
	}
}

// TestPingStoreTakeRemovesWhatItReturns pins Take's one-critical-section contract: it must remove
// exactly the entry it read, atomically, not re-derive a window to pass to Drop.
func TestPingStoreTakeRemovesWhatItReturns(t *testing.T) {
	s := NewPingStore()
	s.Put("k", accountant.PingFacts{PingWindow: "w1"})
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
		s.Put("k", accountant.PingFacts{PingWindow: "w1"})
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
