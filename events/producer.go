package events

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"

	"go.opentelemetry.io/otel/attribute"
)

// producerIDPattern is the format of service.instance.id (docs/events/events.md §6.1): 32 hex characters.
var producerIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// producerVersionPattern is the version format of docs/events/events.md §6.3 (client.version), reused
// for service.version (§6.1).
var producerVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+([-.][0-9A-Za-z.]{1,16})?$`)

// Producer identifies the process that emits events: one host process on one machine
// (docs/events/events.md §6.1).
type Producer struct {
	// ID is service.instance.id: a random id of one install, kept on disk by the host. Not derived from
	// the host name.
	ID string
	// Kind is service.name: the host's name, one of the values the schema allows (docs/events/events.md
	// §6.1).
	Kind string
	// Version is service.version: the host version.
	Version string
	// EngineVersion is cg.engine.version: the engine version of the component named in
	// docs/events/events.md §6.9.1. Empty when the host has no such engine.
	EngineVersion string
	// RunID is producer.run_id: a random id of this process start, set by NewProducer. A restart gives a
	// new RunID, and producer.seq starts again at 1.
	RunID string
}

// NewProducer builds a Producer and checks the formats of docs/events/events.md §6.1: id must be 32 hex
// characters, kind must not be empty, and version and engineVersion (when given) must match the
// client.version format (§6.3). RunID is set to a new random id.
func NewProducer(id, kind, version string) (Producer, error) {
	if err := checkProducerFields(id, kind, version, ""); err != nil {
		return Producer{}, err
	}
	runID, err := randomHex(16)
	if err != nil {
		return Producer{}, fmt.Errorf("events: new run id: %w", err)
	}
	return Producer{ID: id, Kind: kind, Version: version, RunID: runID}, nil
}

// checkProducer re-checks the formats of p, so a Producer built by hand cannot skip them
// (docs/events/events.md §8).
func checkProducer(p Producer) error {
	if err := checkProducerFields(p.ID, p.Kind, p.Version, p.EngineVersion); err != nil {
		return err
	}
	if p.RunID == "" {
		return fmt.Errorf("events: producer run id must not be empty")
	}
	return nil
}

// checkProducerFields checks the formats NewProducer and checkProducer share: id, kind, version and,
// when given, engineVersion. It leaves RunID to the caller, because NewProducer checks the others before
// it makes one.
func checkProducerFields(id, kind, version, engineVersion string) error {
	if !validProducerID(id) {
		return fmt.Errorf("events: producer id %q does not match %s", id, producerIDPattern)
	}
	if kind == "" {
		return fmt.Errorf("events: producer kind must not be empty")
	}
	if !validProducerVersion(version) {
		return fmt.Errorf("events: producer version %q does not match %s", version, producerVersionPattern)
	}
	if engineVersion != "" && !validProducerVersion(engineVersion) {
		return fmt.Errorf("events: producer engine version %q does not match %s", engineVersion, producerVersionPattern)
	}
	return nil
}

func validProducerID(id string) bool     { return producerIDPattern.MatchString(id) }
func validProducerVersion(v string) bool { return producerVersionPattern.MatchString(v) }

// ResourceAttributes gives the §6.1 OTel resource attributes of p: the fields that do not change inside
// one run, and so are sent once for each export batch rather than on every record. The host adds them to
// the resource of the LoggerProvider it builds, before it calls New.
//
// ResourceAttributes checks the same formats New does (docs/events/events.md §8: "New and
// ResourceAttributes check the formats again, so a Producer built by hand cannot skip them"), so a
// Producer built by hand with a bad field never puts that field on the resource in clear. A field that
// fails its check is left out, not sent as given (E4: absent is unknown).
func ResourceAttributes(p Producer) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	if validProducerID(p.ID) {
		attrs = append(attrs, attribute.String("service.instance.id", p.ID))
	}
	if p.RunID != "" {
		attrs = append(attrs, attribute.String("producer.run_id", p.RunID))
	}
	if p.Kind != "" {
		attrs = append(attrs, attribute.String("service.name", p.Kind))
	}
	if validProducerVersion(p.Version) {
		attrs = append(attrs, attribute.String("service.version", p.Version))
	}
	if v := accountantVersion(); v != "" {
		attrs = append(attrs, attribute.String("producer.accountant.version", v))
	}
	if p.EngineVersion != "" && validProducerVersion(p.EngineVersion) {
		attrs = append(attrs, attribute.String("cg.engine.version", p.EngineVersion))
	}
	return attrs
}

// randomHex gives a random hex string of 2*n characters.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
