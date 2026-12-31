# Context operations: counterfactual accounting of cost and savings, test cases

**Status:** proposed.
**Date:** 2026-10-18, revised 2026-11-01.
**This document:** how a correct figure is defined and checked. It holds the exhaustive list of test cases and the tests that validate the implementation against it (§10).
**Specification:** [`spec.md`](spec.md) says what the system must do and why. The requirements (R) are in
[its §3](spec.md#3-requirements). **Design:** [`design.md`](design.md) says how. The decisions (D), the
object model and the library are there.
**Worked examples:** [`examples.md`](examples.md). **Wiring in hosts:** [`cortex-wiring.md`](cortex-wiring.md).

**Numbering.** Section §10 is in this document only. [The map](spec.md#numbering-map) says which document holds each section.

**Index**

- [10. Test cases](#10-test-cases)
  - [10.1 Where the current figures come from](#101-where-the-current-figures-come-from)
  - [10.2 One case](#102-one-case)
  - [10.3 What makes the list exhaustive](#103-what-makes-the-list-exhaustive)
  - [10.4 How the list validates the implementation](#104-how-the-list-validates-the-implementation)
  - [10.5 Other tests](#105-other-tests)

## 10. Test cases

Before the implementation starts, we make an **exhaustive list of test cases**. The inputs come from
the current saving computation and from real traffic. The `expected` values come from the specification and the
design, not from the current code. The list is the specification the implementation must meet. It also
records each place where the new figure differs from the current one on purpose.

### 10.1 Where the current figures come from

| Current rule | Repo | Used for |
|---|---|---|
| `dash.Event.Price`: `ComponentSavedUSD`, `uniqueRate`, `repeatRate`, `baselineDeltaUSD`, `keepaliveSavedUSD`, `BilledTokenFactor` | context-guru | every context-guru case |
| `settle`: `pruneDraft`, `compactionDraft`, `rewritePenalty` | Cortex (`feat/contextguru-keepalive`) | tool-prune cases, rewrite-penalty cases |

Cortex's `repeatUsage` is a copy of the proxy's `repeatRate`, so the proxy is the source for the
context-guru reductions. The library imports neither context-guru nor Cortex: the comparison with the Cortex rules
runs in Cortex (§10.4).

### 10.2 One case

Each case is a JSON file in `test/cases/`. The package embeds them and exports `All() []Case`,
so a test in Cortex can run the same list. A case holds only what the specification and the design decide: the input and
the expected result. It does not hold the current code's figure, nor a judgement about it.

On a platform whose `int` is 32-bit (`GOARCH=386`), `All()` skips a case whose figure overflows that
`int`, with a `log/slog` warning, instead of panicking: the figure is a platform limit, not a
malformed file (accountant#134). Four cases carry such a figure as of this writing, so the 32-bit
list holds four fewer cases than the 64-bit one.

`Compute` depends on the state of the thread ([D14](design.md#d14)), so a case is a **sequence of requests** on a
fresh `Trackers`. Each step holds the calls of one request, and the `Result` its `Compute` must
return. A step can also be a standalone `RequestOps` (a ping), priced with `ComputeStandalone`.

```json
{
  "id": "rewrite/applied-again/before-bstar/hit/5m",
  "dims": {"kind": "rewrite", "position": "beforeBStar",
           "cache": "hit", "ttl": "5m"},
  "rates": "fixture-v1",
  "steps": [
    {"begin": {"...": "RequestMeta, client Body, client breakpoints"},
     "add":   [{"...": "the operations reported on this request"}],
     "end":   {"...": "thread, forwarded Body, breakpoints, EntryFacts"},
     "usage": {"...": "Usage"},
     "expected": {"...": "the accountant.Result, tokens for each tier"}},
    {"...": "the next request of the thread"}
  ]
}
```

- `expected` is what `accountant.Compute` must return on that step, by [the specification](spec.md) and [the design](design.md).
- `rates` names a fixed rate table in the package. `fixture-v1` is: input $3.00/M, cache write 5m
  $3.75/M, cache write 1h $6.00/M, cache read $0.30/M. With one table, `expected` and the current
  code's figure can be compared in dollars.

The places where a host's current code is meant to give a different figure are not in this repository.
Each host keeps them with its own tests, because they compare the cases with that host's code. Each entry
has a case ID, a kind, and a reason.

- **context-guru today:** no `differences.json` exists. `TestProxyPathMatchesTheAccountantCases`
  (`dash/accountant_agree_test.go`) prices every case the way the proxy prices a `Result`, and allows no
  difference. A
  case that the library itself does not meet is skipped through the map `accLibraryDisagrees`, with its
  reason. The map is empty at `b87af32`. The differences that were found and fixed are written up in
  `docs/accountant/cg-differences.md` and `cg-differences-root-causes.md`.
- **Cortex:** at step 8 (wiring W9), Cortex compares the cases with its current rules. It keeps its
  differences in a `differences.json` with the kinds below.

The kinds:

- `differs`: the figures differ on purpose. The reason cites the spec or design section that causes it.
- `notCovered`: the current code prices something the model does not. The case is listed in the open questions ([§11, spec](spec.md#11-open-questions) and [design](design.md#11-open-questions)).

A known `differs` entry from the past, for the keep-alive credit ([§4.4](design.md#44-cache-effects)): the old context-guru code credited a
1h entry after a 5m gap (`providerCacheTTLMs`, `dash/event.go`). This spec does not. Both agreed on a
rescue on OpenAI GPT-5.6+ after the 30-minute minimum. context-guru has since removed that rule. A host
with a rule like it lists the case as `differs`.

**Rounding.** The case list and the examples compute in micro-dollars, exactly, and round once, half
up, when a figure is shown. A total adds the exact amounts.

A case that is not in the host's list of differences (Cortex: `differences.json`) must agree with the
current code. context-guru allows no difference: `accLibraryDisagrees` skips only cases that the library
itself fails. The current figure is never
stored: the agreement test computes it each time it runs (§10.4).

### 10.3 What makes the list exhaustive

**A. Generated cases.** A generator makes one case for each combination of these dimensions. It
drops the combinations that cannot occur, and states the reason for each drop in its code.

| Dimension | Values |
|---|---|
| Report | first report of the change; applied again from the state ([D14](design.md#d14)); applied again after the state was lost ([question 13](design.md#q13)) |
| Tier moves | the oracle table (`oracle_test.go`): headttl or not; a host mark absent, 5m or 1h at any block; an adding, a removing or no operation; cold, warm, the entry lost or cut, or the request sent twice. The library's net, with the tier rates, must equal an independent oracle's bill difference. |
| Kind | `rewrite` smaller, `rewrite` larger (a restore is one), cache effect (`break`, `rescue`, `ttlPremium`, `ttlRescue`, `markPremium`, `markPayback`) |
| Position | before B\*; after B\* and at or before `L`; after `L`; no breakpoint in the body; spans on both sides of B\* |
| Cache state | hot; cold (expired, `Lifetime: exact`); unknown (gap past an unproven `Lifetime: minimum`, [R45](spec.md#r45); first request of a thread; restart); hot, kept by a ping; hot by a billed read at any gap past an exact TTL (30 s past); cold at 11 s past with no read; a 5m entry asked at 1h after 30 minutes (cold); a 1h entry with a 5m request after 10 minutes (hot); a mixed 1h head and 5m tail after 10 minutes (hot, head read); a billed read extends a live 1h head over a clock-dead 5m tail at 6 minutes (hot, tail read); a fork of a mixed entry at 10 minutes (seeded, hot); out-of-order `At` (unknown); fork seeded from its parent; fork past the parent's TTL (unseeded); two spellings of one model with one `ModelKey` (break with no cause: a generated case; fork seeded: `TestAForkOnAnotherSpellingOfTheModelIsSeeded` in `clock_fork_test.go`) |
| Cache result | full hit; partial hit; miss with write ≥ input; miss with write < input |
| Breakpoints | end of `system` + last message (Claude Code); one after `tools` only; none; one inside the messages before a break |
| TTL of the next breakpoint | 5m, 1h |
| Lifetime | `exact` (Anthropic); `minimum` (OpenAI GPT-5.6+); `unknown` |
| Tokens | request ratio (usage present); fallback ratio (no usage) |
| Billing | `api`, `subscription`, `unknown` ([§7.1](design.md#71-billing-plans)) |
| Model tier | below and above a long-context threshold (the host prices; the library returns the same tokens) |
| Provider rounding | explicit breakpoints; implicit, rounded to 128 tokens ([§5.1](design.md#51-the-counterfactual-boundary-b)) |

**B. Hand-written cases.** These test how context operations interact, which a cross product cannot do:

1. The worked examples: session `s1` (turn 5 and the turn-7 coref break) and session `s2` (the
   turn-10 keep-alive), with every figure in the examples file.
2. Cache breaks: one for each cause (context operator, client, setting, expired). The setting case also fixes the rate table of the break ([spec Q10](spec.md#q10)). A context operator break gets the `ChangeID` of the context operation that changed the first differing position. Two
   context operators whose changes are both before the break: the break names the one that changed the first
   differing position.
3. Two context operators on the same content ([R25](spec.md#r25)), and a message splice that moves positions (`MessageSplice`).
4. A `DryRun` context operation: priced, shown as "would have saved", and not counted. A reverted change
   that still made a model call: no reduction, and its `spend` context operation counted.
5. Each `Unpriced` reason, and each `CheckFailure`.
6. *(host test, not in this list)* `Saving.Changes` over the limit becomes an `Aggregate` ([`cortex-wiring.md`](cortex-wiring.md), W7.1).
7. `spend` and `setting` context operations, which pass through unpriced.
8. Keep-alive: a window that rescued its request; a window whose pings did not stop the expiry; a
   gap inside the TTL, where the ping is not credited; two threads with their own windows.
9. `breakpointTTL`.
10. Changes that end: a summary of reduced messages, in both pipeline orders, with the same total;
    an ended change that `Compute` no longer applies; a restore of the summary, after which the earlier
    changes must be applied again from the state. The end rule is decided ([§11, question 12](design.md#q12)); the case
    for a lost state waits for [question 13](design.md#q13).
11. A subagent thread: its context operations, its totals, and a session total that adds both threads.
12. The interaction on a rescued request, and the conservation check on every case.
13. A `coref` batch: three cuts in messages that are not next to each other, as one context operation with
    three spans, one `ChangeID` and one attributed `break` effect; its payback across later turns.
14. `extract_llm_sweep`: a prefix ask that reads the previous turn's cache, and a fallback ask that
    pays fresh input. Both are `spend` context operations; their `Call.Usage` differs.
15. `breakpointTTL`: a 1h head written and read after 20 minutes (both legs); a 1h head written and
    never read (cost leg only, negative total); the measured blanket-versus-gated case from
    `apply/headttl.go`.
16. `readlifecycle` and `skeleton`: the same decision with different replacement bytes on two turns
    keeps one `ChangeID` ([§4.2](design.md#42-rules) rule 6).
17. Interleaved threads: a main thread whose previous request is five requests back, behind four
    subagent requests, still compares with its own previous request ([`cortex-wiring.md`](cortex-wiring.md), W5.2).
18. *(host test, not in this list)* Keep-alive conversion: a `KeepAliveReport` from each host's emitter gives the same `spend`
    context operation.
19. A normal turn that only appends messages: no break ([§5.2](design.md#52-classifying-a-break), the diff is after `prevExtent`).
20. A client edit at `messages[5]` with breakpoints at the end of `system` and on the last message:
    B\* snaps to the end of `system` ([§5.1](design.md#51-the-counterfactual-boundary-b)).
21. A summary on turn N, then `mask` applied again on turn N+1 at a position that the summary's
    splice moved ([§4.3](design.md#43-why-positions-are-section-index)).
22. Observe mode: a `DryRun` change shown on every request; then the switch to enforce, with its
    break ([§4.6](design.md#46-replays-who-remembers-past-changes)).
23. The same tool output twice in one session: two `ChangeID`s ([§4.2](design.md#42-rules) rule 6).
24. A ping on a `minimum` provider past its minimum: a rescue ([§4.4](design.md#44-cache-effects)). A ping on a 1h entry after 9 minutes: no rescue.
25. A subagent's first request that reads the main thread's `tools` and `system`: `hot` from the
    usage, not `unknown` ([§5.2](design.md#52-classifying-a-break)).

26. A request that fails before `Compute`: the reported change is still active on the next request ([§4.6](design.md#46-replays-who-remembers-past-changes)). Pinned by `TestAChangeReportedOnARequestWithoutComputeStaysActive`; a repeated report writes nothing.
27. Two requests of one thread in flight: the second `Compute` sets `Recomputed` ([R53](spec.md#r53)); `Preview` returns the figure `Compute` returns and stores nothing ([R26](spec.md#r26)).
28. Two tenants with one session ID: the host's key prefix keeps the `ThreadState`s apart ([§6.1](design.md#61-call)).
29. The minimum cacheable length (`EntryFacts.MinCacheable`, §5.1 and §6.2): a write below it is input; a later
    breakpoint that reaches it still writes; a usage with no cache tokens makes the forwarded body input, read range
    included. Unit tests in `internal/engine/mincacheable_test.go`; not a generated dimension.

**C. Cases from real traffic.** For each difference that a shadow step ([`cortex-wiring.md`](cortex-wiring.md), migration steps 5 and 8) logs and
no case matches, add a case. Then decide: it is a bug in `accountant`, or a new `differs` entry with a
reason.

### 10.4 How the list validates the implementation

| Test | Where | Passes when |
|---|---|---|
| `accountant` unit test | accountant (this repository) | `accountant.Compute` returns `expected` for every case, including the expected `Boundary`, `Phase` and break for every cache case ([§5.2](design.md#52-classifying-a-break)). The internal comparison has its own unit tests. |
| Agreement with the current code | context-guru | `TestProxyPathMatchesTheAccountantCases` feeds each case to the `Trackers` and prices the `Result` the way the proxy does (`SetAccountant`, `AccountantFigure`). It does not run the proxy's body builder, operation builder or fallback gates (wiring W6.3 to W6.5). Every step net, every component figure and the thread total equal `expected`. No difference is allowed; a case the library itself fails is skipped with its reason (`accLibraryDisagrees`). |
| Agreement with the Cortex rules | Cortex, until step 10 | The same test with `pruneDraft`, `compactionDraft` and `rewritePenalty`, for the tool-prune and rewrite-penalty cases. It is removed with those rules. |
| Review of the differences | PR review | Every `differs` entry cites a spec or design section, and a reviewer approves the host's `differences.json` (Cortex) or skip entry (context-guru). |
| Cortex contract test | Cortex | Cortex builds the same inputs through its own plugins and its Tracker, and gets `expected`. A type change in the library fails the Cortex build on upgrade. |
| Shadow steps | both | Every logged difference matches a `differs` entry. |
| Removal gate | both | No rule is removed while a `notCovered` entry uses it. |

### 10.5 Other tests

1. **Property tests in `accountant`:** `Saved` and `Caused` are never negative; an empty list gives an
   empty result; reordering context operations of different context operators does not change each one's price,
   except for break attribution.
2. **End-rules property test:** `internal/engine/endrules_prop_test.go` builds random sequences of one thread
   (in-place changes by up to 3 operators, 1-hour relabels, insertions, summaries, removals, changes
   reported or carried, a host that stops a change). It checks that no `sum` or `conservation` check fails
   and that the active changes equal the changes the host still applies. A failure matches a known issue
   or fails the test. The client never edits or compacts in it. Long run: `ACCT_PROPTEST_N`,
   `ACCT_PROPTEST_SEED`, `ACCT_PROPTEST_HOT`, `ACCT_PROPTEST_REMOVALS`. `ACCT_PROPTEST_NOSKIP=1` lists the
   known shapes as failures. `ACCT_PROPTEST_DUP=1` makes an inserted or summary item reuse a client message's text
   (a duplicate hash). `ACCT_PROPTEST_DUPINS=1` makes 2 splices insert the same text. `ACCT_PROPTEST_DUPOUT=1`
   (accountant#248) makes an inserted or summary item reuse the output text of an earlier shrink on another
   item (the AfterHash collision that `markDirty` must catch). `DupOut` freezes its choice at the splice's first
   request, so it only generates the carried-change shape of the collision, not a change reported on the same
   request that stops the splice, and not a chain where a later change rewrites the colliding output again
   (accountant#248 round 1, findings A and B; see the PR #265 review). Each of these is a diagnostic: the old rules also
   fail some of the shapes it finds (a stopped change stays, or the opposite), so the run is red like
   `NOSKIP`. The number that must be 0 is the line "sequences fail with the splice fingerprints and
   pass without them". It runs in 3 modes: by default (no hashes), with the in-place fingerprints (`FP`),
   and with the splice fingerprints too (`FPSplice`). The shapes that a step fixes must pass in its mode
   (`TestEndRulesKnownShapesFingerprints`). See accountant#200.
   `splice_fp_prop_test.go` holds the named scripts of the splice rules, and `splice_golden_test.go` shows that a
   splice without lists gives the result that `origin/main` gave before the lists.
3. **End-to-end:** the LiteLLM integration test (`06c712cb` on `feat/contextguru-keepalive`) runs a request
   through the laptop Cortex. The comparison of Cortex, the context-guru proxy and a control arm is
   `62333ee9` on the same branch. The test checks that the reported saving equals the change in billed
   cost against the control arm, within a tolerance.
