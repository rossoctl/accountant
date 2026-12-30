package events

import (
	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// pingRefuseReasons is the closed list for cg.ping.refuse_reason (docs/events/events.md §6.10). The
// extra "evicted" is accepted because an earlier host sends it with no bytes/count split ("read it as
// either"), so it must not become "other".
var pingRefuseReasons = []string{
	"cost_ceiling", "below_min_prefix", "max_pings", "too_large", "thinking_enabled",
	"not_opted_in", "done", "over_budget", "no_credential", "credential_expired",
	"dead_credential", "model_unpriced", "unsupported_route", "route_breaker",
	"evicted_bytes", "evicted_count", "evicted", "shutdown",
}

// pingKinds is the closed list for cg.ping.kind and call.keepalive.kind (docs/events/events.md §6.10,
// §6.15).
var pingKinds = []string{"plain", "sweep_question", "summary", "extra_slot", "manual"}

// pingSummaryRefreshValues is the closed list for cg.ping.summary_refresh and
// call.keepalive.summary_refresh (docs/events/events.md §6.10, §6.15). It moved here from the request
// event's cg.summary.refresh: the value is a decision the keeper makes for one keep-alive ping, not a
// fact about the request that opened the window.
var pingSummaryRefreshValues = []string{"paid", "not_worth_it", "other"}

// pingErrorKinds is the closed list for cg.ping.error_kind: resp.error_kind (docs/events/events.md
// §6.6) without "denied" and "client_canceled", which a ping cannot have (§6.10). It mirrors the §6.6
// list, which another spec group owns; keep the two in sync if §6.6 changes.
var pingErrorKinds = []string{
	"upstream_timeout", "upstream_refused", "upstream_dns", "upstream_tls", "upstream_error",
	"proxy_error", "rate_limited", "overloaded",
}

// PingHostFields holds the §6.10 cg.ping.* fields a host reports for one keep-alive decision
// (docs/events/events.md §6.10, the rows marked H). It is the §6.10 equivalent of the scaffold's empty
// PingHostFacts, which this worker must not edit; the final ping integration moves these fields onto
// PingHostFacts (ping.go) and passes them to encodePing. Pointer fields are optional values: absent
// when nil (E4).
type PingHostFields struct {
	Kind              string   // plain|sweep_question|summary|extra_slot|manual|other
	Index             *int     // 1 for the first ping of the window, then 2, ...
	Outcome           string   // sent|refused|failed
	RefuseReason      string   // pingRefuseReasons; absent when empty
	ScheduledOffsetMs *int     // does not apply to a manual ping
	PrefixTokens      *int     // billed prefix the ping would replay
	ProjectedCost     *float64 // in Currency
	Status            *int     // upstream status (sent and failed only)
	ErrorKind         string   // pingErrorKinds; absent when empty
	LatencyMs         *int     // send to last byte
	Cost              *float64 // in Currency
	Currency          string   // as cost.currency; present whenever ProjectedCost or Cost is present
	// SummaryRefresh is the keeper's decision, for this ping only, to replace it with a summary call
	// that grows an existing pre_expiry reserve: paid (expected saving covers the extra cost, the
	// summary call is sent) | not_worth_it (a plain ping is sent instead) | other. "" (absent) when the
	// decision does not apply, for example a session's first reserve (not a refresh) or a ping that is
	// not the summarizer's.
	SummaryRefresh string
}

// encodePing builds the ping-only §6.10 attributes: cg.ping.window and the cg.ping.* fields. It adds
// neither the §6.1 envelope (emit does that) nor the §6.2 identity (the identity group does that; see
// the composition note below). usage is accountant.Ping.Usage, sent only on a sent ping.
//
// Composition with the identity group: a ping carries §6.2 without request_hash and thread.turn
// (docs/events/events.md §6.2 lines 217-218). Once the identity group lands, Emitter.Ping becomes:
//
//	func (e *Emitter) Ping(p Ping) {
//	    e.emit(eventPing, func(rec *log.Record) {
//	        rec.AddAttributes(e.encodePingIdentity(p)...)                       // identity group
//	        rec.AddAttributes(e.encodePing(p.Window, p.Ping.Usage, fields)...)  // this function
//	    })
//	}
//
// The identity encoder for a ping needs, as its minimal inputs (not stored here): session
// (accountant.Ping.Session), thread id (accountant.Ping.ThreadID), thread parent and the optional
// user/tenant/project/workload/provider_request hashes (from the ping's host facts). It must emit §6.2
// minus request_hash and thread.turn. That carve-out is the one shape this worker and the identity
// group must agree on.
func (e *Emitter) encodePing(window string, usage accountant.CallUsage, f PingHostFields) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	if window != "" {
		// cg.ping.window = id_hash("change", ChangeID); window is already PingWindowID(thread, start).
		attrs = append(attrs, attribute.String("cg.ping.window", e.hasher.idHash("change", window)))
	}
	if f.Kind != "" {
		attrs = append(attrs, attribute.String("cg.ping.kind",
			enumOrOther(f.Kind, pingKinds...)))
	}
	if f.Index != nil {
		attrs = append(attrs, attribute.Int64("cg.ping.index", int64(*f.Index)))
	}
	var outcome string
	if f.Outcome != "" {
		outcome = enumOrOther(f.Outcome, "sent", "refused", "failed")
		attrs = append(attrs, attribute.String("cg.ping.outcome", outcome))
	}
	if f.RefuseReason != "" {
		attrs = append(attrs, attribute.String("cg.ping.refuse_reason", enumOrOther(f.RefuseReason, pingRefuseReasons...)))
	}
	if f.ScheduledOffsetMs != nil {
		attrs = append(attrs, attribute.Int64("cg.ping.scheduled_offset_ms", int64(*f.ScheduledOffsetMs)))
	}
	if f.PrefixTokens != nil {
		attrs = append(attrs, attribute.Int64("cg.ping.prefix_tokens", int64(*f.PrefixTokens)))
	}
	if f.ProjectedCost != nil {
		attrs = append(attrs, attribute.Float64("cg.ping.projected_cost", *f.ProjectedCost))
	}
	if f.Status != nil {
		attrs = append(attrs, attribute.Int64("cg.ping.status", int64(*f.Status)))
	}
	if f.ErrorKind != "" {
		attrs = append(attrs, attribute.String("cg.ping.error_kind", enumOrOther(f.ErrorKind, pingErrorKinds...)))
	}
	if f.LatencyMs != nil {
		attrs = append(attrs, attribute.Int64("cg.ping.latency_ms", int64(*f.LatencyMs)))
	}
	if outcome == "sent" { // tokens: sent pings only
		if s, ok := pingTokens(usage); ok {
			attrs = append(attrs, attribute.String("cg.ping.tokens", s))
		}
	}
	if f.Cost != nil {
		attrs = append(attrs, attribute.Float64("cg.ping.cost", *f.Cost))
	}
	if f.Currency != "" {
		// As cost.currency (docs/events/events.md §6.10, §6.7): usd | credits | other (E1).
		attrs = append(attrs, attribute.String("cg.ping.currency", enumOrOther(f.Currency, "usd", "credits", "other")))
	}
	if f.SummaryRefresh != "" {
		attrs = append(attrs, attribute.String("cg.ping.summary_refresh",
			enumOrOther(f.SummaryRefresh, pingSummaryRefreshValues...)))
	}
	return attrs
}

// pingTokens builds the cg.ping.tokens value: the §6.8 tier map {input, cache_write_5m, cache_write_1h,
// cache_read} plus output, from accountant.Ping.Usage (a CallUsage). Source A: the library always
// computes every member, so every member is always written (E4), the same convention as
// acct.ops[].call.tokens (callUsageTierMap).
func pingTokens(u accountant.CallUsage) (string, bool) {
	return jsonAttr(callUsageTierMap(u))
}
