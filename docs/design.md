# Context operations: counterfactual accounting of cost and savings, design

**Status:** proposed.
**Date:** 2026-10-18, revised 2026-11-01.
**Specification:** [`spec.md`](spec.md) says what the system must do and why. It holds the problem, the
goal, the requirements (R) and what is out of scope. The test cases are in [`testing.md`](testing.md). Read the spec first. The words used here
(context operation, tier, counterfactual, B\*, and others) are defined in [its glossary](spec.md#words).
**This document:** how the system does it. It holds the decisions (D), the object model, the comparison
of requests, the library, billing plans, errors, and the open questions about the implementation.
**Worked examples:** [`examples.md`](examples.md).
**Wiring in hosts:** [`cortex-wiring.md`](cortex-wiring.md).

**Numbering.** The documents share one numbering, so a number is in exactly one document and the
numbers in a document are not consecutive. [The map is in `spec.md`](spec.md#numbering-map). In prose, an `R`
number links to its requirement in [`spec.md` §3](spec.md#3-requirements). Inside the code blocks of §4.1
and §6 the `R` numbers are written bare, to keep the comments short; they are the same requirements.

**Index**

- [2. Decisions](#2-decisions)
- [4. The object model](#4-the-object-model)
  - [4.1 Types](#41-types)
  - [4.2 Rules](#42-rules)
  - [4.3 Why positions are (section, index)](#43-why-positions-are-section-index)
  - [4.4 Cache effects](#44-cache-effects)
  - [4.5 Changes that end](#45-changes-that-end)
  - [4.6 Replays: who remembers past changes](#46-replays-who-remembers-past-changes)
- [5. Comparing requests](#5-comparing-requests)
  - [5.1 The counterfactual boundary B\*](#51-the-counterfactual-boundary-b)
  - [5.2 Classifying a break](#52-classifying-a-break)
  - [5.3 Tokens for each position](#53-tokens-for-each-position)
- [6. The library](#6-the-library)
  - [6.1 Call](#61-call)
  - [6.2 Tier rule](#62-tier-rule)
  - [6.3 Output](#63-output)
  - [6.4 Unknown boundary](#64-unknown-boundary)
  - [6.5 Checks](#65-checks)
  - [6.6 The dollar figure](#66-the-dollar-figure)
  - [6.7 When a host books no saving](#67-when-a-host-books-no-saving)
  - [6.8 Keep-alive costs](#68-keep-alive-costs)
  - [6.9 The compaction point of the baseline](#69-the-compaction-point-of-the-baseline)
- [7. Billing plans](#7-billing-plans)
  - [7.1 Billing plans](#71-billing-plans)
- [8. Errors](#8-errors)
- [11. Open questions](#11-open-questions)

## 2. Decisions

| # | Question | Decision |
|---|---|---|
| <a id="d1"></a>D1 | Does the library need to know that a change is applied for the first time? | **No.** The tier comes from the position and the cache state (§6.2). A report finds the first application as the first event with that `ChangeID`. A context operator reports a change once, and `Compute` applies it again on later requests (D14, §4.6). |
| <a id="d2"></a>D2 | Where is the savings logic? | **In one standalone library,** shared by context-guru and Cortex, and open to other AI frameworks. Hosts call it and keep no operator-specific pricing rules. |
| <a id="d3"></a>D3 | What does the library return? | **Tokens for each tier, and dollars through the host's rate table.** `Compute` returns tokens and knows no price. `Figure` (§6.6) turns them into dollars with the host's `SizedPricer` (discounts, overrides, long-context tiers), so a saving and the request's spend use the same rates. The rates stay in the host. A host must not price a saving itself. (History: before `Figure`, each host priced the tokens itself.) |
| <a id="d4"></a>D4 | How is cg's own spend recorded? | **As context operations, in the same report as the savings.** A `spend` context operation carries the provider's billed usage of the call (`Call`). The host prices it with the savings, in one path. There is no second record and no `CostRecorder` (wiring document). `accountant.Compute` does not price the call; it returns `Call.Usage` for the host to price (D3). |
| <a id="d5"></a>D5 | Shape | **One typed context operation for each change unit**, in-process only. The recorded summary (`event.Saving`/`ChangeSaving`) has the aggregate fallback above a limit, not the context operation list itself ([R20](spec.md#r20); the recorded form is in the wiring document). |
| <a id="d6"></a>D6 | How is a saving across requests counted? | **Realized on each request, not projected.** Each request is priced from its own cache result. A context operator reports a change once, on its first request. The Tracker remembers the active changes of the thread, and `Compute` applies them again on each later request (D14, §4.6). **The risk:** a remembered change can be wrong, because the Tracker cannot see the content. The sum check (§6.5) can catch it, but a lost state does not heal by itself (§4.6, §11 question 13). |
| <a id="d7"></a>D7 | Where do the types live? | **A standalone module with no dependency on context-guru, on Cortex, or on any framework.** context-guru and Cortex are two users of it, and other frameworks can be too. The module is `github.com/rossoctl/accountant` (package `accountant`, "context optimization saving tracker"), in its own repository. |
| <a id="d8"></a>D8 | Which hosts compute dollars from context operations? | **Both: Cortex and the context-guru proxy.** The proxy stops using its own saving rules (`dash/event.go`) when it switches. The comparison of request fingerprints (§5) is inside `Compute`, so the proxy does not need Cortex to find B\*. |
| <a id="d9"></a>D9 | How is the implementation validated? | **Against an exhaustive list of test cases made with the current computation** ([§10](testing.md#10-test-cases)), before any host switches. |
| <a id="d10"></a>D10 | How is the cache state used? | **As an input to every price.** The tier of a content change depends on the state (§6.2). A change in how the provider bills content that is already there (a cache effect, §4.4) is priced as the difference between two states. |
| <a id="d11"></a>D11 | What happens to a change that a later change ends? | **`Compute` finds that it has ended and stops applying it.** The context operator reports nothing after the first request (D14), so it cannot say that a change ended. No link names the change that ended it. `Compute` infers the end from the bodies and the splice (§11, question 12). The measurement at each context operator's own input ([R29](spec.md#r29)) gives the right price and stops any double count, while the change is in the state. Each change keeps the total it had until then (§4.5). |
| <a id="d12"></a>D12 | Where does the thread ID come from? | **From the engine's `internal/thread`, in both hosts**, carried on the request. The host keeps one fingerprint per thread, keyed by `thread.Key`, and compares each request with its own thread's previous request (wiring document, W5.2). |
| <a id="d13"></a>D13 | How does the model serve a subscription user? | **`Compute` does not change.** It already returns tokens for each tier (D3). The request carries a `Billing` fact. The host calls `Figure` for an API user (§6.6), and converts tokens to usage-limit units for a subscription user, with an API-equivalent dollar figure beside it, marked as such (§7.1). |
| <a id="d14"></a>D14 | Is `Compute` stateful? | **The library is stateful. `Compute` is deterministic.** A context operator reports a change once, on the first request. `Compute` applies it again on later requests until it ends, so a result depends on earlier requests. The state is a `ThreadState`, kept by the Tracker, one for each thread. `Compute` is a method of the request record. The record takes a copy of the `ThreadState` in `EndRequest`, because the thread is known only after the plugins ran (§6.1). As its last step `Compute` replaces the thread's `ThreadState` with the new one, so the host has nothing to commit and cannot forget to. A failure or a panic leaves the old `ThreadState` (see [§4.6, a request that does not reach `Compute`](#46-replays-who-remembers-past-changes)). Two requests of one thread at the same time (a retry, parallel calls of one agent) are safe: the replace is guarded by the `Version` of the `ThreadState` (optimistic locking, [R53](spec.md#r53), §6.1). `Preview` does the same calculation and stores nothing (it can differ from `Compute` only for a fork's first request, if the parent's state moved in between, [R26](spec.md#r26)), for pricing an old request again and for a look that must not move the thread forward. A second `Compute` of the same request prices against the state the first call stored (the result is usually phase `hot`), so a host must not call `Compute` again to retry after a transient error; it calls `Preview`. A test case is a sequence of requests. Rejected alternatives are listed below the table. What the state holds is open (§11, question 11). How a change ends is decided (§11, question 12). |
| <a id="d15"></a>D15 | How are thinking signatures priced? | **As opaque bytes, apart from the text ratio, at a fixed 1 token for 250 bytes, as a fallback** (accountant#73). A signature is a long sealed string that the client sends back in every later request. It is about 20% of the message bytes on Claude Code traffic. Older Claude models strip it and bill 0 tokens. Opus 4.5+ and Sonnet 4.6+ decrypt it and bill the thinking it holds, as input; the docs give no figure per byte. **The real price is not known.** Two samples of Claude Code traffic suggest 0.04 to 0.08 tokens a byte: R is 0.41 to 0.42 with signatures left out, and 0.394 to 0.396 in conversations with no thinking blocks. The samples are small and different, so the gap can be noise. **What the fallback does:** it removes the large error (R about 20% too low). It does not fix the small one. If the real price is 0.04 to 0.08, the fallback is 10 to 20 times too low, R comes out up to about 5% too high, and a removal of text books up to about 5% too much. A removal of a thinking block then books 10 to 20 times too little. **Why this price:** it is the media price, and it is above 0. **Why not media:** the media price can be cut to the bill and fail `media_tokens` (check 11). A signature must not fail that check or make an operation unpriced. **Scope:** only the Anthropic fields (`thinking.signature`, `redacted_thinking.data`). **Since accountant#77** the fixed price applies only to opaque bytes with no host count (D16). The measurement for D16 also shows that no fixed price can be right: on Opus 5.5 a signature bills 0.075 to 0.35 tokens a byte, more for a longer one, so this price is 19 to 87 times too low there. |
| <a id="d16"></a>D16 | Where does the price of a thinking block come from? | **From the host: the thinking tokens of the response that made the block** (accountant#77). Anthropic reports `usage.output_tokens_details.thinking_tokens` on each response. The host stores it under the `OpaqueKey` of each new signature (and of each `redacted_thinking` `data` string), and splits it with `SplitOpaqueTokens` when one response made several blocks. When a block comes back, `NewBodyCounted` looks up its key and sets `PosHash.OpaqueCounted` and `PosHash.OpaqueTokens`. The library prices the counted bytes at the count, in the text ratio and in every range, and the uncounted rest at the D15 price. **Measured** with `scripts/measure-thinking-bill.py` (Opus 5.5, 6 blocks of 60 to 1,047 thinking tokens, no cache): a sent-back block adds its `thinking_tokens` plus 0 to 4 tokens to the input bill, the same on every call. Sonnet 4.5 strips thinking: a sent-back block adds 0 (8 of 8 comparisons). **Strip guard:** the counts are used unless the forwarded body proves them wrong. If the counts in the forwarded body, plus the D15 price of its uncounted opaque bytes, are above the room the bill leaves (the bill less the media price and the least the text can cost), the provider did not bill them. The library then drops the counts for the request, uses the D15 price for every opaque byte, and fails check 14 (`opaque_tokens`). It does not unprice anything. The guard does not catch every case. Counts that are small next to the bill still fit, and then R is too low by their size. A forwarded body with no counted block proves nothing, so the counts of the client body are used as they are: a drop of the last counted block saves its count. So a host does not pass counts for a model it knows strips thinking. **Edges:** a lookup that answers a negative count keeps the D15 price for that block. `Size.OpaqueTokens` 0 means no count, so a size cannot say that its blocks bill 0; a host that knows that passes no count. The ping's read extent (§4.4) takes its ratio from the ping's cache tokens over the whole previous body, so large counts after the cached prefix can drop the counts there; the D15 price then sets the extent. **Why the library walks the blocks:** each host gives only a lookup function, so every host finds the same blocks and the same keys. **Data:** a hash and a count for each block, no content ([R2](spec.md#r2)). **Rejected:** a better fixed price. The measured price is not a ratio: it is about 680 bytes of overhead plus 2.3 bytes a token, and it differs by model. |

**D14, rejected alternatives.**

- A lock from `EndRequest` to `Compute`: requests of one thread would wait for each other.
- `Compute` returning the new state and a separate `Commit`: it is purely functional, but a host that forgets the commit gets a wrong figure with no error.
- `Compute` writing the state in the middle of the call: a failure would leave it half updated.

## 4. The object model

### 4.1 Types

**Public and internal.** The listing shows the whole model. In the code, package `accountant` (`accountant.go`)
re-exports only what a host needs to call it. `Tracker`, `ThreadState`, `ThreadKey`, `Fingerprint`,
`PosHash` and `CacheState` are in `internal/engine` and are not part of the API. A host saves and loads
the state of all threads with `Trackers.Snapshot` and `Trackers.Restore` (§6.1, Q13), not with `ThreadState`.

```go
package accountant // github.com/rossoctl/accountant

// RequestOps is the operations of one request, or of one call made outside a request.
type RequestOps struct {
    Version   int
    RequestID string
    Session   string
    Thread    Thread
    Model     string            // the model the request was sent for
    Params    map[string]string // other settings that change the cost: effort, thinking, max_output, ...
    At        time.Time
    // Billing prices every operation of the request, a `spend` included (R41, R42, §7.1).
    Billing Billing
    // Ops is in-process only: input to accountant.Compute for this request, never recorded (R20).
    Ops []Operation // in pipeline order
}

// Billing is a fact the host reads from the request's credential, not a price.
type Billing struct {
    Mode    BillingMode // api | subscription | unknown
    Rule    string      // the name of the rule that decided Mode (§7.1)
}

// ModelCall is one upstream call an operator or the keeper made. The host's model client fills it
// from the call's own response, so the usage is what the provider billed.
type ModelCall struct {
    Host, Model string
    Params      map[string]string // the call's own settings: effort, thinking, ...
    Usage       CallUsage     // everything the call's response bills, as billed
    Detached    bool          // finished after the request it served was answered
    // PromptTokens is the prompt size of the WHOLE provider call this call was billed in (Input + CacheRead
    // + CacheWrite of that call, not of this Usage alone). For a host that splits one call into more than
    // one ledger entry (a keep-alive ping and a spend), set on each part: see §6.8, "A call a host split
    // into more than one ledger entry". 0 or below (0 is the default) means the call was not split.
    PromptTokens int64
}

// CallUsage is the whole bill of one call, as its response states it: the prompt side (Usage), the
// output tokens, and the dollar cost when the response states one (some gateways do). The cost is
// a fact the provider or gateway reported, not a rate of ours (R1, R49).
type CallUsage struct {
    Usage                // input, cache read, cache write (and its 1h part)
    Output  int          // output tokens, including the model's reasoning or thinking tokens
    CostUSD float64      // the cost the response stated; 0 when it stated none
}

// Thread identifies one conversation inside a session: the main thread, a subagent, or a fork.
// Each thread has its own provider cache entry.
type Thread struct {
    ID     string       // "main" for the primary thread. internal/thread gives the primary thread
                        // the ID "", and the host maps "" to "main"
    Parent string       // the thread this one was forked from; "" if none
}


type Operation struct {
    ID        string // unique inside the request only; across requests, use ChangeID (R6)
    Kind      Kind   // rewrite | spend | setting. There is no kind for a cache effect: only the library finds one (§4.4).
                     // setting: a request parameter that changes the cost or the cache and that the body does not show (§4.2)

    Operator  string // "context-guru.mask", "tool-prune"; the first part is set by the framework --
                     // or, for a ping's own spend, PingOperator, which the library sets itself

    DryRun    bool // set by the framework: computed but not sent (R12)

    At     Position // first position the change touches, in this operator's output.
    Spans  []Span   // every touched range, when the change is not contiguous; nil otherwise
    SizeBefore Size // what the operator received over the touched ranges; the sum over Spans
    SizeAfter  Size // what it sent on over the same ranges

    // kind = rewrite | spend | setting
    ChangeID     string   // the same on every request that carries this change. On a spend: the change the call created, or the keep-alive window. 

    // kind = spend
    Call     *ModelCall // the call, with the provider's billed usage (wiring document)

    // kind = setting: one decision, any number of settings. The key is the setting name: model,
    // host, or a key of Params (effort, thinking, ...). One key cannot appear twice.
    Settings map[string]SettingChange

    // a change to the message list, for mapping positions
    MessageSplice *MessageSplice

    // optional fingerprint of an in-place change of one whole item (Q12, "The fingerprint rule"):
    // ItemHash of the item before the change and after it. Both or neither. 0 = not set.
    BeforeHash, AfterHash uint64
    // the cache TTL ("5m" | "1h") that a change of the cache mark sets on its item's breakpoint. "" = not set.
    SetsTTL string

    // optional fingerprint of a MessageSplice (Q12, "The splice fingerprint"). A list that is not well-formed is
    // not set.
    InsertedHashes []uint64 // ItemHash of each inserted item, in order. Length = MessageSplice.Inserted.
    RemovedHashes  []uint64 // ItemHash of each removed item, as the splice read it. Length = MessageSplice.Removed.
    RemovedSizes   []int32  // size in bytes of each removed item, as the splice read it. Length = Removed, sum = SizeBefore.Bytes.
}

type Position struct {
    Section Section // tools | system | messages
    Index   int     // block or message index in that section
}

// Span is a range of positions in one section: [From, To], both in this operator's output.
// SizeBefore and SizeAfter are the sizes over this range only. The operation's SizeBefore and SizeAfter are the
// sums over its Spans.
type Span struct {
    Section       Section
    From, To      int
    SizeBefore, SizeAfter Size
}

// SettingChange is one setting going from one value to another. A nil pointer means "not set":
// From nil is a setting that appears, To nil is a setting that is removed.
type SettingChange struct {
    From, To *string
    // At is the first position of the prefix that the provider renders this setting into: the first
    // position whose cache entry the change can invalidate (cached-prefix.md). A model change starts at
    // tools[0]; an effort change on a model that renders it ahead of the messages only starts at
    // messages[0]. The bodies do not differ where a setting differs, so the library cannot find
    // this position by comparing hashes (§5.2). Nil means the reporter does not know.
    At *Position
}

// Size is the bytes of a range, and optionally its tokens (§4.2 rule 7).
type Size struct {
    Bytes       int // required on rewrite; the sum check compares it with the Body sizes (§6.5)
    Tokens      int // the host's count; 0 = not measured, so the library converts Bytes and marks it Estimated
    MediaBytes  int // the base64 part of Bytes; priced at a fixed 250 bytes a token, apart from the text ratio
    OpaqueBytes int // the opaque part of Bytes (a thinking signature); priced apart from the text ratio
    // OpaqueTokens is the host's count for the opaque bytes of the range (D16). 0 = no count: the library takes
    // the counts of the body that holds the range, and prices the rest at the fixed 250 bytes a token (D15).
    OpaqueTokens int
}

type MessageSplice struct{ At, Removed, Inserted int } // messages only

// CacheState is the state of the thread's provider cache entry: its phase, the last position it
// covers, and its lifetime. It is what `Compute` reads, and what a cache effect moves from and to.
// It is internal: no input type carries one.
type CacheState struct {
    CachePhase CachePhase // hot | cold | unknown
    Extent     *Position  // the last position the entry covers; nil when nothing is covered
    TTL        string     // "5m" | "1h": the longest TTL of a breakpoint that wrote the entry; empty when cold or unknown
    // EntryTTL is EntryFacts.TTL of the request that wrote the entry. The next request judges the
    // entry with it, not with its own EntryFacts.TTL (§5.2). Zero when unknown: the next request's TTL is used.
    EntryTTL time.Duration
}

// EntryFacts are the facts that decide the cache phase and that only the host knows. The host passes
// them in `EndRequest`; the library reads them in its internal comparison (§5), and nowhere else.
// The library finds the two gaps itself (§5.2), from `ThreadState.PrevPrint.At`, `LastPing` and the
// time of the request, so a recompute after another request (§6.1) uses the current state.
type EntryFacts struct {
    TTL  time.Duration // lifetime of the entry THIS request writes: 5m or 1h, from the breakpoint that writes it.
                       // The next request judges the entry with it (CacheState.EntryTTL); this request is
                       // judged by what the previous request wrote, not by this field (§5.2)
    // Lifetime says whether TTL is a proven expiry (exact) or only a guaranteed floor
    // (minimum): Anthropic's TTL is exact; OpenAI GPT-5.6+ states only a 30-minute minimum
    // with no documented maximum (R45, §5.2). A gap past TTL proves expiry only when exact.
    Lifetime LifetimeKind
    // The last keep-alive ping of this thread since its previous request: when it started, the
    // extent it read, and the ChangeID of its keep-alive window. Zero values when no ping was sent.
    LastPing   time.Time
    PingRead   *Position
    PingWindow string
    // PingUsage is the last ping's billed usage. With PingRead nil, the library derives PingRead
    // from it (§5.2, the ping row): the extent its CacheRead + CacheWrite covers in the previous
    // forwarded body, which the ping replays, at the ping's own bytes-to-tokens ratio.
    PingUsage  *Usage
    // PingTTL is the TTL the last ping asked (5m or 1h). Used only with Provider.ReadSetsTTL (§5.2,
    // "A read sets the TTL"). 0 = not known: the entry is judged by the previous request's breakpoints alone.
    PingTTL    time.Duration
    // SharedWarm is the longest prefix of this request's forwarded body that another thread of the same
    // session read or wrote inside the TTL before this request (R54). Nil when none did.
    SharedWarm *Position
    // MinCacheable is the model's minimum cacheable length in tokens. 0 = not set: no minimum applies.
    MinCacheable int
    // Provider is the provider profile (D-provider). The zero value keeps the Anthropic behaviour.
    Provider Provider
}

type Provider struct {
    ReadGranularity int      // step of the reported cached count; the extent tolerance is one step plus 2%. 0 = 128, 1 = exact
    TTLs            []string // narrows "5m" and "1h" (no other string is priced); nil = both. Empty TTL is always valid
    StorageBilled   bool     // the provider bills cache storage by token and hour: Result.StorageTokens is set
    ReadSetsTTL     bool     // a read sets the TTL of the part it reads, to the TTL of the reading request (§5.2)
}

type Kind string          // rewrite | spend | setting
type CachePhase string    // hot | cold | unknown
type LifetimeKind string  // exact | minimum | unknown — see apply.CacheLifetimeKind
type BillingMode string   // api | subscription | unknown
type Section string       // tools | system | messages
```

The enums are strings, not integers, so an unknown value from a newer context operator survives a decode
and can be reported as unpriced ([R19](spec.md#r19)).

### 4.2 Rules

1. **One context operation for each change unit.** A change unit is what the context operator decides, replays and
   reverses as one. A component that reduces 12 tool outputs with 12 decisions reports 12 `rewrite`
   context operations, each with its own `ChangeID`. tool-prune removes the declarations of one account
   list in one decision, so it reports one context operation for all of them. Its declarations are not
   next to each other, so it lists them in `Spans`. `At` is the first one. `coref` is the same: it
   plans many cuts across messages that are not next to each other, gates them as one batch, and
   reports one `rewrite` with one `ChangeID` and one `Span` for each cut. Reporting each cut alone
   would split one rewrite penalty across N changes, and no single cut's payback would then mean
   anything.
2. **A change is reported once; a later application is not a new report.** On later requests `Compute` applies
   the change again from the state, with the same `ChangeID` (§4.6). The context operator must not
   report it again: check 3 (§6.5) fails if a change is both reported and active. The one exception is
   the switch from observe to enforce (§4.6). A model call that a replay needs is a `spend` context
   operation, not part of the reduction.
3. **`SizeBefore` and `SizeAfter` are measured at the context operator's own input.** The direction of a `rewrite`
   is in the sizes, not in the kind. `SizeAfter < SizeBefore` is a saving, `SizeAfter > SizeBefore` is a cost (an
   injected tool declaration, a restore), and equal sizes change no token count. A restore is a
   `rewrite` with a `SizeAfter` larger than its `SizeBefore`. It names no earlier change.
4. **Only the library finds a cache effect**, inside `Compute` (§5). A context operator reports `rewrite`, `spend` and `setting`. The input type has no form for a break, a rescue or a change of breakpoint, so a host cannot report one by mistake. The output has a `CacheEffect` type for them (§6.3).
5. **A keep-alive ping is an ordinary `spend` context operation.** Its `Call` carries the ping's billed
   usage. Its `ChangeID` names the keep-alive window, and the rescue (a cache effect) on the
   request it rescued has the same `ChangeID`. So the cost and the value of a window add up
   (§4.4).
6. **`ChangeID` is derived from the context operator and the original content key only — never from the
   replacement bytes.** This matches the engine's own stable key (`frozenKey(session, component,
   contentKey(original))`, `components/offload/state.go`) rather than adding to it. Two
   context operators that remove the same content in different ways still get different IDs, because
   the context operator name is part of the key.
   `readlifecycle` and `skeleton` give different replacement bytes for the same decision on
   different turns, so keying on the replacement bytes would churn the ID.
   The content key alone is not unique in a session: the same tool output can appear twice, and
   the engine then replays one frozen decision at two positions. These are two changes, so the
   `ChangeID` also takes the ordinal of the occurrence (the first, the second, ... position in the
   client body with that content key). Check 3 (§6.5) then holds.
7. **A context operator reports bytes only. The library calculates the tokens.**
   Removed tokens are not in the forwarded body, so the library takes the bytes from the context
   operation's own `Size` and converts them. The conversion uses the request's own ratio: the
   bytes of the forwarded body divided by the billed input tokens of the request (input + cache read +
   cache write). The provider bills the forwarded body, so the ratio is taken on it. If the request has no usage, the library uses a fixed fallback ratio. The library
   marks every priced result that uses this conversion as `Estimated`. No operator names a tokenizer,
   so two operators give the same tokens for the same bytes.
   The ratio is part of the API. `Result.Ratio` is the ratio that priced the request, and `NewRatio(billed, forwarded)`
   builds the same one. `Ratio.Tokens(textBytes)` is the conversion `Compute` uses for text. `Ratio.Text()`
   gives its tokens and bytes, and `Ratio.Capped()` says that the media price was cut to the bill. `Ratio.InRange()` is check 9 on the text ratio; `Result.Ratio` is set only for a ratio in range. A host that
   prices bytes of text outside a `Result`, such as a removed tool declaration (§6.6), uses this and never writes
   the conversion again. `RatioFromText(tokens, bytes, capped)` rebuilds the text ratio from stored counts. A rebuilt ratio prices **text bytes only**: it has no media or opaque state, so a host passes bytes of text. For text bytes it gives exactly what the live ratio gives.
   Three exceptions keep the ratio true (accountant#11, accountant#73):
   - **Base64 media stays out of the ratio.** `NewBody` first skips, by a byte scan, a position that cannot hold media (no `base64` in any case, no `\u` escape that could spell a marker, none of the Gemini, audio or Bedrock key pairs); the count is the same as a full parse. It parses each remaining position and counts the `data`
     of an image or document block whose source has `type: base64`, and the payload of a `data:...;base64,` URL
     (OpenAI form), in `PosHash.Media`. It also counts the `data` string of a Gemini `inlineData` or `inline_data` object and of an OpenAI `input_audio` object, and the `source.bytes` string of a Bedrock Converse `image` or `document` block. The `data:` prefix and the `;base64,` marker match without regard to case (RFC 2045). Text that only quotes "base64" is not media. `Media` above `Bytes` is capped. The ratio uses the text bytes only, over the billed tokens
     less the media tokens. Media is priced at a fixed 1 token for 250 bytes. This is not a provider rule: Anthropic bills about width x height / 750 tokens and shrinks a large image, OpenAI bills by tile, and a PDF is billed by page. So the price is right only for a medium image, and a large image shifts the text ratio for the whole request (a 2 MB PNG that Anthropic bills at 1,600 tokens is priced at 8,000, and the text ratio then absorbs the 6,400 tokens of difference: a 10,000-token saving shows as 9,358). The library cannot know the real count from the bytes. A host that needs the exact figure sets `Size.Tokens` on the range, and the library uses it as it is. If the bill is below the media price, the library cuts the media to the bill less the least the text can cost (0.05 tokens a byte, the lower limit of check 9), and prices the text at that lowest ratio, so a text saving is the lowest the bill allows. It fails the check `media_tokens`. An operation whose range covers media goes to `Unpriced` with the reason `media_tokens`, unless the host gave `Size.Tokens` on both of its sizes. Other operations are still priced and are `Estimated`. **Media with no bytes** (accountant#70, case D): an image by url or file id, and a PDF, hold no payload in the body. The provider still bills them (a PDF by page). Their tokens are in the bill and not in the bytes, so the ratio can rise above 2.0. `NewBody` counts these blocks in `PosHash.Unseen`: an Anthropic `image` or `document` block with a `url` or `file` source, and a `document` block with a base64 PDF; an OpenAI chat `image_url` block whose url is not a data URL, and a `file` block with a `file_id` or a PDF data URL; an OpenAI Responses `input_image` block with a url that is not a data URL or a `file_id`, and an `input_file` block with a `file_id`, a `file_url` or a PDF data URL. Gemini (`fileData`, an `inlineData` PDF) and Bedrock (an `s3Location` source) are not read, so they stay `ratio_range`. When check 9 fails with too many tokens and the forwarded body has at least one such block, the check and the reason are `media_unseen`, not `ratio_range`. The cause is known: the bytes cannot show the tokens. Nothing is priced, as for `ratio_range`. The booked figures do not change. A body with no text bytes and tokens above the media price is too high too. The name says only that such media is present: it does not check that the media can explain the whole excess, so a wrong bill on a body with one url image is also named `media_unseen`. A host that builds its own `Body` sets `PosHash.Unseen` itself; with no `Unseen`, the reason stays `ratio_range`. A host that builds a
     `Body` itself sets `PosHash.Media`. A host marks media inside a `Size` with `Size.MediaBytes`. If a size does not mark it, the library takes the
     media of the range from the client body for a before-size and from the forwarded body, over the mapped range, for an after-size (the size's bytes beyond the range's text), so an unmarked cut of an image
     message is not priced at the text ratio.
   - **Opaque bytes stay out of the ratio** (D15, accountant#73). `NewBody` counts the `signature` string of a
     `thinking` block and the `data` string of a `redacted_thinking` block (Anthropic Messages, also Claude on
     Bedrock and Vertex) in `PosHash.Opaque`. A byte scan first skips a position with no `"signature"`, no
     `"redacted_thinking"` and no `\u` escape that could spell either. A `signature` key outside a `thinking`
     block is text. The thinking text is text. `Opaque` is capped at `Bytes - Media`. The ratio uses the text
     bytes only, over the billed tokens less the media price and the opaque price. Opaque bytes are priced at a
     fixed 1 token for 250 bytes. The opaque price never takes the bill below the media price plus the least the
     text can cost: if it would, it is cut to what is left. So opaque bytes never cut the media price and never
     fail a check. A host that builds a `Body` itself sets `PosHash.Opaque`. A host marks opaque bytes inside a
     `Size` with `Size.OpaqueBytes`. When a size marks neither media nor opaque bytes, the library takes both from
     the body, as for media: the size's bytes beyond the range's text go to the media first, then to the opaque
     bytes. Each mark a size sets wins for its own kind, and a kind it leaves at 0 comes from the body: the
     size's bytes beyond the range's text and beyond the host's mark, clamped to what the body holds of that kind.
     So a host that marks only `MediaBytes`, as hosts did before `OpaqueBytes`, still gets the opaque price for a
     signature in the range, and the size agrees with check 6, which takes the opaque bytes from the body.
     **The range of a splice.** A splice with no `Spans` has one size over every message it removed (`SizeBefore`)
     or inserted (`SizeAfter`). The library reads the body marks over that whole range (accountant#147). Before
     size: from `At` to `At+Removed-1` in the input of the splice, with the splices before it undone. Both ends
     come from the splice, not from its span, so a splice that only removes messages (`Inserted` 0) is read
     over the removed messages and not past them. The same holds at the tail of the list and for the whole list,
     where the span maps to no message. An active splice reads the same range on every later request while the
     earlier splices stay in `Active`, in the same order. After size: the `Inserted` messages in the forwarded body. This assumes that no later splice
     removes a message inside them. An operation with `Spans` is read over its spans, as before. Before this
     rule, the library read one message only, and a signature or an image in another message of the range was
     priced as text.
   - **A thinking block can carry its own count** (D16, accountant#77). `NewBodyCounted` takes a lookup function. For
     each opaque string it calls the function with the string's `OpaqueKey` (the 64-bit FNV-1a hash of the string as
     JSON decodes it). A known count adds the string's bytes to `PosHash.OpaqueCounted` and the count to
     `PosHash.OpaqueTokens`. A count of 0 is a count. `OpaqueCounted` is capped at `Opaque`, and `OpaqueTokens` counts
     only when `OpaqueCounted` is above 0; a negative count is 0. The opaque price is then the counts plus the fixed
     price of the uncounted bytes. The ratio takes it out of the bill in the same way, and every range (a size, the
     read extent, a write) prices its counted bytes at their count. A size takes its count from `Size.OpaqueTokens`
     when the host sets it: then all the size's opaque bytes are counted at that figure. Otherwise it takes the counts
     of the body over the range, in proportion when the size holds fewer opaque bytes than the range. That share is
     exact only when the blocks of the range have equal counts per byte; a host that knows the count of the part it
     changed sets `Size.OpaqueTokens`. A lookup that answers a negative count keeps the fixed price. If the counts
     of the forwarded body, plus the fixed price of its uncounted opaque bytes, do not fit the room the bill leaves
     (the bill less the media price and the least the text can cost), the library drops the counts for the request,
     prices all opaque bytes at the fixed price (cut to the room as above), and fails check 14. A forwarded body with
     no counted block cannot fail this test, so the client body's counts apply as they are. The fixed price of the
     uncounted bytes is cut to the room that the counts leave. `Snapshot` keeps the counts.
   - **The host may pass tokens.** If a host knows the tokens of a range (a tokenizer, or a
     count_tokens call), it sets `Size.Tokens`. The library uses them as they are, and does not mark
     that size `Estimated`. `Tokens` 0 means not measured, and the bytes are converted.
8. **The engine reports a change that `apply` writes, under the context operator that decided it.**
   `toolschema` and `toolfilter` are marker components: their `Reformat()` does
   nothing, and `apply` performs the rewrite (`apply/envelope.go`). `apply`
   holds the only exact numbers (`Trace.FilteredDeclTokens`). So `apply`
   builds the context operation and sets `Operator` to the marker component's name. The mixed-TTL head
   (`apply/headttl.go`) has no component; its context operations use `Operator = "context-guru.headttl"`.

**A `setting` context operation.** It holds all the settings one decision changed, as a map from the setting
name to its `from` and `to` values:

```json
{"kind": "setting", "operator": "inference-router",
 "settings": {"model":  {"from": "large-model", "to": "small-model", "at": {"section": "tools", "index": 0}},
              "effort": {"from": "high",        "to": "low",         "at": {"section": "messages", "index": 0}},
              "thinking": {"to": "8000",                             "at": {"section": "messages", "index": 0}}}}
```

`thinking` has no `from`: it was not set before, and it appears now.

**What a setting change is.** A setting is a request parameter that the provider uses to build the
prompt or to choose the model, and that the body the host sends does not show. Two requests with the
same body can have different settings, so a comparison of body hashes (§5) cannot see the change. A
change of content is not a setting: a different tool definition is a body change, and `Compute` finds
it by hash. The point of the `setting` kind is that it records a change the hashes cannot find, and
`At` says where in the prefix the provider would stop matching.

The settings, and where each provider renders them, differ by provider. [`cached-prefix.md`](cached-prefix.md)
holds the full lists with their sources (read 2026-10-25). This is what the model takes from them:

| Provider | Setting | First level that stops matching | `At` |
|---|---|---|---|
| Anthropic | Web search toggle, citations toggle, `speed` | `system`, and `messages` after it | `system[0]` |
| Anthropic | `tool_choice` | `messages` only | `messages[0]` |
| Anthropic | Thinking parameters (mode, `budget_tokens`) | `messages`; `tools` and `system` too on models that render the configuration ahead of them | `messages[0]`, or `tools[0]` on those models |
| Anthropic | `output_config.effort` | `messages`; the model default is the same as omitting it, so nothing breaks. `tools` and `system` too on some models | `messages[0]`, or `tools[0]` on those models |
| Anthropic | `model` | Not in the provider's table. The cache is keyed to the exact prompt prefix and the model is part of the request, so the design treats it as a break (an inference) | `tools[0]` |
| OpenAI | `model` | The guide lists it: a different model can use different weights and caching behaviour. It names no level, so the design starts the break at the start of the prompt | `tools[0]` |
| OpenAI | `reasoning.effort`, `text.verbosity`, `parallel_tool_calls`, `text.format` | The guide says the rendered prefix may change, and gives no level | nil |

*What the table covers, and what it does not.* The table is the conservation check with the tier rates for
the shapes it generates. It is not a proof for every request. It generates: four client breakpoint sets;
headttl or none; a host mark of either TTL at any of five blocks, or none; an adding, a removing or no
operation (at the tools block or at one message); a cold request; a warm request whose previous entry ends at
any block; that entry intact, lost, or cut back to an earlier mark; and a request sent twice (state carried
through one request). It uses a model cache that reads the longest marked prefix. It does not generate:
two or more host marks beyond one (the mixed-TTL cases cover that by hand); a gap past the TTL, or a 1h
entry read after 5m; a read that ends inside a block; the 20-block lookback of the provider; media blocks
or the minimum cacheable length; a keep-alive ping or `SharedWarm`; a splice (a summary that replaces
messages); a second thread or a fork; a model or settings change; a client edit inside the cached prefix;
and a request whose usage was cut by `Usage` validation. A shape outside this list has the unit tests and
cases only.

*Where the table finds the library lower than the truth* (never higher, which the test enforces): (1) the
forwarded body can read an entry the client body could not, because the host's mark or a repeated request
left a mark the client lacks; (2) an operation adds content in the first block of a warm request; (3) an
entry is lost for both bodies and an operation changes the prefix, and the usage looks like a break the
operation caused. The library books less saving in all three (R45). The test names them in `knownLow`; any
other combination must be exact.

Rules that follow from the table:

1. **A level that stops matching breaks every later level.** On Anthropic the cache has three levels in
   the order `tools`, `system`, `messages`. `At` is the first position of the first level that breaks.
2. **`At` is where a break would start, not a statement that one happened.** A provider does not always
   discard an entry when a setting changes. OpenAI says so, and for `reasoning.effort` on supported
   models a configuration update keeps the earlier prefix. The library adds a break only when
   `Usage.CacheRead` is below the read the forwarded body predicts (§5.2, row 3).
3. **Where the behaviour depends on the model, the reporter chooses.** A thinking or effort change
   starts at `tools[0]` on one model and at `messages[0]` on another. The reporter knows the model.
   When it does not know the behaviour, it leaves `At` nil.
4. **A nil `At` is safe.** The library then takes the read that the usage shows as the end of the valid
   prefix, and adds `penalty_unknown` to `Unpriced` (§6.4). This reports too little, never too much. OpenAI
   settings are nil for this reason: the guide names no level.
5. **A change that the client makes is not a `setting` operation.** The client's own change of a
   setting has no operator and no `ChangeID`. With equal bodies it reaches row 4 of §5.2: the entry
   was lost early, and the break has no `ChangeID`.
6. **Content that a provider also lists is not a setting.** `tools` on OpenAI, tool definitions and
   images on Anthropic, and OpenAI `context_management` (compaction) change the body. They are
   `rewrite` operations or client edits.

The table covers what `cached-prefix.md` has read. It does not cover `host`, `max_output`, other
providers, or settings added later. A setting that is not in the table has an unknown effect on the
cache, so its `At` is nil (rule 4).

### 4.3 Why positions are (section, index)

The provider hashes `tools`, then `system`, then `messages`. A comparison of two positions in that
order shows whether a change is before a cache boundary. For a change with `Spans`, each span is
compared on its own and priced with its own `SizeBefore − SizeAfter`. So a change with spans on both sides
of B\* gets the right tier for each part. A context operator reports positions in its own output. If a
later context operator adds or removes messages, it reports a `MessageSplice`, and the library maps earlier
positions into the forwarded body.

**Two coordinate spaces.** The library uses two spaces, and every rule names the one it uses:

- **Client space**, the client body. B\*, `clientFirstDiff`, the tier of saved tokens (§6.2), and
  the counterfactual bill are in client space, because the counterfactual is the body no context
  operator touched.
- **Forwarded space**, the forwarded body. `fwdFirstDiff`, the read extent of `Usage.CacheRead`,
  `L`, the forwarded breakpoints and the break penalty are in forwarded space, because that is
  what the provider cached.

To map an operation's position into client space, the library undoes the `MessageSplice` of every
operation before it in pipeline order. To map it into forwarded space, it applies the splices of
the operations after it. A position inside a range that a later splice removed has no forwarded
position: the change has ended there (§4.5).

**Active operations on a later request.** An active operation keeps the position it had in client
space on its first request. On a later request the client body can grow only at the end, or change
by a client edit, so its client-space position is still valid until the client edits before it.
Then the library maps it into forwarded space through this request's splices, as for a reported
operation. A client edit before an active change, or a client compaction, is a case for the end
rule (§11, question 12): it ends the change.

### 4.4 Cache effects

A cache effect does not change the content. It changes how the provider bills content that is already
there. **It is not an operation.** No context operator reports one: the library finds it by comparing
requests (§5), so it exists only in the output, as a `CacheEffect` in `Result.CacheEffects` (§6.3).
The input type has no kind for it. An earlier version had a `cacheChange` operation that only the
library was allowed to write. That rule was a convention a host could break, so the type no longer
allows it.

A `CacheEffect` has a kind, a prefix range, and a `ChangeID`. The range is `From` to `To`. A nil `From`
is the start of the prompt, and a nil `To` is the end of the body. One exception: a `break` with no B\*
(no client breakpoint at or before the first difference, §5.1) has an empty range. Its `To` is nil, it moves
no tokens, and the `Saved` and `Caused` tiers are zero. Seven kinds cover it:

- **`break`: a prefix is broken.** The provider no longer reads content it read before. `From` is the
  end of what it still reads and `To` is B\* (§6.2). The `ChangeID` is the change that caused it (§5.2),
  or empty when nobody did. It is a cost.
- **`rescue`: a prefix is warmed.** The provider read an entry that a keep-alive ping kept alive, so it
  did not expire (`cold` to `hot`). The `ChangeID` is the keep-alive window.
- **`ttlPremium` and `ttlRescue`: a prefix is protected.** A breakpoint changes for how long content is
  cached. Example: the head of the request is held for 1h, not 5m. It has **two legs:** a cost on
  **every request that writes** the head at 1h (`ttlPremium`), and a saving on each request that reads
  the 1h entry after a gap longer than 5m (`ttlRescue`). `TTL` says which entry the effect is about.
- **`markPayback`: a breakpoint the host added pays back.** The next request reads the tail the host's breakpoint
  wrote. The client body would have billed it as input, or written it again when the client moved its own
  breakpoint past it. The effect moves those tokens from input, or from that write, to read.
- **`markPremium`: a breakpoint the host added is paid for.** The forwarded body has a breakpoint after the
  client's last one. The provider writes the tokens between the two at the write tier (1.25x for 5m, 2.0x for
  1h). The client body bills the same tokens as plain input (1.0x). The effect moves `n` tokens from
  `Saved.Input` to `Caused.CacheWrite5m` or `Caused.CacheWrite1h`, so it nets zero tokens and costs
  `0.25 n` input-token units at 5m (`1.0 n` at 1h). It is a cost only. See "A breakpoint the host adds" below.

**When the library adds a rescue.** All three conditions must be true. They are the
conditions of the current `keepaliveSavedUSD`:

1. The keeper sent at least one ping for this thread during the gap before this request
   (`EntryFacts.LastPing` is set).
2. The **request gap** (§5.2), from the previous real request of the thread, is longer than the
   entry's TTL, so without a ping the entry would have expired. The TTL is the lifetime of the
   breakpoint that wrote the entry, so a 1h entry is not rescued after 9 minutes. (With `Provider.ReadSetsTTL`, the TTL of what
   the ping read is the TTL the ping asked, counted from the ping: §5.2, "A read sets the TTL".) And the lifetime
   is `exact` or `minimum`. A `minimum` is taken as the lifetime when a ping is what kept the entry:
   30 minutes is 30 minutes, so a rescue is added after a gap past it. This matches the current
   `keepaliveCreditFloorMs`, which credits OpenAI GPT-5.6+ after its 30-minute minimum. With no ping,
   a gap past a `minimum` does not prove an expiry ([R45](spec.md#r45)), so it gives no rescue, and an `unknown` lifetime never gives a rescue.
   The current code uses the 5m TTL for a 1h entry, which is a `differs` entry ([§10.2](testing.md#102-one-case)).
3. The tokens are the smaller of what the last ping read and what this request read, less the prefix
   named by `EntryFacts.SharedWarm` ([R54](spec.md#r54)). A sibling thread that touched that prefix inside the
   TTL kept it warm without the ping. If nothing is left, the library adds no rescue, and the request stays `hot`.

**A mixed-TTL entry (accountant#56).** A 1h head with a 5m tail, a ping inside the tail's TTL, and a return
after it. The clock calls the head alive, so the request is `hot` without the ping, and the rule above would
give no rescue. The tail expired without the ping, though, so the library adds a rescue for the tail only: the
tokens between the live head and the end of the part the ping read, capped by what the request read past the
head, at the tail's write tier. The head is not credited. A `SharedWarm` prefix drops the whole tail rescue,
not only the shared part: the doubtful figure may only lower a saving (R45).

**A 1h ask the provider bills as 5m (accountant#56).** When the request wrote, read nothing, the bill has
`CacheWrite1h` = 0, and `EntryFacts.TTL` is 5m, every 1h breakpoint of that request held its entry for 5m. The
library prices its tokens at the 5m tier and stores the breakpoints as 5m, so the next request judges the entry
by 5m. The usage split alone is not enough (a host that never fills `CacheWrite1h` looks the same), so the
host's own `EntryFacts.TTL` must agree.

A host that learns the billed lifetime only from the response can state it directly: `Request.LowerTTL(ttl)`, called
after `EndRequest` and before `Compute`. The library lowers `EntryFacts.TTL` and every 1h breakpoint, in the forwarded
body and in the client body, so the request is priced as one whose breakpoints and `EntryFacts.TTL` were the lower ones.
The inference gates above do not apply, because the host speaks from the bill: with a cache read or a 1h write in the
usage, the host's call still lowers, where the inferred rule would not. The host calls it only for a downgrade it has
proved. A turn that wrote nothing has no tier of its own in the bill, so the host uses the thread's last billed tier
(wiring document, W6.6). The engine knows only 5m and 1h, so a `ttl` between them sets the breakpoints to 5m.
`LowerTTL` leaves `EntryFacts.Lifetime` alone.

`HeadLifetimeOneHour(cacheWrite, cacheWrite1h, prev)` is the one rule for deciding what to pass `LowerTTL`, so two
hosts (or two code paths in one host) do not each write their own and drift (cortex#2259, found live: one host's
copy answered the opposite of the other's for the same mixed write). A write is sequential, so a write that mixes a
1h breakpoint with a 5m one still bills its HEAD -- the tokens before the later breakpoint, which the next request
to read this entry reads first -- at 1h: `cacheWrite1h > 0` is the test, not `cacheWrite1h == cacheWrite`. A turn
that wrote nothing answers `prev`, the tier the host remembers from the thread's last write (`true` with no earlier
write to remember, so a read-only turn before any write keeps the asked tier).

**A TTL that is too long is wrong in both directions, not only high (cortex#2136).** A host that does not lower a
downgraded 1h ask gives the library an entry that lives 1h where the provider kept it 5m:

- **Too high.** The library prices a write saving at the 1h write rate, not the 5m rate.
- **Too low.** After an idle gap past 5m, the library thinks the entry is alive (phase `hot`), but the provider
  wrote it again. A change's saving is then priced at the read tier, not the write tier. In the cortex#2136 repro, a
  prune's saving fell from $0.0037 to $0.0008. The cold write is also a `break`. That break costs a saving only when
  §5.2 adds it as a counted break: a change moved the first difference into the extent (row 1), a change ended there
  (row 1, Q12), a reported setting changed the model or a param (row 3), or a model setting ended ("A model change",
  case 2). Otherwise it is in the baseline (row 4), and no figure counts it (§6.6).
- **Too low.** A keep-alive ping that kept a 5m entry alive gets no `rescue`, because the entry looks alive without
  it.

So `LowerTTL` does not only lower a saving, and a missing call is not a safe error in either direction. It is not
an R45 case: R45 is about a lifetime that is only a floor, and this one is an exact lifetime that the host got wrong.

What the request wrote does not enter the rule. An earlier version also required that the provider read
more than it wrote. A long user turn or a large tool result adds to the write and does not change what the
ping kept alive, so that condition removed a rescue the ping had earned (accountant#9).

**The ping and the rescue share one `ChangeID`,** the ID of the keep-alive window. The host passes
it in `EntryFacts.PingWindow`, built by the same rule as the ping's `spend` (wiring document, W4.6). A window whose
pings rescued nothing has only `spend` context operations, so its total is negative. That is the cost of a
ping that was not needed, and it is visible for each thread.

**A longer breakpoint TTL is a bet, and both legs are recorded.** The 1h write premium (2.0× input against
1.25× for 5m) is paid on every request that creates the head entry at 1h, whether or not a later
request ever reads it. The benefit appears only on requests that arrive more than 5 and less than
60 minutes later. Measured over 19,805 production requests, a blanket 1h head cost $773.00 extra on
14,499 creating requests to recover $754.66 on 290 — net −$18.34; size-gating turned it positive.
If the model priced only the reading request, every write that never paid off would be missing, and
the figure would overstate the bet. So, like a keep-alive window:

- **On each 1h-writing request,** the library adds a `ttlPremium` effect for the head's breakpoint TTL
  (`TTL` `1h`, in place of `5m`) and only a cost: `Caused.CacheWrite1h` for the tokens the client body would have written at 5m, less that 5m write (the head, and any token the host's 1h mark moved the same way, see the identity below). Its
  `ChangeID` names the head entry (`"headttl:" + Thread + ":" + head content key`).
- **On each request that reads that entry after the 5m TTL,** the library adds a `ttlRescue` effect with
  the same `ChangeID` and the saving (write → read, §6.2).

A head entry that is written at 1h and never read again has only the cost leg, so its total is
negative — the same visibility a keep-alive window that rescued nothing has.

**The tier moves of a written token (`markPremium`, `ttlPremium`, accountant#49).** A forwarded breakpoint
can change what a token costs without changing the token. Example: the client marks `messages[0]`, the host
also marks the last message. The client body bills the tokens after its last mark as input. The forwarded
body writes them. The library books these moves with two effects. It must book each token once, and at the
tier the client body would have billed it.

*The identity.* Take each forwarded position `i` that the provider wrote (after the read, and not past what the
request cached). Call `j` its position in the client body. Let `f(i)` be the tier the forwarded body billed it
in (write 5m or write 1h, from the breakpoint that writes it, §6.2). Let `c(j)` be the tier the client body
would have billed it in. Let `x` be the tokens both bodies hold there: the smaller of the two sizes. An
operation prices the rest, the content it added or removed. Then:

| `c(j)` (client body) | `f(i)` (forwarded body) | Booked by | Rate (input-token units) |
|---|---|---|---|
| input (after its last breakpoint) | write 5m | `markPremium` | 0.25 |
| input | write 1h | `markPremium` | 1.00 |
| write 5m | write 1h | `ttlPremium` | 0.75 |
| write 5m or 1h | same tier | nobody | 0 |
| write 1h | write 5m | nobody (a saving, left out) | R45 |
| read (a counted `break` covers it) | write | the `break` for read to write 5m; then `ttlPremium` for 5m to 1h | 0.75 (from 5m) |
| read, but the entry was lost early (a `break` in the baseline covers it) | write | the client body lost the entry too, so its tier is the write of its first breakpoint at or after the position; the row for that tier applies | as that row |

Every token is in exactly one row, and no token an operation prices is in any row, so a written token is
booked once: by the operation, by `markPremium`, by `ttlPremium`, or by none. The sum of `Saved - Caused`
over the operations and the counted effects, with the rates applied, equals the bill difference. Check 6 sums
tiers in tokens, so it cannot see a move between tiers. `TestEveryTierMoveIsBookedOnce` is the check with the
rates: a hand-written oracle bills the forwarded body and the client body on a model cache, and the library
must return the same difference for every combination of the table (4,080 of them, and four more sets of block sizes).

Rules that follow from the table:

- **`markPremium` is the input rows.** It is a cost: `Saved.Input` moves to `Caused.CacheWrite5m` and
  `Caused.CacheWrite1h`. The `From` and `To` are the first and the last position of its tokens, `(From, To]`,
  as `break` sets them. A nil `From` is the start of the prompt.
- **`ttlPremium` is the 5m to 1h row,** for every token the client body wrote at 5m and the forwarded body
  writes at 1h, not only the head. A host 1h mark before the client's last breakpoint (client sys 1,000 and m0
  2,000 written at 5m, host 1h mark at m0) moves 3,000 tokens from 5m to 1h: 3,000 x 0.75 = 2,250. The head
  alone is 1,000, so a head-only bound would book 750 and overstate the saving by 1,500. Its `ChangeID` is the
  `headttl:` change when one is active, else the change of the last 1h breakpoint that a reported operation
  covers, else empty. The earlier rule (`n` is `Usage.CacheWrite1h`) booked the same tokens, and also the tail
  the host marked, and the tokens an operation added: this is the correction.
- **Content an operation adds or removes is the operation's.** The position is in both rows' range only for the
  tokens both bodies hold. Example: `headttl` at `system[0]`, a 500-token tool added before the head, the
  provider writes tools and sys at 1h (1,500) and m0 at 5m (1,000). The client body writes sys and m0 at 5m
  (2,000 x 1.25 = 2,500); the bill is 1,500 x 2.0 + 1,000 x 1.25 = 4,250. The difference is 1,750. The
  operation books its 500 at 1h (1,000). `ttlPremium` books the head, 1,000 x 0.75 = 750. The sum is 1,750.
- **A position under a counted `break`** (the client body reads it, the forwarded body writes it) has the
  `break` price it as read to write 5m for all the forwarded tokens there, the added ones too. The 5m to 1h
  step on it is `ttlPremium`'s, on the same tokens.
- **Each part is written at its own TTL (§6.2).** The positions are cut at every forwarded breakpoint. A part
  is written at the TTL of the first breakpoint at or after it. Example: client mark at `tools[0]`, host marks
  at `system[0]` (1h) and the last message (5m): the system tokens cost 1.0 each, the message tokens 0.25
  each. The effect's `TTL` field is `1h` when any part is 1h.
- **The caps.** The tokens of `markPremium` are cut to `Usage.CacheWrite`, the 1h tokens of both effects to
  `Usage.CacheWrite1h`. The cut has two sources: the usage is smaller than the positions, or an operation
  priced part of them (the smaller size is used). The cut takes the 5m parts first, so the dearer part stays
  booked. A 1h breakpoint counts as 1h only up to `Usage.CacheWrite1h`: a bill with fewer 1h writes than the 1h
  breakpoints name shows the provider wrote the rest at 5m, so the rest is booked at 5m. It is the bill's
  figure.
- **Two breakpoints at one position with different TTLs:** the first in list order is booked, as `writeBP` does.
  The input is rare. A host that sends both gives the library no way to tell which the provider used.
- **Rounding:** the bytes of each row are added first and converted once, so rounding costs one token a row.
  The conservation check allows that tolerance.
- **A cold request pays it too.** The client body writes up to its own last breakpoint and bills the rest as
  input, so the tail is still 1.0x there. The premium does not depend on the phase.
- **No premium** when: the provider wrote none of the positions (the host's mark is inside the previous
  read); the forwarded body has no breakpoint; the usage shows no cache tokens at all; or nothing was cached.
  With no client breakpoint the provider caches the whole prompt (§5.1), so the client tier is write 5m: the
  host adds no input to write move, only a 5m to 1h one.
- **Arithmetic:** 3,016 tokens after the client's mark, 5m. Client body: 3,016 x 1.00 = 3,016. Forwarded body:
  3,016 x 1.25 = 3,770. The mark costs 754 input-token units. At 1h the write is 2.0x: it costs 3,016.
- **What the table does not book (both can only lower a saving, R45).** (1) The previous request left an
  entry marked after the client's last breakpoint. The host's mark lets the provider read it, and the client
  body could not. That read is a saving; the inverse effect is not booked. (2) An operation adds content in
  the first block of a warm request, inside a prefix the `break` already moved. The `break` and the operation
  price that content at different tiers; the base commit books the same figures. In the table these are the
  118 combinations marked lower than the truth, and the library is never higher.
- **The ChangeID** of `markPremium` is the `ChangeID` of the applied operation whose forwarded span covers the
  last forwarded breakpoint, or empty when none does. The library cannot tell a host's breakpoint from the
  client's, so it names the last one: the provider writes up to it. This is attribution only; it moves no
  priced figure. The attribution rule (§6.5) allows both.
- **The ChangeID** of a `ttlPremium` with no active `headttl:` change is the change of the last 1h breakpoint
  that an applied operation, reported or active, covers (the scan goes on past a 1h breakpoint no operation
  covers), or empty.
  Attribution only.
- **Relation to the next request (`markPayback`, accountant#52).** The entry this request wrote up to L_f is
  read by the next request. The client body has no entry there: its last breakpoint is earlier, so it bills those
  tokens as input. No operation prices them, and no earlier text said which effect owned them, so the bill was
  below the baseline by the whole benefit. The next request now gets a `markPayback` effect. It covers the
  forwarded positions after B* that the provider read and that both bodies hold. For each, the client body's
  tier decides the move:
  - No client breakpoint would cache it: `n` tokens move from `Saved.Input` to `Caused.CacheRead`.
  - A client breakpoint would write it: the client moved its own breakpoint past the host's mark (Claude Code
    does this on every turn). The client body has no entry there to read, so it would write those tokens
    again. They move from `Saved.CacheWrite5m` or `Saved.CacheWrite1h` (the TTL of that client breakpoint) to
    `Caused.CacheRead`.

  The read past B* caps the sum: `Usage.CacheRead` minus the tokens up to B*, which the client body reads too.
  The cap cuts at the end, in position order: the read extent is taken within a tolerance, so the last
  positions may be ones the provider wrote, not read. The provider reads a prefix of the forwarded body, so
  at each position the read left is the read past B* minus every forwarded token before it, including
  content only the forwarded body holds.
  B* itself must not count the host's entry. The previous extent goes into B* through `clientExtent`: when a
  host mark wrote the part past the previous client's last breakpoint, the extent ends at that breakpoint.
  Otherwise a client breakpoint after the host's mark could look back to the host's entry, B* would land on
  the mark, and no position would be after B*.
  **The moves end at a host mark** (accountant#136). A host mark is a breakpoint of the previous forwarded body
  that is not a breakpoint of the previous client body. The last position that can move is the last host mark
  that is still in the prefix this request shares with the previous forwarded body: before the first
  difference, or anywhere when the read matches the previous extent (within the tolerance of `extent`). A
  matching read is the full-read case of §5.2: the difference is the hash of a moved cache mark, not content.
  With no such mark there is no `markPayback`. This matters when two conversations share one thread (a host
  that files a session's side calls under one thread). The provider reads each conversation's own entry, so
  the thread's previous body is not the one the provider read. The read then either ends short of the
  previous extent, from a body that differs early, or it is longer than all the previous request cached. In
  both cases it came from an entry the previous request did not write, and no host mark of it wrote those
  tokens. Without the rule, B* fell to the system prompt and every read token past it moved from a 5m write
  to a read. The rule only lowers a saving (R45). One limit stays: when the two conversations are within the
  tolerance of each other in size, a read from the other one can match the previous extent. Then a host mark
  past the first difference counts. The B* rule of §5.2 takes the same evidence and has the same limit.
  Its `ChangeID` is the `ChangeID` of the operation of this request that covers the previous request's host
  breakpoint, or empty. It is an approximation: the operation that covered the breakpoint when the entry was
  written may not be reported now, and attribution is all it affects, not the token count (as for `markPremium`).
  A request that already holds a rescue (a ping rescue or a mixed-TTL tail rescue) or a `ttlRescue` is
  not given one: they book their own tokens, and a token is in one effect only. Where the provider does not find the host's entry (the 20-block lookback), the bill shows no read
  there, so `n` is 0. After the TTL the entry is gone and there is nothing to read. A `ChangeID` that keeps the
  premium shows a negative total until a later request reads the entry, and a positive one after
  (a 1h mark breaks even at the third turn).
- **A removed client breakpoint is not priced.** The inverse (the client body writes the tokens, the forwarded
  body bills them as input) would be a saving for the host, not a cost. Leaving it out can only lower a saving,
  which is the safe direction (R45). It is a separate effect and out of scope here.

### 4.5 Changes that end

A change can remove content that earlier changes had already reduced. Example: on turn 12 a
summary replaces messages 0 to 8, and messages 3 and 5 were reduced by `mask` and `coref`.

**A change ends when `Compute` stops applying it.** The context operator reports a change once (D14), so
after that it cannot report that the change ended, and there is no field that names the change
that ended it. `Compute` has to find the end by itself, and drop the change from the state of the
thread. **The rule that finds the end is decided** (§11, question 12): `Compute` infers it from the
bodies and the splice. What follows describes what must hold once the end is found.

1. **The price.** Each request is priced from its own cache result (D6). A change that has ended saves
   nothing on later requests. Its total until then does not change, so a change that did not pay back
   before it ended shows a loss.
2. **No double count.** Each context operator's change is measured at its own input ([R29](spec.md#r29)), and the sum
   check tests the total (§6.5, check 1). So the tokens are counted once, in either pipeline order:

   | Pipeline order | `mask` | `coref` | summary | Total |
   |---|---|---|---|---|
   | Summarizer first (cg's `medium`, `high`, `xhigh` presets) | ended | ended | 40,000 → 1,500 = 38,500 | **38,500** |
   | Summarizer after the reducers | 3,940 | 19,950 | 16,110 → 1,500 = 14,610 | **38,500** |

   The order changes **who gets the credit**, not the total. Credit follows pipeline order ([R25](spec.md#r25)).
   In cg's presets the summarizer runs first, so it gets all of it: the reducers find their content
   gone, so `Compute` must not apply `mask` and `coref` again.
3. **A restore.** If the summary is reversed (a restore, or the summary is dropped), the earlier
   changes are back in the body. The context operator reported them once, and does not report them
   again, so `Compute` has to apply them again from the state, or they stay missing. This is the case
   that tests the end rule: a change that `Compute` dropped for good cannot come back (§11, question 13).

**What happens if `Compute` gets it wrong.** If it applies a change that has ended, the sum check fails
on that request, because the context operations remove more than the client body held. If it drops a
change that is still there, the sum check fails because the context operations remove less. Both are
reported in `Result.Checks`, and pricing goes on (§4.6).

**Why a change stopped** is not on the context operation. A report can find it: the change last appeared at
position P on request N, and request N+1 has a change whose span covers P (`At` and `MessageSplice`).
That is a question for a report, not for a price, so the report answers it.

### 4.6 Replays: who remembers past changes

**A context operator reports a change once, on the first request of the change. The Tracker remembers
it, for each thread. `Compute` applies it again on every later request of the thread, until it ends
(D14).** The context operators report less. They do not repeat a change on each request.

**What the old rule was, and why it is replaced.** The old rule was the opposite: each request listed
every change in its body, fresh or replayed, and the context operator was the only one that
remembered. The reason was that the context operator sees the content. It re-applies each change on
every request anyway, because the client sends its whole transcript on every turn, so it already knows
every change in the body. The cost of that rule was size: a replayed context operation repeated about
200 bytes on every request, and every context operator had to carry the replay in its report. The new
rule removes that cost. It moves the memory to a place that cannot see the content.

**The risk, stated plainly.** The old design rejected a register of past changes in the host,
for this reason: it must move positions after each `MessageSplice`, find which changes a
summary ended, and drop changes when the agent compacts its own transcript. It cannot see the content,
so it cannot tell whether a change is still in the body, and a wrong guess is silent. That reason still
holds for the Tracker. It is the risk of the new rule. What the new design does about it:

1. **A wrong guess is no longer silent in sizes.** `Compute` has the size of every position of the
   client body and of the forwarded body (taken in `BeginRequest` and `EndRequest`, §6.1). The sum check (§6.5, check 1)
   compares them with the sum of the context operations, those reported now and those applied again. If
   `Compute` applies a change that has ended, or misses one that is still there, the sums differ and
   the check fails on that request. The conservation check (check 6) fails too.
2. **What the checks do not catch.** A check works on sizes for each section. Two errors of the same
   size in one section cancel out. The checks also do not say which change is wrong. And a failed check
   does not stop pricing: the figure is still produced, with the failure in `Result.Checks`. (Exception: an operation with a size above the bounds of §6.5 check 13 is not priced.)
3. **The end rule is an inference.** `Compute` must find by itself that a change has ended, because the
   context operator reports nothing after the first request (§11, question 12). A change that ends
   with bytes identical to the changed form is not found. For that case the guard in point 1 is the
   only protection, and it detects an error after the fact. It does not prevent one.

**A lost state does not heal by itself.** This is new, and it is the main cost of the rule. If the
Tracker loses a thread's state (a restart, an eviction, a thread that is created again), the context
operator does not report the change again. The change stays missing for as long as it lasts. Every later
request of the thread fails the sum check, and its saving is too low, until the change ends. Under the
old rule, one missing request was only one missing figure, because the next request listed the change
again. How the state recovers is open (§11, question 13).

**Re-pricing an old request needs its state.** The old design could price an old request again from
that request alone. Now `Compute` also needs the state that the thread had at that time. A replay of
a session must start from the first request of the thread, or from a stored state. The session archive
has gaps (`droppedEvents`). One lost request there makes every later request in a replay wrong, so the
archive alone cannot rebuild the state.

**A request that does not reach `Compute`.** A request can fail before the response (an upstream error, a
client that hangs up), and then `Compute` is never called. The change it reported would be lost, and
the context operator does not report it again. So `EndRequest` stores the reported `rewrite` and
`setting` operations in the `ThreadState` as active, with a `Version` bump, and `Compute` does not
store them again. A reported operation replaces the active one with its `ChangeID`. So a retry that
reports the same change writes nothing and leaves `Version` alone, and a request that reports no change
writes nothing. A reported rewrite also replaces an active rewrite under another `ChangeID` when the
two claim the same span: the same `Operator`, the same position, the same spans (when there are any;
each one's own section and range and its before/after sizes), the same before/after sizes, the same
`BeforeHash`/`AfterHash`, the same `SetsTTL`, and the same `MessageSplice` (nil on both sides, or equal
by value; accountant#249). This covers a host that reports one
change under two `ChangeID` forms across requests (for example, a relabel whose ID gains or loses an
index). Without it, the old `ChangeID` stays active next to the new one, both claim the same bytes, and
the sum check fails until an end rule happens to fire for the old one. The rule is scoped to rewrites:
a setting carries its identity in `Settings`, not in a position or a size, so every setting of one
Operator would otherwise match every other setting of that Operator, which is wrong. When the match
drops an active rewrite that was not `DryRun`, the new `ChangeID` keeps the old one's `FirstApplied`
entry (§4.6's "replays" rule below), so the change does not look newly applied just because its
`ChangeID` form changed; a `DryRun` rewrite still looks new when its `ChangeID` form changes, because
it was never applied. The rule also does not catch a form switch after an earlier change in the same
section ended: that shifts positions, so the active rewrite's position no longer matches the new
report's, the two fail to match, and the sum check fails as it did before this rule existed. The
request's own copy of the state is taken after the store, so `Recomputed` (R53) is
true only when another request replaced the state after that. **Parallel requests:** a change is in the
state from `EndRequest`, so two requests of one thread in flight with different `ChangeID`s see each
other. When A calls `Compute` after B called `EndRequest`, A's result has `Recomputed` set and prices
B's change as active next to its own. If both touch the same content, A's sum check fails. A retry with
the same `ChangeID` does not do this (R53). The fingerprint and the cache state still
change only in `Compute`, because they need the usage. A request with no usage therefore advances the
active list and nothing else.

The fingerprint can be older than the stored change. So the end rule (§4.5) does not count content that
the client only appended after the end of the fingerprint's body as an edit.

**What stays in the state after a request.** The Tracker keeps the context operations that are still
applied on the next request, and drops the others:

| Context operation | Kept in `ThreadState.Active` | Why |
|---|---|---|
| `rewrite` (tool-prune, mask, a summary) | yes, until it ends | The client sends the same transcript again, so the change applies again on every later request |
| `setting` (model, effort) | yes, until the setting changes again. A `model` setting also ends on the first request with a known model that is not its `To`. A new spelling of the same model (the same `ModelKey`) does not end it. The operation leaves as a whole, with any other key it changed (accountant#80) | The setting still holds on the next request |
| `spend` | no | A model call happened once. Only its `ChangeID` is kept, to join it with the later saving |
| a cache effect | no | It is not an operation. `Compute` finds it for one request and returns it in `Result.CacheEffects` |
| a `rewrite` or `setting` with `DryRun` | yes, as `DryRun`, until it ends | A component in observe mode computes the same change on every request. If it were dropped, "would have saved" would show on the first request only, and an applied change would add up on every request, so the two could not be compared. It is never counted in totals ([R12](spec.md#r12)) |
| a `rewrite` that has ended | no | See §4.5 |

**From observe to enforce.** When the plugin leaves observe mode (a config reload), the change is
applied from the next request on, but the context operator does not report it again. So the
framework reports the switch: on the first request after it, it reports the plugin's active
`ChangeID`s again with `DryRun = false`. The Tracker replaces the `DryRun` entry with the applied
one, under the same `ChangeID`. The forwarded prefix changes at the first such position, so §5.2
row 1 adds a break with that `ChangeID`. That is the real cost of leaving observe mode.

So the state grows with the number of changes that are alive in the thread, and not with the number of
requests. If nothing ever ended, it would grow with the session. That is why the end rule (§11,
question 12) decides whether the memory is bounded: a change that is not found ending stays.

**What does not change.**

- The tier comes from the position and the cache state (§6.2, D1). The library does not need to know
  that a change is applied for the first time.
- `ChangeID` is the same on every request that carries the change ([R22](spec.md#r22)). It is the key that joins the
  first report to the later requests.
- A change keeps its context operator ([R51](spec.md#r51)), so its saving stays with the same plugin.

**A stateless context operator.** tool-prune keeps no state. It reads its `remove` list from config and
removes the same declarations from every request. It reports the change once. `ChangeID` is a hash of
the removed set and the config, so it is the same for the same config. The Tracker holds the rest.

**A config change of a stateless context operator.** A new `remove` list (for example, a hot reload) gives
a new `ChangeID`. The old change ends and a new one starts. `Compute` learns that the old change
ended by the end rule (§11, question 12). If the new list removes a declaration
that the old list kept, the forwarded body changes inside the cached prefix. The library then adds
a break that carries tool-prune's `ChangeID` (§5.2). That is the real cost of the config change.

## 5. Comparing requests

The comparison is **internal to the library**. It is not part of the public API. `accountant.Compute` runs it
first: it compares this thread's previous request with the current one, and finds B\*, a break and
the cache state. Then it prices with them. The host does not call it and cannot pass in a B\* or a
phase of its own, so every host derives them by the same rule. The host keeps the fingerprints,
finds the previous one by `thread.Key`, and keeps it in the thread's `ThreadState` (§6.1, wiring W5).

```go
// unexported
func compare(prev *Fingerprint, cur Fingerprint, ops []Operation, usage Usage, facts EntryFacts) (boundary *Position, effects []CacheEffect, phase CachePhase)
```

`prev` is the fingerprint of **this thread's** previous request, or nil. The library does no
matching of its own. `ops` are the request's context operations, reported and active: the break takes the `ChangeID`
of the one that changed the first differing position, or of the `setting` context operation. The results
come back in `Result` (§6.3): `Boundary`, `Phase`, and the break and any rescue as `CacheEffect`s.

### 5.1 The counterfactual boundary B\*

The provider reports this request's cache boundary as `cache_read`. But a plugin's cache break
moves it: in the coref example, `cache_read` stops at `messages[5]` because of the coref change.
Without it, the cache would have read through `messages[11]`. So the library needs **B\***, the
boundary that would have applied if no plugin had changed anything:

```
x  = min( prevCachedExtent,   // what this thread's previous request left cached, in client space
          clientFirstDiff )   // the last position before the client changed its own body
B* = the last client breakpoint at or before x   (with no client breakpoint, every position is one: B* = x)
B* = 0 when the cache expired, or when the body has breakpoints and none is at or before x
```

**The usage can overrule the hashes.** If `Usage.CacheRead` covers the whole of `prevCachedExtent`, the provider
read everything the previous request cached, so nothing in it was broken. A difference the hashes show inside that
extent is then not a difference in content. The host hashed something that moved, for example a cache mark on a
message the client did not change. In that case B* is the end of `prevCachedExtent`, not the start of the body.
The full read proves only that no content changed, so this is the capped extent below: it does not give the client
body the host's entry.
Without this rule every saving replayed on the request is priced at the write rate, although the provider read
those tokens (accountant#21). A client edit inside the extent makes the provider read less, so the rule does not
apply to it.

All three terms are in client space (§4.3). `prevCachedExtent` is the previous request's cached
extent, mapped from its forwarded body back into its client body through its splices. That is the
extent the client body would have left cached with no context operator: a change that shortened the
previous body does not shorten it.

**A host mark does not extend it.** When a breakpoint the host added wrote the part of the previous extent past
the previous client's last breakpoint, `prevCachedExtent` ends at that client breakpoint (`clientExtent`). The
client body has no entry past it. Without the cap, a client that moves its own breakpoint to the newest message
looks back to the host's entry, B* lands on the host's mark, and the next request books no `markPayback`
(accountant#52, §4.4). The cap also changes the tier of an operation between the two marks on the next request:
the client body would write those tokens, not read them.

**Why B\* snaps to a breakpoint.** The provider reads the cache only up to a breakpoint (§6.2). If
the client edits `messages[5]` and its last breakpoint before that is the end of `system`, the
counterfactual read ends at the end of `system`, not at `messages[4]`. The breakpoints are the
client's own (`BeginRequest`, §6.1), because the counterfactual is the client body as sent. Without
this rule, every saving between the breakpoint and `x` would be priced as a read when it would have
been a write.

**Provider details that lower B\* further.** The formula uses the breakpoints only. Two facts in
[`cached-prefix.md`](cached-prefix.md) can make the real read shorter: the Anthropic lookback of 20
blocks, and the minimum cacheable length. The library applies the minimum length in the tier rule (§6.2), not in B\*. When the host sets
`EntryFacts.MinCacheable` (512, 1024, 2048 or 4096 tokens, by model), content is written only at the first
breakpoint at or after it whose prefix reaches that length. Prefixes are cumulative, so a later breakpoint can
cache what an earlier, shorter one cannot. When no breakpoint reaches the minimum, the provider caches nothing
and the content is `Input`. With `MinCacheable` = 0 the host named no minimum and nothing changes. The library
also treats the **forwarded** body as uncacheable when its usage has `CacheRead` + `CacheWrite` +
`CacheWrite1h` = 0 and `Input` > 0. The usage says nothing about the client body, so that rule does not
apply to saved tokens. It does not model the lookback window. A
breakpoint more than 20 blocks after the previous entry can miss with an unchanged prefix, and the
library then prices too high a read. Shadow differences of this kind go to the case list ([§10.3](testing.md#103-what-makes-the-list-exhaustive) C).

On OpenAI models before GPT-5.6 there are no explicit breakpoints: the provider caches the longest
prefix it can, in steps of 128 tokens. For those models, the host passes no breakpoint. With no breakpoint
every position counts as a breakpoint (§6.2): B\* is the last position at or before x, and the read and
cached extents try every position. The extent tolerance absorbs the 128-token rounding. A host that passes
an implicit breakpoint gets the breakpoint pricing (a break moves read to write), which OpenAI does not bill.

Three conditions apply the rule, each with its own scope:
- **Candidates** (read and cached extents, setting-break start): this request has no *forwarded* breakpoint.
  The extents describe what the provider did with the forwarded body, so only that body matters.
- **Cached extent counts Input too**: this request has no *forwarded* breakpoint and the whole prompt (input + cache
  read + cache write) reaches `EntryFacts.MinCacheable`. The provider then caches the whole prompt it
  processed, read or not. A shorter prompt is processed without caching. The minimum applies to the prompt,
  not to the input part alone.
- **B\***: this request has no *client* breakpoint. B\* is a property of the client body, so B\* = x.

The host keeps one fingerprint for each thread: the most recent request of that thread (wiring document, W5.2).

```go
type Fingerprint struct {
    Thread    string
    At        time.Time // the start of the request; the request gap is measured from it (§5.2)
    Client    Body      // client body, before any plugin
    Forwarded Body      // body as sent upstream
    ClientBreakpoints, ForwardedBreakpoints []Breakpoint
    Cached    Position  // extent cached after its response: cache_read + cache_write (plus input when the request has no forwarded breakpoint and its whole prompt reaches `MinCacheable`), in forwarded space
}

// Body lists every position in hash order: tools, then system, then messages. The slice index is
// the position, so PosHash does not repeat it. Start gives the first index of each section.
type Body struct {
    Start [3]int
    Pos   []PosHash
}

type PosHash struct {
    Hash   uint64 // cumulative: equal hashes mean an equal prefix up to this position
    Bytes  int32
    Media  int32 // the base64 image/document part of Bytes (Anthropic source blocks and data URLs); not in the hash
    Opaque int32 // the opaque part of Bytes (thinking signatures, D15); not in the hash
    OpaqueCounted int32 // the part of Opaque the host counted (D16); not in the hash
    OpaqueTokens  int32 // the host's tokens for OpaqueCounted (D16); not in the hash
    Unseen int32 // media blocks that hold no bytes but are billed tokens: an image by url or file id, a PDF; not in the hash
}
```

```go
// NewBody hashes one body in hash order, so every host builds the same Body for the same bytes.
// The host calls it for the client body (before BeginRequest) and for the forwarded body (before
// EndRequest).
func NewBody(tools, system, messages [][]byte) Body

// NewBodyCounted is NewBody with the host's count for each thinking block (D16). count is called with
// the OpaqueKey of each opaque string; ok false keeps the fixed price. A nil count is NewBody.
type OpaqueCount func(key uint64) (tokens int, ok bool)
func NewBodyCounted(tools, system, messages [][]byte, count OpaqueCount) Body

// OpaqueKey is the key of one opaque string in the host's table. SplitOpaqueTokens splits one
// response's thinking tokens between its blocks by signature length; the parts add up to tokens.
func OpaqueKey(s string) uint64
func SplitOpaqueTokens(opaques []string, tokens int) []int
```

The fingerprint itself is built inside `Compute`. `Cached` comes from the usage, which arrives only
after the response, so no earlier call can build it. `Compute` keeps the result in
`ThreadState.PrevPrint` for the next request.

`PosHash` is 32 bytes in memory (8 for the hash, then 4 each for the size, the media size, the opaque size, the counted opaque size, the count and the unseen blocks). It holds hashes and sizes only ([R2](spec.md#r2)).

### 5.2 Classifying a break

`fwdFirstDiff` is the first position where this thread's previous forwarded body differs from this
request's forwarded body, in forwarded space. `clientFirstDiff` is the same comparison on client
bodies, in client space. A body that only grew at the end has its first diff at the old end of the
body. `prevExtent` is the previous request's cached extent (`Fingerprint.Cached`).

Before a diff is compared with `clientFirstDiff`, it is mapped into the same space (§4.3).

**A diff breaks the cache only if it is inside what was cached.** A normal turn appends messages, so
both first diffs are at the old end of the body, after `prevExtent`. That is no break: the new tail
is written in both bills, and the tier rule (§6.2) already prices it. So rows 1 and 2 need a diff
**at or before `prevExtent`**.

**Two gaps.** The library finds two gaps from the times it holds. Both are measured from the
*start* of a request, because the provider measures the TTL from the start of the request that wrote
or read the entry:

- The **request gap**: from the start of the thread's previous real request (`PrevPrint.At`) to the
  start of this request. It says whether the entry would have expired **without** a ping.
- The **entry gap**: from the later of `PrevPrint.At` and `EntryFacts.LastPing` to the start of this
  request. It says whether the entry is alive **with** the pings that were sent.

Row 6 is checked first: with no previous fingerprint, no other row applies. The other rows are
checked in order, and the first match wins.

Rows 2, 4 and 5 set `InBaseline` on the break: the client body would have had the same break, so it
is on the record but is not part of the bill difference (§6.3). A row 1 break with no `ChangeID` (the
change ended, Q12) does not set it: the client body would have read that prefix, so the break counts.
A model change changes these rules in rows 1, 3 and 4 (see the next paragraph).
A host that sums cache effects into a net skips each break with `InBaseline`.

A row 1 break also sets `InBaseline` when its rewrite span starts at or before the baseline cut
([R58](spec.md#r58), [§6.9](#69-the-compaction-point-of-the-baseline)): the baseline's own compaction
would have rewritten that span too, cold. The cut gives one such break, not one for each rewrite in
it; §6.9 "The rule" step 6 has the detail.

**A model change** (accountant#69). The request names a different model from the thread's previous one.
The provider keeps a cache for each model, so the whole prefix misses. Rows 1, 3 and 4 then decide who
pays from the `setting` operations with a `model` key, not counting a `DryRun`. The first case that
applies wins:

1. **A well-formed one is reported on this request: a plugin (an inference router) changed the model.**
   Rows 1 and 3 add the break of that operation, as row 3 describes. Row 1 does not name the change at
   `fwdFirstDiff`, and row 3 does not name another reported setting.
2. **This request ends an active one, or a reported one fails a check.** An active setting ends when the
   previous request ran on its `To` and this one does not: the model went back without the plugin
   (Q12). That request also removes the setting from `Active` (§4.6, accountant#80), so a later
   switch by the client cannot match its `To` again. A request with no model does not keep the
   setting alive: it ends on the next known model that is not its `To`. A reported one that fails a check cannot be priced (§6.4). The break counts, with no
   `ChangeID` and no `Cause`, so the doubtful figure lowers the saving and does not raise it
   ([R45](spec.md#r45)).
3. **Else the client changed the model.** The client body misses too. The break has no `ChangeID`,
   sets `InBaseline` and sets `Cause` to `model_changed`. An active setting whose `To` was not the
   previous model ended on an earlier request, so it does not change this case. Case 2 removes an
   ended setting from `Active`. This rule still applies when the `To` is written in another
   spelling than the model (an alias), or when an older version saved the state.

Row 2 is unchanged in each case: its break is already in the baseline.

| # | Comparison | Result |
|---|---|---|
| 1 | `fwdFirstDiff` ≤ `prevExtent`, and `fwdFirstDiff` < `clientFirstDiff` | A plugin broke the cache. Add a break with `at: fwdFirstDiff` and the `ChangeID` of the context operation, reported or active, that changed the position `fwdFirstDiff`. When several operations cover it, the one whose change is new on this request pays (`FirstApplied` is this request). An operation that forwards what an earlier request already forwarded cannot move the first difference, so it pays only when no new change covers the position (context-guru#1351). |
| 2 | `clientFirstDiff` ≤ `prevExtent`, and `fwdFirstDiff` ≥ `clientFirstDiff` | The client changed its body inside the cached prefix. Add a break with no `ChangeID`. |
| 3 | A `setting` context operation changed the model or a param (`effort`, `thinking`) since the previous request, and `Usage.CacheRead` is below the read that the forwarded body and the phase predict | Add a break with the `ChangeID` of the `setting` context operation. The break starts at the earliest `SettingChange.At` of the operation, snapped down to the last breakpoint before it (§6.2), because the bodies are equal there and no hash shows the position. If `At` is nil, the break starts at the read the usage shows and `penalty_unknown` is added (§6.4). If the operation changed several settings, the break names the operation, not one setting: the library cannot say which of them caused it. This is the one cost of a param change that can be measured. |
| 4 | No diff inside `prevExtent`, the phase is `hot`, but `Usage.CacheRead` is below the read the phase predicts: the end of `prevExtent`, snapped down to the last forwarded breakpoint at or before it. When the request is more than 5 minutes after the previous one, the prediction is cut at the head (the end of the first forwarded breakpoint group that is held at 1h): a 5m part past the head has expired | The entry was lost early (eviction, the lookback window, another reason the library cannot see). Add a break with no `ChangeID`; set `Cause` to `model_changed` when the model differs from the previous request's and no operation changed it (see "A model change" above). A one-block tolerance absorbs the read step of the provider (128 tokens by default, `Provider.ReadGranularity`). |
| 5 | No diff inside `prevExtent`, and the phase is `cold` | The cache expired. Add a break with no `ChangeID`, so the expiry is on the record ([R31](spec.md#r31)). It moves no tokens: B\* = 0 already prices every position as a write (§6.2), so the range from the read extent to B\* is empty, and the expiry is not counted twice. |
| 6 | No previous fingerprint for this thread | First turn of the thread with no `Inherits`, or a restart: no break is added. B\* is unknown (§6.4). |

The phase is found **before** the rows, from the gaps. It is the **cache state** that `Compute` uses ([R36](spec.md#r36)).

**Which TTL.** The clock judges the entry the previous request *wrote*. In the table, "TTL" is the TTL of that
entry, not `EntryFacts.TTL` of the current request (accountant#41). A 5m entry that a request asks to keep at 1h
is still expired after 30 minutes. A 1h entry is alive after 10 minutes, whatever TTL the new request asks for.
`CacheState.EntryTTL` keeps the `EntryFacts.TTL` of the writing request. A state from before that field (zero)
falls back to the current `EntryFacts.TTL`.

**A read sets the TTL (`Provider.ReadSetsTTL`, accountant#105).** By default a part of the entry lives as long
as the breakpoint that wrote it. Some providers differ: a read sets the TTL of what it reads, to the TTL of the
reading request. A host sets `Provider.ReadSetsTTL` for such a provider. The default keeps the write-time rule.

Evidence (AWS Bedrock, through a litellm gateway, Haiku 5.5, Sonnet 5.5 and Opus 5.5, 2026-11-19, every step with a
distinct body):

- A request that asks 1h on a prefix cached at 5m is a read, not a write (15 of 15 runs). `cache_read` is the
  full prefix. Only the tokens after the old extent are billed at the 1h write rate.
- After that read the entry was read again at +7 min. A plain 5m entry was read at +60 s and gone at +7 min.
- After a 1h read, a later 5m read set the entry back to 5 minutes (gone at +7 min).
- So the TTL of an entry is the TTL asked by the last request that touched it, read or write. A read costs the
  read rate at either TTL.

Anthropic first-party is not measured. Octomind (one run for each model, 2026-10-31) saw a 5m to 1h switch rewrite
the full prefix: `cache_read` 0 and a full 1h write. A host keeps `ReadSetsTTL` false there.

How the library models it:

- **A real request** needs nothing new. The state keeps its breakpoints (`ForwardedBreakpoints`), and the next request
  judges each part by the TTL of the last request that touched it. A real 1h read stores 1h. A later real 5m read
  stores 5m.
- **A keep-alive ping** is not a request, so the state does not hold it. The host passes the TTL the ping asked in
  `EntryFacts.PingTTL` (`Ping.TTL` and `PingFacts.PingTTL` carry it). The ping lives for one request: the next
  request's own breakpoints replace it.
- **With `ReadSetsTTL` and `PingTTL` set,** each part the ping read (up to `PingRead`) lives `PingTTL` from
  `LastPing`, not its own TTL from the previous request. A 1h ping on a 5m entry makes the entry last until 1 hour
  after the ping. A 5m ping on a 1h entry ends it 5 minutes after the ping.
- **The rescue** is the keep-alive `rescue` of §4.4, with the `ChangeID` of the ping window. It is not a
  `ttlRescue`: that kind belongs to a `headttl:` change on a real request. The rescue is credited when the request
  gap is past the TTL that wrote the entry and the entry gap (from the ping) is inside `PingTTL`. A return within
  5 minutes of the write is alive without the ping and gets no rescue. A return after `PingTTL` finds the entry cold.
- **No premium.** A ping that asks 1h and reads writes nothing at 1h, so no `ttlPremium` exists to book. The ping's
  own cost is a `spend` that the host prices from the ping's usage.
- **`PingTTL` must be 5m or 1h.** The engine prices no other lifetime. Another value is the host's risk: the library
  uses it as the clock of the ping as given.
- **A stale ping is ignored.** A ping that started before the previous request (`LastPing` not after `PrevPrint.At`)
  kept nothing: that request wrote the entry after it. `PingTTL` is then ignored, as if it were 0 (R45).
- **Known limits.** Only the last ping is known, so an earlier ping that asked 1h and a later one that asked 5m give
  5m, which is the right answer. A real request that reads at 1h books no rescue (the `headttl:` path books
  `ttlRescue` for that case). If the ping wrote at 1h (a first-party style rewrite), the host's own usage shows it
  and the library books no premium for the ping.

**Mixed TTLs.** The entry has one part for each breakpoint of the previous request, and each part lives for the TTL
of its breakpoint (`Breakpoint.TTL`, accountant#40). The prefix up to a 1h breakpoint is alive for 1h, the prefix up
to a 5m breakpoint for 5m. After 10 minutes a 1h head is alive and a 5m tail has expired. The phase is `hot` when any
part is alive, and the `Extent` is the end of the last live part (the head, here). The part beyond the last
breakpoint, up to the extent, has `EntryTTL` (`EntryFacts.TTL` of the writing request). A breakpoint whose TTL is
not "5m" or "1h" (empty, or a typo in a stored state) also takes `EntryTTL`, with no warning. With a ping, the entry
gap is compared with the longest TTL of the entry. If one part is alive on the clock and a ping kept another part
alive, the clock-alive part wins: the phase is hot, there is no ping rescue, and the window is under-credited (the
safe direction).

**A read extends a live head.** When some part is alive on the clock, a billed read that covers the prefix of a
clock-dead part (the 5m tail of a mixed entry) still extends the extent to that part. The 1,500 tokens of a tail change
that the provider read are priced at the read tier, not as a 5m write. The read only lowers a saving (R45).

**A fork** is seeded when the gap is within the longest part TTL of the parent's entry, the same rule. A fork that
keeps only the 1h head of a mixed entry (and changes the 5m tail) is not seeded: the seed needs the whole extent.
That is the safe direction (`unknown`).

**The current request's `Facts.TTL`** must be above 0 for the clock branch and for the fork seed. With 0 the phase is
`unknown` (a read can still prove it hot), whatever the state holds.

**A billed read beats the clock.** When `Usage.CacheRead` covers the prefix of a part (with the tolerance of
decision 7), that part was alive: the provider read it. The clock then loses at any gap, not only within 10 seconds.
Reasons: the provider measures the TTL from the end of the previous response, and the library measures from the
start of the previous request, so a long streamed response puts the gap past the TTL while the entry is alive.
Clock skew and queue time act in the same way. The usage is the provider's own evidence, and it can only lower a
saving (R45).

| Case | `CachePhase` | `Extent` |
|---|---|---|
| A previous fingerprint exists, and the request gap ≤ TTL of at least one part of the entry | `hot` | the end of the longest live part (`prevExtent` when all are live) |
| A previous fingerprint exists, the previous request cached nothing (its cache state was `cold`), and the request gap ≤ TTL | `hot` | empty: nothing can have been lost |
| A previous fingerprint exists, the previous request cached nothing, the lifetime is `exact`, and the request gap > TTL | `cold` | nil |
| A previous fingerprint exists, request gap > TTL, entry gap ≤ TTL, `PingRead` is set (or derived from `PingUsage`, below), and the lifetime is `exact` or `minimum`. The rescue also needs condition 3 of §4.4 | `hot`, and the library adds a rescue with `ChangeID = EntryFacts.PingWindow` (§4.4) | `PingRead` |
| A previous fingerprint exists, request gap > TTL of every part, the lifetime is `exact`, no ping qualifies, and `Usage.CacheRead` covers the prefix of a part | `hot`. The provider read the entry, so the clock is wrong (clock skew, queue time, a long response). No rescue | the end of the longest part the read covers |
| A previous fingerprint exists, request gap > TTL, the lifetime is `exact`, and no ping qualifies (none was sent, one was sent too late, or `PingRead` is unset and cannot be derived) | `cold`. A late ping gets no rescue | nil |
| A previous fingerprint exists, request gap > TTL, no qualifying ping, and the lifetime is `minimum` or `unknown` | `unknown`, unless `Usage.CacheRead` proves a read (below) | nil |
| No previous fingerprint for this thread | `unknown`, unless `Usage.CacheRead` proves a read (below) | nil |

**Out-of-order `At`.** A request whose `At` is before `PrevPrint.At` has no valid gap. Its phase is
`unknown`, unless a read in the usage proves the entry (below). `Compute` does not store its fingerprint: the
stored one is the newer request, so the next request is compared with that one (accountant#16).

**A fork reads its parent's entry.** A thread with no previous request and a `Thread.Parent` starts from the
parent's fingerprint and cache state, when the fork's forwarded body keeps the parent's whole cached extent
(equal hashes up to it) and the fork uses the parent's model and cache scope (`RequestMeta.ModelKey` and
`CacheScope` decide when set, see `Cause` in §6.3). Otherwise the phase is `unknown`. The fork's
own fingerprint then replaces the seed, and the parent's state does not change. The seed is used only when the fork starts at or after the parent's last request and within the TTL, so it
can only give `hot`; otherwise the fork is `unknown` and a read in the usage makes it `hot`. A fork that
started before the parent's last completed request is not seeded. The seed is the parent's fingerprint at the
time of the call, and `Preview` and `Compute` can differ if the parent moved in between (R26, R54). The
out-of-order rule applies to a thread's own previous request, never to a seed.

**`PingRead` from the ping's usage.** A host may not know which position the ping read. The keeper
replays the previous request's forwarded body, so the ping's usage bills that body, and the library
derives `PingRead` when it is nil and `PingUsage` is set: the last position of the previous forwarded
body that `CacheRead + CacheWrite` covers, at the ping's own ratio (§5.3), with every position a
candidate. The ratio is `CacheRead + CacheWrite` over the bytes of that body. The ping's `Input` is left out:
a sweep question or a summary request is billed as input but is not in the previous body, so it would raise
the ratio and pull the extent back to an earlier message (accountant#14). A ping that found the entry gone and wrote it again renewed it, so its write counts. A ping
that cached nothing gives no extent, so the phase stays `cold`. An explicit `PingRead` wins. A host whose
ping does not replay the previous body, or that has no usage for the ping, sets `PingRead` itself.

**A read in the usage is evidence.** The provider bills a read only for an entry it holds. So when
the phase is `unknown` and `Usage.CacheRead` is larger than zero, the entry was alive up to the read
extent. The library then sets the phase to `hot` with `Extent` = the read extent, and uses it as
B\*. This is the safe direction: it lowers a saving (a read is priced below a write), and never
raises one. It does not give a rescue, because a read does not prove that the entry would have
expired without a ping. When `Usage.CacheRead` is zero, the phase stays `unknown`.

**A read from another thread's entry.** The provider keys its cache on content, not on threads. A
subagent that declares the same `tools` and `system` as the main thread can read the main thread's
entry on its first request. The rule above covers it: the read proves the entry, so the subagent's
first request is `hot` up to that extent, not `unknown`. The same sharing can inflate a rescue: a
sibling's request refreshes the shared head (the system prompt and the tool definitions, 20,093 tokens
in one measured session) for every other thread, so that head is warm without any ping.
The host reports it in `EntryFacts.SharedWarm`, and the rescue leaves it out ([R54](spec.md#r54), §4.4
condition 3). One measured session over-credited about $2.3 of $30.81 (about 7%) before this rule
(context-guru#853). The host, not the library, finds the prefix: only the host sees the other threads'
Trackers. A ping of one thread that keeps another thread's prefix warm is still not credited to the other thread.
`SharedWarm` reduces the keep-alive `rescue` only. The `ttlRescue` of a head held at 1h is not reduced: a sibling
that refreshed the head can over-credit it in the same way. That is a known gap, left out of R54 on purpose.

**Why `minimum` is not `cold` ([R45](spec.md#r45)).** `TTL` can be a proven expiry or only a guaranteed floor
(`apply.CacheLifetimeKind`: Anthropic's is `Exact`; OpenAI GPT-5.6+ states only a 30-minute
`Minimum`, with no documented maximum — "a minimum may prove an entry is still eligible, but
cannot prove it has expired"). On an `Exact` provider, a gap past `TTL` proves the entry gone, so
`cold` is correct and B\* = 0 is the honest answer. On a `Minimum` provider, the same gap proves
nothing — the entry may still be live — so scoring it `cold` invents a cache-write saving that may
not exist, in the unsafe direction. The host already carries part of this distinction
(`keepaliveCreditFloorMs`: pre-5.6 OpenAI is never credited, exactly because `Minimum` cannot stand
in for proof of expiry). The host sets `EntryFacts.Lifetime` from the same source
(`apply.CacheLifetime`), and the table above routes a `Minimum`-with-no-proof gap to `unknown`, not
`cold`. §6.4 then applies (`penalty_unknown`). A `minimum` provider does get a rescue
when a ping kept the entry (§4.4): the owner decision is that 30 minutes is 30 minutes.

### 5.3 Tokens for each position

These are the tokens of content that **was forwarded**: the library needs them for the penalty of a
cache break (§6.2), which counts forwarded content between the break and B\*. The tokens a change
**removed** are not in the forwarded body; their bytes come from the context operation's own `Size`
(§4.2 rule 7).

Both hosts send bytes for each forwarded position (`Body`) and for each operation (`Size`). The
library converts both with the request's own ratio (billed prompt tokens ÷ body bytes), as
`pricing.EstimateTokensFromBytes` does today. Results that use the ratio are marked `Estimated`.
A host may also send a token count in `Size.Tokens` (§4.2 rule 7).
The ratio math multiplies two counts, such as bytes and tokens. It does so in 128 bits when the product could pass
`int64`, and it clamps a figure outside `int`. So a body of about 4 GB does not wrap. The same holds for the share
of counted opaque bytes and for the split of thinking tokens between blocks.
The same tokens in both hosts holds whenever the two hosts receive the same bodies, the same operations and send the same token counts.

**The forwarded `Body` is the prompt the provider bills.** A tool that the host defers with `defer_loading` stays in the
bytes the host sends, but the provider bills a stub for it. The host builds the forwarded `Body` with the stub size for
that tool. The deferral is then an ordinary shrink of a `tools` position, and the sum check and the conservation check
hold (spec R56).

## 6. The library

### 6.1 Call

A **Tracker** keeps the state of one thread between requests. `Trackers` is the set of them,
kept by the host,
keyed by `thread.Key(session, thread)`. For each request the host calls four methods, in this order:
`BeginRequest`, `Add` (once for each reported context operation), `EndRequest`, and `Compute`.
`Compute` also stores the new thread state. There is no separate commit.

**The key has no tenant.** `ThreadKey` is the session ID and the thread ID. If two tenants can send the
same session ID, the host makes the session ID unique for each tenant (for example, it prefixes the
tenant). Otherwise one tenant's request replaces the other's `ThreadState`, and the next request shows a
break that nobody caused. The library cannot tell the two tenants apart.

**The thread is known only at the end of the pass.** The engine resolves the thread inside
`apply`, while the plugins run (wiring document, W5.2). So `BeginRequest` opens a record that
belongs to no thread yet. `EndRequest` names the thread, and only then does the record take a copy
of that thread's `ThreadState` and find `clientFirstDiff`. If no context operator resolved the thread
(context-guru is not in the pipeline), the host resolves it with `internal/thread` itself, from the
client body, before `EndRequest`.

```go
// ThreadState is kept between requests and replaced after each one.
type ThreadState struct {
    Active    []Operation  // rewrite and setting context operations still applied (§4.6)
    PrevPrint *Fingerprint // this thread's previous request; nil = none (§5.2)
    Cache     CacheState   // what the previous request left cached; zero value = unknown (question 11)
    Version   uint64       // +1 at each replace; the optimistic lock (R53)
    Requests  uint64       // the requests of this thread that Compute stored; not Version (a request
                           // that reports a change replaces the state twice)
    FirstApplied map[string]uint64 // ChangeID of each operation in Active -> the request on which it
                           // entered Active. A report of the same ChangeID again keeps the first value.
                           // EndRequest records a new change at Requests + 1, the request not yet counted.
}

// Trackers holds one Tracker for each thread. It is safe for concurrent use.
type Trackers struct{ /* map from thread.Key to *Tracker */ }

// Snapshot returns the state of every thread as JSON. It holds no content (R2): no message text.
// It holds hashes (as decimal strings), sizes, positions, and the IDs and names the state needs. It
// does no I/O. The same state gives the same bytes. It returns an error when a time cannot be encoded.
func (ts *Trackers) Snapshot() ([]byte, error)
// SnapshotSince is Snapshot without the threads last seen before cutoff: a thread idle past every
// cache TTL has no live provider cache left to save (accountant#88). A thread's age is its previous
// request's At, else its Created, the same rule trim uses. The threads a cutoff leaves out stay in
// memory; only the saved state leaves them out. A zero cutoff keeps every thread, the same as
// Snapshot. The host chooses cutoff: only it knows how long its own keep-alive pings can keep a
// cache alive past a thread's last request.
func (ts *Trackers) SnapshotSince(cutoff time.Time) ([]byte, error)
// Restore replaces the state of every thread with a Snapshot. On an error it changes nothing. It
// refuses a change recorded after the thread's next request. An EndRequest in flight during Restore
// can be lost.
func (ts *Trackers) Restore(data []byte) error
// Trimmed is the count of threads the trim has dropped since the set was made (a metric for the host).
func (ts *Trackers) Trimmed() uint64

// RequestMeta is what the host knows about the request before the pass: the fields of RequestOps
// that are not operations.
type RequestMeta struct {
    RequestID, Session string
    Model              string // the model the request was sent for; "" = the host does not say (a real, intentional value)
    ModelKey           string // the model apart from the spelling of its id; compared instead of Model when set (§6.3, Cause). A host can fill it with accountant.ModelKeyOf(id).
    CacheScope         string // the provider cache this request reads, for example an upstream endpoint; "" = the host does not say (§6.3, Cause)
    Params             map[string]string
    At                 time.Time
    Billing            Billing
    Compaction         CompactionTrigger // the host's verdict of a client compaction (R55); "" says nothing
}

// CheckRequestMeta reports whether meta is well-formed enough for BeginRequest to key and order a
// request by: RequestID and Session are non-empty, and At is not the zero time.Time. ok is true,
// reason "", when it is. This is a sanity check a host may run on its own construction of meta; it
// is not a library invariant BeginRequest enforces (R26 — the library does no I/O and never rejects
// a request on its own). Model is deliberately not checked: "" is a real, documented value
// (defaultWindow and compactionPoint both return their no-default zero for it), not a sign the host
// built meta wrong. There is no upper bound on At: a "too far in the future" check would need a
// clock-skew tolerance this package does not otherwise define, so none is invented for this check.
func CheckRequestMeta(meta RequestMeta) (ok bool, reason string)

// Reasons CheckRequestMeta returns.
const (
    MetaReasonNoRequestID = "no_request_id" // RequestID is empty
    MetaReasonNoSession   = "no_session"    // Session is empty: every request with this Session and
                                             // thread ID shares one Tracker, so this is a real bug, not
                                             // a missing label
    MetaReasonNoAt        = "no_at"         // At is the zero time.Time: the thread's next Fingerprint.At
                                             // is year 1, so every later request on the thread reads the
                                             // entry as expired an impossible time ago
)

// CompactionTrigger is "manual", "auto" or "unknown". The library cannot tell a compaction from another
// client edit, so the host says it. The library records the verdict and prices nothing from it.
type CompactionTrigger string

// 1. Before the pass. The client body is hashed once, here (the body before any plugin), with the
//    client's own cache breakpoints, which B* needs (§5.1) and which headttl is
//    priced against.
func (ts *Trackers) BeginRequest(meta RequestMeta, client Body, clientBreakpoints []Breakpoint) *Request

// 2. During the pass. Each plugin reports; the framework sets Operator and DryRun.
func (r *Request) Add(op Operation)

// 3. End of the pass. The thread, the forwarded body, its cache breakpoints, and the facts only
//    the host knows. The record takes a copy of the thread's ThreadState here.
func (r *Request) EndRequest(thread Thread, forwarded Body, breakpoints []Breakpoint, facts EntryFacts)

// 4. After the response. The billed usage is the only input that arrives late.
//    Compute is deterministic and does no I/O (R26), except slog warnings: one for each failed check
//    (§6.5), and one for a RequestMeta left unset (§6.9). It prices the request, then replaces the
//    thread's ThreadState with the new one as its last step. If Compute fails or panics, the
//    ThreadState is unchanged.
func (r *Request) Compute(usage Usage) Result

// Preview does the same calculation and stores nothing. It is for pricing an old request again, and
// for a test or a tool that wants to look without moving the thread forward. A shadow run (migration
// step 5) calls Compute, because the ThreadState must advance on every request.
func (r *Request) Preview(usage Usage) Result

// A standalone RequestOps: a keep-alive ping or a detached call, with no request record. It holds
// only spend operations. It is priced without any ThreadState and changes none, so it is not one of
// the concurrent requests of R53. Its ChangeID joins it to the change or the window it belongs to.
func ComputeStandalone(ops RequestOps) Result

// Ping is a keep-alive ping in the library's own terms: the host copies its report into it. PingOps
// returns the one-spend RequestOps for ComputeStandalone, and the PingFacts for the thread's next
// real request (EntryFacts.LastPing and PingWindow). The ChangeID is PingWindowID(ThreadID, Window),
// and PingWindow is the same string, so a ping and its rescue share one change (§4.4). The thread ""
// becomes "main". PingFacts also carries the ping's usage, from which the
// library derives PingRead when the host does not set it.
type Ping struct {
    Session, ThreadID, Model, Host string
    Usage                          CallUsage
    At                             time.Time // when the ping started
    Window                         time.Time // the start of the idle gap the ping served
    TTL                            time.Duration // the TTL the ping asked on its breakpoints; 0 = not known
    // PromptTokens is ModelCall.PromptTokens of the ping's own spend: the prompt size of the WHOLE
    // provider call this ping stands in for, when the host split that call between the ping and a later
    // spend. 0 or below (0 is the default) means the ping is not a split. PingOps carries it onto the
    // spend's ModelCall.
    PromptTokens int64
}
type PingFacts struct {
    LastPing   time.Time
    PingWindow string
    PingUsage  Usage
    PingTTL    time.Duration
}
func (p PingFacts) Apply(f *EntryFacts) // copies LastPing, PingWindow, PingUsage (nil when zero) and PingTTL
func PingOps(p Ping, b Billing) (RequestOps, PingFacts)
// PingOperator is the Operator of the one Operation PingOps builds: "keeper". The library sets
// it, not the host, so a host can recognize a ping's own operation among the ones it reports
// itself, instead of matching the literal.
const PingOperator = "keeper"
// PingWindowID is the one rule for the window id that PingOps uses: "ka:" + thread + ":" + start in
// RFC 3339 UTC, with "" as "main". A host calls it for a ping that PingOps does not see (a refused
// one), so the id in its ping event equals the change of the rescue. It does not check start: a zero
// start gives "ka:<thread>:0001-01-01T00:00:00Z", as PingOps does.
func PingWindowID(thread string, start time.Time) string
```

**What each call writes.**

| Call | Who calls | What it writes |
|---|---|---|
| `BeginRequest(meta, client, clientBreakpoints)` | host, before the plugins | into the record: the request facts, the client sizes and fingerprint, the client breakpoints |
| `Add(op)` | the pipeline, once for each reported context operation | into the record: the reported context operations, in pipeline order |
| `EndRequest(thread, forwarded, ...)` | host, after the last plugin | into the record: the thread, a copy of its `ThreadState`, `clientFirstDiff`, the forwarded sizes and fingerprint, the breakpoints, the facts (TTL, lifetime kind, the last ping) |
| `Compute(usage)` | host, after the response | the thread's `ThreadState`: the only write to the part that lives between requests, and the last step of the call |
| `Preview(usage)` | host, when it must not change the state | nothing |
| `ComputeStandalone(ops)` | host, for a ping or a detached call | nothing |

**A ping is not a request of the thread.** The keeper's ping touches the thread's cache entry, but it
does not change the thread's content, and it reports only a `spend`. So it opens no record, and it
does not move `PrevPrint`. Its effect on the next real request comes only through
`EntryFacts.LastPing`, `PingRead` and `PingWindow`, which the host keeps beside the Tracker from the
`KeepAliveReport` (wiring document, W4.6).

The record of a request is private to that request. Two requests of one thread in flight at the same
time (a retry, parallel calls of one agent) each have their own record ([R53](spec.md#r53)). Each record keeps
the `Version` of the `ThreadState` it copied in `EndRequest`. `Compute` works like this:

1. Read the current `ThreadState` of the Tracker.
2. If its `Version` is the one the record started from, calculate and go to step 4.
3. If it is not, another request ended first. Take the current `ThreadState`, find `clientFirstDiff`
   again from the client fingerprint that the record keeps, find the two gaps again from the new
   `PrevPrint.At` (§5.2), and calculate. Set `Result.Recomputed`. The host facts (TTL, lifetime,
   the last ping) do not depend on the `ThreadState`, so they are still valid.
4. Replace the `ThreadState` only if its `Version` has not changed since step 1. If it has, go to step 1.
   The new `ThreadState` has `Version` + 1.

The compare and the replace are one atomic step. The calculation is outside the lock, so requests of one
thread do not wait for each other, except in a retry. A retry needs no I/O. `Preview` does steps 1 to 3
and does not replace.

The result depends on the order of the `Compute` calls. It is not the order in which the requests
reached the provider. When the two orders differ, the cache result of the later `Compute` can be wrong.
The host can reduce this by calling `Compute` in the order of the responses.

**Memory.** The Trackers bound themselves, and the host calls nothing for it. When more than 10,000
threads are held, `BeginRequest` drops the ones seen longest ago, down to 9,000. A thread's age is its
`PrevPrint.At`, or the `RequestMeta.At` of the request that made it while it has no previous request.
Equal ages drop in key order. The clock is the request's time, never the wall clock, so `Compute` stays
deterministic ([R26](spec.md#r26)). The limits are constants, not options.

**There is no idle timeout, on purpose.** A keep-alive ping keeps a cache entry alive after the last real
request, and the library learns of a ping only at the thread's next `EndRequest`
(`EntryFacts.LastPing`, §4.4). A thread idle for hours can still be hot because of its pings. If the
Trackers dropped it for being idle, its next request would find no previous request, the phase would be
unknown, and the rescue would be lost.

A dropped thread loses its active changes (§4.6). That is the cost described in Q13. It applies to the
oldest threads of a process that holds more than 10,000. A thread kept hot only by pings can be one of
them if it is the oldest. A request whose `At` is far before the others makes a Tracker that is among
the first to go. A `Request` in flight is not affected. It holds its own copy of the state, and
`Compute` makes a new, empty Tracker for the thread: `Result.Recomputed` is set and the phase is
unknown. A thread forked from a dropped parent is no different: with no parent state to seed from, the fork is
`unknown` (§5.2).

A missing call is not a compile error. If `EndRequest` was not called, or a fact is missing, `Compute` returns
the result with the missing items in `Unpriced` and a reason. It does not guess.

```go
// Usage is the provider's billed prompt usage. CacheWrite1h is the part of CacheWrite billed at
// the one-hour rate, never an addition to it.
type Usage struct {
    Input, CacheRead, CacheWrite, CacheWrite1h int
}

type Breakpoint struct {
    Pos Position
    TTL string // "5m" | "1h"
}
```

### 6.2 Tier rule

**The counterfactual.** The question for each context operation is: *if this change had never been made —
on this request or on any earlier request of the same conversation — how would the provider have
billed these tokens on this request?*

That is the question for a change across requests. A different question is possible: *what if the
change was not made on this request only?* For a replayed change, the answer to that question is a
cache break, because the earlier requests cached the body without the content. That figure is the
cost of **stopping** the change, not the value of the change, so the library does not use it.

**The rule.** `L` is the last breakpoint in the **client** body. The provider writes the cache only
up to a breakpoint, and bills content after `L` as input. The saved tokens are priced in client space
(§4.3), against the client's breakpoints, because they are tokens of the client body. The added
tokens of a `rewrite` and the break penalty are tokens of the forwarded body, so they are priced in
forwarded space, against the forwarded breakpoints.

| Position of the tokens | Tier |
|---|---|
| at or before B\* | **cache read** |
| after B\*, at or before `L` | **cache write**, at the TTL of the first breakpoint at or after the position (5m or 1h) |
| after `L` | **input** |
| any position, with no breakpoint in the body, after B\* | **input** |
| any position, when no breakpoint at or after it ends a prefix of at least `EntryFacts.MinCacheable` tokens (§5.1) | **input**, not write |
| a position in the forwarded body, when the usage has no cache tokens and some `Input` (§5.1) | **input**, even at or before B\* |

With no breakpoint in the body (automatic prefix caching, for example OpenAI), every position counts as a
breakpoint. B\* is then the end of the cached extent, and a position at or before it is a **cache read**. A cut
inside the cache is a read, and the break it causes moves the later tokens from read to **input**. The
other rows keep their meaning: the minimum length turns a write into input and, with no breakpoint, decides whether the prompt is cached at all, and a usage with no cache
tokens still prices the forwarded body as input.

On a cache miss, B\* = 0, so the first row matches nothing. A position is compared in hash order:
section first (tools, system, messages), then index. For a change with `Spans`, each span is
compared on its own (§4.3).

**The state.** B\* is an input (§5.1). When the phase is `cold`, B\* = 0, so every position takes the
write or input tier. So the same 8,000 tokens are worth 8,000 × read on a hot turn and 8,000 ×
write on a cold turn.

**Added tokens.** A `rewrite` with a `SizeAfter` larger than its `SizeBefore` (an injected tool
declaration, a restore) is a cost. Its added tokens take the tier of their position, by the same
rule: read before B\*, write after B\* and at or before `L`, input after `L`. They are `Caused`, not
`Saved`.
If the previous request already forwarded the added content and its prefix is unchanged, the provider reads it: it is priced at the read tier, whatever B\* says. Only the request that first adds it pays the write. The exception is a usage with no cache tokens and some `Input` (§5.1): the provider read nothing, so these added tokens are `Input` too.

**A break, and the breakpoints.** A break moves content from the read tier to the write tier. The content that moves is:

- **from** the end of what the provider still read on this request (`Usage.CacheRead`, mapped onto
  the forwarded positions),
- **to** B\*, as forwarded on this request.

The start is the read extent (`CacheEffect.From`), not the position of the first difference. The provider reads only up to a
breakpoint. If the last breakpoint before the break is the end of `system`, the provider reads only
`tools` and `system`, and every message before the break is written again too. So a break deep in
the messages costs the same as a break at `messages[0]` when there is no breakpoint between them.
The new tail after B\* is written anyway, so it is not counted.

**A rescue.** A `rescue` effect moves its tokens from the write tier to the read tier, over its range: for a keep-alive. For a breakpoint TTL there
are two legs (§4.4): on a reading request, from write (the 5m entry would have expired) to read; on
every writing request, the premium alone, as `Caused.CacheWrite1h` minus the 5m write it replaced.

**Changes to the breakpoints.** `headttl` changes no content. It changes the
breakpoints. So the library finds it by comparing the client breakpoints with the forwarded ones:
a breakpoint that a context operator added, moved or gave a longer TTL. Its saving is the
difference between the bill with the client breakpoints and the bill with the forwarded ones, on the
same content. `headttl` reports a `rewrite` with equal sizes, whose `ChangeID` names the change; the
library adds a `ttlPremium` effect with that `ChangeID`.

**The long-context tier.** Some models bill every token of a request at a higher rate when the
prompt is past a size threshold. A change that moves a request below the threshold changes the rate
of every token, not only of the removed ones. The library returns tokens and knows no thresholds
(D3). The host prices the forwarded tokens at the tier of the forwarded request, and the saved tokens
at the tier of the client request. A saving that crosses the threshold is marked `Estimated`, and
the size of the rate step on the forwarded tokens is not in the saving. That is an understatement,
the safe direction.

**The rescued request.** The client body, with no ping, would have expired. It would have written every
token of the request cold. So on a rescued request, a span that a content change removed is worth the
write price against that baseline. Two things can have kept a removed span out of the bill:

- **The ping never read the span.** The change was already applied on the previous request. The ping replays
  that request's forwarded body, which lacks the span. Only the change removed it. The change books the span at
  the **baseline tier**, the write tier at the entry's TTL. No interaction is left. (accountant#152) A host that reports the
  same change again on every request, with the same `ChangeID`, is in this case too, whatever sizes the new report has: the
  whole span is the change's own, and only the split moves. A change that was in observe mode on the previous request is not:
  it removed nothing then.
- **The ping did read the span.** This request is the first to apply the change (or the first to enforce a change
  that was in observe mode). The body that the ping replayed still held the span. Either the ping alone or the change alone would have avoided the cold write,
  so neither owns the difference.

The rescue effect credits only what the ping read, as before: the smaller of the tokens up to the ping's extent
and the tokens that the request read (R54). A span that the ping never read is not in it.

**The interaction.** In the second case the change books the span at the read tier, the hot state. Without the
ping it would have been priced cold, which is worth more. The difference is neither the ping's nor the change's
alone. The library reports it as `Result.Interaction`, attributed to nobody. In both cases the request total
equals the bill without the context operations minus the bill with them: only the split between the operators and
the interaction moves.

**What the library reports.** With no client breakpoint there is no write tier, so `Interaction` is empty. `Interaction` is the tokens of a saved span that the client body would have
written cold. `Result.InteractionCaused` is the same tokens at the read tier, as the operation
books them. The host prices `Interaction` minus `InteractionCaused`: for 1,201 tokens on Sonnet,
1,201 × (3.75 − 0.30)/Mtok = $0.00414. Both are zero unless all of these hold:

- the request has a `rescue` effect, and no `SharedWarm` (R54);
- the span is a non-`DryRun` `rewrite` that saved tokens;
- the span is at or before the ping's extent, and the operation would book it at the read tier;
- the ping read the span: the change is not applied on the previous request (a reported change, or one
  enforced after observe mode). A change that was applied on the previous request books the span at the
  write tier and adds no interaction.

**Example** (accountant#152). Opus, 5-minute cache. A summary removed 819,794 tokens on the previous request. A
ping kept the summarized prompt (191,259 tokens) warm. The request after the idle gap books:

| Part | Before | After |
|---|---|---|
| Summary: the removed span | $0.12 (read price) | $3.1 (baseline write price) |
| Rescue: what the ping read, 191,259 tokens | $0.70 | $0.70 |
| Interaction | $2.99 | 0 |
| Total | $3.81 | $3.81 |

(The rates are 0.15 for a read and 3.8 for a write, per million tokens.)

**The limit.** Any other case adds zero interaction: a span after the ping's extent, a span after B\*, a span that the
ping never read, and a rescue that is a TTL leg. A doubtful figure may only lower a saving (R45), so the library does not
guess. The figure is then too low, the safe direction. Conservation (check 6) counts tokens across
tiers, so it does not see the difference ([spec Q1](spec.md#q1)).

### 6.3 Output

```go
type Result struct {
    Version     int
    Ops         []PricedOp     // one for each input operation, same order: the reported operations,
                               // then the active ones applied again
    CacheEffects []CacheEffect // the breaks, rescues and breakpoint changes the library found (§4.4)
    Interaction TierTokens     // §6.2: on a rescued request; attributed to nobody
    InteractionCaused TierTokens // §6.2: the same tokens at the tier the operations book them
    Unpriced []Unpriced     // with a machine-stable reason
    Checks   []CheckFailure // §6.5
    Boundary *Position      // the B* used; nil when unknown
    Recomputed bool         // another request replaced the ThreadState first (R53, §6.1)
    Phase    CachePhase     // the cache phase it used (§5.2). For the host's own checks, never an input
    Compaction *CompactionRecord // set when the host reported a client compaction (R55); changes no figure
    ActiveOps  int          // rewrite and setting operations in Active after this request (§4.6),
                            // DryRun ones included
    OldestActiveTurns int   // requests since the oldest of them entered Active; 0 when it entered on
                            // this request, and 0 when nothing is active
    MessageTokens int       // the client messages in tokens, at this request's byte ratio; 0 when nothing
                            // was priced. The size bound reads it (§6.7)
    Ratio *Ratio            // the request ratio that priced it (§4.2 rule 7); nil when nothing was priced, or when the
                            // request was priced but its ratio is not in range (no text bytes, or a count above the
                            // bound); MessageTokens can be above 0 then. Not marshaled
}

// ActiveOps and OldestActiveTurns change no figure. They are for the host's events (events.md §6.8).
// A count that rises while the thread adds no new change shows a change that did not end
// (accountant#70). A change can stay for the whole session, so a high OldestActiveTurns alone is not
// an error. A DryRun change ages from the request on which it entered Active, and a switch to enforce does not
// start the age again. When another request stored its Compute first (Recomputed), the request that
// reported the change can get 1. Results that do not read the thread state (end_request_missing,
// ComputeStandalone) give 0. A snapshot made before these fields restores with no record: its changes then age from
// the Restore, so the value is a lower bound. The snapshot format stays version 1.

// CompactionRecord echoes the host's verdict and lists the changes that ended on this request.
type CompactionRecord struct {
    Trigger CompactionTrigger
    Ended   []string // the ChangeID of each change that ended here, in pipeline order; can be empty
}

type Unpriced struct {
    OpID   string
    Reason string // "unknown_kind", "negative_size", "penalty_unknown", "ping_result_unknown", "end_request_missing",
                  // "no_usage", "not_spend", "bad_usage", "ratio_range", "media_unseen", "media_tokens", "breakpoints", "size_range", ...; the host adds
                  // "operator_not_allowed" from its own allow-list (wiring document, W5.1)
}

type CheckFailure struct {
    Check    string // one of the Check constants: "sum" | "unique_change" | "spans" | "conservation" |
                    // "shared_warm" | "bad_usage" | "ratio_range" | "media_unseen" | "breakpoints" |
                    // "media_tokens" | "size_tokens" | "size_range" | "opaque_tokens" (§6.5)
    Operator string // "" when the check is not about one operator
    Detail   string // numbers only, no content; built from the fields below (§6.5)

    Section Section // set for sum and shared_warm only
    Index   *int    // shared_warm: the position

    Want, WantAfter     *int     // what the bodies or the bill show; After for a check with two sides
    Got, GotAfter       *int     // what the operations claim
    Claims              *int     // sum only: the spans of applied operations in Section
    Limit, LimitAfter   *int     // size_range only: the size limit, in bytes
    Tokens, TokensAfter *int     // size_tokens only: the tokens of the side that failed
    Bytes, BytesAfter   *int     // size_tokens only: the bytes of the side that failed
    RatioMin, RatioMax  *float64 // size_tokens only: the bounds of the ratio (below)
}

func (c CheckFailure) Unit() string // "bytes" | "tokens" | "": the unit of Want, Got and Limit (§6.5)

// OpID is unique inside the Result. A reported operation keeps its own ID. An active operation
// applied again gets "active:" + its ChangeID, so it cannot collide with the IDs of this request (R6).
type PricedOp struct {
    OpID      string
    Kind      Kind // copied from the operation: rewrite, spend or setting
    Operator  string
    ChangeID  string
    DryRun    bool
    Saved     TierTokens // tokens the provider did not bill, by tier; never negative
    Caused    TierTokens // tokens the provider billed because of this operation; never negative
    SavedMessages  TierTokens // the size of the spans in the messages section, at the request ratio (§6.7)
    CausedMessages TierTokens // the same for the added spans (§6.7)
    Call      *ModelCall // spend only: copied from the operation, for the host to price
    Estimated bool
}

type TierTokens struct {
    Input, CacheWrite5m, CacheWrite1h, CacheRead int
}

// The hook for a host's metrics (Observer, Observation, Multi) is not part of this library. It lives in
// the metrics module: see [metrics.md](metrics/metrics.md).
//
// The sink prices a token with Pricer.Price. If the host's pricer also has PriceAt (SizedPricer), the sink
// prices saved tokens at the prompt size without the operations (billed size + saved - caused, of the
// counted operations) and caused tokens at the billed size (Observation.Usage). No Result field is added.
// It also books the re-rate of the tokens that stay: stay x (rate at base size - rate at billed size) for
// each tier. The saving is then the whole bill difference. The re-rate splits across the operations that
// moved the size, by their net tokens (the net savers when the size went down, the net adders when it went
// up), so the components add up to the request total. With no such operation, it goes to interaction.usd.
// A counted cache effect's Caused tokens do not stay: the effect booking prices them.
// The interaction is priced whole at the size without the operations.
// The output tokens (Observation.Output, never part of the prompt size) are re-rated the same way.

type CacheEffectKind string // break | rescue | ttlPremium | ttlRescue | markPremium | markPayback

// CacheEffect is a change in how the provider bills content that is already there (§4.4). It is
// output only. ID is unique inside the Result: "ce:" + a number.
type CacheEffect struct {
    ID        string
    Kind      CacheEffectKind
    ChangeID  string      // the cause of a break, the window of a rescue, the head entry of a TTL leg; empty on a break nobody caused
    From, To  *Position   // the prefix range; nil From = the start of the prompt, nil To = the end of the body
    TTL       string      // "5m" | "1h"; set on the TTL kinds
    Saved     TierTokens
    Caused    TierTokens
    Estimated bool
    Cause     CacheEffectCause // why a break nobody caused happened, when the library knows; "model_changed" is the only value
    InBaseline bool           // the client body has this break too (§5.2 rows 2, 4, 5, and a model change): on the record, not in the bill difference
}
```

`Cause` is "model_changed" when row 1, 3 or 4 (§5.2) adds a break and the model, or the cache scope
(`RequestMeta.CacheScope`), differs from the previous request's, and no `setting` operation explains the
change (case 3 of "A model change", §5.2): the provider keeps a cache for each model and for each scope a
host names, so the loss is explained, and the break is in the baseline. It is empty otherwise.

"The model differs" compares `RequestMeta.ModelKey` when the host sets it, and `RequestMeta.Model` as written
otherwise. The library treats ids as opaque strings. A dated id (`claude-sonnet-4-5-20250929`), an alias
(`claude-sonnet-4-5`) and a vendor prefix (`aws/...`, `anthropic/...`) of one model are different strings, so
a host that wants them to count as one model gives all of them the same `ModelKey`. The host knows its model
catalog and the library does not. `accountant.ModelKeyOf(id)` is a ready-made reduction for Anthropic-style
ids (dated, aliased, gateway-prefixed) that a host can use to fill `ModelKey`, instead of writing its own;
the library never calls it to fill `ModelKey` on its own. `ModelKeyOf` strips only the date and the known
spellings: it does not know which ids reach the same upstream endpoint, and a vendor prefix is folded into
the key rather than kept apart, so an id served over more than one endpoint (for example a Bedrock ARN and
the same model reached directly) reduces to one key even though each endpoint keeps its own provider cache.
A host whose ids can route to more than one such endpoint also fills `RequestMeta.CacheScope` with the
endpoint's own name.

Two requests also differ when their `CacheScope` is set and differs, even with the same `ModelKey`: the
library compares the pair (`CacheScope`, `ModelKey` or `Model`) for cache purposes, not the model id alone
(accountant#262 follow-up). An empty `CacheScope` on either side never counts as a difference by itself --
it means the host does not say, so the comparison falls back to the model id alone, the behavior before this
field existed. A scope-only change (the model is the same, the scope differs) books the same break and the
same `model_changed` Cause a model change does; it never ends an active `model` setting (that setting is
about the model the client asked for, not the endpoint, so it is still compared by `ModelKey`/`Model` alone).
The pair is stored with the fingerprint, so a restart keeps it. The same comparison decides whether a forked
thread can use its parent's entry (§5.2, "A fork reads its parent's entry"): a fork seeded on a different
scope than its parent is not seeded, even on the same model. Only the label and the fork rule use either
field: no price depends on the model id or the cache scope.

`Saved` and `Caused` are separate and both non-negative, because the money layer rejects negative
values (`pricing.MicrosFromUSD`). Cortex prices each side with the existing code.

A break penalty has both sides: the tokens are written (`Caused.CacheWrite5m`) instead of read
(`Saved.CacheRead`). The net is the rate difference, with no special rule.

A cache effect is priced as its own item, in `Result.CacheEffects`. A break's `ChangeID` is the one it was
given, so the host adds the penalty to the total of the change that caused it, without a lookup. The `Kind`
tells the host where to settle it: a break goes to its cause, a rescue to the keeper by its window.
`spend` context operations are not priced in tokens. `PricedOp.Call` returns their `Call.Usage`
unchanged, and the host prices it with the same resolver as the savings (wiring document).

**Conservation.** For each request, the priced `Saved − Caused` of all content changes, cache
breaks and state changes, plus `Interaction`, equals the bill of the client body in the state it
would have had without any context operation, minus the bill of the forwarded body. The library checks
this in tokens (§6.5, check 6).
A `break` with no `ChangeID` is in this sum only when the context operators caused it. A break that the client
body would have had too (an entry lost early, a client edit) is on the record and cancels out. A break
that a context operator left behind, after its change ended, is not in the baseline, so it counts.

`TierTokens` has `Add`, `Sub` and `IsZero`, and `CacheEffect` has `Net` (Saved minus Caused, signed). A host that adds token
counts uses these, so a tier added later is counted by every host. `Net` of a break is negative (a cost). Sum `Net`
over effects without `InBaseline` only.

### 6.4 Unknown boundary

If the boundary is unknown (`Result.Boundary` is nil), the library uses the extent `cache_read` covers as the boundary, charges no
penalty, and adds `penalty_unknown` to `Unpriced`.

This is the safe direction for the **gross** saving: removed tokens are priced at the read tier
whenever the request read them, and never higher. It is **not** the safe direction for the **net**
figure: if a plugin did break the cache on this request, the missing penalty makes the net saving
too high. So a host must not show a net figure from a request with `penalty_unknown` as a measured
one. It shows the gross saving, and marks the net as `Estimated`.

### 6.5 Checks

Checks 2 (order) and 5 (attribution) are not checks. The library has no code for them and never reports them. The
numbers stay reserved, so the other check numbers do not change. Attribution holds by construction, because a break
takes only the `ChangeID` of an operation of the same request. The order of the operations is the order of
`Request.Add`, and the library does not test it.

Each check has a constant, `Check<Name>` (for example `CheckSum` and `CheckSizeRange`), and the code and the host use
it in place of the bare string.

The library reports failed checks in `Result.Checks`. A failure does not stop pricing. The one exception is check 13 (`size_range`), which stops the pricing of the one operation it names. `Compute` also
logs each failure at warning level with `log/slog` (message `accountant check failed`, with the
check, the operator, the detail, and the request, session and thread IDs). `Preview` logs nothing.

1. **Sum:** for each section, the context operations that are applied, and not `DryRun` —
   `SizeBefore.Bytes − SizeAfter.Bytes` adds up to the client size minus the forwarded size, in
   bytes (`Body`). The context operations
   are those reported on this request and the active ones that `Compute` applies again. The host sends
   both sizes (taken in `BeginRequest` and `EndRequest`, §6.1). A failure means one of three things: a plugin changed
   the body and did not report it, `Compute` applied a change that has ended, or `Compute` dropped a
   change that is still in the body (§4.5, §4.6).
2. **Reserved.** Order is not checked (see above). A context operator's output positions are mapped through the `MessageSplice` of the context operations before it (§4.3).
3. **Unique `ChangeID`:** no two `rewrite` or `setting` context operations of one request, reported or active, have the same `ChangeID`. A `spend` or a cache effect may share the `ChangeID` of the change it belongs to.
4. **Spans:** for a context operation with `Spans`, its `SizeBefore` and `SizeAfter` equal the sums over its spans.
5. **Reserved.** Attribution is not checked (see above). The rule that holds by construction: a `break` effect's `ChangeID` is the `ChangeID` of a context operation of the same request, or empty. A `markPremium` has the `ChangeID` of the operation whose span covers the host's breakpoint, or none; a `markPayback` has the `ChangeID` of the operation that covered the host's breakpoint on the request that wrote the entry, or none. A `rescue`, `ttlPremium` and `ttlRescue` are exempt: their `ChangeID` is a keep-alive window or a head entry, which names no operation of this request.
6. **Conservation:** the request total of the applied context operations and the cache effects equals the bill difference (§6.3). The ranges of operations unpriced for `media_tokens` are taken out of the bill difference (as `DryRun` operations are left out), because the operation prices none of it; every other operation stays in the check.
   Each size is compared at the request ratio, so a correct `Size.Tokens` passes (the gap between the host's tokens
   and the ratio's figure for the same bytes is taken out of the total). `DryRun` context operations are left out,
   because their content went upstream unchanged. A `markPremium` moves tokens between tiers and nets zero tokens, like every cache effect, so the check does not change: the bill difference is the client tokens less the billed tokens, and a premium changes neither.
7. **Shared warm:** `EntryFacts.SharedWarm`, when set, is a position in the forwarded body. If it is not, the check fails
   with the section and index, and the keep-alive rescue of that request is not credited ([R54](spec.md#r54)).
   A doubtful figure may only lower a saving.
8. **Usage sign and cap:** no count in `Usage` is negative or above 2^40 (about 1.1e12 tokens), and `CacheWrite1h` is not
   larger than `CacheWrite` (it is part of it, never an addition). On a 64-bit `int` the cap keeps the sum of the tiers from wrapping. On a 32-bit `int` the cap cannot be reached, and a sum that wraps gives a ratio that fails check 9, so nothing is priced. `Facts.PingUsage` is not checked here.
   If one count is out of range, the check `bad_usage` fails. The same rule applies to the `Usage` of a spend's `Call`;
   there `Output` must not be negative or above the cap, and `CostUSD` must not be negative, NaN or infinite. A spend
   whose `Call` fails goes to `Unpriced` with `bad_usage` (its other figures are not changed), also in `ComputeStandalone`.
   A valid `Call` is passed on as the host sent it.
9. **Ratio range:** the tokens per forwarded text byte, `(Input + CacheRead + CacheWrite - media price - opaque price) / (bytes - media bytes - opaque bytes)`,
   is from 0.05 to 2.0. When the bill is below the media price, the media price is first cut to the bill (check 11), so this check does not fail for that reason. Base64 media bytes and opaque bytes are not in the denominator, and their prices (1 token per 250 bytes each, or the host's count for counted opaque bytes; the opaque price cut so that the text keeps at least 0.05 tokens a byte, D15, D16) are not in the numerator.
   If it is outside that range, the usage does not fit the body, and the check `ratio_range` fails. If the ratio is too high and the forwarded body holds media with no bytes (`PosHash.Unseen` above 0, §4.2 rule 7), the check `media_unseen` fails in its place (a body with no text bytes and tokens above the media price counts as too high): the tokens of that media are in the bill and not in the bytes. A ratio of 0
   (a body with text bytes and no billed prompt token) and an infinite ratio (billed tokens and an empty body) are outside
   the range too. A body of media only has no text bytes: it passes only when the bill is at most the media price (a smaller bill is cut, check 11). A bill above it fails this check, because the extra tokens fit no content. Without this
   check the ratio, and so the conservation check (check 6), agree with themselves for any usage.
10. **Breakpoints:** a request has at most 4 forwarded breakpoints (the Anthropic limit), and each TTL (client and
    forwarded) is empty (counts as `5m`), or `"5m"` or `"1h"` and listed in `EntryFacts.Provider.TTLs` (nil lists both). A listed string outside that pair still fails. Otherwise the check `breakpoints` fails.

11. **Media tokens (`media_tokens`):** the fixed price of the forwarded body's media (1 token per 250 bytes) is not above the
    billed prompt tokens. If it is, the price is wrong, because the provider cannot bill less than the media costs (it
    downscaled a large image, for example). The check fails, and the library does not drop the request. It cuts the media to
    the bill less 0.05 tokens for each text byte, and gives the text the rest, which is the lowest text ratio that check 9
    allows. Every saving on text is then the lowest the bill allows. An operation whose range covers media goes to
    `Unpriced` with the reason `media_tokens`, because the bill does not say how it splits between that media and the text.
    The tokens of such an operation's ranges are taken out of the bill difference of check 6.
    A range with `Size.Tokens` on both sizes is exact and stays priced. Every other operation is priced and `Estimated`.
12. **Size tokens (`size_tokens`):** a `Size.Tokens` is between 0.05 tokens for each text byte and 2.0 tokens for each byte
    of its range (the limits of check 9). If it is not, the host's count is a bug: the library ignores it, converts the
    bytes, and reports the check.
13. **Size range (`size_range`):** the sizes of a rewrite are inside two bounds, on the operation and on each span.
    - `SizeBefore.Bytes` is at most the largest body the operator could have received: the client body total plus
      the sum of `max(0, SizeAfter.Bytes - SizeBefore.Bytes)` over the request's rewrites (an operator before it may
      have inserted content, for example retrieval).
    - `SizeAfter.Bytes` is at most the forwarded body total plus the sum of `max(0, SizeBefore.Bytes - SizeAfter.Bytes)`
      over the rewrites (a later operator may have removed part of its output).
    - A `DryRun` operation (observe mode) read a real body, so only its `SizeBefore` is bounded. Its `SizeAfter` is a
      guess that never reaches the totals (R12), so only check 12 looks at it.
    - Every active operation counts in the sums, even when a report with its `ChangeID` replaces it. Whether that
      report is honest is what the check decides, so the bound must not depend on it. The bound is found from
      the loose side: all operations and all non-negative reports count first, a failing report is dropped, and
      the sums are made again until none drops. So an honest report is never unpriced by the failure of another.
      The price is a bound that is loose by the size of a replaced operation. (The copy `EndRequest` stored of a
      report of this request has the same sizes as the report, and counts once.)
    - A report that fails a bound adds to neither sum, so one bogus report cannot raise the bound for itself. A
      `DryRun` operation adds to neither sum.

    If a bound fails, the report is a bug. That one operation goes to `Unpriced` with `size_range`, and the check
    reports the failing span's sizes and the two bounds. The other operations are priced as usual, and the `sum`
    check still runs. Like a negative size, a `size_range` report is not a change: it replaces no active change with
    its `ChangeID` and is not stored (§4.6). This is the narrow exception to "a failure does not stop pricing": the
    `sum` check alone cannot tell a wrong report from a wrong guess, but a size above every possible body is wrong
    in every case, and its tokens would otherwise reach the totals unbounded. Active operations are not checked
    again: if a client compacts its body below an active size, the `sum` check flags it.
    Positions: `NewBody` saturates the byte count of one position (and its media bytes) at the largest `int32`, so a
    position over 2 GiB does not wrap negative.

14. **Opaque tokens (`opaque_tokens`):** the host's counts of the forwarded body's thinking blocks (D16), plus the fixed
    price of its uncounted opaque bytes, fit in the bill less the media price and the least the text can cost (0.05
    tokens for each text byte). If they do not, the provider did not bill them: the model strips thinking, or the host's
    counts are wrong. The check fails, and the library drops the counts for the request: every opaque byte gets the
    fixed price of D15, which is cut to fit. Nothing is unpriced, and the request is not dropped. The check can act only
    when the forwarded body holds a counted block. It is not run when check 8, 9 or 10 fails, or when the request has
    no usage. It is not reported when the media is cut to the bill (check 11): the room is then 0, so the counts are
    dropped, and `media_tokens` already names the cause.

If check 8, 9 or 10 fails, the library prices nothing for the request. Each operation goes to `Unpriced` with the
reason `bad_usage`, `ratio_range` (or `media_unseen`) or `breakpoints` (the first check that fails, in that order), no cache effect is
added, and the cache state for the next request is unknown, as for a response with no usage (§8). The check name
equals the reason. A check on a request with no usage is not run: that request is `no_usage`.

**Which failures are fatal.** `sum`, `unique_change` and `spans` mean that the list of operations or its attribution is
wrong. `CheckFailure.Fatal` reports this, and `Result.Reliable` is false when any failure is fatal. A host that must not show
an unmeasured figure reads these two, and it keeps no list of check names. Every other check is informational. A check
that the library adds later is classified in `Fatal` only, so it gates every host at once. `order` and `attribution`
have no check: attribution holds by construction, and the library does not test the order.
`conservation` is informational on purpose: with `sum` passing it differs only by the ratio's rounding beyond its
tolerance, so `Reliable` can be true while `conservation` is reported. A host that wants that signal reads `Result.Checks`.

**The numbers of a failure.** A `CheckFailure` carries the numbers behind it in typed fields, so a host never parses
`Detail`. A number is nil when the check has no such number; 0 is a real value. `Want` and `Got` always have the same
unit, `Unit()`, so `Want - Got` has a meaning wherever both are set. `Unit()` depends only on `Check`.

| Check | `Unit()` | `Want` (`WantAfter`) | `Got` (`GotAfter`) | Other fields |
|---|---|---|---|---|
| `sum` | bytes | Bytes the bodies changed in `Section` | Bytes the operations claim for `Section`, as a net | `Section`, `Claims` (the spans of applied operations in `Section`) |
| `conservation` | tokens | The bill difference | Tokens the operations claim | |
| `spans` | bytes | Span bytes before (after) | The operation's bytes before (after) | |
| `size_range` | bytes | — | The bytes before (after) of the operation, or of its span, that is over the limit | `Limit`, `LimitAfter` |
| `size_tokens` | — | — | — | `Tokens`, `TokensAfter`, `Bytes`, `BytesAfter`, `RatioMin`, `RatioMax`, for the span (or the operation with no spans) that failed |
| `media_tokens` | tokens | Tokens billed | The media price | |
| `opaque_tokens` | tokens | Tokens billed | Tokens counted for the opaque bytes | |
| `shared_warm` | — | — | — | `Section`, `Index` |

A `size_tokens` failure sets only the side that failed: `Tokens` and `Bytes` for before, `TokensAfter` and
`BytesAfter` for after. The other side passed, or had no count (`Tokens` 0) and was not checked. A side fails when
tokens ÷ bytes is above `RatioMax`, or tokens ÷ text bytes is below `RatioMin`. The text bytes are the bytes less the
media and opaque bytes of the range; they have no field, so a host must not repeat the rule from these numbers.

The other checks have no numbers. `Detail` is built from these fields, and it adds some numbers that have no field:

- `media_tokens`: the media tokens after the cap.
- `opaque_tokens`: the opaque bytes that have a count, and all the opaque bytes.
- `size_tokens`: the numbers of the side that did not fail.
- `bad_usage`, `ratio_range`, `media_unseen`, `breakpoints` of the request: the usage, the breakpoint count and the
  forwarded bytes; `media_unseen` also the unseen media blocks.
- `bad_usage` of one spend operation: the call usage, output and cost.

The events schema sends the fields, never `Detail` (`docs/events/events.md` §6.8.1).

### 6.6 The dollar figure

The library returns tokens. A host turns tokens into money with the function `accountant.Figure`.
The one exception is a head removal that has no `Result`: `RemovalSaving` prices it (below).
**A host must use these two. A host must not price a saving itself.** The `metrics` sink and a dashboard then show the
same dollars for the same request. A host keeps only the mapping from the figure to its own rows, columns and
labels.

```go
func Figure(in FigureInput, p SizedPricer) USDFigure
```

`SizedPricer` is the host's rate table: `PriceAt(model, at, tier, req RequestContext) (usdPerToken, estimated)`.
`RequestContext` carries the request context, so the interface can grow a field later without another breaking
signature change. It holds `PromptTokens` (`0` means the size is unknown: the host gives the rate of a small
request) and `Endpoint`. `Endpoint` is the upstream endpoint, route or host the request was billed on, for a
host whose rate table is keyed by endpoint as well as model (the same model on two routes can bill at two
rates); `""` means the model alone decides the rate, exactly as before. A zero-value `RequestContext{PromptTokens: N}`
behaves identically to the bare `promptTokens: N` of earlier releases. `FigureInput` holds `Model`, `At`, the
billed `Usage` (fresh input, cache read, cache write, 1h write), the billed `Output`, the `Result`, `Unsized`,
and `Endpoint` (passed through to `RequestContext.Endpoint`). A host whose rates ignore the prompt size sets
`Unsized`: no size is derived and no re-rate is booked.

**Sizes.** The size sent is `Input + CacheRead + CacheWrite`. The size without the operations is that size plus
the tokens the counted operations saved, minus the tokens they caused. A counted operation is not `DryRun` and
not a `spend`. A cache effect and the interaction move tokens between tiers, so they do not change the size.
Saved tokens (of an operation or an effect) are priced at the size without the operations. Caused tokens are
priced at the size sent.

**The re-rate.** When the two sizes sit on different sides of a price line, the tokens that stay in both requests
change rate too. Per tier: `stay x (rate without - rate sent)`. Stay is the billed tokens of the tier, minus
what the counted operations caused, minus what the counted cache effects caused (an effect prices its own whole
difference, so its Caused tokens do not stay). An `InBaseline` break is booked nowhere, so its tokens stay.
All output stays. The re-rate can be negative. The operations that moved the size own it:

- If the operations made the prompt smaller, each operation with net saved tokens (saved minus caused, above
  0) takes a share in proportion to them.
- If they made the prompt larger, each operation with net added tokens takes a share in proportion to those.
  So an operation that pushes a prompt over a price line pays the premium of the tokens that stay.

The share goes into `ByComponent`. A net saver's share also goes into `ByComponentFirst`. An adder saved
nothing, so its share is not there. With no such operation the amount is `UnownedReRateUSD`. That is a guard:
the sum of the nets is the size difference, so a re-rate always has an owner today.

**The fields of `USDFigure`.**

| Field | Meaning |
|---|---|
| `ByComponent` | Net dollars of each operator: saved minus caused, plus the breaks and mark effects it owns, plus its re-rate share. |
| `ByComponentFirst`, `ByComponentReplay` | The Saved tokens by tier: write and input (a first removal, with the re-rate share of a net saver) and read (a replay). An adder's re-rate share is in `ByComponent` only. |
| `ByComponentSaved`, `ByComponentSavedAsRead` | The Saved tokens at their own tier, and the same tokens priced as reads. A host that must hold back an uncertain figure builds its lower bound from them. |
| `KeepAliveSavedUSD`, `TTLUSD` | The rescue and head-TTL (premium plus rescue) effects. |
| `EndedBreakUSD` | The break an ended change left behind. No operation owns it. Negative. |
| `UnattributedBreakUSD` | Breaks the client body has too (`InBaseline`), and breaks of a change no counted operation made. Shown, never counted. |
| `UnownedMarkUSD`, `UnownedReRateUSD` | Mark effects and the re-rate that no operation owns. The host chooses the row. |
| `InteractionUSD` | `Interaction` minus `InteractionCaused`, at the size without the operations. |
| `CallUSD` | The cost of the `spend` calls, each at its own model and size (or at `ModelCall.PromptTokens` when the host set it: §6.8), but the request's `Endpoint`: a call has no endpoint of its own. A separate bill: not in `DeltaUSD` or `TotalUSD`. |
| `DeltaUSD` | `ByComponent` + `EndedBreakUSD` + `UnownedMarkUSD` + `UnownedReRateUSD`. |
| `CountedUSD()` | `DeltaUSD` + interaction. The figure a host counts when it shows keep-alive and TTL on their own rows. |
| `TotalUSD()` | The bill difference: `DeltaUSD` + keep-alive + TTL + interaction. |
| `Lines`, `Effects` | Every priced amount, by operator and tier, and every priced effect. The `metrics` sink labels its counters from them. |
| `Unpriced`, `Estimated` | `Unpriced` has one form, `"opID:reason"`, split at the first colon. A reason with no operation has an empty opID: `":effect_<kind>_unknown_kind"` for an effect of an unknown kind. A call on an operation that is not a spend gives `"opID:not_spend"`. `Estimated` is the estimated mark of the counted operations and effects. |

An effect is **counted** when it is in the bill difference. A break the client body has, a break of a change no
counted operation made, and an effect of an unknown kind are not counted: they are not booked and their Caused
tokens stay.

**What stays in the host.** Which components have a row, how a request is held back (a held lower bound),
the gates of its own (§6.7), and the names of rows. These are host policy. The figure gives a host the
numbers it needs for them (`ByComponentSaved`, `ByComponentSavedAsRead`) and no more.

#### Removal from the head: `RemovalSaving`

A tool declaration filter and a tool deferral take tokens out of the head of the prefix. A host that has no
`Result` for them (a dashboard row from stored counts, a ledger) prices them with one function:

```go
func HeadTier(u Usage) Tier
func RemovalSaving(in RemovalInput, p SizedPricer) RemovalFigure
```

- `HeadTier` gives the tier the head was billed at: cache read, else cache write (1h when `CacheWrite1h > 0`),
  else input. **Why 1h on a mixed write:** the provider's constraint is that longer lifetimes come before
  shorter ones in prompt order (tools, then system, then messages; [cached-prefix.md](cached-prefix.md)). So
  when any 1h tokens were written, the first breakpoint, which ends the head, is 1h. This follows from the
  provider constraint alone. The context-guru proxy also keeps the order: `apply/headttl.go` and
  `apply/breakpoint.go`, in that repository, write 1h only into the head, relabel every mark, or copy the
  client's TTL. A provider that bills no 1h tokens reports `CacheWrite1h` 0, and the head is 5m.
- `RemovalSaving` prices `Removed` tokens at that tier and at the size without the change: the billed size plus
  the net tokens removed, rounded up. `Added` tokens (a names list) price at the billed size.
- **`Ratio` replaces the tokenizer factor.** With `RemovalInput.Ratio` set (`Result.Ratio`, or one rebuilt with
  `RatioFromText`), the library converts the bytes: `Removed` is `Ratio.Tokens(RemovedBytes)` and `Added` is
  `Ratio.Tokens(AddedBytes)`, the conversion of §4.2 rule 7. These are the provider's own tokens, so the factor is
  1 and `Removed`, `Added` and `Factor` are ignored. The bytes are bytes of text. A capped ratio makes `RemovalFigure.Estimated` true. With `Ratio` nil, nothing changes.
- `Factor` is the host's tokenizer correction. It applies only when `Ratio` is nil. The figure applies it once, to the tokens and to the size. The
  library has no tokenizer, so the host gives it. 0 or less means 1.
- `Unsized` prices both sides at size 0, the rate of a small request.
- `Endpoint` is passed to the pricer as `RequestContext.Endpoint`, for a host whose rates are keyed
  by endpoint, as in §6.8. `""` (the default) means the model alone decides the rate.
- `PerTokenUSD` is the price of one removed token at the size without the change: the host's token with the factor included when `Ratio` is nil, the provider's token (factor 1) with a `Ratio`. A host
  that splits a removal between names uses it. It does not depend on `Removed`, except through the size.
- **No re-rate.** `RemovalSaving` prices the removed and the added tokens only. It does not price the tokens that
  stay when the two sizes sit on different sides of a price line, as `Figure` does. With rates that rise with
  size, that term is positive, so the figure is a lower bound of the full counterfactual.
- **Rules version (R46).** `RemovalFigure.Version` is `RulesVersion`, the same number as `Result.Version`. A host
  that records the figure stores it as `OpsVersion`. A change to the tier rule or the size rule changes it. It is 4
  since R58's cut break (accountant#250): a break whose rewrite span starts in the baseline cut is charged
  `InBaseline`, once for each cut, so a session that compacts past the R58 point books a different figure. It was 3
  since Option B (accountant#200): a carried change can end by item fingerprints, and a pure removal is stored at the
  start of its range. It was 2 since the cache split effect was removed: a request that carries a `cg:cachesplit:`
  item prices differently. The `Ratio` API did not change it: that path is opt-in and a nil `Ratio` changes no figure.

### 6.7 When a host books no saving

Some figures must not be booked. `Withhold(res)` returns the first gate that a `Result` fails,
or `""`. The gates are in the library, so every host and the `metrics` sink gate a request the same way, and
a new fatal check gates all of them at once (§6.5). The gates, in order:

| Reason | The gate that fails |
|---|---|
| `check_sum`, `check_unique_change`, `check_spans` | That fatal check (§6.5). The list of operations or its attribution is wrong. A `sum` failure in a section that no applied operation claims (`Claims` is 0) does not gate (see below). |
| `check_other` | A fatal check with no reason of its own. A check that becomes fatal gets it until it has a name. |
| `unpriced` | An entry in `Result.Unpriced` with a reason other than `penalty_unknown`, or a cache effect of a kind the library does not know (§6.6 books nothing for it). `penalty_unknown` does not gate: the figure is an estimate (§6.4). |
| `implausible_size` | The operations saved more message tokens than the client messages held plus the message tokens the operations caused. |

**An unreported change.** A host plugin can change the body and report no operation, for example a plugin
that injects text into `system`. The `sum` check then fails for that section, and no applied operation has a span
there: `Claims` is 0. A lost thread state gives the same failure (§4.6): the change it no longer applies has no
claim. The reported operations of the other sections are still right, so `Withhold` does not gate on such a
failure, and their savings are booked. `CheckFailure.Fatal` does not change: the failure is still fatal, and
`Reliable` is still false. Only `Withhold` scopes it.

A `sum` failure in a section that operations claim (`Claims` above 0) still gates. Two operations can claim one
change, as in cortex#2134. A claim can be false. A reported and an unreported change can share the section. In
each case the library cannot tell which bytes are whose. `Withhold` reads `Claims`, not `Got`: `Got` is the net
of the claims, so a false removal of N bytes beside a real insert of N bytes gives `Got` 0 too.

**The size bound.** An operation receives the body that the operations before it left: the client body plus
what the inserting operations added (check 13, §6.5). So the operations cannot save more tokens than the client
body had plus the tokens they caused. `Withhold(res)` tests this bound with the library's own size. `Withhold` takes no size argument. Only the messages section counts:

- **The unit** is the byte ratio of this request (the same ratio as check 6), on both sides. The bound
  never uses the host's own token counts (`Size.Tokens`, `Size.OpaqueTokens`). Opaque bytes, such as a
  thinking block, are priced as `MessageTokens` prices them: at the count of the body, else at the D15
  price. A host count can be denser than the request average, for example for hex or code.
  If one side used the host count, an honest request would be withheld.
- **The size** is `Result.MessageTokens`: the tokens of the messages of the client body, at that ratio. It is
  0 when nothing was priced.
- **The saved tokens** are `PricedOp.SavedMessages`: the size of the spans in the messages section, at that
  ratio, in every tier. It can differ from the messages part of `Saved`, which uses the host count when the
  host gives one. **The caused tokens** are `PricedOp.CausedMessages`, the same way.
- An operation that is `DryRun` or a `spend` is not counted.
- The request is withheld when the saved message tokens are above `MessageTokens` plus the caused message
  tokens. A request that saved nothing in the messages always passes.
- **What it can catch.** A saving larger than the messages could hold, at one ratio. The span and sum checks
  already keep the claimed bytes inside the body, so this bound is a second defense for a result that passes
  them by an error in the library or in a host that builds a `Result` by hand.
- **What it cannot catch.** A wrong host token count. Check 12 limits that count to 0.05 to 2 tokens a byte,
  and conservation (check 6) tracks the gap. A host that needs a bound on its own count builds that bound itself.

**Why only messages.** A host measure that counts the tool declarations withholds a healthy request. Example
(context-guru#907): a deferral removes 2,188 tokens of tool declarations from a request whose messages hold
121 tokens. 2,188 is above 121, but no message token was saved. The tool declarations and the system are not
messages, so the bound ignores `Saved` in those sections. `Saved` itself still holds them: the figure books them.
The tokens that an operation caused in the tools or the system do not widen the bound for the same reason.
Example: `retrieve` inserts 25,000 tokens into an 8,000-token body of messages, and `cmdfilter`
removes 20,000 of them. 20,000 is above 8,000, but not above 8,000 + 25,000, so the request passes.

**The size argument was removed.** Earlier releases let a host pass its own prompt size to `Withhold`, with the
constant `SizeNotGiven`, and the `metrics` field `Observation.TokensBefore`. v0.14.0 removed the size argument, `SizeNotGiven` and `Observation.TokensBefore` (rossoctl/context-guru#1523).
A call with a size is a compile error. `Withhold` no longer returns `size_unknown`. v0.14.0 kept `WithheldSizeUnknown`, deprecated, for one more release, and this release removes it (#144). A host that names it gets a compile error. Old log lines can still hold the value `size_unknown`.

**What a host books for a withheld request.** No saved or caused tokens of an operation, no cache effect and
no interaction. The call of each `spend` is real cost, so the host books it. A host can have more gates of
its own, for example a figure with no row (`cortex-wiring.md` W6.5). `Withhold` is pure: it does no I/O,
and the same input gives the same reason.

### 6.8 Keep-alive costs

A host prices a keep-alive ping, a cache miss, a billed request and its own model call with these functions. It does not write the
formula itself. All of them are pure and do no I/O. The rate table is the host's [SizedPricer] (§6.6).

| Function | Result |
|---|---|
| `PingCost(PingInput, p)` | `Prefix x read + FreshInput x input + Output x output`. Every rate is at the prompt size `PromptTokens`. When it is 0 or less, the tier is the one of a prompt of `Prefix + FreshInput` tokens. A tier with no tokens makes no price call. Each product is rounded on its own, so no CPU fuses a multiply and an add. |
| `MissCost(MissInput, p)` | `max(0, Prefix x (write - read))`. `write` is the 5-minute rate, or the 1-hour rate when `OneHour` is set. Every rate is at `PromptTokens`. When it is 0 or less, the tier is the one of a prompt of `Prefix` tokens. With `HeadTokens` above 0 the entry is mixed (a 1-hour head and a 5-minute tail). While `HeadAlive` is set, the cost is `(Prefix - HeadTokens) x (write5m - read)`. A `HeadTokens` above `Prefix` counts as `Prefix`. A mixed entry with no tail costs 0 while the head lives, and makes no price call. Otherwise the head adds `HeadTokens x (write1h - read)`. Each product is rounded on its own, and the head comes last. |
| `AvoidedMissesUSD(n, miss)` | `n x miss`, never negative. |
| `RequestCost(RequestCostInput, p)` | The bill of one request, with the same bits as the bill that a host stores: `Input x input + CacheRead x read + CacheWrite x write5m + Output x output`, then `+ CacheWrite1h x premium`. Every write token is priced at the 5-minute rate. The `premium` is the 1-hour rate minus the 5-minute rate, and only when it is above 0. A 1-hour rate below the 5-minute rate has no premium, so those tokens stay at the 5-minute rate. Each product is rounded on its own, so no CPU fuses a multiply and an add. Every rate is at `PromptTokens`. When it is 0 or less, the tier is the one of the prompt `Input + CacheRead + CacheWrite`. A `CacheWrite1h` above `CacheWrite` is clamped to `CacheWrite`. |
| `LatePingCost(LatePingInput, p)` | A ping that fires after its entry expired. It is a `RequestCost` with the prefix as a write: `FreshInput x input + Prefix x write5m + Output x output`, and with `OneHour` the prefix pays the premium on top. Every rate is at `PromptTokens`, or at the tier of a prompt of `Prefix + FreshInput` tokens when it is 0 or less. A write rate of 0 or less is unknown, as in `MissCost` (with `OneHour`, the 1-hour rate is checked too): the result is 0 and `estimated` is true. A ping with no prefix has no such check. |
| `CallCost(CallPriceInput, p)` | One model call that the host made, inline or late, by the rule that `Figure` uses for the call of a `spend` (its `CallUSD`): `Input x input + CacheRead x read + (CacheWrite - CacheWrite1h) x write5m + CacheWrite1h x write1h + Output x output`. Every rate is at the call's own model (`Call.Model`, else `Model`) and at the call's own prompt size `Input + CacheRead + CacheWrite`, with `Endpoint` -- unless `Call.PromptTokens` is above 0, when the tier is picked at that size instead (see below). Each product is rounded on its own, and `Figure` reads the same products, so a late call and an inline call of the same usage have the same bits. `CostUSD` is not read. `CallPrice.Unpriced` is `ping_result_unknown` for a call with no usage, `bad_usage` for a usage that fails check 8, and `no_rate` when every rate the pricer gave was 0 and estimated (an unknown model). `CallPrice.Cost()` is nil when the call is unpriced. |

**A call a host split into more than one ledger entry.** A provider bills one call once, at the rate tier
of its own whole prompt. A host that reports a split of one call as two operations -- for example a
keep-alive ping (a reduced usage) and a `spend` whose `ModelCall` holds the rest -- must not let each part
pick its rate tier from its own, smaller usage: above a long-context threshold, the parts then add up to
less than the provider actually billed. `ModelCall.PromptTokens` is the fix: the prompt size of the WHOLE
call the provider billed, set on each part. `PingOps` copies the field onto the ping's own `ModelCall`;
`priceCall` reads it later, in `Figure`'s `addCall` or in `CallCost`: when it is above 0, it replaces the
part's own `Input + CacheRead + CacheWrite` for the purpose of picking the tier; the part's own usage
still decides how many tokens of each tier are priced. 0 or below (0 is the default) means the call was
not split, and behavior is unchanged.

- **Unknown rate.** A model that the pricer does not know gives the pricer's dollars (0 for an unknown model) and `estimated` true. A write
  rate of 0 or less in `MissCost` is unknown too. `CallCost` reports an unknown model as `no_rate`, with no
  cost (`CallPrice.Cost()` is nil). A host reads that as "unknown", never as "free". A guard that uses the result then
  fails open.
- **The floor.** A miss never costs less than 0. A write rate at or below the read rate gives 0.
- **What the host owns.** The size of the ping body (`FreshInput`), its output budget, and the prompt size
  that picks the tier (`PromptTokens`, when it is not `Prefix + FreshInput`) are facts about
  the host's own request. The host gives them. The library only prices them.
- **Endpoint.** Each input struct (`PingInput`, `MissInput`, `RequestCostInput`, `CallPriceInput`, and
  `LatePingInput` through its embedded `PingInput`) has an `Endpoint` field, passed to the pricer as `RequestContext.Endpoint`, for a
  host whose rates are keyed by endpoint. `""` (the default) means the model alone decides the rate.

### 6.9 The compaction point of the baseline

Spec [R58](spec.md#r58). The baseline is the client body: what the client alone would have sent. A real client cannot
send a body above its model's window. When its prompt reaches the window, it compacts: it replaces the messages so far
with a short summary. Without this limit, a rewrite that removes a large span would save that span again on every later
request, long after the client would have compacted (accountant#151).

**What the host passes.** Two optional fields of `RequestMeta`, on each request:

| Field | Meaning |
|---|---|
| `Window` | The model's context window, in tokens. |
| `CompactionPoint` | The token count at which the client compacts its own body, when that is not the window (for example, a client that compacts at 95% of the window). |

The point is the lower of the two when both are above 0, and the one that is above 0 when only one is. A value of the host replaces
the default. When both are 0 or negative, the point is the **default window** of the request's model. The library keeps a short
table of provider windows (`modelwindow.go`). It holds the model's window only, never the point at which some client compacts:
that is the host's to give in `CompactionPoint`. The table matches one whole normalized id (lower case, no `[1m]` mark, no gateway or
vendor prefix, no Bedrock version, no date) and never a prefix. It lists claude-opus-5, claude-sonnet-5, claude-opus-5-5, claude-sonnet-5-5 and claude-haiku-5-5 at
1,000,000, and claude-opus-4-5, claude-sonnet-4-5 and claude-haiku-4-5 at 200,000. A model with a 200k window and a larger one behind a flag is listed
at 200k: the smaller value can only lower a saving. A host that runs the larger window passes it in `Window`. No OpenAI model is
listed. A model that is not listed has no point, nothing in this section applies, and every figure is as before.

**The warning (accountant#231).** With `Window` and `CompactionPoint` both 0 or negative and the model not listed,
`compactionPoint` returns 0 and `Result.BaselineCompaction` is nil: the baseline never compacts, so a saving the host
reports against it grows without a cap on a long session. `Compute` logs one `slog` WARN for this, the same R26 exception as the failed-check
warning (§6.5): message `accountant requestmeta unset`, with the field, the effect, the model, and the request, session
and thread IDs. `Preview` never logs, and a retry does not log twice, exactly like the check warning. It changes no
figure. The live byte-to-token ratio and the thinking-token count (also raised by accountant#231, from
context-guru#1616's audit) stay documented-only for now: both depend on the host wiring a `Recorder`, not just a
`RequestMeta` field left at its zero value, so they need their own design before a check can fire.

**The rule.**

1. The baseline size is the client body in tokens (the request's own byte ratio), less the tokens that the spans at or
   before the cut removed (step 4).
2. When the baseline size reaches the point (at or above it), the baseline compacts on this request. The cut is the last position of the
   client body of this request. It is stored with the hash of that position. A hash covers its whole prefix, so an equal hash
   on a later request proves that the client body still starts with the same messages.
3. A request keeps the stored cut while the client body still holds it. If the hash differs, or the position is gone (the client
   compacted for real, or edited the old messages), the cut is dropped, and the client body is the baseline again. A request
   with no point drops the cut too. A body with no messages can never hold a stored cut (its hash position is always gone), so
   such a request drops the cut the same way. A request that is not measured but still holds the stored cut — no usage, or an
   invalid one — keeps the whole cut and makes no new one, `Fired` included: it never ran the fire test, so it is not a
   measurement that the baseline held below the point (step 6, accountant#250 round 2).
4. A `rewrite` span in the **messages** section that starts at or before the cut books no saved tokens and no interaction. It
   keeps its added tokens (a cost). A span of `tools` or `system` is never cut: the client keeps those. A span that starts
   before the cut and reaches past it books nothing, as a whole (the doubtful part goes down).
5. The saved tokens that step 4 left out are taken out of the bill difference in check 6. The baseline lacks them too,
   so the check still holds. `Result.BaselineCompaction` shows the point, whether this request is the one where the baseline
   compacted (`Fired`), the cut (`At`) and the tokens left out (`NotBooked`).
6. A break ([§5.2](#52-classifying-a-break) row 1) whose rewrite span starts at or before the cut is also a break the
   baseline's own compaction would have caused: its summary writes that span cold too. The library charges that break
   `InBaseline`, once for each cut (accountant#250), naming the rewrite's own span at the break's position, not any
   span of the same change. A second break whose span also starts in the same cut still counts (`InBaseline` false):
   the cut gives one free break, not one for each rewrite in it. The stored cut must also still hold (the client body
   starts with the same messages, by hash): a real client edit always starts a new, unused cut, even when it leaves the
   new cut's position at the same flat index as the old one. A cut that fires right after another cut that also fired
   is the same compaction episode (the baseline never held below the point in between) and carries the stored break's
   use forward; only a cut that fires after a request that held *without* firing — a real new compaction — starts with
   its own break unused (see "a known limit, bounded" below).

**The size of the baseline after its compaction.** The library takes the baseline summary as the same size as the forwarded
body over the removed span. So the baseline after the cut is the client body less the tokens of the spans in the cut. The
host does not give a ratio. It is the best estimate the library has: the host's own rewrite is a summary of the same span.
A host that knows a better size cannot give it today. A larger baseline summary would raise the saving, so the library
does not take one. The baseline then grows with the same messages as the client body, and
compacts again when it reaches the point again.

**Forks and the rescue.** A fork does not inherit the cut of its parent: its baseline starts from its own client body, so a
summary can book again in the fork until the fork's baseline reaches the point. The rescue effect keeps its full value after
the cut: it credits what the ping read, and the ping read it whatever the baseline holds.

**Out-of-order requests.** An out-of-order request's own result can still carry the cut's break `InBaseline`, the same as
any other request's. The state does not keep the charge: `nextState` restores the whole stored state afterward, cut
included (accountant#16), so a later, in-order request that lands after it can charge that same break again, which is
rare and already how every other out-of-order figure in this section behaves.

**What the library does not count.** The call that the baseline's client would make to write its summary, and the cold write of
that summary beyond the one break step 6 charges, are not counted. The library never sees that call, and a host that could
price it has no way to tell the library. A baseline that pays them costs more, so a saving against it is larger. Leaving them
out can only lower a saving.

**What can only lower a saving.** The cut covers the whole client body of the request on which the baseline reaches the point,
so a change reported on that very request books nothing. A span that reaches past the cut books nothing. The baseline's
cold tier is not modeled: the tokens after the cut keep the tier that the client body gives them.

**A known limit, bounded.** While no rewrite span has ever been in the cut, step 1's drop is 0, so the cut simply extends
to the client body's own last position on every request that stays above the point. With no body growth between two such
requests, the extended cut is the same cut (same `At` and the same hash), so it gives no second free break on its own. A
summary small enough to leave the baseline above the point, with the body still growing, does meet a fresh-looking cut
each time, firing again on every later request. `BaselineCut.Fired` tracks this: it is true on a request that found the
baseline at or above the point, as opposed to one that only found the stored cut still held. A cut that fires right after
another that also fired carries `BreakUsed` forward — the baseline never held below the point in between, so it is the
same compaction episode, not a new one — and so step 6 still gives it no second free break. Only a cut that fires after a
request that held *without* firing — the baseline really dropped below the point, from an earlier drop large enough, and
crossed it again — is a real new compaction, and only that one starts unused. The rule still never raises a saving: a cut
reaches that state only by the baseline truly leaving and re-entering the region at or above the point.

**Example** (accountant#151). Window 1,000,000. A summary at a client body of 900,000 removes 819,800 tokens. That request
books 819,800 at the cold write tier: the baseline is below the window. The next request, at 950,000, books 819,800 at the read
tier. The request at 1,000,000 reaches the window: the baseline compacts, the summary books 0, and so does every later
request, until the baseline (the client body less 819,800) reaches 1,000,000 again, at a client body of 1,819,800.

## 7. Billing plans

How a host records the result, the size limit on recorded changes, and the totals over a session
or thread are in the wiring document (W7.1 to W7.3).

### 7.1 Billing plans

`accountant.Compute` returns the same tokens for each tier for an API user and for a subscription user. The
host converts them to a value by the request's `Billing.Mode`:

| `Billing.Mode` | Value of a saving | Value of a spend | Shown as |
|---|---|---|---|
| `api` | tokens × the provider's rates | `Call.Usage` × the provider's rates | money saved; money spent |
| `subscription` | tokens × the **weights**, in usage-limit units | `Call.Usage` × the same weights | usage-limit headroom; an API-equivalent dollar figure beside it, labelled "API equivalent" |
| `unknown` | as `api`, with every figure marked `Estimated`, recorded with `Basis = unknown` | as `api` | money, marked estimated, never in a money total |

**Weights.** A weight says how much one token of a tier counts against the usage limit, compared
with one input token. The provider does not publish weights for each tier. So the default weights
are the ratios of the API rates (input 1, cache write 5m 1.25, cache write 1h 2, cache read 0.1,
output 5), and every subscription figure is marked `Estimated`. A host can set measured weights in
its config ([§11, question 2](spec.md#q2)).

**Keep-alive on a subscription.** A ping on the user's own credential uses the user's usage limit,
not money. The keep-alive window still adds up (§4.4), in usage-limit units.

**Detection.** The credential's *shape* alone is not enough: a gateway JWT (Keycloak, Entra ID, a
Vertex service account) and a ChatGPT login JWT look identical, and an opaque bearer token (a Groq
or LiteLLM key) has no recognizable shape at all. So the host also reads the request's
**destination** -- the host and path the client addressed -- and the rule recognizes a
subscription login by a positive match on host, path or a specific header, not by the credential's
shape alone. Every other credential defaults to `api`; the host does not need to list every
provider's API key format.

Cortex and the proxy must use one rule, so the rule lives in `accountant` as a
`BillingClassifier`:

```go
type BillingRequest struct {
    Header http.Header
    Host   string // destination host as the client addressed it; a port is ignored; case-insensitive
    Path   string // URL path
}

// BillingRule: an empty match field matches anything; every field the host sets must match.
type BillingRule struct {
    Name       string      // required; returned in Billing.Rule
    Host       string      // exact host, or "*.suffix" (subdomains of suffix only, not the bare suffix)
    PathPrefix string      // prefix of the path
    Header     string      // a header name that must be present with a non-empty value
    Credential string      // prefix of the credential: x-api-key / x-goog-api-key / api-key; the Bearer
                            // token; or, for any other Authorization scheme, the whole Authorization value
    Mode       BillingMode
}

func NewBillingClassifier(rules ...BillingRule) (*BillingClassifier, error)
func (c *BillingClassifier) Classify(r BillingRequest) Billing
```

`Classify` runs, in order:

1. **The host's own rules**, in the order given. The first match wins. A host adds a rule for a
   credential shape accountant does not recognize (for example, a Copilot or a coding-plan token,
   which no release has verified yet) or to override the fixed list for its own gateway.
2. **accountant's fixed list.** The first match wins; `Billing.Rule` carries the matching rule's
   name:
   - an `x-api-key`, `x-goog-api-key` or `api-key` header with a non-empty value -> `api`
     (`api-key-header`). An empty value is treated as absent, not as a credential of unknown type.
     When one of these headers is present and non-empty, `Authorization` is not read at all.
   - `Authorization: AWS4-HMAC-SHA256 ...` (an AWS SigV4 signature, as Bedrock takes) -> `api`
     (`sigv4`). AWS has no subscription login.
   - `Authorization: Basic ...` -> `unknown` (`basic-auth`). Basic auth names no LLM provider's own
     credential shape; until a host shows otherwise, it stays unknown rather than defaulting to
     `api`.
   - `Authorization: Bearer sk-ant-oat...` (Claude Code's OAuth token from a subscription login) ->
     `subscription` (`anthropic-oauth`).
   - the header `chatgpt-account-id` is present with a non-empty value, OR the host is
     `chatgpt.com` with the path prefix `/backend-api/codex/` -> `subscription` (`chatgpt-codex`).
     This is what tells a ChatGPT login apart from any other JWT.
   - the host is `cloudcode-pa.googleapis.com` with the path prefix `/v1internal:` -> `subscription`
     (`gemini-code-assist`, Gemini CLI's Google-login endpoint). This rule runs before the next one,
     because the same `ya29....` token also reaches Vertex AI as a plain API credential.
   - `Authorization: Bearer sk-...` (including `sk-proj-...`), `Bearer AIza...` or `Bearer ya29....`
     -> `api` (`bearer-api-key`).
3. **The default.** Any other credential -- another `Authorization` scheme or bearer, a JWT
   included -- means `api` (`default-credential`): the credential exists, so something is paying
   for the request, and nothing it reads says "subscription". No credential at all means `unknown`
   (`no-credential`): the host does not know who is paying.
   - The scheme and `Bearer`/header matching are case-insensitive, and any run of whitespace is
     allowed between the `Bearer` scheme and its token, exactly as before.
   - An `Authorization` header that is present but holds only whitespace carries no credential, the
     same as an absent header: it means `unknown` (`no-credential`), never `api`. A bare
     `Authorization: Bearer` with no token (the scheme alone, no second field) is the same case.

`accountant.BillingFrom(h http.Header) Billing` still exists, for a host that only has the headers
(for example, a plugin that rewrote a credential before the pipeline saw the destination): it is
`Classify` with the fixed list only, no host rules, no host or path. A nil or zero-value
`*BillingClassifier` runs the fixed list and the default the same way.

**Behavior change.** Before this classifier, `BillingFrom` read a JWT's shape as `subscription`
and an unrecognized bearer token as `unknown`. Both now default to `api`, unless the request
matches the ChatGPT or Gemini Code Assist rule above. A gateway JWT (Keycloak, Entra ID, a Vertex
service account) and an opaque bearer (Groq, LiteLLM) were billed wrong before this change; they
bill correctly as `api` now. A ChatGPT login is still recognized, by its `chatgpt-account-id`
header or its host and path, not by its JWT shape.

Both hosts must call `Classify` (or `BillingFrom`, if they cannot read the destination) on the
**client's** upstream credential header (`x-api-key`, `x-goog-api-key`, `api-key` or
`Authorization`) before anything rewrites it — not on the proxy's control-plane login
(`proxy/authmode.go`), which is a different credential. A contract test in each host feeds the same
captured headers and destination and expects the same `Billing.Mode` and `Billing.Rule`.

**Recording.** `event.Saving` and `SpendRecord` gain `Basis`: `usd`, `subscriptionEquivalent` or
`unknown`. `TotalAvoidedUSD` and the cost ledger count only `Basis = usd`. A subscription saving goes
in a new usage-limit column, so API-equivalent dollars never enter a money total. An `unknown` figure
is shown beside the totals and is not added to them, because it may be a subscription user's ([R43](spec.md#r43)).

## 8. Errors

The rule: an error in savings never changes the request and never invents money. If a fact is
missing, report too little and say why.

| Situation | Result |
|---|---|
| `accountant.Compute` panics | The host recovers, writes no saving for the request, and increments `ops_price_panics`. The request and its spend record are unchanged. |
| A malformed context operation (unknown kind, negative size or a negative `Size.OpaqueTokens`, a size above the bounds of check 13, a spend whose `Call` has a negative or non-finite figure) | Goes to `Unpriced` with a reason (`unknown_kind`, `negative_size`, `size_range`, `bad_usage`). The other context operations are priced. |
| A `spend` whose `Call` has no usage (a ping that timed out: the host sent it and read no response) | `Unpriced` with `ping_result_unknown`. The cost is missing, not zero, so the window must not show its rescue as a net gain. The rescue is still credited from the read on the request that follows (§4.4) |
| Usage is negative, does not fit the body (tokens per byte outside 0.05 to 2.0), or the request has more than 4 breakpoints or an unknown TTL | Nothing is priced. Every operation goes to `Unpriced` with `bad_usage`, `ratio_range` (`media_unseen` when the ratio is too high and the body holds media with no bytes) or `breakpoints`, and a check of the same name fails (§6.5, checks 8 to 10). |
| Sum check fails | Pricing goes on. A warning is logged. The failure is counted for each plugin on `/v1/pipeline`. |
| No previous fingerprint for the thread | `Boundary` is nil, §6.4, unless `Usage.CacheRead` proves a read (§5.2). |
| Response has no usage | Nothing is priced, as today. The active changes are still kept (§4.6). |
| No rate for a tier | `Saving.Provenance` is empty, as today. Tokens are on the record. |
| Context operator not on the allow-list | Kept on the event, unpriced. |
| `on_error: observe` | `DryRun = true`. Priced and shown as "would have saved", never in totals. |
| `Billing.Mode` is `unknown` | Priced as `api`, every figure marked `Estimated`, recorded with `Basis = unknown`, never in a money total (§7.1). |

## 11. Open questions

These are the open questions about how the library does it. The open questions about behavior
([questions 1](spec.md#q1), 2, 9 and 10) are in [`spec.md` §11](spec.md#11-open-questions).
Where a question has test cases, a host that compares them with its own code marks them `differs` or `notCovered` until it is decided ([§10.3](testing.md#103-what-makes-the-list-exhaustive)).

- <a id="q3"></a>**Q3. Accuracy of the bytes ratio.** The request ratio is an average. Removed content (large JSON
   tool output) may have fewer bytes per token than the average request. Option: `Size` takes a
   content class (`text`, `json`, `binary`) and the library keeps a ratio for each class. Decide
   after measuring the error on real sessions. The optional `Tokens` field on `Size` is done
   (accountant#11), as is the exclusion of base64 media from the ratio. A content class and an error
   range for each `PricedOp` are still open.

- <a id="q4"></a>**Q4. Where the previous request's hashes live (decided, kept here for the record).** The
   counterfactual needs the previous request's hashes on the same thread. Decided: the host keeps one
   Tracker for each thread, and the Tracker keeps the fingerprint (D12, §6.1, wiring document W5). The
   library and the context-guru proxy are built this way. The alternative was a push model: components
   push facts with an identity, and the receiver keeps no state. Then the hashes travel in each push, or
   the context operator keeps them, and who classifies a cache effect changes with it. It is not
   pursued. Q5 applies only if it is taken up again.

- <a id="q5"></a>**Q5. Label volume.** Pushing `change` and `request` as labels on every series gives many series in a
   long session. This must be measured before the push model is fixed.

- <a id="q6"></a>**Q6. Asynchronous recalculation.** A replay should not cause a recalculation every
   time. Recalculation should be async and buffered. A newer request for the same key replaces the
   queued one and keeps its queue position, so nothing starves. The queue design is not written.

- <a id="q7"></a>**Q7. Where the library lives.** Decided: its own repository, `github.com/rossoctl/accountant`, package
   `accountant` (D7).

- <a id="q8"></a>**Q8. Names in Cortex.** `pctx.ReportOps` and the Cortex name for the component that writes to the
   cost ledger have no chosen name (wiring document).

- <a id="q11"></a>**Q11. What the Tracker's state holds.** `ThreadState` has three parts (§6.1): the active context
    operations (with their age: `Requests` and `FirstApplied`), the previous fingerprint (`PrevPrint`),
    and the cache state. The active context
    operations are decided. The other two are in `ThreadState` in this design, and not in what the host
    passes in. A restart keeps all three if the host saves and loads them with `Trackers.Snapshot` and
    `Restore` (question 13, §6.1). Without a snapshot a restart loses them. Whether the cache state belongs in `ThreadState` at all, or is only derived
    from `PrevPrint` and the gap, is not decided.

- <a id="q12"></a>**Q12. How a context operation ends (decided, kept here for the record).** Decided: `Compute` infers the end from the bodies and the splice.
    A change is reported once, and `Compute` applies it on later requests until it ends. It ends when:
    - **a splice removed its position** (a summary replaced it, or the client compacted), or the client
      edited at or before it (§4.3, §5.2);
    - **the client's own item is back at its position.** The forwarded item at the change's position has
      the client item's size again, although the change made it smaller or larger. This is a restore
      in place. The size is compared, not the hash, because the hashes are cumulative and differ when
      another change sits earlier in the body. A `DryRun` is exempt, because it forwards the client's item by design. A change at the start of a pure insertion that ran before the change is exempt too, unless the
      change measured the client's own bytes there. It may edit the inserted item. That item has no client
      position, and the client item at that slot is the one the insertion shifted (accountant#196). An
      insertion that ran after the change is not counted: the change then edits the shifted item, which
      has a client position;
    - **another operator took the item over** (accountant#70). The forwarded item is not the client's and
      not the size the change gave it, and no other change could have used the change's output. The change
      then no longer shapes the item. Keeping it would count the same bytes twice in the sum check, on
      every later request. The rule ends a change only on proof. Another change whose range covers the
      item, and whose size before is not the client's own bytes there, measured an earlier operator's
      output: a chain, and the change stays. This holds also when that change reports spans or a wider
      range. The one exception is a partner that reports one whole item (no spans, no splice) at this
      item with a size before other than the size this change gave it: it chained on another change
      (accountant#199). The rule applies to a change on a whole item (no spans, no splice, not a `DryRun`). It runs with
      a splice in the state, because the positions of a change are in client space and `toFwd` maps the
      item into the forwarded body (accountant#194). It does not run when a splice the calculation applies
      (not ended, not bad, not a `DryRun`; this includes a splice first reported on this request) replaced the
      item's position: the forwarded body holds the splice's content there, not the item. A pure insertion
      (nothing removed) replaces no position, but a change on its inserted item has the insertion's start
      as its position, the slot of the item it shifted. A change there that did not measure the client's own
      bytes may edit the inserted item, so it stays. One that measured them edits the shifted item, and the
      rule runs. A change that edits the first item a splice inserted stays, as before.
      For a change with spans, a stale change still stays and the sum check still fails. It
      repeats until no change ends, because ending one can free the one before it in a chain. It also clears
      a stale change that is already in a saved state. When two changes give the item the same forwarded
      size, the library cannot tell which one ran, and both stay;
    - **another change deleted the item** (accountant#108). Another change, active or reported, rewrites the
      same whole item to nothing (a size after of zero), from the client's own bytes there. It did not
      delete the change's output, and the forwarded body has no item for the change to shape. The take-over
      rule cannot see this, because removals are not mapped: the change's forwarded index holds the next item,
      or nothing. Example: a pruner moves the client's cache mark onto the last tool it keeps, and on a later
      request it deletes that tool too. The rule ends a change only on proof: the change and the deletion
      both read the client's own bytes at that client position. A deletion that did not read the client's
      bytes read an earlier operator's output: a chain, and the change stays. A change that did not read the
      client's bytes may run after an earlier deletion and edit the next item, which has the same index
      because removals are not mapped: it stays too. The rule fires only when the deletion's index is its
      client index. If the next item has the same size as the deleted one, such a change looks like the
      #108 case, the rule ends it, and the sum check fails. The rule applies to a change on a whole item
      (no spans, no splice, not a `DryRun`), and it reads only deletions of that form. It compares positions
      in client space, so it needs no replaced-position guard. The take-over rule reads the forwarded size, so it
      keeps that guard. The deletion rule runs while a splice is in the state. It runs in
      the same repeat as the take-over rule;
    - **for content the operator added** (a size before of zero), the client edited something before
      its position. Its position is in forwarded space, so the client body having nothing there does not
      end it. The item before it is found in the previous request's client body, where the added content
      followed it. When the client removes that item, or every item of the section, the new body has
      nothing there to compare, and the change must still end (accountant#70, case A: the client sends no
      tools after the host added two declarations). The position is in the operator's own output, so it
      counts the content that changes before it in pipeline order (active ones, then earlier reported
      ones) added before it in the same section. That content is not in the client body, so it is taken
      out of the position first. Content that later changes added is not in the position and is not
      taken out. Removals are not mapped: a change that removes whole items before the added content
      leaves the position too large, so a client edit after the content can end it. At the first
      position of a section, the item before it is the last one of the section before, and an edit there
      ends the change too;
    - **for content the operator added, the host stopped adding it** (accountant#89). The forwarded tools
      or system section has as many items as the client section, and each item has the client item's size
      or the size that an in-place change on that whole item gives it. The change can be active, or reported
      in this request: a host that stops adding the content and first trims an item in the same request
      forwards the trimmed size there (accountant#96). A reported change's position is then a client index
      as it is, because its input holds no added content. The host's configuration
      changed (for example to preset `off`, or to a preset that keeps one in-place change and drops the
      added content) and the client edited nothing, so the rule above cannot fire. If the change stayed,
      the sum check would fail by its bytes on every later request. The rule ends a change only on proof.
      A `DryRun` is exempt, because it forwards the client's body by design. The rule does not run for the
      messages section, whose positions go through the splices. A host that drops only some of the added
      items leaves the section larger than the client's, and every change there stays. An item that an
      in-place change with spans shaped keeps them too. Another operator that removes items and adds
      others of exactly the same sizes looks like no change;
    - **for a pure insertion in the messages section, the host stopped forwarding it** (accountant#198).
      The rule above is left out for the messages section, because a second splice the calculation
      applies there (not ended, not bad, not a `DryRun`; this includes a splice first reported on this
      request, the same set `toFwd` reads) would move the same boundary and make the section-wide
      comparison unsound. With the insertion the only such splice in the section, nothing else moves it,
      and the same comparison as accountant#89 runs: the forwarded section has the client's own item
      count, and each item has the client's own size, or the size an in-place change gives it. Ending the
      insertion this way also lets a change on its own inserted item end through the restore-in-place
      rule above, since that change's position is then the same client index the insertion no longer
      shifts. The rule ends the insertion only on proof: with another such splice in the section, or a
      count or size mismatch, it keeps the insertion, and the change on its inserted item too.

    **Positions of in-place changes after added content** (accountant#94). In tools or system, the
    position of an in-place change is in its operator's input, so it counts the content that changes
    before it in pipeline order added before it in the section. The end rules above read the client item
    at that position without that content, as for added content. They read the forwarded item at that
    position without the added content that ended. The rules decide added content first, so an in-place
    change sees which added content the host still forwards. "Ended" is any end in this request, so a
    change with both an added and an in-place span that ends through its in-place span counts as gone too.
    Added content measured no client bytes, so `takenOver` never sees it as a chain partner. When added
    content ends, it leaves `Active`, so the next request cannot take it out of a later change's position.
    The stored position of every later active change in tools or system therefore leaves out the content
    that ended. Content that stays active stays counted, because the next request takes it out itself. A
    change reported in this request ran after the host stopped adding the content, so no position of it
    counts the content that ended: not its client or forwarded position, and not its stored one
    (accountant#100). Only active changes end in this request, and they come before reported ones in
    pipeline order, so this holds for all ended content before a reported change.

    Content that later changes added is not counted. The pipeline order is the order of the items: active
    changes first, then reported ones. So content that a reported change adds before an active change, or
    an active change that the host reports again, is not counted either. The pricing maps the positions
    the same way (accountant#96). The tier of a saving and the media of a size before come from the client
    item without the added content. The tier of a cost and the media of a size after come from the
    forwarded item without the added content that ended. The `ChangeID` of a cache effect (§5.2 row 1, a
    `markPremium`, a `ttlPremium`) comes from the forwarded item without the added content that ended too.
    For a change reported in this request, nothing is taken out for the content that ended, as above.

    A break that a change leaves behind when it ends has no `ChangeID` (§5.2 row 1), because the change
    is no longer reported or active. It is part of the bill difference (§6.3). When added content in tools
    or system ends, the first difference is its slot, and the item after it moves into that slot. A change
    on that item that is active forwards the same bytes as before, so it did not change the position, and
    the break names no change. A change on that item reported in this request changed the position too,
    and the break names it (accountant#96).

    It does not find a change that ends with bytes identical to the changed form. The sum and
    conservation checks (§6.5) still catch a wrong guess after the fact. The proposal that the operator
    names its active `ChangeID`s on each request stays available if this rule proves too weak. It would
    also answer question 13.

    **The fingerprint rule (accountant#200, Option B, step 1).** The host may tell the library what a change did
    to its item, so that the library does not guess from sizes. This is optional. The host sets both hashes on
    the first report of an in-place change of one whole item:
    - `Operation.BeforeHash`: `ItemHash` of the item before the change.
    - `Operation.AfterHash`: `ItemHash` of the item after it.

    `ItemHash` is the hash of one position's own bytes, with no prefix. `NewBody` keeps it in `PosHash.Item`, over
    the same bytes it hashes for `PosHash.Hash` (a host that uses `host/wire` hashes the item without its cache
    marks, so it gives the same bytes). A host that builds its own `Body` sets `Item` itself. `PosHash.Hash` cannot
    serve here: it covers the whole prefix, so it changes when another change sits earlier in the body.

    The rule runs for a carried change when every one of these holds: the change is a rewrite of one whole item (no
    spans, no splice, a size before above zero, not a `DryRun`), both hashes are set and differ, and every position
    of the forwarded body has an `Item`. Then it replaces the end rules above (restore, take-over, deletion):
    - **The change applies** when the forwarded item at its mapped position has its `AfterHash`. When the mapped
      position does not have it, the library looks in the whole section: a 64-bit hash found elsewhere is better
      proof than a position that goes through splices. This also fixes a change whose mapped position is wrong: a
      re-report read as later in the pipeline than a carried splice (accountant#206), or a change on an item that a
      pure insertion added, read as a change on the client's own item at that slot (accountant#207). Both stay open
      for a host that sends no hashes: the size rules there still depend on the position.
    - **A chain applies** when any change in the list (active, reported or ended, also one earlier in pipeline
      order: with equal hashes the order cannot be told, and it does not matter) has a `BeforeHash` equal to the
      `AfterHash` of this change. The chain goes on from the `AfterHash` of that change. The change still applies when any hash of
      the chain is in the forwarded body, so the first change stays when a later operator rewrote its output.
    - **Else it ends.** This covers the restore (the item has its `BeforeHash`, the client's own bytes) and a take-over
      by another operator, also when that operator leaves the same size (the size rule cannot see this: it keeps
      the change, and the sum check then counts the bytes twice).
    - **Exception: a splice may have read the output.** When an applied splice that removes items (a summary or a
      removal) covers the change's position, or the position is the slot of a pure insertion and a removing splice
      is applied, the output may be inside what the splice read. The forwarded body has no hash of it, so the hash
      proves nothing, and the size rules above decide, as before. A pure insertion alone consumes nothing, so a
      change next to it ends by its hash.

    **A change of the cache mark only: the TTL rule (step 1b).** A relabel (for example a mark moved to 1 hour)
    edits no bytes that the hash covers, so its `BeforeHash` equals its `AfterHash` (or both are unset). The hash is
    the same before and after, and "the `AfterHash` is in the forwarded body" is true when the host stopped the
    relabel too. So the hash rule does not run for it. The host names the TTL that the change sets in
    `Operation.SetsTTL` (a `Breakpoint.TTL` value, "5m" or "1h"). Then:
    - **It applies** while a forwarded breakpoint with that TTL sits at the item's mapped position.
    - **Else it ends.** This covers a mark that moved to a newer message (accountant#194, #199) and a mark that has
      another TTL. The item keeps its size when the mark moves, so the size rules keep the change. The TTL rule ends it.
    - **Exceptions, where the size rules decide:** an applied splice that removes items covers the item, so the mark
      proves nothing; or the item may be one that a pure insertion added (`onInsertedSlot`, accountant#196), because
      such an item has the client slot of the client item that it shifted, and the mapped position may be the
      wrong item.
    - **A downgrade does not change the mark.** When the provider bills a 1h ask as 5m, the library lowers every
      breakpoint for pricing (`downgraded`, `LowerTTL`). The TTL rule reads the breakpoints as the host gave them to
      `EndRequest`, so a live 1h relabel stays.
    - **The client sends the same TTL itself.** The change stays while that mark is at the item. The library cannot
      tell the client's mark from the relabel's, and a host does not report a relabel that is a no-op.
    - **Without `SetsTTL`** the size rules decide, as before. They are exact for a relabel only when the size
      changes: `Parse` keeps the mark bytes in the size and leaves them out of the hash.
    - A relabel next to a hash chain on the same item: the two rules do not meet. The relabel's hashes are equal, so it is
      no link of the chain, and each change ends by its own proof.

    **The splice fingerprint (accountant#200, Option B, step 2).** A summary, a pure insertion or a pure removal
    changes a run of items, so there is no one item to hash. The host may send the run instead. It sets these on the
    first report of a splice, with the bytes that the splice saw and made (the same bytes as for `BeforeHash`):
    - `Operation.InsertedHashes`: the `ItemHash` of each inserted item, in order. Its length must be `MessageSplice.Inserted`.
    - `Operation.RemovedHashes`: the `ItemHash` of each item the splice read and removed, in order, as it read it.
      Its length must be `MessageSplice.Removed`.
    - `Operation.RemovedSizes`: the size in bytes of each removed item, as the splice read it, with its cache marks.
      Its length must be `MessageSplice.Removed`, and its sum must be `SizeBefore.Bytes`.

    A list with another length, a zero hash, a negative size or a wrong sum is not set. A `DryRun` has none. The
    library does not guess: the rules above decide, as before. A host that sends none of them sees no difference,
    and a forwarded body without `PosHash.Item` (or a client body without it) keeps the old rules.
    **The lists are all or nothing.** A host must send the lists on every splice: `InsertedHashes` on a splice that
    inserts, and `RemovedHashes` on a splice that removes. The library cannot see what a splice without lists inserted. So
    when any splice of the thread (active or reported) has no well-formed lists, the list rules are off for the whole
    request, and every change keeps the old rules. A host that cannot hash the removed items sends no list at all.

    The lists are in the splice's own input and output, so they are exact when an earlier operator changed an item
    first. `PosHash.Item` leaves out the cache marks, so a relabel is not in the hashes. It is in the sizes. The
    rules run once on each request, before the end rules above, and decide only on proof:
    - **Splice that inserts (a summary, a pure insertion).** Its run is its `InsertedHashes`. A slot also holds the
      hashes that later changes gave the item (the chain of `BeforeHash` and `AfterHash`). A later splice that applies
      may have read some slots (its `RemovedHashes` hold a hash of the slot): those slots are not looked for.
      1. The rest of the run is in the forwarded messages, in order (an item that another splice inserted may sit
         between two slots), or a later applied splice read every slot: **it applies**. This proof beats the position
         rule, so no later splice ends it by `toFwd` (accountant#204).
      2. No slot of the rest is anywhere in the forwarded messages: **it ended**. This is the stop of a summary or an
         insertion (accountant#203).
      3. A part of the run is in the forwarded messages: no proof. The old rules decide.
    - **Splice that removes (a summary, a removal).** One item of its `RemovedHashes` in the forwarded messages ends
      it: a splice removes its whole run. A later change that took one of the removed items as its input (a later
      splice with the hash in its `RemovedHashes`, or an in-place change with the hash as its `BeforeHash`) ends it
      too, because it would have removed the item first. For a pure removal with none of its hashes in the forwarded
      messages, **it applies**. A removal that removes only items of an ended splice ends too: it has nothing to remove.
    - **Duplicate hashes: one rule.** A splice is *clean* when none of its `InsertedHashes` is a hash of a client message, of an item
      that another splice inserts too, or of a live output (its `AfterHash`, or a later link of its hash chain) of a non-bad,
      non-`DryRun`, non-mark-only (`AfterHash != BeforeHash`) in-place change on another item that is really in the forwarded body
      (accountant#248). A change reported this request is as live a claim on its `AfterHash` as a carried one; the claim also
      follows the change's hash chain, because a later change may have rewritten that output again before the forwarded body
      was built (accountant#248 round 1, findings A and B; see the PR #265 review). A stopped change's old output is usually
      not a live claim on that hash either, but the rule cannot tell whose item a forwarded hash names, so a false positive
      here only turns the splice's own lists off (the old rules then decide it); none of its `RemovedHashes` is in the
      client's messages more often than in its own removed run (the hash would name two items). A splice that is not clean, and every splice that reads its output, whose output it reads, or that removes
      a hash that it removes too, is not clean either. The library decides this once on each request. The lists of a splice that is not clean are off: the old rules
      decide it, and it is no reader, no consumer and no consumed splice for the list rules. A relabel whose hash chain meets
      such a hash is not placed by its hash.
    - **A splice that ended is not counted** when the reported changes are placed in client space, so a change that the
      host adds in the request where it stops a splice is placed as the host ran it.
    - **A relabel anchored in messages is placed by the hash of its item (accountant#233: every other section's
      relabel keeps the position rule below instead).** A change of the cache mark only (`BeforeHash` equals
      `AfterHash`, `SetsTTL` set), anchored at a message, is placed with no position. It needs a splice list in the
      request, and item hashes in the client body and in the forwarded body. The item is the one forwarded message
      with the hash before the change, or a hash that a later change gave it. The change applies while the forwarded
      mark at that item has the TTL it sets, and it ended otherwise. When no forwarded message has the hash, the
      change ended only if the item is certainly gone: no client message has the hash, and every applied splice that
      removes items has its `RemovedHashes` with none of the item's hashes. With 2 or more forwarded messages with
      the hash, there is no verdict. A hash that is also in the client's messages is no verdict either, except for
      the item of the change itself (the client message at its mapped position): a relabel on an inserted copy of a
      client message gets no verdict. This rule runs before the position rule of the TTL rule and its exceptions (a
      change in a removed range, a change at the slot of an insertion), and a verdict ends the check of that change.
      Without a list in the request, or without item hashes, the TTL rule of step 1b decides as before. A relabel
      anchored in tools or system never meets a splice (a splice only ever touches messages), so this hash rule has
      nothing to add there: it always defers, and the position rule of step 1b decides it, the same way it already
      decides a messages relabel when the host sends no splice list.
    - **Who read whom (replaces the size guess `sawOriginal`).** A splice read the client's own items when each hash in
      its `RemovedHashes` and each size in its `RemovedSizes` is the client's, and both lists are there. It read the output of another
      operator otherwise. The size guess compared only the total.
    - **A change inside a summarized range (accountant#205).** An applied summary or removal replaced the item of an
      in-place change, so the forwarded body has no item of the change and the hash and mark rules prove nothing there.
      The lists tell what the splice read. The change is stopped when the splice read the item without it, and then
      it ends. It is kept when the splice read it. Otherwise the old rules decide.
      - With hashes, by lineage. The splice read the change when the hash is its `AfterHash` or a later link of its
        chain. It did not when the hash is its `BeforeHash`, an earlier link, or a hash of another branch from the same
        item (a stopped change and the one that replaced it).
      - With sizes, for a change of the cache mark only (its hashes are equal). The splice read the item before the
        change when its size is the change's `SizeBefore`, and after the change when it is the `SizeAfter`. When the
        position is not clear, the size that the splice read, less the client's size, is the sum of the changes that it
        read: the ones reported in this request before it, and the carried ones that the hashes prove it read.
      - `SetsTTL` is not needed here. The size is exact and needs no breakpoint of the splice's input.
      - **Size continuity through a later hash change (accountant#219).** A change after the relabel can give the
        item a new hash, for example a shrink. Then the splice's `RemovedHashes` hold the new hash, not the
        relabel's. The rule still proves "read" through a chain: a change whose `BeforeHash` is the relabel's hash,
        and whose `SizeBefore` is the relabel's `SizeAfter`, ran on the same item right after it. When a splice read
        that change's own hash chain at its own `SizeAfter`, it read the relabel's size too. This chain proves only
        "read". It never proves "not read": a size that does not match the chain is no proof either way, and the
        change stays active.
    - **An in-place change that an applied splice that removes may have read** (the exception of the fingerprint rule
      above) is decided by the same lists: it was read only when a removed hash is a hash of its lineage.

    Every rule above needs item hashes in the client body and in the forwarded body.

    **Migration from version 2.** A snapshot of `RulesVersion` 2 can hold a pure removal that was stored one message past
    its range. After the upgrade the stored place may be outside the body, and that change ends once on the next
    request. Its saving stops for that thread. A pure removal reported after the upgrade is stored at the start of its
    range.

    A splice that has no list keeps every old rule. A pure removal is stored at the start of its range, so that a
    removal at the tail of the message list stays in the body (accountant#149). That fix does not need the lists.

    What the lists cannot show: an insertion that a later removal removes completely leaves no trace in the forwarded
    body (accountant#220). The host that stops both gives the same body as the host that applies both. The library
    keeps both. The sum check is not affected, because the two claims cancel. This is accepted: the active list
    stays too long, until the next change to either item breaks the tie. A host signal for "I stopped this change"
    would fix it, but that is outside the hash design.

    **Compatibility.** A change without the hashes, or a forwarded body without `Item`, runs the rules above, so a
    host that sends nothing sees no difference and no booked figure changes. `RulesVersion` was 3 for Option B (the rules changed for hosts that send hashes, and for pure removals); it is 4 now, for R58's cut break (accountant#250).
    A snapshot keeps both hashes and `PosHash.Item`.

- <a id="q13"></a>**Q13. How the state recovers.** A context operator reports a change once. If the Tracker loses a
    thread's state (a restart, an eviction, a thread created again), the change is not reported
    again, and it stays missing until it ends (§4.6). Options: the Tracker persists its state; the
    context operator reports the active changes again when it sees a new thread, or on request; or
    the host replays the session from the first request of the thread. Each has a cost. Persisting
    adds I/O to a library that does none today ([R26](spec.md#r26)). Asking the operator breaks the rule that it
    reports once. A replay needs the whole history, which the archive may not have. The second
    proposal of question 12 (the operator names its active `ChangeID`s on each request) detects the
    loss, and the operator can then report the full operations once more. Not decided.
    Partly handled: the Trackers drop the oldest threads on their own above 10,000 (§6.1, Memory), so a loss
    now also happens there. Partly decided: the host saves the state with `Trackers.Snapshot` and loads it
    with `Restore` (§6.1), so a restart keeps the active changes. The library does no I/O: the host
    chooses where the bytes go. `Trimmed` counts the threads the trim dropped. A trimmed thread is not
    recovered. How the state recovers after a crash with no snapshot is still not decided.

- <a id="q14"></a>**Q14. Two requests of one thread in flight.** A retry and parallel calls of one agent can overlap.
    Each opens its own request record, copies the thread's `ThreadState` in `EndRequest`, and each
    `Compute` replaces it when it ends. Decided: optimistic locking (D14, [R53](spec.md#r53), §6.1). Decided: a
    ping and a detached call open no record and change no `ThreadState` (`ComputeStandalone`,
    §6.1), and a subagent is its own thread. The order of the `Compute` calls can differ from the
    order at the provider. Open: whether the host must call `Compute` in the order of the responses.

- <a id="q15"></a>**Q15. Re-pricing with `Preview`.** `Preview` prices a request from the current `ThreadState`. To price
    an old request again it needs the state the thread had then (§4.6), which the Tracker does not
    keep. Open: whether `Preview` takes a stored `ThreadState`, or is only for the current request.

- <a id="q16"></a>**Q16. Opaque bytes of other providers, and the real signature price** (accountant#73, D15). The library
    counts only the Anthropic fields. Others need a measured bill first:
    - OpenAI Responses `encrypted_content` (and xAI): the docs do not say how a sent-back item is billed.
      GPT-5.6 keeps earlier reasoning by default.
    - Gemini `thoughtSignature`: Google says it adds input tokens, but gives no tokens per byte.
    - Bedrock Converse `reasoningContent` signature: not documented.
    - `reasoning_content` (DeepSeek, Kimi, GLM, Qwen, Mistral) is plain text, not opaque. A provider ignores it
      or bills it as input, depending on the model and a flag.

    For Anthropic the host now gives each thinking block its own count (D16, accountant#77). The measurement
    answered the old question: a sent-back block bills its `thinking_tokens` plus 0 to 4 tokens. Still open:
    - whether OpenAI `encrypted_content` and Gemini `thoughtSignature` bill the hidden reasoning the same way. If they
      do, their per-response counts (`reasoning_tokens`, `thoughtsTokenCount`) can feed the same lookup;
    - how a model that strips thinking treats the thinking text it is sent back. Sonnet 4.5 bills 0 for the whole
      block, but the library counts the `thinking` text as text bytes, so R is too low on such a model;
    - whether the split by signature length is good enough. The measured signature is about 680 bytes of overhead
      plus 2.3 bytes a token, so a split by length gives a short block too much. The same holds for the share a size
      gets of a range's count (rule 7) when the range holds blocks with different counts per byte.

### Provider profile (`EntryFacts.Provider`, accountant#33)

Four provider facts are inputs and no longer fixed in the code. A zero `Provider` keeps the Anthropic behaviour.

| Field | Used by | Describes |
|---|---|---|
| `ReadGranularity` | the extent search, the read-beats-the-clock rule, the row 4 test | OpenAI before GPT-5.6 reports the cached count rounded down to a multiple of 128 (set 128, or leave 0). A provider that reports the exact count sets 1. |
| `TTLs` | check 10 (`breakpoints`) | A Bedrock model may accept only `"5m"`. A TTL outside the list fails the check. The list can only narrow `"5m"` and `"1h"`: the clock and the tiers price no other lifetime, so any other string fails the check even when listed. An empty non-nil list allows only the empty TTL. |
| `StorageBilled` | `Result.StorageTokens` | Gemini explicit caching bills the stored tokens by the hour. The result carries the tokens the request wrote (`CacheWrite`). The host multiplies by the hours and its rate. The library knows neither: the host decides when it deletes the cache. |
| `ReadSetsTTL` | the clock (§5.2, "A read sets the TTL"), with `EntryFacts.PingTTL` | AWS Bedrock: a read sets the TTL of the part it reads, to the TTL of the reading request. A 1h ping on a 5m entry keeps it for 1 hour. The default (false) keeps the write-time TTL. |

How a host describes each provider:

- **Anthropic:** the zero value.
- **OpenAI, before GPT-5.6:** `Provider{ReadGranularity: 128}`. From GPT-5.6: `Provider{ReadGranularity: 1}`.
- **Gemini explicit cache:** `Provider{ReadGranularity: 1, StorageBilled: true}`.
- **Bedrock, a model with a 5m TTL only:** `Provider{TTLs: []string{"5m"}}`.
- **Bedrock, a model with a 1h TTL:** `Provider{ReadSetsTTL: true}`, and `PingTTL` on each ping.

`ComputeStandalone` takes no `EntryFacts`, so it sets no `StorageTokens`. A host that bills storage for a ping's write reads the figure from the ping's own usage.
