package events

import "go.opentelemetry.io/otel/attribute"

// This file encodes the §6.9.1 group of docs/events/events.md: the engine summary, cg.*. A host gives the
// whole group, source H. On a host with no engine the whole cg.* group does not apply, so encodeCGEngine
// returns nil for a nil *CGEngineFacts and nothing in the group is emitted.

// Fixed enum value lists of §6.9.1 (docs/events/events.md). Each list is in the spec text, not in Names.
var (
	cgModeValues                  = []string{"observe", "enforce"}
	cgFallbackReasonValues        = []string{"bypassed", "below_threshold", "wire_order", "count_changed", "panic", "other"}
	cgCompactionPointSourceValues = []string{"measured", "assumed", "window_fallback", "other"}
	cgSummaryGateBasisValues      = []string{"thread", "session"}
	// cgPresetLiterals are the two non-preset cg.preset values the spec adds to Names.Presets
	// (docs/events/events.md §6.9.1 line 695): custom (no preset) and other.
	cgPresetLiterals = []string{"custom", "other"}
)

// CGEngineFacts holds the §6.9.1 engine summary, with its sub-groups. A nil *CGEngineFacts
// means the host has no engine: the whole cg.* group does not apply (docs/events/events.md §6.9.1). A nil
// sub-group pointer means that sub-group does not apply (for example the sweep did not run).
type CGEngineFacts struct {
	Mode               string // observe | enforce
	Applied            bool   // the forwarded body is the compacted one
	FallbackReason     string // why the original body was forwarded in enforce mode; see cgFallbackReasonValues
	CacheAware         bool   // the cache-aware pipeline ran
	Preset             string // engine preset; Names.Presets plus "custom"/"other", else "other"
	TokensBefore       int    // engine counts, whole request
	TokensAfter        int
	FrozenTokens       int   // prefix left alone for cache safety
	PrefixRewritten    *bool // a change landed inside the previous turn's cached prefix; absent when unknown
	SavedGross         int   // engine tokens
	SavedUnique        int
	AttemptedTokens    *int   // tokens the engine tried to remove
	RestoredTokens     *int   // tokens it put back
	CompactionPoint    *int   // the token count at which the client compacts
	CompactionPointSrc string // measured | assumed | window_fallback | other

	Components []ComponentFact // §6.9.2
	Sweep      *SweepFacts     // §6.9.1 cg.sweep.*
	Expand     *ExpandFacts    // §6.9.1 cg.expand.*
	Defer      *DeferFacts     // §6.9.1 cg.defer.*
	Split      *SplitFacts     // §6.9.1 cg.split.*
	Summary    *SummaryFacts   // §6.9.1 cg.summary.*
	KA         *KeeperFacts    // §6.9.3 cg.ka.*
}

// SweepFacts holds cg.sweep.* (docs/events/events.md §6.9.1). nil when the sweep is not in cg.components.
type SweepFacts struct {
	AppliedCold       int    // sweep rewrites on a cold cache
	AppliedWarm       int    // sweep rewrites on a warm cache
	ReferencedLater   int    // swept items the agent referenced later
	FalseRef          int    // swept items whose later reference was false
	FalseRefWarm      int    //
	Reapplied         int    // rewrites applied again in the same session
	WarmGate          string // the gate that decided a warm rewrite; Names.Enums["cg.sweep.warm_gate"], else "other"
	WarmRewriteTokens *int   //
}

// ExpandFacts holds cg.expand.* (docs/events/events.md §6.9.1). nil when no expand was possible.
//
// cg.expand.reverts (docs/events/events.md §6.9.1) was removed: no host implementation or review
// thread ever defined what it should count, distinct from Calls, and nothing should guess.
type ExpandFacts struct {
	Calls      int            // expand calls
	Tokens     int            // tokens they restored
	Mismatches *int           // expand calls whose returned bytes do not match the stored original; should be 0
	ByOrigin   []ExpandOrigin // cg.expand.by_origin
}

// ExpandOrigin is one cg.expand.by_origin entry (docs/events/events.md §6.9.1).
type ExpandOrigin struct {
	Origin string // the operator that made the marker; allowlisted vs Names.Operators, else "other"
	Calls  int
	Tokens int
	First  bool // a first expand of that marker
}

