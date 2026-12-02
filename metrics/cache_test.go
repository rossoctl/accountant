package metrics

import (
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

// tierRates prices each tier at a distinct rate, so a write-vs-read premium is non-zero and a test can
// hand-compute it. It is a plain Pricer (no PriceAt), so the sized path is not taken.
type tierRates struct{}

func (tierRates) Price(_ string, _ time.Time, t Tier) (float64, bool) {
	switch t {
	case TierCacheRead:
		return 1e-6, false
	case TierCacheWrite5m:
		return 5e-6, false
	case TierCacheWrite1h:
		return 9e-6, false
	}
	return 2e-6, false // input, output
}

// A miss books one count and the write-vs-read premium, hand-computed for a known prefix and rate.
func TestObserveMissCountsAndPricesThePremium(t *testing.T) {
	s, r := newSinkWith(t, tierRates{})
	// A 5-minute write of 1000 tokens: premium = 1000 x (write5m - read) = 1000 x (5e-6 - 1e-6) = 0.004.
	s.ObserveMiss("cold_start", accountant.BillingAPI, accountant.MissInput{Model: "m", Prefix: 1000})
	got := collect(t, r)
	if n := sumI(got["llm.cache.misses"]); n != 1 {
		t.Errorf("misses = %d, want 1", n)
	}
	if v := sumF(got["llm.cache.miss_cost_usd"]); !near(v, 0.004) {
		t.Errorf("miss_cost_usd = %v, want 0.004", v)
	}
}

// The library's MissCost gives the same dollars as the hand-written premium a host computes today for
// a mixed (head-TTL) entry (docs/metrics/metrics.md, the cache metrics): w5 x max(write5m-read,0) + w1h x
// max(write1h-read,0), with w1h = CacheWrite1h and w5 = CacheWrite - CacheWrite1h. A host maps that
// onto MissInput as Prefix = CacheWrite, HeadTokens = CacheWrite1h, HeadAlive = false (both head and
// tail are rewritten). This proves the shared hook reproduces that semantics without copying host code.
func TestObserveMissMatchesTheHandWrittenPremium(t *testing.T) {
	const cacheWrite, cacheWrite1h = 1000, 400
	read, w5, w1h := 1e-6, 5e-6, 9e-6
	wantHandWritten := float64(cacheWrite-cacheWrite1h)*(w5-read) + float64(cacheWrite1h)*(w1h-read) // 0.0056

	s, r := newSinkWith(t, tierRates{})
	s.ObserveMiss("ttl_expiry", accountant.BillingAPI, accountant.MissInput{
		Model: "m", Prefix: cacheWrite, HeadTokens: cacheWrite1h, HeadAlive: false,
	})
	if v := sumF(collect(t, r)["llm.cache.miss_cost_usd"]); !near(v, wantHandWritten) {
		t.Fatalf("miss_cost_usd = %v, want %v (the host's hand-written premium)", v, wantHandWritten)
	}
}

// The cause and model labels are attached to both the count and the cost.
func TestObserveMissLabelsCauseAndModel(t *testing.T) {
	s, r := newSinkWith(t, tierRates{})
	s.ObserveMiss("model_changed", accountant.BillingAPI, accountant.MissInput{Model: "haiku", Prefix: 500})
	got := collect(t, r)
	for _, name := range []string{"llm.cache.misses", "llm.cache.miss_cost_usd"} {
		ps := got[name]
		if len(ps) != 1 {
			t.Fatalf("%s points = %d, want 1", name, len(ps))
		}
		if ps[0].attrs["cause"] != "model_changed" || ps[0].attrs["model"] != "haiku" {
			t.Errorf("%s labels = %v, want cause=model_changed model=haiku", name, ps[0].attrs)
		}
	}
}

// A non-api billing mode books the count but no money, the same gate Observe applies (design §7.1).
func TestObserveMissNonAPIBooksCountNoMoney(t *testing.T) {
	for _, mode := range []accountant.BillingMode{accountant.BillingSubscription, accountant.BillingUnknown, ""} {
		s, r := newSinkWith(t, tierRates{})
		s.ObserveMiss("other", mode, accountant.MissInput{Model: "m", Prefix: 1000})
		got := collect(t, r)
		if n := sumI(got["llm.cache.misses"]); n != 1 {
			t.Errorf("%q: misses = %d, want 1 (count always books)", mode, n)
		}
		if len(got["llm.cache.miss_cost_usd"]) != 0 {
			t.Errorf("%q: miss_cost_usd booked money for a non-api mode: %v", mode, got["llm.cache.miss_cost_usd"])
		}
	}
}

// tierRatesEstimated is tierRates with every rate marked estimated (a fallback), so a non-zero
// premium exercises ObserveMiss's estimated gate.
type tierRatesEstimated struct{}

func (tierRatesEstimated) Price(model string, at time.Time, t Tier) (float64, bool) {
	usd, _ := tierRates{}.Price(model, at, t)
	return usd, true
}

// A non-zero premium priced from a fallback rate (estimated true) books the count but no money: the
// cache.* family has no estimated-cost counter to flag a guessed dollar with (docs/metrics/metrics.md).
func TestObserveMissEstimatedPremiumBooksCountNoMoney(t *testing.T) {
	s, r := newSinkWith(t, tierRatesEstimated{})
	s.ObserveMiss("cold_start", accountant.BillingAPI, accountant.MissInput{Model: "m", Prefix: 1000})
	got := collect(t, r)
	if n := sumI(got["llm.cache.misses"]); n != 1 {
		t.Errorf("misses = %d, want 1 (count always books)", n)
	}
	if len(got["llm.cache.miss_cost_usd"]) != 0 {
		t.Errorf("an estimated premium booked money: %v", got["llm.cache.miss_cost_usd"])
	}
}

// A zero premium (write rate not above read) books the count and no money point.
func TestObserveMissZeroPremiumBooksNoMoney(t *testing.T) {
	s, r := newSinkWith(t, flat{}) // flat: every prompt tier is 1e-3, so write - read = 0
	s.ObserveMiss("cold_start", accountant.BillingAPI, accountant.MissInput{Model: "m", Prefix: 1000})
	got := collect(t, r)
	if n := sumI(got["llm.cache.misses"]); n != 1 {
		t.Errorf("misses = %d, want 1", n)
	}
	if len(got["llm.cache.miss_cost_usd"]) != 0 {
		t.Errorf("a zero premium booked money: %v", got["llm.cache.miss_cost_usd"])
	}
}

// CountTTLDowngrade adds one per call, labeled by model.
func TestCountTTLDowngradeIncrements(t *testing.T) {
	s, r := newSinkWith(t, tierRates{})
	s.CountTTLDowngrade("m")
	s.CountTTLDowngrade("m")
	s.CountTTLDowngrade("haiku")
	byModel := map[string]int64{}
	for _, p := range collect(t, r)["llm.cache.ttl_downgrades"] {
		byModel[p.attrs["model"]] += p.i
	}
	if byModel["m"] != 2 || byModel["haiku"] != 1 {
		t.Errorf("ttl_downgrades by model = %v, want m=2 haiku=1", byModel)
	}
}

// A sink that only calls Observe never emits a cache.* series: the hooks are additive and opt-in.
func TestCacheInstrumentsAreSilentWithoutTheHooks(t *testing.T) {
	s, r := newSink(t)
	s.Observe(obs("m", accountant.PricedOp{Kind: accountant.KindRewrite, Operator: "cg.mask",
		Saved: accountant.TierTokens{Input: 100}}))
	got := collect(t, r)
	for _, name := range []string{"llm.cache.misses", "llm.cache.miss_cost_usd", "llm.cache.ttl_downgrades"} {
		if len(got[name]) != 0 {
			t.Errorf("%s emitted a series with no hook call: %v", name, got[name])
		}
	}
}
