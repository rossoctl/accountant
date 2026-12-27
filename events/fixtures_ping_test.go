package events

import (
	"testing"
	"time"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/log"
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

// TestThreadOfThreeRequestsWithPingAndRescue is the §11 checklist fixture "one thread of three
// requests with one ping and a rescue": body.out.common_prefix growing across a thread's requests
// through Emitter.Request's own per-thread state (threadstate.go), with a keep-alive ping between
// requests 2 and 3 whose window the third request's rescue reports. This is the end-to-end path the
// unit-level commonPrefix test (structure_test.go) and the ping/rescue fixture above (which emits no
// Request before the rescuing one) do not cover: three real Emitter.Request calls building the
// per-thread state up, and a ping joining into the middle of the sequence.
func TestThreadOfThreeRequestsWithPingAndRescue(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)

	session, thread := "s1", "main"
	body1 := accountant.NewBody(nil, nil, [][]byte{[]byte("hello")})
	body2 := accountant.NewBody(nil, nil, [][]byte{[]byte("hello"), []byte("world")})
	body3 := accountant.NewBody(nil, nil, [][]byte{[]byte("hello"), []byte("world"), []byte("!")})

	req := func(turn int, forwarded accountant.Body, result *accountant.Result) Request {
		return Request{
			Meta:      accountant.RequestMeta{Session: session},
			Thread:    accountant.Thread{ID: thread},
			Forwarded: forwarded,
			Result:    result,
			Host:      HostFacts{Identity: IdentityFacts{ThreadTurn: ptrInt(turn)}},
		}
	}

	e.Request(req(1, body1, nil))
	if len(l.records) != 1 {
		t.Fatalf("got %d records after request 1, want 1", len(l.records))
	}
	if hasAttr(l.records[0], "body.out.common_prefix.bytes") {
		t.Errorf("request 1: common_prefix present, want absent (first request of the thread)")
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	window := accountant.PingWindowID(thread, start)
	e.Ping(Ping{
		Ping:   accountant.Ping{Session: session, ThreadID: thread, At: start},
		Window: window,
		Host:   PingHostFacts{Fields: PingHostFields{Kind: "plain", Outcome: "sent"}},
	})
	if len(l.records) != 2 {
		t.Fatalf("got %d records after the ping, want 2", len(l.records))
	}

	e.Request(req(2, body2, nil))
	if len(l.records) != 3 {
		t.Fatalf("got %d records after request 2, want 3", len(l.records))
	}
	rec2 := l.records[2]
	if got := int64Attr(rec2, "body.out.common_prefix.index"); got != 0 {
		t.Errorf("request 2: common_prefix.index = %d, want 0 (body1 is the whole shared prefix)", got)
	}
	bytes2 := int64Attr(rec2, "body.out.common_prefix.bytes")
	if bytes2 <= 0 {
		t.Fatalf("request 2: common_prefix.bytes = %d, want > 0", bytes2)
	}

	wantWindowHash := e.hasher.idHash("change", window)
	res3 := &accountant.Result{
		CacheEffects: []accountant.CacheEffect{{ID: "ce:1", Kind: accountant.EffectRescue, ChangeID: window}},
	}
	e.Request(req(3, body3, res3))
	if len(l.records) != 4 {
		t.Fatalf("got %d records after request 3, want 4", len(l.records))
	}
	rec3 := l.records[3]

	// common_prefix grew: request 3 shares one more position (body1+body2) with request 2's forwarded
	// body than request 2 shared with request 1's.
	if got := int64Attr(rec3, "body.out.common_prefix.index"); got != 1 {
		t.Errorf("request 3: common_prefix.index = %d, want 1 (body1+body2 now shared)", got)
	}
	bytes3 := int64Attr(rec3, "body.out.common_prefix.bytes")
	if bytes3 <= bytes2 {
		t.Errorf("request 3: common_prefix.bytes = %d, want > request 2's %d", bytes3, bytes2)
	}

	// The rescue on request 3 reports the same window the ping used, joined by the hashed change id.
	s, ok := stringAttr(rec3, "cache.effects")
	if !ok {
		t.Fatalf("request 3: cache.effects absent")
	}
	var effects []map[string]any
	if err := unmarshalString(s, &effects); err != nil {
		t.Fatalf("cache.effects is not valid JSON: %v (%q)", err, s)
	}
	if len(effects) != 1 || effects[0]["change"] != wantWindowHash {
		t.Errorf("request 3: cache.effects = %v, want one entry with change = %q", effects, wantWindowHash)
	}
	if got := int64Attr(rec3, "thread.turn"); got != 3 {
		t.Errorf("request 3: thread.turn = %d, want 3", got)
	}
}

// TestPrefixAtMessagesAbsentWithoutOption checks that body.out.prefix_at_messages is not sent at all
// when the Emitter was built without WithPrefixAtMessages: not even an empty list (docs/events/events.md
// §6.5, prefix_at_messages is off by default).
func TestPrefixAtMessagesAbsentWithoutOption(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l) // no WithPrefixAtMessages

	e.Request(Request{
		Meta:      accountant.RequestMeta{Session: "s1"},
		Thread:    accountant.Thread{ID: "main"},
		Forwarded: accountant.NewBody(nil, nil, [][]byte{[]byte("hello"), []byte("world")}),
	})

	rec := l.records[0]
	if hasAttr(rec, "body.out.prefix_at_messages") {
		t.Errorf("body.out.prefix_at_messages present, want absent (WithPrefixAtMessages not set)")
	}
}

