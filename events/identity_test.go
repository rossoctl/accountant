package events

import (
	"strings"
	"testing"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// ptr gives a pointer to v, for the optional (absent-able) fields of IdentityFacts and RouteFacts.
func ptr[T any](v T) *T { return &v }

// boolAttr gives the bool value of the attribute key in r, and whether r has it.
func boolAttr(r log.Record, key string) (bool, bool) {
	var got, ok bool
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		if string(kv.Key) == key {
			got, ok = kv.Value.AsBool(), true
		}
		return true
	})
	return got, ok
}

// float64Attr gives the float64 value of the attribute key in r, and whether r has it.
func float64Attr(r log.Record, key string) (float64, bool) {
	var got float64
	var ok bool
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		if string(kv.Key) == key {
			got, ok = kv.Value.AsFloat64(), true
		}
		return true
	})
	return got, ok
}

// hasAttr reports whether r has an attribute with key.
func hasAttr(r log.Record, key string) bool {
	found := false
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		if string(kv.Key) == key {
			found = true
			return false
		}
		return true
	})
	return found
}

func identityEmitter(t *testing.T) *Emitter {
	t.Helper()
	return testEmitter(t, &recordingLogger{})
}

func TestEncodeIdentityRequestAllPresent(t *testing.T) {
	e := identityEmitter(t)
	ident := IdentityFacts{
		UserHash:            "alice",
		ProviderRequestHash: "prov-1",
		TenantHash:          "acct-1",
		ProjectHash:         "proj-1",
		WorkloadHash:        "agent-1",
		ThreadTurn:          ptr(3),
	}
	thread := accountant.Thread{ID: "t1", Parent: "p1"}

	var r log.Record
	e.encodeIdentity(&r, "sess-1", "req-1", &thread, ident)

	want := map[string]string{
		"session_hash":          e.hasher.idHash("session", "sess-1"),
		"user_hash":             e.hasher.idHash("user", "alice"),
		"provider_request_hash": e.hasher.idHash("provider_request", "prov-1"),
		"tenant_hash":           e.hasher.idHash("tenant", "acct-1"),
		"project_hash":          e.hasher.idHash("project", "proj-1"),
		"workload_hash":         e.hasher.idHash("workload", "agent-1"),
		"request_hash":          e.hasher.idHash("request", "req-1"),
		"thread.id":             e.hasher.idHash("thread", "t1"),
		"thread.parent":         e.hasher.idHash("thread", "p1"),
	}
	for key, exp := range want {
		if got, ok := stringAttr(r, key); !ok || got != exp {
			t.Errorf("%s = %q, %v, want %q, true", key, got, ok, exp)
		}
	}
	if got := int64Attr(r, "thread.turn"); got != 3 {
		t.Errorf("thread.turn = %d, want 3", got)
	}
}

func TestEncodeIdentityAllAbsent(t *testing.T) {
	e := identityEmitter(t)

	var r log.Record
	e.encodeIdentity(&r, "", "", nil, IdentityFacts{})

	if r.AttributesLen() != 0 {
		t.Errorf("got %d attributes, want 0: an empty identity writes nothing (E4)", r.AttributesLen())
	}
}

func TestEncodeIdentitySessionOnly(t *testing.T) {
	e := identityEmitter(t)

	var r log.Record
	e.encodeIdentity(&r, "sess-1", "", nil, IdentityFacts{})

	if got, ok := stringAttr(r, "session_hash"); !ok || got != e.hasher.idHash("session", "sess-1") {
		t.Errorf("session_hash = %q, %v, want the hash of sess-1", got, ok)
	}
	for _, key := range []string{"user_hash", "request_hash", "thread.id", "thread.turn", "tenant_hash"} {
		if hasAttr(r, key) {
			t.Errorf("%s present, want absent", key)
		}
	}
}

func TestEncodeIdentityThreadMain(t *testing.T) {
	e := identityEmitter(t)
	thread := accountant.Thread{ID: "main"} // no parent

	var r log.Record
	e.encodeIdentity(&r, "sess-1", "", &thread, IdentityFacts{})

	if got, ok := stringAttr(r, "thread.id"); !ok || got != "main" {
		t.Errorf("thread.id = %q, %v, want %q (the one identity value that is not a hash)", got, ok, "main")
	}
	if hasAttr(r, "thread.parent") {
		t.Errorf("thread.parent present, want absent for a thread with no parent")
	}
}

func TestEncodeIdentityPingShape(t *testing.T) {
	e := identityEmitter(t)
	thread := accountant.Thread{ID: "t1", Parent: "p1"}

	var r log.Record
	// A ping: a non-nil thread, no request_hash, no thread.turn (ThreadTurn nil).
	e.encodeIdentity(&r, "sess-1", "", &thread, IdentityFacts{UserHash: "alice"})

	if !hasAttr(r, "thread.id") || !hasAttr(r, "thread.parent") {
		t.Errorf("a ping must carry thread.id and thread.parent")
	}
	if hasAttr(r, "request_hash") {
		t.Errorf("a ping must not carry request_hash")
	}
	if hasAttr(r, "thread.turn") {
		t.Errorf("a ping must not carry thread.turn")
	}
}

