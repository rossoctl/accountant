package events

import (
	"time"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// ReasonKeepAlive is the one built-in value of call.reason (docs/events/events.md §6.15): a keep-alive
// ping. A host declares every other value in Names.Enums["call.reason"].
const ReasonKeepAlive = "keepalive"

// callOutcomes is the fixed list of call.outcome (§6.15).
var callOutcomes = []string{"sent", "refused", "failed"}

// Call is one model call that the host makes itself, not a request that a client sent through it
// (docs/events/events.md §6.15). It is inline (during a request) or late (held until the response, in
// the background, or a retry after an upstream error). A keep-alive ping is a Call with Reason
// "keepalive". The host emits one Call for each call, and for a keep-alive also for each refused
// decision.
type Call struct {
	// Session and Thread are the §6.2 session and thread of the call. Thread.Parent is thread.parent.
	Session string
	Thread  accountant.Thread

	// ID is the host's id of the call, unique in the session. The module hashes it into call.id with
	// id_hash("call", ...). The same id goes in CallFacts.ID of the call's spend operation, when the call
	// is one, and in OpsHostFacts.AppliedCalls of a later rewrite that applied the call's result.
	ID string

	// ParentRequestID is the RequestMeta.RequestID of the request that started the call, "" if none. The
	// module hashes it with id_hash("request", ...), so call.parent_request_hash equals that request's
	// request_hash.
	ParentRequestID string

	// At is the time the call started (the decision time for a refused keep-alive). It is the record's
	// Timestamp.
	At time.Time

	// Call is the call as the accountant sees it: model, upstream host, usage and Detached. Params is not
	// sent.
	Call accountant.ModelCall
	// UsagePresent is false when the call's response carried no usage (a refused call, or an upstream
	// error with no usage): then call.tokens is absent, not a zero tier map (E4).
	UsagePresent bool

	// Host holds the §6.15 fields marked H, the §6.2 identity and the config JSON.
	Host CallHostFacts

	// Extra holds declared host extras (§6.12); keys outside WithExtra's declarations are dropped.
	Extra map[string]any
}

// CallHostFacts holds everything a host gives for one accountant.call event beyond the envelope.
type CallHostFacts struct {
	// Identity is the §6.2 identity. ProviderRequestHash is the call's own provider request id.
	// ThreadTurn is not sent: a call is not a turn of its thread.
	Identity IdentityFacts
	Fields   CallHostFields // §6.15 call.* fields
	// KeepAlive is the call.keepalive.* group. The module sends it only when Fields.Reason is
	// "keepalive"; for any other reason the group does not apply.
	KeepAlive *KeepAliveFacts

	// ConfigJSON is as HostFacts.ConfigJSON: hashed into cg.engine.config_hash, never sent.
	ConfigJSON string
}

// CallHostFields holds the §6.15 call.* fields that the host reports for one call. Pointer fields are
// optional values: absent when nil (E4). An empty string is absent.
type CallHostFields struct {
	Reason    string           // Names.Enums["call.reason"] plus "keepalive", else "other"
	Component string           // as acct.ops[].call.component: Names.Components, else "other"
	Purpose   string           // as acct.ops[].call.purpose: fixed list
	Outcome   string           // sent | refused | failed
	Status    *int             // upstream status (sent and failed only)
	ErrorKind string           // as resp.error_kind, without denied and client_canceled
	Error     *ErrorClassFacts // call.error.* (§6.6.2)
	LatencyMs *int             // send to last byte
	Cost      *float64         // in Currency
	Currency  string           // as cost.currency; present whenever Cost or KeepAlive.ProjectedCost is present
}

// KeepAliveFacts holds the call.keepalive.* fields: the §6.10 ping fields that only a keep-alive has.
type KeepAliveFacts struct {
	// Window is the keep-alive window id: accountant.PingWindowID(thread, window start). The module hashes
	// it with id_hash("change", ...), the same as cg.ping.window.
	Window            string
	Kind              string   // as cg.ping.kind
	Index             *int     // as cg.ping.index
	RefuseReason      string   // as cg.ping.refuse_reason
	ScheduledOffsetMs *int     // as cg.ping.scheduled_offset_ms
	PrefixTokens      *int     // as cg.ping.prefix_tokens
	ProjectedCost     *float64 // as cg.ping.projected_cost, in CallHostFields.Currency
	SummaryRefresh    string   // as cg.ping.summary_refresh
}

// callReason resolves a call.reason value: the built-in "keepalive", a host-declared value, else "other"
// (E1).
func (e *Emitter) callReason(v string) string {
	if v == ReasonKeepAlive {
		return v
	}
	return opsEnumOr(v, e.names.Enums["call.reason"])
}

// Call emits one accountant.call event: the envelope, the §6.2 identity (without request_hash and
// thread.turn) and the §6.15 call.* fields.
//
// Without WithKeepAliveCalls, a Call with Reason "keepalive" is refused: it uses a producer.seq and
// counts in stats.refused, and no record goes out. In that mode keep-alives go out as accountant.ping, so
// one run never sends the same keep-alive as both (§6.15).
func (e *Emitter) Call(c Call) {
	if c.Host.Fields.Reason == ReasonKeepAlive && !e.keepAliveCalls {
		e.nextSeq()
		e.refused.Add(1)
		return
	}
	e.emitCall(c)
}

// emitCall emits c as an accountant.call record, with no check of the keep-alive mode.
func (e *Emitter) emitCall(c Call) {
	e.emit(eventCall, c.At, func(rec *log.Record) {
		thread := c.Thread
		ident := c.Host.Identity
		ident.ThreadTurn = nil // a call carries no thread.turn (§6.2)
		e.encodeIdentity(rec, c.Session, "", &thread, ident)
		e.encodeConfigHash(rec, c.Host.ConfigJSON)
		rec.AddAttributes(e.encodeCall(c)...)
		rec.AddAttributes(e.encodeExtraValues(c.Extra)...)
	})
}

// encodeCall builds the §6.15 call.* attributes of c.
func (e *Emitter) encodeCall(c Call) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	str := func(key, v string) {
		if v != "" {
			attrs = append(attrs, attribute.String(key, v))
		}
	}
	num := func(key string, v *int) {
		if v != nil {
			attrs = append(attrs, attribute.Int64(key, int64(*v)))
		}
	}
	f := c.Host.Fields
	if c.ID != "" {
		str("call.id", e.hasher.idHash("call", c.ID))
	}
	if c.ParentRequestID != "" {
		str("call.parent_request_hash", e.hasher.idHash("request", c.ParentRequestID))
	}
	reason := ""
	if f.Reason != "" {
		reason = e.callReason(f.Reason)
		str("call.reason", reason)
	}
	if v, ok := opsOptionalEnum(f.Component, e.names.Components); ok {
		str("call.component", v)
	}
	if v, ok := opsOptionalEnum(f.Purpose, opsPurposeValues); ok {
		str("call.purpose", v)
	}
	if f.Outcome != "" {
		str("call.outcome", enumOrOther(f.Outcome, callOutcomes...))
	}
	if c.Call.Model != "" {
		str("call.model", modelIDOrOther(c.Call.Model))
	}
	if c.Call.Host != "" {
		str("call.route.host_hash", e.hasher.idHash("host", c.Call.Host))
	}
	if c.UsagePresent {
		if s, ok := jsonAttr(callUsageTierMap(c.Call.Usage)); ok {
			str("call.tokens", s)
		}
	}
	attrs = append(attrs, attribute.Bool("call.detached", c.Call.Detached))
	num("call.status", f.Status)
	if f.ErrorKind != "" {
		str("call.error_kind", enumOrOther(f.ErrorKind, pingErrorKinds...))
	}
	attrs = append(attrs, encodeErrorClass("call.error", f.Error)...)
	num("call.latency_ms", f.LatencyMs)
	if f.Cost != nil {
		attrs = append(attrs, attribute.Float64("call.cost", *f.Cost))
	}
	if f.Currency != "" {
		str("call.currency", enumOrOther(f.Currency, "usd", "credits", "other"))
	}
	if ka := c.Host.KeepAlive; ka != nil && reason == ReasonKeepAlive {
		if ka.Window != "" {
			str("call.keepalive.window", e.hasher.idHash("change", ka.Window))
		}
		if ka.Kind != "" {
			str("call.keepalive.kind", enumOrOther(ka.Kind, pingKinds...))
		}
		num("call.keepalive.index", ka.Index)
		if ka.RefuseReason != "" {
			str("call.keepalive.refuse_reason", enumOrOther(ka.RefuseReason, pingRefuseReasons...))
		}
		num("call.keepalive.scheduled_offset_ms", ka.ScheduledOffsetMs)
		num("call.keepalive.prefix_tokens", ka.PrefixTokens)
		if ka.ProjectedCost != nil {
			attrs = append(attrs, attribute.Float64("call.keepalive.projected_cost", *ka.ProjectedCost))
		}
		if ka.SummaryRefresh != "" {
			str("call.keepalive.summary_refresh", enumOrOther(ka.SummaryRefresh, pingSummaryRefreshValues...))
		}
	}
	return attrs
}

