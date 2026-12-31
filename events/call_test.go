package events

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// callNames declares the call.reason values and one component, as a host does.
var callNames = Names{
	Components: []string{"summarizer"},
	Enums:      map[string][]string{"call.reason": {"inline", "deferred", "retry_after_error"}},
}

func intp(v int) *int           { return &v }
func floatp(v float64) *float64 { return &v }
func recordAttrs(r log.Record) []attribute.KeyValue {
	var out []attribute.KeyValue
	r.WalkAttributes(func(kv attribute.KeyValue) bool { out = append(out, kv); return true })
	return out
}

// TestCallEventCarriesReasonParentAndTokens checks the §6.15 fields of one late host call: the hashed
// call id and parent request, the declared reason, the model, the tier map and the cost.
func TestCallEventCarriesReasonParentAndTokens(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(callNames))
	at := time.Date(2026, 12, 27, 14, 42, 0, 0, time.UTC)
	e.Call(Call{
		Session:         "s1",
		Thread:          accountant.Thread{ID: "sub:1", Parent: "main"},
		ID:              "call-7",
		ParentRequestID: "req-3",
		At:              at,
		Call: accountant.ModelCall{
			Model: "claude-sonnet-4-5", Host: "api.example",
			Usage:    accountant.CallUsage{Usage: accountant.Usage{Input: 900, CacheWrite: 5000, CacheWrite1h: 5000}, Output: 300},
			Detached: true,
		},
		UsagePresent: true,
		Host: CallHostFacts{
			Identity: IdentityFacts{ThreadTurn: intp(4), ProviderRequestHash: "req_abc"},
			Fields: CallHostFields{
				Reason: "deferred", Component: "summarizer", Purpose: "summary", Outcome: "sent",
				Status: intp(200), LatencyMs: intp(1234), Cost: floatp(3.58), Currency: "usd",
			},
		},
	})
	if len(l.records) != 1 {
		t.Fatalf("got %d records, want 1", len(l.records))
	}
	r := l.records[0]
	if r.EventName() != "accountant.call" {
		t.Errorf("EventName = %q, want accountant.call", r.EventName())
	}
	if !r.Timestamp().Equal(at) {
		t.Errorf("Timestamp = %v, want the call's own time %v", r.Timestamp(), at)
	}
	for key, want := range map[string]string{
		"call.id":                  e.hasher.idHash("call", "call-7"),
		"call.parent_request_hash": e.hasher.idHash("request", "req-3"),
		"call.reason":              "deferred",
		"call.component":           "summarizer",
		"call.purpose":             "summary",
		"call.outcome":             "sent",
		"call.model":               "claude-sonnet-4-5",
		"call.route.host_hash":     e.hasher.idHash("host", "api.example"),
		"call.currency":            "usd",
		"thread.parent":            "main",
		"provider_request_hash":    e.hasher.idHash("provider_request", "req_abc"),
	} {
		if got, ok := stringAttr(r, key); !ok || got != want {
			t.Errorf("%s = %q, %v, want %q", key, got, ok, want)
		}
	}
	for _, key := range []string{"request_hash", "thread.turn", "call.keepalive.window", "call.error.class", "call.error_kind"} {
		if hasAttr(r, key) {
			t.Errorf("%s present, want absent", key)
		}
	}
	if got := int64Attr(r, "call.status"); got != 200 {
		t.Errorf("call.status = %d", got)
	}
	tokens, _ := stringAttr(r, "call.tokens")
	var m map[string]int
	if err := json.Unmarshal([]byte(tokens), &m); err != nil {
		t.Fatalf("call.tokens %q: %v", tokens, err)
	}
	if m["input"] != 900 || m["cache_write_1h"] != 5000 || m["cache_write_5m"] != 0 || m["cache_read"] != 0 || m["output"] != 300 {
		t.Errorf("call.tokens = %v", m)
	}
	v, _ := findAttr(recordAttrs(r), "call.detached")
	if !v.AsBool() {
		t.Errorf("call.detached = false, want true")
	}
	v, _ = findAttr(recordAttrs(r), "call.cost")
	if v.AsFloat64() != 3.58 {
		t.Errorf("call.cost = %v", v.AsFloat64())
	}
}

