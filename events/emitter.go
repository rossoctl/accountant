package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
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

	seq     atomic.Uint64
	refused atomic.Uint64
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

// WithStatsInterval sets how often the Emitter would emit an accountant.stats snapshot. This scaffold
// stores the interval; periodic emission during the run is follow-up work (accountant#85). Close always
// emits one final snapshot regardless of this option.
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
		logger:   l,
		hasher:   h,
		producer: p,
		extras:   make(map[string]ExtraType),
	}
	for _, opt := range opts {
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// checkProducer re-checks the formats of p, so a Producer built by hand cannot skip them
// (docs/events/events.md §8).
func checkProducer(p Producer) error {
	if !producerIDPattern.MatchString(p.ID) {
		return fmt.Errorf("events: producer id %q does not match %s", p.ID, producerIDPattern)
	}
	if p.Kind == "" {
		return fmt.Errorf("events: producer kind must not be empty")
	}
	if !producerVersionPattern.MatchString(p.Version) {
		return fmt.Errorf("events: producer version %q does not match %s", p.Version, producerVersionPattern)
	}
	if p.EngineVersion != "" && !producerVersionPattern.MatchString(p.EngineVersion) {
		return fmt.Errorf("events: producer engine version %q does not match %s", p.EngineVersion, producerVersionPattern)
	}
	if p.RunID == "" {
		return fmt.Errorf("events: producer run id must not be empty")
	}
	return nil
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
		attribute.Int64("producer.seq", int64(seq)),
	)
	if extra != nil {
		extra(&rec)
	}
	e.logger.Emit(context.Background(), rec)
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

// Close emits the last accountant.stats event. Field encoding for §6.11 is follow-up work
// (accountant#85); this scaffold emits the envelope only.
func (e *Emitter) Close() { e.emit(eventStats, nil) }

// ExportErrorHandler gives an otel.ErrorHandler the host registers for the export path of the
// LoggerProvider it built for this Emitter, so an export failure is observable the same way as any other
// OTel error.
func (e *Emitter) ExportErrorHandler() otel.ErrorHandler {
	return otel.ErrorHandlerFunc(func(err error) {
		e.refused.Add(1)
	})
}
