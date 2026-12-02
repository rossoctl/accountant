package events

import (
	"strings"
	"testing"
)

func validKey() []byte { return []byte(strings.Repeat("k", minHasherKeyLen)) }

func TestNewHasher(t *testing.T) {
	tests := []struct {
		name      string
		key       []byte
		hashKeyID string
		wantErr   bool
	}{
		{"ok", validKey(), "study1", false},
		{"ok with punctuation", validKey(), "study-1.a_b", false},
		{"key too short", []byte("short"), "study1", true},
		{"empty hash key id", validKey(), "", true},
		{"hash key id uppercase", validKey(), "Study1", true},
		{"hash key id too long", validKey(), strings.Repeat("a", 33), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, err := NewHasher(tc.key, tc.hashKeyID)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NewHasher(%q, %q): want error, got nil", tc.key, tc.hashKeyID)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewHasher(%q, %q): %v", tc.key, tc.hashKeyID, err)
			}
			if h.HashKeyID() != tc.hashKeyID {
				t.Errorf("HashKeyID() = %q, want %q", h.HashKeyID(), tc.hashKeyID)
			}
		})
	}
}

func TestHasherIDHashDeterministic(t *testing.T) {
	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	a := h.idHash("user", "alice")
	b := h.idHash("user", "alice")
	if a != b {
		t.Fatalf("idHash is not deterministic: %q != %q", a, b)
	}
	if len(a) != 32 {
		t.Fatalf("idHash length = %d, want 32 (16 bytes hex)", len(a))
	}
}

func TestHasherIDHashKindSeparates(t *testing.T) {
	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	// Different kind, same value: must not collide (§5).
	if h.idHash("user", "x") == h.idHash("session", "x") {
		t.Fatalf("idHash collided across kind for the same value")
	}
}

func TestHasherIDHashKeySeparates(t *testing.T) {
	h1, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	h2, err := NewHasher([]byte(strings.Repeat("j", minHasherKeyLen)), "study2")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	if h1.idHash("user", "alice") == h2.idHash("user", "alice") {
		t.Fatalf("idHash collided across different keys")
	}
}
