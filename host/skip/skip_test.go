package skip

import "testing"

// TestReason pins the skip-reason decision and its order. The order is the single most important
// property (see Reason's doc comment), so the cases that prove one reason wins over a later one are
// as important as the single-reason cases.
func TestReason(t *testing.T) {
	for _, c := range []struct {
		name string
		in   Input
		want string
	}{
		// Single reasons.
		{"200 with session computes", Input{Status: 200, SessionID: "s1"}, ""},
		{"status 0 is not a rejection", Input{Status: 0, SessionID: "s1"}, ""},
		{"499 client-canceled", Input{Status: 499, SessionID: "s1"}, ReasonRejectedStatus},
		{"502 bad gateway", Input{Status: 502, SessionID: "s1"}, ReasonRejectedStatus},
		{"199 is a rejection", Input{Status: 199, SessionID: "s1"}, ReasonRejectedStatus},
		{"empty session", Input{Status: 200, SessionID: ""}, ReasonNoRecord},
		{"server-held history", Input{Status: 200, SessionID: "s1", ServerHeldHistory: true}, ReasonServerHeldHistory},
		{"unplaced deferral", Input{Status: 200, SessionID: "s1", UnplacedDeferral: true}, ReasonDeferralUnplaced},
		{"two rounds", Input{Status: 200, Rounds: 2, SessionID: "s1"}, "upstream_rounds=2"},
		{"three rounds", Input{Status: 200, Rounds: 3, SessionID: "s1"}, "upstream_rounds=3"},
		{"one round computes", Input{Status: 200, Rounds: 1, SessionID: "s1"}, ""},

		// Order: each reason wins over every reason the switch tests after it.
		{"no session wins over server-held", Input{Status: 200, SessionID: "", ServerHeldHistory: true}, ReasonNoRecord},
		{"no session wins over rejection", Input{Status: 502, SessionID: ""}, ReasonNoRecord},
		{"no session wins over deferral", Input{Status: 200, SessionID: "", UnplacedDeferral: true}, ReasonNoRecord},
		{"no session wins over rounds", Input{Status: 200, Rounds: 2, SessionID: ""}, ReasonNoRecord},
		{"server-held wins over rejection", Input{Status: 502, SessionID: "s1", ServerHeldHistory: true}, ReasonServerHeldHistory},
		{"server-held wins over deferral", Input{Status: 200, SessionID: "s1", ServerHeldHistory: true, UnplacedDeferral: true}, ReasonServerHeldHistory},
		{"server-held wins over rounds", Input{Status: 200, Rounds: 2, SessionID: "s1", ServerHeldHistory: true}, ReasonServerHeldHistory},
		{"rejection wins over deferral", Input{Status: 502, SessionID: "s1", UnplacedDeferral: true}, ReasonRejectedStatus},
		{"rejection wins over rounds", Input{Status: 502, Rounds: 2, SessionID: "s1"}, ReasonRejectedStatus},
		{"deferral wins over rounds", Input{Status: 200, Rounds: 2, SessionID: "s1", UnplacedDeferral: true}, ReasonDeferralUnplaced},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Reason(c.in); got != c.want {
				t.Errorf("Reason(%+v) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestRejected pins the standalone helper both hosts call outside Reason.
func TestRejected(t *testing.T) {
	for _, c := range []struct {
		status int
		want   bool
	}{
		{0, false},   // no provider reached
		{200, false}, // ok
		{204, false}, // ok, no content
		{299, false}, // top of 2xx
		{199, true},  // below 2xx
		{300, true},  // redirect
		{404, true},  // client error
		{499, true},  // client canceled
		{500, true},  // server error
	} {
		if got := Rejected(c.status); got != c.want {
			t.Errorf("Rejected(%d) = %v, want %v", c.status, got, c.want)
		}
	}
}

// TestServerHeldHistory ports a host's ServerHeldHistory cases: the three held-history
// forms are true, a plain body and an empty conversation are false.
func TestServerHeldHistory(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want bool
	}{
		{"plain input", `{"input":"x"}`, false},
		{"previous_response_id", `{"previous_response_id":"r1","input":"x"}`, true},
		{"conversation string", `{"conversation":"c1","input":"x"}`, true},
		{"conversation object", `{"conversation":{"id":"c1"},"input":"x"}`, true},
		{"empty conversation string", `{"conversation":"","input":"x"}`, false},
		{"null previous_response_id", `{"previous_response_id":null,"input":"x"}`, false},
		{"null conversation", `{"conversation":null,"input":"x"}`, false},
		{"item_reference input item", `{"input":[{"type":"item_reference","id":"i"}]}`, true},
		{"plain message input item", `{"input":[{"type":"message"}]}`, false},
		{"item_reference not first", `{"input":[{"type":"message"},{"type":"item_reference","id":"i"}]}`, true},
		{"empty body", `{}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ServerHeldHistory([]byte(c.body)); got != c.want {
				t.Errorf("ServerHeldHistory(%s) = %v, want %v", c.body, got, c.want)
			}
		})
	}
}
