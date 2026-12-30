package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// Event names (docs/events/events.md §6).
const (
	eventRequest = "accountant.request"
	eventPing    = "accountant.ping" // deprecated: a keep-alive is an accountant.call with reason keepalive (§6.15)
	eventCall    = "accountant.call"
	eventSignal  = "accountant.signal"
	eventStats   = "accountant.stats"
)

// schemaVersion is the schema_version of every record this module emits (docs/events/events.md §6.1).
// A new field does not change it; a changed meaning does.
const schemaVersion = 1

// defaultStatsInterval is the statsInterval New sets when the host does not call WithStatsInterval
// (docs/events/events.md §6.11): every 60 seconds, and at shutdown.
const defaultStatsInterval = 60 * time.Second

// Emitter builds and emits the events of one producer. An Emitter is safe for concurrent use.
type Emitter struct {
	logger   log.Logger
	hasher   *Hasher
	producer Producer
	names    Names
	extras   map[string]ExtraType

	statsInterval time.Duration
	statsExtras   func() map[string]any

	seq          atomic.Uint64
	refused      atomic.Uint64 // a validation rule in §7 failed (E7/E8), or a keepalive Call in the default mode (§6.15.3); counted as a record
	exportErrors atomic.Uint64 // the OTel export path failed, after a record was already emitted (§6.11: a count of errors, not of records)
	emitted      atomic.Uint64 // records handed to the OTel logger (§6.11 stats.emitted); counted in emit
	extraDropped atomic.Uint64 // a §6.12 extra value dropped (undeclared key, type mismatch, not finite, over the per-event limit); §6.11 stats.extra_dropped

	started time.Time // set in New; §6.11 stats.uptime_s

	// Periodic accountant.stats (§6.11, accountant#85). statsInterval defaults to
	// defaultStatsInterval; WithStatsInterval overrides it. New always starts runStats; Close closes
	// statsStop to stop it and waits on statsDone before the final snapshot, so the ticker and the
	// final emit never run at once. A host must call Close to stop the ticker goroutine. closeOnce
	// makes Close idempotent.
	statsStop chan struct{}
	statsDone chan struct{}
	closeOnce sync.Once

	// Per-thread common_prefix state, bounded by maxThreads (§6.5, §8). The request integration reads
	// and writes it via e.threads.get/put; ForgetThread drops a thread. maxThreads defaults to 1024
	// and is set by WithMaxThreads.
	maxThreads int
	threads    *threadState

	// prefixAtMessages gates body.out.prefix_at_messages (§6.5). Off by default: WithPrefixAtMessages
	// turns it on.
	prefixAtMessages bool

	// keepAliveCalls is the keep-alive mode of §6.15. Off by default: Ping emits accountant.ping, and a
	// Call with reason keepalive is refused. WithKeepAliveCalls turns it on: Ping emits accountant.call.
	keepAliveCalls bool
}

// Option configures an Emitter at New.
type Option func(*Emitter) error

// WithNames declares every name the host may send in clear (docs/events/events.md §8). New returns an
// error for a value of n.Reasons or n.Enums that does not match the enum-value format of §6.12.
func WithNames(n Names) Option {
	return func(e *Emitter) error {
		if err := n.validate(); err != nil {
			return err
		}
		e.names = n
		return nil
	}
}

// WithStatsInterval overrides how often the Emitter emits an accountant.stats snapshot (§6.11).
// Without this option, New uses defaultStatsInterval (60s). New always starts a ticker goroutine that
// calls emitStats every d; Close stops it. Close always emits one final snapshot regardless of this
// option.
func WithStatsInterval(d time.Duration) Option {
	return func(e *Emitter) error {
		if d <= 0 {
			return fmt.Errorf("events: stats interval must be positive, got %s", d)
		}
		e.statsInterval = d
		return nil
	}
}

