// Package record holds the bounded, concurrency-safe stores a provider-API proxy keeps beside the
// accountant to price a request's cache entry across turns: the ping store, the sibling store and
// the tier store. Every host built on accountant keeps these three, and each wrote the same stores
// on its own before this package existed (accountant#150).
//
// Each store is per key, bounded, and safe for concurrent use. A nil store pointer is a no-op, so a
// host that prices without one passes nil and reads empty. The stores hold only the library's
// hash-and-size Body and plain facts, never request content (R2).
//
//   - PingStore remembers the latest keep-alive ping's accountant.PingFacts for a thread until the
//     thread's next real request takes them.
//   - SiblingStore remembers each thread's last forwarded body, to give accountant.EntryFacts.SharedWarm:
//     the prefix another thread of the session already kept warm, which a keep-alive rescue must not
//     credit again (R54).
//   - TierStore remembers whether a thread's last write was billed at the one-hour tier, which the
//     rule for a downgraded entry TTL reads after the response.
//
// Recorder runs the accountant calls around one request and composes the three stores with the
// accountant.Trackers and a thinkcount.Table. A host builds one with NewRecorder and calls Begin
// (open the record with the client body), End (record the operations, the thread and the forwarded
// body, and set EntryFacts.SharedWarm from the SiblingStore), ComputeSafe (price the request, and
// fail open on a library panic) and Price (gate on the structural reasons that remain once a record
// is open, then compute, then spend the thread's ping facts). BeginErr is Begin, plus the client
// body's parse error: a host that wants no record at all for an invalid body checks the error and
// calls Drop instead of End/Price, rather than take Begin's default of an empty-body record. It
// knows no host concept: a host maps its own primary-thread name onto "main" before it calls the
// Recorder.
//
// The stores are key-agnostic: PingStore and TierStore take a plain string key, so the host chooses
// its own key format. PingKey gives the one format both expect, session and thread joined, so a host
// that keeps both stores builds the key the same way for each. The thread id is the one the library
// sees. A host maps its own primary-thread name onto the library's first (the library calls it
// "main"); that mapping depends on the host's own thread identifiers, so it stays with the host, and
// the host passes the mapped id to PingKey.
//
// This module is separate from the accountant root module for the reason the whole host module is
// (a host needs a JSON library the root module's stdlib-only rule, R3, forbids). The stores
// themselves import only accountant and the standard library. The package knows no host: no sweep,
// no preset, no host component name, only sessions, threads, pings and the generic cache facts the
// root module defines.
package record

// PingKey is the key PingStore and TierStore keep one thread's facts under: the session id and the
// thread id joined by a NUL byte. threadID is the id the library sees ("main" for the first thread).
// A host that keeps both stores builds the key with this one function, so a ping facts entry and a
// tier entry for the same thread share a key.
func PingKey(session, threadID string) string { return session + "\x00" + threadID }
