package engine

// Result is the output of Compute (§6.3).
type Result struct {
	Version int
	Ops     []PricedOp // one for each input operation, same order: the reported ones, then the active ones applied again
	// CacheEffects are the breaks, rescues and breakpoint changes the library found. The library
	// writes them and a host never reports one, so they have no input form (§4.2 rule 4).
	CacheEffects []CacheEffect
	Interaction  TierTokens // §6.2: on a rescued request; attributed to nobody
	Unpriced     []Unpriced // with a machine-stable reason
	Checks       []CheckFailure
	Boundary     *Position  // the B* used; nil when unknown
	Recomputed   bool       // another request replaced the ThreadState first (R53, §6.1)
	Phase        CachePhase // the cache phase it used (§5.2); for the host's own checks, never an input
	// InteractionCaused is the other side of Interaction, as Caused is for Saved. Interaction is the
	// tokens the client body would have billed cold (write). InteractionCaused is what the ops
	// already book for them (read). The host prices Interaction minus InteractionCaused.
	InteractionCaused TierTokens
	// Compaction is set when the host reported a client compaction on this request
	// (RequestMeta.Compaction). It is a record for the host, which closes its own epoch on it. It
	// changes no figure.
	Compaction *CompactionRecord
	// BaselineCompaction says how the compaction point of the baseline applied to this request (R58). nil
	// when no point applies: the host gave no RequestMeta.Window and no CompactionPoint, and the model has no
	// default window. It is set on a request that is not priced too, with the stored cut, Fired false and
	// NotBooked 0.
	BaselineCompaction *BaselineCompaction
	// StorageTokens is the tokens this request wrote into a cache that the provider bills by storage
	// (Provider.StorageBilled). 0 when storage is not billed or nothing was priced. The host prices
	// the hours; the library does not know how long the cache is kept.
	StorageTokens int
	// ActiveOps is the count of rewrite and setting operations still active in the thread's state
	// after this request (§4.6). It includes an observe-mode (DryRun) change. A count that keeps rising while the thread adds no new changes shows
	// a change that did not end (accountant#70).
	ActiveOps int
	// OldestActiveTurns is the count of requests since the oldest active operation entered the state:
	// 0 when it entered on this request, and 0 when nothing is active. It counts requests that Compute
	// stored. A DryRun change ages from the request on which it entered, and a switch to enforce does
	// not start the age again. When another request of the thread stored its Compute first
	// (Recomputed), the request that reported the change can get 1. After a Restore of a snapshot that
	// has no record (older than this field), the count starts again at the Restore. Results that do
	// not read the thread state (end_request_missing, ComputeStandalone) give 0 for both fields. A change that stays for the whole session is normal, so this value
	// alone is not a sign of an error: read it with ActiveOps.
	OldestActiveTurns int
	// MessageTokens is the size of the messages section of the client body, in tokens, by the library's
	// own measure (the byte ratio of this request). It is the size that [Withhold] tests the saved
	// message tokens against (§6.7). The tool declarations and the system are not in it. 0 when nothing
	// was priced (no usage, or a usage that failed a check).
	MessageTokens int
	// Ratio is the request ratio that priced this result (§5.3). A host converts the bytes of a text it
	// removed with it, and stores [Ratio.Text] and [Ratio.Capped]. nil in two cases: nothing was priced (no usage, or
	// a usage that failed a check), or the request was priced but its ratio is not in range ([Ratio.InRange]): no text
	// bytes, or a count above the bound of a Ratio. MessageTokens can be above 0 while Ratio is nil.
	//
	// Not marshaled: a Ratio holds only unexported fields, so JSON would show an empty object and change the digest
	// of every stored Result. A host stores [Ratio.Text] and [Ratio.Capped], and rebuilds it with [RatioFromText].
	Ratio *Ratio `json:"-"`
}

// CompactionRecord is what the library recorded for a client compaction.
type CompactionRecord struct {
	Trigger CompactionTrigger
	// Ended holds the ChangeID of each change that ended on this request, in pipeline order. A change
	// that was already over is not listed. It can be empty: a compaction before any change.
	Ended []string
}

// BaselineCompaction is the record of the baseline's compaction point on one request (R58).
type BaselineCompaction struct {
	// Point is the compaction point in tokens that applied: the lower of the host's CompactionPoint and
	// Window, whichever the host gave, else the default window of the model.
	Point int
	// Fired is true on the request where the baseline reached the point and compacted.
	Fired bool
	// At is the last client position that the baseline has summarized. nil when the baseline has not
	// compacted yet. A saved span that starts at or before it books no saving.
	At *Position
	// NotBooked is the tokens of saving that this request left out because the span lies in the
	// summarized part, by the byte ratio of the request.
	NotBooked int
}

// Unpriced names an operation the library did not price and why.
type Unpriced struct {
	OpID   string
	Reason string // "unknown_kind", "negative_size", "operator_not_allowed", "penalty_unknown", ...
}

