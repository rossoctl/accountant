package events

import "github.com/rossoctl/accountant"

// Request is what the host gives for one request, after Compute, or after a failure with no Compute
// (docs/events/events.md §8). Field encoding into attributes is follow-up work (accountant#85): today
// Emitter.Request reads only what the envelope needs.
type Request struct {
	Meta                accountant.RequestMeta
	Thread              accountant.Thread
	Client              accountant.Body // body.in
	Forwarded           accountant.Body // body.out
	ClientBP, ForwardBP []accountant.Breakpoint
	Facts               accountant.EntryFacts

	// Ops are the inputs, for §6.9 sizes and positions, matched to PricedOp.OpID. An empty or repeated
	// ID matches nothing: those fields stay absent.
	Ops []accountant.Operation

	Usage accountant.Usage

	// Result is nil when the host did not call Compute: acct.computed is false.
	Result *accountant.Result

	// Host holds the §6.2–§6.9.4 fields marked H, one sub-struct for each prefix.
	Host HostFacts

	// Extra holds declared host extras (§6.12); keys outside WithExtra's declarations are dropped.
	Extra map[string]any
}

// HostFacts has one sub-struct for each prefix of docs/events/events.md §6, so a host fills only the
// groups it has. The sub-structs are added as each group's encoding lands (accountant#85); this
// scaffold declares the type with no fields yet.
type HostFacts struct{}
