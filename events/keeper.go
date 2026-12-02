package events

import "go.opentelemetry.io/otel/attribute"

// This file encodes the §6.9.3 group of docs/events/events.md: cg.ka.*, the keeper's view after the
// response. Every field is host-sourced (H). The whole group is part of cg.* and so does not apply on a
// host with no engine; encodeCGEngine skips it there.

// cgKAWaitCauseValues is the fixed enum of cg.ka.wait_cause (docs/events/events.md §6.9.3).
var cgKAWaitCauseValues = []string{"own_tool", "background", "human", "teammate", "done", "none"}

// KeeperFacts holds the cg.ka.* fields (docs/events/events.md §6.9.3). An absent optional field (nil
// pointer, or "" for an enum) is not written (E4).
type KeeperFacts struct {
	WaitCause          string // own_tool | background | human | teammate | done | none (fixed list)
	WaitTimeoutMs      *int   // the timeout of the awaited tool, when known
	WakeDueMs          *int   // when a scheduled wake-up is due, from t0
	OpenBackground     *int   // open background tasks
	OpenTeammate       *int   // open teammates
	Strategy           string // the strategy in force; Names.Enums["cg.ka.strategy"], else "other"
	GrantedTTLS        *int   // the TTL the keeper granted the entry, in seconds
	PlannedPings       *int   //
	PlannedOffsetsMs   []int  // planned ping times from t0; empty when no ping is planned
	Held               *bool  // the keeper holds the entry
	SkipReason         string // why the keeper holds no entry; Names.Enums["cg.ka.skip_reason"], else "other"
	CfgMinPrefixTokens *int   // the prefix floor applied to this wait, after every config layer
	CfgMaxPings        *int   // effective setting
	CfgMaxBodyBytes    *int   // effective setting
	// PlannedOffsetsSet distinguishes an empty plan (no ping is planned, a real fact) from an absent one.
	// cg.ka.planned_offsets_ms is "empty when no ping is planned", so an empty slice is meaningful; set this
	// true to emit it, false to leave it absent (E4).
	PlannedOffsetsSet bool
}

// encodeKeeper encodes the cg.ka.* fields as flat scalar attributes, with cg.ka.planned_offsets_ms as a
// native OTel int-slice attribute (attribute.IntSlice): it is a flat list of ints, so it needs no JSON
// blob. Each field is absent when the host gave no value (E4).
func (e *Emitter) encodeKeeper(ka *KeeperFacts) []attribute.KeyValue {
	if ka == nil {
		return nil
	}
	var attrs []attribute.KeyValue
	if v, ok := opsOptionalEnum(ka.WaitCause, cgKAWaitCauseValues); ok {
		attrs = append(attrs, attribute.String("cg.ka.wait_cause", v))
	}
	attrs = appendIntPtr(attrs, "cg.ka.wait_timeout_ms", ka.WaitTimeoutMs)
	attrs = appendIntPtr(attrs, "cg.ka.wake_due_ms", ka.WakeDueMs)
	attrs = appendIntPtr(attrs, "cg.ka.open_background", ka.OpenBackground)
	attrs = appendIntPtr(attrs, "cg.ka.open_teammate", ka.OpenTeammate)
	if v, ok := opsOptionalEnum(ka.Strategy, e.names.Enums["cg.ka.strategy"]); ok {
		attrs = append(attrs, attribute.String("cg.ka.strategy", v))
	}
	attrs = appendIntPtr(attrs, "cg.ka.granted_ttl_s", ka.GrantedTTLS)
	attrs = appendIntPtr(attrs, "cg.ka.planned_pings", ka.PlannedPings)
	if ka.PlannedOffsetsSet {
		offs := ka.PlannedOffsetsMs
		if offs == nil {
			offs = []int{}
		}
		attrs = append(attrs, attribute.IntSlice("cg.ka.planned_offsets_ms", offs))
	}
	attrs = appendBoolPtr(attrs, "cg.ka.held", ka.Held)
	if v, ok := opsOptionalEnum(ka.SkipReason, e.names.Enums["cg.ka.skip_reason"]); ok {
		attrs = append(attrs, attribute.String("cg.ka.skip_reason", v))
	}
	attrs = appendIntPtr(attrs, "cg.ka.cfg.min_prefix_tokens", ka.CfgMinPrefixTokens)
	attrs = appendIntPtr(attrs, "cg.ka.cfg.max_pings", ka.CfgMaxPings)
	attrs = appendIntPtr(attrs, "cg.ka.cfg.max_body_bytes", ka.CfgMaxBodyBytes)
	return attrs
}

// appendIntPtr appends an int attribute under key when p is not nil (E4: absent is unknown).
func appendIntPtr(attrs []attribute.KeyValue, key string, p *int) []attribute.KeyValue {
	if p != nil {
		attrs = append(attrs, attribute.Int(key, *p))
	}
	return attrs
}

// appendBoolPtr appends a bool attribute under key when p is not nil (E4).
func appendBoolPtr(attrs []attribute.KeyValue, key string, p *bool) []attribute.KeyValue {
	if p != nil {
		attrs = append(attrs, attribute.Bool(key, *p))
	}
	return attrs
}
