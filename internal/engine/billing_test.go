package engine

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestBillingFrom pins the fixed rule table of accountant design §7.1, run with no host rules,
// host or path.
func TestBillingFrom(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJl"

	cases := []struct {
		name     string
		h        http.Header
		want     BillingMode
		wantRule string
	}{
		{
			name:     "x-api-key present (Anthropic API key) -> api",
			h:        http.Header{"X-Api-Key": []string{"sk-ant-api03-abcdef"}},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name:     "x-api-key present with any value -> api",
			h:        http.Header{"X-Api-Key": []string{"anything-at-all"}},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name:     "x-goog-api-key present (Gemini) -> api",
			h:        http.Header{"X-Goog-Api-Key": []string{"AIzaSyabcdef"}},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name:     "api-key present (Azure OpenAI) -> api",
			h:        http.Header{"Api-Key": []string{"0123456789abcdef"}},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name: "x-api-key wins over a present Authorization header",
			h: http.Header{
				"X-Api-Key":     []string{"sk-ant-api03-abcdef"},
				"Authorization": []string{"Bearer sk-ant-oat01-abcdef"},
			},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name: "x-goog-api-key wins over a subscription-shaped Authorization header",
			h: http.Header{
				"x-goog-api-key": []string{"AIzaSyabcdef"},
				"Authorization":  []string{"Bearer " + jwt},
			},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name: "empty x-api-key value is treated as absent, falls through to Authorization",
			h: http.Header{
				"X-Api-Key":     []string{""},
				"Authorization": []string{"Bearer sk-ant-oat01-abcdef"},
			},
			want:     BillingSubscription,
			wantRule: "anthropic-oauth",
		},
		{
			name: "empty api-key value is treated as absent, falls through to Authorization",
			h: http.Header{
				"Api-Key":       []string{""},
				"Authorization": []string{"Bearer " + jwt},
			},
			want:     BillingAPI,
			wantRule: "default-credential",
		},
		{
			name:     "header names are case-insensitive (x-api-key)",
			h:        http.Header{"X-API-KEY": []string{"sk-ant-api03-abcdef"}},
			want:     BillingAPI,
			wantRule: "api-key-header",
		},
		{
			name:     "Authorization AWS SigV4 (Bedrock) -> api",
			want:     BillingAPI,
			wantRule: "sigv4",
			h: http.Header{"Authorization": []string{"AWS4-HMAC-SHA256 " +
				"Credential=AKIDEXAMPLE/20261224/us-east-1/bedrock/aws4_request, " +
				"SignedHeaders=host;x-amz-date, Signature=abcdef"}},
		},
		{
			name:     "Authorization scheme is lowercase \"aws4-hmac-sha256\" -> api",
			h:        http.Header{"Authorization": []string{"aws4-hmac-sha256 Credential=AKIDEXAMPLE/x, Signature=abc"}},
			want:     BillingAPI,
			wantRule: "sigv4",
		},
		{
			name:     "Authorization Basic -> unknown",
			h:        http.Header{"Authorization": []string{"Basic dXNlcjpwYXNz"}},
			want:     BillingUnknown,
			wantRule: "basic-auth",
		},
		{
			name:     "Authorization scheme is lowercase \"basic\" -> unknown",
			h:        http.Header{"Authorization": []string{"basic dXNlcjpwYXNz"}},
			want:     BillingUnknown,
			wantRule: "basic-auth",
		},
		{
			name:     "Authorization Bearer Anthropic OAuth token (subscription login) -> subscription",
			h:        http.Header{"Authorization": []string{"Bearer sk-ant-oat01-abcdef"}},
			want:     BillingSubscription,
			wantRule: "anthropic-oauth",
		},
		{
			name:     "header names are case-insensitive (authorization)",
			h:        http.Header{"authorization": []string{"Bearer sk-ant-oat01-abcdef"}},
			want:     BillingSubscription,
			wantRule: "anthropic-oauth",
		},
		{
			name:     "Authorization scheme is lowercase \"bearer\" -> subscription",
			h:        http.Header{"Authorization": []string{"bearer sk-ant-oat01-abcdef"}},
			want:     BillingSubscription,
			wantRule: "anthropic-oauth",
		},
		{
			name:     "Authorization with two spaces between scheme and token -> api",
			h:        http.Header{"Authorization": []string{"Bearer  sk-ant-api03-abcdef"}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "Authorization with a tab between scheme and token -> subscription",
			h:        http.Header{"Authorization": []string{"Bearer\tsk-ant-oat01-abcdef"}},
			want:     BillingSubscription,
			wantRule: "anthropic-oauth",
		},
		{
			name:     "Authorization with leading and trailing whitespace -> api",
			h:        http.Header{"Authorization": []string{"  Bearer sk-ant-api03-abcdef  "}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "ChatGPT login header (chatgpt-account-id) -> subscription",
			h:        http.Header{"Chatgpt-Account-Id": []string{"acct_123"}, "Authorization": []string{"Bearer " + jwt}},
			want:     BillingSubscription,
			wantRule: "chatgpt-codex",
		},
		{
			name:     "chatgpt-account-id header name is case-insensitive",
			h:        http.Header{"CHATGPT-ACCOUNT-ID": []string{"acct_123"}},
			want:     BillingSubscription,
			wantRule: "chatgpt-codex",
		},
		{
			name:     "Authorization Bearer OpenAI project key -> api",
			h:        http.Header{"Authorization": []string{"Bearer sk-proj-abcdef"}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "Authorization Bearer OpenAI key -> api",
			h:        http.Header{"Authorization": []string{"Bearer sk-abcdef123456"}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "Authorization Bearer Anthropic API key -> api",
			h:        http.Header{"Authorization": []string{"Bearer sk-ant-api03-abcdef"}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "Authorization Bearer Gemini API key (OpenAI-compatible endpoint) -> api",
			h:        http.Header{"Authorization": []string{"Bearer AIzaSyabcdef"}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "Authorization Bearer Google OAuth access token (Vertex) -> api",
			h:        http.Header{"Authorization": []string{"Bearer ya29.a0AfH6SMabcdef"}},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name:     "Authorization Bearer JWT (gateway JWT, no host/path given) -> api by default",
			h:        http.Header{"Authorization": []string{"Bearer " + jwt}},
			want:     BillingAPI,
			wantRule: "default-credential",
		},
		{
			name:     "Authorization Bearer opaque key (no host/path given) -> api by default",
			h:        http.Header{"Authorization": []string{"Bearer gsk_abcdef123456"}},
			want:     BillingAPI,
			wantRule: "default-credential",
		},
		{
			name:     "Authorization with an unrecognized scheme -> api by default",
			h:        http.Header{"Authorization": []string{"Digest realm=x"}},
			want:     BillingAPI,
			wantRule: "default-credential",
		},
		{
			name:     "Bearer with no token (one field, just the scheme) carries no credential -> unknown",
			h:        http.Header{"Authorization": []string{"Bearer"}},
			want:     BillingUnknown,
			wantRule: "no-credential",
		},
		{
			name:     "Authorization present but whitespace-only carries no credential -> unknown",
			h:        http.Header{"Authorization": []string{" "}},
			want:     BillingUnknown,
			wantRule: "no-credential",
		},
		{
			name:     "no credential -> unknown",
			h:        http.Header{},
			want:     BillingUnknown,
			wantRule: "no-credential",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := BillingFrom(c.h)
			if got.Mode != c.want {
				t.Fatalf("BillingFrom(%v).Mode = %q, want %q", c.h, got.Mode, c.want)
			}
			if got.Rule != c.wantRule {
				t.Fatalf("BillingFrom(%v).Rule = %q, want %q", c.h, got.Rule, c.wantRule)
			}
		})
	}
}

// TestBillingClassifier_HostAndPath pins the two fixed rules that read the request's destination,
// not only its headers.
func TestBillingClassifier_HostAndPath(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJl"

	cases := []struct {
		name     string
		r        BillingRequest
		want     BillingMode
		wantRule string
	}{
		{
			name: "chatgpt.com codex path, no chatgpt-account-id header -> subscription",
			r: BillingRequest{
				Header: http.Header{"Authorization": []string{"Bearer " + jwt}},
				Host:   "chatgpt.com",
				Path:   "/backend-api/codex/responses",
			},
			want:     BillingSubscription,
			wantRule: "chatgpt-codex",
		},
		{
			name: "chatgpt.com but wrong path -> falls through to default",
			r: BillingRequest{
				Header: http.Header{"Authorization": []string{"Bearer " + jwt}},
				Host:   "chatgpt.com",
				Path:   "/v1/other",
			},
			want:     BillingAPI,
			wantRule: "default-credential",
		},
		{
			name: "cloudcode-pa.googleapis.com /v1internal: path with ya29 token -> subscription",
			r: BillingRequest{
				Header: http.Header{"Authorization": []string{"Bearer ya29.a0AfH6SMabcdef"}},
				Host:   "cloudcode-pa.googleapis.com",
				Path:   "/v1internal:generateContent",
			},
			want:     BillingSubscription,
			wantRule: "gemini-code-assist",
		},
		{
			name: "ya29 token to a different host/path still reads as api",
			r: BillingRequest{
				Header: http.Header{"Authorization": []string{"Bearer ya29.a0AfH6SMabcdef"}},
				Host:   "aiplatform.googleapis.com",
				Path:   "/v1/projects/p/locations/l:predict",
			},
			want:     BillingAPI,
			wantRule: "bearer-api-key",
		},
		{
			name: "cloudcode-pa.googleapis.com host matched case-insensitively, port ignored",
			r: BillingRequest{
				Header: http.Header{"Authorization": []string{"Bearer ya29.a0AfH6SMabcdef"}},
				Host:   "Cloudcode-PA.GoogleAPIs.com:443",
				Path:   "/v1internal:generateContent",
			},
			want:     BillingSubscription,
			wantRule: "gemini-code-assist",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := (*BillingClassifier)(nil).Classify(c.r)
			if got.Mode != c.want || got.Rule != c.wantRule {
				t.Fatalf("Classify(%+v) = {%q, %q}, want {%q, %q}", c.r, got.Mode, got.Rule, c.want, c.wantRule)
			}
		})
	}
}

// TestBillingClassifier_HostRulesWinOverFixedList pins the precedence design §7.1 requires: a
// host's own rules run before accountant's fixed list, so they can override it.
func TestBillingClassifier_HostRulesWinOverFixedList(t *testing.T) {
	t.Run("host rule overrides x-api-key", func(t *testing.T) {
		c, err := NewBillingClassifier(BillingRule{
			Name:   "internal-gateway",
			Header: "X-Internal-Gateway",
			Mode:   BillingSubscription,
		})
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		r := BillingRequest{Header: http.Header{
			"X-Api-Key":          []string{"sk-ant-api03-abcdef"},
			"X-Internal-Gateway": []string{"1"},
		}}
		got := c.Classify(r)
		if got.Mode != BillingSubscription || got.Rule != "internal-gateway" {
			t.Fatalf("Classify = {%q, %q}, want {%q, %q}", got.Mode, got.Rule, BillingSubscription, "internal-gateway")
		}
	})

	t.Run("host rule overrides the default", func(t *testing.T) {
		c, err := NewBillingClassifier(BillingRule{
			Name:       "copilot",
			Credential: "ghu_",
			Mode:       BillingSubscription,
		})
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		r := BillingRequest{Header: http.Header{"Authorization": []string{"Bearer ghu_abcdef"}}}
		got := c.Classify(r)
		if got.Mode != BillingSubscription || got.Rule != "copilot" {
			t.Fatalf("Classify = {%q, %q}, want {%q, %q}", got.Mode, got.Rule, BillingSubscription, "copilot")
		}

		// Unrelated requests are unaffected and still reach the fixed list / default.
		other := BillingRequest{Header: http.Header{"Authorization": []string{"Bearer sk-ant-oat01-abcdef"}}}
		got = c.Classify(other)
		if got.Mode != BillingSubscription || got.Rule != "anthropic-oauth" {
			t.Fatalf("Classify(other) = {%q, %q}, want {%q, %q}", got.Mode, got.Rule, BillingSubscription, "anthropic-oauth")
		}
	})

	t.Run("first matching host rule wins, in the order given", func(t *testing.T) {
		c, err := NewBillingClassifier(
			BillingRule{Name: "first", Header: "X-Flag", Mode: BillingSubscription},
			BillingRule{Name: "second", Header: "X-Flag", Mode: BillingUnknown},
		)
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		got := c.Classify(BillingRequest{Header: http.Header{"X-Flag": []string{"1"}}})
		if got.Rule != "first" {
			t.Fatalf("Rule = %q, want %q", got.Rule, "first")
		}
	})

	t.Run("nil classifier behaves as the fixed list only", func(t *testing.T) {
		var c *BillingClassifier
		got := c.Classify(BillingRequest{Header: http.Header{"X-Api-Key": []string{"k"}}})
		if got.Mode != BillingAPI || got.Rule != "api-key-header" {
			t.Fatalf("Classify = {%q, %q}, want {%q, %q}", got.Mode, got.Rule, BillingAPI, "api-key-header")
		}
	})

	t.Run("zero-value classifier behaves as the fixed list only", func(t *testing.T) {
		c := &BillingClassifier{}
		got := c.Classify(BillingRequest{Header: http.Header{"X-Api-Key": []string{"k"}}})
		if got.Mode != BillingAPI || got.Rule != "api-key-header" {
			t.Fatalf("Classify = {%q, %q}, want {%q, %q}", got.Mode, got.Rule, BillingAPI, "api-key-header")
		}
	})

	t.Run("PathPrefix matches", func(t *testing.T) {
		c, err := NewBillingClassifier(BillingRule{Name: "gateway-v2", PathPrefix: "/v2/", Mode: BillingSubscription})
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		got := c.Classify(BillingRequest{Path: "/v2/chat/completions"})
		if got.Mode != BillingSubscription || got.Rule != "gateway-v2" {
			t.Fatalf("Classify = {%q, %q}, want {%q, %q}", got.Mode, got.Rule, BillingSubscription, "gateway-v2")
		}
	})

	t.Run("PathPrefix does not match a different path", func(t *testing.T) {
		c, err := NewBillingClassifier(BillingRule{Name: "gateway-v2", PathPrefix: "/v2/", Mode: BillingSubscription})
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		got := c.Classify(BillingRequest{Path: "/v1/chat/completions"})
		if got.Rule == "gateway-v2" {
			t.Fatalf("Classify matched gateway-v2 for a path outside its PathPrefix")
		}
	})

	t.Run("Header present with an empty value does not match", func(t *testing.T) {
		c, err := NewBillingClassifier(BillingRule{Name: "internal-gateway", Header: "X-Internal-Gateway", Mode: BillingSubscription})
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		got := c.Classify(BillingRequest{Header: http.Header{"X-Internal-Gateway": []string{""}}})
		if got.Rule == "internal-gateway" {
			t.Fatalf("Classify matched internal-gateway on an empty header value")
		}
	})

	t.Run("Host and PathPrefix together both must match", func(t *testing.T) {
		c, err := NewBillingClassifier(BillingRule{
			Name:       "internal-gateway",
			Host:       "gateway.example.com",
			PathPrefix: "/v2/",
			Mode:       BillingSubscription,
		})
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}

		cases := []struct {
			name      string
			r         BillingRequest
			wantMatch bool
		}{
			{"neither matches", BillingRequest{Host: "other.example.com", Path: "/v1/x"}, false},
			{"only Host matches", BillingRequest{Host: "gateway.example.com", Path: "/v1/x"}, false},
			{"only PathPrefix matches", BillingRequest{Host: "other.example.com", Path: "/v2/x"}, false},
			{"both match", BillingRequest{Host: "gateway.example.com", Path: "/v2/x"}, true},
		}
		for _, cc := range cases {
			t.Run(cc.name, func(t *testing.T) {
				got := c.Classify(cc.r).Rule == "internal-gateway"
				if got != cc.wantMatch {
					t.Fatalf("Classify(%+v) matched internal-gateway = %v, want %v", cc.r, got, cc.wantMatch)
				}
			})
		}
	})
}

// TestNewBillingClassifier_Validation pins the errors NewBillingClassifier returns.
func TestNewBillingClassifier_Validation(t *testing.T) {
	cases := []struct {
		name  string
		rules []BillingRule
	}{
		{
			name:  "empty Name",
			rules: []BillingRule{{Header: "X-Flag", Mode: BillingAPI}},
		},
		{
			name: "duplicate Name",
			rules: []BillingRule{
				{Name: "dup", Header: "X-Flag", Mode: BillingAPI},
				{Name: "dup", Header: "X-Other", Mode: BillingSubscription},
			},
		},
		{
			name:  "no match field set",
			rules: []BillingRule{{Name: "matches-anything", Mode: BillingAPI}},
		},
		{
			name:  "invalid Mode",
			rules: []BillingRule{{Name: "bad-mode", Header: "X-Flag", Mode: BillingMode("bogus")}},
		},
		{
			name:  "malformed Host: double wildcard",
			rules: []BillingRule{{Name: "bad-host", Host: "*.*.example.com", Mode: BillingAPI}},
		},
		{
			name:  "malformed Host: wildcard not at a subdomain boundary",
			rules: []BillingRule{{Name: "bad-host", Host: "foo*.example.com", Mode: BillingAPI}},
		},
		{
			name:  "malformed Host: bare wildcard with empty suffix",
			rules: []BillingRule{{Name: "bad-host", Host: "*.", Mode: BillingAPI}},
		},
		{
			name:  "malformed Host: wildcard with a port",
			rules: []BillingRule{{Name: "bad-host", Host: "*.example.com:443", Mode: BillingAPI}},
		},
		{
			name:  "Name reuses a fixed rule name",
			rules: []BillingRule{{Name: "bearer-api-key", Header: "X-Flag", Mode: BillingSubscription}},
		},
		{
			name:  "Name reuses the default rule name",
			rules: []BillingRule{{Name: "default-credential", Header: "X-Flag", Mode: BillingSubscription}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := NewBillingClassifier(c.rules...); err == nil {
				t.Fatalf("NewBillingClassifier(%+v) returned no error, want one", c.rules)
			}
		})
	}

	t.Run("valid rules build without error", func(t *testing.T) {
		c, err := NewBillingClassifier(
			BillingRule{Name: "a", Header: "X-Flag", Mode: BillingAPI},
			BillingRule{Name: "b", Host: "*.internal.example.com", Mode: BillingSubscription},
			BillingRule{Name: "c", Host: "example.com", Mode: BillingUnknown},
			BillingRule{Name: "d", PathPrefix: "/v1/", Mode: BillingAPI},
			BillingRule{Name: "e", Credential: "tok_", Mode: BillingAPI},
		)
		if err != nil {
			t.Fatalf("NewBillingClassifier: %v", err)
		}
		if c == nil {
			t.Fatal("NewBillingClassifier returned a nil classifier with no error")
		}
	})
}

// TestBillingClassifier_HostMatch pins the Host match rule: an exact host (a port ignored, case
// folded), or "*.suffix" matching only a subdomain of suffix, never the bare suffix.
func TestBillingClassifier_HostMatch(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		host    string
		want    bool
	}{
		{"exact match", "example.com", "example.com", true},
		{"exact match, case-insensitive", "Example.COM", "example.com", true},
		{"exact match ignores a port", "example.com", "example.com:443", true},
		{"exact pattern does not match a subdomain", "example.com", "sub.example.com", false},
		{"wildcard matches a direct subdomain", "*.example.com", "sub.example.com", true},
		{"wildcard matches a nested subdomain", "*.example.com", "a.b.example.com", true},
		{"wildcard does not match the bare suffix", "*.example.com", "example.com", false},
		{"wildcard match ignores a port", "*.example.com", "sub.example.com:8443", true},
		{"wildcard match is case-insensitive", "*.Example.COM", "Sub.example.com", true},
		{"unrelated host does not match", "example.com", "other.com", false},
		{"exact match against a bracketed IPv6 literal with a port", "::1", "[::1]:443", true},
		{"exact match against a bracketed IPv6 literal with no port", "::1", "[::1]", true},
		{"exact match against a bare IPv6 literal with no port", "::1", "::1", true},
		{"unrelated IPv6 literal does not match", "::1", "::2", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rule, err := NewBillingClassifier(BillingRule{Name: "r", Host: c.pattern, Mode: BillingSubscription})
			if err != nil {
				t.Fatalf("NewBillingClassifier: %v", err)
			}
			got := rule.Classify(BillingRequest{Host: c.host}).Mode == BillingSubscription
			if got != c.want {
				t.Fatalf("Host %q vs pattern %q: match = %v, want %v", c.host, c.pattern, got, c.want)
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
		{"Authorization", "Bearer gsk_SECRET-OPAQUE-KEY"},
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
