package events

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
)

// hashKeyIDPattern is the format of a hash_key_id (docs/events/events.md §6.1).
var hashKeyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

// minHasherKeyLen is the shortest HMAC key NewHasher accepts.
const minHasherKeyLen = 32

// Hasher computes the keyed hash of every identifier a host or a client chose (docs/events/events.md §5).
// A Hasher is safe for concurrent use; it holds no mutable state after construction.
type Hasher struct {
	key       []byte
	hashKeyID string
}

// NewHasher builds a Hasher for one deployment's HMAC key. key must be at least 32 bytes, and hashKeyID
// must match ^[a-z0-9][a-z0-9_.-]{0,31}$ (docs/events/events.md §6.1). A key rotation uses a new
// hashKeyID; hashes made with different hashKeyID values never join.
func NewHasher(key []byte, hashKeyID string) (*Hasher, error) {
	if len(key) < minHasherKeyLen {
		return nil, fmt.Errorf("events: hasher key must be at least %d bytes, got %d", minHasherKeyLen, len(key))
	}
	if !hashKeyIDPattern.MatchString(hashKeyID) {
		return nil, fmt.Errorf("events: hash_key_id %q does not match %s", hashKeyID, hashKeyIDPattern)
	}
	k := make([]byte, len(key))
	copy(k, key)
	return &Hasher{key: k, hashKeyID: hashKeyID}, nil
}

// HashKeyID gives the id of the key h was built with (docs/events/events.md §6.1 hash_key_id).
func (h *Hasher) HashKeyID() string { return h.hashKeyID }

// idHash computes id_hash(kind, value) = hex(HMAC-SHA256(key, kind + "\x00" + value)[:16])
// (docs/events/events.md §5). kind names what value is: "user", "session", "thread", "request",
// "provider_request", "tenant", "project", "workload", "host", "tool", "prefix", "change", "config", "call",
// or "x.<key>" for a hashed extra.
func (h *Hasher) idHash(kind, value string) string {
	mac := hmac.New(sha256.New, h.key)
	mac.Write([]byte(kind))
	mac.Write([]byte{0})
	mac.Write([]byte(value))
	sum := mac.Sum(nil)
	return hex.EncodeToString(sum[:16])
}