// TestCallParentJoinsRequestAndSpendOp checks the joins of §6.15: call.parent_request_hash equals the
// parent's request_hash, acct.ops[].call.id equals call.id, and a later rewrite's applied_call equals
// call.id.
func TestCallParentJoinsRequestAndSpendOp(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(callNames))
	e.Request(Request{
		Meta: accountant.RequestMeta{Session: "s1", RequestID: "req-3", At: time.Now()},
		Result: &accountant.Result{Ops: []accountant.PricedOp{
			{OpID: "op1", Kind: accountant.KindSpend, Call: &accountant.ModelCall{Model: "m"}},
			{OpID: "op2", Kind: accountant.KindRewrite},
			{OpID: "op3", Kind: accountant.KindSpend},
		}},
		Host: HostFacts{Ops: OpsHostFacts{
			Calls:        map[string]CallFacts{"op1": {ID: "call-7", Reason: "inline"}, "op3": {Reason: "made_up"}},
			AppliedCalls: map[string]string{"op2": "call-6", "op3": "call-6"},
		}},
	})
	e.Call(Call{Session: "s1", ID: "call-7", ParentRequestID: "req-3", At: time.Now(),
		Host: CallHostFacts{Fields: CallHostFields{Reason: "inline"}}})

	req, call := l.records[0], l.records[1]
	reqHash, _ := stringAttr(req, "request_hash")
	if got, _ := stringAttr(call, "call.parent_request_hash"); got != reqHash {
		t.Errorf("call.parent_request_hash = %q, want the parent's request_hash %q", got, reqHash)
	}
	callID, _ := stringAttr(call, "call.id")
	list := decodeList(t, recordAttrs(req), "acct.ops")
	spend := list[0]["call"].(map[string]any)
	if spend["id"] != callID {
		t.Errorf("acct.ops[0].call.id = %v, want call.id %q", spend["id"], callID)
	}
	if spend["reason"] != "inline" {
		t.Errorf("acct.ops[0].call.reason = %v, want inline", spend["reason"])
	}
	if got := list[1]["applied_call"]; got != e.hasher.idHash("call", "call-6") {
		t.Errorf("acct.ops[1].applied_call = %v", got)
	}
	if _, ok := list[2]["applied_call"]; ok {
		t.Errorf("applied_call on a spend operation, want absent (rewrite only)")
	}
	op3 := list[2]["call"].(map[string]any)
	if op3["reason"] != "other" {
		t.Errorf("undeclared acct.ops[].call.reason = %v, want other", op3["reason"])
	}
	if _, ok := op3["id"]; ok {
		t.Errorf("acct.ops[2].call.id present with no CallFacts.ID, want absent (E4)")
	}
}

// TestCallUnknownValuesBecomeOther checks E1 on every enum of the call event, and E4: no usage, no
// tokens.
func TestCallUnknownValuesBecomeOther(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithNames(callNames))
	e.Call(Call{Session: "s1", At: time.Now(),
		Call:         accountant.ModelCall{Model: "bad model id!", Usage: accountant.CallUsage{Output: 5}},
		UsagePresent: false,
		Host: CallHostFacts{
			Fields: CallHostFields{Reason: "substitute", Component: "nope", Purpose: "poem", Outcome: "maybe",
				ErrorKind: "denied", Currency: "USD",
				Error: &ErrorClassFacts{ProviderType: "Some text here", Class: "weird"}},
			KeepAlive: &KeepAliveFacts{Window: "ka:main:x", Index: intp(1)},
		},
	})
	r := l.records[0]
	for _, key := range []string{"call.reason", "call.component", "call.purpose", "call.outcome", "call.model",
		"call.error_kind", "call.currency", "call.error.provider_type", "call.error.class"} {
		if got, _ := stringAttr(r, key); got != "other" {
			t.Errorf("%s = %q, want other", key, got)
		}
	}
	for _, key := range []string{"call.tokens", "call.id", "call.parent_request_hash", "call.status",
		"call.keepalive.window", "call.keepalive.index"} {
		if hasAttr(r, key) {
			t.Errorf("%s present, want absent (E4, or keep-alive group on a reason that is not keepalive)", key)
		}
	}
}

// TestKeepAliveCallRefusedWithoutOption checks the deprecation switch of §6.15: without
// WithKeepAliveCalls, a Call with reason keepalive is refused (it takes a seq, counts in refused, emits
// nothing), and Ping still emits accountant.ping.
func TestKeepAliveCallRefusedWithoutOption(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)
	e.Call(Call{Session: "s1", At: time.Now(), Host: CallHostFacts{Fields: CallHostFields{Reason: ReasonKeepAlive}}})
	e.Ping(Ping{Ping: accountant.Ping{Session: "s1", At: time.Now()}})
	if len(l.records) != 1 || l.records[0].EventName() != "accountant.ping" {
		t.Fatalf("records = %d, want one accountant.ping", len(l.records))
	}
	if got := e.refused.Load(); got != 1 {
		t.Errorf("refused = %d, want 1", got)
	}
	if got := int64Attr(l.records[0], "producer.seq"); got != 2 {
		t.Errorf("ping producer.seq = %d, want 2 (the refused call used 1)", got)
	}
}

