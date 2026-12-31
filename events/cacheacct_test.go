package events

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

func testHasher(t *testing.T) *Hasher {
	t.Helper()
	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		t.Fatalf("NewHasher: %v", err)
	}
	return h
}

// cacheEffectsItems parses the cache.effects JSON attribute into a slice of generic maps, so a test can
// assert both a value and the presence of a key.
func cacheEffectsItems(t *testing.T, kvs []attribute.KeyValue) []map[string]any {
	t.Helper()
	s := kvString(t, kvs, "cache.effects")
	var items []map[string]any
	if err := json.Unmarshal([]byte(s), &items); err != nil {
		t.Fatalf("cache.effects is not valid JSON: %v (%q)", err, s)
	}
	return items
}

func TestEncodeCacheAcctComputedFalseKeepsHostAndEntryFacts(t *testing.T) {
	// res nil: acct.computed is false, every Result-derived field is absent, but the EntryFacts and H
	// fields still apply (docs/events/events.md §6.8, the acct.computed row).
	facts := accountant.EntryFacts{
		TTL:          5 * time.Minute,
		Lifetime:     accountant.LifetimeExact,
		MinCacheable: 1024,
		SharedWarm:   &accountant.Position{Section: accountant.SectionMessages, Index: 3},
	}
	hf := CacheHostFacts{HostPhase: "cold", HostMissReason: "ttl_expired", EstimateHeld: ptrBool(true)}
	names := Names{Enums: map[string][]string{"cache.host_miss_reason": {"ttl_expired", "evicted"}}}

	kvs := encodeCacheAcct(nil, testHasher(t), nil, facts, hf, names)

	if got, ok := kvOf(kvs, "acct.computed"); !ok || got.AsBool() {
		t.Errorf("acct.computed = %v, %v, want false, true", got, ok)
	}
	if got := kvInt(t, kvs, "cache.entry_ttl_s"); got != 300 {
		t.Errorf("cache.entry_ttl_s = %d, want 300", got)
	}
	if got := kvString(t, kvs, "cache.lifetime"); got != "exact" {
		t.Errorf("cache.lifetime = %q, want exact", got)
	}
	if got := kvInt(t, kvs, "cache.min_cacheable"); got != 1024 {
		t.Errorf("cache.min_cacheable = %d, want 1024", got)
	}
	if got := kvString(t, kvs, "cache.shared_warm.section"); got != "messages" {
		t.Errorf("cache.shared_warm.section = %q, want messages", got)
	}
	if got := kvInt(t, kvs, "cache.shared_warm.index"); got != 3 {
		t.Errorf("cache.shared_warm.index = %d, want 3", got)
	}
	if got := kvString(t, kvs, "cache.host_phase"); got != "cold" {
		t.Errorf("cache.host_phase = %q, want cold", got)
	}
	if got := kvString(t, kvs, "cache.host_miss_reason"); got != "ttl_expired" {
		t.Errorf("cache.host_miss_reason = %q, want ttl_expired", got)
	}
	if got, ok := kvOf(kvs, "acct.estimate_held"); !ok || !got.AsBool() {
		t.Errorf("acct.estimate_held = %v, %v, want true, true", got, ok)
	}
	// Result-derived fields are absent.
	for _, key := range []string{"cache.phase", "cache.boundary.section", "cache.effects", "acct.recomputed", "acct.active_ops"} {
		if kvHas(kvs, key) {
			t.Errorf("Result-derived %q must be absent when acct.computed is false", key)
		}
	}
}

func TestEncodeCacheAcctHostMissReasonCoercesToOther(t *testing.T) {
	hf := CacheHostFacts{HostMissReason: "not_declared"}
	names := Names{Enums: map[string][]string{"cache.host_miss_reason": {"ttl_expired"}}}
	kvs := encodeCacheAcct(nil, testHasher(t), nil, accountant.EntryFacts{}, hf, names)
	if got := kvString(t, kvs, "cache.host_miss_reason"); got != "other" {
		t.Errorf("cache.host_miss_reason = %q, want other", got)
	}
}

