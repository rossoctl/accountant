package engine

import (
	"slices"
	"time"
)

// RequestOps is the operations of one request, or of one call made outside a request.
type RequestOps struct {
	Version   int               `json:"version"`
	RequestID string            `json:"requestId"`
	Session   string            `json:"session"`
	Thread    Thread            `json:"thread"`
	Model     string            `json:"model,omitempty"`  // the model the request was sent for
	Params    map[string]string `json:"params,omitempty"` // other settings that change the cost: effort, thinking, max_output, ...
	At        time.Time         `json:"at"`
	// Billing prices every operation of the request, a spend included (R41, R42).
	Billing Billing `json:"billing"`
	// Ops is in-process only: input to Compute for this request, never recorded (R20).
	Ops []Operation `json:"ops"` // in pipeline order
}

// modelID is the string that identifies the model in a comparison: ModelKey when the host gave one,
// else Model as written.
func (m RequestMeta) modelID() string {
	if m.ModelKey != "" {
		return m.ModelKey
	}
	return m.Model
}

// cacheID is the pair that identifies the provider cache this request would read: CacheScope and
// modelID. Two requests share a provider cache only when both parts match (R18, accountant#262
// follow-up): a request fails over to another endpoint of the same model, or a thread forks onto
// one, and reads no entry the other endpoint wrote, even though the model is the same.
func (m RequestMeta) cacheID() (scope, model string) { return m.CacheScope, m.modelID() }

// cacheScopesDiffer reports whether a and b name different, non-empty provider caches. An empty
// scope on either side never counts as a difference on its own: "" means the host does not say, so
// the comparison falls back to today's behavior of comparing the model alone (R18, accountant#262
// follow-up) -- the same "unknown only lowers a saving" rule the model id comparison itself already
// follows one level up (modelChangeBreak returns false outright when either model id is unknown).
// host/record/siblingstore.go has its own unexported copy of this exact rule, because the engine
// cannot export it without adding a new public name for a host to use just once; keep the two
// comments in step.
func cacheScopesDiffer(a, b string) bool { return a != "" && b != "" && a != b }

