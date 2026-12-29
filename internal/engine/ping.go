package engine

import "time"

// Ping is a keep-alive ping in the library's own terms, so the library does not import a host
// type. The host maps its own report onto this (wiring document, W4.6).
type Ping struct {
	Session, ThreadID, Model, Host string
	Usage                          CallUsage
	At                             time.Time // when the ping started
	Window                         time.Time // the start of the idle gap the ping served
	// TTL is the TTL the ping asked on its breakpoints (5m or 1h). 0 = not known.
	TTL time.Duration
	// PromptTokens is [ModelCall.PromptTokens] of the ping's own spend: the prompt size of the WHOLE
	// provider call the ping stands in for, when the host split that call's usage between the ping and a
	// later spend. 0 or below (0 is the default) means the ping is not a split: the size is the ping's own
	// Usage.
	PromptTokens int64
}

// PingFacts are what the thread's next real request needs in EntryFacts: LastPing, PingWindow,
// PingUsage and PingTTL. The host keeps the last one for each thread, passes it at that request's EndRequest, then
// clears it. With PingUsage set and PingRead nil, the library derives the extent the ping read
// (EntryFacts.PingUsage).
type PingFacts struct {
	LastPing   time.Time
	PingWindow string
	PingUsage  Usage
	PingTTL    time.Duration // the TTL the ping asked; 0 = not known (EntryFacts.PingTTL)
}

// Apply copies the facts into f. A ping that billed nothing leaves PingUsage nil.
func (p PingFacts) Apply(f *EntryFacts) {
	f.LastPing, f.PingWindow, f.PingUsage, f.PingTTL = p.LastPing, p.PingWindow, nil, p.PingTTL
	if p.PingUsage != (Usage{}) {
		u := p.PingUsage
		f.PingUsage = &u
	}
}

// PingOperator is PingOps's Operation.Operator: the keep-alive ping's spend. It has no host
// prefix, because the library sets it itself, not a host (contrast Operation.Operator's own doc,
// "a host-chosen name"). Exported so a host matches it against a computed result's own
// operations to recognize which one is the ping's spend, instead of hardcoding the literal.
const PingOperator = "keeper"

// pingThread gives the thread a ping is recorded on. The thread "" is the primary thread and
// becomes "main".
func pingThread(thread string) string {
	if thread == "" {
		return "main"
	}
	return thread
}

// PingWindowID gives the id of the keep-alive window that starts at start on thread: "ka:" + thread
// + ":" + start (RFC 3339, UTC). The thread "" becomes "main". This is the one rule for the id.
// PingOps uses it for the ChangeID and PingFacts.PingWindow, and a host uses it for a ping it does
// not send (for example a refused ping), so every id for one window is the same string. It does not
// check start: a zero start gives "ka:<thread>:0001-01-01T00:00:00Z", as PingOps does.
func PingWindowID(thread string, start time.Time) string {
	return "ka:" + pingThread(thread) + ":" + start.UTC().Format(time.RFC3339)
}

// PingOps turns a ping into a RequestOps with one spend, and returns the facts for the thread's
// next real request. Price the RequestOps with ComputeStandalone. The thread "" is the primary
// thread and becomes "main". The ChangeID is PingWindowID(thread, window start), and
// PingFacts.PingWindow is the same string, so the ping's cost and the rescue it earns land on one
// change (design §4.4).
func PingOps(p Ping, b Billing) (RequestOps, PingFacts) {
	id := pingThread(p.ThreadID)
	change := PingWindowID(p.ThreadID, p.Window)
	return RequestOps{
			Version: 1, // RequestOps.Version, the version of this input record. It is not RulesVersion.
			Session: p.Session,
			Thread:  Thread{ID: id},
			Model:   p.Model,
			At:      p.At,
			Billing: b,
			Ops: []Operation{{
				Kind:     KindSpend,
				Operator: PingOperator,
				ChangeID: change,
				Call:     &ModelCall{Host: p.Host, Model: p.Model, Usage: p.Usage, PromptTokens: p.PromptTokens},
			}},
		},
		PingFacts{LastPing: p.At, PingWindow: change, PingUsage: p.Usage.Usage, PingTTL: p.TTL}
}