// DeferFacts holds cg.defer.* (docs/events/events.md §6.9.1). nil when deferral is not in cg.components.
type DeferFacts struct {
	ListTokens           int    // tokens of the list of deferred tools
	Loads                int    //
	WrongGuesses         int    //
	Searches             int    //
	DroppedSearches      int    //
	DirectCalls          int    //
	Retries400           int    //
	ClientSearchDisabled string // why the client's own tool search is off; Names.Enums["cg.defer.client_search_disabled"]
	Probe                string // outcome of the deferral probe; Names.Enums["cg.defer.probe"]
}

// SplitFacts holds cg.split.* (docs/events/events.md §6.9.1). nil when the split is not in cg.components.
type SplitFacts struct {
	StableTokens int // tokens in the stable part of the split
	// TailHash is the cumulative hash at the end of the stable part. The module hashes it with
	// id_hash("prefix", TailHash) into cg.split.tail_hash (E1), so the host passes the raw value. "" is absent.
	TailHash string
}

// SummaryFacts holds cg.summary.* (docs/events/events.md §6.9.1). nil when the summarizer is not in
// cg.components.
//
// Refresh (paid | not_worth_it | other) moved off this type to PingHostFields.SummaryRefresh /
// KeepAliveFacts.SummaryRefresh: it is a decision the keeper makes for one keep-alive ping, not a
// fact about the request. No request event exists at decision time. See docs/events/events.md §6.9.1.
type SummaryFacts struct {
	GateBasis      string // thread | session: what the summary gate read
	GateTokens     int    // the billed input the gate compared
	ReserveWritten *int   // tokens of the summary reserve
	ReserveUsed    *int   //
	ReserveAgeS    *int   //
}

// encodeCGEngine encodes the whole cg.* group (docs/events/events.md §6.9.1, §6.9.2, §6.9.3). It returns
// nil when cg is nil: a host with no engine sends no cg.* field. The engine scalars are flat attributes;
// cg.components and cg.expand.by_origin are JSON-encoded string attributes (list-of-maps); the keeper's
// cg.ka.* come from encodeKeeper.
func (e *Emitter) encodeCGEngine(cg *CGEngineFacts) []attribute.KeyValue {
	if cg == nil {
		return nil
	}
	var attrs []attribute.KeyValue
	attrs = append(attrs,
		attribute.String("cg.mode", opsEnumOr(cg.Mode, cgModeValues)),
		attribute.Bool("cg.applied", cg.Applied),
		attribute.Bool("cg.cache_aware", cg.CacheAware),
		attribute.String("cg.preset", presetOr(cg.Preset, e.names.Presets)),
		attribute.Int("cg.tokens_before", cg.TokensBefore),
		attribute.Int("cg.tokens_after", cg.TokensAfter),
		attribute.Int("cg.frozen_tokens", cg.FrozenTokens),
		attribute.Int("cg.saved_gross", cg.SavedGross),
		attribute.Int("cg.saved_unique", cg.SavedUnique),
	)
	// cg.fallback_reason does not apply when cg.applied is true or cg.mode is observe
	// (docs/events/events.md §6.9.1).
	if !cg.Applied && cg.Mode == "enforce" {
		if v, ok := opsOptionalEnum(cg.FallbackReason, cgFallbackReasonValues); ok {
			attrs = append(attrs, attribute.String("cg.fallback_reason", v))
		}
	}
	attrs = appendBoolPtr(attrs, "cg.prefix_rewritten", cg.PrefixRewritten)
	attrs = appendIntPtr(attrs, "cg.attempted_tokens", cg.AttemptedTokens)
	attrs = appendIntPtr(attrs, "cg.restored_tokens", cg.RestoredTokens)
	attrs = appendIntPtr(attrs, "cg.compaction_point", cg.CompactionPoint)
	if v, ok := opsOptionalEnum(cg.CompactionPointSrc, cgCompactionPointSourceValues); ok {
		attrs = append(attrs, attribute.String("cg.compaction_point_source", v))
	}

	attrs = append(attrs, e.encodeComponents(cg.Components)...)
	attrs = append(attrs, e.sweepAttrs(cg.Sweep)...)
	attrs = append(attrs, e.expandAttrs(cg.Expand)...)
	attrs = append(attrs, e.deferAttrs(cg.Defer)...)
	attrs = append(attrs, e.splitAttrs(cg.Split)...)
	attrs = append(attrs, e.summaryAttrs(cg.Summary)...)
	attrs = append(attrs, e.encodeKeeper(cg.KA)...)
	return attrs
}

