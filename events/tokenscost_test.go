package events

import (
	"testing"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// kvOf returns the value of key in kvs, and whether kvs has it. These kv* helpers read the
// []attribute.KeyValue that the §6.7/§6.8/§6.8.1 encoders return.
func kvOf(kvs []attribute.KeyValue, key string) (attribute.Value, bool) {
	for _, kv := range kvs {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func kvHas(kvs []attribute.KeyValue, key string) bool {
	_, ok := kvOf(kvs, key)
	return ok
}

func kvInt(t *testing.T, kvs []attribute.KeyValue, key string) int64 {
	t.Helper()
	v, ok := kvOf(kvs, key)
	if !ok {
		t.Fatalf("attribute %q: not present", key)
	}
	return v.AsInt64()
}

func kvString(t *testing.T, kvs []attribute.KeyValue, key string) string {
	t.Helper()
	v, ok := kvOf(kvs, key)
	if !ok {
		t.Fatalf("attribute %q: not present", key)
	}
	return v.AsString()
}

func ptrInt(n int) *int           { return &n }
func ptrFloat(f float64) *float64 { return &f }
func ptrBool(b bool) *bool        { return &b }

func TestEncodeTokensCostUsageAbsentEmitsNoTokens(t *testing.T) {
	// A request with no usage (an upstream error, a denied request) produces no tokens.* at all, not
	// even tokens.output, even if the host set Output (docs/events/events.md §6.7).
	kvs := encodeTokensCost(nil, accountant.Usage{Input: 50}, false, CostFacts{Output: ptrInt(42)}, true)
	for _, key := range []string{
		"tokens.input", "tokens.cache_read", "tokens.cache_write_5m", "tokens.cache_write_1h",
		"tokens.output", "tokens.reasoning",
	} {
		if kvHas(kvs, key) {
			t.Errorf("usage absent: %q must not be present", key)
		}
	}
}

func TestEncodeTokensCostUsagePresentSplitsTiers(t *testing.T) {
	// Input 50, CacheRead 8000, CacheWrite 1200 of which 1000 at 1h gives cache_write_5m 200 and
	// cache_write_1h 1000 (docs/events/events.md §6.7, the Anthropic example of accountant.go).
	u := accountant.Usage{Input: 50, CacheRead: 8000, CacheWrite: 1200, CacheWrite1h: 1000}
	kvs := encodeTokensCost(nil, u, true, CostFacts{Output: ptrInt(300), Reasoning: ptrInt(120)}, false)

	if got := kvInt(t, kvs, "tokens.input"); got != 50 {
		t.Errorf("tokens.input = %d, want 50", got)
	}
	if got := kvInt(t, kvs, "tokens.cache_read"); got != 8000 {
		t.Errorf("tokens.cache_read = %d, want 8000", got)
	}
	if got := kvInt(t, kvs, "tokens.cache_write_5m"); got != 200 {
		t.Errorf("tokens.cache_write_5m = %d, want 200", got)
	}
	if got := kvInt(t, kvs, "tokens.cache_write_1h"); got != 1000 {
		t.Errorf("tokens.cache_write_1h = %d, want 1000", got)
	}
	if got := kvInt(t, kvs, "tokens.output"); got != 300 {
		t.Errorf("tokens.output = %d, want 300", got)
	}
	if got := kvInt(t, kvs, "tokens.reasoning"); got != 120 {
		t.Errorf("tokens.reasoning = %d, want 120", got)
	}
}

func TestEncodeTokensCostZeroIsReal(t *testing.T) {
	// A 0 usage is a real 0: every tokens.* A field is present even at 0 (docs/events/events.md §6.7).
	kvs := encodeTokensCost(nil, accountant.Usage{}, true, CostFacts{}, false)
	for _, key := range []string{"tokens.input", "tokens.cache_read", "tokens.cache_write_5m", "tokens.cache_write_1h"} {
		if got := kvInt(t, kvs, key); got != 0 {
			t.Errorf("%q = %d, want 0", key, got)
		}
	}
	// Output and reasoning are host figures; absent when the host gave none.
	if kvHas(kvs, "tokens.output") || kvHas(kvs, "tokens.reasoning") {
		t.Errorf("tokens.output/reasoning must be absent when the host gave none")
	}
}

func TestEncodeTokensCostAmountGatedOnBillingMode(t *testing.T) {
	c := CostFacts{Amount: ptrFloat(0.0123), Currency: "usd"}

	withAPI := encodeTokensCost(nil, accountant.Usage{}, false, c, true)
	if got, ok := kvOf(withAPI, "cost.amount"); !ok || got.AsFloat64() != 0.0123 {
		t.Errorf("cost.amount with billing api = %v, %v, want 0.0123, true", got, ok)
	}

	noAPI := encodeTokensCost(nil, accountant.Usage{}, false, c, false)
	if kvHas(noAPI, "cost.amount") {
		t.Errorf("cost.amount must be absent when billing mode is not api")
	}
	// cost.currency is not gated on billing mode.
	if got := kvString(t, noAPI, "cost.currency"); got != "usd" {
		t.Errorf("cost.currency = %q, want usd", got)
	}
}

func TestEncodeTokensCostEnumsCoerceToOther(t *testing.T) {
	c := CostFacts{
		Estimated:  ptrBool(true),
		Source:     "not_a_source",
		Provenance: "configured",
		Currency:   "credits",
		Refused:    "cost_implausible",
	}
	kvs := encodeTokensCost(nil, accountant.Usage{}, false, c, false)

	if got, ok := kvOf(kvs, "cost.estimated"); !ok || !got.AsBool() {
		t.Errorf("cost.estimated = %v, %v, want true, true", got, ok)
	}
	if got := kvString(t, kvs, "cost.source"); got != "other" {
		t.Errorf("cost.source = %q, want other (coerced)", got)
	}
	if got := kvString(t, kvs, "cost.provenance"); got != "configured" {
		t.Errorf("cost.provenance = %q, want configured", got)
	}
	if got := kvString(t, kvs, "cost.currency"); got != "credits" {
		t.Errorf("cost.currency = %q, want credits", got)
	}
	if got := kvString(t, kvs, "cost.refused"); got != "cost_implausible" {
		t.Errorf("cost.refused = %q, want cost_implausible", got)
	}
}
