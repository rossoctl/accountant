package events

import "time"

// TimingPoints are the raw §6.4 instants a host measures for one request (docs/events/events.md §6.4).
// A zero time.Time means the host did not see that point. TimingFromPoints maps them to TimingFacts.
//
// A host that reads the whole request body before its own clock starts sets LastRequestByte equal to
// Start: body_read_ms is then 0, and pipeline_ms is Start to Forward.
type TimingPoints struct {
	// Start is t0: the host read the first request byte.
	Start time.Time
	// LastRequestByte is the host read the last request byte.
	LastRequestByte time.Time
	// Forward is the host sent the request upstream. Zero when the request was not forwarded.
	Forward time.Time
	// FirstByte is the first response byte from upstream.
	FirstByte time.Time
	// FirstToken is the first content delta of a stream. Zero for a response that is not a stream.
	FirstToken time.Time
	// End is the host sent the last byte to the client. response_end_ms is Forward to End. A host that
	// buffers the stream (resp.sse_buffered) sends its last byte after the last upstream byte, so its
	// response_end_ms includes the buffer time.
	End time.Time
	// Connect is the dial and TLS time to upstream. Zero when the host did not measure it. connect_ms
	// is whole milliseconds, so a measured connect under 1 ms is written as 0.
	Connect time.Duration
	// ConnectReused is true when the host used a pooled connection. connect_ms is then absent.
	ConnectReused bool
}

// TimingFromPoints maps p to the §6.4 anchor pairs:
//   - body_read_ms is Start to LastRequestByte, and total_ms is Start to End. Both are plain int, so a
//     missing point gives 0, not absent.
//   - pipeline_ms is LastRequestByte to Forward.
//   - ttfb_ms, first_token_ms and response_end_ms are Forward to FirstByte, FirstToken and End.
//   - connect_ms is Connect. It is absent when Connect is 0 or ConnectReused is true.
//
// Each optional field is nil (absent, E4) when one of its two points is zero. TimingFromPoints does not
// set TZOffsetMin or CGEngineMS: the host sets them on the result.
func TimingFromPoints(p TimingPoints) TimingFacts {
	tf := TimingFacts{
		BodyReadMS:    msBetween(p.Start, p.LastRequestByte),
		TotalMS:       msBetween(p.Start, p.End),
		PipelineMS:    msPtr(p.LastRequestByte, p.Forward),
		TTFBMS:        msPtr(p.Forward, p.FirstByte),
		FirstTokenMS:  msPtr(p.Forward, p.FirstToken),
		ResponseEndMS: msPtr(p.Forward, p.End),
	}
	if !p.ConnectReused && p.Connect > 0 {
		ms := int(p.Connect.Milliseconds())
		tf.ConnectMS = &ms
	}
	return tf
}

// msBetween is the duration from one point to the next in milliseconds, or 0 when a point is zero.
func msBetween(from, to time.Time) int {
	if from.IsZero() || to.IsZero() {
		return 0
	}
	return int(to.Sub(from).Milliseconds())
}

// msPtr is msBetween for an optional field: nil when a point is zero.
func msPtr(from, to time.Time) *int {
	if from.IsZero() || to.IsZero() {
		return nil
	}
	ms := int(to.Sub(from).Milliseconds())
	return &ms
}

// RouteInput holds the §6.2 and §6.3 facts that a host has for every request. Tenant and Project are raw
// identifiers: the Emitter hashes them, and never sends them in clear.
type RouteInput struct {
	Tenant, Project           string
	Provider, ModelRequested  string
	ClientName, ClientVersion string
}

// ResponseInput holds the §6.6 facts that a host has when the request ends.
type ResponseInput struct {
	// Status is the status sent to the client.
	Status int
	// Failure is the host's failure class for this request, or FailureNone. ErrorKind maps it, with
	// Status, to resp.error_kind.
	Failure Failure
	// StopReason is the model's stop reason, or "" when not known.
	StopReason string
	// SSEBuffered is nil when the response was not a stream, or when the host did not observe it.
	SSEBuffered *bool
}

// ResponseFromInput maps r to ResponseFacts: Status, resp.error_kind from ErrorKind(r.Status, r.Failure),
// resp.stop_reason and resp.sse_buffered. A "" error kind or stop reason is absent (E4). The host sets
// the other ResponseFacts fields (Bytes, BlkText, BlkThinking, ToolUseBy) on the result.
func ResponseFromInput(r ResponseInput) ResponseFacts {
	rf := ResponseFacts{Status: r.Status, SSEBuffered: r.SSEBuffered}
	if kind := ErrorKind(r.Status, r.Failure); kind != "" {
		rf.ErrorKind = &kind
	}
	if r.StopReason != "" {
		reason := r.StopReason
		rf.StopReason = &reason
	}
	return rf
}

// BuildHostFacts fills the part of HostFacts that every host has: identity (tenant, project), route
// (provider, model, client), timing (TimingFromPoints) and response (ResponseFromInput). Every other
// field stays at its zero value, which E4 reads as "not known". The host fills the rest on the result.
func BuildHostFacts(route RouteInput, resp ResponseInput, timing TimingPoints) HostFacts {
	return HostFacts{
		Identity: IdentityFacts{
			TenantHash:  route.Tenant,
			ProjectHash: route.Project,
		},
		Route: RouteFacts{
			ClientName:     route.ClientName,
			ClientVersion:  route.ClientVersion,
			Provider:       route.Provider,
			ModelRequested: route.ModelRequested,
		},
		Timing:   TimingFromPoints(timing),
		Response: ResponseFromInput(resp),
	}
}
