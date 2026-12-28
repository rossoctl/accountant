package engine

import (
	"fmt"
	"net/http"
	"strings"
)

// BillingRequest is what a [BillingClassifier] reads to tell an API credential from a
// subscription login (accountant design §7.1): the request's headers, and the destination the
// client addressed. A host that only has the headers (for example, a plugin that never saw the
// destination) may leave Host and Path empty; the classifier then runs on the headers alone.
type BillingRequest struct {
	Header http.Header
	// Host is the destination host as the client addressed it. A port is ignored. Matched
	// case-insensitively.
	Host string
	// Path is the request's URL path.
	Path string
}

// BillingRule is one line of a host's own billing table (accountant design §7.1). An empty match
// field matches any request; every field the host sets must match for the rule to apply.
type BillingRule struct {
	// Name identifies the rule. Required, and unique within one BillingClassifier's rules. A
	// match returns this in [Billing.Rule].
	Name string
	// Host matches [BillingRequest.Host] exactly, or, written "*.suffix", matches any subdomain
	// of suffix -- never the bare suffix itself.
	Host string
	// PathPrefix matches a prefix of [BillingRequest.Path].
	PathPrefix string
	// Header names a header that must be present on [BillingRequest.Header] with a non-empty
	// value. Matched case-insensitively, like [BillingFrom]'s own header scan.
	Header string
	// Credential matches a prefix of the request's credential: the Bearer token, or the value of
	// x-api-key, x-goog-api-key or api-key, whichever the request carries. Empty when the request
	// carries none of these.
	Credential string
	// Mode is the [Billing.Mode] a match reports: [BillingAPI], [BillingSubscription] or
	// [BillingUnknown].
	Mode BillingMode
}

// BillingClassifier turns one [BillingRequest] into a [Billing] (accountant design §7.1): first
// the host's own rules, in the order given, then accountant's fixed list, then a default. A nil
// *BillingClassifier, or one built with no rules, runs the fixed list and the default only --
// this is what [BillingFrom] uses.
type BillingClassifier struct {
	rules []BillingRule
}

// NewBillingClassifier builds a BillingClassifier from the host's own rules, checked first and in
// the order given -- the first match wins. accountant's fixed list and default still run after
// them (design §7.1), so a host rule only needs to cover what it wants to override; it does not
// need to repeat the fixed list.
//
// An error reports: a rule with an empty Name; a Name repeated across rules; a rule with no match
// field set (Host, PathPrefix, Header and Credential all empty would match every request, which
// is never what a host means); an invalid Mode; or a Host that is not either an exact host or
// "*.suffix".
func NewBillingClassifier(rules ...BillingRule) (*BillingClassifier, error) {
	seen := make(map[string]bool, len(rules))
	for _, r := range rules {
		if r.Name == "" {
			return nil, fmt.Errorf("accountant: billing rule has no Name")
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("accountant: billing rule name %q is repeated", r.Name)
		}
		seen[r.Name] = true

		if r.Host == "" && r.PathPrefix == "" && r.Header == "" && r.Credential == "" {
			return nil, fmt.Errorf("accountant: billing rule %q has no match field set", r.Name)
		}

		switch r.Mode {
		case BillingAPI, BillingSubscription, BillingUnknown:
		default:
			return nil, fmt.Errorf("accountant: billing rule %q has an invalid Mode %q", r.Name, r.Mode)
		}

		if !validBillingHost(r.Host) {
			return nil, fmt.Errorf("accountant: billing rule %q has a malformed Host %q", r.Name, r.Host)
		}
	}
	return &BillingClassifier{rules: append([]BillingRule(nil), rules...)}, nil
}

// validBillingHost reports whether host is empty (no match required), an exact host with no
// wildcard, or "*.suffix" with a non-empty suffix.
func validBillingHost(host string) bool {
	if host == "" || !strings.Contains(host, "*") {
		return true
	}
	suffix, ok := strings.CutPrefix(host, "*.")
	return ok && suffix != "" && !strings.Contains(suffix, "*")
}

// Classify returns the [Billing] that r implies: the host's own rules (in order), then
// accountant's fixed list, then the default (design §7.1). It reads only the credential's type
// and the request's destination; it never returns, stores or logs any part of the credential
// itself (R2).
func (c *BillingClassifier) Classify(r BillingRequest) Billing {
	cred, hasCred := credentialOf(r.Header)

	if c != nil {
		for _, rule := range c.rules {
			if billingRuleMatches(rule, r, cred) {
				return Billing{Mode: rule.Mode, Rule: rule.Name}
			}
		}
	}

	if b, ok := fixedBilling(r); ok {
		return b
	}

	if hasCred {
		// Any other credential -- another Authorization scheme or bearer, a JWT included -- is
		// billed as api by default (design §7.1).
		return Billing{Mode: BillingAPI, Rule: "default-credential"}
	}
	return Billing{Mode: BillingUnknown, Rule: "no-credential"}
}