// TestCallKeepAliveSummaryRefreshUnknownBecomesOther checks that an unknown
// KeepAliveFacts.SummaryRefresh falls back to "other" (E1) on the direct Call path (not a converted
// ping), the same as every other call.keepalive.* enum.
func TestCallKeepAliveSummaryRefreshUnknownBecomesOther(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithKeepAliveCalls())
	e.Call(Call{
		Session: "s1", At: time.Now(),
		Host: CallHostFacts{
			Fields:    CallHostFields{Reason: ReasonKeepAlive},
			KeepAlive: &KeepAliveFacts{Window: "ka:main:x", SummaryRefresh: "guessed"},
		},
	})
	if got, ok := stringAttr(l.records[0], "call.keepalive.summary_refresh"); !ok || got != "other" {
		t.Errorf("call.keepalive.summary_refresh = %q, %v, want other", got, ok)
	}
}

// TestPingAsCallWithOption checks that, with WithKeepAliveCalls, Ping emits accountant.call with reason
// keepalive, and every §6.10 field lands in its call.* or call.keepalive.* place. The window hash equals
// cg.ping.window, so the rescue join keeps working.
func TestPingAsCallWithOption(t *testing.T) {
	old := &recordingLogger{}
	eOld := testEmitter(t, old)
	l := &recordingLogger{}
	e := testEmitter(t, l, WithKeepAliveCalls())
	window := accountant.PingWindowID("main", time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC))
	at := time.Date(2026, 12, 27, 14, 4, 30, 0, time.UTC)
	mk := func(outcome string) Ping {
		return Ping{
			Ping: accountant.Ping{Session: "s1", ThreadID: "main", Model: "claude-x", Host: "api.example", At: at,
				Usage: accountant.CallUsage{Usage: accountant.Usage{CacheRead: 8000, Input: 3}, Output: 1}},
			Window: window,
			Host: PingHostFacts{Fields: PingHostFields{
				Kind: "summary", Index: intp(2), Outcome: outcome, ScheduledOffsetMs: intp(270000),
				PrefixTokens: intp(8000), ProjectedCost: floatp(0.01), Cost: floatp(0.009), Currency: "usd",
				RefuseReason: "max_pings", Status: intp(200), LatencyMs: intp(850),
				SummaryRefresh: "paid",
			}},
		}
	}
	eOld.Ping(mk("sent"))
	e.Ping(mk("sent"))
	e.Ping(mk("refused"))

	if len(l.records) != 2 {
		t.Fatalf("got %d records, want 2", len(l.records))
	}
	sent, refused := l.records[0], l.records[1]
	if sent.EventName() != "accountant.call" {
		t.Fatalf("EventName = %q, want accountant.call", sent.EventName())
	}
	if !sent.Timestamp().Equal(at) {
		t.Errorf("Timestamp = %v, want %v", sent.Timestamp(), at)
	}
	pingWindow, _ := stringAttr(old.records[0], "cg.ping.window")
	for key, want := range map[string]string{
		"call.reason":                    "keepalive",
		"call.purpose":                   "summary",
		"call.outcome":                   "sent",
		"call.model":                     "claude-x",
		"call.keepalive.window":          pingWindow,
		"call.keepalive.kind":            "summary",
		"call.keepalive.refuse_reason":   "max_pings",
		"call.keepalive.summary_refresh": "paid",
		"call.currency":                  "usd",
	} {
		if got, ok := stringAttr(sent, key); !ok || got != want {
			t.Errorf("%s = %q, %v, want %q", key, got, ok, want)
		}
	}
	if got := int64Attr(sent, "call.keepalive.index"); got != 2 {
		t.Errorf("call.keepalive.index = %d", got)
	}
	if got := int64Attr(sent, "call.keepalive.scheduled_offset_ms"); got != 270000 {
		t.Errorf("call.keepalive.scheduled_offset_ms = %d", got)
	}
	if got := int64Attr(sent, "call.status"); got != 200 {
		t.Errorf("call.status = %d, want 200", got)
	}
	if got := int64Attr(sent, "call.latency_ms"); got != 850 {
		t.Errorf("call.latency_ms = %d, want 850", got)
	}
	for key, want := range map[string]float64{"call.keepalive.projected_cost": 0.01, "call.cost": 0.009} {
		if got, ok := float64Attr(sent, key); !ok || got != want {
			t.Errorf("%s = %v, %v, want %v", key, got, ok, want)
		}
	}
	oldTokens, _ := stringAttr(old.records[0], "cg.ping.tokens")
	if got, _ := stringAttr(sent, "call.tokens"); got != oldTokens {
		t.Errorf("call.tokens = %q, want cg.ping.tokens %q", got, oldTokens)
	}
	for _, key := range []string{"call.id", "call.parent_request_hash"} {
		if hasAttr(sent, key) {
			t.Errorf("%s present on a converted ping, want absent", key)
		}
	}
	if hasAttr(refused, "call.tokens") {
		t.Errorf("call.tokens present on a refused keep-alive, want absent (E4)")
	}
	for _, r := range l.records {
		r.WalkAttributes(func(kv attribute.KeyValue) bool {
			if len(kv.Key) > 8 && string(kv.Key[:8]) == "cg.ping." {
				t.Errorf("%s on a call event, want no cg.ping.* field", kv.Key)
			}
			return true
		})
	}
	// A Call with reason keepalive is accepted in this mode.
	e.Call(Call{Session: "s1", At: at, Host: CallHostFacts{Fields: CallHostFields{Reason: ReasonKeepAlive}}})
	if len(l.records) != 3 || e.refused.Load() != 0 {
		t.Errorf("keepalive Call refused with WithKeepAliveCalls: records %d, refused %d", len(l.records), e.refused.Load())
	}
}