// The names of the checks in CheckFailure.Check (§6.5). A host that switches on a check uses these.
// The five that equal a Reason are the same string by design (§6.5: the check name equals the reason).
const (
	CheckSum          = "sum"
	CheckUniqueChange = "unique_change"
	CheckSpans        = "spans"
	CheckConservation = "conservation"
	CheckSharedWarm   = "shared_warm"
	CheckBadUsage     = ReasonBadUsage
	CheckRatioRange   = ReasonRatioRange
	CheckBreakpoints  = ReasonBreakpoints
	CheckMediaUnseen  = ReasonMediaUnseen
	CheckMediaTokens  = ReasonMediaTokens
	CheckSizeTokens   = "size_tokens"
	CheckSizeRange    = ReasonSizeRange
	CheckOpaqueTokens = "opaque_tokens"
)

// The units of CheckFailure.Unit.
const (
	UnitBytes  = "bytes"
	UnitTokens = "tokens"
)

// CheckFailure is a failed check (§6.5). A failure does not stop pricing, except size_range, which unprices the one operation (§6.5, check 13).
//
// The number fields hold the numbers behind the failure, so a host never parses Detail
// (docs/events/events.md §6.8.1). A number is nil when the check has no such number; 0 is a real
// value. Want and Got have the same unit, Unit(), so Want - Got always has a meaning.
type CheckFailure struct {
	Check    string // one of the Check constants
	Operator string // "" when the check is not about one operator
	Detail   string // numbers only, no content; built from the fields below, with some numbers they do not hold

	Section Section // set for sum and shared_warm only; "" for every other check
	Index   *int    // the position, when the check is about one position (shared_warm)

	Want, WantAfter *int // what the bodies or the bill show; the After value for a check with a before and an after side
	Got, GotAfter   *int // what the operations claim
	// Claims is set for sum only: the number of spans of applied operations in Section. Got is the net
	// of their bytes, so claims that cancel give Got 0. Claims 0 means no applied operation claims the
	// section: only a change that no operation reported moved its bytes.
	Claims *int

	Limit, LimitAfter   *int     // size_range only: the size limit before (after), in bytes
	Tokens, TokensAfter *int     // size_tokens only: the tokens of the span or operation that failed, before (after); only the side that failed is set
	Bytes, BytesAfter   *int     // size_tokens only: its bytes, the same side
	RatioMin, RatioMax  *float64 // size_tokens only: tokens / bytes must be at most RatioMax, and tokens / text bytes (bytes less media and opaque bytes) at least RatioMin
}

// Unit is the unit of Want, Got and Limit: UnitBytes, UnitTokens, or "" for a check that has no
// Want and Got. It depends only on Check, so no host keeps a table of its own.
func (c CheckFailure) Unit() string {
	switch c.Check {
	case CheckSum, CheckSpans, CheckSizeRange:
		return UnitBytes
	case CheckConservation, CheckMediaTokens, CheckOpaqueTokens:
		return UnitTokens
	}
	return ""
}

// Fatal reports whether this failure means the list of operations or their attribution is wrong:
// sum, unique_change and spans. The figures of such a request follow whichever operation comes
// first, or add up to bytes the bodies do not hold, so a host must not show them as measured.
// Every other check is informational. The library decides this in one place, so a new fatal check
// gates every host and no host keeps a list of its own.
func (c CheckFailure) Fatal() bool {
	switch c.Check {
	case CheckSum, CheckUniqueChange, CheckSpans:
		return true
	}
	return false
}

// Reliable reports whether no check of the Result is Fatal. An unreliable Result still has
// figures, but they come from a wrong list of operations.
func (r Result) Reliable() bool {
	for _, c := range r.Checks {
		if c.Fatal() {
			return false
		}
	}
	return true
}

// PricedOp is one operation in tokens for each tier.
type PricedOp struct {
	OpID     string
	Kind     Kind // copied from the operation: rewrite, spend or setting
	Operator string
	ChangeID string
	DryRun   bool
	Saved    TierTokens // tokens the provider did not bill, by tier; never negative
	Caused   TierTokens // tokens the provider billed because of this operation; never negative
	// SavedMessages and CausedMessages are the size of the spans in the messages section, counted at the
	// request's text ratio, as MessageTokens is, and opaque bytes at the body's own price. They use no host
	// count (Size.Tokens, Size.OpaqueTokens), so they can differ from the messages part of Saved and Caused.
	// The tier split of CausedMessages can differ from Caused too (Caused books CacheRead for content the
	// previous request cached). Only the sum is meaningful: the bound uses it. A removed tool declaration
	// is in neither.
	// [Withhold] compares them with MessageTokens, so a request that removes many tool declarations is not
	// withheld for their size, and dense content is not withheld for its density (§6.7).
	SavedMessages  TierTokens
	CausedMessages TierTokens
	Call           *ModelCall // spend only: copied from the operation, for the host to price
	Estimated      bool
}

// TierTokens is a token count for each billing tier.
type TierTokens struct {
	Input        int `json:"input,omitempty"`
	CacheWrite5m int `json:"cacheWrite5m,omitempty"`
	CacheWrite1h int `json:"cacheWrite1h,omitempty"`
	CacheRead    int `json:"cacheRead,omitempty"`
}

