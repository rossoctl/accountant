package providerfacts

import (
	"reflect"
	"strings"
	"testing"
)

// Each body below has a real shape: the provider error envelope, with a wording seen from a provider or
// an Anthropic-compatible frontend. The source of each one is named beside it.
func TestClassifyProviderError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   ProviderError
	}{
		{
			// Seen from the Anthropic API on a 400, in the Anthropic error envelope.
			name: "anthropic prompt too long, pair", status: 400,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 203,705 > 200,000"}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassPromptTooLong, PromptTokens: 203705, Limit: 200000},
		},
		{
			// A variant of the seen form, with "tokens" and "maximum" spelled out.
			name: "pair with the word tokens", status: 400,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 203705 tokens > 200000 maximum"}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassPromptTooLong, PromptTokens: 203705, Limit: 200000},
		},
		{
			// An Anthropic-compatible inference frontend (its own test of this message).
			name: "context length sentence", status: 400,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: this model's maximum context length is 8192 tokens, but the prompt contains 9000 tokens. Please reduce the length of the messages."}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassPromptTooLong, PromptTokens: 9000, Limit: 8192},
		},
		{
			// The same frontend: a prompt exactly at the limit.
			name: "no room for output", status: 400,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: this model's maximum context length is 8192 tokens and the prompt contains 8192 tokens, which leaves no room for output. Please reduce the length of the messages."}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassPromptTooLong, PromptTokens: 8192, Limit: 8192},
		},
		{
			// The same frontend: the prompt fits, max_tokens does not.
			name: "max_tokens too large", status: 400,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"this model's maximum context length is 8192 tokens. However, the request would use 4000 prompt tokens plus 5000 requested output tokens (9000 tokens total). Please reduce the length of the messages or the requested output."}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassMaxTokensTooLarge, PromptTokens: 4000, MaxTokens: 5000, Limit: 8192},
		},
		{
			// The OpenAI-style flat shape of a vLLM server. The message has no numbers, so it has no class,
			// and the flat shape has no error.type.
			name: "flat shape, no numbers", status: 400,
			body: `{"object":"error","message":"prompt is too long","type":"BadRequestError","param":null,"code":400}`,
			want: ProviderError{},
		},
		{
			// The flat shape with numbers: the class comes from the top-level message.
			name: "flat shape with numbers", status: 400,
			body: `{"object":"error","message":"prompt is too long: 9000 > 8192","type":"BadRequestError","code":400}`,
			want: ProviderError{Class: ErrClassPromptTooLong, PromptTokens: 9000, Limit: 8192},
		},
		{
			name: "message without numbers", status: 400,
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long"}}`,
			want: ProviderError{Type: "invalid_request_error"},
		},
		{
			// A 413 in the Anthropic envelope. The free-text message is dropped; the class has no numbers.
			name: "request too large", status: 413,
			body: `{"type":"error","error":{"type":"request_too_large","message":"tool search_orders field items[3].sku is bad: SECRET-INPUT-TEXT"}}`,
			want: ProviderError{Type: "request_too_large", Class: ErrClassRequestTooLarge},
		},
		{
			// A 413 with no JSON error type still gets the class from the status.
			name: "413 with a bare JSON body", status: 413,
			body: `{"message":"Request Entity Too Large"}`,
			want: ProviderError{Class: ErrClassRequestTooLarge},
		},
		{
			name: "unknown 4xx keeps only the type", status: 401,
			body: `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`,
			want: ProviderError{Type: "authentication_error"},
		},
		{name: "a 5xx has no class", status: 529, body: `{"type":"error","error":{"type":"overloaded_error","message":"prompt is too long: 9 > 8"}}`, want: ProviderError{}},
		{name: "a 2xx has no class", status: 200, body: `{"error":{"type":"x"}}`, want: ProviderError{}},
		{name: "not JSON", status: 400, body: `<html>prompt is too long: 9 > 8</html>`, want: ProviderError{}},
		{name: "not JSON 413", status: 413, body: `<html>413 Request Entity Too Large</html>`, want: ProviderError{}},
		{name: "empty body", status: 400, body: ``, want: ProviderError{}},
		{
			// A type that holds text, not an identifier, is dropped.
			name: "type with text is dropped", status: 400,
			body: `{"error":{"type":"bad request: secret value 42","message":"x"}}`,
			want: ProviderError{},
		},
		{
			// A type that is an object is dropped: its raw JSON could hold input text.
			name: "type that is an object is dropped", status: 400,
			body: `{"error":{"type":{"secret":"value"},"message":"x"}}`,
			want: ProviderError{},
		},
		{
			name: "huge limit", status: 400,
			body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 5 > 12345678901234567890123"}}`,
			want: ProviderError{Type: "invalid_request_error"},
		},
		{
			// A comma-grouped limit longer than 15 characters is not read in part.
			name: "huge comma-grouped limit", status: 400,
			body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 5 > 123,456,789,012,345,678"}}`,
			want: ProviderError{Type: "invalid_request_error"},
		},
		{
			name: "limit before a full stop", status: 400,
			body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 203,705 > 200,000."}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassPromptTooLong, PromptTokens: 203705, Limit: 200000},
		},
		{
			name: "limit before a comma and text", status: 400,
			body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 203,705 > 200,000, reduce it"}}`,
			want: ProviderError{Type: "invalid_request_error", Class: ErrClassPromptTooLong, PromptTokens: 203705, Limit: 200000},
		},
		{
			name: "huge number", status: 400,
			body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 99999999999999999999999 > 5"}}`,
			want: ProviderError{Type: "invalid_request_error"},
		},
		{
			name: "body over the bound", status: 400,
			body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 9 > 8","pad":"` + strings.Repeat("x", maxErrorBody) + `"}}`,
			want: ProviderError{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyProviderError(tc.status, []byte(tc.body)); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestClassifyProviderErrorKeepsNoMessageText checks that no string field of the result holds text of the
// message: Type is the provider's identifier and Class is a fixed value.
func TestClassifyProviderErrorKeepsNoMessageText(t *testing.T) {
	body := `{"error":{"type":"invalid_request_error","message":"prompt is too long: 10 > 5 and tool SECRET-NAME is bad"}}`
	got := ClassifyProviderError(400, []byte(body))
	if got.Class != ErrClassPromptTooLong || got.PromptTokens != 10 || got.Limit != 5 {
		t.Fatalf("got %+v", got)
	}
	classes := map[string]bool{"": true, ErrClassPromptTooLong: true, ErrClassMaxTokensTooLarge: true, ErrClassRequestTooLarge: true}
	if !classes[got.Class] {
		t.Errorf("Class = %q, not a fixed value", got.Class)
	}
	v := reflect.ValueOf(got)
	for i := 0; i < v.NumField(); i++ {
		if f := v.Field(i); f.Kind() == reflect.String && strings.Contains(f.String(), "SECRET") {
			t.Errorf("field %s holds message text: %q", v.Type().Field(i).Name, f.String())
		}
	}
}