// TestPrefixAtMessagesOnlyOnBodyOut checks that prefix_at_messages, when turned on, is sent only on
// body.out, never on body.in: the field's use case (cache replay against what the provider actually
// cached) only needs the forwarded body (docs/events/events.md §6.5).
func TestPrefixAtMessagesOnlyOnBodyOut(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithPrefixAtMessages())

	e.Request(Request{
		Meta:      accountant.RequestMeta{Session: "s1"},
		Thread:    accountant.Thread{ID: "main"},
		Client:    accountant.NewBody(nil, nil, [][]byte{[]byte("hello"), []byte("world")}),
		Forwarded: accountant.NewBody(nil, nil, [][]byte{[]byte("hello"), []byte("world")}),
	})

	rec := l.records[0]
	if hasAttr(rec, "body.in.prefix_at_messages") {
		t.Errorf("body.in.prefix_at_messages present, want absent (body.out only)")
	}
	if !hasAttr(rec, "body.out.prefix_at_messages") {
		t.Errorf("body.out.prefix_at_messages absent, want present (WithPrefixAtMessages set)")
	}
}

// TestPrefixAtMessagesAbsentOnDeniedResponse checks that body.out.prefix_at_messages, like the rest of
// body.out, is skipped on a denied response: the request never went upstream (docs/events/events.md
// §6.5, §6.6).
func TestPrefixAtMessagesAbsentOnDeniedResponse(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithPrefixAtMessages())

	denied := "denied"
	e.Request(Request{
		Meta:      accountant.RequestMeta{Session: "s1"},
		Thread:    accountant.Thread{ID: "main"},
		Forwarded: accountant.NewBody(nil, nil, [][]byte{[]byte("would have been forwarded")}),
		Host:      HostFacts{Response: ResponseFacts{ErrorKind: &denied}},
	})

	rec := l.records[0]
	if hasAttr(rec, "body.out.prefix_at_messages") {
		t.Errorf("body.out.prefix_at_messages present on a denied request, want absent")
	}
}

// TestPrefixAtMessagesSharedPrefixDivergesAtMessageGranularity is the new field's own worked case: two
// requests of a thread share messages 1 and 2 but diverge at message 3. prefix_at_messages must report
// equal hashes for the shared messages and a different hash from message 3 on -- something
// common_prefix alone (end-to-end against only the previous request) also shows here, but
// prefix_at_messages exposes it at every message, not only at the end of the shared run, and its bytes
// must be the cumulative total across all three sections, not just the messages seen so far.
func TestPrefixAtMessagesSharedPrefixDivergesAtMessageGranularity(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithPrefixAtMessages())

	tool := [][]byte{[]byte("tool-decl")}
	sys := [][]byte{[]byte("system-prompt")}
	m1, m2 := []byte("message one"), []byte("message two")

	req1 := accountant.NewBody(tool, sys, [][]byte{m1, m2, []byte("message three A")})
	req2 := accountant.NewBody(tool, sys, [][]byte{m1, m2, []byte("message three B")})

	e.Request(Request{
		Meta:      accountant.RequestMeta{Session: "s1"},
		Thread:    accountant.Thread{ID: "main"},
		Forwarded: req1,
	})
	e.Request(Request{
		Meta:      accountant.RequestMeta{Session: "s1"},
		Thread:    accountant.Thread{ID: "main"},
		Forwarded: req2,
	})

	list1 := prefixAtMessagesList(t, l.records[0])
	list2 := prefixAtMessagesList(t, l.records[1])
	if len(list1) != 3 || len(list2) != 3 {
		t.Fatalf("got %d/%d entries, want 3/3 (one per message)", len(list1), len(list2))
	}

	if list1[0].Hash != list2[0].Hash {
		t.Errorf("message 1 hash differs across requests, want equal (shared prefix)")
	}
	if list1[1].Hash != list2[1].Hash {
		t.Errorf("message 2 hash differs across requests, want equal (shared prefix)")
	}
	if list1[2].Hash == list2[2].Hash {
		t.Errorf("message 3 hash equal across requests, want different (bodies diverge there)")
	}

	// bytes is the cumulative total across tools, system and messages, not only the messages section:
	// tool (9) + system (13) + message 1 (11) = 33; + message 2 (11) = 44; + message three A (15) = 59.
	wantBytes0 := len(tool[0]) + len(sys[0]) + len(m1)
	if list1[0].Bytes != wantBytes0 {
		t.Errorf("entry 0 bytes = %d, want %d (cumulative across tools+system+messages)", list1[0].Bytes, wantBytes0)
	}
	wantBytes1 := wantBytes0 + len(m2)
	if list1[1].Bytes != wantBytes1 {
		t.Errorf("entry 1 bytes = %d, want %d", list1[1].Bytes, wantBytes1)
	}
	if list1[2].Bytes <= list1[1].Bytes {
		t.Errorf("entry 2 bytes = %d, want > entry 1 bytes %d", list1[2].Bytes, list1[1].Bytes)
	}
}

// prefixAtMessagesList unmarshals body.out.prefix_at_messages from r, failing the test if it is absent
// or not valid JSON.
func prefixAtMessagesList(t *testing.T, r log.Record) []prefixAtMessagesEntry {
	t.Helper()
	s, ok := stringAttr(r, "body.out.prefix_at_messages")
	if !ok {
		t.Fatalf("body.out.prefix_at_messages absent")
	}
	var list []prefixAtMessagesEntry
	if err := unmarshalString(s, &list); err != nil {
		t.Fatalf("body.out.prefix_at_messages is not valid JSON: %v (%q)", err, s)
	}
	return list
}
