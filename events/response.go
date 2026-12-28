package events

import (
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// Enum allowlists for the §6.6 and §6.6.1 fields. These enums have no host-declared list in Names,
// so the fixed list from each spec table is the allowlist. A value outside its list becomes the
// literal string "other" (E1, docs/events/events.md §7). Each list already holds "other", so a value
// that is already "other" passes through unchanged.
var (
	// respErrorKinds is the allowlist of resp.error_kind (docs/events/events.md §6.6).
	respErrorKinds = []string{
		"upstream_timeout", "upstream_refused", "upstream_dns", "upstream_tls", "upstream_error",
		"client_canceled", "proxy_error", "rate_limited", "overloaded", "denied", "other",
	}
	// respStopReasons is the allowlist of resp.stop_reason (docs/events/events.md §6.6).
	respStopReasons = []string{
		"end_turn", "tool_use", "max_tokens", "stop_sequence", "pause_turn", "refusal", "other",
	}
	// limitSubStatuses is the allowlist of limit.sub.5h.status and limit.sub.7d.status
	// (docs/events/events.md §6.6.1).
	limitSubStatuses = []string{"allowed", "allowed_warning", "rejected", "other"}
)

// ResponseFacts holds the §6.6 Response fields a host reports for one accountant.request event
// (docs/events/events.md §6.6). Every field is Source H.
//
// Status is plain int in the spec table: the host always reports it. The other fields are optional
// (int?, enum?, bool?): a nil pointer means the host did not report the value, so the module writes
// no attribute for it (E4: absent is unknown).
type ResponseFacts struct {
	// Status is resp.status: the status sent to the client. Always reported.
	Status int
	// ErrorKind is resp.error_kind. Optional enum; a value outside respErrorKinds becomes "other".
	ErrorKind *string
	// StopReason is resp.stop_reason. Optional enum; a value outside respStopReasons becomes "other".
	StopReason *string
	// Bytes is resp.bytes: response body bytes received from upstream. Optional; does not apply when
	// the request was not forwarded.
	Bytes *int
	// BlkText is resp.blk.text: output text blocks. Optional.
	BlkText *int
	// BlkThinking is resp.blk.thinking: output thinking blocks. Optional.
	BlkThinking *int
	// ToolUseBy is resp.tool_use_by (H→M, §6.5.2): the tool calls of the response, by raw tool name.
	// The module resolves each key to its tool key before it emits (encodeResponse's decls parameter).
	// Empty when the response made no tool call.
	ToolUseBy map[string]int
	// SSEBuffered is resp.sse_buffered: the host buffered the stream before it sent it. Optional.
	SSEBuffered *bool
	// Error is resp.error.* (§6.6.2): the class of an upstream error response. nil when the host has no
	// class (no error, or the host did not classify it).
	Error *ErrorClassFacts
}

// encodeResponse appends the §6.6 Response attributes of host to rec (docs/events/events.md §6.6).
// It applies to the accountant.request event only. It writes Status always, each optional scalar
// only when its pointer is non-nil, and each optional enum normalized to its allowlist (E1). decls is
// the request's tools.decl entries, used to resolve resp.tool_use_by's keys to tool keys (§6.5.2).
func (e *Emitter) encodeResponse(rec *log.Record, host ResponseFacts, decls []ToolDecl) {
	attrs := []attribute.KeyValue{
		attribute.Int64("resp.status", int64(host.Status)),
	}
	if host.ErrorKind != nil {
		attrs = append(attrs, attribute.String("resp.error_kind", enumOrOther(*host.ErrorKind, respErrorKinds...)))
	}
	if host.StopReason != nil {
		attrs = append(attrs, attribute.String("resp.stop_reason", enumOrOther(*host.StopReason, respStopReasons...)))
	}
	if host.Bytes != nil {
		attrs = append(attrs, attribute.Int64("resp.bytes", int64(*host.Bytes)))
	}
	if host.BlkText != nil {
		attrs = append(attrs, attribute.Int64("resp.blk.text", int64(*host.BlkText)))
	}
	if host.BlkThinking != nil {
		attrs = append(attrs, attribute.Int64("resp.blk.thinking", int64(*host.BlkThinking)))
	}
	if len(host.ToolUseBy) > 0 {
		if a, ok := jsonStringAttr("resp.tool_use_by", e.toolKeyMap(host.ToolUseBy, decls)); ok {
			attrs = append(attrs, a)
		}
	}
	if host.SSEBuffered != nil {
		attrs = append(attrs, attribute.Bool("resp.sse_buffered", *host.SSEBuffered))
	}
	attrs = append(attrs, encodeErrorClass("resp.error", host.Error)...)
	rec.AddAttributes(attrs...)
}

// LimitFacts holds the §6.6.1 Limits fields a host reports for one accountant.request event
// (docs/events/events.md §6.6.1): headroom at the response, read from the provider's response
// headers or the host's own budget. Every field is Source H and every field is optional: a nil
// pointer means the host did not report the value, so the module writes no attribute for it (E4).
//
// The _pct fields are percents (int). The spec gives limit.sub.*.util_pct from a 0..1 header
// fraction and limit.budget.used_pct from a ratio; the host converts to a percent before it fills
// this struct. The module writes the int it is given.
type LimitFacts struct {
	// APITokensLeftPct is limit.api.tokens_left_pct: remaining input-token limit, percent.
	APITokensLeftPct *int
	// APIRequestsLeftPct is limit.api.requests_left_pct: remaining request limit, percent.
	APIRequestsLeftPct *int
	// Sub5hUtilPct is limit.sub.5h.util_pct: 5-hour window used share, percent.
	Sub5hUtilPct *int
	// Sub5hResetAt is limit.sub.5h.reset_at: when the 5-hour window resets. Encoded as Unix seconds.
	Sub5hResetAt *time.Time
	// Sub5hStatus is limit.sub.5h.status. Optional enum; a value outside limitSubStatuses becomes
	// "other".
	Sub5hStatus *string
	// Sub7dUtilPct is limit.sub.7d.util_pct: 7-day window used share, percent.
	Sub7dUtilPct *int
	// Sub7dResetAt is limit.sub.7d.reset_at: when the 7-day window resets. Encoded as Unix seconds.
	Sub7dResetAt *time.Time
	// Sub7dStatus is limit.sub.7d.status. Optional enum; a value outside limitSubStatuses becomes
	// "other".
	Sub7dStatus *string
	// BudgetUsedPct is limit.budget.used_pct: share of the host's daily budget used, percent.
	BudgetUsedPct *int
}

// encodeLimits appends the §6.6.1 Limits attributes of host to rec (docs/events/events.md §6.6.1).
// It applies to the accountant.request event only. It writes each field only when its pointer is
// non-nil (E4: absent is unknown). The two reset_at timestamps are encoded as Unix seconds via
// attribute.Int64, because the spec types them timestamp? and the header already gives a Unix time
// (§6.6.1). The two status enums are normalized to limitSubStatuses (E1).
func (e *Emitter) encodeLimits(rec *log.Record, host LimitFacts) {
	var attrs []attribute.KeyValue
	if host.APITokensLeftPct != nil {
		attrs = append(attrs, attribute.Int64("limit.api.tokens_left_pct", int64(*host.APITokensLeftPct)))
	}
	if host.APIRequestsLeftPct != nil {
		attrs = append(attrs, attribute.Int64("limit.api.requests_left_pct", int64(*host.APIRequestsLeftPct)))
	}
	if host.Sub5hUtilPct != nil {
		attrs = append(attrs, attribute.Int64("limit.sub.5h.util_pct", int64(*host.Sub5hUtilPct)))
	}
	if host.Sub5hResetAt != nil {
		attrs = append(attrs, attribute.Int64("limit.sub.5h.reset_at", host.Sub5hResetAt.Unix()))
	}
	if host.Sub5hStatus != nil {
		attrs = append(attrs, attribute.String("limit.sub.5h.status", enumOrOther(*host.Sub5hStatus, limitSubStatuses...)))
	}
	if host.Sub7dUtilPct != nil {
		attrs = append(attrs, attribute.Int64("limit.sub.7d.util_pct", int64(*host.Sub7dUtilPct)))
	}
	if host.Sub7dResetAt != nil {
		attrs = append(attrs, attribute.Int64("limit.sub.7d.reset_at", host.Sub7dResetAt.Unix()))
	}
	if host.Sub7dStatus != nil {
		attrs = append(attrs, attribute.String("limit.sub.7d.status", enumOrOther(*host.Sub7dStatus, limitSubStatuses...)))
	}
	if host.BudgetUsedPct != nil {
		attrs = append(attrs, attribute.Int64("limit.budget.used_pct", int64(*host.BudgetUsedPct)))
	}
	rec.AddAttributes(attrs...)
}
