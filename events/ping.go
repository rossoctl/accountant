package events

import "github.com/rossoctl/accountant"

// Ping is one keep-alive decision (docs/events/events.md §8, §6.10).
type Ping struct {
	// Ping is as for PingOps. A refused ping fills Session, ThreadID, Model and Host too; only Usage
	// stays zero.
	Ping accountant.Ping

	// Window is the keep-alive window id: accountant.PingWindowID(thread, window start), the same id
	// PingOps puts in PingFacts.PingWindow. The module hashes it.
	Window string

	// ParentThreadID is thread.parent for this ping (§6.2): the thread this one was forked from, "" if
	// none. accountant.Ping carries no parent (it is the library's own, generic type, used by PingOps
	// too, which has no need for it), so the host gives it here when it has one. The module hashes it
	// the same way as a request's thread.parent.
	ParentThreadID string

	// CallID is the host's id of the committed call this ping stands in for (that call's Call.ID), ""
	// for a plain ping. With WithKeepAliveCalls, Call.ID of the converted accountant.call carries this
	// value, so call.id = id_hash("call", CallID): a later rewrite's applied_call (OpsHostFacts.AppliedCalls)
	// then joins this ping's own event, instead of naming a call with no event.
	CallID string

	// Host holds the §6.10 fields marked H, the §6.2 identity (without request_hash and thread.turn,
	// which a ping does not carry), and the config JSON for cg.engine.config_hash.
	Host PingHostFacts

	// Extra holds declared host extras (§6.12); keys outside WithExtra's declarations are dropped.
	Extra map[string]any
}

// PingHostFacts holds everything a host gives for one accountant.ping event beyond the envelope.
type PingHostFacts struct {
	// Identity is the §6.2 identity fields (without request_hash and thread.turn, which a ping does not
	// carry; Emitter.Ping passes "" / nil for those regardless of ThreadTurn's value here).
	Identity IdentityFacts
	Fields   PingHostFields // §6.10 cg.ping.* fields

	// ConfigJSON is the canonical JSON of the engine config, for cg.engine.config_hash (§6.1): absent
	// ("") on a host with no engine. The module hashes it; the host never sends it in clear.
	ConfigJSON string
}
