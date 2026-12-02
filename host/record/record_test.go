package record

import "testing"

// TestPingKey pins the NUL-join format PingStore and TierStore share. A later change to the join
// would silently split the two stores' keys for the same thread (review of accountant#167).
func TestPingKey(t *testing.T) {
	if got, want := PingKey("s", "main"), "s\x00main"; got != want {
		t.Fatalf("PingKey(%q, %q) = %q, want %q", "s", "main", got, want)
	}
	// A session id and a thread id must not be able to produce another pair's key: "ab"+"c" and
	// "a"+"bc" must differ once joined, which the NUL separator (not concatenation) guarantees.
	k1 := PingKey("ab", "c")
	k2 := PingKey("a", "bc")
	if k1 == k2 {
		t.Fatalf("PingKey(%q, %q) == PingKey(%q, %q) == %q, want distinct keys", "ab", "c", "a", "bc", k1)
	}
}
