package events

import (
	"regexp"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// clientVersionPattern is the version format of docs/events/events.md §6.3 (client.version). It is the
// same shape as producerVersionPattern in producer.go, but it is kept apart on purpose: that one pins
// service.version (§6.1), this one pins client.version. A later change to one must not silently change
// the other.
var clientVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+([-.][0-9A-Za-z.]{1,16})?$`)

// modelIDPattern is the model-id format of docs/events/events.md §6.3: a provider catalogue name, not
// user text. A string that does not match becomes "other" (E1).
var modelIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,96}$`)

// The enum value sets of docs/events/events.md §6.2–§6.3. Each lists the known values only; a non-empty
// value outside its set becomes "other" (E1), and an empty value is absent (E4). "unknown" is a real
// value of route.billing_mode, not the absence marker.
var (
	clientNames    = []string{"claude-code", "codex"}
	routeProviders = []string{"anthropic", "openai", "bedrock", "vertex", "gateway"}
	routeDialects  = []string{"messages", "chat", "responses", "completions"}
	billingModes   = []string{"api", "subscription", "unknown"}
	efforts        = []string{"low", "medium", "high", "xhigh", "max"}
	thinkingModes  = []string{"enabled", "adaptive", "disabled", "between_tools"}
	toolChoices    = []string{"auto", "any", "tool", "none"}
)

// IdentityFacts are the §6.2 identity fields a host gives (Source H or H→M). The §6.2 fields with Source
// A or A→M are not here: session_hash, request_hash, thread.id and thread.parent come from
// accountant.RequestMeta and accountant.Thread, which encodeIdentity takes as separate parameters and
// hashes itself.
//
// Every string field is a raw identifier that the module hashes (H→M); it is never sent in clear. An
// empty string is absent (E4), so the module emits no attribute for it.
type IdentityFacts struct {
	// UserHash is user_hash: §5. The host's own auth identity subject, else its metadata.user_id
	// fallback (a:<account>, d:<device> or l:<legacy>), else another client's credential id
	// (docs/events/events.md §6.2). Hashed id_hash("user", …).
	UserHash string
	// ProviderRequestHash is provider_request_hash: the provider's request-id header. Hashed
	// id_hash("provider_request", …). Absent when the request did not reach the provider.
	ProviderRequestHash string
	// TenantHash is tenant_hash: the account the host keys its state on. Hashed id_hash("tenant", …).
	TenantHash string
	// ProjectHash is project_hash: the project id. Hashed id_hash("project", …).
	ProjectHash string
	// WorkloadHash is workload_hash: a host's own agent id, else the peer SPIFFE id
	// (docs/events/events.md §6.2). Hashed id_hash("workload", …).
	WorkloadHash string
	// ThreadTurn is thread.turn (H): the index of this request in its thread, from 1. nil is absent. A
	// request sets it; a ping and a signal leave it nil, because they carry no thread.turn (§6.2).
	ThreadTurn *int
}

// RouteFacts are the §6.3 client and route fields a host gives (Source H or H→M). The §6.3 fields with
// Source A are not here: route.billing_mode, model.sent, model.key and params.effort come from
// accountant.RequestMeta, which encodeClientRoute takes as a separate parameter.
//
// An empty enum string, an empty model id and a nil pointer are all absent (E4). A non-empty enum value
// outside its set, and a model id that fails modelIDPattern, become "other" (E1).
type RouteFacts struct {
	// ClientName is client.name: enum claude-code | codex | other. Parsed from User-Agent.
	ClientName string
	// ClientVersion is client.version (H→M): kept only for a known client (ClientName resolves to a
	// value other than "other") and only when it matches clientVersionPattern; otherwise absent.
	ClientVersion string

	// Provider is route.provider: enum anthropic | openai | bedrock | vertex | gateway | other.
	Provider string
	// Dialect is route.dialect: enum messages | chat | responses | completions | other.
	Dialect string
	// HostHash is route.host_hash (H→M): the upstream host. Hashed id_hash("host", …). A private
	// gateway name never leaves in clear.
	HostHash string
	// Redirected is route.redirected: a plugin sent the request to another host than the client asked
	// for. nil is absent. The requested host is not sent.
	Redirected *bool

	// ModelRequested is model.requested: the model the client asked for. A model id (modelIDPattern).
	ModelRequested string
	// ContextWindow is model.context_window in tokens. nil is absent.
	ContextWindow *int
	// ContextWindowExact is model.context_window_exact: the window comes from the catalogue, not a
	// guess. nil is absent.
	ContextWindowExact *bool

	// Stream is params.stream. nil is absent.
	Stream *bool
	// MaxTokens is params.max_tokens. nil is absent.
	MaxTokens *int
	// ThinkingMode is params.thinking_mode: enum enabled | adaptive | disabled | between_tools | other.
	ThinkingMode string
	// ThinkingBudget is params.thinking_budget. nil is absent.
	ThinkingBudget *int
	// ToolChoice is params.tool_choice: enum auto | any | tool | none | other. The tool name is not sent.
	ToolChoice string
	// Temperature is params.temperature. nil is absent.
	Temperature *float64
	// TopP is params.top_p. nil is absent.
	TopP *float64
	// Retry is params.retry: the client retry count. nil is absent.
	Retry *int
}

