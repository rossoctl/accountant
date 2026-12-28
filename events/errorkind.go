package events

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"syscall"
)

// Failure is the generic class of a failure that a host saw on one request. Each host maps its own
// errors (a listener error, a transport error, a gate refusal) to one Failure. ErrorKind then maps the
// Failure and the status to resp.error_kind (docs/events/events.md §6.6), so every host uses the same
// rule. A Failure never holds error text.
type Failure string

// The Failure values. Each one equals the resp.error_kind value it gives.
const (
	// FailureNone: the host saw no failure of its own. The status alone decides resp.error_kind.
	FailureNone Failure = ""
	// FailureUpstreamTimeout: the upstream call timed out, or the host cancelled it by its own deadline.
	FailureUpstreamTimeout Failure = "upstream_timeout"
	// FailureUpstreamRefused: upstream refused the connection.
	FailureUpstreamRefused Failure = "upstream_refused"
	// FailureUpstreamDNS: the upstream name did not resolve.
	FailureUpstreamDNS Failure = "upstream_dns"
	// FailureUpstreamTLS: the TLS handshake with upstream failed, or the certificate did not verify.
	FailureUpstreamTLS Failure = "upstream_tls"
	// FailureUpstream: the upstream call failed for another cause, or the upstream answer broke off.
	// ErrorKind also gives this kind for an upstream status of 400 or above with FailureNone.
	FailureUpstream Failure = "upstream_error"
	// FailureClientCanceled: the client left before the response ended.
	FailureClientCanceled Failure = "client_canceled"
	// FailureProxy: the host itself failed the request (a read limit, an internal error).
	FailureProxy Failure = "proxy_error"
	// FailureDenied: a gate of the host refused the request, and it did not go upstream.
	FailureDenied Failure = "denied"
)

// ErrorKind gives resp.error_kind for one request, or "" when there is none (absent, E4). It never
// returns error text. The rules, in order:
//
//  1. If f is not FailureNone, the result is f. A value outside the §6.6 list becomes "other" (E1).
//  2. If status is 429, the result is "rate_limited".
//  3. If status is 529 (the provider is overloaded), the result is "overloaded".
//  4. If status is 400 or above, the result is "upstream_error": the upstream answered with an error.
//  5. Else the result is "".
//
// The host failure wins over the status because it names what went wrong: for example a client that
// left a 200 stream is client_canceled. So a host that writes an error status itself (a gate refusal,
// a read limit) gives its own Failure, and the status alone never reads as an upstream error.
func ErrorKind(status int, f Failure) string {
	if f != FailureNone {
		return enumOrOther(string(f), respErrorKinds...)
	}
	switch status {
	case 429:
		return "rate_limited"
	case 529:
		return "overloaded"
	}
	if status >= 400 {
		return string(FailureUpstream)
	}
	return ""
}

// FailureOf classifies the Go error of an upstream call that got no response, or whose response broke
// off. It returns FailureNone for a nil error. clientGone is the host's own answer to "did the client's
// request end?": a host can cancel an upstream call itself (for example a watchdog for a silent
// upstream), so context.Canceled alone does not prove that the client left.
//
// The order, first match wins:
//
//  1. A DNS error is FailureUpstreamDNS.
//  2. A certificate error, a TLS record error, or a TLS alert from the peer is FailureUpstreamTLS.
//  3. A refused connection is FailureUpstreamRefused.
//  4. If clientGone is true, the result is FailureClientCanceled.
//  5. A cancel, a deadline or a net.Error timeout is FailureUpstreamTimeout.
//  6. Any other error is FailureUpstream.
//
// A transport cause (1 to 3) wins over clientGone because it names the real failure.
//
// clientGone wins over a deadline (rule 4 before rule 5). If the host's own deadline fired first and
// the client left after it, pass clientGone false, so the result is FailureUpstreamTimeout.
func FailureOf(err error, clientGone bool) Failure {
	if err == nil {
		return FailureNone
	}
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var hostErr x509.HostnameError
	var authErr x509.UnknownAuthorityError
	var invalidErr x509.CertificateInvalidError
	var recErr tls.RecordHeaderError
	var netErr net.Error
	switch {
	case errors.As(err, &dnsErr):
		return FailureUpstreamDNS
	case errors.As(err, &certErr), errors.As(err, &hostErr), errors.As(err, &authErr),
		errors.As(err, &invalidErr), errors.As(err, &recErr), hasRemoteAlert(err):
		return FailureUpstreamTLS
	case connRefused(err):
		return FailureUpstreamRefused
	case clientGone:
		return FailureClientCanceled
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, os.ErrDeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return FailureUpstreamTimeout
	default:
		return FailureUpstream
	}
}

// hasRemoteAlert reports whether err holds a TLS alert that the peer sent to refuse the handshake. Over
// TCP, crypto/tls reports it as a *net.OpError with Op "remote error". The walk goes layer by layer,
// because errors.As stops at the first *net.OpError, and a dial or proxy-connect one can sit above it.
func hasRemoteAlert(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if op, ok := err.(*net.OpError); ok && op.Op == "remote error" && op.Err != nil {
			return true
		}
	}
	return false
}

// connRefused reports whether err is a refused connection. syscall.ECONNREFUSED covers Unix;
// refusedErrno adds the Windows code (refused_windows.go).
func connRefused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	return refusedErrno != 0 && errors.Is(err, refusedErrno)
}