func TestEncodeCacheAcctComputedTrue(t *testing.T) {
	res := &accountant.Result{
		Phase:             accountant.PhaseHot,
		Boundary:          &accountant.Position{Section: accountant.SectionTools, Index: 0},
		Recomputed:        true,
		Unpriced:          []accountant.Unpriced{{OpID: "o1", Reason: accountant.ReasonNoUsage}},
		Compaction:        &accountant.CompactionRecord{Trigger: accountant.CompactionManual},
		StorageTokens:     4096,
		ActiveOps:         2,
		OldestActiveTurns: 5,
	}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})

	if got, ok := kvOf(kvs, "acct.computed"); !ok || !got.AsBool() {
		t.Errorf("acct.computed = %v, %v, want true, true", got, ok)
	}
	if got := kvString(t, kvs, "cache.phase"); got != "hot" {
		t.Errorf("cache.phase = %q, want hot", got)
	}
	if got := kvString(t, kvs, "cache.boundary.section"); got != "tools" {
		t.Errorf("cache.boundary.section = %q, want tools", got)
	}
	if got := kvInt(t, kvs, "cache.boundary.index"); got != 0 {
		t.Errorf("cache.boundary.index = %d, want 0", got)
	}
	if got, ok := kvOf(kvs, "acct.recomputed"); !ok || !got.AsBool() {
		t.Errorf("acct.recomputed = %v, %v, want true, true", got, ok)
	}
	if got, ok := kvOf(kvs, "acct.unpriced"); !ok || len(got.AsStringSlice()) != 1 || got.AsStringSlice()[0] != accountant.ReasonNoUsage {
		t.Errorf("acct.unpriced = %v, %v, want [%q]", got, ok, accountant.ReasonNoUsage)
	}
	if got := kvString(t, kvs, "acct.compaction"); got != "manual" {
		t.Errorf("acct.compaction = %q, want manual", got)
	}
	if got := kvInt(t, kvs, "acct.storage_tokens"); got != 4096 {
		t.Errorf("acct.storage_tokens = %d, want 4096", got)
	}
	if got := kvInt(t, kvs, "acct.active_ops"); got != 2 {
		t.Errorf("acct.active_ops = %d, want 2", got)
	}
	if got := kvInt(t, kvs, "acct.oldest_op_turns"); got != 5 {
		t.Errorf("acct.oldest_op_turns = %d, want 5", got)
	}
}

// TestEncodeCacheAcctBaselineCompactionAllFields checks that a fired BaselineCompaction with an At
// position emits all four acct.baseline_compaction.* fields with the right values (R58,
// docs/events/events.md §6.8).
func TestEncodeCacheAcctBaselineCompactionAllFields(t *testing.T) {
	res := &accountant.Result{
		Phase: accountant.PhaseHot,
		BaselineCompaction: &accountant.BaselineCompaction{
			Point:     100000,
			Fired:     true,
			At:        &accountant.Position{Section: accountant.SectionMessages, Index: 7},
			NotBooked: 42,
		},
	}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})

	if got := kvInt(t, kvs, "acct.baseline_compaction.point"); got != 100000 {
		t.Errorf("acct.baseline_compaction.point = %d, want 100000", got)
	}
	if got, ok := kvOf(kvs, "acct.baseline_compaction.fired"); !ok || !got.AsBool() {
		t.Errorf("acct.baseline_compaction.fired = %v, %v, want true, true", got, ok)
	}
	if got := kvString(t, kvs, "acct.baseline_compaction.at.section"); got != "messages" {
		t.Errorf("acct.baseline_compaction.at.section = %q, want messages", got)
	}
	if got := kvInt(t, kvs, "acct.baseline_compaction.at.index"); got != 7 {
		t.Errorf("acct.baseline_compaction.at.index = %d, want 7", got)
	}
	if got := kvInt(t, kvs, "acct.baseline_compaction.not_booked"); got != 42 {
		t.Errorf("acct.baseline_compaction.not_booked = %d, want 42", got)
	}
}

// TestEncodeCacheAcctBaselineCompactionNilOmitsEverything checks that a nil BaselineCompaction (no
// point applies) omits every acct.baseline_compaction.* field, including .at.
func TestEncodeCacheAcctBaselineCompactionNilOmitsEverything(t *testing.T) {
	res := &accountant.Result{Phase: accountant.PhaseHot}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	for _, key := range []string{
		"acct.baseline_compaction.point",
		"acct.baseline_compaction.fired",
		"acct.baseline_compaction.at.section",
		"acct.baseline_compaction.at.index",
		"acct.baseline_compaction.not_booked",
	} {
		if kvHas(kvs, key) {
			t.Errorf("%q must be absent when Result.BaselineCompaction is nil", key)
		}
	}
}

