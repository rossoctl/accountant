package events

import "github.com/rossoctl/accountant"

// Ping is one keep-alive decision (docs/events/events.md §8, §6.10). Field encoding into attributes is
// follow-up work (accountant#85).
type Ping struct {
	// Ping is as for PingOps. A refused ping fills Session, ThreadID, Model and Host too; only Usage
	// stays zero.
	Ping accountant.Ping

	// Window is the keep-alive window id: accountant.PingWindowID(thread, window start), the same id
	// PingOps puts in PingFacts.PingWindow. The module hashes it.
	Window string

	// Host holds the §6.10 fields marked H, and the config JSON for cg.engine.config_hash.
	Host PingHostFacts

	// Extra holds declared host extras (§6.12); keys outside WithExtra's declarations are dropped.
	Extra map[string]any
}

// PingHostFacts holds the §6.10 fields marked H. The sub-fields are added as that group's encoding lands
// (accountant#85); this scaffold declares the type with no fields yet.
type PingHostFacts struct{}
