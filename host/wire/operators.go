package wire

// The operator components EnvelopeOps books by default. Each is a bare component name, with no host
// prefix: EnvelopeOps puts the host's own operator prefix in front of it (see EnvelopeOps). A host
// reads these to match an envelope op's operator, and the engine keys the 1h relabel on OpHeadTTL's
// own ChangeID prefix "headttl:" (design §4.4).
//
// The injector operators a host once hardcoded here (an added tool declaration an "expand" or
// "adjudicate" injector owns) do NOT live in this package: a host names them through the Owner
// callback instead, so this package imports no injector. A host's own operator prefix is not here
// either, because it names the host; the host passes it to EnvelopeOps.
const (
	// OpHeadTTL is the relabel of a cache mark to the one-hour tier, in place. It is its own
	// operation so the engine can book the 1h premium; the engine finds it by the ChangeID prefix
	// "headttl:" (design §4.4), not by this component name.
	OpHeadTTL = "headttl"
	// OpToolSchema is the default attribution of a tool declaration rewritten in place, or added
	// with no Owner match: the host component that rewrites tool schemas.
	OpToolSchema = "toolschema"
	// OpToolFilter is the default attribution of a tool declaration removed, or a system block
	// rewritten in place: the host component that drops a declaration or a listing.
	OpToolFilter = "toolfilter"
)