// TestPingAsCallWithSubstituteCallID checks that, with WithKeepAliveCalls, a ping that stands in for a
// committed call (Ping.CallID set) carries that call's id: call.id equals id_hash("call", CallID), the
// same hash a Call with that ID gives. A plain ping (CallID "") still has no call.id, as
// TestPingAsCallWithOption checks.
func TestPingAsCallWithSubstituteCallID(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l, WithKeepAliveCalls())
	at := time.Now()

	e.Call(Call{Session: "s1", At: at, ID: "call-1", Host: CallHostFacts{Fields: CallHostFields{Reason: "inline"}}})
	e.Ping(Ping{
		Ping:   accountant.Ping{Session: "s1", ThreadID: "main", Model: "claude-x", Host: "api.example", At: at},
		CallID: "call-1",
		Host:   PingHostFacts{Fields: PingHostFields{Kind: "summary", Outcome: "sent"}},
	})

	if len(l.records) != 2 {
		t.Fatalf("got %d records, want 2", len(l.records))
	}
	callID, ok := stringAttr(l.records[0], "call.id")
	if !ok {
		t.Fatalf("call.id absent on the plain call")
	}
	pingID, ok := stringAttr(l.records[1], "call.id")
	if !ok {
		t.Fatalf("call.id absent on the ping that stands in for call-1, want %q", callID)
	}
	if pingID != callID {
		t.Errorf("call.id of the substitute ping = %q, want %q (the call's own id)", pingID, callID)
	}
}

// TestErrorClassOnRequest checks resp.error.* (§6.6.2): the allowlisted type, the class and the numbers,
// and that a nil class is absent.
func TestErrorClassOnRequest(t *testing.T) {
	l := &recordingLogger{}
	e := testEmitter(t, l)
	kind := "upstream_error"
	e.Request(Request{Meta: accountant.RequestMeta{Session: "s1", RequestID: "r1", At: time.Now()},
		Host: HostFacts{Response: ResponseFacts{Status: 400, ErrorKind: &kind, Error: &ErrorClassFacts{
			ProviderType: "invalid_request_error", Class: "prompt_too_long",
			PromptTokens: intp(1_050_000), MaxTokens: intp(32000), LimitTokens: intp(1_000_000),
		}}}})
	e.Request(Request{Meta: accountant.RequestMeta{Session: "s1", RequestID: "r2", At: time.Now()},
		Host: HostFacts{Response: ResponseFacts{Status: 200}}})
	r := l.records[0]
	if got, _ := stringAttr(r, "resp.error.provider_type"); got != "invalid_request_error" {
		t.Errorf("resp.error.provider_type = %q", got)
	}
	if got, _ := stringAttr(r, "resp.error.class"); got != "prompt_too_long" {
		t.Errorf("resp.error.class = %q", got)
	}
	if got := int64Attr(r, "resp.error.prompt_tokens"); got != 1_050_000 {
		t.Errorf("resp.error.prompt_tokens = %d", got)
	}
	if got := int64Attr(r, "resp.error.max_tokens"); got != 32000 {
		t.Errorf("resp.error.max_tokens = %d", got)
	}
	if got := int64Attr(r, "resp.error.limit_tokens"); got != 1_000_000 {
		t.Errorf("resp.error.limit_tokens = %d", got)
	}
	for _, key := range []string{"resp.error.provider_type", "resp.error.class", "resp.error.prompt_tokens"} {
		if hasAttr(l.records[1], key) {
			t.Errorf("%s present with no error class, want absent (E4)", key)
		}
	}
}
