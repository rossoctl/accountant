package engine

// Reasons CheckRequestMeta returns for a RequestMeta a host should not pass to BeginRequest.
const (
	MetaReasonNoRequestID = "no_request_id" // RequestID is empty
	MetaReasonNoSession   = "no_session"    // Session is empty
	MetaReasonNoAt        = "no_at"         // At is the zero time.Time
)

// CheckRequestMeta reports whether meta is well-formed enough for BeginRequest to key and order a
// request by. ok is true, reason "", when it is. This is a sanity check on the host's own
// construction of meta, not a library invariant BeginRequest itself enforces (R26: Compute does no
// I/O and never rejects a request; a host decides what to do with a bad meta before calling in).
//
//   - RequestID empty (check "no_request_id"): BeginRequest still works — ThreadKey does not read
//     RequestID — but every warnChecks line and the host's own logs then have nothing to tell one
//     request from another on the same thread.
//   - Session empty (check "no_session"): a real bug, not just a missing label. ThreadKey is
//     ThreadKey(Session, thread), so every request a host builds with an empty Session, across
//     every real session that happens to share no session id, lands on the one shared "" thread
//     bucket — a different session's state leaks into this one's pricing.
//   - At the zero time.Time (check "no_at"): the request gap (meta.At.Sub(prev.At)) is then measured
//     from year 1, so phaseAndBoundary's clock reads the entry as having expired an impossible time
//     ago on every later request of the thread, even one a second later by wall-clock time.
//
// Model is deliberately not checked: "" means the host does not say (RequestMeta.Model's own doc,
// and docs/design.md §6.1), and the library already treats that as a real, intentional value
// (defaultWindow and compactionPoint both return their no-default zero for an empty Model) —
// rejecting it here would make a correct, documented input look like a host bug.
//
// There is no upper bound on At: a check against "too far in the future" would need a clock-skew
// tolerance this package does not otherwise define (every other tolerance here is in tokens or
// bytes, not wall-clock time), so one is not invented for this check alone.
func CheckRequestMeta(m RequestMeta) (ok bool, reason string) {
	switch {
	case m.RequestID == "":
		return false, MetaReasonNoRequestID
	case m.Session == "":
		return false, MetaReasonNoSession
	case m.At.IsZero():
		return false, MetaReasonNoAt
	}
	return true, ""
}