// encodeIdentity encodes the §6.2 identity fields. It serves the request, ping, call and signal events;
// the caller selects which optional parts apply, because a ping, a call and a signal carry less than a
// request (§6.2, the paragraph
// after the table):
//
//   - session is hashed id_hash("session", session) into session_hash. For a request use
//     RequestMeta.Session; for a ping use the ping's session; for a signal use Signal.Session. An empty
//     session is absent (E4).
//   - requestID, when non-empty, is hashed id_hash("request", requestID) into request_hash. A request
//     passes RequestMeta.RequestID. A ping and a signal pass "" (they carry no request_hash).
//   - thread, when non-nil, adds thread.id and thread.parent, and thread.turn when ident.ThreadTurn is
//     non-nil. A request and a ping pass a non-nil thread; a signal passes nil (it carries no thread.*).
//     Only a request sets ident.ThreadTurn.
//   - ident carries the host-supplied §6.2 fields (H / H→M). Each hash field is hashed with its own kind
//     and omitted when empty (E4).
//
// So the call shapes are:
//
//	request: e.encodeIdentity(rec, meta.Session, meta.RequestID, &thread, ident) // ident.ThreadTurn set
//	ping:    e.encodeIdentity(rec, session, "", &thread, ident)                   // ident.ThreadTurn nil
//	call:    e.encodeIdentity(rec, session, "", &thread, ident)                   // ident.ThreadTurn nil
//	signal:  e.encodeIdentity(rec, session, "", nil, ident)                       // ident.ThreadTurn nil
func (e *Emitter) encodeIdentity(rec *log.Record, session, requestID string, thread *accountant.Thread, ident IdentityFacts) {
	e.appendHash(rec, "session_hash", "session", session)
	e.appendHash(rec, "user_hash", "user", ident.UserHash)
	e.appendHash(rec, "provider_request_hash", "provider_request", ident.ProviderRequestHash)
	e.appendHash(rec, "tenant_hash", "tenant", ident.TenantHash)
	e.appendHash(rec, "project_hash", "project", ident.ProjectHash)
	e.appendHash(rec, "workload_hash", "workload", ident.WorkloadHash)
	e.appendHash(rec, "request_hash", "request", requestID)
	if thread != nil {
		rec.AddAttributes(attribute.String("thread.id", e.threadID(thread.ID)))
		if thread.Parent != "" {
			rec.AddAttributes(attribute.String("thread.parent", e.threadID(thread.Parent)))
		}
		if ident.ThreadTurn != nil {
			rec.AddAttributes(attribute.Int64("thread.turn", int64(*ident.ThreadTurn)))
		}
	}
}

