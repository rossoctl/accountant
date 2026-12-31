package events

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// nameOrOther returns v when v is in the host's allowlist, else "other" (E1). It is for a name or an
// enum whose list the host declares in Names, for example an operator or cache.host_miss_reason.
func nameOrOther(v string, allowed []string) string {
	if slices.Contains(allowed, v) {
		return v
	}
	return "other"
}

// CacheHostFacts holds the host-computed (H) fields of §6.8 (docs/events/events.md): the host's own cold
// decision, its cache-miss label, and whether it held a price estimate. A host fills only what it has; an
// empty string or a nil pointer means "not given" (E4).
type CacheHostFacts struct {
	// HostPhase is cache.host_phase: the host's own cold decision, "hot" | "cold" | "unknown", else
	// "other". Empty when not given.
	HostPhase string
	// HostMissReason is cache.host_miss_reason: the host's label for a cache miss, from
	// Names.Enums["cache.host_miss_reason"], else "other". Empty when not given.
	HostMissReason string
	// EstimateHeld is acct.estimate_held: the host held a price estimate instead of the measured figure.
	// nil when not given.
	EstimateHeld *bool
}

// tierMapJSON is a tier map, the four TierTokens fields, as it appears inside a JSON-encoded list
// attribute (docs/events/events.md §6.8: "A tier map is {input, cache_write_5m, cache_write_1h,
// cache_read}"). The library computes all four tiers (A), so a 0 is a real value and every tier is
// always written. A sibling group that encodes a tier map inside a JSON attribute (acct.ops[].saved,
// acct.interaction, ...) uses these same four keys.
type tierMapJSON struct {
	Input        int `json:"input"`
	CacheWrite5m int `json:"cache_write_5m"`
	CacheWrite1h int `json:"cache_write_1h"`
	CacheRead    int `json:"cache_read"`
}

func tierMap(t accountant.TierTokens) tierMapJSON {
	return tierMapJSON{Input: t.Input, CacheWrite5m: t.CacheWrite5m, CacheWrite1h: t.CacheWrite1h, CacheRead: t.CacheRead}
}

// callUsageTierMapJSON is a tier map plus output, as it appears inside a JSON-encoded call/ping tokens
// attribute (docs/events/events.md §6.9 call.tokens, §6.10 cg.ping.tokens). Like tierMapJSON, the
// library always computes every member (Source A), so every member is always written.
type callUsageTierMapJSON struct {
	Input        int `json:"input"`
	CacheWrite5m int `json:"cache_write_5m"`
	CacheWrite1h int `json:"cache_write_1h"`
	CacheRead    int `json:"cache_read"`
	Output       int `json:"output"`
}

// callUsageTierMap builds a callUsageTierMapJSON from a CallUsage. The 5-minute write is CacheWrite
// minus its 1-hour part, the same split the accountant books.
func callUsageTierMap(u accountant.CallUsage) callUsageTierMapJSON {
	return callUsageTierMapJSON{
		Input:        u.Input,
		CacheWrite5m: u.CacheWrite - u.CacheWrite1h,
		CacheWrite1h: u.CacheWrite1h,
		CacheRead:    u.CacheRead,
		Output:       u.Output,
	}
}

// positionJSON is a {section, index} position inside a JSON-encoded list attribute.
type positionJSON struct {
	Section string `json:"section"`
	Index   int    `json:"index"`
}

func positionJSONOf(p *accountant.Position) *positionJSON {
	if p == nil {
		return nil
	}
	return &positionJSON{Section: enumOrOther(string(p.Section), sectionValues...), Index: p.Index}
}

// sectionValues is the closed list for a §6 section enum: tools | system | messages.
var sectionValues = []string{
	string(accountant.SectionTools),
	string(accountant.SectionSystem),
	string(accountant.SectionMessages),
}

