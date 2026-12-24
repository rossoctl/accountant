package engine

import (
	"net/http"
	"strings"
)

// BillingFrom reads the client's upstream credential header and returns the billing mode it
// implies (accountant design §7.1). It reads only the credential's TYPE: it
// never returns, stores or logs any part of the credential itself (R2).
//
// Rule, in order:
//  1. An API-key header present with a non-empty value -> [BillingAPI]: "x-api-key" (Anthropic),
//     "x-goog-api-key" (Gemini) or "api-key" (Azure OpenAI). A key on one of these headers is
//     always an API key, whatever it contains. An empty value is treated the same as an absent
//     header (falls through to the next rule), because an empty string carries no credential to
//     classify. When one of these headers is present and non-empty, "Authorization" is not read.
//  2. "Authorization: AWS4-HMAC-SHA256 ..." (an AWS SigV4 signature, as Bedrock takes) ->
//     [BillingAPI]. AWS bills a signed request per token; it has no subscription login.
//  3. "Authorization: Bearer <token>" (the scheme matched case-insensitively, and the two
//     separated by any run of whitespace — a client or intermediary may send more than one
//     space or a tab):
//     - an Anthropic OAuth token from a subscription login ("sk-ant-oat...") ->
//     [BillingSubscription].
//     - an OpenAI or Anthropic API key ("sk-...", including "sk-proj-..." and "sk-ant-api...")
//     -> [BillingAPI].
//     - a Google API key ("AIza...", as Gemini's OpenAI-compatible endpoint takes) -> [BillingAPI].
//     - a Google OAuth access token ("ya29...", as Vertex AI takes) -> [BillingAPI].
//     - a JWT access token, as a ChatGPT login sends (three dot-separated base64url segments,
//     RFC 7519 §3) -> [BillingSubscription].
//     - anything else -> [BillingUnknown].
//  4. Any other scheme (for example "Authorization: Basic ..."), or no credential at all
//     -> [BillingUnknown].
//
// Header names are matched case-insensitively, as HTTP requires. [http.Header.Get] only
// canonicalizes the key it is asked for, not the keys already in the map — and a header map
// built from a non-Go source (an Envoy ext_proc header map, for example) may carry any case —
// so BillingFrom scans the map itself rather than relying on Get.
//
// Prefix sources: "sk-ant-api" and "sk-ant-oat" are Anthropic's own credential prefixes (the
// first for an API key, the second for Claude Code's OAuth access token on a subscription
// login); the bare "sk-" and "sk-proj-" prefixes are OpenAI's API key formats. "AIza" is the
// prefix of a Google API key, and "ya29." of a Google OAuth 2.0 access token. "AWS4-HMAC-SHA256" is the SigV4 scheme name. None
// of this is read from the token's payload — only its prefix, scheme or gross shape.
func BillingFrom(h http.Header) Billing {
	for _, name := range apiKeyHeaders {
		if headerGet(h, name) != "" {
			return Billing{Mode: BillingAPI}
		}
	}

	auth := headerGet(h, "Authorization")
	if auth == "" {
		return Billing{Mode: BillingUnknown}
	}

	fields := strings.Fields(auth)
	if len(fields) > 0 && strings.EqualFold(fields[0], sigV4Scheme) {
		return Billing{Mode: BillingAPI}
	}
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return Billing{Mode: BillingUnknown}
	}
	token := fields[1]

	switch {
	case strings.HasPrefix(token, "sk-ant-oat"):
		return Billing{Mode: BillingSubscription}
	case strings.HasPrefix(token, "sk-"), strings.HasPrefix(token, "AIza"), strings.HasPrefix(token, "ya29."):
		return Billing{Mode: BillingAPI}
	case isJWTShape(token):
		return Billing{Mode: BillingSubscription}
	default:
		return Billing{Mode: BillingUnknown}
	}
}

// apiKeyHeaders are the headers that carry only an API key, never a subscription login.
var apiKeyHeaders = []string{"X-Api-Key", "X-Goog-Api-Key", "Api-Key"}

const sigV4Scheme = "AWS4-HMAC-SHA256"

// headerGet returns the first value of the named header, matching the name case-insensitively
// against every key already in h (see the case-insensitivity note on BillingFrom).
func headerGet(h http.Header, name string) string {
	for k, v := range h {
		if len(v) > 0 && strings.EqualFold(k, name) {
			return v[0]
		}
	}
	return ""
}

// isJWTShape reports whether s has the three dot-separated, non-empty base64url segments of a
// JWT (RFC 7519 §3). It checks shape only, never decodes or validates the token.
func isJWTShape(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || !isBase64URL(p) {
			return false
		}
	}
	return true
}

// isBase64URL reports whether s uses only the base64url alphabet (RFC 4648 §5), padding
// included. It does not require a valid length or decode the string.
func isBase64URL(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '=':
		default:
			return false
		}
	}
	return true
}
