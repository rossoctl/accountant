package events

import (
	"testing"
	"time"
)

func TestBuildHostFactsFillsIdentityRouteAndResponse(t *testing.T) {
	got := BuildHostFacts(RouteInput{
		Tenant: "acme", Project: "proj1",
		Provider: "anthropic", ModelRequested: "claude-3",
		ClientName: "claude-code", ClientVersion: "2.1.0",
	}, ResponseInput{Status: 200}, TimingPoints{})

	if got.Identity.TenantHash != "acme" || got.Identity.ProjectHash != "proj1" {
		t.Errorf("Identity = %+v, want Tenant/Project passed through raw", got.Identity)
	}
	if got.Route.Provider != "anthropic" || got.Route.ModelRequested != "claude-3" ||
		got.Route.ClientName != "claude-code" || got.Route.ClientVersion != "2.1.0" {
		t.Errorf("Route = %+v, want the given provider/model/client fields", got.Route)
	}
	if got.Response.Status != 200 {
		t.Errorf("Response.Status = %d, want 200", got.Response.Status)
	}
	if got.Response.ErrorKind != nil {
		t.Errorf("Response.ErrorKind = %q, want nil (absent, E4)", *got.Response.ErrorKind)
	}
}

func TestResponseFromInput(t *testing.T) {
	yes := true
	cases := []struct {
		name         string
		in           ResponseInput
		wantKind     string // "" is absent
		wantStop     string // "" is absent
		wantBuffered *bool
	}{
		{"plain ok", ResponseInput{Status: 200}, "", "", nil},
		{"failure", ResponseInput{Status: 502, Failure: FailureUpstreamRefused}, "upstream_refused", "", nil},
		{"status only", ResponseInput{Status: 429}, "rate_limited", "", nil},
		{"stop reason", ResponseInput{Status: 200, StopReason: "end_turn"}, "", "end_turn", nil},
		{"sse buffered", ResponseInput{Status: 200, SSEBuffered: &yes}, "", "", &yes},
		{"unknown failure", ResponseInput{Status: 502, Failure: "dial_failed"}, "other", "", nil},
	}
	for _, c := range cases {
		got := ResponseFromInput(c.in)
		if got.Status != c.in.Status {
			t.Errorf("%s: Status = %d, want %d", c.name, got.Status, c.in.Status)
		}
		if s := strOrEmpty(got.ErrorKind); s != c.wantKind || (c.wantKind == "") != (got.ErrorKind == nil) {
			t.Errorf("%s: ErrorKind = %v, want %q", c.name, got.ErrorKind, c.wantKind)
		}
		if s := strOrEmpty(got.StopReason); s != c.wantStop || (c.wantStop == "") != (got.StopReason == nil) {
			t.Errorf("%s: StopReason = %v, want %q", c.name, got.StopReason, c.wantStop)
		}
		if (got.SSEBuffered == nil) != (c.wantBuffered == nil) || (got.SSEBuffered != nil && *got.SSEBuffered != *c.wantBuffered) {
			t.Errorf("%s: SSEBuffered = %v, want %v", c.name, got.SSEBuffered, c.wantBuffered)
		}
	}
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestTimingFromPointsAnchorPairs(t *testing.T) {
	base := time.UnixMilli(1_000_000)
	got := TimingFromPoints(TimingPoints{
		Start:           base,
		LastRequestByte: base.Add(10 * time.Millisecond),
		Forward:         base.Add(15 * time.Millisecond),
		FirstByte:       base.Add(50 * time.Millisecond),
		FirstToken:      base.Add(60 * time.Millisecond),
		End:             base.Add(100 * time.Millisecond),
		Connect:         20 * time.Millisecond,
	})
	checks := []struct {
		name string
		got  *int
		want int
	}{
		{"PipelineMS (last request byte to forward)", got.PipelineMS, 5},
		{"TTFBMS (forward to first byte)", got.TTFBMS, 35},
		{"FirstTokenMS (forward to first token)", got.FirstTokenMS, 45},
		{"ResponseEndMS (forward to end)", got.ResponseEndMS, 85},
		{"ConnectMS", got.ConnectMS, 20},
	}
	for _, c := range checks {
		if c.got == nil || *c.got != c.want {
			t.Errorf("%s = %v, want %d", c.name, c.got, c.want)
		}
	}
	if got.BodyReadMS != 10 {
		t.Errorf("BodyReadMS = %d, want 10", got.BodyReadMS)
	}
	if got.TotalMS != 100 {
		t.Errorf("TotalMS = %d, want 100", got.TotalMS)
	}
	if got.TZOffsetMin != nil || got.CGEngineMS != nil {
		t.Errorf("TZOffsetMin/CGEngineMS = %v/%v, want nil (the host sets them)", got.TZOffsetMin, got.CGEngineMS)
	}
}

func TestTimingFromPointsConnectAbsentWhenReused(t *testing.T) {
	got := TimingFromPoints(TimingPoints{Connect: 20 * time.Millisecond, ConnectReused: true})
	if got.ConnectMS != nil {
		t.Errorf("ConnectMS = %v, want nil (pooled connection)", *got.ConnectMS)
	}
}

func TestTimingFromPointsBufferedBody(t *testing.T) {
	// A host that reads the whole body before its clock starts sets LastRequestByte to Start.
	base := time.UnixMilli(1_000_000)
	got := TimingFromPoints(TimingPoints{Start: base, LastRequestByte: base, Forward: base.Add(7 * time.Millisecond), End: base.Add(9 * time.Millisecond)})
	if got.BodyReadMS != 0 || got.PipelineMS == nil || *got.PipelineMS != 7 {
		t.Errorf("BodyReadMS = %d, PipelineMS = %v, want 0 and 7", got.BodyReadMS, got.PipelineMS)
	}
}

func TestTimingFromPointsOptionalFieldsAbsentWhenPointsMissing(t *testing.T) {
	// A denied request is never forwarded: only Start and End exist.
	base := time.UnixMilli(1_000_000)
	got := TimingFromPoints(TimingPoints{Start: base, End: base.Add(5 * time.Millisecond)})
	for name, p := range map[string]*int{
		"PipelineMS": got.PipelineMS, "TTFBMS": got.TTFBMS, "FirstTokenMS": got.FirstTokenMS,
		"ResponseEndMS": got.ResponseEndMS, "ConnectMS": got.ConnectMS,
	} {
		if p != nil {
			t.Errorf("%s = %d, want nil (never forwarded)", name, *p)
		}
	}
	if got.BodyReadMS != 0 {
		t.Errorf("BodyReadMS = %d, want 0 (no last-request-byte point; plain int, so 0, not absent)", got.BodyReadMS)
	}
	if got.TotalMS != 5 {
		t.Errorf("TotalMS = %d, want 5", got.TotalMS)
	}
}
