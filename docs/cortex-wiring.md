# Context operations: wiring in Cortex and the context-guru proxy

**Status:** implemented in the context-guru proxy: migration steps 1 to 5, with gaps in step 4, and part of
steps 6 and 10 (W9). Proposed for Cortex (steps 7 to 11). The proxy pins `accountant` v0.1.2. Status checked on 2026-11-17 against context-guru `b87af32`.
**Reference implementation:** the context-guru proxy. [W6](#w6-calling-accountanthost-the-calls-and-what-a-host-still-decides)
names the `accountant/host` call for each choice the method documents leave to the host, and what a host
still decides for itself. A Cortex host must make the same calls, or record why it does not.
**Companion:** [`spec.md`](spec.md) (what the system must do) and [`design.md`](design.md) (how) in this repository define the
method (the context operation model, the counterfactual, the tiers). This document says how Cortex and the
context-guru proxy connect to it. A plain `§N` reference points at the method documents. They share one numbering, and [the map](spec.md#numbering-map) says which of the two holds §N. Sections that start with `W` are this document's own.

**Problem statement:** [rossoctl/cortex#1417](https://github.com/rossoctl/cortex/issues/1417).
**Roll-up:** [rossoctl/rossoctl#2649](https://github.com/rossoctl/rossoctl/issues/2649), "Cortex Local:
Context Guru integration with Cortex". It asks that the accounting of context-guru match the pattern of
tool-prune, [rossoctl/cortex#952](https://github.com/rossoctl/cortex/issues/952) (closed). W7.4 compares
the two.

**Open.** The open questions that touch this document are in [design §11](design.md#11-open-questions):
question 8 (the Cortex names
`pctx.ReportOps` and the ledger writer), and questions 11, 13 and 14 (what the Tracker's state holds,
how it recovers, concurrent requests). The call sequence is in [design §6.1](design.md#61-call).

## W0. Overview: from a request to the savings

![A request passes through the plugins, which report context operations; Cortex accumulates them, sends them to accountant.Compute, and computes the savings from the tokens per tier](request-flow.svg)

The request (black line) goes from the agent through the plugins to the upstream LLM. Each plugin
reports the context operations it made (circles). Cortex adds them to the request record, in pipeline
order. The record holds the client and forwarded bodies; the thread's Tracker holds its previous
fingerprint and its active context operations. `Compute` compares the two, applies the active
operations again, and returns tokens per tier. Cortex prices them with its own rates (W7.1). The sections below
give the details of each step.

### W0.1 The questions in cortex#1417

[cortex#1417](https://github.com/rossoctl/cortex/issues/1417) lists the open questions from the
Cortex side. This document answers them as follows.

| # | Question in the issue | Answer in this spec |
|---|---|---|
| 1 | One set of numbers: spend and savings priced from different rate tables | Inside one host, spend and savings use one resolver (D3, D4, W4.6). The tier logic is in one library. The rates stay host-local by design (§1). |
| 2 | A figure deployers can trust: how it was computed, and who stands behind it | Each recorded figure names its context operator, its component, `Estimated` and `DryRun` (W7.1), and the `accountant` version that computed it (R46). The rules are reviewed in this repository through the case list, and each host reviews its own differences (testing §10.2, §10.4). |
| 3a | Cache effects: a saving priced at the tier the rewritten request landed in | Saved tokens are priced at the tier they would have had without the change: B\* and the breakpoints (§5.1, R36, R37). A break that a change caused is a separate cache effect, a cost linked to that change (R23). |
| 3b | The plugin's own LLM calls through `core/llmclient`, not in the ledger; the `ibac` judge too | `spend` context operations with the call's billed usage (D4, W4.6). This applies to every plugin that calls a model, not only context-guru (R47). |
| 3c | Keep-alive: the cost and the benefit land on different requests | a `spend` per ping, a `rescue` cache effect, one `ChangeID` (design §4.4, W4.6). |
| 4 | Content re-sent every turn: overcount for compaction, correct for tool-prune | `ChangeID` (R22, D1); the tier comes from the position, so tool-prune is priced on every turn and a compaction is not counted again at the full rate (design §4.6). |
| 5 | Two ways of counting tokens | None: a context operator reports bytes only, the library converts them with the request's ratio and marks the result `Estimated` (R8, design §4.2 rule 7); the accuracy of the ratio is open (design §11, question 3). |
| 6 | Credit across several plugins | Each context operator is measured against its own input (R29), and R25 for the same content. |
| 7 | Observe mode | `DryRun` (R12), never counted in totals. |
| — | Where the baseline lives, and how changes to it are reviewed | In the `accountant` library, in its own repository (D2). A change to it changes the case list, and every intended difference a host has is recorded with that host's tests (testing §10.2, §10.4). |

### W0.2 Start here: a new host in four calls

A new host does not need to read all of W1-W9 before it prices its first request. The shortest path:

1. **Copy the runnable skeleton.** `host/examplehost` is a worked ~140-line `main.go`. Run it with
   `cd host && go run ./examplehost`. It prices two turns of one thread over made-up bodies and usage,
   and prints the saving the accountant books. It is not a real proxy (no network, no real provider
   body, no host rewriting), but it shows the SHAPE of every call below. See
   `host/examplehost/README.md`.

2. **Make the four calls for each request,** through one shared `host/record.Recorder` (made once with
   `record.NewRecorder` and kept for the whole run):
   - `rec.Begin(meta, client)` -- open the record with the client body, before any host rewrite
     (W6.1, W6.2).
   - *the host's own rewrite* -- the host changes the body and reports each change as an
     `accountant.Operation`; for the request envelope it calls `wire.EnvelopeOps` (W6.4), and it builds
     the `Body` with `wire.Parse` (W6.3).
   - `rec.End(req, thread, forwarded, ops, facts)` -- record the operations, the thread and the
     forwarded body; `facts` comes from `providerfacts.For` (W6.6).
   - `rec.Price(req, in)` -- gate on the structural reasons (W6.1), compute, and return the figure;
     `in.Usage` comes from `usage.Parse` (W6.6).

3. **Gate the figure before you trust it.** `rec.Price` returns a `record.PriceOut`; when `out.Priced` is
   set, a host books `out.Result` only once `accountant.Withhold(out.Result)` returns empty (W6.5). The
   example skips this to keep to one path; a real host must add it.

4. **Read W6 for the deep detail.** Each call above has a W6 subsection that names the exact function,
   what it returns, what the host still decides, and the bugs the shared code already fixes. W6.6 adds
   keep-alive pings and the bounded stores; W6.7 adds metrics; W6.8 adds saving and restoring state
   across a restart.

The rest of this document (W4 to W9) is the full model and the two reference hosts' own wiring. Read it
when the four calls above are not enough.

### W4.6 How context operations reach the host

There are three kinds of context operator, and each reaches the host through a path that already exists.
The design adds no new reporting interface for the engine or the keeper. The last row is not a fourth
kind of operator: it is a model call of an engine or a plugin that finishes late. In Cortex it needs one
new host capability, `pipeline.LateOpsAccountant`, and no new interface for the plugin.

| Context operator | When it runs | How its context operations reach the host |
|---|---|---|
| **The context-guru engine** (every component, including the ones whose bytes `apply` writes, §4.2 rule 8) | inside a request | **`apply.Result.Ops`**: the engine returns its context operations with the rewritten body, in both hosts. In Cortex the context-guru plugin passes them to `pctx.ReportOps(result.Ops...)`. In the proxy there is no other context operator, so the proxy reads `result.Ops` directly. |
| **Another Cortex plugin** (tool-prune, cpex) | inside a request | `pctx.ReportOps(ops...)`, during its own pass. Cortex only. |
| **The keeper** | between requests | the host's `components.Emitter`, through its optional capability `KeepAliveEmitter.KeepAlivePing(KeepAliveReport)`. |
| A **detached** model call (engine or plugin) | after the response (in Cortex: after the op list is sealed) | In Cortex (proposed in cortex#2140): the same `pipeline.OpReporter.Report` as an in-request call. The pipeline sends a report that comes after the seal to the accountant host (`pipeline.LateOpsAccountant`, W4.8 B). In the proxy: `OpsEmitter.Ops(RequestOps)`, an optional `Emitter` capability (not built). |

**Why not a new `Sink`.** A `Sink` interface for pings would duplicate what exists. The keeper already
has a host-agnostic report path: `components.KeepAliveEmitter`, added so the keeper could be
exported from the proxy without a direct call into `dash` (issue #382, PR #591). The proxy wires
it to its `dashEmitter`; Cortex wires it to `pingEmitter` (`core/plugins/contextguru/spend.go`). A
second interface would make the keeper report each ping twice, or retire `KeepAliveReport` and lose
the fields the dashboard groups by (`Strategy`, `Preset`, `StopReason`, `MaxTokens`,
`FreshInput`). So the keeper keeps reporting `KeepAliveReport`, and **each host converts it** to a
`RequestOps` with one `spend` context operation:

| `KeepAliveReport` | `spend` context operation |
|---|---|
| `Session`, `Thread` | `RequestOps.Session`, `RequestOps.Thread` (`""`, the primary thread in `internal/thread`, becomes `"main"`) |
| `Window` (new, additive: the start of the idle gap the ping served) | `ChangeID = accountant.PingWindowID(Thread, Window)`: `"ka:" + thread + ":" + Window` in RFC 3339 UTC, with `""` as `"main"` |
| `Model` | `Call.Model` |
| `Route` (the upstream the ping was sent to) | `Call.Host` |
| `Provider` | not on the context operation; the host uses it to choose the lifetime kind (design §5.2) |
| `CacheRead`, `CacheWrite`, `CacheWrite1h`, `FreshInput`, `Output` | `Call.Usage` (its prompt fields and `Output`) |
| `TS` | `RequestOps.At` |
| `Strategy`, `Preset`, `StopReason`, `MaxTokens`, `Agent` | not on the context operation; the dashboard keeps reading them from `KeepAliveReport` (spec §9.1) |
| `CostUSD` | not used: the host prices `Call.Usage` with its own rates, like every other call |

The conversion is `accountant.PingOps`, a pure function. The library cannot import a host type, so the
host first copies its `KeepAliveReport` into an `accountant.Ping` (the table above says which field goes
where). `PingOps(ping, billing)` returns a `RequestOps` with one `spend` context operation, so both hosts
build the same context operation. The host supplies `Billing`, because only it knows which credential
the ping used. The host prices the result with `ComputeStandalone` (design §6.1). `Ping.ThreadID` `""` is
the primary thread, and `PingOps` maps it to `"main"`.

**The ping facts for the next request.** The same conversion returns the facts the next real
request of the thread needs, as `accountant.PingFacts`: the ping's start time (`LastPing`), its
`ChangeID` (`PingWindow`) and its usage (`PingUsage`). The host keeps the last of them beside the thread's
Tracker, and copies them into that request's `EntryFacts` with `PingFacts.Apply` at its `EndRequest`.
Then it clears them. The library derives the extent the ping read (`PingRead`) from the usage, because
the keeper replays the previous request's body (design §5.2). A host that knows the extent sets
`PingRead` itself. A ping does not move
the thread's `ThreadState`.

**The shared prefix (R54).** At the same `EndRequest` the host also sets `EntryFacts.SharedWarm`, but only
when this request itself carries ping facts (`PingWindow` non-empty): a sibling credit only ever matters to
a ping rescue, so a request with none looks at no other thread at all. When it does look, it finds the
longest prefix of this request's forwarded body that another thread of the same session read or wrote
inside the TTL before this request. It uses only each thread's last request time and
cache extent, and compares body hashes. It stores no content. Without a sibling, it leaves `SharedWarm` nil.
`SharedWarm` is a position in the forwarded body of this request, and only a ping rescue reads it. Like the
ping facts, it is for one request: the host sets it again at each `EndRequest` and does not carry it over.
A position that is not in the forwarded body is a host bug: the library adds a `shared_warm` check failure
(`Result.Checks`) and credits no rescue.
The host chooses the siblings (the other threads, inside the TTL, not later than this request) and keeps their last
forwarded body and breakpoints. `SharedWarmFrom(fwd, siblings)` then returns the position: the last breakpoint that a
sibling sent inside the prefix it shares with this request. A shared prefix with no such breakpoint was not kept warm. A sibling that sent no breakpoint at all (automatic prefix caching) kept the whole shared prefix warm: with no breakpoint every position is one (design §5.1). The
function reads `Body` only, so a host does not read `Body.Start` or `Body.Pos`.

**The billed lifetime.** `EntryFacts.TTL` is written at `EndRequest`, before the response, so it holds the lifetime the
request asked for. A gateway can bill a 1h ask as 5m. When the host learns this from the usage, it calls
`Request.LowerTTL(5 * time.Minute)` before `Compute`. The library lowers the TTL of the facts and of every 1h
breakpoint, in the forwarded body and in the client body, so the entry is a 5m entry (accountant#56). `LowerTTL` only lowers, and it does
nothing before `EndRequest`. A host cannot change the record in any other way, because `Request` has no exported fields.
A host that does not call it gets a figure that is wrong in both directions, not only high (design §4.4, cortex#2136).

**Status (2026-11-26).** cortex#2140 proposes how Cortex books a detached call (W4.8 B). It is not
merged. The plugin needs no new interface, because the pipeline knows when a report is late. The proxy has no pipeline, so it needs the
`OpsEmitter` below. `OpsEmitter` does not exist in context-guru (checked at `b87af32`), so the proxy
reports no detached call yet. The interface below is the proposal for the proxy.

```go
// OpsEmitter is an optional Emitter capability, the same pattern as KeepAliveEmitter: the engine
// type-asserts for it and does nothing if it is absent. It carries a RequestOps that has no
// request to travel with: today, only a detached model call.
type OpsEmitter interface {
    Ops(RequestOps)
}
```

The contract of both capabilities: safe for concurrent use; no
blocking I/O; never makes the session active (a ping is not agent activity); may drop a report for
a session that no longer exists.

**The two Cortex report calls.** `pctx.ReportOps(ops...)` reports on the request goroutine, during
the plugin's own pass. `pctx.OpReporter()` returns a handle that keeps the plugin's name and its
dry-run state. Its `Report(ops...)` adds to the same op list as `ReportOps`, and is safe from any
goroutine. A plugin takes it during its pass, for a model call that it makes on another goroutine.

**The `ibac` judge and other plugin calls (R47).** A plugin that calls a model through `core/llmclient` wraps the client the host gives it, as `cgModel` does, so that the call's billed usage fills a `ModelCall`. The plugin reports a `spend` with an empty `ChangeID`: through `pctx.ReportOps` when it reports during its pass, or through `OpReporter.Report` from another goroutine. In Cortex the same `Report` also works when the model call is detached: the pipeline sends a late report to the host (W4.8 B).

**Who builds a standalone `RequestOps`.** No request record is open, so the caller fills it from what it
knows about the thread it acts on: `Session` and `Thread`. It sets `Billing` from the credential its
call used (R41, R42, design §7.1). One exception: a detached call in Cortex. It is reported as a
`spend` of its request, which has no payer of its own, so the host sets `Billing` from that request.
This is the known limitation of spec §9 ("the payer of a call is the payer of its request"). It is
the same as for that call when it finishes inside the request.

**Where the usage comes from.** The host gives the engine its model client (`components.Model`;
in Cortex, `cgModel`). The client reads the usage from each response, and fills `ModelCall`. The
engine's own usage accounting is not used, because under Cortex it is zero (2026-10-14 spec, §0).

**A detached call.** A summarizer call can finish after its request was answered. Its `spend`
context operation then cannot travel in that request's `apply.Result` or op list. The host prices it
as a standalone `RequestOps` with `ComputeStandalone`, with `Detached = true` on the call, and
`Session`/`Thread` from the request that caused the call. `Billing` follows the rule above. Its
`ChangeID` is the change it made, so the cost is still joined to that change.

**When `Detached` is set in Cortex.** Cortex seals the op list when the last plugin's request pass
ends, before it sends the request upstream. So Cortex sets `Detached` on every call that finishes
after the seal. This includes a call that finishes after the seal but before the response. That is
earlier than "after the request it served was answered" (`ModelCall.Detached`, design §ModelCall).
The price is the same either way: `ComputeStandalone` prices a call by its own usage, and the
request's `Compute` does not read a spend's usage to find a cache effect.

- **In Cortex** (proposed in cortex#2140), the pipeline builds nothing new for the plugin. `Run`
  seals the op list right before `RequestEnd`. Before the seal, it asks the host for a late handler
  (`LateOpsAccountant.LateOps(pctx)`). The host keeps the session, thread, billing, upstream and
  client of the request there, on the request goroutine. An op reported after the seal goes to that
  handler, and the pipeline sets `Call.Detached`. The seal and the handler are under one lock, so an
  op goes to `RequestEnd` or to the handler, never to both.
- **In the proxy**, the engine sends it through `OpsEmitter` (not built).

**A prefix ask.** `extract_llm_sweep` asks the request's own model a question, as a separate
upstream call whose body is the previous turn's forwarded bytes plus one trailing user message
(`PrefixAsker`). That is an ordinary `spend` context operation: its `Call.Usage` shows the cache read it
was designed for (measured 19,595 read, 0 written). When the sweep falls back to a call without the
cached prefix, the same context operation shows fresh input instead. No new kind is needed; the test cases
cover both (testing §10.3).

**How the host records it.** The host handles context operations from `apply.Result`, from `ReportOps`
and `OpReporter.Report`, from the Cortex late handler, and from either Emitter capability the same way. It prices `Saved`, `Caused` and `Call.Usage` with
one resolver. So spend has the same rates, provenance, currency and billing basis (design §7.1) as the
savings.

**What it replaces.** `core/cost/spend` (`Charge`, `CostRecorder`, `RecorderConsumer`) is removed.
Today both Cortex wirings inject `spend.LogRecorder{}`, which only logs, and the recorder that would
write the ledger was never built. So no recorded figure changes. Cortex's `pingEmitter` keeps
implementing `KeepAliveEmitter`, and converts each `KeepAliveReport` into a `spend` context operation with the library, instead of building a `spend.Charge`.

### W4.8 Sequence: three flows, and which repo each step is in

`participant` labels mark which repo owns each piece: Cortex (the pipeline, the Tracker,
`settle`) or context-guru (a plugin, the keeper, `accountant`). `accountant` is a library import in both; it
runs in-process in whichever repo calls it, never as its own service.

**A. A normal request.** A plugin reduces a tool output; `Compute` finds no break; `settle`
prices and records.

```mermaid
sequenceDiagram
    participant Client
    participant Pipeline as Pipeline<br/>(Cortex)
    participant Tracker as Tracker<br/>(accountant, imported)
    participant Plugin as context-guru plugin<br/>(context-guru)
    participant Ops as request.Compute<br/>(accountant)
    participant Settle as settle<br/>(Cortex)
    participant Store as Session store<br/>(Cortex)
    participant Upstream

    Client->>Pipeline: request
    Pipeline->>Tracker: BeginRequest(meta, client body, client breakpoints)<br/>(Session, Model, Billing from credential; no thread yet)
    Pipeline->>Plugin: OnRequest(pctx)
    Plugin->>Plugin: apply.Apply: resolve thread,<br/>rewrite a tool output (mask/cmdfilter/coref/...)
    Plugin->>Pipeline: pctx.ReportOps(result.Ops...)<br/>+ result.Thread
    Pipeline->>Tracker: Request.Add(op) for each<br/>stamps Operator and DryRun
    Pipeline->>Tracker: EndRequest(thread, forwarded, breakpoints, facts)<br/>copies that thread's ThreadState
    Pipeline->>Upstream: forward (smaller) body
    Upstream-->>Pipeline: response + usage
    Pipeline->>Ops: request.Compute(usage)<br/>compares inside: B*, cache effects, phase
    Ops-->>Pipeline: Result (PricedOp[], CacheEffects[], Boundary, Phase)<br/>and the new ThreadState is stored
    Pipeline->>Settle: Result
    Settle->>Settle: price Saved/Caused with pricing.Resolver
    Settle->>Settle: discard RequestOps/Operation (R20)
    Settle->>Store: event.Saving{Changes: []ChangeSaving, ...}
    Pipeline-->>Client: response
```

**B. A detached call.** The request's op list is already sealed. The summarizer call finishes
afterward and reports through the same `OpReporter` as an in-request call. The pipeline sends the
late op to the host's handler. This is the Cortex flow that cortex#2140 proposes (not merged). The
proxy would send a standalone `RequestOps` through `OpsEmitter` instead (not built).
`accounting.Host` is the Cortex accountant host. Flows A and C show its pricing step as `settle`;
diagram B shows the host, because the late handler is on the host.

```mermaid
sequenceDiagram
    participant Pipeline as Pipeline<br/>(Cortex)
    participant Host as accounting.Host<br/>(Cortex)
    participant Plugin as context-guru plugin<br/>(context-guru)
    participant Model as Summarizer model call<br/>(context-guru, via cgModel)
    participant Lib as ComputeStandalone<br/>(accountant)
    participant Store as Ledger, /v1/usage, session store<br/>(Cortex)

    Plugin->>Plugin: OnRequest: take pctx.OpReporter(),<br/>start the summarizer call (async)
    Pipeline->>Host: LateOps(pctx): keep Session, Thread,<br/>Billing (§9 limitation), upstream of request N
    Pipeline->>Pipeline: seal the op list (with the late handler)
    Pipeline->>Host: RequestEnd(pctx)
    Model-->>Plugin: response + billed usage
    Plugin->>Pipeline: OpReporter.Report(spend op)
    Pipeline->>Host: late handler(op), Call.Detached = true
    Host->>Lib: standalone RequestOps (kept fields, one spend op)
    Lib-->>Host: Result, no ThreadState read or written
    Host->>Host: price Call.Usage at the call's own model and prompt size<br/>(same rule as an in-request spend)
    Host->>Store: one cost record (Cortex Event.Purpose "detached-spend")<br/>with one SpendRecord, ChangeID kept:<br/>plugin spend only, no request
```

**C. A standalone keep-alive ping.** No request is open at all; the keeper acts between turns.

```mermaid
sequenceDiagram
    participant Keeper as Keeper<br/>(context-guru)
    participant Upstream
    participant Emitter as KeepAliveEmitter<br/>(host: Cortex pingEmitter / proxy dashEmitter)
    participant Settle as settle<br/>(Cortex)
    participant Store as Session store<br/>(Cortex)

    Note over Keeper: idle gap on thread T exceeds the cache TTL
    Keeper->>Upstream: ping (re-sends thread T's last forwarded body)
    Upstream-->>Keeper: response + billed usage
    Keeper->>Emitter: KeepAlivePing(KeepAliveReport)<br/>(existing path, unchanged)
    Emitter->>Emitter: convert report + Billing with the library<br/>-> RequestOps with one spend op<br/>(ChangeID = window ID, Billing from the ping's credential)
    Emitter->>Emitter: keep the ping facts (start, window ID, usage)<br/>beside thread T's Tracker
    Emitter->>Settle: RequestOps
    Settle->>Settle: ComputeStandalone(RequestOps), price Call.Usage
    Note over Settle: on the NEXT request on thread T,<br/>EndRequest passes the ping facts and<br/>the library adds a rescue cache effect<br/>with the SAME ChangeID -- ping cost and rescue<br/>value join under one change (design §4.4, W4.6)
    Settle->>Store: event.Saving (ping leg)
```

## W5. The Tracker and the host

**Current design.** The Tracker in the library keeps the state of each thread: the active context
operations, the previous fingerprint and the cache state. The host owns one Tracker for each thread,
and calls it (design §6.1). The alternative, a push model, is not pursued (design §11, question 4, decided).

Each host does the same: Cortex, and the context-guru proxy. The parts are split this way. The parts that live in the library are in the method document (design §5).

| Part | Where | Cortex | Proxy |
|---|---|---|---|
| Resolve the thread | the engine's thread resolver (`internal/thread` there) | the engine resolves it inside `apply`, as today, and returns it in `apply.Result.Thread`. If the context-guru plugin is not in the pipeline, the host calls `internal/thread` itself on the client body | the same |
| Collect the context operations | host | `pctx.ReportOps`, from every plugin, in pipeline order (W5.1) | `apply.Result.Ops`: the engine is the only context operator |
| Keep the thread's state: active context operations, previous fingerprint, cache state | the Tracker (library); the host holds one Tracker for each thread | a map from `thread.Key(session, thread)` to its Tracker | the same map, beside `dash.Recorder`'s `lastTail` (W5.2) |
| Find B\*, the break and the cache state | inside `Compute` (deterministic; the comparison is not public) | calls `BeginRequest` before the plugins and `EndRequest` with the resolved thread after them, then `request.Compute(usage)` after the response, which stores the new `ThreadState` | the same calls |
| Keep the last ping facts of each thread | host, beside the Tracker | in `pingEmitter` | in `dashEmitter` |
| Convert keep-alive reports | the library's keep-alive conversion (pure) | in `pingEmitter` | in `dashEmitter` |


### W5.1 Collecting

- Each plugin calls `pctx.ReportOps(ops...)` during its pass. The pipeline runs in sequence, so the
  list is in order.
- The framework sets `Operator`. A plugin cannot report under another plugin's name.
- The framework sets `DryRun = true` on every context operation of a plugin whose `SetBody` returned
  false (`on_error: observe`).
- A context operator reports only changes that are in the forwarded body, or that would be there for a
  `DryRun` context operation. A change the pipeline reverted (an error, a panic, the never-worse guard) is
  not reported. It saves nothing, as a change that ended (§4.5). Its model call, if any, is still a
  `spend` context operation, so the money it cost is counted.
- The host keeps an explicit allow-list of context operators, for the reason `savingComponents` has today:
  a plugin must not add itself to the money record only by reporting context operations. Context operations from
  a context operator that is not on the list are kept on the event and marked unpriced. The library
  does not see the list. So the host, not the library, writes the reason `operator_not_allowed`:
  it drops those `PricedOp`s from the money record after `Compute`. They still go to `Add`, because
  the sum check needs every change in the body.

### W5.2 The thread, and the previous request

**The thread comes from `internal/thread`, not from the Tracker.** The engine already resolves
each request's thread (`thread.Result`): the agent's header first, then prefix continuity, then the
session as a last resort. It also returns two signals that a weaker rule would lose:

- `Disagree`: the header named a known thread, but prefix continuity matched a different one. The
  header wins; the host logs the drift.
- `Inherits`: a new thread whose content is mostly an existing thread's — a rewind, an edited
  earlier message, a fork. Its first request is that thread's next turn, not a cold start.

The engine runs inside both hosts, so both get the same `thread.Result` for the same traffic. `RequestOps.Thread` carries
`ID` and `Parent` (`Parent = Inherits`).

**The previous request is this thread's previous request.** The host keeps one Tracker per
thread, keyed by `thread.Key(session, thread)` — the key `dash.Recorder` already uses for
`lastTail` and `lastSeen`. A new thread with `Inherits` set starts from a copy of the inherited
thread's `ThreadState`: its fingerprint, so a fork reads its parent's cache instead of scoring cold,
and its active context operations, because the fork carries the parent's content and the changes on
it. From then on the two threads are separate. A change that ends in one does not end in the other.

An earlier draft matched each request against the last 4 fingerprints of the session by longest
common prefix. That answered a weaker question. After interleaved subagent requests the best prefix
match can be an older request, and a main thread whose previous turn is more than 4 requests back
drops out of the window. A saving that depends on comparing a block with **this
thread's immediately previous request** would be misattributed by a stale match. Keying by thread gives the right baseline for every rule that needs one.

### W5.3 Limits

- **Memory:** 16 bytes for each position (`PosHash`, design §5.1). 2 bodies × 2,000 positions is about
  64 KB for each thread. `internal/thread` caps threads at 64 for each session; a typical session
  has 1 to 5. The `Trackers` bound themselves: above 10,000 threads, `BeginRequest` drops the ones seen
  longest ago, down to 9,000 (design §6.1, Memory). `Trackers.Trimmed` counts the dropped threads. The host
  calls nothing for this. A host can bound its own stores tighter, as Cortex does with
  `session.max_sessions` (100), but that does not bound the `Trackers`.
- **What is kept:** one fingerprint for each thread, the last one, overwritten after each request. B\*
  needs only the previous request of the same thread, so the store does not grow with the length of a
  session. The active context operations of a thread are also kept, because `Compute` applies them
  again. They grow with the number of live changes, not with the number of requests, and a change that
  ends is removed. `Compute` infers the end from the bodies and the splice (design §11, question 12,
  decided). A change whose end the rule does not find stays in the list until its thread is dropped.
- **A failed request:** the reported changes are stored at `EndRequest` (design §4.6), so a request that never reaches `Compute` does not lose them. The host does not need to call `Compute` for it.
- **Restart:** the host saves and loads the state of every thread with `Trackers.Snapshot` and
  `Trackers.Restore` (design §6.1). The library does no I/O. The host chooses where the bytes go. The
  snapshot holds hashes, sizes and IDs, no message text (R2).
  - The proxy saves every minute and at shutdown, to `<dashboard DB>.accountant-state.json`. It has no
    file for an in-memory DB (`proxy/accountant_state.go`, `proxyapp/main_run.go`).
  - At start, the proxy refuses a snapshot older than 1h. It also refuses a file whose wrapper version is
    not its own. The proxy changes that version whenever its body hash changes (context-guru#917).
  - **The 1h age limit is a proxy choice, and it has a cost.** Its reason, that no cache entry outlives
    the longest TTL, covers only the cache state. The snapshot also holds the active changes. After a
    stop longer than 1h, every thread loses them, as with no snapshot (below). `Compute` already judges
    an old `PrevPrint` by the gap: a gap past the TTL gives a cold or unknown phase. So a host can restore
    a snapshot of any age, if its body hash has not changed. The library has no idle timeout for a close
    reason (design §6.1).
  - Cortex must save and restore the state. Without it, every restart loses the active changes of every
    live session. Do not copy the 1h limit without a reason.
- **Restart without a snapshot** (a crash before the first save, or a host that does not save): the whole
  `ThreadState` is lost. The fingerprint heals on the next request: only that request gets
  `penalty_unknown`. The active context operations do not heal: the context operators do not report
  them again, so every later request of the thread misses their saving and fails the sum check, until
  each change ends (design §4.6). How the state recovers in this case is open (design §11, question 13).
- context-guru keeps its own `MaxCachedIdx` for its own decisions. For pricing, the library's B\*
  is the only authority (R30), because it is computed from the forwarded body after every plugin
  ran. In the proxy there is no later plugin, so the two must agree. The plan was that the proxy checks
  `MaxCachedIdx` against B\* and counts a disagreement (a bug in one of them). **Not built:** the proxy
  does not read `Result.Boundary`, and it has no such counter (checked at `b87af32`).

## W6. Calling `accountant/host`: the calls and what a host still decides

The method documents say what the library does with its inputs. They do not say how a host prepares
those inputs, when it calls the library, or when it accepts the figure. `accountant/host`
(accountant#150) now packages those choices as shared code, so a new host CALLS it instead of writing
them again. Each subsection below leads with the call to make, then names what the host still decides
for itself, then records WHY the shared code works the way it does -- the bugs the context-guru proxy
hit while it made these choices by hand, and the behavior differences between the two hosts that matter
for anyone adopting the shared code. The context-guru proxy is the reference: a Cortex host makes the
same calls, or records why it does not.

**Adoption, as of this writing.** The shared packages exist and are callable; the two hosts have
adopted them to different degrees:

- **context-guru** already aliases the three shared stores in `accrec` (`record.PingStore`,
  `record.TierStore`, `record.SiblingStore`) and uses `SiblingStore.Export`/`Import` for its snapshot
  (W6.6). It also ships an adapter library, `acadapter`, that wraps `host/wire`, `host/usage`,
  `host/providerfacts`, `host/skip` and `host/record` for its own concepts. The proxy does not call
  that adapter yet: for parsing, the envelope diff, the skip rule and the `Recorder`, the proxy still
  runs its own copies, until it switches (phase 5).
- **Cortex** still runs its own copies of all of it in `core/accounting`; it has merged no
  `accountant/host` import yet. Its per-package switchover PRs are open, not merged.

So where a subsection below says a host "calls" a package, read it as the call a new host makes and the
call each existing host is moving to; the per-package notes say which host has actually switched.

Paths without a repo, and issue numbers without a repo, are context-guru's, at `b87af32`.

> **Runnable skeleton.** `host/examplehost` is a worked, ~140-line `main.go` that shows the four steps
> below (`Begin`, the host's own rewrite, `End`, `Price`) over made-up bodies and usage. It is not a
> real proxy. Run it with `cd host && go run ./examplehost`. A new host can copy it instead of reading
> a real host's much larger code. See `host/examplehost/README.md`.

### W6.1 When to call `Compute`, and when not to

**The call.** A host does not re-derive this. `host/skip` (accountant#150) holds the structural rule,
and `host/record.Recorder` runs the whole call sequence around one request:

- `skip.Reason(skip.Input)` returns the first structural reason a finished request books no figure --
  `no_record` (no session), `server_held_history`, `rejected_status`, `deferral_unplaced` or
  `upstream_rounds=N`, in that order -- or "" to go on and price. `skip.Rejected(status)` is the status
  rule alone; `skip.ServerHeldHistory(body)` reads the body for a provider-held OpenAI Responses history.
- `record.NewRecorder`, then for each request `Begin` (open the record with the client body), `End`
  (record the operations, the thread and the forwarded body, and set `EntryFacts.SharedWarm` from the
  `SiblingStore`), `ComputeSafe` (price the request, fail open on a library panic as
  `compute_panicked`) and `Price` (gate on the structural reasons, compute, then spend the thread's
  ping facts). The `Recorder` composes the three stores (W6.6) with the `accountant.Trackers` and a
  `thinkcount.Table`. The code moved from context-guru's `accrec.Recorder`.

The rule these calls encode is the context-guru proxy's own table:

| Case | What the proxy does | Why | Where |
|---|---|---|---|
| The status is not 2xx, and not 0 | No `Compute`. The fallback reason is `no_result`; the `acc_fallback` log names `rejected_status`. | The provider billed nothing, so the request saved nothing. A 4xx or 5xx body can still carry a usage object. Status 0 (no provider reached) is not a rejection. | `proxy/dashcapture.go` (`finish`) |
| The request took more than one upstream round | No `Compute`. The fallback reason is `no_result`. | The proxy answered a `context_guru_expand` call itself and sent the request again. One usage object then covers more than one body. | `proxy/dashcapture.go`, `proxy/ssepeek.go` |
| A tool deferral could not be described to the library | No `Compute`. The fallback reason is `no_result`; the log names `deferral_unplaced`. | The sum check would fail on the bodies as they are. | `proxy/dashcapture.go`, `proxy/accountant_billed.go` |
| An OpenAI Responses request whose history the provider holds (`previous_response_id`, `conversation`, `item_reference`) | No record at all (`server_held_history`). | The body holds only this turn. The library would read the missing history as a client edit (#899). | `proxy/proxy.go` (`responsesServerHeldHistory`) |
| No session | No record. | The thread key needs a session. | `proxy/proxy.go` |
| A panic before the forward | `drop` the open record. | A record that never ends must not stay in memory. | `proxy/proxy.go` (`accDrop`) |
| A panic in `Compute` or in ping pricing | Recover, log, book no figure. The fallback reason is `no_result`; the log names `compute_panicked`. | The keeper runs pings in its own goroutine, so a panic would end the process (#918). | `proxy/accountant_savings.go` (`computeSafe`), `proxy/accountant_ping.go` |

**What `skip.Reason` covers, and what stays with the host.** `skip.Reason` covers five of the table's
seven rows (`no_record` for no session, `server_held_history`, `rejected_status`, `deferral_unplaced`,
`upstream_rounds=N`). Three things stay with the host, by one decision each:

- **The panic-before-the-forward row.** Not in `skip.Reason`: that record is dropped before any
  `Compute` call is even considered, so there is no reason string to decide.
- **`compute_panicked`.** Not in `skip.Input`. A library panic is the result of the `Compute` call,
  caught by the host's own recover wrapper, not a fact known before the call.
- **The usage check.** Not a row of this table at all: whether the usage is priceable is W6.5 gate 1
  (`unpriced`), a separate axis the two hosts order differently against these structural reasons. One
  host checks usage before this table's rows (W6.5 lists `unpriced` first); the other checks usage
  only after `skip.Reason` passes. So each host runs its own usage check around the shared answer, and
  `skip.Reason` stays structural.

**Why the `Recorder` decides as it does (four decisions behind the calls above):**

- **`Price` keeps its own gate, it does not call `skip.Reason`.** By the time `Price` runs, `Begin`
  opened the record, so the no-session and server-held-history rows are moot. `Price`'s gate is the last
  three rows only (rejected, unplaced deferral, more than one round), in the same order, and reuses
  `skip.Rejected` and `skip`'s reason strings. It does not call `skip.Reason`, for two reasons beyond the
  moot rows: `skip.Reason`'s multi-round branch returns `upstream_rounds=N`, but `Price` leaves the
  earlier reason unchanged for a multi-round request and a later host step names the round count; and
  `compute_panicked` is a host reason (`ComputeSafe`), not a `skip.Input` fact.
- **The primary-thread-to-"main" mapping stays with the host.** `record.ThreadOf` takes the ids the
  library sees and does not normalize. A host maps its own primary-thread name onto "main" first, because
  that depends on the host's own thread identifiers (context-guru's `accrec.ThreadID`).
- **Body-building gained a counted entry point.** `Begin`/`End` price a client's returned thinking block
  at its own count (D16, W6.3), so this PR added `wire.ParseCounted(raw, count)`; `wire.Parse` is now
  `ParseCounted(raw, nil)`.
- **`Begin` drops the client body's parse error; `BeginErr` gives it to the host.** `wire.ParseCounted`
  returns an error only for a body that is not valid JSON, and falls back to an empty `Body`. `Begin`
  always takes that fallback silently, so a host that forwards an unparseable client body still gets a
  record -- but one whose "before" state is empty, so the later `End` call sees the real forwarded body
  as entirely new content. A host that instead wants no record at all for an invalid body (the stricter
  rule some hosts already run themselves) calls `BeginErr`, checks the error, and calls `Drop` instead of
  `End`/`Price` when it is non-nil.

`Record` did NOT move: it needs the envelope diff (`EnvelopeOpsFor`) and `BilledForwarded` (tool deferral,
host-only), so `Record` stays with the host. The per-request state and these helpers did move, and each is
opt-in:

- **`Recorder.TrackRequests`** (default false). When true, `End` keeps each open request's forwarded
  body, thread, breakpoints, facts and sibling ref until `Price` or `Drop`. `Drop`, and `Price` with a
  rejected status, call `Siblings.Forget` for the request, so a failed request leaves no sibling entry.
  `Price` runs the overrule before `BeforeCompute`: when the usage shows that the request wrote the
  shared prefix itself, it clears `SharedWarm` and calls `EndRequest` again, and reports this on
  `PriceOut.SharedWarmOverruled`. A host that captured `EndRecord.Facts.SharedWarm` at `End` time (for
  example to report `cache.shared_warm.*` in an event) must clear it in its own copy when
  `SharedWarmOverruled` is true -- `Compute` did not price that credit (accountant#235).
- **`RatioFor(req, usage)` and `RatioTextFor(req, usage, status, rounds)`** give the live request ratio
  before `Compute`. They need `TrackRequests`; without it they return nil and 0, 0.
- **`RatioTextOf(result)`** gives the same text ratio as `RatioTextFor` on a priced request, after
  `Compute`, from its `Result` directly. The caller keeps `RatioTextFor`'s own status/rounds gate:
  `RatioTextOf` applies only the nil/capped guard. A host with no `Recorder.TrackRequests`
  (Cortex's `core/accounting`) calls this
  instead of keeping its own copy of the nil/capped guard (accountant#240).
- **`LowerTTL(req, key, facts, cacheWrite, cacheWrite1h)` and `BilledTTL(tiers, key, facts, cacheWrite,
  cacheWrite1h, at)`** apply the downgraded-tier rule to `TierStore` and `Request.LowerTTL`. With
  `TrackRequests` on, `LowerTTL` also calls `Siblings.LowerOneHour`. A host calls `LowerTTL` inside
  `BeforeCompute`, because the overrule's second `EndRequest` would undo an earlier lowering.

### W6.2 When the calls run

`host/record.Recorder` gives the call SEQUENCE (`Begin`, `End`, `ComputeSafe`/`Price`, W6.1); it does
not decide WHEN each stage runs relative to the host's own pipeline and upstream call. That timing
stays with the host, because it depends on host concepts (when the session is known, where the hashing
must stay off the request path). The context-guru proxy's own timing:

1. **Before the pipeline**, the proxy keeps the client body. The session is known only after the
   pipeline, so `BeginRequest` runs later. It still gets the body as it was before any change.
2. **After the last change and before the upstream call**, the proxy starts a goroutine. That goroutine
   calls `BeginRequest`, `Add` for every operation and `EndRequest`. This keeps the hashing off the
   request path (#1059). Last changes means the expand and adjudicate injection and the tool deferral.
3. **After the response is flushed**, the proxy waits for that goroutine. It then calls
   `Recorder.LowerTTL` (inside `Price`'s `BeforeCompute`; it calls `Request.LowerTTL`) when the usage shows a 1h ask billed as 5m (W6.6), then `Compute`, then the metrics
   observer (W6.7).
4. The proxy does not order the `Compute` calls of one thread. It relies on `Result.Recomputed` (design
   §6.1, R53).

### W6.3 How the host builds a `Body`

**The call.** `host/wire` (accountant#150) builds the `Body` from a raw request body.
`wire.Parse(raw)` returns the `accountant.Body` and its breakpoints; `wire.ParseCounted(raw, count)`
is the same with a thinking-block token count (D16, last bullet), and `wire.Parse` is now
`ParseCounted(raw, nil)`. `wire.AllMarksAsk1h(raw)` reports whether every raw cache mark asked for the
1h tier -- the one bit `host/providerfacts.For` needs (W6.6). A host calls these instead of writing
the parse again. The context-guru proxy still runs its own copy until it switches (accountant#157).

The rule `wire.Parse` follows, so a host adopting it knows what it gets:

- **Sections.** The order is tools, system, messages. A string system prompt is one position. On the
  Responses wire, `instructions` is the system section and each `input` item is one message position
  (`proxy/accountant_savings_body.go`, #899).
- **The hash leaves out `cache_control`, the size keeps it.** The provider's cache key ignores the marks,
  and a client moves its marks every turn. With marks in the hash, the library finds no common prefix
  after the system block (accountant#21). Nested marks, such as one inside a `tool_result` block, are
  left out too (#917).
- **Bedrock `cachePoint` is a mark too.** Converse writes `{"cachePoint":{"type":"default","ttl":"1h"}}`
  where Anthropic writes `cache_control`. It counts only as an object. `ttl` "1h" gives 1h, anything
  else 5m. It leaves the hash, and the size keeps it. A standalone `cachePoint` entry in `tools` or
  `system` is **not a position**: it leaves the body, and its breakpoint sits on the last position
  before it, so a moved mark keeps every hash. A `cachePoint` content block marks its message. A
  message itself holds `cache_control` only. `wire.AllMarksAsk1h` counts these marks too.
- **Sizes are wire bytes.** The proxy overwrites `Pos[i].Bytes` with the size of the JSON it sent. It then
  builds the value again from `Start` and `Pos` only. That drops the unexported cumulative table that
  `NewBody` makes from the input without marks. Then every byte count the library reads is a wire size,
  as the operation sizes are (#893). A body from a snapshot has no table either, so a restart changes
  nothing.
- **Breakpoints.** One for each position. If one position has two marks, 1h wins over 5m.
- **The body hash is versioned.** The state file has a wrapper version (W5.3). Change it whenever the
  body hash changes. Otherwise a restored state compares bodies hashed in two ways.
- **A thinking block's own token count** (design D16) is `accountant.NewBodyCounted`'s `count` lookup.
  `host/thinkcount` (accountant#150) now holds the shared table (`Table`, `FromBody`, `Collector`) and the
  SSE-payload reader it reads a stream with (`host/sse`); the proxy's own `thinkcount` package still does,
  until it switches.

### W6.4 Which operations the host builds

**The call.** For the request envelope -- tool declarations removed, added or rewritten, the system
prompt rewritten, an in-place head-TTL relabel, and the top-level `cache_control` relabel (automatic
caching) -- a host calls `wire.EnvelopeOps(client, forwarded, operatorPrefix, changeNS, owner)`
(`host/wire`, accountant#150). It returns the `accountant.Operation` list for those rows, so a host
does not diff the envelope by hand. The host supplies three things the library may not invent (detailed
below): its operator prefix (`"context-guru."`), its ChangeID namespace (`"cg:"`), and a `wire.Owner`
callback. context-guru's `acadapter.EnvelopeOps` already binds these three for the proxy's own concepts;
the proxy itself has not switched to it yet.

The pipeline operations and the message-level ops stay host-built: the engine returns each component's
own operations (`apply/ops.go`), and the host builds the rest of this table. Every operation is
`KindRewrite`, with `Operator = "context-guru." + component`. `DryRun` is set when the change was not
applied, or in observe mode. The only `spend` operations come from `PingOps`. The proxy adds these:

| Operation | `ChangeID` | Where |
|---|---|---|
| A change of one message | `cg:<component>:<index>:<hash of the client text>` | `apply/ops.go` |
| The tail breakpoint mark | `cg:tailbreakpoint:<hash>`. It is reported even when the other operations were dropped, because otherwise the sum check fails by the mark's bytes (accountant#70, case C). | `apply/ops.go`, `apply/apply.go` |
| A restored output (`expand_restore`) | `cg:restore:<anchor>`. A `MessageSplice` that inserts one message. | `apply/restore.go` |
| Tool declarations removed, added or rewritten | `cg:<component>:decl-removed:…`, `decl-added:…`, `decl-rewritten:…`. Removed declarations are one operation with `Spans` in `SectionTools`. In `host/wire`, a declaration **rewritten in place** also carries `BeforeHash`/`AfterHash` (the declaration's own bytes, mark-free, before and after the rewrite -- the bytes WITHOUT the `headttl` relabel when the two are split, row below, since that split is itself the mark-free/marked boundary), because it is a content change, not a relabel: the engine's fingerprint rule (`fingerprintApplies`) searches the rewrite's own section, not messages only -- only the equal-hash relabel rule (`markByHash`) is messages-only. Whether the proxy's own (pre-`host/wire`) `accountant_envelope.go` already fingerprints this rewrite is a question for the proxy, not checked from here. | `proxy/accountant_envelope.go`; the fingerprint is `host/wire` |
| The system prompt rewritten | `cg:<component>:system-rewritten:…`. In `host/wire`, also carries `BeforeHash`/`AfterHash`, for the same reason as a tools declaration's in-place rewrite above. | `proxy/accountant_envelope.go`; the fingerprint is `host/wire` |
| A cache mark relabelled in place to another lifetime (`headttl`) | `headttl:<hash>` on the proxy; `wire.EnvelopeOps` keys a tools declaration's relabel the same way, but a system block's relabel carries its block index too, `headttl:<index>:<hash>` (two system blocks with the same text need two ChangeIDs). No `cg:` prefix either way. It is its own operation, so the library can book its premium (W7.1). It carries `BeforeHash`/`AfterHash` (equal, mark-free) and `SetsTTL` in every section: the engine's hash-based end rule (`markByHash`) only ever decides a relabel anchored in messages (it is built for a splice, which only ever touches messages), but a relabel in tools or system falls through to the position rule instead, the same way a messages relabel already does when the host sends no splice list (accountant#223, #233). | `proxy/accountant_envelope.go` |
| The top-level `cache_control` relabel (automatic caching) | `headttl:root:<hash>`, hashed from the first element of the first populated section of the CLIENT body (system, tools, messages); the operation itself is anchored on the LAST element of the LAST populated section of the FORWARDED body (messages, system, tools) -- a context operator reports positions in its own output (design §4.3), and the envelope ops run last, so this op's own output is the forwarded body, not the client's (accountant#228 review round 2). The mark moves no section bytes, so the anchor only needs to keep the sum check whole, while the ChangeID stays stable even though the anchor (the last message) moves every turn (accountant#223). The op carries `BeforeHash`/`AfterHash` (equal, mark-free) and `SetsTTL` regardless of which section it anchors on (accountant#233); only when that anchor is a message does the engine's hash-based end rule (`markByHash`) use them to end it by what the forwarded body holds -- anchored on system or tools instead, the position rule decides it instead, for the same reason as the row above. | `host/wire` (`rootTTLOps`) |
| A standalone Bedrock `cachePoint` entry (no `cache_control`/`cachePoint` key on a real position) relabelled in place | `headttl:cachepoint:<section>:<anchor index>:<occurrence among the marks at that anchor>:<hash of the anchor's own bytes without its marks>`. Anchored on the last kept position before the mark, same position its breakpoint itself maps to (accountant#216); a mark with nothing before it books no op. The occurrence keeps two marks that share one anchor apart, since `breakpointsOf` itself merges them into one breakpoint there. It carries `BeforeHash`/`AfterHash`/`SetsTTL` the same as the two rows above, in every section (accountant#233). | `host/wire` only; not yet in the proxy's own `accwire` port |
| A message inserted or rewritten by the tool deferral | `cg:tooldefer:msg-inserted:<i>`, `cg:tooldefer:msg-rewritten:<i>:<hash>`. Operator `context-guru.tooldefer`. | `proxy/accountant_envelope.go`, `proxy/accountant_wire.go` |

**The three things a host passes to `wire.EnvelopeOps`,** because a generic library cannot invent them:

- Its **operator prefix** (`"context-guru."`), because the library may not name a host. The library
  puts it on every operator; a metrics sink cuts it off again for the component label.
- Its **ChangeID namespace** (`"cg:"`). The head-TTL op keeps the bare `headttl:` ChangeID whatever the
  namespace is, because the engine keys the 1h premium on that prefix (design §4.4).
- A **`wire.Owner` callback** that names the operator of a declaration the host's own injector added
  (`expand`, `adjudicate`). It replaces each host's direct import of its injector packages: the proxy
  imported `adjudicate`/`expand` for `adjudicate.ToolName`/`expand.ToolName`, and Cortex hardcoded the
  literal `"context_guru_adjudicate"` to avoid the same import. A nil `Owner`, or an `Owner` that
  misses a name, means no injector for that declaration: it gets the default attribution,
  `toolschema` for an added or rewritten declaration. A removal always gets `toolfilter`; `Owner` is
  never asked about one.

What moved and what stayed:

- **Moved to `host/wire`:** the operator components `headttl`, `toolschema`, `toolfilter` (as
  `OpHeadTTL`, `OpToolSchema`, `OpToolFilter`), and the ChangeID helpers `ContentChangeID`/`TextChangeID`.
- **Stayed host-specific:** `OperatorPrefix` (`"context-guru."`) names the host. `OpExpand` and
  `OpAdjudicate` did not move either: the host names those through the `Owner` callback, so the library
  imports no injector. The registry list (`OpTailBreakpoint`, `OpToolDefer`, `OpExpandRestore`,
  `OpKeeper`, `OperatorsOutsideRegistry`) stays, and the tool-deferral message ops
  (`MessageOps`/`deferEnvelopeOps`) stay too: they depend on the billed body, stub detection and the
  deferral's own names, all host concepts.

**Differential check.** The port matched the proxy's `accwire` envelope ops byte for byte across 14
body pairs: a tool added by an injector (owner hit), added with no owner match, removed (one and many),
rewritten in place, a head-TTL relabel alone, a head-TTL relabel combined with a rewrite (the split), a
system block relabel, a system block rewrite, both dialects, a connector tool named by its server, and
the top-level `cache_control` relabel. Against Cortex's own copy, 13 of 14 matched; the one disagreement
is the **top-level `cache_control` relabel**: the proxy reports a `headttl:root:<hash>` op for it, Cortex
reports nothing (its port lacks the `rootTTLOps` the proxy has). The shared library takes the proxy's
behavior, because `host/wire` already models the top-level `cache_control` mark (automatic caching), so a
relabel of it is a real change the sum check must see.

`rootTTLOps` itself went through one more fix after this check (accountant#223): at first it anchored on
the first element of the first populated section, with no fingerprint fields. The proxy's own `accwire`
(context-guru #1762) had already moved to anchoring on the last element of the last populated section,
fingerprinted, so a stopped relabel ends by content instead of staying active forever. `host/wire` now
matches the anchor, and matches the fingerprint too, on every anchor: `relabelOp` fingerprints a root
relabel anchored on system or tools the same as one anchored on messages (accountant#233). Only the
engine's hash-based end rule (`markByHash`) stays messages-only, since it is built for a splice and a
splice never touches system or tools; the position rule of step 1b decides a system or tools anchor
instead, the same way it already decided a messages anchor before accountant#223's fingerprint. A host
adopting `wire.EnvelopeOps` for the first time gets the #1762 anchor from the start, with no second
migration needed later for that part of this one op.

One form changed after the differential check ran: a round-1 review on the port's PR found that two
system blocks with the same text got one ChangeID in the first cut of `systemOps`, which trips the
engine's unique-change check. The fix put the block index into the system relabel's ChangeID
(`headttl:<index>:<hash>`), so a system block relabel no longer matches the proxy's bare `headttl:<hash>`
byte for byte. A host switching a live thread from the proxy's own port to `wire.EnvelopeOps` holds active
changes keyed by the old form; the engine replaces an active change on an exact ChangeID match, and also
replaces it when the new report claims the same span under a different ChangeID (same operator,
position, spans, before/after sizes, hashes and `SetsTTL`, and both are rewrites, not a setting;
accountant#249), so the request that reports the new
form books the relabel under the new ChangeID instead of failing the sum check. Phase 5 (the
context-guru switchover) should call this out in `docs/accountant/cg-differences.md`, alongside the
other real behavior differences the port's differential checks found.

Rules the proxy follows:

- **Sizes are wire bytes.** The engine measures text. `wireSizes` converts the text sizes to the bytes
  of the JSON sent. When more than one operation touches one message, it chains them, so each
  operation's `SizeBefore` is the previous operation's `SizeAfter`. If the net change is not
  `inTotal − outTotal`, it drops every operation and sets `OpsDropped` (`apply/ops.go`).
- **Splices cover whole messages.** A splice must cover whole wire messages with no holes.
- **A metadata-only mark write counts as a change.** Otherwise its operation is dropped and the sum
  check fails on the added bytes (#938).
- **Envelope operations describe the billed body** (R56). The order is the pipeline operations first,
  then the envelope operations (`proxy/accountant_wire.go`, `proxy/accountant_billed.go`).
- **Every operation goes to `Add`,** replays too. The library needs every change in the body for the
  sum check.

### W6.5 When the host accepts the figure

**The call, and what stays host logic.** The one shared call here is `accountant.Withhold(res)` (root
library, not `accountant/host`): it covers gates 6 to 8 below, measures the size itself (message tokens
only), and returns empty when the figure is safe to book. The `metrics` sink calls it too, so the push
gates the same way. The ORDER of the full gate list, and gates 1 to 5, stay host logic: the two hosts
order the `unpriced` usage check differently against the structural reasons (W6.1), so there is no
single shared "accept the figure" call -- a host runs its own gate sequence around `Withhold`. The
context-guru proxy's own sequence:

`dash.Event.PriceMode` (`dash/accountant_price.go`) tests these gates in order. The first one that fails
gives the fallback reason. The proxy then books its own figure and logs `acc_fallback` with the reason,
the checks and `Recomputed` (`proxy/accountant_shadow.go`). A request whose `Compute` was skipped (W6.1) gets
`no_result`, and the log line names the detail.

1. `unpriced`: no complete usage, or no price for the model. This test runs before every other gate, so a
   request with no usage is `unpriced`, not `no_result`.
2. `server_held_history` (W6.1).
3. `no_result`: no `Result` (a skipped `Compute`, more than one upstream round, a panic).
4. `ops_dropped`: a change could not be placed as an operation.
5. `observe`: the run was in observe mode.
6. A fatal check (`CheckFailure.Fatal`). `CheckSum`, `CheckUniqueChange` and `CheckSpans` have their own
   reasons. Any other fatal check is `check_other`.
7. `unpriced`: an unpriced operation or cache effect. The exception is `ReasonPenaltyUnknown`. It does
   not fail the gate. The figure is marked estimated and held in `EstimatedSavedUSD`, outside every total
   (#915).
8. `implausible_size`: the library saved more message tokens than the request's messages had. The
   context-guru proxy gives no size, so the library measures it. The bound counts message tokens only: the
   `SavedMessages` and `CausedMessages` of every operation that is not `DryRun` and not a spend. An
   operation on tool declarations or on the system (`toolfilter`, `toolschema`, `expand`, `adjudicate`)
   holds no message tokens, so it cannot trip the bound (#907). An operation of any kind that rewrites
   messages, `tooldefer` too, counts with both its saved and its caused message tokens.
9. `figure_without_row`, `duplicate_name`, `acted_without_figure`: the figure and the component rows do
   not match.

Gates 6 to 8 are `accountant.Withhold` (design §6.7). Gate 6 skips a `sum` failure in a section that no
applied operation claims (`CheckFailure.Claims` 0): a host plugin changed that section and reported nothing,
and the other operations are still right. Gate 7 includes a cache effect of an unknown kind.
The size bound adds the tokens the operations caused, because an operation can remove what an earlier one
inserted. The library has them, so the `metrics` sink gates a
request the same way: it books only the spends of a withheld request, and counts it in
`llm.savings.withheld`. `Withhold(res)` measures the size itself and counts message tokens only, so a removed tool declaration
does not trip the bound (design §6.7). A host calls `Withhold(res)`. The size argument was removed in this release. Cortex
and the context-guru proxy both call it with the result only. The context-guru proxy has two paths:
- **The dashboard and /stats gate** (`accrec.Gate`) calls `Withhold(res)`. It has no host size bound
  (context-guru #1529).
- **The metrics push** sends an `Observation`. The sink then calls `Withhold(res)`.
  So the library bound applies to the push as soon as the proxy uses this release.

How the proxy books what passes:

- It skips `DryRun` operations and `spend` operations. The first operation that has a `ChangeID` owns it.
- It books cache effects by `Kind` with `CacheEffect.Net`. This follows W7.1. An `EffectMarkPremium`
  or `EffectMarkPayback` with no owner goes to `tailbreakpoint` (accountant#52). A `break` marked
  `InBaseline` is shown and not counted.
- It ignores `Result.Interaction`. Cortex books it as `Event.InteractionUSD` (W7.1). So on a rescued
  request the session and thread totals of the two hosts differ by the interaction (W7.3).

### W6.6 Keep-alive pings, shared warmth and billed lifetime

**The calls.** Most of this subsection's work is shared code now:

- **Usage:** `usage.Parse(gjson)` (`host/usage`) reads the Anthropic and OpenAI (Responses and chat)
  dialects into `usage.Tiers` (`FreshInput`/`CacheRead`/`CacheWrite`/`CacheWrite1h`/`Output`);
  `usage.Merger.Add` merges stream events; `usage.Tiers.Present` is the field-presence bitmask.
- **Provider cache facts:** `providerfacts.For(provider, model, allMarksAsk1h)` (`host/providerfacts`)
  returns the `EntryFacts` TTL and lifetime (Anthropic's two tiers, OpenAI's GPT-5.6+ minimum).
- **Billed-tier rule:** `accountant.HeadLifetimeOneHour` (root library) is the head-tier rule a host
  feeds the billed usage; the host still supplies `CacheWrite1h` from the bill and decides `LowerTTL`.
- **Stores:** `record.PingStore`, `record.SiblingStore`, `record.TierStore` (one package,
  `host/record`), keyed with `record.PingKey(session, threadID)` for the ping and tier stores.

context-guru already aliases the three stores through `accrec` and uses `SiblingStore.Export`/`Import`
for its snapshot (it has switched the STORES); it wraps `usage`/`providerfacts` in `acadapter` but the
proxy does not call that yet, and its `Recorder` is still its own. Cortex has merged none of these. What
the host still decides, and why each shared call behaves as it does:

- **Reading the usage block.** `host/usage` (accountant#150) now holds the shared tiers type
  (`usage.Tiers`), the dialect parser (`usage.Parse`) and the stream-merge (`usage.Merger`). It reads
  the Anthropic and OpenAI (Responses and chat) dialects into `FreshInput`, `CacheRead`, `CacheWrite`,
  `CacheWrite1h` and `Output`. A host feeds each stream event through `Parse`, then `Merger.Add`: the
  merge replaces `FreshInput` with the last event that reported a nonzero input count, and takes the
  maximum of each cache tier and of `Output`. It fixes a real bug in context-guru's `ParseSSEUsage`
  (filed as context-guru#1610): on the Anthropic `?beta=true` path the cache split is deferred from
  `message_start` to a later event that repeats no `input_tokens`, and `ParseSSEUsage` dropped that
  event's cache counts, so `CacheWrite`/`CacheRead` read as a silent zero. `host/usage` reads the
  cache fields on the output-only branch too, so the deferred split lands. The merge was checked
  against Cortex's `foldAnthropicFrame`/`mergeAnthropicUsageMaxSeen`, the proven-correct reference:
  7 representative Anthropic streaming sequences (plain path, `?beta=true` deferred cache, the
  cortex#2253 total-then-split case, the 1h fits/oversized cases, all-zero, a later zero) all agreed.
  Each host keeps its own miss classification and request-lifecycle wiring: context-guru's
  `respfacts.Miss` (the classification-with-reasons system, #200) and Cortex's `InferenceExtension`
  filling depend on each host's own concepts, so they stay host-specific, as the "the accountant is
  generic" rule requires. This package gives the neutral `Tiers`/`Parse`/`Merger` primitives only.
- **LiteLLM-hybrid chat replies.** A gateway that fronts an Anthropic model while presenting an
  OpenAI chat-completions-shaped reply reports the cache split under Anthropic's own field names
  (`cache_read_input_tokens`, `cache_creation_input_tokens`) alongside the chat dialect's
  `prompt_tokens`, instead of this dialect's usual nested `prompt_tokens_details.cached_tokens`/
  `cache_write_tokens` (Cortex's `inferenceUsage.toNeutral`, which already handled this for its own
  ledger). `usage.Parse`'s chat branch now reads the Anthropic-named fields as a fallback when the
  OpenAI-shaped ones are absent; the OpenAI-shaped field wins when both are on the wire, same
  precedence Cortex's own code uses. This relies on one wire fact, checked against Cortex's own
  code rather than asserted: the hybrid's `prompt_tokens` still carries the TOTAL (fresh + read +
  write), not the fresh count alone the way a plain Anthropic block reports it — Cortex's own
  `inferenceUsage.toNeutral` subtracts both `cache_read_input_tokens` and `cache_creation_input_tokens`
  from `usage.Input` (seeded from `prompt_tokens`) before using the remainder, and its own doc
  comment states the same ("prompt_tokens includes both cache counts on the wire — subtract them to
  get uncached input"). The chat branch also now reads `cache_creation.ephemeral_1h_input_tokens`
  when the hybrid carries it, same as the Responses and output-only branches already did — missed
  in the first pass of this change, caught by offload-review round 1 (both reviewers independently
  flagged the 1h gap and the missing wire-fact citation). The Responses dialect needed no equivalent
  change: its existing `.Exists()` check on `cache_write_tokens` is already stricter than Cortex's
  own `responsesUsage.toNeutral`, which asserts `KindCacheWrite` whenever `input_tokens_details` is
  non-nil regardless of whether the write sub-field itself was on the wire — a host adopting this
  package there picks up a (likely correct) presence-bit tightening, not a regression.
- **The 1h field is validated, not just read.** `cache_creation.ephemeral_1h_input_tokens` must be
  a non-negative whole number or it reads as absent (0), the same as the field not being there at
  all — a quoted `"60"`, a negative count, or a fractional one such as `60.5` is rejected rather
  than coerced or truncated by gjson's own `.Int()` into a figure that was never actually reported.
  Ported from Cortex's own `cacheWrite1h` (`core/parse/inference/anthropic.go`), found missing here
  while adopting this package for Cortex's own usage parsing.
- **`cache_read_input_tokens`/`cache_creation_input_tokens` are validated everywhere `lenientInt`
  reaches them, not only on the chat dialect's litellm-hybrid fallback.** These two field names
  are read on three branches — the chat fallback, the plain-Anthropic branch (`input_tokens`
  present, no details object), and the output-only branch (the `?beta=true` deferred-cache-split
  path) — and all three now go through the same `lenientInt` helper `cacheWrite1h` already used
  for its own type check: a wrong-typed value (a string, a bool, an array, an object, `null`, a
  negative number, a non-integer float, or one past float64's exact-integer range) reads as
  absent, not a reported zero. The first pass of this fix covered only the chat fallback;
  offload-review round 1 found the identical bare-`.Int()` defect still live on the other two
  branches reading the exact same fields, and that `lenientInt` itself had no negative guard,
  which let a negative value inflate `FreshInput` above the prompt/input total it is meant to be
  a subset of — both fixed by making `lenientInt` itself reject a negative, uniformly, rather
  than leaving that guard to each caller. The OpenAI-shaped fields follow the same rule:
  `cacheWriteTokens` (nested and bare `cache_write_tokens`) and the nested `prompt_tokens_details.
  cached_tokens`/`input_tokens_details.cached_tokens` also go through `lenientInt`. A malformed
  value there reads as absent. Where the same branch has a next field in its precedence order,
  that field is read: a malformed nested `cache_write_tokens` falls back to the bare one (both
  dialects), and on the chat branch a malformed `prompt_tokens_details.cached_tokens` falls back
  to `cache_read_input_tokens` and a malformed write to `cache_creation_input_tokens`. The
  Responses `cached_tokens` read has no next field, so it reads as absent.
- **Field presence.** `Tiers.Present` is a `Kind` bitmask naming which of `FreshInput`, `CacheRead`,
  `CacheWrite` and `Output` the wire actually carried a field for, as opposed to a count this
  package reports as a benign zero because that event's dialect did not carry the field at all —
  the same distinction Cortex's own `parsercommon.TokenUsage.Present`/`Kind` keeps, and the reason
  this bitmask exists in the shared package rather than staying Cortex-specific: a caller that
  apportions cost only when a field was actually reported, or that persists this bitmask into a
  billing record, needs the two states told apart. `CacheWrite1h` has no bit of its own — it is a
  subset of `CacheWrite`, never an addition to it, so it rides on `KindCacheWrite`. `Merger.Add`
  unions `Present` across every event added, independent of the value-merge rules above it: once a
  field is observed on the wire, a later event that omits it does not clear the bit — even for
  `FreshInput`, whose VALUE is replaced rather than maxed. This mirrors Cortex's own
  `mergeAnthropicUsageMaxSeen`, which unions `Present` for every sub-field it owns in one place,
  separately from each field's own value-merge rule.
- **Pings** (`proxy/accountant_ping.go`). The proxy refuses a ping that has a zero `Window`, a status that
  is not 2xx, or zero usage. `Ping.At` is the ping's start (`TS − DurationMs`). `Billing` is always
  `BillingAPI`.
- **Manual pings** are priced, but their facts are not stored. The saving of a manual ping is already
  booked on its own row. A stored fact would let the next request credit the same write again
  (#768 B3).
- **Ping facts.** The proxy's own `PingStore` holds them, at most 4096 entries keyed by session and thread. The request
  reads the facts, and after `Compute` it drops them only if their `PingWindow` is the one it read. The
  proxy counts `cg_keepalive_rescue_facts_missing_total` when a request ended a gap with pings but found
  no facts. `host/record` (accountant#150) now holds this store (`record.PingStore`), with the same
  peek-then-drop-on-price rule, but a raised, differently-evicted bound: 10,000 entries, trimmed down to
  9,000 strictly oldest-by-`at`-first once full (`PingStoreMax`/`PingStoreTrimTo`), not this proxy's own
  smaller 4096-entry arbitrary (map-order) eviction. A host adopting `record.PingStore` in place of its
  own bound takes on this new bound and eviction order, not the old 4096/arbitrary one.
- **Shared warmth (R54)** (`proxy/accountant_shared.go`). The proxy keeps the last forwarded `Body` and
  breakpoints of each thread: at most 4096 sessions, at most 64 threads each. The siblings are the other
  threads of the session, inside the TTL and not later than this request. `host/record.SiblingStore`
  (accountant#150) now holds this store, with the same `SharedWarmFrom` call, but a different overall
  bound: `siblingThreadsMax` (64) still caps one session's own threads, oldest first, but the store
  itself is now capped by total entries across every session (`siblingsMax`, 10,000, trimmed to
  `siblingsTrimTo`, 9,000, strictly oldest-by-`at`-first) instead of a 4096-session LRU — the same
  global, age-sorted shape `PingStore` uses, not a per-session use counter. `SiblingStore` also now
  carries what was Cortex-only before: `Enter` (which returns a `SiblingRef` alongside the position),
  `Forget(ref)` and `LowerOneHour(ref)` to correct an entry once a request's own outcome or usage is
  known, each entry's own `ttl`/breakpoint-`TTL`-keyed lifetime (a 1h breakpoint lives an hour
  regardless of a later reader's own, shorter tier — the "own lifetime" rule, previously cortex#1603
  only), same-model filtering (an unknown model on either side still counts, since that can only lower
  a saving), and `Export`/`Import` for a host's own snapshot (dropping an entry already past its
  longest possible lifetime). `SharedWarm` is kept as `Enter` without the reference, for a caller with
  no later correction to make. `Enter`/`SharedWarm` also take a `want bool`: Cortex's own `enter` only
  scans for a live sibling when the thread's keep-alive ping kept its entry alive (its `want`/`pinged`
  parameter) — a thread no ping kept warm gets no `SharedWarm` credit even when a live sibling exists
  (R54). `host/record.SiblingStore.Enter` now carries the same gate; a host that always kept the old,
  ungated behavior passes `want=true` unconditionally. The entry write itself is never gated: it always
  lands, so a later, pinged request on another thread of the same session still sees it as a sibling.
  Through `Recorder.End` the gate changes no booked figure (a request with no ping facts never reaches
  the `Compute` rescue that would read the credit), only the `shared_warm` telemetry attribute and
  parity with Cortex's own `enter`. `record.Recorder.End`'s own `EndRecord` carries the `Thread` and
  `Facts` it gave `Request.EndRequest` (`Facts.SharedWarm` already resolved from `Enter`), so a host
  whose own usage disproves a fact `End` guessed — the `SiblingStore` case is a `SharedWarm` credit
  the response's usage shows was wrong — can correct `EntryFacts` directly: call
  `req.EndRequest(rec.Thread, rec.Forwarded, rec.Breakpoints, correctedFacts)` again before `Compute`
  runs. `EndRequest` is safe to call again this way, provided the host calls `Add` for every reported
  operation before the first `EndRequest` and not again before the second: with the same ops reported
  both times, the second call's active-operation bookkeeping is unchanged, so nothing is counted
  twice — only the facts, and so what `Compute` prices, change. `rec.Sibling` is this request's OWN
  entry in the store (what `Enter` just registered it as, for a later sibling to match against), not
  the other thread's entry that earned the wrong `SharedWarm` here — `Compute` never reads the store,
  so a `SharedWarm` correction alone needs no call to `Forget`/`LowerOneHour`. Call
  `Siblings.Forget(rec.Sibling)` or `Siblings.LowerOneHour(rec.Sibling)` only when this request's own
  usage also disproves what ITS OWN entry promises a later sibling; the OTHER thread's stale entry,
  the one whose `SharedWarm` credit is being corrected here, is fixed through that thread's own
  `EndRecord.Sibling`, from its own `End` call, not this one's.
- **Billed lifetime** (`proxy/accountant_wire.go`, `proxy/accountant_tier.go`). `EntryFacts` starts as
  `TTL` 5m and `LifetimeUnknown`. `apply.CacheLifetime` (the cold gate's rule) sets `LifetimeExact` or
  `LifetimeMinimum` when it knows the provider. The provider-to-lifetime table itself (Anthropic's two
  tiers, OpenAI's GPT-5.6+ minimum) now also lives in `host/providerfacts` (`For`, accountant#150): a
  plain, bifrost-free copy with the same rows, so a new host can call it directly. Neither host's
  production path calls it yet: context-guru's `acadapter.For` wraps `providerfacts.For` but the proxy
  still calls `apply.CacheLifetime`, and Cortex's `core/accounting/facts` carries its own copy.
  They were checked against `host/providerfacts.For` once, during accountant#150's own PR: 3,048
  composed cases, through `accrec.EntryFacts` and `facts.For` (not the lower-level helpers), all agreed.
  No test in this repo keeps them in agreement; a future edit to one copy can still drift from the
  others. One of those 3,048 checks looked like a disagreement and was not: `apply.CacheLifetime` alone
  returns a bare `0` duration for the OpenAI-unknown row, but its caller `accrec.EntryFacts` has no
  switch case for that row, so the proxy's real `EntryFacts.TTL` keeps its 5m starting value regardless.
  With `LifetimeExact`, `TTL` is 1h only when every breakpoint asks for 1h. When the usage shows that a
  1h ask was billed as
  5m, the proxy calls `LowerTTL(5m)` before `Compute` (#919). A store of at most 8192 entries remembers
  each thread's billed tier (#1078); `host/record.TierStore` (accountant#150) now holds that store, keyed
  with `record.PingKey` like the ping store. `TierStore` originally kept the proxy's own 8192 bound and
  whole-map reset when full and a new key arrives (not LRU); a later fix raised it to 10,000 entries,
  trimmed to 9,000 strictly oldest-`at`-first once full, the same shape as `PingStore`'s own fix — a
  thread that loses its entry under the trim still meets the asked tier on its next read-only turn
  (the pre-existing behavior this store already documented for the reset case), but the trim no longer
  forgets every other thread's tier at once to make room for one new key. `host/record.BilledTTL` and `Recorder.LowerTTL` hold the rule that reads it (they take the cache-write
  and 1h-write tokens, no host split). The rule is `accountant.HeadLifetimeOneHour` (added for cortex#2259;
  `accrec.BilledTTL` calls it too, as `keepalive.HeadLifetimeOneHour` before the move):
  1. A response that wrote to the cache bills its HEAD at the tier of the HEAD's breakpoint: 1h as soon as
     any of the write is 1h (`CacheWrite1h > 0`), not only when all of it is (`CacheWrite1h` = `CacheWrite`;
     that stricter test is `keepalive.BilledOneHour`, a different, same-named function the library does not
     export, used only for dashboard reporting — check 8 still refuses a `CacheWrite1h` larger than
     `CacheWrite`, which is a different check). A write is sequential: breakpoints apply from the start of
     the context, so a write that mixes a 1h breakpoint with a 5m one still has a 1h head, the part the next
     request reads first. The thread remembers that tier. This step needs a host that fills `CacheWrite1h`
     from the bill. For a host that never fills it, every write looks like 5m.
  2. A response that wrote nothing keeps the thread's last billed tier. Without this step, the read-only turn
     after a downgraded write is priced at 1h again, and a `rescue` on it is too high.
  3. A thread with no write yet keeps the asked tier.
  4. A write whose own ask is already at or below the 5-minute tier still teaches step 2's memory the
     tier its HEAD billed (`CacheWrite1h > 0`, step 1's own write-side test), even though there is no
     1-hour TTL to lower on this turn: the entry TTL is 5m whenever any breakpoint of the write asked
     for 5m, not only when every one did, so a mixed write (a 1h head, a 5m tail) can have a 5m entry
     TTL and still bill its head at 1h. Before accountant#234's fix, `BilledTTL` returned early in this
     case without a `Tiers.Set` call at all, so a later 1h-ask read-only turn on the same thread kept
     reading a stale tier from an earlier write, instead of the tier the thread's last write actually
     billed.

  **Cortex** applies the same rule in `Host.Compute` (`core/accounting/host.go`, `billedOneHour`, cortex#2142).
  It keeps the tier in its per-thread `threadBilling` entry, with the 10,000-thread bound, and counts each
  lowered request in `llm.cache.ttl_downgrades`. `billedOneHour` copied the stricter, wrong test above a
  mixed write for a time (cortex#2259): it lowered a 1h head to 5m where this rule keeps it. Fixed in
  rossoctl/cortex#2260, which switched it to this section's rule. Neither host saves the tier in a snapshot.
- **The shared stores (`host/record`, accountant#150).** `host/record` now holds the three stores above as
  one package: `record.PingStore`, `record.SiblingStore` and `record.TierStore`. The code moved from
  context-guru's own copy, unchanged in bound and eviction — except `PingStore` and `TierStore`, whose
  bound and eviction a later fix raised to 10,000 entries, trimmed to 9,000 strictly oldest-`at`-first,
  instead of context-guru's own smaller (4096 and 8192, respectively) unbounded-by-age eviction
  (`PingStore`'s arbitrary map-order pick, one entry per `Put`; `TierStore`'s whole-map reset, all at
  once). The stores stay key-agnostic: `PingStore` and
  `TierStore` take a plain string key, and `record.PingKey(session, threadID)` gives the one format both
  expect (session and thread joined by a NUL byte). The host still maps its own primary-thread name onto
  the library's first thread ("main") and passes the mapped id to `PingKey`: that mapping depends on the
  host's own thread ids, so it stays with the host. For **Cortex this is a shared concept, not a drop-in
  dedup.** Cortex keeps its own equivalents (`core/accounting/ping.go`, `sibling.go`, and the
  `threadBilling` store in `host.go`). Cortex's own ping bound (10,000 entries, trimmed to 9,000 by age)
  now matches `record.PingStore`'s. `record.SiblingStore` now also carries the "own lifetime" 1h TTL and
  the ref-based `Forget`/`LowerOneHour` correction that were Cortex-only before (cortex#1603) — a host's
  snapshot of the siblings is still its own concern (`Export`/`Import` give the wire shape, saving the
  file is the host's). `threadBilling` stays entirely host-specific: it conflates a ping credential
  (no shared-package equivalent) with the last-billed-tier bit `record.TierStore` is, in one map with
  one trim, and needs its own split before any part of it can move. **context-guru has switched the
  stores:** its `accrec` package now aliases `record.PingStore`, `record.TierStore` and
  `record.SiblingStore` (so the proxy's own copies are gone), and `accrec`'s snapshot calls
  `SiblingStore.Export`/`Import` with `record.SiblingWire`. **Cortex has not:** it still runs
  `core/accounting/ping.go`, `sibling.go` and the `threadBilling` store. Neither host's `Recorder`
  itself has switched to `record.Recorder` yet (W6.1).
- **Compaction (R55).** `RequestMeta.Compaction` is `CompactionUnknown` after a compaction that the
  proxy found by phrase match. Otherwise it is empty (`proxy/agentcompaction.go`).
- **Billing.** The proxy sets `Billing{Mode: BillingAPI}` on every request. It does not tell a
  subscription from an API key. Cortex must set it from the credential and the request's
  destination by the rule in design §7.1, using the library's `accountant.NewBillingClassifier`
  and its `Classify` (or `accountant.BillingFrom`, when only the headers are available). Cortex may
  add its own `BillingRule`s -- for example for Copilot or a coding plan, which accountant's fixed
  list does not cover -- and they run before accountant's fixed list. The proxy itself still
  hard-codes `BillingAPI` until it adopts the classifier too (tracked in Cortex's own
  `docs/accounting-differences.json`).

### W6.7 Metrics

**The call.** For metrics a host calls `github.com/rossoctl/accountant/metrics`
([metrics.md](metrics/metrics.md)) -- a separate module from `accountant/host`. The context-guru proxy's
own wiring, which a new host can follow:

- `acmetrics.New(meter, pricer, WithComponents(...))`. The pricer maps each tier to the
  `modelinfo` rate. An unknown model returns an estimated zero (`proxy/metricsink.go`).
- `Observer.Observe` after each `Compute`, with a panic recovery. Also for each priced ping, with an
  empty `RequestID`.
- The OTel push runs only with `--dashboard` and `--metrics-push-url` (`proxyapp/metricspush.go`).

### W6.8 Saving and restoring the state

**The call.** `host/snapshot` (accountant#150) holds the shared file I/O both hosts wrote on their own
(`proxy/accountant_state.go`, `core/accounting/snapshot.go`): a host calls `snapshot.Save`,
`snapshot.Load`, `snapshot.Keep` and `Payload.Age` instead of writing save/restore again. W5.3
("Restart") says why a host saves at all: without a save, every restart drops the active changes of
every live thread. Neither host has switched the file I/O to `host/snapshot` yet (context-guru's own
snapshot does already call `SiblingStore.Export`/`Import` from `host/record`, W6.6, but still writes the
file itself).

What the package holds:

- **`snapshot.Payload`** carries `SavedAt time.Time`, the opaque library blob `State []byte`
  (`accountant.Trackers.Snapshot`'s output), an optional host-defined `Format int`, and
  `Extra map[string]json.RawMessage` for any further opaque payload a host keeps beside the state.
  The proxy's extra is its thinking-count table; the Cortex extra is its sibling-store export. The
  package reads neither: the host marshals and unmarshals its own.
- **`snapshot.Save(path, Payload)`** writes atomically: `MkdirAll`, a temp file in the same
  directory, `Write`, `Sync`, `Close`, `Chmod(0600)`, then `Rename`. A crash before the rename leaves
  the previous file untouched. This is the pattern both hosts already share.
- **`snapshot.Load(path)`** reads it back and removes a temp file a crash left beside `path`
  (the proxy's `removeStaleTemps`), but only one older than `staleTempAge` (1 minute): a save's own
  temp never lives that long, so this bound never deletes an in-progress save's temp file, whatever
  else it might be. `Load` is safe to call while a `Save` or a `Keep` is running on the same path,
  not only at startup. It returns the error as-is, so a host tells a first start from a real failure
  with `errors.Is(err, fs.ErrNotExist)`.
- **`Payload.Age(now)`** gives the age from the embedded `SavedAt`, **not** the file's mtime. This is
  the one place the proxy's design was wrong: an mtime age is corrupted by a copy, a backup or a
  restore (filed as context-guru#1618). Cortex already uses an embedded timestamp; the shared package
  takes Cortex's design. The proxy also had no `MkdirAll`, so its first save failed without the
  directory (context-guru#1617); the shared `Save` always does `MkdirAll`.
- **`snapshot.Keep(ctx, path, period, build)`** is the one-goroutine periodic saver; `period` must be
  positive. On each tick it calls `build`, which returns the payload and whether anything changed. If
  nothing changed, `Keep` skips the write, but still calls `build` every tick -- the saving comes from
  the host's own cheap dirty check inside `build`, not from `Keep` skipping it (Cortex's `dirty` flag;
  the proxy's byte-dedup is a weaker form that still marshals). On `ctx` cancellation `Keep` does one
  final save regardless of the dirty bit, and returns that save's own error, so a host's shutdown path
  can act on a failure there.

What stays with the host, by one decision each:

- **The max age.** No provider cache outlives the longest TTL, so a host refuses a too-old file. The
  exact limit, and whether a part of the payload survives past it (the proxy keeps its thinking counts
  for 24h after the snapshot's 1h), is a host rule. `Load` returns the age; the host decides. W5.3
  warns against copying the proxy's 1h limit without a reason.
- **Any version or hash gate.** `Trackers.Restore` already rejects a blob whose internal version it
  does not know, so `Payload.Format` is only for the host's own payload format -- the proxy's
  body-hash scheme, which it bumps by hand (`cgStateVersion`, W6.3). The package round-trips `Format`
  and never reads it; a host with no such gate leaves it zero.
- **Any size bound.** Cortex caps the file at 20 MiB and trims the oldest entries first. Trimming
  means understanding the payload's internal shape, which the generic package does not have, so a host
  that needs a cap trims its own blobs before it builds the `Payload`. The package stays small and
  truly opaque.

### W6.9 Event facts: the shared builder, the error kind and the provider error class

**The calls.** A host does not map its own timing, route, status and errors to `events.HostFacts` by
hand. It calls these:

- **Builder:** `events.BuildHostFacts(route, resp, timing)` fills identity, route, timing and response.
  `events.TimingFromPoints` and `events.ResponseFromInput` give the two parts alone.
- **Error kind:** `events.ErrorKind(status, failure)` gives `resp.error_kind`. `events.FailureOf(err,
  clientGone)` classifies a Go transport error into a `Failure`. `ResponseFromInput` calls `ErrorKind`, so
  a host that sets `ResponseInput.Failure` always gets the field.
- **Provider error class:** `providerfacts.ClassifyProviderError(status, body)` (`host/providerfacts`)
  reads a 4xx error body into a fixed class and its numbers. It never keeps the message text.
  `events.ErrorClass(pe.Type, pe.Class, pe.PromptTokens, pe.MaxTokens, pe.Limit)` maps that result to
  the `resp.error.*` and `call.error.*` facts (`*events.ErrorClassFacts`). The host makes this call,
  because `host` and `events` may not import each other. A host does not copy the mapping.

**What the host still decides.**

1. Map each of its own errors to one `events.Failure`. Examples:
   - A gate refusal is `FailureDenied`.
   - A body read limit or an internal error of the host is `FailureProxy`.
   - A host error kind with no generic class (for example a refused upgrade) becomes "other": the host
     passes it as is. It never stays `FailureNone` when the host writes an error status itself, because
     a status of 400 or above with `FailureNone` reads as `upstream_error` (§10.1 of `events.md`, rule 4).
   - `FailureNone` is only for a request that the host forwarded, and whose status the upstream gave.
2. Measure the timing points. If the host reads the whole body before its clock starts, set
   `LastRequestByte` to `Start`.
3. Set every field the builder does not set. The builder sets only these:
   - identity: `TenantHash` and `ProjectHash`;
   - route: `ClientName`, `ClientVersion`, `Provider` and `ModelRequested`;
   - timing: the §6.4 durations from the points;
   - response: `Status`, `ErrorKind`, `StopReason` and `SSEBuffered`.

   All other `HostFacts` fields stay with the host. Examples: `identity.user_hash`, `workload_hash`,
   `thread.turn`, `route.dialect`, `route.host_hash`, `model.context_window`, `params.*`, `resp.bytes`,
   `resp.blk.*`, `resp.tool_use_by`, the `limit.*` group, the trigger, the tool declarations, the cache
   and ops host facts, the plugins, the structure, the cost, `time.tz_offset_min` and
   `time.cg_engine_ms`.

**Why.** Each host had its own copy of this mapping. One copy never set `resp.error_kind`, so its failed
requests had no error kind. One shared rule gives the same field for the same failure on every host.

### W6.10 Late host calls: the price and the call event

A **late call** is a model call that the host makes after the operations of its request were sealed. It is
held until the response, runs in the background, or retries after an upstream error. It is in no request's
`acct.ops`. Its `accountant.call` event is its only event record (events.md §6.15).

**The calls.** For each late call, the host makes these calls, in this order:

1. `price := accountant.CallCost(accountant.CallPriceInput{Call: call, Model: reqModel, At: reqAt, Endpoint: ep}, pricer)`. `reqAt` and `ep` are the parent request's `At` and endpoint, so the call gets the same rates as an inline call.
   - `pricer` is the host's `SizedPricer`, the one it gives `accountant.Figure`.
   - `ep` is the value the parent request gives `FigureInput.Endpoint`.
2. `c := events.BuildLateCall(events.LateCall{...})`, with:
   - `Cost: price.Cost()` and `Currency`, the unit of the host's rates;
   - the ids: `Session`, `Thread`, `ID`, `ParentRequestID`;
   - the host fields: `Reason`, `Component`, `Purpose`, `Status`, `Failure`, `Error`, `LatencyMs`.
3. `emitter.Call(c)`.

For an inline call (a spend operation of the request), the host sets `CallFacts.Cost =
events.CallCostOf(call, accountant.CallCost(...).Cost(), currency)` and `CallFacts.ID` to the call's id. Then
the two forms of one call have the same cost and the same `call.id` (events.md §6.15.2).

**What the host still decides.**

1. When a call runs, and whether it is late. The scheduling, the goroutine and the retry stay with the host.
2. Its own reason values. Declare each one in `Names.Enums["call.reason"]` (for example `deferred`,
   `retry_after_error`). A value that is not declared is sent as `other`.
3. Its own ledger, metrics and session store. `CallCost` gives the price. The host books it where it books
   other spend. The shared code books nothing.
4. The unit of its rates (`usd`, `credits` or `other`). The accountant knows no currency.
5. Where `Failure` comes from: `events.FailureOf(err, false)` for a Go error of the call, and
   `events.ErrorClass(...)` of `providerfacts.ClassifyProviderError(status, body)` for `Error` on a 4xx.

**How each host priced a call before.** Three rules priced the same call, so the same usage could get three
costs:

| Host | Path | Rule |
|---|---|---|
| Cortex | `core/accounting` `CallUSDCurrency` (ledger `spendRecord`, `bookDetached`) | Its own `TierUSD` over a `pricing.Resolver`, at the call's model, host and prompt size. `CostUSD` wins when the response states one. |
| context-guru | `accrec.BuildCostFacts` (in `CallOps`, branch of #1845) | `accountant.RequestCost`: the stored-bill form, in which a 1-hour write pays the 5-minute rate plus the premium. |
| context-guru | `takeDeferredUsage` dashboard row | `components.TokenRates.Cost`, with no 1-hour tier. |
| both | `accountant.Figure`, `CallUSD` of an inline spend | Each tier at its own rate, at the call's own model and size. |

`CallCost` is the `Figure` rule, and `Figure` now reads the same per-tier products (`priceCall`). So the
price of an inline spend in the request figure and the price of a late call agree to the bit.

**Why.**

- One rule on all hosts. The two analyses of context-guru#1844 disagreed because a late call had no event, and
  each host priced its calls its own way.
- `CallCost` is in the root module, not in `host/` or `events/`. It must share code with `Figure`, which is
  internal to the root. The nested modules require the root at a fixed version, so they take a plain
  `*float64`, not the new `CallPrice` type. `events.BuildLateCall` and `events.CallCostOf` use only root names
  that the current `events` require already has.
- `BuildLateCall` sets `call.detached` to true and derives `call.outcome`, `call.error_kind` and the absent
  fields (E4) from the facts. A host passes facts, never a field value it computed.

## W7. Recording and totals

### W7.1 From `Result` to `event.Saving`

`settle` calls `accountant.Compute` once for each request, over the in-process `RequestOps`/`Operation`
list (R20): that list is never recorded. `settle` prices `Saved` and `Caused` with its
`pricing.Resolver`, at the same model and long-context tier as the request itself, then discards
the context operations and writes one `event.Saving` for each (context operator, component) — the only form that
reaches the session store, `:9094`, and the archive.

A cache effect (`Result.CacheEffects`, design §4.4) is not an operation and has no `Operator`. `settle`
settles it by its `Kind`. A `break` with a `ChangeID` goes to the operator of the `rewrite` or `setting`
with the same `ChangeID` in the result, reported or active. A `rescue` goes to the keeper, by its window.
A `ttlPremium` and a `ttlRescue` go to the head entry named by their `ChangeID`. A `ttlPremium` with no `headttl:` ChangeID is the 5m to 1h upgrade of a host's 1h breakpoint; it has the `ChangeID` of the reported operation that covers the breakpoint, or none, and the host books it with that operation, or as unattributed. A `break` with no
`ChangeID` goes to `Event.UnattributedBreakUSD`. A `markPremium` (the write premium of a breakpoint the host added) goes to the operator of the `rewrite` with the same `ChangeID`, and with none to the host's own account for the mark. It is a cost only. A `markPayback` is its return: it goes to the same operator or account, and it is a saving.

A `break` cache effect has both sides (design §6.3): `Saved.CacheRead` is the read that did not happen,
and `Caused.CacheWrite5m` is the write that happened instead. They are one fact, the rate
difference. So `settle` prices a break as **one net cost**, `Caused` priced minus `Saved` priced,
and puts it in `PenaltyUSD`. It never adds a break's `Saved` to `USD`, which would inflate the
saving by the read.

| `event.Saving` field | Source |
|---|---|
| `Component` | the context operator name, for example `context-guru.mask` (the existing field; `Saving.Operator` below is the same dotted name, kept as its own field so a reader can group by its first part) |
| `TokensAvoided` | kept for the display that reads it today: the bytes the operator removed (`SizeBefore.Bytes − SizeAfter.Bytes`), converted by the request's ratio (design §4.2 rule 7), always `Estimated`. The library does not return it; `settle` computes it. It is a size, not a price, and not the cross-tier total that R52 forbids: `USD` is the price |
| `USD` | `Saved` of the content changes and rescues, priced |
| `PenaltyUSD` | `Caused` of the content changes, priced, plus the net cost of each attributed break |
| `Tier` | the tier with the largest `Saved` |
| `Projected` | `DryRun` (the existing field: "would have saved", never in a total) |
| `Estimated` | any context operation `Estimated` |
| `OpsVersion` (new, additive) | `Result.Version`, the version of the `accountant` rules (R46) |

New fields, all additive (the ledger rule is "add, never rename"):

| Field | Where | Why |
|---|---|---|
| `Saving.Operator` | event and ledger | group `context-guru.*` in the per-plugin breakdown |
| `Saving.Changes []ChangeSaving` | event only | `{changeId, savedUSD, causedUSD}`, for totals and payback for each change. Not in the ledger, which keys by minute. |
| `Event.UnattributedBreakUSD` | event | client edits and expired caches. Shown, never charged to a plugin. |
| `Event.InteractionUSD` | event | the interaction on a rescued request (§6.2). Counted in the session total, never charged to a plugin. |
| `Saving.Thread`, `ChangeSaving.Thread` | event and ledger | sum for each thread; a subagent's saving is separate from the main thread's |
| `Saving.Basis` | event and ledger | `usd`, `subscriptionEquivalent` or `unknown` (design §7.1). Only `usd` goes in a money total. |
| `Event.Spends []SpendRecord` | event only | `{changeId, thread, costUSD, basis}`: one for each `spend` context operation of the request, priced from its `Call.Usage`. `basis` follows the same rule as `Saving.Basis`, so a ping on a subscription is not counted as money. A ping is its own `RequestOps`, so its event holds one record. |

`TotalAvoidedUSD` does not change: `max(0, USD − PenaltyUSD)` for each saving, floored at zero.

**No single token total** ([R52](spec.md#r52)). This is also the rule of tool-prune (cortex#952, `usage.go`). Tokens appear for each tier, and dollars appear in a total (W7.2).

**Zero is not "no data".** A request whose agent has no changes records an explicit `Saving` with
zero, or no `Saving` and a reason. A field that is absent must mean "not measured", never zero.
`event.Saving` fields that carry `omitempty` today do not meet this: a true zero is absent on the wire.
The display layer must be able to tell the two apart (open: W7.4).
That floor applies to the existing ledger total only. The totals of W7.2 are signed and are folded
from the recorded events, so a window that cost more than it saved shows as negative.

**Size.** `Saving.Changes` is already small per request — one `ChangeSaving` per change touched,
not per context operation — but a request can still touch many changes (a `coref` batch cut, a wide
`mask`/`cmdfilter` pass). So `Saving.Changes` has a size limit, with aggregation above it:

```go
// Aggregate replaces entries past the limit. One bucket per key, so a thread/session total is
// still exact; only each individual change's own cross-request total is lost for entries folded
// in here.
type Aggregate struct {
    Limit   int
    Dropped int // ChangeSaving entries folded into Entries
    Entries []AggregateEntry
}

type AggregateEntry struct {
    Operator            string
    SavedUSD, CausedUSD float64 // summed
}
```

### W7.2 Totals for each change across requests

A total for one `changeId` is a fold over the session's events: add `Changes[i]` where the
`changeId` matches. The session archive holds each request's event for the whole session, so agentop
can compute the fold when it opens a session. There is no ledger column for each change.

Without an archive (a cluster sidecar), totals for each change cover only the events in memory. The
per-request savings and the ledger totals are correct either way.

**Totals for a session and for a thread.** `Saving.Thread`/`ChangeSaving.Thread` carry the thread
(W7.1), so the same fold over recorded events gives:

| Total | Sum of |
|---|---|
| A change | `ChangeSaving`s with one `changeId` in one thread |
| A thread | every `Saving` of one `Thread`, plus its `Event.Spends` and `Event.InteractionUSD` |
| A session | every thread of the session |
| A subagent | the threads whose `Parent` chain leads to the main thread, one at a time |

A `spend` is shown beside the savings, never inside a `Saving`, as today. A keep-alive window's or a summary's net total joins its `SpendRecord`s and its `ChangeSaving`s by `changeId` when the fold is read; no stored field holds the net.

### W7.3 The context-guru proxy

The proxy computes its dollar savings from `accountant.Compute`. This is built (checked at `b87af32`):

1. The engine returns the request's context operations in `apply.Result.Ops` (migration step 3).
2. The proxy adds its own operations for the request envelope (W6.4).
3. The proxy calls `BeginRequest`, `Add` for each context operation, and `EndRequest` with the
   thread from `apply.Result.Thread`. It does this in a goroutine, off the request path (W6.2).
4. After the response, the proxy calls `request.Compute(usage)`, which finds the cache effects itself (one
   call; there is no separate comparison step). `Compute` stores the new `ThreadState`. The proxy does not
   call `Preview`.
5. `dash.Event.AccountantFigure` converts the result to dollars with `internal/modelinfo.Price` for the
   request's model (`dash/accountant_price.go`). `dash.Event.PriceMode` then accepts the figure, or
   falls back to the proxy's own rules (`uniqueRate`, `repeatRate`) and logs the reason (W6.5).
6. The dashboard reads `ComponentSavedUSD` for each component, `BaselineCostUSD` (`CostUSD` plus the
   library's delta), `KeepAliveSavedUSD` (rescues), `DeferNetUSD`
   (tool deferral), `AccTokens` (tokens per tier) and `EstimatedSavedUSD` (W6.5).

The keep-alive saving is a cache effect now (§4.4), found by the library, so the proxy
prices it through `accountant.Compute` too. Its old rule (`keepaliveSavedUSD`)
and `baselineDeltaUSD` are removed. `uniqueRate` and `repeatRate` stay, as the fallback when the proxy
does not accept the library's figure.

**Not built in the proxy:** the shadow step (step 5) is over, so no shadow switch exists.
`accountant_shadow.go` only logs fallbacks. `dash.Recorder` still uses its own `TailChanged` rule. It does
not read `Result.Boundary` or `Result.Phase` (step 6).

**Agreement between hosts.** For the same request, `accountant.Compute` returns the same tokens for each
tier in both hosts. The dollars are equal only when the two rate tables are equal (§1). The test
cases use one fixed rate table, so they can compare dollars (testing §10.2). A drift between the tables —
a model priced in one and not the other — shows as a dollar difference on identical tokens, which
the cross-host comparison test (W9 step 8) reports. The totals also differ on a rescued request, because
the proxy does not book `Result.Interaction` (W6.5).

### W7.4 Comparison with the tool-prune accounting (cortex#952)

cortex#952 delivered the savings of tool-prune. The roll-up (rossoctl#2649) asks that the context-guru
accounting match it and not diverge. This is how the two compare.

| Point | tool-prune today (#952, #1050) | This design |
|---|---|---|
| Where the avoided cost lives | `Counts.AvoidedMicros`, a column **beside** spend, never inside it | `event.Saving`, beside `Event.Spends`. A `spend` is never inside a saving (W7.1) |
| Counterfactual and spend | Kept apart by construction. A test, `TestAggregator_TotalsAreInvariantToAvoidedCost`, holds that line | The same rule. The test must also cover savings that come from `Compute` |
| Applied or projected | Applied savings only. A projected (observe-mode) saving is excluded | The same: `DryRun` is never counted in totals (R12) |
| Gross or net | Gross. Nothing subtracts the cache re-warm a list change costs | **Different.** Net of the cache break, because `PenaltyUSD` and the cache effects are priced. The floor at zero in `TotalAvoidedUSD` stays |
| Unit | Dollars only (micros), no tokens total | Tokens for each tier from the library, dollars in the host. No single token total |
| Cache effects | Not double-counted, because avoided rides beside the measured cost | Counted once: `Compute` keeps the cache break apart from the content change (R23, R31) |
| Per agent | Folds into every marginal, `byAgent` included | Same, through `Saving.Operator` and `Saving.Thread` (W7.1) |
| Zero or no data | `avoidedMicros` is `omitempty`, so a true zero is absent. This is a known deviation | Open. See W7.1 and the decision below |
| Per session | Computed from the events, not the ledger (the ledger has no session key) | The same fold over events (W7.2) |

**What changes for the tool-prune figure.** At migration step 9 (W9) tool-prune is one of the context
operators. Its figure then comes from `Compute` and is net of the cache break. So the number for the same
request goes down, and the difference is the re-warm cost that #1050 documents as not subtracted. This
is one of the expected differences at step 9.

**Decision needed.** Does `AvoidedMicros` stay as the column that the display reads, with `Compute`
as its source? Or does `event.Saving` replace it? Keeping the column keeps every consumer working
(the `SAVED` column, the spend strip, the drawer). The recommendation is to keep it, and to fix the
`omitempty` gap at the same time.

### W7.5 The endpoint in `RequestContext` (accountant#150, phase 4)

`SizedPricer.PriceAt` takes an `accountant.RequestContext` (prompt size plus endpoint), not a bare
`promptTokens int64`. Every pricing input struct (`FigureInput`, `RemovalInput`, `PingInput`, `MissInput`,
`RequestCostInput`) and `metrics.Observation` gained an `Endpoint string` field that the library passes
through as `RequestContext.Endpoint`. A zero-value `RequestContext{PromptTokens: N}` with an empty
`Endpoint` prices exactly as before, so a host that sets no endpoint is unchanged. This is a MINOR
breaking change of the root module (pre-1.0).

Each host adopts it on its own PR (not in the accountant PR that makes the change):

**Cortex** has a `boundPricer` (`core/accounting/metrics.go`) because its real rate table is keyed by
endpoint, not model alone. `boundPricer` mutates shared fields (`request`, `byModel`) just before each
`Observe`, serialized under `Sink.mu` only so a concurrent call does not read the wrong binding. Its
adoption PR:

1. Delete `boundPricer`.
2. Set `metrics.Observation.Endpoint` (or `FigureInput.Endpoint` on the direct `Figure` path) to the
   request's endpoint, and set `PromptTokens`/the prompt total as before.
3. Make the host `SizedPricer` read `req.Endpoint` to pick the endpoint rate, instead of the mutated
   bound field.
4. Drop the serialization that existed **only** for pricer-binding correctness. Other reasons for a lock
   may remain; that is the host's call, not the accountant's.

**context-guru** has no endpoint dimension; its pricer (`internal/modelinfo/rateat.go`: `Rates`,
`OnePrice`, `FlatRates`) implements `SizedPricer` directly. Its adoption PR only updates the three
`PriceAt` signatures to accept `accountant.RequestContext` and read `req.PromptTokens`; it ignores
`req.Endpoint`. No behavior change.

Both hosts also bump their pinned `accountant`/`accountant/metrics` version in the same PR (phase 5/6).

### W7.6 The cache hooks on the shared `Sink` (accountant#150, phase 4)

`metrics.Sink` gained two hooks and the three `cache.*` instruments they book (`llm.cache.misses`,
`llm.cache.miss_cost_usd`, `llm.cache.ttl_downgrades`), so a host no longer creates or books them
itself:

- `Sink.ObserveMiss(cause string, mode accountant.BillingMode, in accountant.MissInput)` — counts a
  miss by `cause` and `model`, and (for `BillingAPI`) prices the write-vs-read premium with
  `accountant.MissCost`.
- `Sink.CountTTLDowngrade(model string)` — counts a 1h-asked, 5m-billed request by `model`.

Both are additive and opt-in. A host that never calls them books nothing, so no existing figure moves.
The generic counting and pricing shape moves to the library; the host keeps the host-specific
detection (the `cause` string, the downgrade decision), the same split as `record.TierStore` (W6.6, and
`accountant/host/doc.go`). Each host adopts it on its own PR, not in the accountant PR:

**Cortex** (`core/accounting/metrics.go`) today creates `llm.cache.misses`, `llm.cache.miss_cost_usd`
and `llm.cache.ttl_downgrades` in `NewSink`, books the first two in `observeInferenceMetrics`, and has a
`Sink.CountTTLDowngrade` helper and a `missPremiumUSD` method. Its adoption PR:

1. Delete the three `cache.*` instrument fields and their creation in `NewSink`, and delete
   `missPremiumUSD`.
2. In `observeInferenceMetrics`, where `u.CacheRead == 0`, call `s.sink.ObserveMiss(cause, meta.Billing.Mode, in)`
   on the shared `acmetrics.Sink` instead of booking `cacheMisses`/`cacheMissCostUSD` directly. Build
   `in` as `accountant.MissInput{Model: meta.Model, At: meta.At, Prefix: u.CacheWrite, HeadTokens:
   u.CacheWrite1h, HeadAlive: false, PromptTokens: int64(promptTotal), Endpoint: endpoint}`. That
   `Prefix`/`HeadTokens`/`HeadAlive: false` mapping makes `accountant.MissCost` give the same dollars as
   the old `missPremiumUSD` (`w5 x (write5m - read) + w1h x (write1h - read)`); the shared hook's test
   `TestObserveMissMatchesTheHandWrittenPremium` proves the equivalence.
3. Keep `missCause` (its `res.Phase`/`firstOnThread`/ChangeID-prefix detection) unchanged: pass its
   result as `cause`.
4. Replace the body of `Sink.CountTTLDowngrade` with a call to the shared `acmetrics.Sink.CountTTLDowngrade`.
   Keep the `billedOneHour`/`LowerTTL` detection at `core/accounting/host.go` unchanged.
5. Note two semantic edges, both in `accountant.MissCost`'s favor (it fails closed, the old code did
   not). First, the old `missPremiumUSD` floors each tier term at 0 independently; `MissCost` returns an
   unpriced-and-estimated 0 for the WHOLE premium if a write rate the cost actually needs is `<= 0` (a
   free 5m write with a paid 1h write and tokens in both tiers, or the reverse), so either shape would
   book $0 where the old code booked a one-tier figure. No Cortex rate table has either shape, so this
   changes no real
   figure; confirm against the live rate table before merge. Second, `ObserveMiss` itself books no
   premium at all when `MissCost` marks it estimated (a fallback rate): the `cache.*` family has no
   estimated-cost counter to flag a guessed dollar with, so it drops the money rather than book one
   unmarked, unlike the old `missPremiumUSD`, which booked a guessed dollar same as an exact one.
6. Cortex also gates `miss_cost_usd` on currency (`pricing.UnitOf == ""`). The shared hook has no
   currency concept (it is generic). Keep that gate host-side: call `ObserveMiss` with
   `mode = BillingUnknown` (or skip the premium another way) for a non-USD endpoint, so the count still
   books but no non-USD dollar enters the USD counter.

**context-guru** has its own separate miss implementation (`proxy/inferencemetrics.go`), with a richer,
differently-sourced cause set, and **no** `ttl_downgrades` metric at all. Its adoption PR replaces its
own `llm.cache.misses`/`miss_cost_usd` instrument creation and booking with `ObserveMiss`, passing its
own cause string, and adopts `CountTTLDowngrade` as **net-new** observability (it detects/applies the
downgrade at `proxy/accountant_wire.go` but never emitted a metric for it). This is a migration for the
miss metric and a pure addition for the downgrade metric.

## W9. Migration

Each step merges alone and leaves the totals correct.

| Step | Repo | Change | Verification | Status (2026-11-17) |
|---|---|---|---|---|
| 1 | context-guru | **Make the test-case list** (testing §10), with the current computation. No `accountant` code yet. | The list is reviewed. Each `differs` entry cites a spec section. Each `notCovered` entry is in design §11. | Done |
| 2 | accountant (first in context-guru, then moved to its own repository, design Q7) | Create the `accountant` module: types, `Trackers`, `Compute` and `ComputeStandalone` (with the comparison inside them, not public), `NewBody`, checks. No callers. | Every case in the list passes (testing §10.4). | Done |
| 3 | context-guru | The engine builds `[]accountant.Operation` from `Trace` and the reports, and returns them in `apply.Result.Ops` with `apply.Result.Thread`. Marker and apply-only changes are built by `apply` (§4.2 rule 8). **This is new work for each change, not a read of existing fields.** The frozen state is keyed by content hash (`components/offload/state.go`), so `ChangeID` can be derived. But replays are counted only for each component today (`Report.Replays`), and `apply.Trace` records no ID for each change. Each offloader must record, for each change, its `ChangeID`, and must report a change **only on its first request**; a later turn is applied from the Tracker's state. | Replay tests: the same `ChangeID` on each turn, reported on the first only. | Done |
| 4 | context-guru | **The proxy's use of the Tracker.** It reads `apply.Result.Ops`; keeps one Tracker per `thread.Key` beside `dash.Recorder`; calls `BeginRequest`, `Add`, `EndRequest` and `Compute`; does **not** set `Billing` from the credential: it always sets `Billing{Mode: BillingAPI}`, and no `BillingFrom` helper exists (design §7.1); implements `OpsEmitter` on `dashEmitter` (**not built**); and converts each `KeepAliveReport` into a `spend` context operation with the library. Nothing reads its output yet. This is the largest proxy step, and it uses only engine types: none of it depends on Cortex. | The cache cases (design §5.2) pass through the proxy's use of the Tracker. The `MaxCachedIdx`/B\* agreement counter is zero on captured sessions (W5.3). (**Not built**, W5.3.) | Done, with gaps (see Change) |
| 5 | context-guru | The proxy computes dollars from `accountant` **in shadow** (W7.3), with `Compute`, so that the `ThreadState` still advances on every request: it stores its current figure, and logs the `accountant` figure and the difference. | Each logged difference matches a `differs` entry (testing §10.4). In context-guru each difference was fixed instead, and the write-ups are in `docs/accountant/cg-differences.md`. | Done. Over |
| 6 | context-guru | The proxy **switches** to the `accountant` figure. `dash.Recorder`'s `TailChanged` and cold-start attribution read `Result.Boundary` and `Result.Phase` from `accountant.Compute` instead of their own copy, so the proxy has one cache-state rule, not two. **Built:** the switch of the figure. **Not built:** `TailChanged` and cold-start attribution still use their own rule (W7.3). | Dashboard totals before and after on the same captured sessions. | Partly done |
| 7 | Cortex | **The Cortex use of the Tracker.** `pctx.ReportOps` calls `Add`; the context-guru plugin passes `apply.Result.Ops` through it; one Tracker per `thread.Key`; `cgModel` fills `ModelCall`; `pingEmitter` converts each `KeepAliveReport` with the library; a detached call reaches the host through `pipeline.LateOpsAccountant` (W4.8 B). `plugins.Deps.Costs` and `core/cost/spend` are removed. No pricing change. | The cache cases (design §5.2) pass through the Cortex Tracker. | Not started |
| 8 | Cortex | tool-prune and context-guru report context operations beside their current events. `settle` computes both figures, writes the current one, logs the difference. | Each logged difference matches a `differs` entry; also the Cortex / cg proxy / control comparison test (`62333ee9` on `feat/contextguru-keepalive`). | Not started |
| 9 | Cortex | `settle` switches to `accountant.Compute`. The new event fields. | Ledger totals before and after on the same replay. | Not started |
| 10 | both | Remove the current events, `saving.go`, `unique.go`, the per-operator draft functions, and the proxy's rules that `accountant` replaced (`uniqueRate`, `repeatRate`, the reduction part of `baselineDeltaUSD`, `keepaliveSavedUSD`). **Do not remove a rule that a `notCovered` entry still uses, nor any path spec §9.1 keeps** (gates, events, tool inventory, holdout replay, `KeepAliveReport`). **Done in the proxy:** `keepaliveSavedUSD` and `baselineDeltaUSD` are removed. The split saving (`cachesplitSavedUSD`) was removed with the split effect, and no host prices it now. `uniqueRate` and `repeatRate` stay, as the fallback of W6.5. | `go mod tidy -diff` in every module. All cases pass in both repos. | Partly done in the proxy |
| 11 | Cortex | agentop's per-change view. | TUI tests. | Not started |

**Where Cortex is (2026-11-17).** Cortex `main` imports `accountant` only indirectly, through
context-guru v0.7.3. The Cortex names in this document (`pingEmitter`,
`core/plugins/contextguru/spend.go`, `saving.go`, `unique.go`, `core/cost/spend`, `spend.LogRecorder`)
exist on the branch `feat/contextguru-keepalive`, not on `main`. Start step 7 from the newest
`accountant` release, not from the proxy's v0.1.2: later versions add `NewBodyCounted`, `OpaqueCount`,
`OpaqueKey` and `SplitOpaqueTokens` (accountant#77), the thinking-block count, and fixes to the model-change
rule (#69, #80). So v0.1.2 and v0.2.0 can give different figures for a request that changes the model.

Expected differences at step 9 (and, for the proxy, at step 6). Each one corrects a known error, so none is a regression:

- The penalty is lower. The current one uses the whole `cache_write` as an upper bound.
- The tier for each change comes from its position, not from a unique fraction for the request.
- The `context_guru_expand` declaration becomes a cost. The current figure does not count it.
- A cache-break penalty starts at the read extent, not at the break (§6.2). With few breakpoints it
  is larger than a count from the break.
- A keep-alive window whose pings rescued nothing is a negative figure for its thread. Today the
  ping cost and the saving are in separate columns.