// RequestMeta is what the host knows about the request before the pass: the fields of RequestOps
// that are not operations.
type RequestMeta struct {
	RequestID string `json:"requestId"`
	Session   string `json:"session"`
	// Model is the model the request was sent for. Empty means the host does not say: a real,
	// intentional value, not a missing one. defaultWindow and compactionPoint both return their
	// no-default zero for an empty Model, so a request with none still prices correctly.
	Model string `json:"model,omitempty"`
	// ModelKey names the model apart from the spelling of its id. Two ids with the same ModelKey are one
	// model: a dated id (claude-sonnet-4-5-20250929), an alias (claude-sonnet-4-5) and a vendor prefix
	// (aws/..., anthropic/...) of one model share a key. The library compares ModelKey, so a change of
	// spelling is not reported as a model change. Empty = compare Model as written.
	ModelKey string `json:"modelKey,omitempty"`
	// CacheScope names the provider cache that this request reads, for example the upstream endpoint
	// a gateway chose. Two requests with different non-empty CacheScope never share a cache, even
	// when their model (or ModelKey) is the same: a thread that fails over from one endpoint to
	// another, or a fork seeded on a different one, gets a real cache miss there, not a false
	// warm hit. Empty means the host does not say: today's behavior, where only the model decides.
	// The library never reads a provider name out of this field: it is an opaque string the host
	// chooses, compared for equality only.
	CacheScope string            `json:"cacheScope,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
	At         time.Time         `json:"at"`
	Billing    Billing           `json:"billing"`
	// Compaction is the host's verdict that this request is the first one after a client compaction.
	// The library cannot tell a compaction from another client edit: both end the changes at or after
	// the first difference (§4.3). Empty means the host says nothing. The library records the verdict
	// in Result.Compaction and never reads it for pricing.
	Compaction CompactionTrigger `json:"compaction,omitempty"`
	// Window is the model's context window in tokens: the most that a prompt can hold. The client cannot
	// send a body above it, so the baseline compacts when it reaches it (R58). 0 means the host does not
	// say: the library then uses its default window for the model, and none for a model it does not list.
	Window int `json:"window,omitempty"`
	// CompactionPoint is the token count at which the client compacts its own body, when the host knows it
	// and it is not the window (for example, 95% of the window). It is used instead of Window. When both are
	// set, the lower one applies. 0 means the host does not say. A value of the host replaces the default
	// window of the model. With no value and no default, the baseline never compacts (R58).
	CompactionPoint int `json:"compactionPoint,omitempty"`
}

// CompactionTrigger says how a client compaction started, as the host knows it.
type CompactionTrigger string

const (
	CompactionManual  CompactionTrigger = "manual"  // the user ran /compact
	CompactionAuto    CompactionTrigger = "auto"    // the client compacted by itself
	CompactionUnknown CompactionTrigger = "unknown" // the host saw a compaction and cannot tell which
)

// Billing is a fact the host reads from the request's credential, not a price.
type Billing struct {
	Mode BillingMode `json:"mode"`
	// Rule is the Name of the [BillingRule], or of one of [BillingFrom]'s own fixed rules, that
	// decided Mode. Empty only when Billing is the caller's own zero value, never after a
	// [BillingClassifier] or [BillingFrom] call.
	Rule string `json:"rule,omitempty"`
}

// ModelCall is one upstream call an operator or the keeper made. The host's model client fills it
// from the call's own response, so the usage is what the provider billed.
type ModelCall struct {
	Host     string            `json:"host,omitempty"`
	Model    string            `json:"model"`
	Params   map[string]string `json:"params,omitempty"`   // the call's own settings: effort, thinking, ...
	Usage    CallUsage         `json:"usage"`              // everything the call's response bills, as billed
	Detached bool              `json:"detached,omitempty"` // finished after the request it served was answered
	// PromptTokens is the prompt size of the provider request this call was billed in: Input + CacheRead +
	// CacheWrite of the WHOLE call the provider billed, not of this call's own Usage alone. A host that
	// splits one provider call into more than one ledger entry (for example a keep-alive ping and a spend)
	// sets it on each part to the whole call's size, so the rate tier the pricer picks for each part is the
	// one the provider actually billed at, not the smaller size of the part alone. 0 or below (0 is the default) means
	// the call was not split: the size is Usage.Input + Usage.CacheRead + Usage.CacheWrite, as before.
	PromptTokens int64 `json:"promptTokens,omitempty"`
}

// CallUsage is the whole bill of one call, as its response states it. CostUSD is a fact the
// provider or gateway reported, not a rate of ours (R1, R49).
type CallUsage struct {
	Usage           // input, cache read, cache write (and its 1h part)
	Output  int     `json:"output,omitempty"`  // output tokens, including reasoning or thinking tokens
	CostUSD float64 `json:"costUSD,omitempty"` // the cost the response stated; 0 when it stated none
}

// Usage is the provider's billed prompt usage. CacheWrite1h is the part of CacheWrite billed at
// the one-hour rate, never an addition to it.
type Usage struct {
	Input        int `json:"input"`
	CacheRead    int `json:"cacheRead"`
	CacheWrite   int `json:"cacheWrite"`
	CacheWrite1h int `json:"cacheWrite1h"`
}

// Thread identifies one conversation inside a session: the main thread, a subagent, or a fork.
// Each thread has its own provider cache entry.
type Thread struct {
	ID     string `json:"id"`               // "main" for the primary thread
	Parent string `json:"parent,omitempty"` // the thread this one was forked from; "" if none
}

// Operation is one change unit a context operator reports.
type Operation struct {
	ID       string `json:"id,omitempty"` // unique inside the request only; across requests, use ChangeID (R6)
	Kind     Kind   `json:"kind"`
	Operator string `json:"operator,omitempty"` // a host-chosen name, for example "acme.mask" or "tool-prune" -- or, for a ping's own spend, PingOperator, which the library sets itself
	DryRun   bool   `json:"dryRun,omitempty"`   // set by the framework: computed but not sent (R12)

	At         Position `json:"at"`              // first position touched, in this operator's output
	Spans      []Span   `json:"spans,omitempty"` // every touched range, when the change is not contiguous; nil otherwise
	SizeBefore Size     `json:"sizeBefore"`      // what the operator received over the touched ranges; the sum over Spans
	SizeAfter  Size     `json:"sizeAfter"`       // what it sent on over the same ranges

	ChangeID string `json:"changeId,omitempty"` // the same on every request that carries this change

	// kind = spend
	Call *ModelCall `json:"call,omitempty"`

	// kind = setting: the key is the setting name (model, host, or a key of Params).
	Settings map[string]SettingChange `json:"settings,omitempty"`

	// a change to the message list, for mapping positions
	MessageSplice *MessageSplice `json:"messageSplice,omitempty"`

	// BeforeHash and AfterHash are the optional fingerprint of an in-place change of one whole item: the
	// ItemHash of the item before the change and after it. The host sets both or neither, on the first
	// report only. With them, a carried change ends by what the forwarded body holds, not by a guess from
	// sizes and positions (design Q12, "The fingerprint rule"). 0 means not set. Not read for a change
	// with Spans or a MessageSplice, for a DryRun, or when BeforeHash equals AfterHash (a change of a
	// cache mark only): those keep the size rules. A change in a chain is found by BeforeHash: any change
	// in the list whose BeforeHash is this AfterHash (also an ended or an earlier one) is a link.
	BeforeHash uint64 `json:"beforeHash,omitempty"`
	AfterHash  uint64 `json:"afterHash,omitempty"`

	// SetsTTL is the optional cache TTL ("5m" or "1h", as Breakpoint.TTL) that the change sets on the
	// breakpoint of its item. It is for a change of the cache mark only (a relabel): the hashes are equal
	// or not set. With it, the change applies while a forwarded breakpoint with this TTL sits at the item's
	// mapped position, and it ends otherwise (design Q12, "The fingerprint rule"). Without it, the size
	// rules decide.
	SetsTTL string `json:"setsTTL,omitempty"`

	// InsertedHashes, RemovedHashes and RemovedSizes are the optional fingerprint of a MessageSplice (a
	// summary, a pure insertion or a pure removal), set on the first report only. They describe the splice's
	// own input and output, so they are exact when an earlier operator changed an item first.
	//   - InsertedHashes: the ItemHash of each item the splice inserted, in order. Its length must be
	//     MessageSplice.Inserted.
	//   - RemovedHashes: the ItemHash of each item the splice read and removed, in order, as it read them.
	//     Its length must be MessageSplice.Removed.
	//   - RemovedSizes: the size in bytes of each removed item, as the splice read it, with its cache marks
	//     (the size that SizeBefore sums). Its length must be MessageSplice.Removed and its sum must be
	//     SizeBefore.Bytes.
	// A list with another length, a zero hash, a negative size or a wrong sum is not set: the library does not
	// guess, and the size rules decide as before. With the lists, a carried splice ends by what the forwarded
	// body holds, not by item counts and positions (design Q12, "The splice fingerprint"). Not read for a
	// DryRun or a change without a MessageSplice.
	//
	// The lists are all or nothing. A host must send them on every splice: InsertedHashes on a splice that inserts, and
	// RemovedHashes on a splice that removes. When any splice of the thread has no well-formed lists, the library
	// cannot see what that splice inserted, and the list rules stay off for the request.
	InsertedHashes []uint64 `json:"insertedHashes,omitempty"`
	RemovedHashes  []uint64 `json:"removedHashes,omitempty"`
	RemovedSizes   []int32  `json:"removedSizes,omitempty"`
}

// insertedHashes is the splice's InsertedHashes when the list is well-formed, and nil otherwise.
func (op Operation) insertedHashes() []uint64 {
	if s := op.MessageSplice; op.DryRun || s == nil || s.Inserted <= 0 || len(op.InsertedHashes) != s.Inserted || slices.Contains(op.InsertedHashes, 0) {
		return nil
	}
	return op.InsertedHashes
}

// removedHashes is the splice's RemovedHashes when the list is well-formed, and nil otherwise.
func (op Operation) removedHashes() []uint64 {
	if s := op.MessageSplice; op.DryRun || s == nil || s.Removed <= 0 || len(op.RemovedHashes) != s.Removed || slices.Contains(op.RemovedHashes, 0) {
		return nil
	}
	return op.RemovedHashes
}

// removedSizes is the splice's RemovedSizes when the list is well-formed, and nil otherwise.
func (op Operation) removedSizes() []int32 {
	s := op.MessageSplice
	if op.DryRun || s == nil || s.Removed <= 0 || len(op.RemovedSizes) != s.Removed {
		return nil
	}
	sum := 0
	for _, n := range op.RemovedSizes {
		if n < 0 {
			return nil
		}
		sum += int(n)
	}
	if sum != op.SizeBefore.Bytes {
		return nil
	}
	return op.RemovedSizes
}

// Position is a place in the prompt. The provider hashes tools, then system, then messages.
type Position struct {
	Section Section `json:"section"`
	Index   int     `json:"index"` // block or message index in that section
}

// Span is a range of positions in one section: [From, To], both in the operator's output.
type Span struct {
	Section    Section `json:"section"`
	From       int     `json:"from"`
	To         int     `json:"to"`
	SizeBefore Size    `json:"sizeBefore"`
	SizeAfter  Size    `json:"sizeAfter"`
}

// SettingChange is one setting going from one value to another. A nil pointer means "not set".
//
// At is the first position of the prefix that the provider renders this setting into, so the first
// position whose cache entry the change can invalidate (cached-prefix.md). A model change starts at
// tools[0]; an effort change on a model that renders it into the messages starts at messages[0].
// The body does not differ where a setting differs, so the library cannot find this position by
// comparing hashes (§5.2). Nil means the reporter does not know: the library then falls back to the
// read the usage shows.
type SettingChange struct {
	From *string   `json:"from,omitempty"`
	To   *string   `json:"to,omitempty"`
	At   *Position `json:"at,omitempty"`
}

// Size is the bytes of a range, and optionally its tokens. Bytes are required. When the host knows
// the tokens (a tokenizer, or a count_tokens call), it sets Tokens, and the library uses them as
// they are. Without Tokens the library converts the bytes (§4.2 rule 7).
type Size struct {
	Bytes int `json:"bytes,omitempty"` // required on rewrite; the sum check compares it with the Body sizes (§6.5)
	// Tokens is the token count the host measured for the range. 0 means not measured: the library
	// then converts Bytes and marks the result Estimated.
	Tokens int `json:"tokens,omitempty"`
	// MediaBytes is the part of Bytes that is base64 media (an image or a document block). The
	// library prices it apart from the text ratio. 0 means the range has no media, or the host did
	// not mark it.
	MediaBytes int `json:"mediaBytes,omitempty"`
	// OpaqueBytes is the part of Bytes that is opaque (a thinking signature, PosHash.Opaque). The
	// library prices it apart from the text ratio. 0 means the range has none, or the host did not
	// mark it.
	OpaqueBytes int `json:"opaqueBytes,omitempty"`
	// OpaqueTokens is the host's token count for the opaque bytes of the range (design D16). 0 means no
	// count: the library takes the counts of the body that holds the range, and prices the rest of the
	// opaque bytes at the fixed price.
	OpaqueTokens int `json:"opaqueTokens,omitempty"`
}

// invalid says whether a size cannot be real: a negative figure, or more media and opaque bytes than
// bytes.
func (s Size) invalid() bool {
	return s.Bytes < 0 || s.Tokens < 0 || s.MediaBytes < 0 || s.OpaqueBytes < 0 || s.OpaqueTokens < 0 || s.MediaBytes > s.Bytes || s.OpaqueBytes > s.Bytes-s.MediaBytes
}

// MessageSplice describes a change to the message list.
type MessageSplice struct {
	At       int `json:"at"`
	Removed  int `json:"removed"`
	Inserted int `json:"inserted"`
}

// CacheState is the state of the thread's provider cache entry.
type CacheState struct {
	CachePhase CachePhase `json:"phase,omitempty"`
	Extent     *Position  `json:"extent,omitempty"` // the last position the entry covers; nil when nothing is covered
	TTL        string     `json:"ttl,omitempty"`    // "5m" | "1h": the longest TTL of a breakpoint that wrote the entry; empty when cold or unknown
	// EntryTTL is EntryFacts.TTL of the request that wrote the entry. The next request judges the entry
	// with it, not with its own EntryFacts.TTL, because the entry lives as long as it was written for.
	// Zero when unknown (a state from before this field): the next request's own TTL is used then.
	EntryTTL time.Duration `json:"entryTtl,omitempty"`
}

// EntryFacts are the facts that decide the cache phase and that only the host knows. The host
// passes them in EndRequest. The library finds the two gaps itself (§5.2), from
// ThreadState.PrevPrint.At, LastPing and the time of the request.
type EntryFacts struct {
	TTL time.Duration `json:"ttl"` // lifetime of the entry: 5m or 1h, from the breakpoint that wrote it
	// Lifetime says whether TTL is a proven expiry (exact) or a guaranteed floor (minimum) (R45).
	Lifetime LifetimeKind `json:"lifetime"`
	// The last keep-alive ping of this thread since its previous request: when it started, the
	// extent it read, and the ChangeID of its keep-alive window. Zero values when no ping was sent.
	LastPing   time.Time `json:"lastPing,omitzero"`
	PingRead   *Position `json:"pingRead,omitempty"`
	PingWindow string    `json:"pingWindow,omitempty"`
	// PingUsage is the last ping's billed usage. When PingRead is nil, the library derives PingRead
	// from it: a ping replays the previous request's forwarded body, so the extent its CacheRead
	// covers in that body, at the ping's own bytes-to-tokens ratio, is what it read (§4.4). A host
	// that knows PingRead sets PingRead; PingUsage is for a host that only has the ping's usage.
	PingUsage *Usage `json:"pingUsage,omitempty"`
	// PingTTL is the TTL that the last ping asked on its breakpoints: 5m or 1h. The library reads it only when
	// Provider.ReadSetsTTL is true and the ping read a part of the entry. 0 = not known: the library then
	// judges the entry by the breakpoints of the previous request alone, as before.
	PingTTL time.Duration `json:"pingTtl,omitempty"`
	// SharedWarm is the longest prefix of this request's forwarded body that another thread of the same
	// session read or wrote inside the TTL before this request. That prefix was warm without the ping,
	// so a rescue does not credit it. Nil when no other thread touched the entry.
	SharedWarm *Position `json:"sharedWarm,omitempty"`
	// MinCacheable is the model's minimum cacheable length in tokens (512, 1024, 2048 or 4096). A write at a
	// breakpoint whose prefix is shorter is priced as input (§5.1). 0 = not set: no minimum applies.
	MinCacheable int `json:"minCacheable,omitempty"`
	// Provider describes the provider facts that differ by provider and model. The zero value keeps the
	// Anthropic behaviour.
	Provider Provider `json:"provider,omitzero"`
}

// Provider is the provider profile of a request. Every field has a zero value that keeps today's behaviour.
type Provider struct {
	// ReadGranularity is the step in tokens of the cached count the provider reports (OpenAI before
	// GPT-5.6 rounds down to a multiple of 128). The extent search allows one step plus 2%. 0 = 128.
	// Use 1 for a provider that reports the exact count. A negative value counts as 0.
	ReadGranularity int `json:"readGranularity,omitempty"`
	// TTLs narrows the breakpoint TTL strings the model accepts, besides the empty one. It may list
	// "5m" and "1h" only: the engine prices no other lifetime, so a string outside them is refused by
	// check "breakpoints" even if listed. A breakpoint with an unlisted TTL fails that check.
	// Nil = "5m" and "1h". An empty non-nil list allows only the empty TTL.
	TTLs []string `json:"ttls,omitempty"`
	// StorageBilled says the provider bills the storage of a cache entry by token and hour (Gemini
	// explicit caching). Result.StorageTokens then holds the tokens the request wrote. The host
	// multiplies it by the hours it keeps the cache and by its rate: the library knows neither.
	StorageBilled bool `json:"storageBilled,omitempty"`
	// ReadSetsTTL says a read sets the TTL of the part it reads, to the TTL of the reading request (AWS Bedrock,
	// measured 2026-11-19). A read at 1h keeps the entry for 1 hour, and a later read at 5m sets it back to 5
	// minutes. The reading request is a keep-alive ping: its TTL is EntryFacts.PingTTL. A real request already
	// sets the TTL of its parts through its own breakpoints. False = a part keeps the TTL of the breakpoint
	// that wrote it, and EntryFacts.PingTTL is ignored. Anthropic first-party is not measured: keep it false there.
	ReadSetsTTL bool `json:"readSetsTTL,omitempty"`
}

// tolerance is the extent search slack in tokens for a read of n tokens.
func (p Provider) tolerance(n int) int {
	g := p.ReadGranularity
	if g <= 0 {
		g = 128
	}
	return g + n/50
}

// allowsTTL says whether a breakpoint TTL string is valid for this provider.
func (p Provider) allowsTTL(ttl string) bool {
	if ttl == "" {
		return true
	}
	if p.TTLs == nil {
		return ttl == "5m" || ttl == "1h"
	}
	return (ttl == "5m" || ttl == "1h") && slices.Contains(p.TTLs, ttl)
}

// The enums are strings, not integers, so an unknown value from a newer operator survives a
// decode and can be reported as unpriced (R19).
type (
	Kind         string // rewrite | spend | setting (a request parameter that changes the cost or the cache and that the body does not show)
	CachePhase   string // hot | cold | unknown
	LifetimeKind string // exact | minimum | unknown
	BillingMode  string // api | subscription | unknown
	Section      string // tools | system | messages
)

const (
	KindRewrite Kind = "rewrite"
	KindSpend   Kind = "spend"
	KindSetting Kind = "setting"

	PhaseHot     CachePhase = "hot"
	PhaseCold    CachePhase = "cold"
	PhaseUnknown CachePhase = "unknown"

	LifetimeExact   LifetimeKind = "exact"
	LifetimeMinimum LifetimeKind = "minimum"
	LifetimeUnknown LifetimeKind = "unknown"

	BillingAPI          BillingMode = "api"
	BillingSubscription BillingMode = "subscription"
	BillingUnknown      BillingMode = "unknown"

	SectionTools    Section = "tools"
	SectionSystem   Section = "system"
	SectionMessages Section = "messages"
)
