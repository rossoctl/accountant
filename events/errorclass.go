package events

import "go.opentelemetry.io/otel/attribute"

// errorProviderTypes is the allowlist of the provider's error type (resp.error.provider_type and
// call.error.provider_type, docs/events/events.md §6.6.2). It is the error.type values that the provider
// APIs document. A value outside the list becomes "other" (E1).
var errorProviderTypes = []string{
	"invalid_request_error", "authentication_error", "permission_error", "not_found_error",
	"request_too_large", "rate_limit_error", "api_error", "overloaded_error", "billing_error",
	"timeout_error", "server_error", "insufficient_quota",
}

// errorClasses is the fixed list of the error class (resp.error.class and call.error.class,
// docs/events/events.md §6.6.2). A value outside the list becomes "other" (E1).
var errorClasses = []string{"prompt_too_long", "max_tokens_too_large", "request_too_large"}

// ErrorClassFacts is the class of one upstream error response (docs/events/events.md §6.6.2): the
// provider's error type, a fixed class, and the numbers that the host parsed from the error message. It
// never holds the error text. The host fills it from its own classifier. A nil pointer and an empty string
// are absent (E4: absent is unknown).
type ErrorClassFacts struct {
	ProviderType string // the provider's error.type; allowlisted (errorProviderTypes), else "other"
	Class        string // prompt_too_long | max_tokens_too_large | request_too_large | other
	PromptTokens *int   // the prompt size that the message states, in tokens
	MaxTokens    *int   // the max_tokens that the message states
	LimitTokens  *int   // the limit that the message states (for example the context window), in tokens
}

// ErrorClass gives the resp.error.* and call.error.* facts (docs/events/events.md §6.6.2) of one classified
// 4xx answer. It is the one mapping from a host classifier's plain result to ErrorClassFacts, so that each
// host fills the group the same way. The arguments are the provider's error type, the fixed class, and the
// numbers that the message states (prompt tokens, max tokens, limit). The types match
// providerfacts.ProviderError in the host module, field for field, so a host passes pe.Type, pe.Class,
// pe.PromptTokens, pe.MaxTokens and pe.Limit unchanged.
//
// The rules:
//   - If both strings are "" and no number is above 0, the result is nil: the group is absent, not empty.
//     The zero ProviderError (no 4xx, or a body that is not an error document) is this case.
//   - If a number is 0 or less (the message did not state it), that field is absent (nil).
//   - Strings pass unchanged. encodeErrorClass applies the allowlists at encode time.
func ErrorClass(providerType, class string, promptTokens, maxTokens, limitTokens int64) *ErrorClassFacts {
	if providerType == "" && class == "" && promptTokens <= 0 && maxTokens <= 0 && limitTokens <= 0 {
		return nil
	}
	return &ErrorClassFacts{
		ProviderType: providerType,
		Class:        class,
		PromptTokens: positiveTokens(promptTokens),
		MaxTokens:    positiveTokens(maxTokens),
		LimitTokens:  positiveTokens(limitTokens),
	}
}

// positiveTokens gives a pointer to n, or nil when n is 0 or less (absent: the message did not state it).
func positiveTokens(n int64) *int {
	if n <= 0 {
		return nil
	}
	v := int(n)
	return &v
}

// encodeErrorClass gives the attributes of f under prefix ("resp.error" or "call.error"). It returns nil
// for a nil f.
func encodeErrorClass(prefix string, f *ErrorClassFacts) []attribute.KeyValue {
	if f == nil {
		return nil
	}
	var attrs []attribute.KeyValue
	if f.ProviderType != "" {
		attrs = append(attrs, attribute.String(prefix+".provider_type", enumOrOther(f.ProviderType, errorProviderTypes...)))
	}
	if f.Class != "" {
		attrs = append(attrs, attribute.String(prefix+".class", enumOrOther(f.Class, errorClasses...)))
	}
	for _, n := range []struct {
		key string
		v   *int
	}{
		{".prompt_tokens", f.PromptTokens},
		{".max_tokens", f.MaxTokens},
		{".limit_tokens", f.LimitTokens},
	} {
		if n.v != nil {
			attrs = append(attrs, attribute.Int64(prefix+n.key, int64(*n.v)))
		}
	}
	return attrs
}