// TestEncodeCacheAcctBaselineCompactionAtNilOmitsAt checks that a BaselineCompaction that has not
// compacted yet (At nil) still emits point, fired and not_booked, but omits .at.
func TestEncodeCacheAcctBaselineCompactionAtNilOmitsAt(t *testing.T) {
	res := &accountant.Result{
		Phase: accountant.PhaseHot,
		BaselineCompaction: &accountant.BaselineCompaction{
			Point: 100000,
			Fired: false,
		},
	}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	if got := kvInt(t, kvs, "acct.baseline_compaction.point"); got != 100000 {
		t.Errorf("acct.baseline_compaction.point = %d, want 100000", got)
	}
	if got, ok := kvOf(kvs, "acct.baseline_compaction.fired"); !ok || got.AsBool() {
		t.Errorf("acct.baseline_compaction.fired = %v, %v, want false, true", got, ok)
	}
	if got := kvInt(t, kvs, "acct.baseline_compaction.not_booked"); got != 0 {
		t.Errorf("acct.baseline_compaction.not_booked = %d, want 0", got)
	}
	if kvHas(kvs, "acct.baseline_compaction.at.section") || kvHas(kvs, "acct.baseline_compaction.at.index") {
		t.Errorf("acct.baseline_compaction.at.* must be absent when At is nil")
	}
}

func TestEncodeCacheAcctActiveOpsAbsentOnEndRequestMissing(t *testing.T) {
	// end_request_missing does not read the thread state, so active_ops and oldest_op_turns are absent
	// even though they are 0 (docs/events/events.md §6.8).
	res := &accountant.Result{
		Phase:    accountant.PhaseUnknown,
		Unpriced: []accountant.Unpriced{{Reason: accountant.ReasonEndRequestMissing}},
	}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	if kvHas(kvs, "acct.active_ops") || kvHas(kvs, "acct.oldest_op_turns") {
		t.Errorf("active_ops/oldest_op_turns must be absent for end_request_missing")
	}
}

func TestEncodeCacheAcctActiveOpsZeroIsReal(t *testing.T) {
	// A 0 active-op count is real when the result read the thread state: the attribute is present.
	res := &accountant.Result{Phase: accountant.PhaseHot}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	if got := kvInt(t, kvs, "acct.active_ops"); got != 0 {
		t.Errorf("acct.active_ops = %d, want 0 (present)", got)
	}
	if got := kvInt(t, kvs, "acct.oldest_op_turns"); got != 0 {
		t.Errorf("acct.oldest_op_turns = %d, want 0 (present)", got)
	}
}

// TestEncodeCacheAcctStorageTokensZeroIsReal checks E4: acct.storage_tokens is Source A, always
// computed by Compute, so 0 is a real 0 and the attribute is always present when res != nil, the same
// as acct.active_ops.
func TestEncodeCacheAcctStorageTokensZeroIsReal(t *testing.T) {
	res := &accountant.Result{Phase: accountant.PhaseHot, StorageTokens: 0}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	if got := kvInt(t, kvs, "acct.storage_tokens"); got != 0 {
		t.Errorf("acct.storage_tokens = %d, want 0 (present)", got)
	}
}

// TestEncodeCacheAcctInteractionAlwaysPresent checks that acct.interaction and
// acct.interaction_caused are always written when Compute ran, every tier included, the same
// convention as tierMap.
func TestEncodeCacheAcctInteractionAlwaysPresent(t *testing.T) {
	res := &accountant.Result{Phase: accountant.PhaseHot, Interaction: accountant.TierTokens{Input: 3}}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	var m map[string]int
	if err := unmarshalString(kvString(t, kvs, "acct.interaction"), &m); err != nil {
		t.Fatalf("unmarshal acct.interaction: %v", err)
	}
	if m["input"] != 3 {
		t.Errorf("acct.interaction.input = %v, want 3", m["input"])
	}
	if _, ok := m["cache_write_5m"]; !ok {
		t.Errorf("acct.interaction.cache_write_5m absent, want present (zero is a real value)")
	}
	// acct.interaction_caused is absent-checked by kvString itself (fatals if missing): a rescued
	// request still has a defined, all-zero, value on every tier (see the type's own doc).
	var mc map[string]int
	if err := unmarshalString(kvString(t, kvs, "acct.interaction_caused"), &mc); err != nil {
		t.Fatalf("unmarshal acct.interaction_caused: %v", err)
	}
	if mc["input"] != 0 {
		t.Errorf("acct.interaction_caused.input = %v, want 0", mc["input"])
	}
}