// encodeClientRoute encodes the §6.3 client and route fields. It takes meta for the §6.3 fields with
// Source A (route.billing_mode from meta.Billing.Mode, model.sent from meta.Model, model.key from
// meta.ModelKey, params.effort from meta.Params["effort"]), and route for the host-supplied H / H→M
// fields. §6.3 is a request-only group, so only Emitter.Request calls this.
func (e *Emitter) encodeClientRoute(rec *log.Record, meta accountant.RequestMeta, route RouteFacts) {
	// client.* . client.version is kept only for a known client and a well-formed version (§6.3).
	name := resolveEnum(route.ClientName, clientNames...)
	if name != "" {
		rec.AddAttributes(attribute.String("client.name", name))
	}
	if name != "" && name != "other" && clientVersionPattern.MatchString(route.ClientVersion) {
		rec.AddAttributes(attribute.String("client.version", route.ClientVersion))
	}

	// route.* .
	encodeEnum(rec, "route.provider", route.Provider, routeProviders...)
	encodeEnum(rec, "route.dialect", route.Dialect, routeDialects...)
	e.appendHash(rec, "route.host_hash", "host", route.HostHash)
	encodeEnum(rec, "route.billing_mode", string(meta.Billing.Mode), billingModes...)
	if route.Redirected != nil {
		rec.AddAttributes(attribute.Bool("route.redirected", *route.Redirected))
	}

	// model.* .
	encodeModelID(rec, "model.requested", route.ModelRequested)
	encodeModelID(rec, "model.sent", meta.Model)
	encodeModelID(rec, "model.key", meta.ModelKey)
	if route.ContextWindow != nil {
		rec.AddAttributes(attribute.Int64("model.context_window", int64(*route.ContextWindow)))
	}
	if route.ContextWindowExact != nil {
		rec.AddAttributes(attribute.Bool("model.context_window_exact", *route.ContextWindowExact))
	}

	// params.* .
	if route.Stream != nil {
		rec.AddAttributes(attribute.Bool("params.stream", *route.Stream))
	}
	if route.MaxTokens != nil {
		rec.AddAttributes(attribute.Int64("params.max_tokens", int64(*route.MaxTokens)))
	}
	encodeEnum(rec, "params.effort", meta.Params["effort"], efforts...)
	encodeEnum(rec, "params.thinking_mode", route.ThinkingMode, thinkingModes...)
	if route.ThinkingBudget != nil {
		rec.AddAttributes(attribute.Int64("params.thinking_budget", int64(*route.ThinkingBudget)))
	}
	encodeEnum(rec, "params.tool_choice", route.ToolChoice, toolChoices...)
	if route.Temperature != nil {
		rec.AddAttributes(attribute.Float64("params.temperature", *route.Temperature))
	}
	if route.TopP != nil {
		rec.AddAttributes(attribute.Float64("params.top_p", *route.TopP))
	}
	if route.Retry != nil {
		rec.AddAttributes(attribute.Int64("params.retry", int64(*route.Retry)))
	}
}

// appendHash appends key with id_hash(kind, value) when value is non-empty. An empty value is absent
// (E4): the module emits no attribute for a value the host did not give.
func (e *Emitter) appendHash(rec *log.Record, key, kind, value string) {
	if value == "" {
		return
	}
	rec.AddAttributes(attribute.String(key, e.hasher.idHash(kind, value)))
}

// threadID gives thread.id / thread.parent (§6.2): the literal "main", or id_hash("thread", id). The
// literal "main" is the one identity value that is not a hash (§6.2). "" is the primary thread
// (accountant.Thread.ID's own doc: `"main" for the primary thread`; PingWindowID applies the same
// rule), so it normalizes to "main" too, the same as a request or a ping that already spells it out.
func (e *Emitter) threadID(id string) string {
	if id == "" || id == "main" {
		return "main"
	}
	return e.hasher.idHash("thread", id)
}

// resolveEnum maps value to its sent form (E1): an empty value is "" (absent, E4); a value in allowed is
// itself; any other non-empty value is "other".
func resolveEnum(value string, allowed ...string) string {
	if value == "" {
		return ""
	}
	for _, a := range allowed {
		if value == a {
			return value
		}
	}
	return "other"
}

// encodeEnum appends key with the resolved enum value of value, unless value is empty (absent, E4).
func encodeEnum(rec *log.Record, key, value string, allowed ...string) {
	if v := resolveEnum(value, allowed...); v != "" {
		rec.AddAttributes(attribute.String(key, v))
	}
}

// encodeModelID appends key with value when it is a model id (modelIDPattern), else with "other" (E1).
// An empty value is absent (E4).
func encodeModelID(rec *log.Record, key, value string) {
	if value == "" {
		return
	}
	rec.AddAttributes(attribute.String(key, modelIDOrOther(value)))
}

// modelIDOrOther returns value when it is a model id (modelIDPattern), else "other" (E1).
func modelIDOrOther(value string) string {
	if modelIDPattern.MatchString(value) {
		return value
	}
	return otherValue
}
