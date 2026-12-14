package engine

import "testing"

func TestCheckRequestMetaAcceptsAWellFormedMeta(t *testing.T) {
	m := RequestMeta{RequestID: "r1", Session: "s1", At: t0, Model: "claude-sonnet-4-5"}
	if ok, reason := CheckRequestMeta(m); !ok || reason != "" {
		t.Fatalf("CheckRequestMeta(%+v) = %v, %q, want true, \"\"", m, ok, reason)
	}
}

func TestCheckRequestMetaAcceptsAnEmptyModel(t *testing.T) {
	// "" means the host does not say (RequestMeta's own doc); this is not a host bug.
	m := RequestMeta{RequestID: "r1", Session: "s1", At: t0}
	if ok, reason := CheckRequestMeta(m); !ok || reason != "" {
		t.Fatalf("CheckRequestMeta(%+v) = %v, %q, want true, \"\" (empty Model is valid)", m, ok, reason)
	}
}

func TestCheckRequestMetaRejectsAnEmptyRequestID(t *testing.T) {
	m := RequestMeta{Session: "s1", At: t0}
	if ok, reason := CheckRequestMeta(m); ok || reason != MetaReasonNoRequestID {
		t.Fatalf("CheckRequestMeta(%+v) = %v, %q, want false, %q", m, ok, reason, MetaReasonNoRequestID)
	}
}

func TestCheckRequestMetaRejectsAnEmptySession(t *testing.T) {
	m := RequestMeta{RequestID: "r1", At: t0}
	if ok, reason := CheckRequestMeta(m); ok || reason != MetaReasonNoSession {
		t.Fatalf("CheckRequestMeta(%+v) = %v, %q, want false, %q", m, ok, reason, MetaReasonNoSession)
	}
}

func TestCheckRequestMetaRejectsAZeroAt(t *testing.T) {
	m := RequestMeta{RequestID: "r1", Session: "s1"}
	if ok, reason := CheckRequestMeta(m); ok || reason != MetaReasonNoAt {
		t.Fatalf("CheckRequestMeta(%+v) = %v, %q, want false, %q", m, ok, reason, MetaReasonNoAt)
	}
}

// Order matters only in that the check returns on the first failure; with several fields empty, the
// reason is whichever field this test asserts is checked first (RequestID).
func TestCheckRequestMetaReportsTheFirstFailure(t *testing.T) {
	m := RequestMeta{}
	if ok, reason := CheckRequestMeta(m); ok || reason != MetaReasonNoRequestID {
		t.Fatalf("CheckRequestMeta(%+v) = %v, %q, want false, %q", m, ok, reason, MetaReasonNoRequestID)
	}
}