// billingRuleMatches reports whether rule matches r, whose credential credentialOf already
// extracted as cred.
func billingRuleMatches(rule BillingRule, r BillingRequest, cred string) bool {
	if rule.Host != "" && !billingHostMatches(rule.Host, r.Host) {
		return false
	}
	if rule.PathPrefix != "" && !strings.HasPrefix(r.Path, rule.PathPrefix) {
		return false
	}
	if rule.Header != "" && headerGet(r.Header, rule.Header) == "" {
		return false
	}
	if rule.Credential != "" && !strings.HasPrefix(cred, rule.Credential) {
		return false
	}
	return true
}

// billingHostMatches reports whether host (as the client addressed it, a port ignored) matches
// pattern: an exact host, or "*.suffix" matching a subdomain of suffix, never the bare suffix.
// Matched case-insensitively.
func billingHostMatches(pattern, host string) bool {
	host = stripHostPort(host)
	if suffix, ok := strings.CutPrefix(pattern, "*."); ok {
		h := strings.ToLower(host)
		suffix = strings.ToLower(suffix)
		return len(h) > len(suffix) && strings.HasSuffix(h, "."+suffix)
	}
	return strings.EqualFold(stripHostPort(pattern), host)
}

// stripHostPort removes a trailing ":port" from host, if present.
func stripHostPort(host string) string {
	if i := strings.LastIndex(host, ":"); i != -1 {
		return host[:i]
	}
	return host
}

// fixedBilling applies accountant's fixed rule list (design §7.1) to r. ok is false when none of
// the fixed rules matched, and the caller falls through to the default.
func fixedBilling(r BillingRequest) (Billing, bool) {
	for _, name := range apiKeyHeaders {
		if headerGet(r.Header, name) != "" {
			return Billing{Mode: BillingAPI, Rule: "api-key-header"}, true
		}
	}

	auth := headerGet(r.Header, "Authorization")
	fields := strings.Fields(auth)

	if len(fields) > 0 && strings.EqualFold(fields[0], sigV4Scheme) {
		return Billing{Mode: BillingAPI, Rule: "sigv4"}, true
	}
	// Basic auth names no LLM provider's own credential shape. Until a host shows otherwise, it
	// stays unknown rather than defaulting to api (design §7.1).
	if len(fields) > 0 && strings.EqualFold(fields[0], "Basic") {
		return Billing{Mode: BillingUnknown, Rule: "basic-auth"}, true
	}

	isBearer := len(fields) == 2 && strings.EqualFold(fields[0], "Bearer")
	var token string
	if isBearer {
		token = fields[1]
	}

	if isBearer && strings.HasPrefix(token, "sk-ant-oat") {
		return Billing{Mode: BillingSubscription, Rule: "anthropic-oauth"}, true
	}

	if headerGet(r.Header, "Chatgpt-Account-Id") != "" ||
		(billingHostMatches("chatgpt.com", r.Host) && strings.HasPrefix(r.Path, "/backend-api/codex/")) {
		return Billing{Mode: BillingSubscription, Rule: "chatgpt-codex"}, true
	}

	if billingHostMatches("cloudcode-pa.googleapis.com", r.Host) && strings.HasPrefix(r.Path, "/v1internal:") {
		return Billing{Mode: BillingSubscription, Rule: "gemini-code-assist"}, true
	}

	if isBearer && (strings.HasPrefix(token, "sk-") || strings.HasPrefix(token, "AIza") || strings.HasPrefix(token, "ya29.")) {
		return Billing{Mode: BillingAPI, Rule: "bearer-api-key"}, true
	}

	return Billing{}, false
}

// BillingFrom reads the client's upstream credential header and returns the billing mode it
// implies (accountant design §7.1), using accountant's fixed rule list only -- it is
// [(*BillingClassifier)(nil).Classify] with no host rules, host or path. It reads only the
// credential's TYPE: it never returns, stores or logs any part of the credential itself (R2).
//
// A host with its own rules, or that can also read the request's destination host and path,
// should build a [BillingClassifier] with [NewBillingClassifier] and call its Classify instead.
func BillingFrom(h http.Header) Billing {
	return (*BillingClassifier)(nil).Classify(BillingRequest{Header: h})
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

// credentialOf returns the request's credential -- whichever of apiKeyHeaders is first non-empty,
// else the Bearer token, else the Authorization header's whole value -- and whether h carried any
// credential at all.
func credentialOf(h http.Header) (cred string, present bool) {
	for _, name := range apiKeyHeaders {
		if v := headerGet(h, name); v != "" {
			return v, true
		}
	}
	auth := headerGet(h, "Authorization")
	if auth == "" {
		return "", false
	}
	fields := strings.Fields(auth)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		return fields[1], true
	}
	return auth, true
}
