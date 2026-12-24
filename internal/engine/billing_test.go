package engine

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestBillingFrom pins the header-to-mode table of accountant design §7.1.
// Exact prefixes:
//   - "sk-ant-api" (Anthropic API key, e.g. sk-ant-api03-...) and the generic OpenAI "sk-" /
//     "sk-proj-" prefixes are documented at https://docs.anthropic.com/en/api/getting-started and
//     https://platform.openai.com/docs/api-reference/authentication.
//   - "sk-ant-oat" is the prefix Claude Code's OAuth access token uses for a subscription login
//     (observed in Claude Code's own credential files; also named in design §7.1).
//   - A ChatGPT login sends a JWT access token: three dot-separated base64url segments
//     (RFC 7519 §3), which carries no recognizable "sk-" prefix.
func TestBillingFrom(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJl"

	cases := []struct {
		name string
		h    http.Header
		want BillingMode
	}{
		{
			name: "x-api-key present (Anthropic API key) -> api",
			h:    http.Header{"X-Api-Key": []string{"sk-ant-api03-abcdef"}},
			want: BillingAPI,
		},
		{
			name: "x-api-key present with any value -> api",
			h:    http.Header{"X-Api-Key": []string{"anything-at-all"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer Anthropic API key -> api",
			h:    http.Header{"Authorization": []string{"Bearer sk-ant-api03-abcdef"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer Anthropic OAuth token (subscription login) -> subscription",
			h:    http.Header{"Authorization": []string{"Bearer sk-ant-oat01-abcdef"}},
			want: BillingSubscription,
		},
		{
			name: "Authorization Bearer OpenAI project key -> api",
			h:    http.Header{"Authorization": []string{"Bearer sk-proj-abcdef"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer OpenAI key -> api",
			h:    http.Header{"Authorization": []string{"Bearer sk-abcdef123456"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer JWT (ChatGPT login) -> subscription",
			h:    http.Header{"Authorization": []string{"Bearer " + jwt}},
			want: BillingSubscription,
		},
		{
			name: "Authorization Basic -> unknown",
			h:    http.Header{"Authorization": []string{"Basic dXNlcjpwYXNz"}},
			want: BillingUnknown,
		},
		{
			name: "no credential -> unknown",
			h:    http.Header{},
			want: BillingUnknown,
		},
		{
			name: "header names are case-insensitive (x-api-key)",
			h:    http.Header{"X-API-KEY": []string{"sk-ant-api03-abcdef"}},
			want: BillingAPI,
		},
		{
			name: "header names are case-insensitive (authorization)",
			h:    http.Header{"authorization": []string{"Bearer sk-ant-oat01-abcdef"}},
			want: BillingSubscription,
		},
		{
			name: "Authorization with two spaces between scheme and token -> api",
			h:    http.Header{"Authorization": []string{"Bearer  sk-ant-api03-abcdef"}},
			want: BillingAPI,
		},
		{
			name: "Authorization with a tab between scheme and token -> subscription",
			h:    http.Header{"Authorization": []string{"Bearer\tsk-ant-oat01-abcdef"}},
			want: BillingSubscription,
		},
		{
			name: "Authorization with leading and trailing whitespace -> api",
			h:    http.Header{"Authorization": []string{"  Bearer sk-ant-api03-abcdef  "}},
			want: BillingAPI,
		},
		{
			name: "Authorization scheme is lowercase \"bearer\" -> subscription",
			h:    http.Header{"Authorization": []string{"bearer sk-ant-oat01-abcdef"}},
			want: BillingSubscription,
		},
		{
			name: "empty x-api-key value is treated as absent, falls through to Authorization",
			h: http.Header{
				"X-Api-Key":     []string{""},
				"Authorization": []string{"Bearer sk-ant-oat01-abcdef"},
			},
			want: BillingSubscription,
		},
		{
			name: "x-api-key wins over a present Authorization header",
			h: http.Header{
				"X-Api-Key":     []string{"sk-ant-api03-abcdef"},
				"Authorization": []string{"Bearer sk-ant-oat01-abcdef"},
			},
			want: BillingAPI,
		},
		{
			name: "x-goog-api-key present (Gemini) -> api",
			h:    http.Header{"X-Goog-Api-Key": []string{"AIzaSyabcdef"}},
			want: BillingAPI,
		},
		{
			name: "api-key present (Azure OpenAI) -> api",
			h:    http.Header{"Api-Key": []string{"0123456789abcdef"}},
			want: BillingAPI,
		},
		{
			name: "x-goog-api-key wins over a subscription Authorization header",
			h: http.Header{
				"x-goog-api-key": []string{"AIzaSyabcdef"},
				"Authorization":  []string{"Bearer " + jwt},
			},
			want: BillingAPI,
		},
		{
			name: "empty api-key value is treated as absent, falls through to Authorization",
			h: http.Header{
				"Api-Key":       []string{""},
				"Authorization": []string{"Bearer " + jwt},
			},
			want: BillingSubscription,
		},
		{
			name: "Authorization AWS SigV4 (Bedrock) -> api",
			h: http.Header{"Authorization": []string{"AWS4-HMAC-SHA256 " +
				"Credential=AKIDEXAMPLE/20261224/us-east-1/bedrock/aws4_request, " +
				"SignedHeaders=host;x-amz-date, Signature=abcdef"}},
			want: BillingAPI,
		},
		{
			name: "Authorization scheme is lowercase \"aws4-hmac-sha256\" -> api",
			h:    http.Header{"Authorization": []string{"aws4-hmac-sha256 Credential=AKIDEXAMPLE/x, Signature=abc"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer Gemini API key (OpenAI-compatible endpoint) -> api",
			h:    http.Header{"Authorization": []string{"Bearer AIzaSyabcdef"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer Google OAuth access token (Vertex) -> api",
			h:    http.Header{"Authorization": []string{"Bearer ya29.a0AfH6SMabcdef"}},
			want: BillingAPI,
		},
		{
			name: "Authorization Bearer opaque key -> unknown",
			h:    http.Header{"Authorization": []string{"Bearer gsk_abcdef123456"}},
			want: BillingUnknown,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := BillingFrom(c.h)
			if got.Mode != c.want {
				t.Fatalf("BillingFrom(%v) = %q, want %q", c.h, got.Mode, c.want)
			}
		})
	}
}

// TestBillingFrom_NeverReturnsCredential pins accountant R2: the returned Billing carries no part
// of any credential the request presented, in any field reachable by JSON encoding.
func TestBillingFrom_NeverReturnsCredential(t *testing.T) {
	tokens := []struct {
		header, value string
	}{
		{"X-Api-Key", "sk-ant-api03-SECRET-KEY-VALUE"},
		{"Authorization", "Bearer sk-ant-oat01-SECRET-OAUTH-VALUE"},
		{"Authorization", "Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJTRUNSRVRfU1VCIn0.c2lnbmF0dXJl"},
		{"Authorization", "Basic U0VDUkVUX0JBU0ljCg=="},
		{"X-Goog-Api-Key", "AIzaSECRET-GEMINI-KEY"},
		{"Api-Key", "SECRET-AZURE-KEY"},
		{"Authorization", "AWS4-HMAC-SHA256 Credential=SECRETAKID/20261224/us-east-1/bedrock/aws4_request, Signature=SECRETSIG"},
		{"Authorization", "Bearer ya29.SECRET-GOOGLE-TOKEN"},
		{"Authorization", "Bearer AIzaSECRET-GEMINI-KEY"},
	}

	for _, tok := range tokens {
		h := http.Header{tok.header: []string{tok.value}}
		b := BillingFrom(h)

		out, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}

		// Look for the raw value and any of its base64url/base64-ish substrings of length >= 8.
		raw := tok.value
		for i := 0; i+8 <= len(raw); i++ {
			substr := raw[i : i+8]
			if strings.Contains(string(out), substr) {
				t.Fatalf("Billing JSON %s leaked a substring of the credential %q: %q", out, raw, substr)
			}
		}
	}
}