// presetOr resolves cg.preset against Names.Presets plus the literals "custom" and "other"
// (docs/events/events.md §6.9.1 line 695). A value in neither becomes "other".
func presetOr(v string, presets []string) string {
	if opsInList(v, presets) || opsInList(v, cgPresetLiterals) {
		return v
	}
	return "other"
}

func (e *Emitter) sweepAttrs(s *SweepFacts) []attribute.KeyValue {
	if s == nil {
		return nil
	}
	attrs := []attribute.KeyValue{
		attribute.Int("cg.sweep.applied_cold", s.AppliedCold),
		attribute.Int("cg.sweep.applied_warm", s.AppliedWarm),
		attribute.Int("cg.sweep.referenced_later", s.ReferencedLater),
		attribute.Int("cg.sweep.false_ref", s.FalseRef),
		attribute.Int("cg.sweep.false_ref_warm", s.FalseRefWarm),
		attribute.Int("cg.sweep.reapplied", s.Reapplied),
	}
	if v, ok := opsOptionalEnum(s.WarmGate, e.names.Enums["cg.sweep.warm_gate"]); ok {
		attrs = append(attrs, attribute.String("cg.sweep.warm_gate", v))
	}
	attrs = appendIntPtr(attrs, "cg.sweep.warm_rewrite_tokens", s.WarmRewriteTokens)
	return attrs
}

func (e *Emitter) expandAttrs(x *ExpandFacts) []attribute.KeyValue {
	if x == nil {
		return nil
	}
	attrs := []attribute.KeyValue{
		attribute.Int("cg.expand.calls", x.Calls),
		attribute.Int("cg.expand.tokens", x.Tokens),
	}
	attrs = appendIntPtr(attrs, "cg.expand.mismatches", x.Mismatches)
	if len(x.ByOrigin) > 0 {
		list := make([]map[string]any, 0, len(x.ByOrigin))
		for _, o := range x.ByOrigin {
			list = append(list, map[string]any{
				"origin": opsEnumOr(o.Origin, e.names.Operators),
				"calls":  o.Calls,
				"tokens": o.Tokens,
				"first":  o.First,
			})
		}
		attrs = append(attrs, opsJSONAttr("cg.expand.by_origin", list))
	}
	return attrs
}

func (e *Emitter) deferAttrs(d *DeferFacts) []attribute.KeyValue {
	if d == nil {
		return nil
	}
	attrs := []attribute.KeyValue{
		attribute.Int("cg.defer.list_tokens", d.ListTokens),
		attribute.Int("cg.defer.loads", d.Loads),
		attribute.Int("cg.defer.wrong_guesses", d.WrongGuesses),
		attribute.Int("cg.defer.searches", d.Searches),
		attribute.Int("cg.defer.dropped_searches", d.DroppedSearches),
		attribute.Int("cg.defer.direct_calls", d.DirectCalls),
		attribute.Int("cg.defer.retries_400", d.Retries400),
	}
	if v, ok := opsOptionalEnum(d.ClientSearchDisabled, e.names.Enums["cg.defer.client_search_disabled"]); ok {
		attrs = append(attrs, attribute.String("cg.defer.client_search_disabled", v))
	}
	if v, ok := opsOptionalEnum(d.Probe, e.names.Enums["cg.defer.probe"]); ok {
		attrs = append(attrs, attribute.String("cg.defer.probe", v))
	}
	return attrs
}

func (e *Emitter) splitAttrs(s *SplitFacts) []attribute.KeyValue {
	if s == nil {
		return nil
	}
	attrs := []attribute.KeyValue{attribute.Int("cg.split.stable_tokens", s.StableTokens)}
	if s.TailHash != "" {
		attrs = append(attrs, attribute.String("cg.split.tail_hash", e.hasher.idHash("prefix", s.TailHash)))
	}
	return attrs
}

func (e *Emitter) summaryAttrs(s *SummaryFacts) []attribute.KeyValue {
	if s == nil {
		return nil
	}
	attrs := []attribute.KeyValue{
		attribute.String("cg.summary.gate_basis", opsEnumOr(s.GateBasis, cgSummaryGateBasisValues)),
		attribute.Int("cg.summary.gate_tokens", s.GateTokens),
	}
	attrs = appendIntPtr(attrs, "cg.summary.reserve_written", s.ReserveWritten)
	attrs = appendIntPtr(attrs, "cg.summary.reserve_used", s.ReserveUsed)
	attrs = appendIntPtr(attrs, "cg.summary.reserve_age_s", s.ReserveAgeS)
	return attrs
}
