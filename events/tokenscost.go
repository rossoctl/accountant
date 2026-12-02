package events

import (
	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// CostFacts holds the host-computed (H) fields of §6.7 (docs/events/events.md): the money figures
// cost.* and the two token counts the provider does not split apart in Usage, tokens.output and
// tokens.reasoning. A host fills only what it has; a nil pointer or an empty string means "not given"
// (E4: absent is unknown), so the module sends no attribute for it.
type CostFacts struct {
	// Output is tokens.output: output tokens, including reasoning. nil when not given.
	Output *int
	// Reasoning is tokens.reasoning: the reasoning part of output, when the provider says. nil when not given.
	Reasoning *int

	// Amount is cost.amount, in the unit Currency. It is sent only when BillingModeAPI is true (the host
	// has a Pricer and route.billing_mode is api). nil when the host computed no figure.
	Amount *float64
	// Estimated is cost.estimated: the Pricer said the figure is estimated. nil when not given.
	Estimated *bool
	// Source is cost.source: "gateway" | "modelled", else "other". Empty when not given.
	Source string
	// Provenance is cost.provenance: "authoritative" | "configured" | "discovered" | "bundled", else
	// "other". Empty when not given.
	Provenance string
	// Currency is cost.currency: "usd" | "credits" | "other". Empty when the record has no money field.
	Currency string
	// Refused is cost.refused: "cost_implausible" | "usage_implausible" | "incomplete" | "other". Empty
	// when the host refused no cost figure.
	Refused string
}

// encodeTokensCost appends the §6.7 tokens.* and cost.* attributes to dst and returns the result
// (docs/events/events.md §6.7).
//
// tokens.input, tokens.cache_read, tokens.cache_write_5m and tokens.cache_write_1h come straight from
// Usage (A). The whole tokens.* group is absent when the response carried no usage (an upstream error,
// a denied request): if usagePresent is false, encodeTokensCost emits no tokens.* attribute at all, not
// even tokens.output. A 0 is a real 0, so every tokens.* attribute is emitted (not omitted) when
// usagePresent is true.
//
// cost.amount is emitted only when billingModeAPI is true and c.Amount is set. billingModeAPI is a plain
// bool because route.billing_mode belongs to a different field group; the caller reads the condition from
// route.* and passes the result.
func encodeTokensCost(dst []attribute.KeyValue, u accountant.Usage, usagePresent bool, c CostFacts, billingModeAPI bool) []attribute.KeyValue {
	if usagePresent {
		dst = append(dst,
			attribute.Int("tokens.input", u.Input),
			attribute.Int("tokens.cache_read", u.CacheRead),
			attribute.Int("tokens.cache_write_5m", u.CacheWrite-u.CacheWrite1h),
			attribute.Int("tokens.cache_write_1h", u.CacheWrite1h),
		)
		if c.Output != nil {
			dst = append(dst, attribute.Int("tokens.output", *c.Output))
		}
		if c.Reasoning != nil {
			dst = append(dst, attribute.Int("tokens.reasoning", *c.Reasoning))
		}
	}

	if billingModeAPI && c.Amount != nil {
		dst = append(dst, attribute.Float64("cost.amount", *c.Amount))
	}
	if c.Estimated != nil {
		dst = append(dst, attribute.Bool("cost.estimated", *c.Estimated))
	}
	if c.Source != "" {
		dst = append(dst, attribute.String("cost.source", enumOrOther(c.Source, "gateway", "modelled")))
	}
	if c.Provenance != "" {
		dst = append(dst, attribute.String("cost.provenance",
			enumOrOther(c.Provenance, "authoritative", "configured", "discovered", "bundled")))
	}
	if c.Currency != "" {
		dst = append(dst, attribute.String("cost.currency", enumOrOther(c.Currency, "usd", "credits", "other")))
	}
	if c.Refused != "" {
		dst = append(dst, attribute.String("cost.refused",
			enumOrOther(c.Refused, "cost_implausible", "usage_implausible", "incomplete", "other")))
	}
	return dst
}