func TestEncodeIdentitySignalShape(t *testing.T) {
	e := identityEmitter(t)

	var r log.Record
	// A signal: no thread at all, no request_hash. User and tenant arrive through IdentityFacts.
	e.encodeIdentity(&r, "sess-1", "", nil, IdentityFacts{UserHash: "alice", TenantHash: "acct-1"})

	if !hasAttr(r, "session_hash") || !hasAttr(r, "user_hash") || !hasAttr(r, "tenant_hash") {
		t.Errorf("a signal must carry session_hash, user_hash and tenant_hash")
	}
	for _, key := range []string{"request_hash", "thread.id", "thread.parent", "thread.turn"} {
		if hasAttr(r, key) {
			t.Errorf("a signal must not carry %s", key)
		}
	}
}

func TestEncodeIdentityHashDeterministic(t *testing.T) {
	e := identityEmitter(t)
	ident := IdentityFacts{UserHash: "alice"}
	thread := accountant.Thread{ID: "t1"}

	var r1, r2 log.Record
	e.encodeIdentity(&r1, "sess-1", "req-1", &thread, ident)
	e.encodeIdentity(&r2, "sess-1", "req-1", &thread, ident)

	for _, key := range []string{"session_hash", "user_hash", "request_hash", "thread.id"} {
		a, _ := stringAttr(r1, key)
		b, _ := stringAttr(r2, key)
		if a == "" || a != b {
			t.Errorf("%s not deterministic: %q != %q", key, a, b)
		}
	}
}

func TestEncodeIdentityKindSeparates(t *testing.T) {
	e := identityEmitter(t)
	// The same value "x" as session and as user must not collide, because id_hash mixes the kind (§5).
	var r log.Record
	e.encodeIdentity(&r, "x", "", nil, IdentityFacts{UserHash: "x"})

	session, _ := stringAttr(r, "session_hash")
	user, _ := stringAttr(r, "user_hash")
	if session == "" || user == "" || session == user {
		t.Errorf("session_hash (%q) and user_hash (%q) must differ for the same value", session, user)
	}
}

func TestEncodeClientRouteAllPresent(t *testing.T) {
	e := identityEmitter(t)
	meta := accountant.RequestMeta{
		Model:    "claude-sonnet-4-5-20250929",
		ModelKey: "claude-sonnet-4-5",
		Billing:  accountant.Billing{Mode: accountant.BillingAPI},
		Params:   map[string]string{"effort": "high"},
	}
	route := RouteFacts{
		ClientName:         "claude-code",
		ClientVersion:      "1.2.3",
		Provider:           "anthropic",
		Dialect:            "messages",
		HostHash:           "api.anthropic.com",
		Redirected:         ptr(true),
		ModelRequested:     "claude-sonnet-4-5",
		ContextWindow:      ptr(200000),
		ContextWindowExact: ptr(true),
		Stream:             ptr(true),
		MaxTokens:          ptr(4096),
		ThinkingMode:       "enabled",
		ThinkingBudget:     ptr(2048),
		ToolChoice:         "auto",
		Temperature:        ptr(0.7),
		TopP:               ptr(0.95),
		Retry:              ptr(2),
	}

	var r log.Record
	e.encodeClientRoute(&r, meta, route)

	wantStr := map[string]string{
		"client.name":     "claude-code",
		"client.version":  "1.2.3",
		"route.provider":  "anthropic",
		"route.dialect":   "messages",
		"route.host_hash": e.hasher.idHash("host", "api.anthropic.com"),
		// route.billing_mode comes from meta (Source A).
		"route.billing_mode":   "api",
		"model.requested":      "claude-sonnet-4-5",
		"model.sent":           "claude-sonnet-4-5-20250929",
		"model.key":            "claude-sonnet-4-5",
		"params.effort":        "high",
		"params.thinking_mode": "enabled",
		"params.tool_choice":   "auto",
	}
	for key, exp := range wantStr {
		if got, ok := stringAttr(r, key); !ok || got != exp {
			t.Errorf("%s = %q, %v, want %q, true", key, got, ok, exp)
		}
	}
	wantInt := map[string]int64{
		"model.context_window":   200000,
		"params.max_tokens":      4096,
		"params.thinking_budget": 2048,
		"params.retry":           2,
	}
	for key, exp := range wantInt {
		if got := int64Attr(r, key); got != exp {
			t.Errorf("%s = %d, want %d", key, got, exp)
		}
	}
	for _, key := range []string{"route.redirected", "model.context_window_exact", "params.stream"} {
		if got, ok := boolAttr(r, key); !ok || !got {
			t.Errorf("%s = %v, %v, want true, true", key, got, ok)
		}
	}
	if got, ok := float64Attr(r, "params.temperature"); !ok || got != 0.7 {
		t.Errorf("params.temperature = %v, %v, want 0.7", got, ok)
	}
	if got, ok := float64Attr(r, "params.top_p"); !ok || got != 0.95 {
		t.Errorf("params.top_p = %v, %v, want 0.95", got, ok)
	}
}

