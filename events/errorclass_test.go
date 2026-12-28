package events

import (
	"math"
	"reflect"
	"testing"
)

func TestErrorClassZeroIsNil(t *testing.T) {
	if got := ErrorClass("", "", 0, 0, 0); got != nil {
		t.Fatalf("ErrorClass of the zero value = %+v, want nil", got)
	}
	// No field survives, so the group stays absent, not empty.
	if got := ErrorClass("", "", -1, -5, 0); got != nil {
		t.Fatalf("ErrorClass with only negative numbers = %+v, want nil", got)
	}
}

func TestErrorClassNonPositiveNumbersAbsent(t *testing.T) {
	got := ErrorClass("invalid_request_error", "", 0, -3, 0)
	want := &ErrorClassFacts{ProviderType: "invalid_request_error"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ErrorClass = %+v, want %+v", got, want)
	}
	// A class alone (a 413 with no error type in the body) is a group too.
	got = ErrorClass("", "request_too_large", 0, 0, 0)
	want = &ErrorClassFacts{Class: "request_too_large"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ErrorClass = %+v, want %+v", got, want)
	}
}

func TestErrorClassFullValue(t *testing.T) {
	got := ErrorClass("invalid_request_error", "max_tokens_too_large", 4000, 5000, 8192)
	want := &ErrorClassFacts{
		ProviderType: "invalid_request_error", Class: "max_tokens_too_large",
		PromptTokens: ptrInt(4000), MaxTokens: ptrInt(5000), LimitTokens: ptrInt(8192),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ErrorClass = %+v, want %+v", got, want)
	}
}

// TestErrorClassEncodes pins that the result of ErrorClass encodes to the documented keys. The values are
// those of the documented sample "prompt is too long: 203,705 > 200,000". The events module may not import
// the host module, so this test cannot call the host classifier itself.
func TestErrorClassEncodes(t *testing.T) {
	attrs := encodeErrorClass("resp.error", ErrorClass("invalid_request_error", "prompt_too_long", 203705, 0, 200000))
	got := map[string]any{}
	for _, a := range attrs {
		got[string(a.Key)] = a.Value.AsInterface()
	}
	want := map[string]any{
		"resp.error.provider_type": "invalid_request_error",
		"resp.error.class":         "prompt_too_long",
		"resp.error.prompt_tokens": int64(203705),
		"resp.error.limit_tokens":  int64(200000),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("attrs = %v, want %v", got, want)
	}
}

func TestErrorClassNumbersOnly(t *testing.T) {
	got := ErrorClass("", "", 100, 0, 0)
	want := &ErrorClassFacts{PromptTokens: ptrInt(100)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ErrorClass = %+v, want %+v", got, want)
	}
}

// TestTokensUpToBound checks the bound of a 32-bit build on any platform: a number above the int range is
// absent, never cut.
func TestTokensUpToBound(t *testing.T) {
	if got := tokensUpTo(math.MaxInt32, math.MaxInt32); got == nil || *got != math.MaxInt32 {
		t.Fatalf("tokensUpTo(MaxInt32) = %v, want %d", got, math.MaxInt32)
	}
	if got := tokensUpTo(math.MaxInt32+1, math.MaxInt32); got != nil {
		t.Fatalf("tokensUpTo(MaxInt32+1) = %d, want nil", *got)
	}
	if got := positiveTokens(math.MaxInt); got == nil || *got != math.MaxInt {
		t.Fatalf("positiveTokens(MaxInt) = %v, want %d", got, math.MaxInt)
	}
}
