package events

import (
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

// TestRefusedPingFillsIdentityButNotUsage is the §11 checklist fixture "refused ping": a ping that
// never reached the host's engine. ping.go's doc comment: "A refused ping fills Session, ThreadID,
// Model and Host too; only Usage stays zero." The record must still emit, with the identity fields
// present and encoded, cg.ping.outcome/refuse_reason present, and cg.ping.tokens absent: tokens are
// sent only for an outcome of "sent" (encodePing), so a refused ping's zero Usage encodes as absence,
// not as a zero tier map (§6.10, E4).
func TestRefusedPingFillsIdentityButNotUsage(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	p := Ping{
		Ping: accountant.Ping{
			Session:  "s1",
			ThreadID: "main",
			Model:    "claude-x",
			Host:     "anthropic",
			At:       time.Now(),
			// Usage is the zero value: the ping never reached the engine, so it billed nothing.
		},
		Host: PingHostFacts{
			Identity: IdentityFacts{UserHash: "u1"},
			Fields: PingHostFields{
				Kind:         "plain",
				Outcome:      "refused",
				RefuseReason: "cost_ceiling",
			},
		},
	}
	e.Ping(p)

	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1", len(l.records))
	}
	rec := l.records[0]

	if !hasAttr(rec, "session_hash") {
		t.Errorf("session_hash absent, want present (Session is filled on a refused ping)")
	}
	if !hasAttr(rec, "user_hash") {
		t.Errorf("user_hash absent, want present (Host.Identity is filled on a refused ping)")
	}
	if !hasAttr(rec, "thread.id") {
		t.Errorf("thread.id absent, want present (ThreadID is filled on a refused ping)")
	}

	if got, ok := stringAttr(rec, "cg.ping.outcome"); !ok || got != "refused" {
		t.Errorf("cg.ping.outcome = %q, %v, want %q, true", got, ok, "refused")
	}
	if got, ok := stringAttr(rec, "cg.ping.refuse_reason"); !ok || got != "cost_ceiling" {
		t.Errorf("cg.ping.refuse_reason = %q, %v, want %q, true", got, ok, "cost_ceiling")
	}

	// Usage stays zero: cg.ping.tokens is absent (sent only for outcome "sent"), not a zero tier map.
	if hasAttr(rec, "cg.ping.tokens") {
		t.Errorf("cg.ping.tokens present on a refused ping, want absent (E4: a zero Usage is unsent, not zero)")
	}
}

// TestRescueWindowSharesChangeIDAcrossPingsAndEffect is the §11 checklist fixture "rescue window":
// two pings in the same keep-alive window, then a request whose Result reports the rescue that
// window earned. The accountant library keys both by accountant.PingWindowID(thread, start)
// (internal/engine/ping.go): PingOps uses it as the ChangeID of the ping's own spend and as
// EntryFacts.PingWindow, so a later rescue's CacheEffect.ChangeID is the same string. cg.ping.window
// (encodePing) and cache.effects[].change (cacheEffectsJSON) both hash it with id_hash("change", ...),
// so the two events join on the same hashed value (docs/events/events.md §6.10, §6.8/§6.9).
func TestRescueWindowSharesChangeIDAcrossPingsAndEffect(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	thread := "main"
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	window := accountant.PingWindowID(thread, start)
	wantWindowHash := e.hasher.idHash("change", window)

	ping1 := Ping{
		Ping:   accountant.Ping{Session: "s1", ThreadID: thread, At: start, Usage: accountant.CallUsage{Usage: accountant.Usage{Input: 100}}},
		Window: window,
		Host: PingHostFacts{
			Fields: PingHostFields{Kind: "plain", Index: ptrInt(1), Outcome: "sent", Currency: "usd"},
		},
	}
	ping2 := Ping{
		Ping:   accountant.Ping{Session: "s1", ThreadID: thread, At: start.Add(time.Minute), Usage: accountant.CallUsage{Usage: accountant.Usage{Input: 100}}},
		Window: window,
		Host: PingHostFacts{
			Fields: PingHostFields{Kind: "plain", Index: ptrInt(2), Outcome: "sent", Currency: "usd"},
		},
	}
	e.Ping(ping1)
	e.Ping(ping2)

	if len(l.records) != 2 {
		t.Fatalf("got %d ping records, want 2", len(l.records))
	}
	for i, rec := range l.records {
		if got, ok := stringAttr(rec, "cg.ping.window"); !ok || got != wantWindowHash {
			t.Errorf("ping %d: cg.ping.window = %q, %v, want %q, true", i, got, ok, wantWindowHash)
		}
	}
	if got := int64Attr(l.records[0], "cg.ping.index"); got != 1 {
		t.Errorf("ping 0: cg.ping.index = %d, want 1", got)
	}
	if got := int64Attr(l.records[1], "cg.ping.index"); got != 2 {
		t.Errorf("ping 1: cg.ping.index = %d, want 2", got)
	}

	// The window earns a rescue: the next real request's Result reports a CacheEffect keyed by the
	// same window string.
	res := &accountant.Result{
		CacheEffects: []accountant.CacheEffect{
			{ID: "ce:1", Kind: accountant.EffectRescue, ChangeID: window},
		},
	}
	e.Request(Request{Result: res})

	if len(l.records) != 3 {
		t.Fatalf("got %d records after the request, want 3", len(l.records))
	}
	reqRec := l.records[2]
	s, ok := stringAttr(reqRec, "cache.effects")
	if !ok {
		t.Fatalf("cache.effects absent on the rescuing request")
	}
	var effects []map[string]any
	if err := unmarshalString(s, &effects); err != nil {
		t.Fatalf("cache.effects is not valid JSON: %v (%q)", err, s)
	}
	if len(effects) != 1 {
		t.Fatalf("got %d cache effects, want 1", len(effects))
	}
	if got := effects[0]["kind"]; got != "rescue" {
		t.Errorf("cache.effects[0].kind = %v, want rescue", got)
	}
	if got := effects[0]["change"]; got != wantWindowHash {
		t.Errorf("cache.effects[0].change = %v, want %q (the same hash as cg.ping.window)", got, wantWindowHash)
	}
}