func TestEncodeClientRouteEnumOther(t *testing.T) {
	e := identityEmitter(t)
	meta := accountant.RequestMeta{
		Billing: accountant.Billing{Mode: accountant.BillingMode("weird")},
		Params:  map[string]string{"effort": "ludicrous"},
	}
	route := RouteFacts{
		ClientName:   "emacs-gptel",
		Provider:     "cohere",
		Dialect:      "grpc",
		ThinkingMode: "sometimes",
		ToolChoice:   "maybe",
	}

	var r log.Record
	e.encodeClientRoute(&r, meta, route)

	want := map[string]string{
		"client.name":          "other",
		"route.provider":       "other",
		"route.dialect":        "other",
		"route.billing_mode":   "other",
		"params.effort":        "other",
		"params.thinking_mode": "other",
		"params.tool_choice":   "other",
	}
	for key, exp := range want {
		if got, ok := stringAttr(r, key); !ok || got != exp {
			t.Errorf("%s = %q, %v, want %q (an unknown enum becomes other, E1)", key, got, ok, exp)
		}
	}
}

func TestEncodeClientRouteModelIDOther(t *testing.T) {
	e := identityEmitter(t)
	meta := accountant.RequestMeta{
		Model:    "a model with spaces",   // not a catalogue id
		ModelKey: strings.Repeat("x", 97), // over 96 characters
	}
	route := RouteFacts{ModelRequested: "bad model!"}

	var r log.Record
	e.encodeClientRoute(&r, meta, route)

	for _, key := range []string{"model.requested", "model.sent", "model.key"} {
		if got, ok := stringAttr(r, key); !ok || got != "other" {
			t.Errorf("%s = %q, %v, want other (a bad model id becomes other, E1)", key, got, ok)
		}
	}
}

func TestEncodeClientRouteAbsent(t *testing.T) {
	e := identityEmitter(t)

	var r log.Record
	e.encodeClientRoute(&r, accountant.RequestMeta{}, RouteFacts{})

	if r.AttributesLen() != 0 {
		t.Errorf("got %d attributes, want 0: an empty request writes nothing (E4)", r.AttributesLen())
	}
}

func TestEncodeClientRouteVersionRejected(t *testing.T) {
	e := identityEmitter(t)

	// A known client, but a version that does not match clientVersionPattern: version is dropped.
	var r log.Record
	e.encodeClientRoute(&r, accountant.RequestMeta{}, RouteFacts{ClientName: "claude-code", ClientVersion: "v1.2"})
	if got, ok := stringAttr(r, "client.name"); !ok || got != "claude-code" {
		t.Errorf("client.name = %q, %v, want claude-code", got, ok)
	}
	if hasAttr(r, "client.version") {
		t.Errorf("client.version present, want absent for a malformed version")
	}

	// An unknown client (resolves to "other"): the version is dropped even when it is well-formed (§6.3).
	var r2 log.Record
	e.encodeClientRoute(&r2, accountant.RequestMeta{}, RouteFacts{ClientName: "emacs", ClientVersion: "1.2.3"})
	if got, _ := stringAttr(r2, "client.name"); got != "other" {
		t.Errorf("client.name = %q, want other", got)
	}
	if hasAttr(r2, "client.version") {
		t.Errorf("client.version present, want absent for an unknown client")
	}
}

func TestEncodeClientRouteBillingModeValues(t *testing.T) {
	e := identityEmitter(t)
	// "unknown" is a real value of route.billing_mode, not the absence marker.
	for _, mode := range []accountant.BillingMode{accountant.BillingAPI, accountant.BillingSubscription, accountant.BillingUnknown} {
		var r log.Record
		e.encodeClientRoute(&r, accountant.RequestMeta{Billing: accountant.Billing{Mode: mode}}, RouteFacts{})
		if got, ok := stringAttr(r, "route.billing_mode"); !ok || got != string(mode) {
			t.Errorf("route.billing_mode = %q, %v, want %q", got, ok, string(mode))
		}
	}
	// An empty billing mode is absent (E4), not "other".
	var r log.Record
	e.encodeClientRoute(&r, accountant.RequestMeta{}, RouteFacts{})
	if hasAttr(r, "route.billing_mode") {
		t.Errorf("route.billing_mode present for an empty mode, want absent (E4)")
	}
}
