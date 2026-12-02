package events

import (
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

// TimingFacts holds the §6.4 Timing fields a host reports for one accountant.request event
// (docs/events/events.md §6.4). Every field is Source H. All _ms values are durations in
// milliseconds on the proxy's monotonic clock, from t0 = the proxy read the first request byte.
//
// BodyReadMS and TotalMS are plain int in the spec table: the host always reports them. The other
// fields are int? (optional): a nil pointer means the host did not report the value, so the module
// writes no attribute for it (E4: absent is unknown). The module never writes a zero for a value the
// host did not give.
type TimingFacts struct {
	// TZOffsetMin is time.tz_offset_min: the user's offset from UTC, in minutes. Optional.
	TZOffsetMin *int
	// BodyReadMS is time.body_read_ms: t0 to the last request byte. Always reported.
	BodyReadMS int
	// PipelineMS is time.pipeline_ms: last request byte to the forward, including compaction.
	// Optional; does not apply when the request was not forwarded (resp.error_kind denied).
	PipelineMS *int
	// CGEngineMS is time.cg_engine_ms: the engine time of the component named in
	// docs/events/events.md §6.9.1, inside PipelineMS. Optional.
	CGEngineMS *int
	// ConnectMS is time.connect_ms: dial and TLS to upstream. Optional; absent when a pooled
	// connection was used.
	ConnectMS *int
	// TTFBMS is time.ttfb_ms: forward to the first response byte. Optional.
	TTFBMS *int
	// FirstTokenMS is time.first_token_ms: forward to the first content delta (stream only).
	// Optional.
	FirstTokenMS *int
	// ResponseEndMS is time.response_end_ms: forward to the last response byte. Optional; does not
	// apply when the request was not forwarded.
	ResponseEndMS *int
	// TotalMS is time.total_ms: t0 to the last byte sent to the client. Always reported.
	TotalMS int
}

// encodeTiming appends the §6.4 Timing attributes of host to rec (docs/events/events.md §6.4). It
// applies to the accountant.request event only. It writes BodyReadMS and TotalMS always, and each
// optional field only when its pointer is non-nil (E4: absent is unknown).
func (e *Emitter) encodeTiming(rec *log.Record, host TimingFacts) {
	attrs := []attribute.KeyValue{
		attribute.Int64("time.body_read_ms", int64(host.BodyReadMS)),
		attribute.Int64("time.total_ms", int64(host.TotalMS)),
	}
	if host.TZOffsetMin != nil {
		attrs = append(attrs, attribute.Int64("time.tz_offset_min", int64(*host.TZOffsetMin)))
	}
	if host.PipelineMS != nil {
		attrs = append(attrs, attribute.Int64("time.pipeline_ms", int64(*host.PipelineMS)))
	}
	if host.CGEngineMS != nil {
		attrs = append(attrs, attribute.Int64("time.cg_engine_ms", int64(*host.CGEngineMS)))
	}
	if host.ConnectMS != nil {
		attrs = append(attrs, attribute.Int64("time.connect_ms", int64(*host.ConnectMS)))
	}
	if host.TTFBMS != nil {
		attrs = append(attrs, attribute.Int64("time.ttfb_ms", int64(*host.TTFBMS)))
	}
	if host.FirstTokenMS != nil {
		attrs = append(attrs, attribute.Int64("time.first_token_ms", int64(*host.FirstTokenMS)))
	}
	if host.ResponseEndMS != nil {
		attrs = append(attrs, attribute.Int64("time.response_end_ms", int64(*host.ResponseEndMS)))
	}
	rec.AddAttributes(attrs...)
}
