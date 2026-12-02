package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// Event names (docs/events/events.md §6).
const (
	eventRequest = "accountant.request"
	eventPing    = "accountant.ping"
	eventSignal  = "accountant.signal"
	eventStats   = "accountant.stats"
)

// schemaVersion is the schema_version of every record this module emits (docs/events/events.md §6.1).
// A new field does not change it; a changed meaning does.
const schemaVersion = 1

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
	refused      atomic.Uint64 // a validation rule in §7 failed (E7/E8); counted as a record
	exportErrors atomic.Uint64 // the OTel export path failed, after a record was already emitted (§6.11: a count of errors, not of records)
	emitted      atomic.Uint64 // records handed to the OTel logger (§6.11 stats.emitted); counted in emit

	started time.Time // set in New; §6.11 stats.uptime_s

	// Periodic accountant.stats (§6.11, accountant#85). New starts runStats when statsInterval > 0;
	// Close closes statsStop to stop it and waits on statsDone before the final snapshot, so the
	// ticker and the final emit never run at once. closeOnce makes Close idempotent.
	statsStop chan struct{}
	statsDone chan struct{}
	closeOnce sync.Once

	// Per-thread common_prefix state, bounded by maxThreads (§6.5, §8). The request integration reads
	// and writes it via e.threads.get/put; ForgetThread drops a thread. maxThreads defaults to 1024
	// and is set by WithMaxThreads.
	maxThreads int
	threads    *threadState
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

// WithStatsInterval sets how often the Emitter emits an accountant.stats snapshot (§6.11). When d > 0,
// New starts a ticker goroutine that calls emitStats every d; Close stops it. Close always emits one
// final snapshot regardless of this option.
func WithStatsInterval(d time.Duration) Option {
	return func(e *Emitter) error {
		if d <= 0 {
			return fmt.Errorf("events: stats interval must be positive, got %s", d)
		}
		e.statsInterval = d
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
		logger:     l,
		hasher:     h,
		producer:   p,
		extras:     make(map[string]ExtraType),
		started:    time.Now(),
		maxThreads: defaultMaxThreads,
	}
	for _, opt := range opts {
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	e.threads = newThreadState(e.maxThreads)
	if e.statsInterval > 0 {
		e.statsStop = make(chan struct{})
		e.statsDone = make(chan struct{})
		go e.runStats()
	}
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
func (e *Emitter) emit(eventName string, extra func(*log.Record)) {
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
	rec.SetTimestamp(time.Now())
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

// Request emits one accountant.request event. Field encoding for §6.2–§6.9 is follow-up work
// (accountant#85); this scaffold emits the envelope only.
func (e *Emitter) Request(r Request) { e.emit(eventRequest, nil) }

// Ping emits one accountant.ping event. Field encoding for §6.10 is follow-up work (accountant#85); this
// scaffold emits the envelope only.
func (e *Emitter) Ping(p Ping) { e.emit(eventPing, nil) }

// Signal emits one accountant.signal event. Field encoding for §6.13 is follow-up work (accountant#85);
// this scaffold emits the envelope only.
func (e *Emitter) Signal(s Signal) { e.emit(eventSignal, nil) }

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