// WithPrefixAtMessages turns on body.out.prefix_at_messages (docs/events/events.md §6.5): a {hash,
// bytes} entry at every position of the messages section, not only at breakpoints. Off by default,
// because a long thread's full list adds noticeably to every request's payload.
func WithPrefixAtMessages() Option {
	return func(e *Emitter) error {
		e.prefixAtMessages = true
		return nil
	}
}

// WithKeepAliveCalls sends every keep-alive as an accountant.call event with reason "keepalive"
// (docs/events/events.md §6.15), not as the deprecated accountant.ping. With it, Ping emits an
// accountant.call record, and Call accepts reason "keepalive". Without it, Ping emits accountant.ping, and
// Call refuses reason "keepalive". So one run sends each keep-alive under one event name only.
func WithKeepAliveCalls() Option {
	return func(e *Emitter) error {
		e.keepAliveCalls = true
		return nil
	}
}

// WithExtra declares one host extra (docs/events/events.md §6.12). key must match
// ^[a-z][a-z0-9_]{0,31}$; an Enum's values must match the same pattern. A host declares at most 64
// extras.
func WithExtra(key string, t ExtraType) Option {
	return func(e *Emitter) error {
		if err := checkExtraKey(key); err != nil {
			return err
		}
		if t.kind == extraEnum {
			if err := checkEnumValues(t.values); err != nil {
				return err
			}
		}
		if _, exists := e.extras[key]; exists {
			return fmt.Errorf("events: extra %q already declared", key)
		}
		if len(e.extras) >= maxExtras {
			return fmt.Errorf("events: at most %d extras may be declared", maxExtras)
		}
		e.extras[key] = t
		return nil
	}
}

// WithStatsExtras gives the function the Emitter calls at each stats snapshot to fill the stats event's
// extras (docs/events/events.md §6.12.2).
func WithStatsExtras(f func() map[string]any) Option {
	return func(e *Emitter) error {
		if f == nil {
			return fmt.Errorf("events: stats extras function must not be nil")
		}
		e.statsExtras = f
		return nil
	}
}

