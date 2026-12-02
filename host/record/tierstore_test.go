package record

import (
	"fmt"
	"testing"
)

func TestTierStoreGetSet(t *testing.T) {
	s := NewTierStore()
	if _, ok := s.Get("k"); ok {
		t.Fatal("a new key must be unknown")
	}
	s.Set("k", true)
	if oneHour, ok := s.Get("k"); !ok || !oneHour {
		t.Fatalf("Get = %v %v, want true true", oneHour, ok)
	}
	s.Set("k", false)
	if oneHour, ok := s.Get("k"); !ok || oneHour {
		t.Fatalf("Get after reset = %v %v, want false true", oneHour, ok)
	}
}

func TestTierStoreNilSafe(t *testing.T) {
	var s *TierStore
	s.Set("k", true) // must not panic
	if oneHour, ok := s.Get("k"); oneHour || ok {
		t.Fatalf("nil store Get = %v %v, want false false", oneHour, ok)
	}
}

// At the cap a new key resets the whole map, unlike the other two stores: a thread that lost its
// entry meets the asked tier again, which is the behavior before the entry existed.
func TestTierStoreResetsWhenFull(t *testing.T) {
	s := NewTierStore()
	for i := 0; i < tierStoreMax; i++ {
		s.Set(fmt.Sprint("k", i), true)
	}
	if n := len(s.m); n != tierStoreMax {
		t.Fatalf("len = %d, want %d", n, tierStoreMax)
	}
	// A key already present at the cap overwrites, it does not reset.
	s.Set("k0", false)
	if n := len(s.m); n != tierStoreMax {
		t.Fatalf("len after overwrite = %d, want %d", n, tierStoreMax)
	}
	// A new key at the cap resets the whole map, then stores itself.
	s.Set("new", true)
	if n := len(s.m); n != 1 {
		t.Fatalf("len after reset = %d, want 1", n)
	}
	if oneHour, ok := s.Get("new"); !ok || !oneHour {
		t.Fatal("the new key must survive the reset")
	}
	if _, ok := s.Get("k1"); ok {
		t.Fatal("an old key must be gone after the reset")
	}
}
