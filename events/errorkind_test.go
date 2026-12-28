package events

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"
)

// wrapURL wraps err the way http.Client.Do returns it, so each case goes through the real wrapper chain
// (*url.Error, then *net.OpError).
func wrapURL(err error) error {
	return &url.Error{Op: "Post", URL: "https://upstream.example/v1/messages", Err: &net.OpError{Op: "dial", Net: "tcp", Err: err}}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestFailureOf(t *testing.T) {
	alert := &net.OpError{Op: "remote error", Err: errors.New("tls: unknown certificate authority")}
	cases := []struct {
		name       string
		err        error
		clientGone bool
		want       Failure
	}{
		{"nil", nil, false, FailureNone},
		{"client gone", fmt.Errorf("round: %w", context.Canceled), true, FailureClientCanceled},
		{"host cancel", fmt.Errorf("round: %w", context.Canceled), false, FailureUpstreamTimeout},
		{"dns", wrapURL(&net.DNSError{Err: "no such host", Name: "upstream.example"}), false, FailureUpstreamDNS},
		{"refused", wrapURL(os.NewSyscallError("connect", syscall.ECONNREFUSED)), false, FailureUpstreamRefused},
		{"tls unknown authority", wrapURL(x509.UnknownAuthorityError{}), false, FailureUpstreamTLS},
		{"tls remote alert under a dial error", wrapURL(alert), false, FailureUpstreamTLS},
		{"tls record header", wrapURL(tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), false, FailureUpstreamTLS},
		{"tls certificate verification", wrapURL(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), false, FailureUpstreamTLS},
		{"tls certificate invalid", wrapURL(x509.CertificateInvalidError{Reason: x509.Expired}), false, FailureUpstreamTLS},
		{"deadline", wrapURL(context.DeadlineExceeded), false, FailureUpstreamTimeout},
		{"os deadline", fmt.Errorf("read: %w", os.ErrDeadlineExceeded), false, FailureUpstreamTimeout},
		{"net timeout", wrapURL(timeoutErr{}), false, FailureUpstreamTimeout},
		{"other", errors.New("boom"), false, FailureUpstream},
		// A transport cause wins over clientGone: it names the real failure.
		{"transport wins over client gone", wrapURL(os.NewSyscallError("connect", syscall.ECONNREFUSED)), true, FailureUpstreamRefused},
	}
	for _, c := range cases {
		if got := FailureOf(c.err, c.clientGone); got != c.want {
			t.Errorf("%s: FailureOf = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestErrorKindEveryAllowedValue checks that every value of the §6.6 list passes through as a Failure,
// and that each Failure constant is on the list.
func TestErrorKindEveryAllowedValue(t *testing.T) {
	for _, v := range respErrorKinds {
		if got := ErrorKind(200, Failure(v)); got != v {
			t.Errorf("ErrorKind(200, %q) = %q, want %q", v, got, v)
		}
	}
	for _, f := range []Failure{
		FailureUpstreamTimeout, FailureUpstreamRefused, FailureUpstreamDNS, FailureUpstreamTLS,
		FailureUpstream, FailureClientCanceled, FailureProxy, FailureDenied,
	} {
		if got := ErrorKind(0, f); got != string(f) {
			t.Errorf("ErrorKind(0, %q) = %q: the constant is not on the §6.6 list", f, got)
		}
	}
}

func TestErrorKindRules(t *testing.T) {
	cases := []struct {
		name   string
		status int
		f      Failure
		want   string
	}{
		{"ok", 200, FailureNone, ""},
		{"redirect has no kind", 302, FailureNone, ""},
		{"bad request is an upstream error", 400, FailureNone, "upstream_error"},
		{"not found is an upstream error", 404, FailureNone, "upstream_error"},
		{"server error is an upstream error", 500, FailureNone, "upstream_error"},
		{"gateway timeout status is an upstream error", 504, FailureNone, "upstream_error"},
		{"host failure wins over a 4xx", 403, FailureDenied, "denied"},
		{"rate limited", 429, FailureNone, "rate_limited"},
		{"overloaded", 529, FailureNone, "overloaded"},
		{"failure wins over status", 429, FailureClientCanceled, "client_canceled"},
		{"client left a 200 stream", 200, FailureClientCanceled, "client_canceled"},
		{"denied", 403, FailureDenied, "denied"},
		{"unknown failure is other", 502, Failure("dial_failed"), "other"},
		{"text is never kept", 502, Failure("dial tcp 10.0.0.1:443: connection refused"), "other"},
	}
	for _, c := range cases {
		if got := ErrorKind(c.status, c.f); got != c.want {
			t.Errorf("%s: ErrorKind(%d, %q) = %q, want %q", c.name, c.status, c.f, got, c.want)
		}
	}
}
