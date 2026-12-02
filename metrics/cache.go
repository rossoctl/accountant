package metrics

import (
	"context"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// ObserveMiss books one cache miss: a request that read nothing from the cache (the cache.*
// family in docs/metrics/metrics.md, booked outside Observe's own §5.2 savings set). It adds 1 to
// llm.cache.misses, labeled by cause and the model
// in in.Model. When mode is [accountant.BillingAPI] it also prices the write-vs-read premium of the
// rewritten prefix and adds it to llm.cache.miss_cost_usd with the same labels.
//
// cause is an opaque key the host supplies. The host owns the detection of WHY a request missed; the
// library never reads host state and names no cause of its own. Two hosts that label one miss the same
// way must agree on the cause strings themselves. Keep the set small: cause is a label, and §5.7
// budgets the series of one machine.
//
// The premium is [accountant.MissCost](in, pricer): the rewritten prefix at the write rate minus the
// read rate, never negative, priced with the host's own Pricer (and SizedPricer when it has one), so a
// host never prices a miss itself (R47). in carries the prefix facts: Prefix is the rewritten prefix;
// its tier is OneHour, or the HeadTokens/HeadAlive split for a mixed (head-TTL) entry; PromptTokens and
// Endpoint pick the rate. Those facts depend on the host's own cache state (whether a 1h head still
// lives), so the host builds in and the library only prices it.
//
// Money follows mode, the same gate Observe applies (design §7.1): the count always books, but a
// non-api mode books no money, because that dollar may be a subscription user's. A premium of 0 adds no
// money point. The cache.* family has no estimated-cost counter (unlike llm.savings.estimated), so a
// premium MissCost marks estimated (a fallback rate, no exact price for the model) books no money
// either, rather than adding an unmarked guessed dollar to a counter nothing flags as a guess. This
// hook is additive and safe to call alongside Observe; the two book different instruments.
func (s *Sink) ObserveMiss(cause string, mode accountant.BillingMode, in accountant.MissInput) {
	ctx := context.Background()
	labels := metric.WithAttributes(
		attribute.String("cause", cause),
		attribute.String("model", in.Model),
	)
	s.cacheMisses.Add(ctx, 1, labels)
	if mode != accountant.BillingAPI {
		return
	}
	usd, estimated := accountant.MissCost(in, pricerAt{p: s.pricer, s: s.sized})
	if usd > 0 && !estimated {
		s.cacheMissCostUSD.Add(ctx, usd, labels)
	}
}

// CountTTLDowngrade books one TTL downgrade: a request that asked for the 1-hour cache tier and was
// billed at 5 minutes. It adds 1 to llm.cache.ttl_downgrades, labeled by model.
//
// The host owns the detection. Whether a request was downgraded depends on the host's own cache state
// (its record.TierStore and billed-lifetime rule, accountant/host/doc.go), which stays host-side. The
// library only counts the fact the host reports. This hook is additive: a host that never calls it
// leaves llm.cache.ttl_downgrades at zero.
func (s *Sink) CountTTLDowngrade(model string) {
	s.cacheTTLDowngrades.Add(context.Background(), 1, metric.WithAttributes(attribute.String("model", model)))
}