// cacheEffectJSON is one item of the cache.effects list (docs/events/events.md §6.8, §6.9). Absent
// optional fields are omitted (omitempty); in_baseline and estimated are always present bools. saved and
// caused are always-present tier maps.
type cacheEffectJSON struct {
	Kind       string        `json:"kind"`
	Cause      string        `json:"cause,omitempty"`
	TTL        string        `json:"ttl,omitempty"`
	InBaseline bool          `json:"in_baseline"`
	Estimated  bool          `json:"estimated"`
	From       *positionJSON `json:"from,omitempty"`
	To         *positionJSON `json:"to,omitempty"`
	Saved      tierMapJSON   `json:"saved"`
	Caused     tierMapJSON   `json:"caused"`
	Change     string        `json:"change,omitempty"`
}

// cacheEffectsJSON builds the cache.effects list value: a JSON array of one object per CacheEffect
// (docs/events/events.md §6.8). change is id_hash("change", CacheEffect.ChangeID) (§6.9); it is omitted
// on an effect with no ChangeID (a break nobody caused, R31).
func cacheEffectsJSON(h *Hasher, effects []accountant.CacheEffect) (string, error) {
	items := make([]cacheEffectJSON, 0, len(effects))
	for _, e := range effects {
		item := cacheEffectJSON{
			Kind:       string(e.Kind),
			Cause:      string(e.Cause),
			TTL:        e.TTL,
			InBaseline: e.InBaseline,
			Estimated:  e.Estimated,
			From:       positionJSONOf(e.From),
			To:         positionJSONOf(e.To),
			Saved:      tierMap(e.Saved),
			Caused:     tierMap(e.Caused),
		}
		if e.ChangeID != "" {
			item.Change = h.idHash("change", e.ChangeID)
		}
		items = append(items, item)
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// encodeCacheAcct appends the §6.8 cache.* and acct.* attributes to dst and returns the result
// (docs/events/events.md §6.8). acct.failed_checks (§6.8.1) is encoded by encodeFailedChecks, and
// acct.ops (§6.9), acct.interaction and acct.interaction_caused are the operations group's, so this
// function does not touch them.
//
// res is nil when the host did not call Compute. acct.computed is then false, and every Result-derived
// field is left out. The EntryFacts fields (cache.entry_ttl_s, cache.lifetime, cache.min_cacheable,
// cache.shared_warm) and the H fields (cache.host_phase, cache.host_miss_reason, acct.estimate_held)
// still apply when the host has them, so they are emitted regardless of res.
func encodeCacheAcct(dst []attribute.KeyValue, h *Hasher, res *accountant.Result, facts accountant.EntryFacts, hf CacheHostFacts, names Names) []attribute.KeyValue {
	dst = append(dst, attribute.Bool("acct.computed", res != nil))

	// EntryFacts (A) -- apply whether or not Compute ran.
	if facts.TTL > 0 {
		dst = append(dst, attribute.Int("cache.entry_ttl_s", int(facts.TTL/time.Second)))
	}
	if facts.Lifetime != "" {
		dst = append(dst, attribute.String("cache.lifetime",
			enumOrOther(string(facts.Lifetime), string(accountant.LifetimeExact), string(accountant.LifetimeMinimum), string(accountant.LifetimeUnknown))))
	}
	if facts.MinCacheable > 0 {
		dst = append(dst, attribute.Int("cache.min_cacheable", facts.MinCacheable))
	}
	if facts.SharedWarm != nil {
		dst = append(dst,
			attribute.String("cache.shared_warm.section", enumOrOther(string(facts.SharedWarm.Section), sectionValues...)),
			attribute.Int("cache.shared_warm.index", facts.SharedWarm.Index),
		)
	}

	// Host facts (H) -- apply whether or not Compute ran.
	if hf.HostPhase != "" {
		dst = append(dst, attribute.String("cache.host_phase", enumOrOther(hf.HostPhase, "hot", "cold", "unknown")))
	}
	if hf.HostMissReason != "" {
		dst = append(dst, attribute.String("cache.host_miss_reason", nameOrOther(hf.HostMissReason, names.Enums["cache.host_miss_reason"])))
	}
	if hf.EstimateHeld != nil {
		dst = append(dst, attribute.Bool("acct.estimate_held", *hf.EstimateHeld))
	}

	if res == nil {
		return dst
	}

	// Result-derived fields (A) -- only when Compute ran.
	dst = append(dst, attribute.String("cache.phase",
		enumOrOther(string(res.Phase), string(accountant.PhaseHot), string(accountant.PhaseCold), string(accountant.PhaseUnknown))))
	if res.Boundary != nil {
		dst = append(dst,
			attribute.String("cache.boundary.section", enumOrOther(string(res.Boundary.Section), sectionValues...)),
			attribute.Int("cache.boundary.index", res.Boundary.Index),
		)
	}
	if len(res.CacheEffects) > 0 {
		if s, err := cacheEffectsJSON(h, res.CacheEffects); err == nil {
			dst = append(dst, attribute.String("cache.effects", s))
		}
	}
	// acct.interaction and acct.interaction_caused (docs/events/events.md §6.8): added here during
	// integration, since neither parallel spec-group branch claimed them. The library always computes
	// a full TierTokens for Interaction/InteractionCaused (a rescued request still has a defined,
	// possibly all-zero, value on every tier), so both are always written when Compute ran, with the
	// same "always write every tier" convention as tierMap.
	if b, err := json.Marshal(tierMap(res.Interaction)); err == nil {
		dst = append(dst, attribute.String("acct.interaction", string(b)))
	}
	if b, err := json.Marshal(tierMap(res.InteractionCaused)); err == nil {
		dst = append(dst, attribute.String("acct.interaction_caused", string(b)))
	}
	dst = append(dst, attribute.Bool("acct.recomputed", res.Recomputed))
	if reasons := unpricedReasons(res.Unpriced); len(reasons) > 0 {
		dst = append(dst, attribute.StringSlice("acct.unpriced", reasons))
	}
	if res.Compaction != nil {
		dst = append(dst, attribute.String("acct.compaction",
			enumOrOther(string(res.Compaction.Trigger), string(accountant.CompactionManual), string(accountant.CompactionAuto), string(accountant.CompactionUnknown))))
	}
	// acct.baseline_compaction.* is Result.BaselineCompaction (R58), flat fields next to cache.boundary,
	// which uses the same {section, index} shape for At. All four are absent when BaselineCompaction is
	// nil (no point applies), and .at is absent on top of that when At itself is nil (not compacted yet).
	if bc := res.BaselineCompaction; bc != nil {
		dst = append(dst,
			attribute.Int("acct.baseline_compaction.point", bc.Point),
			attribute.Bool("acct.baseline_compaction.fired", bc.Fired),
			attribute.Int("acct.baseline_compaction.not_booked", bc.NotBooked),
		)
		if bc.At != nil {
			dst = append(dst,
				attribute.String("acct.baseline_compaction.at.section", enumOrOther(string(bc.At.Section), sectionValues...)),
				attribute.Int("acct.baseline_compaction.at.index", bc.At.Index),
			)
		}
	}
	// acct.storage_tokens is Source A, always computed by Compute, so 0 is a real 0 (E4), the same as
	// acct.active_ops below.
	dst = append(dst, attribute.Int("acct.storage_tokens", res.StorageTokens))
	// acct.active_ops and acct.oldest_op_turns count the thread state (0 is a real value). They are left
	// absent for a result that does not read the thread state: end_request_missing (and a standalone
	// result, which the host does not send as a request). The end_request_missing case is the one the
	// module can see here.
	if readsThreadState(res.Unpriced) {
		dst = append(dst,
			attribute.Int("acct.active_ops", res.ActiveOps),
			attribute.Int("acct.oldest_op_turns", res.OldestActiveTurns),
		)
	}
	return dst
}

// unpricedReasons is the Reason of each Unpriced, in order, for acct.unpriced.
func unpricedReasons(u []accountant.Unpriced) []string {
	if len(u) == 0 {
		return nil
	}
	out := make([]string, 0, len(u))
	for _, x := range u {
		out = append(out, x.Reason)
	}
	return out
}

// readsThreadState reports whether the result read the thread state, so acct.active_ops and
// acct.oldest_op_turns have a meaning. A result with end_request_missing did not (§6.8).
func readsThreadState(u []accountant.Unpriced) bool {
	for _, x := range u {
		if x.Reason == accountant.ReasonEndRequestMissing {
			return false
		}
	}
	return true
}
