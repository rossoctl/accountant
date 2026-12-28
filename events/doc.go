// Package events turns each request and each host-made model call (a keep-alive ping is one) into one
// structural event: an OTel log record with no text, no tool names and no free strings, only enums, keyed
// hashes, versions and model ids that pass a format check (docs/events/events.md).
//
// This module is separate from the root module because it needs the OTel logs API, and the root module
// imports only the standard library (R3), the same reason metrics and host are their own modules. A host
// brings the OTel SDK and the exporter; this module only builds records and calls log.Logger.Emit.
//
// This is the scaffold of accountant#85: the envelope, identity hashing and the Emitter's lifecycle
// (sequence numbers, option validation, fail-open). The field groups of docs/events/events.md §6.3–§6.13
// are filled in by later changes.
package events