// pingAsCall gives the accountant.call form of a ping (§6.15, the deprecation of accountant.ping): reason
// "keepalive", the §6.10 fields moved to their call.* or call.keepalive.* place, and tokens for a sent
// ping only, as on cg.ping.tokens. A ping kind that is also a purpose value sets call.purpose. A plain
// ping has no call id and no parent request, so call.id and call.parent_request_hash are absent. A ping
// that stands in for a committed call (Ping.CallID set) carries that call's id: call.id = id_hash("call",
// CallID), so a later rewrite's applied_call joins this ping's own event (§6.9, §6.15.3). A ping never
// carries a parent request, so call.parent_request_hash stays absent either way.
func pingAsCall(p Ping) Call {
	f := p.Host.Fields
	purpose := ""
	if f.Kind != otherValue && opsInList(f.Kind, opsPurposeValues) {
		purpose = f.Kind
	}
	return Call{
		Session:      p.Ping.Session,
		Thread:       accountant.Thread{ID: p.Ping.ThreadID, Parent: p.ParentThreadID},
		ID:           p.CallID,
		At:           p.Ping.At,
		Call:         accountant.ModelCall{Host: p.Ping.Host, Model: p.Ping.Model, Usage: p.Ping.Usage},
		UsagePresent: f.Outcome == "sent",
		Host: CallHostFacts{
			Identity: p.Host.Identity,
			Fields: CallHostFields{
				Reason:    ReasonKeepAlive,
				Purpose:   purpose,
				Outcome:   f.Outcome,
				Status:    f.Status,
				ErrorKind: f.ErrorKind,
				LatencyMs: f.LatencyMs,
				Cost:      f.Cost,
				Currency:  f.Currency,
			},
			KeepAlive: &KeepAliveFacts{
				Window:            p.Window,
				Kind:              f.Kind,
				Index:             f.Index,
				RefuseReason:      f.RefuseReason,
				ScheduledOffsetMs: f.ScheduledOffsetMs,
				PrefixTokens:      f.PrefixTokens,
				ProjectedCost:     f.ProjectedCost,
				SummaryRefresh:    f.SummaryRefresh,
			},
			ConfigJSON: p.Host.ConfigJSON,
		},
		Extra: p.Extra,
	}
}
