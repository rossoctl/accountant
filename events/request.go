package events

import "github.com/rossoctl/accountant"

// Request is what the host gives for one request, after Compute, or after a failure with no Compute
// (docs/events/events.md §8).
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
	// UsagePresent is false when the response carried no usage at all (an upstream error, a denied
	// request): then the whole tokens.* group is absent, not a set of zeros (§6.7).
	UsagePresent bool

	// Result is nil when the host did not call Compute: acct.computed is false.
	Result *accountant.Result

	// Host holds the §6.2–§6.9.4 fields marked H, one sub-struct for each prefix.
	Host HostFacts

	// Extra holds declared host extras (§6.12); keys outside WithExtra's declarations are dropped.
	Extra map[string]any
}

// HostFacts has one sub-struct for each prefix of docs/events/events.md §6, so a host fills only the
// groups it has.
type HostFacts struct {
	Identity IdentityFacts // §6.2
	Route    RouteFacts    // §6.3

	Timing   TimingFacts   // §6.4
	Response ResponseFacts // §6.6
	Limits   LimitFacts    // §6.6.1

	// StructureIn and StructureOut are the H-sourced §6.5 pieces of the client and the forwarded body
	// (per-section tokens, tokens_basis, message shape). StructureOut does not apply when the request
	// was not forwarded.
	StructureIn, StructureOut StructureFacts
	Trigger                   TriggerFacts // §6.5.1
	// ToolDecls is tools.decl (§6.5.2); ToolDeclsKnown is tools.decl_known, true when the host parsed
	// the declarations (an empty ToolDecls with ToolDeclsKnown true means "no tools", not "unknown").
	ToolDecls      []ToolDecl
	ToolDeclsKnown bool

	Cost  CostFacts      // §6.7 H fields (tokens.output/.reasoning, cost.*)
	Cache CacheHostFacts // §6.8 H fields (cache.host_phase/.host_miss_reason, acct.estimate_held)
	Ops   OpsHostFacts   // §6.9 H fields (acct.ops[].marker_bytes and .call)

	// CG is the whole §6.9.1–§6.9.3 cg.* group. nil means the host has no engine: the group does not
	// apply (§6.9.1).
	CG *CGEngineFacts

	Plugins []PluginFact // §6.9.4

	// ConfigJSON is the canonical JSON of the engine config, for cg.engine.config_hash (§6.1): absent
	// ("") on a host with no engine. The module hashes it; the host never sends it in clear.
	ConfigJSON string
}
