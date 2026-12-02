# The metrics module

`accountant/metrics` turns a `Result` into OpenTelemetry counters. It is a nested Go module, with its own
`go.mod`, so the root module keeps importing only the standard library (R3). The module imports the
OpenTelemetry API only. The SDK, the exporter and the collector settings belong to the host.

The names and labels follow the metrics spec of the host project (context-guru issue #886, section 5.2).
That spec is not in this repository. This page is the contract of the code. Code comments cite the spec
by id (R34, R45, R47, §5.2, §5.7). [The spec ids](#the-spec-ids) below state each one.

## How a host uses it

1. Build the sink once: `metrics.New(meter, pricer, opts...)`.
2. After `Compute`, call `sink.Observe(metrics.Observation{Meta, Usage, Result})`. The sink applies the size
   gate with the library's own measure (rule 9). `Observation.TokensBefore` was removed in this release
   (rossoctl/context-guru#1523): a host that sets it gets a compile error. Set `Observation.Endpoint` for a
   host whose `SizedPricer` rates are keyed by endpoint; the sink passes it to the pricer as
   `RequestContext.Endpoint`. `""` (the default) means the model alone decides the rate. The
   endpoint reaches the pricer only on the sized path (`PriceAt`): when the size is unknown the
   sink falls back to the base `Pricer.Price(model, at, tier)`, which has no endpoint parameter, so
   `Observation.Endpoint` is dropped for that one call.
3. Use `metrics.Multi` to give the same observation to several observers.
4. For a cache miss, call `sink.ObserveMiss(cause, mode, in)`. For a TTL downgrade, call
   `sink.CountTTLDowngrade(model)`. Both are additive: a host that never calls them books nothing. See
   [The cache metrics](#the-cache-metrics).

The hook lives in this module, not in the root. `Observer` is a one-method interface,
`Observe(Observation)`, and `Sink` is the OpenTelemetry one. A host with another consumer, such as a
ledger, declares the same interface itself and needs no import of this module. An `Observer` must return
fast, make no network call, and not keep the slices of the `Result`. `Multi` skips nil observers,
recovers a panic in one, and returns nil when none is left.

`Observe` only adds to in-memory counters. It makes no network call. It takes a lock only to add one of the first
64 component names. After that, no call takes a lock. The accountant never calls the sink: the host does, after the request is answered.

## The `Pricer`

The module has no rate table. The host gives it one method:

`Price(model string, at time.Time, tier Tier) (usdPerToken float64, estimated bool)`

- If the rate is a fallback or a guess, the `Pricer` returns `estimated` true.
- An unknown model must return `estimated` true.
- The `Pricer` must not block. `Observe` calls it on the request path.

Tiers are `input`, `cache_read`, `cache_write_5m`, `cache_write_1h` and `output`.

### The `SizedPricer` (optional)

Some providers bill a large request at a higher rate for **all** its tokens. Examples: GPT-5.4 and later above
272,000 input tokens, and Claude Haiku 5.5 above 100,000. A flat rate prices such a saving wrong, because the
request with the operation and the request without it can fall on opposite sides of the line.

A host adds one method to its `Pricer`:

`PriceAt(model string, at time.Time, tier Tier, req accountant.RequestContext) (usdPerToken float64, estimated bool)`

`Pricer` does not change. The sink checks once, in `New`, if the host's pricer also has `PriceAt`.

`req` is an `accountant.RequestContext`: `req.PromptTokens` is the prompt size, and `req.Endpoint` is the
endpoint from `Observation.Endpoint`, for a host whose rates are keyed by endpoint (`""` means the model
alone decides the rate). A zero-value `RequestContext{PromptTokens: N}` behaves as the bare `promptTokens: N`
of earlier releases.

- The prompt size is fresh input plus cache read plus cache write, as the provider counts it.
- **Saved** tokens use the size the request would have had without the operations.
- **Caused** (added) tokens use the billed size.
- The billed size is `Observation.Usage.Input + CacheRead + CacheWrite`. `CacheWrite` already holds the 1h part.
- The size without the operations is the billed size, plus the saved tokens of all counted operations, minus
  their caused tokens. A dry-run operation is not counted. A cache effect and the interaction move tokens
  between tiers and net zero tokens, so they do not change the size.
- **The re-rate.** The saving of a request is the bill of the request without the operations minus the bill of
  the request as sent, each priced at its own prompt size. Pricing the moved tokens is not enough: when the two
  sizes are on different sides of a line, the tokens that **stay** in both requests change rate too. Example,
  with a line at 272,000 and a 2x rate above it: a trim takes 290,000 tokens to 250,000. The moved side books
  40,000 x 2x. The 250,000 tokens that stay drop from 2x to 1x. The saving is 290,000 x 2x minus 250,000 x 1x. (These figures assume the request has no cache effect. A
  counted cache effect moves tokens between tiers: see `stay` below.)
  - Per tier, the re-rate is `stay x (rate at base size - rate at billed size)`. `stay` is the billed tokens of
    that tier (from `Observation.Usage`) minus the tokens the counted operations caused in it, minus the `Caused`
    tokens of every cache effect that is not `InBaseline`. An effect moves tokens between tiers, and its own
    booking already prices that whole difference, so those tokens do not stay. An `InBaseline` effect is in the
    client body too, so its tokens stay.
  - It books **to the operations that moved the size**, so the per-component counters add up to the request
    total. Each operation has a net: saved minus caused tokens.
    - If the operations made the prompt smaller, each operation with a net above 0 takes a share in proportion
      to its net saved tokens.
    - If they made the prompt larger, each operation with a net below 0 takes a share in proportion to its net
      added tokens.
  - A positive amount books to `saved.usd` and a negative one to `added.usd`, with the operation's `kind`, the
    tier and the `component`. A negative amount happens when the sent request is above the line and the request
    without the operations is not: an operation added tokens and took the prompt over the line. That operation
    pays it. An operation that saved tokens in the same request keeps its saving.
  - If no operation moved the size, nobody owns the re-rate. It books to `interaction.usd` as one point for all
    tiers, with the sign of the total as `direction` (saved or added), as the interaction booking does. This is
    a guard: the sum of the nets is the size difference, so a re-rate always has an owner today.
  - Why proportional: the operations cross the line together, so one operation alone does not own the change.
    Net tokens is a fair, stable weight, and it needs no extra data.
  - **Output tokens.** The host gives them in `Observation.Output`. The output is the same with and without
    the operations, so all of it stays. Its re-rate is `output x (rate at base size - rate at billed size)` in
    the `output` tier, split like the other tiers. Example: GPT bills output at 1.5x above the line, so 2,000
    output tokens on the 290,000 to 250,000 trim add `2,000 x (1.5x - 1x)` to the saving. Output never counts
    toward the prompt size. A host that leaves `Output` at 0 gets no output re-rate.
  - No tokens move, so no token counter changes.
  - Only a host with `PriceAt` gets the re-rate. With a threshold pricer, a request that crosses no line has a re-rate of 0. A `PriceAt` that varies
    with the size in other ways gives a re-rate on every request.
- A cache effect and the interaction follow the same two sides. A cache effect priced as `saved` uses the size
  without the operations. One priced as `added` uses the billed size. The interaction is priced whole at the size
  without the operations: `Interaction` is what the client body bills, and `InteractionCaused` is the read that
  the operations already book as saved at that size. Both sides of the correction use one size.
- A `spend` call is priced at the prompt size of its own `Call.Usage`.
- The sink never passes 0 or a negative size. If `Usage` is empty, or the size without the operations is not
  above 0, the sink calls `Price` for that side.
- A pricer without `PriceAt` gets the same figures as before. (The sink now skips a tier with 0 tokens, so it can make fewer `Price` calls.)
- An operation the engine does not price (`media_tokens`, `unknown_kind`) has zero `Saved` and `Caused`. The
  derived size does not include its tokens. Near a line, the size can then fall on the lower tier. Such a
  request is now withheld (rule 9), so the sink books none of its savings.
- The size without the operations carries the engine's byte-to-token rounding, about one token for each span.
- **`estimated`.** The sink adds no new `estimated` mark for the derived size. The size is arithmetic
  on billed usage and on the tokens of the operations. It is exact only as far as those tokens are. When an operation's tokens are an estimate, the operation
  is `Estimated` and the request is already marked. The `estimated` that `PriceAt` returns is used as for `Price`.

## The compaction point of the baseline

A baseline stops at a compaction point (spec R58): the host's `RequestMeta.Window` or `CompactionPoint`, else the default window of a
listed model (design §6.9). The sink
does nothing new. It maps the figure as before, and the figure holds less saving once the baseline has compacted: a span that
a rewrite removed from the old messages books 0 in `saved.tokens`, `saved.usd` and `interaction.usd`. The size without the
operations (the `SizedPricer` side) is the billed size plus the saved tokens that were booked, so it is the size of the
compacted baseline. A host that sets neither, with a model that is not listed, gets the same figures as before.

## Counters

OTel names use dots. The collector converts them to Prometheus names (`llm_savings_saved_tokens_total`).

| Counter | Labels | Meaning |
|---|---|---|
| `llm.savings.saved.tokens` | `kind`, `tier`, `component` | Tokens the provider did not bill. |
| `llm.savings.added.tokens` | `kind`, `tier`, `component` | Tokens the provider billed because of an operation. A `spend` books its call usage here. |
| `llm.savings.saved.usd` | `kind`, `tier`, `component` | The saved tokens, priced. |
| `llm.savings.added.usd` | `kind`, `tier`, `component` | The added tokens, priced. |
| `llm.savings.cache_effect.usd` | `effect`, `cause`, `direction` | Cache effects, in money. Not in saved or added. **Add it** for the net saving (see below). |
| `llm.savings.interaction.usd` | `direction` | The net value of `Result.Interaction` minus `Result.InteractionCaused` (design §6.2), and the re-rate when no operation owns it. Not in saved or added. **Add it** for the net saving (see below). |
| `llm.savings.requests` | `result` | `priced`, `unpriced`, `withheld` or `skipped`. `unpriced` wins over `withheld`. |
| `llm.savings.withheld` | `reason` | Requests that failed a gate of `accountant.Withhold` (rule 9). The reason is the gate. |
| `llm.savings.unpriced` | `reason` | Operations the library did not price: `Result.Unpriced`, as the library lists it. It does not move with the billing mode. The extra entries of `Figure.Unpriced` (an effect of an unknown kind, a call on an op that is not a spend) are not counted here: they are host-side findings, and only a money request has them. |
| `llm.savings.check_failures` | `check` | Failed library checks. |
| `llm.savings.estimated` | none | Requests with an estimated figure. |

The `cache.*` family is a separate set, booked by the two hooks below, not by `Observe`:

| Counter | Labels | Meaning |
|---|---|---|
| `llm.cache.misses` | `cause`, `model` | Requests that read nothing from the cache. One per `ObserveMiss`. |
| `llm.cache.miss_cost_usd` | `cause`, `model` | The write-vs-read premium of a miss (`accountant.MissCost`). Only an `api`-billed, non-estimated miss books it. |
| `llm.cache.ttl_downgrades` | `model` | Requests that asked for the 1h tier and were billed at 5m. One per `CountTTLDowngrade`. |

## The cache metrics

A host books two cache facts the savings set does not hold: a cache miss and a TTL downgrade. The
instruments are created with the savings set in `New`, so a host builds one `Sink` for all of them. A
host that never calls the two hooks leaves the `cache.*` counters at zero, and they emit no series.

### A cache miss — `ObserveMiss(cause, mode, in)`

A miss is a request that read nothing from the cache.

- `cause` is an **opaque string** the host supplies for the `cause` label. The library names no cause
  and reads no host state. **Why the detection stays host-specific:** the cause is read from the host's
  own request state (its thread record, its phase, its own operation names), and two hosts source it
  differently. context-guru has its own cause set (`prefix_change`, `compaction_after_rewrite`,
  `bypass_flip`) that Cortex cannot see, so the cause set is duplicated across hosts, not the detection.
  Keep the set small: `cause` is a label, and §5.7 budgets the series of one machine.
- `mode` is `Meta.Billing.Mode`. Money follows it (design §7.1), the same gate `Observe` applies: the
  count always books; a non-`api` mode books no `miss_cost_usd`.
- `in` is an `accountant.MissInput`. The library prices the premium with `accountant.MissCost(in,
  pricer)`: the rewritten prefix at the write rate minus the read rate, never negative, with the host's
  own `Pricer`. So a host never prices a miss itself (R47). The host fills `in`: `Prefix` is the
  rewritten prefix, `OneHour` or the `HeadTokens`/`HeadAlive` split gives its tier, and `PromptTokens`
  and `Endpoint` pick the rate. Those facts depend on the host's cache state (whether a 1h head still
  lives), which is why the host builds `in` and the library only prices it.
- The `cache.*` family has no estimated-cost counter, unlike `llm.savings.estimated`. So when
  `MissCost` marks its premium `estimated` (a fallback rate, no exact price for the model),
  `ObserveMiss` books no money at all for that miss, rather than add an unmarked guessed dollar to
  `llm.cache.miss_cost_usd`. The miss itself still counts in `llm.cache.misses` either way.

### A TTL downgrade — `CountTTLDowngrade(model)`

A downgrade is a request that asked for the 1h cache tier and was billed at 5m. The hook adds 1 to
`llm.cache.ttl_downgrades`, labeled by `model`.

**Why the detection stays host-specific:** whether a request was downgraded depends on the host's own
cache state — its `record.TierStore` and billed-lifetime rule (`accountant/host/doc.go`), which that
doc already keeps host-side. The library only counts the fact the host reports. (context-guru has no
such metric today; the hook is net-new observability for it.)

## The net saving

The bill difference of a request is the applied operations plus the cache effects plus the interaction
(design §6.2, and check 6 in §6.5). Each part has its own counter, and no counter contains another. So the net
saving, in money, is:

```
  llm.savings.saved.usd
− llm.savings.added.usd
+ llm.savings.cache_effect.usd{direction="saved"}
− llm.savings.cache_effect.usd{direction="added"}
+ llm.savings.interaction.usd{direction="saved"}
− llm.savings.interaction.usd{direction="added"}
```

- A cache effect moves tokens between tiers. It nets zero tokens, so it has no token counter. It does not
  net zero money: a `rescue` moves tokens from the write rate to the read rate.
- `added.usd` contains every `spend`, and a keep-alive ping is a `spend` (design §4.2, rule 5). If you leave out the
  `rescue` effects, the ping is a cost with no saving.
- The `added` side of a `cache_effect` is real cost: a `break`, or the premium of a `markPremium` or a
  `ttlPremium`. Do not floor it at zero.

## One source of dollars

The sink does not price. Every dollar counter comes from `accountant.Figure` (design §6.6): the sink maps the
figure's lines to counters and labels, and keeps the `kind`, `tier`, `component`, `effect`, `cause` and
`direction` labels as they are. A host that shows the same request in a dashboard calls `Figure` too, so the
dashboard and the `llm_savings_*` counters cannot drift. **A host must not price a saving itself.**

The sink maps like this:

| Counter | From the figure |
|---|---|
| `saved.usd`, `added.usd` | `Lines`: the moved tokens of each operation, the call usage of each `spend`, and the re-rate shares. |
| `cache_effect.usd` | `Effects` with `Counted` set: `SavedUSD` as `saved`, `CausedUSD` as `added`. |
| `interaction.usd` | `UnownedReRateUSD` and `InteractionUSD`. |

`Tier` and `SizedPricer` are aliases of `accountant.Tier` and `accountant.SizedPricer`. A host that does not
implement `PriceAt` gets `Unsized`: the sink calls `Price` for every side and books no re-rate.

An effect of an unknown kind, and a break of a change that no counted operation made, are not counted, so the
sink does not book them in `cache_effect.usd`. (Before, the sink booked them. They are not part of the bill
difference.)

## Rules

1. **Dry runs.** An operation with `DryRun` set adds nothing.
2. **Model.** Saved and caused tokens are priced with the request's model (and, with a `SizedPricer`, at the size of their side). A `spend` call is priced with its
   own `Call.Model`, because it can differ from the agent's model. If `Call.Model` is empty, the request's
   model is used.
3. **Refused calls.** If the library listed a spend in `Result.Unpriced`, the sink books none of its call usage.
4. **Billing mode** (design §7.1). Token counters always move.
   - `api`: money counters move.
   - `unknown`: no money counter moves, and the request counts as estimated. The dollar may be a
     subscription user's, and design §7.1 keeps it out of every money total.
   - `subscription`: no money counter moves, and the request counts as estimated. An API-equivalent dollar
     never enters a money total.
   - Unset mode: treated as `unknown`.
5. **Cache effects.** An effect that is not counted (`InBaseline`, an unknown kind, or a break of a change no counted operation made) is skipped. An effect with `Estimated` set, or priced from a
   fallback rate, marks the request estimated. The camel case kinds map to snake case values. `markPremium`
   becomes `mark_premium`, and `markPayback` becomes `mark_payback`.
6. **Interaction.** The operations already book `InteractionCaused` (the read). The sink books the difference,
   `Interaction` minus `InteractionCaused`, as `direction=saved` when it is positive and `added` when it is negative.
   The interaction holds only what no single operator owns (design §6.2). On a rescued request, a span that a change
   removed on an earlier request, and that the ping never read, is the change's own: it books to `saved.usd` of that
   operation at the baseline tier (the write price), and not to the interaction. Only a span that the ping did read, and that
   this request's change removed, is split as before. The net saving does not change: the split moves.
7. **Component label.** The name is the operator without its prefix (`context-guru.mask` gives `mask`). With
   `WithComponents`, any other name becomes `other`. Without it, the first 64 names are kept and the rest become
   `other`.
8. **Cause label.** `model_changed` when the library names it. `ended_change` for a break with no `ChangeID`.
   Otherwise `none`.
9. **Withheld requests** (design §6.7). If `accountant.Withhold` gives a reason, the sink books no saved or
   caused tokens of an operation, no cache effect and no interaction. It books the call of each `spend`, in
   tokens and in money, because that is real cost. `unpriced`, `check_failures` and `estimated` move as for
   any request. The sink calls `Withhold(res)`: the library measures the client messages and counts message
   tokens only, so a removed tool declaration does not withhold the request. One unpriced operation (for example
   `size_range` or `media_tokens`) withholds the whole request: the sink books none of its other
   operations either. Before this rule, it booked them.

## The spec ids

Comments in `metrics/metrics.go` cite these ids. They come from the metrics spec (context-guru
`docs/metrics/spec.md`). Each entry states what that spec says and where this module applies it.

- **R34, tiers.** Tokens by tier use the values `input` (uncached input), `cache_read`, `cache_write_5m`,
  `cache_write_1h` and `output`. The two write tiers stay apart because they have different prices. `Tier` in
  this module is an alias of `accountant.Tier`.
- **R45, a component's own call.** The cost of an LLM call that a component makes itself, such as compaction,
  is booked as `added` (cost and tokens) under that component's `component` label. There is no separate
  counter, so the net is always `saved - added`. In this module, a `spend` change carries such a call. Its usage
  books to `added` (Counters table), and rule 2 prices it with its own `Call.Model`.
- **R47, each host keeps its rates.** Each host keeps its own rate table. The module takes a `Pricer` from the
  host and shares no rates. A `usd` figure belongs to one host. A rate from a fallback is marked `estimated`.
- **§5.2, the savings metrics.** The savings metrics come from the `accountant` result. The counters, their
  labels (`kind`, `tier`, `component`) and their meaning are in the "Counters" table. The `Sink` is the
  OpenTelemetry `Observer` that records them.
- **§5.7, the cardinality budget.** The spec budgets the series of one machine (target: under 2,000). The
  `component` label is the part that can grow, and the spec assumes about 30 values. That is why the module
  bounds it: with `WithComponents`, any other name becomes `other`. Without it, the first 64 names are kept
  (rule 7).

## Not in this module

The SDK, the OTLP exporter, the collector URL and the access token. Each host owns them, because they are
settings of the host and not of a pricing library.