func TestEncodeCacheAcctEffectsAllFieldsAndTierMaps(t *testing.T) {
	h := testHasher(t)
	res := &accountant.Result{
		Phase: accountant.PhaseCold,
		CacheEffects: []accountant.CacheEffect{
			{
				ID:         "ce:1",
				Kind:       accountant.EffectBreak,
				ChangeID:   "chg-A",
				From:       &accountant.Position{Section: accountant.SectionMessages, Index: 2},
				To:         &accountant.Position{Section: accountant.SectionMessages, Index: 9},
				TTL:        "5m",
				Cause:      accountant.CauseModelChanged,
				Saved:      accountant.TierTokens{Input: 10, CacheWrite5m: 20, CacheWrite1h: 30, CacheRead: 40},
				Caused:     accountant.TierTokens{Input: 1, CacheRead: 2},
				Estimated:  true,
				InBaseline: true,
			},
		},
	}
	kvs := encodeCacheAcct(nil, h, res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	items := cacheEffectsItems(t, kvs)
	if len(items) != 1 {
		t.Fatalf("cache.effects has %d items, want 1", len(items))
	}
	e := items[0]

	if e["kind"] != "break" {
		t.Errorf("kind = %v, want break", e["kind"])
	}
	if e["cause"] != "model_changed" {
		t.Errorf("cause = %v, want model_changed", e["cause"])
	}
	if e["ttl"] != "5m" {
		t.Errorf("ttl = %v, want 5m", e["ttl"])
	}
	if e["in_baseline"] != true {
		t.Errorf("in_baseline = %v, want true", e["in_baseline"])
	}
	if e["estimated"] != true {
		t.Errorf("estimated = %v, want true", e["estimated"])
	}
	if e["change"] != h.idHash("change", "chg-A") {
		t.Errorf("change = %v, want hash of chg-A", e["change"])
	}
	from, _ := e["from"].(map[string]any)
	if from["section"] != "messages" || from["index"].(float64) != 2 {
		t.Errorf("from = %v, want {messages, 2}", e["from"])
	}
	to, _ := e["to"].(map[string]any)
	if to["index"].(float64) != 9 {
		t.Errorf("to.index = %v, want 9", to["index"])
	}
	saved, _ := e["saved"].(map[string]any)
	for key, want := range map[string]float64{"input": 10, "cache_write_5m": 20, "cache_write_1h": 30, "cache_read": 40} {
		if saved[key].(float64) != want {
			t.Errorf("saved.%s = %v, want %v", key, saved[key], want)
		}
	}
	caused, _ := e["caused"].(map[string]any)
	// A 0 tier is present in the tier map (the library computes all four, so 0 is real).
	if _, ok := caused["cache_write_5m"]; !ok {
		t.Errorf("caused.cache_write_5m must be present even at 0")
	}
}

func TestEncodeCacheAcctEffectOmitsAbsentOptionalFields(t *testing.T) {
	// A break that nobody caused (no ChangeID, no from/to/ttl/cause) omits those keys but keeps the
	// always-present bools and tier maps.
	res := &accountant.Result{
		Phase:        accountant.PhaseCold,
		CacheEffects: []accountant.CacheEffect{{ID: "ce:1", Kind: accountant.EffectBreak}},
	}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	e := cacheEffectsItems(t, kvs)[0]
	for _, key := range []string{"change", "cause", "ttl", "from", "to"} {
		if _, ok := e[key]; ok {
			t.Errorf("optional %q must be omitted when absent", key)
		}
	}
	for _, key := range []string{"kind", "in_baseline", "estimated", "saved", "caused"} {
		if _, ok := e[key]; !ok {
			t.Errorf("%q must always be present", key)
		}
	}
}

func TestEncodeCacheAcctNoEffectsOmitsAttribute(t *testing.T) {
	res := &accountant.Result{Phase: accountant.PhaseHot}
	kvs := encodeCacheAcct(nil, testHasher(t), res, accountant.EntryFacts{}, CacheHostFacts{}, Names{})
	if kvHas(kvs, "cache.effects") {
		t.Errorf("cache.effects must be absent when there are no effects")
	}
}