// New builds an Emitter. l is the OTel Logger the host built for "accountant/events" on a LoggerProvider
// whose resource holds ResourceAttributes(p) (docs/events/events.md §9). h and p must not be nil / the
// zero value.
func New(l log.Logger, h *Hasher, p Producer, opts ...Option) (*Emitter, error) {
	if l == nil {
		return nil, fmt.Errorf("events: logger must not be nil")
	}
	if h == nil {
		return nil, fmt.Errorf("events: hasher must not be nil")
	}
	if err := checkProducer(p); err != nil {
		return nil, err
	}
	e := &Emitter{
		logger:        l,
		hasher:        h,
		producer:      p,
		extras:        make(map[string]ExtraType),
		started:       time.Now(),
		maxThreads:    defaultMaxThreads,
		statsInterval: defaultStatsInterval,
	}
	for _, opt := range opts {
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	e.threads = newThreadState(e.maxThreads)
	e.statsStop = make(chan struct{})
	e.statsDone = make(chan struct{})
	go e.runStats()
	return e, nil
}

// nextSeq takes the next producer.seq, before validation (E7, docs/events/events.md §7): a refused event
// still uses a number, so a gap in seq always means a lost or refused event.
func (e *Emitter) nextSeq() uint64 { return e.seq.Add(1) }

// newEventID gives a random 128-bit event_id, hex (docs/events/events.md §6.1).
func newEventID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// emit builds the envelope of one record and hands it to the OTel logger (E5: no I/O, no lock held
// across it). A panic while building the record is recovered and counted as refused (E8); the request
// that caused it is not affected.
//
// at is the wall time the event describes (§6): a request's t0, a ping's decision time, or the
// snapshot/accept time for stats and signal, which the caller takes at call time (time.Now()).
// ObservedTimestamp is always the time emit runs, which can be later: a request's own Timestamp is
// t0, but Emitter.Request is called after the response finished, so the gap between the two is the
// request's own duration.
func (e *Emitter) emit(eventName string, at time.Time, extra func(*log.Record)) {
	seq := e.nextSeq()
	defer func() {
		if r := recover(); r != nil {
			e.refused.Add(1)
		}
	}()
	id, err := newEventID()
	if err != nil {
		e.refused.Add(1)
		return
	}
	var rec log.Record
	rec.SetEventName(eventName)
	rec.SetTimestamp(at)
	rec.SetObservedTimestamp(time.Now())
	rec.AddAttributes(
		attribute.Int64("schema_version", schemaVersion),
		attribute.String("event_id", id),
		attribute.String("hash_key_id", e.hasher.HashKeyID()),
		attribute.Int64("producer.seq", int64(seq)),
	)
	if extra != nil {
		extra(&rec)
	}
	e.logger.Emit(context.Background(), rec)
	e.emitted.Add(1) // handed to the logger (§6.11 stats.emitted); a refused event returns above and is not counted here
}

// Request emits one accountant.request event: the envelope (emit) plus every §6.2–§6.9.4 field this
// module knows how to encode.
func (e *Emitter) Request(r Request) {
	e.emit(eventRequest, r.Meta.At, func(rec *log.Record) {
		e.encodeIdentity(rec, r.Meta.Session, r.Meta.RequestID, &r.Thread, r.Host.Identity)
		e.encodeClientRoute(rec, r.Meta, r.Host.Route)
		e.encodeConfigHash(rec, r.Host.ConfigJSON)
		e.encodeTiming(rec, r.Host.Timing)
		e.encodeResponse(rec, r.Host.Response, r.Host.ToolDecls)
		e.encodeLimits(rec, r.Host.Limits)

		var attrs []attribute.KeyValue
		attrs = append(attrs, encodeBodyCounts("body.in", r.Client)...)
		attrs = append(attrs, encodeStructureFacts("body.in", r.Host.StructureIn)...)
		attrs = append(attrs, encodeBreakpoints("body.in", r.ClientBP)...)
		attrs = append(attrs, e.encodePrefixAtBreakpoints("body.in", r.Client, r.ClientBP)...)

		// body.out, and common_prefix's thread state, do not apply when the request was not forwarded
		// (resp.error_kind denied, docs/events/events.md §6.5).
		if !deniedResponse(r.Host.Response) {
			attrs = append(attrs, encodeBodyCounts("body.out", r.Forwarded)...)
			attrs = append(attrs, encodeStructureFacts("body.out", r.Host.StructureOut)...)
			attrs = append(attrs, encodeBreakpoints("body.out", r.ForwardBP)...)
			attrs = append(attrs, e.encodePrefixAtBreakpoints("body.out", r.Forwarded, r.ForwardBP)...)
			if e.prefixAtMessages {
				attrs = append(attrs, e.encodePrefixAtMessages("body.out", r.Forwarded)...)
			}

			key := threadKey(r.Meta.Session, r.Thread.ID)
			prev := e.threads.get(key)
			attrs = append(attrs, encodeCommonPrefix("body.out", commonPrefix(prev, r.Forwarded))...)
			e.threads.put(key, r.Forwarded)
		}

		attrs = append(attrs, e.encodeTrigger(r.Host.Trigger, r.Host.ToolDecls)...)
		attrs = append(attrs, e.encodeToolDecls(r.Host.ToolDecls, r.Host.ToolDeclsKnown)...)

		attrs = encodeTokensCost(attrs, r.Usage, r.UsagePresent, r.Host.Cost, r.Meta.Billing.Mode == accountant.BillingAPI)
		attrs = encodeCacheAcct(attrs, e.hasher, r.Result, r.Facts, r.Host.Cache, e.names)
		if r.Result != nil {
			attrs = encodeFailedChecks(attrs, r.Result.Checks, e.names)
			attrs = append(attrs, e.encodeOps(r.Result.Ops, r.Ops, r.Host.Ops)...)
		}
		attrs = append(attrs, e.encodeCGEngine(r.Host.CG)...)
		attrs = append(attrs, encodePlugins(r.Host.Plugins, e.names)...)
		attrs = append(attrs, e.encodeExtraValues(r.Extra)...)

		rec.AddAttributes(attrs...)
	})
}

// deniedResponse reports whether the response's resp.error_kind is "denied": the request did not go
// upstream, so body.out and the fields derived from it do not apply (docs/events/events.md §6.5, §6.6).
func deniedResponse(r ResponseFacts) bool {
	return r.ErrorKind != nil && *r.ErrorKind == "denied"
}

// encodeConfigHash appends cg.engine.config_hash when configJSON is non-empty: id_hash("config",
// configJSON) (docs/events/events.md §6.1). Absent on a host with no engine, and on a stats or signal
// record (callers for those kinds do not call this).
func (e *Emitter) encodeConfigHash(rec *log.Record, configJSON string) {
	if configJSON == "" {
		return
	}
	rec.AddAttributes(attribute.String("cg.engine.config_hash", e.hasher.idHash("config", configJSON)))
}

// Ping emits one accountant.ping event: the envelope plus §6.2 identity (without request_hash and
// thread.turn) and the §6.10 cg.ping.* fields.
//
// Deprecated: accountant.ping stays for one deprecation period (§6.15). With WithKeepAliveCalls, Ping
// emits the ping as an accountant.call event with reason "keepalive" instead. A new host calls Call.
func (e *Emitter) Ping(p Ping) {
	if e.keepAliveCalls {
		e.emitCall(pingAsCall(p))
		return
	}
	e.emit(eventPing, p.Ping.At, func(rec *log.Record) {
		thread := &accountant.Thread{ID: p.Ping.ThreadID, Parent: p.ParentThreadID}
		ident := p.Host.Identity
		ident.ThreadTurn = nil // a ping carries no thread.turn (§6.2)
		e.encodeIdentity(rec, p.Ping.Session, "", thread, ident)
		e.encodeConfigHash(rec, p.Host.ConfigJSON)
		rec.AddAttributes(e.encodePing(p.Window, p.Ping.Usage, p.Host.Fields)...)
		rec.AddAttributes(e.encodeExtraValues(p.Extra)...)
	})
}

// Signal emits one accountant.signal event: the envelope plus §6.2 identity (without request_hash and
// thread.*) and the §6.13 signal.* fields. Timestamp is the accept time, which the host gives by
// calling Signal synchronously as it accepts the signal, so time.Now() here is that time.
func (e *Emitter) Signal(s Signal) {
	e.emit(eventSignal, time.Now(), func(rec *log.Record) {
		e.encodeIdentity(rec, s.Session, "", nil, IdentityFacts{UserHash: s.User, TenantHash: s.Tenant})
		rec.AddAttributes(encodeSignal(s)...)
	})
}

// Close stops the periodic-stats goroutine (when one runs) and emits the last accountant.stats event
// with the run's counters (§6.11). It is idempotent.
func (e *Emitter) Close() {
	e.closeOnce.Do(func() {
		if e.statsStop != nil {
			close(e.statsStop)
			<-e.statsDone // wait, so the final snapshot never races a ticker emit
		}
		e.emitStats()
	})
}

// ExportErrorHandler gives an otel.ErrorHandler the host registers for the export path of the
// LoggerProvider it built for this Emitter, so an export failure is observable the same way as any other
// OTel error. It counts into exportErrors, not refused: an export failure happens after a record was
// already emitted with a producer.seq, so it is an error, not a lost record (docs/events/events.md §6.11).
func (e *Emitter) ExportErrorHandler() otel.ErrorHandler {
	return otel.ErrorHandlerFunc(func(err error) {
		e.exportErrors.Add(1)
	})
}