// Add returns t plus o, tier by tier. Use it, not a copy of the four fields, so a new tier is
// counted by every host that adds tokens.
func (t TierTokens) Add(o TierTokens) TierTokens {
	return TierTokens{Input: t.Input + o.Input, CacheWrite5m: t.CacheWrite5m + o.CacheWrite5m,
		CacheWrite1h: t.CacheWrite1h + o.CacheWrite1h, CacheRead: t.CacheRead + o.CacheRead}
}

// Sub returns t minus o, tier by tier. The result can be negative.
func (t TierTokens) Sub(o TierTokens) TierTokens {
	return TierTokens{Input: t.Input - o.Input, CacheWrite5m: t.CacheWrite5m - o.CacheWrite5m,
		CacheWrite1h: t.CacheWrite1h - o.CacheWrite1h, CacheRead: t.CacheRead - o.CacheRead}
}

// IsZero reports whether every tier is 0.
func (t TierTokens) IsZero() bool { return t == TierTokens{} }

// CacheEffectKind says what a CacheEffect is. The host needs it to settle the effect: a break goes to
// the change that caused it, a rescue goes to the keeper by its window.
type CacheEffectKind string

const (
	EffectBreak       CacheEffectKind = "break"       // a prefix the provider read is written again: a cost
	EffectRescue      CacheEffectKind = "rescue"      // a keep-alive ping kept an entry alive: write becomes read
	EffectTTLPremium  CacheEffectKind = "ttlPremium"  // a breakpoint TTL change, cost leg: on every request that writes the head at 1h
	EffectTTLRescue   CacheEffectKind = "ttlRescue"   // a breakpoint TTL change, read leg: a request reads the 1h entry after the 5m TTL
	EffectMarkPremium CacheEffectKind = "markPremium" // a breakpoint the host added: the new tail is written, not billed as input
	EffectMarkPayback CacheEffectKind = "markPayback" // the next request reads what a host-added breakpoint wrote: input becomes read
)

// CacheEffect is a change in how the provider bills content that is already there (§4.4). It
// changes no content. It is part of the output only: the library finds it by comparing requests
// (§5), so no operator reports one and the input type has no form for it.
type CacheEffect struct {
	// ID is unique inside the Result: "ce:" + a number.
	ID   string          `json:"id"`
	Kind CacheEffectKind `json:"kind"`
	// ChangeID is the change that caused a break, the keep-alive window of a rescue, or the head
	// entry of a TTL leg. Empty on a break that nobody caused (R31).
	ChangeID string `json:"changeId,omitempty"`
	// From and To are the ends of the prefix range the effect covers. A nil From is the start of the
	// prompt; a nil To is the end of the body. For a break, From is the end of what the provider
	// still read and To is B* (§6.2).
	From *Position `json:"from,omitempty"`
	To   *Position `json:"to,omitempty"`
	// TTL is the lifetime of the entry the effect is about, "5m" or "1h". Set on the TTL kinds.
	TTL string `json:"ttl,omitempty"`
	// Cause says why a break nobody reported happened, when the library can tell. Empty when it
	// cannot: an entry lost early has no visible reason. It changes no figure.
	Cause     CacheEffectCause `json:"cause,omitempty"`
	Saved     TierTokens       `json:"saved"`
	Caused    TierTokens       `json:"caused"`
	Estimated bool             `json:"estimated,omitempty"`
	// InBaseline marks a break that the client body would have had too: a client edit, an expiry,
	// an entry lost early (§5.2 rows 2, 4 and 5), or a model change that no setting operation
	// explains (rows 1, 3 and 4, case 3 of "A model change", accountant#69). It is on the record, but it is not part of the
	// bill difference (§6.3), so a host does not count it. A break that an ended change left behind
	// has no ChangeID and is not InBaseline: it counts.
	InBaseline bool `json:"inBaseline,omitempty"`
}

// Net is the effect as one signed flow of tokens: Saved minus Caused, tier by tier. A host prices
// it with its rates and gets the dollar value of the effect with its sign: a break (a cost), a
// markPremium and a ttlPremium come out negative; a rescue, a markPayback and a ttlRescue
// positive. The host does not need the sign rule for each kind. A host that sums Net over a Result
// skips an effect with InBaseline set: the client body would have had that break too, so it is not
// part of the bill difference (design §5.2, §6.3).
func (e CacheEffect) Net() TierTokens { return e.Saved.Sub(e.Caused) }

// CacheEffectCause is the reason the library can give for a break that no operation reported.
type CacheEffectCause string

// CauseModelChanged: this request names a different model from the thread's previous one, or the
// same model but a different RequestMeta.CacheScope (for example the host's request failed over to
// another endpoint of the same model), and the provider keeps a separate cache for each one, so
// nothing was read. Nobody reported the change, so the break has no ChangeID (R50 says the library
// does not price the change itself).
const CauseModelChanged CacheEffectCause = "model_changed"
