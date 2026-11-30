# Test cases derived from open and closed issues

**Status:** plan. None of these cases is written as a JSON file yet.
**Part of:** [`design.md`](design.md). Section references (§5.2, R45, Q12) refer to that document.
**Builds on:** [`examples.md`](examples.md) (the first eight cases) and [`more_examples.md`](more_examples.md)
(the scenario plan; IDs like B3 or C4 below point to it).
**Source:** 20 issues of `rossoctl/context-guru`: #580, #532, #567, #496, #493, #555, #175, #199, #197,
#230, #214, #232, #47, #45, #324, #696, #586, #481, #584, #501. I read each issue body. I did not read the
code they cite and I ran nothing.

**The JSON cases in `test/cases/` are the source of truth.** They were written after this
plan and reviewed by three models. Where a figure here differs from the JSON, the JSON is right. The known
differences: the searchfold case (3) uses 33,000 read and a 14,500-token break; breaks the client made (cases 4,
15 second variant, 17) move no tokens, because B\* is at or before the client's first change (§5.1, §6.2); case 6
uses two `ChangeID`s, one for each occurrence (§4.2 rule 6); case 8's three sessions share one `ChangeID`.

## 1. How the issues were used

The library prices one thing: the tokens a change saved or caused, by tier, on one request. An issue
gives a case only when its fault can be seen in that price, in a cache effect, or in a check. If the
fault is in a policy (when an operator acts), in a dashboard query or in a price table, the library
cannot show it, and no case is written.

| Result | Issues |
|---|---|
| **Case written** (17 issues, 18 cases) | #580, #532, #567, #496, #493, #555, #175, #199, #197, #214, #232, #47, #45, #696, #481, #584, #501 |
| **No case: outside the library** | #230 (approval estimator inside the econ trigger), #324 (price table lookup: the library has no dollars), #586 (dashboard readers of the stored credit) |

Reasons for the three:

- **#230** is about how the trigger learns the adjudicator's approval rate. The library sees only the
  removal that results. A trigger test in `components/` is the right place.
- **#324** is about a model id that falls to a wrong price row. The library returns tokens by tier and
  the host prices them (R1, R49), so the library cannot make this mistake. The one thing worth keeping:
  the same case file priced at two rate tables gives the same tokens (G1).
- **#586** is about several dashboard views summing the stored credit instead of the capped ledger. The
  library produces no stored credit. Case 13 below is the nearest, and it tests the library side only.

## 2. Format of a case here

Each case has: the **source issue**, the **situation** (what a request sequence looks like), the
**steps** (the calls to `Compute`), the **expected** result in tokens by tier, the **spec rule** it
tests, and a **status**.

- **ready**: the spec already decides the expected result. The case can be written as JSON now.
- **needs decision**: the expected result depends on an open question. The case says which.
- **exposes a gap**: the case is likely to fail against the spec as written. That is the reason to
  write it.

Rates are `fixture-v1`: input $3.00, cache write 5m $3.75, cache write 1h $6.00, cache read $0.30 per
million tokens. Tokens are exact; µ$ is shown only to make the conservation check readable.

---

## 3. Keep-alive

### Case 1: a ping that missed and wrote the cache restarts the clock (#580)

*ID proposal:* `keepalive/ping-miss-restarts-clock/5m`. *Related:* B2, B5. *Status:* ready.

**Situation.** The thread's entry is 20,000 tokens. The keeper pings after the 5-minute life ended, so the
ping **misses** and writes the entry again. A request comes after the life measured from the last turn
but inside the life measured from the ping.

| Step | Time | What happens |
|---|---|---|
| 0 | 0:00 | Turn 0 writes 20,000 tokens. |
| ping | 6:00 | The ping reads 0 and writes 20,000. The entry is alive again from 6:00. |
| 1 | 9:00 | Turn 1 reads 20,000 and writes 500 new tokens. 9 minutes after turn 0, 3 minutes after the ping. |

**Expected.**

- The entry gap on step 1 is measured from `EntryFacts.LastPing` (the later of `PrevPrint.At` and
  `LastPing`, §5.2). It is 3 minutes, so the phase is `hot`. No `ttl_expiry` verdict is possible.
- A **rescue** effect: 20,000 tokens, write to read, credited to the keep-alive window.
- The ping's own spend: 20,000 tokens at the write tier, a cost.
- Conservation: with the ping, 75,000 (ping write) + 6,000 (read) + 1,875 (write) = 82,875 µ$. Without
  it, the request is cold and writes 20,500 tokens: 76,875 µ$. Net **−6,000 µ$**, which is exactly one
  read of the entry. A ping that misses pays for itself at the read price only.

**Tests.** `LastPing` must move for a ping that **wrote** (`CacheWrite > 0`), not only for one that
read. A library that moves it only on `CacheRead > 0` returns `cold` for step 1.

### Case 2: a ping that timed out but did refresh the cache (#532)

*ID proposal:* `keepalive/ping-timeout-unknown-result/5m`. *Related:* B1. *Status:* needs decision.

**Situation.** The keeper sent a ping for a 199,000-token prompt. The proxy gave up after 60 seconds, so
the host has **no usage** for the ping. The provider probably billed it. The next turn comes 8 minutes
46 seconds after the last turn and reads 199,103 of 199,490 tokens.

| Step | Time | What happens |
|---|---|---|
| 0 | 0:00 | Turn 0 writes the prompt. |
| ping | 4:31 | The host sent it and got no answer. `EntryFacts.LastPing` is set. The ping has no usage. |
| 1 | 8:46 | The request reads 199,103 tokens. |

**Expected.**

- Step 1 is `hot` **by evidence** (§5.2 row 4 and R45): `CacheRead` is above 0 although the gap from the
  last turn is past the 5m life. When `LastPing` is set, the gap is measured from it, so the clock alone
  already says `hot`.
- A rescue is credited to the window **only if the ping is known to have refreshed the entry**. Here
  the only proof is the read on step 1. The decision to take: credit the rescue from the read on the
  request, and price the ping as `Unpriced` with a reason such as `ping_result_unknown`.
- The ping's cost is **not** zero in truth. The result must not show a rescue with no cost on the other
  side of it without saying so.

**Decision needed.** The design has no form for a ping whose usage is unknown. Options: (a) the host
reports a `ModelCall` with empty usage and the library marks the window `Estimated`; (b) the host
estimates the ping from the prompt size it sent; (c) the library prices the rescue and leaves the ping
`Unpriced`. This case is the test for whichever is chosen. Without it, a slow gateway shows a good
rescue with a missing cost, which is the opposite of what #532 reported for the dashboard.

---

## 4. Breaks caused by an operator

### Case 3: a component changes a cached message on a warm request (#496)

*ID proposal:* `rewrite/searchfold-inside-prefix/hot/5m`. *Related:* A1, `examples.md` example 6.
*Status:* ready.

**Situation.** The thread cached 50,000 tokens on the previous turn (tools and system 8,000, messages
42,000). Now `searchfold` shortens message 10, a 3,000-token tool output, to a 500-token form. Message 10
starts after 28,000 tokens. The client added 2,000 new tokens. The previous request was 40 seconds ago,
so the cache is hot.

**Expected (step 1).**

| Item | Tokens | Tier | µ$ |
|---|---:|---|---:|
| Client body, no change (baseline) | 50,000 read, 2,000 written | | 22,500 |
| Forwarded body, billed | 28,000 read, 21,500 written | | 89,025 |
| `searchfold` saved | 2,500 | read | +750 |
| Break caused by `searchfold` | 19,500 (the marker 500 and 19,000 after it) | read to write | −67,275 |
| **Net** | | | **−66,525** |

Check: 22,500 − 89,025 = −66,525.

**Tests.**

- The break has the `ChangeID` of `searchfold` (§5.2 row 1). #496 reports that the dashboard labelled
  7 such requests `hit`. The library's phase for the request must not be a miss with an unknown cause.
- The result must show the **break as a separate effect**, not only a lower net, so a host can show
  "this operator cost $0.067 here".

### Case 4: the same partial read with no operator that explains it (#496, hypothesis 2)

*ID proposal:* `break/partial-read-no-operator/hot/5m`. *Related:* A2, A1. *Status:* ready.

**Situation.** The same usage as case 3 (28,000 read, 21,500 written), but the thread reports **no
operation** that touches the cached part. The only operation is on the new tail.

**Expected.** The bodies differ inside the cached prefix with no `ChangeID` to claim it: a break with
**empty `ChangeID`** (R31, §5.2 row 2). It is nobody's cost and it is not hidden. It appears in
`CacheEffects` with `Caused` tokens and in no operator's total.

This is the case that separates "an operator did it" from "something else changed the bytes", which
#496 could not decide from the dashboard alone.

### Case 5: a decision flips on a cached message (#493, `dedup`)

*ID proposal:* `rewrite/decision-flips-inside-prefix/hot/5m`. *Related:* A1, D3. *Status:* ready for
steps 1 to 2; step 3 needs decision (Q12).

**Situation.** Message 5 is a copy of message 2. `dedup` is off on turn 1 and on from turn 2.

| Step | What happens |
|---|---|
| 1 | `dedup` off. The thread caches messages 0 to 6. Nothing reported. |
| 2 | `dedup` on, 30 seconds later. It replaces message 5 (2,000 tokens) with a 100-token pointer. Message 5 is inside the cached part. |
| 3 | `dedup` replays the same replacement on the next hot turn. |
| 4 | The earlier copy leaves the conversation (the agent compacts it). `dedup` stops replacing message 5, so the original returns. |

**Expected.**

- **Step 2:** a break with the `ChangeID` of `dedup`. Saved 1,900 tokens at the read tier. Caused: the
  tokens after message 5 that move from read to write, plus the pointer.
- **Step 3:** no break. The forwarded prefix is the same as on step 2, so the library reports only the
  saving of 1,900 tokens at the read tier. This is the "replay is stable" half of #493's proposal.
- **Step 4:** the content comes back. The forwarded prefix changed inside the cached part again, and
  no operator reports it, because the change **ended**. The expected result is a break with the
  `ChangeID` of the ended change or an empty one. **That is question 12** (§4.5): the end rule infers
  the end from the bodies. This step is the test for it.

### Case 6: a replay that lands at depth on content the provider holds in its original form (#199)

*ID proposal:* `rewrite/replay-at-new-position/hot/5m`. *Related:* A1, `rewrite/replay/hot-hot-cold`.
*Status:* ready.

**Situation.** An operator compacted a 6,000-token output at message 3 on the turn it arrived, so the
provider holds the compacted form there. The same content appears again at message 12, was not
compacted when it arrived (the operator was throttled), and is now inside the cached prefix.

**Expected.**

- Step A (message 3, replayed): no break, saving at the read tier. The provider already holds the
  compacted form (the case the replay bypass is for).
- Step B (message 12): the operator compacts it now. The forwarded prefix differs from the cached one at
  message 12, so there is a **break** and the saving is at the read tier. The break is larger than the
  saving whenever the suffix is large.
- The result must give both as **one `ChangeID` with two spans** (C3), with the break only on the second
  span. A library that keys the replay on content alone would call both spans free.

**Why it matters.** #199 is a gate bug in the operator. The library is how a user finds out that the
gate failed: the cost appears as a break with a `ChangeID`, not as a lower saving with no explanation.

### Case 7: two operators with the same content key (#197)

*ID proposal:* `check/changeid-shared-between-operators`. *Related:* H5. *Status:* ready.

**Situation.** `extract_llm` and `extract_llm_sweep` both compact content M. Both derive their change
identity from the content hash alone. The host reports both operations with the **same `ChangeID`**
but different `Operator` names and different replacement sizes.

**Expected.** The `unique_change` check (§6.5) fails and names both operators. Pricing continues (a
failed check does not stop it). The two operations are priced separately, by their own sizes.

**Why.** #197 says the invariant "a record belongs to the component that wrote it" is not expressible by
the key. The library can at least refuse to merge two operators' savings under one ID without telling.
Variant: the same `ChangeID` with the **same** operator on two requests is the normal replay and must
**not** fail the check.

### Case 8: a model call whose removal was refused (#214)

*ID proposal:* `spend/without-rewrite/refused`. *Related:* D5. *Status:* ready.

**Situation.** `extract_llm` calls a model to shorten an output (a `spend`: 6,000 input, 400 output),
but the reserve is full, so the pipeline refuses the removal. No `rewrite` is reported for it.

**Expected.**

- The `spend` is priced: `Caused` tokens, no `Saved` anywhere.
- No break, no rescue, no cache effect: the forwarded body equals the client body.
- The request's net is **negative** by exactly the call's cost.

**The repeated version.** The same on 3 sessions at once, each paying 2 calls (#214: "the waste
multiplies by the number of sessions"). Each session's net is negative by its own calls only. No
session carries another's cost. This is also a test that the Tracker keys on the session (case 12).

### Case 9: a break that pays back over many turns (#232, `coref`)

*ID proposal:* `rewrite/break-then-payback-turns/hot/5m`. *Related:* `examples.md` example 7.
*Status:* ready.

**Situation.** `coref` removes a 20,000-token output inside the cached prefix, with 20,000 tokens after
it. The edit stays active on every later turn.

| Step | Cache | Saved | Caused | Net µ$ |
|---|---|---|---|---:|
| 1 | hot | 20,000 read | break: 20,000 read to write | 6,000 − 69,000 = **−63,000** |
| 2 to 11 | hot | 20,000 read each | none | +6,000 each |
| 12 | hot | 20,000 read | none | +6,000 |
| 13 | cold (a 20-minute gap) | 20,000 written | none | +75,000 |

**Expected.**

- Cumulative net by `ChangeID`: −63,000 after step 1; it reaches 0 after step 11 (−63,000 + 10 × 6,000
  = −3,000) and turns positive at step 12 (+3,000).
- The cold turn on step 13 credits 20,000 tokens at the **write** tier (the content would have been
  written), a single large credit.

**Why.** #232 is about the horizon `T` that the trigger uses to decide whether the break will be repaid.
The library supplies the other side: the measured payback. A host can compare its forecast with this
case's cumulative figure. The case also pins the count the report `cg-differences.md` corrected from 11
to 10.

---

## 5. Cache boundary and unknown state

### Case 10: the state is lost, and the request already reads from the cache (#47)

*ID proposal:* `boundary/state-lost-reads-cache`. *Related:* A5, H6. *Status:* ready.

**Situation.** The Tracker has no entry for the thread (a restart, an eviction, or a pin budget that was
full). The request reads 30,000 tokens and an operator shortens a message at depth.

**Expected.**

- `Boundary` is **nil**, `penalty_unknown` is in `Unpriced` (§6.4).
- The saving is **gross only**: the removed tokens are priced at the **read** tier (the extent that
  `CacheRead` covers), never at write.
- The net is marked `Estimated`. A host must not show it as measured.

**Why.** #47 is the fail-open case: an unknown boundary was treated as "nothing is cached, mutate
everything". The library takes the safe direction for the gross figure and says plainly that it does not
know the net. The test is the sentence "this is not a measured net" (§6.4).

### Case 11: the work of one request is not seen as part of the fill (#555)

*ID proposal:* `conservation/baseline-size-from-result`. *Related:* G2. *Status:* needs decision.

**Situation.** A conversation has 380,000 raw tokens. Operators removed 220,000 and added 0, so the
forwarded body is 160,000 tokens. The gate in #555 wants the 380,000 (the fill), but only has the
160,000 (the billed input).

**Expected.** From `Result`, the client-side size can be rebuilt without any new field:
`billed tokens + sum of Saved − sum of Caused` over all tiers = 380,000 (conservation, §6.5). The case
asserts that this holds, and that `Checks` is empty.

**Decision needed.** Whether the library should **expose** that sum as a field, such as
`Result.ClientTokens`, so a trigger can read the fill from the same place as the saving. The case holds
either way. If no field is added, the case documents that the trigger must compute it. The trigger
change itself belongs to #555 and is not tested here.

---

## 6. Scope of the state

### Case 12: two sessions with the same content (#175)

*ID proposal:* `state/session-isolation`. *Related:* H3. *Status:* ready.

**Situation.** Sessions A and B both contain an output with the same bytes. In A, the agent expanded it,
so the operator keeps it verbatim there. In B nothing was expanded.

| Step | Session | What happens |
|---|---|---|
| 1 | A | The operator compacts the output, then the agent expands it. The change ends in A. |
| 2 | B | The operator compacts the same content. |

**Expected.** B's result shows the full saving, with no sign of A. `ThreadKey(session, thread)` already
includes the session (`internal/engine/state.go`), so the library keeps A's end of change inside A's
Tracker. The case is the guard: A's `ThreadState` has no effect on B.

### Case 13: two tenants share a session id (#501)

*Status:* **removed.** The library does not know tenants. `ThreadKey` is session + thread, and the host makes
the session ID unique for each tenant (design §6.1). Two tenants that share a session ID are a host fault,
so there is nothing for the library to test.

---

## 7. Operators that report success but achieve nothing

### Case 14: `cachesplit` reports a split but the breakpoint still covers the churn (#45)

*ID proposal:* `split/reported-not-delivered`. *Related:* E1, E2. *Status:* ready.

**Situation.** On Bedrock Converse the breakpoint is its own array entry placed after the block. The
operator inserts the volatile half **before** that entry, so the breakpoint still covers the volatile
text. The operator reports a `rewrite` and `cachesplit` shows as active. The volatile half changes on
the next turn.

| Step | What happens |
|---|---|
| 1 | The system block (stable 3,000 tokens, volatile 300) is written: 3,300 written. |
| 2 | The volatile half changed. The breakpoint still covers it. The provider reads 0 of those 3,300 and writes them again. |

**Expected.** **No `split` effect.** The library sees from the usage and the forwarded breakpoint
position that the stable half was not read. The result shows a break (the volatile edit) and no saving
credited to `cachesplit`. Compare E1, where the breakpoint lands after the stable half and the usage
shows 3,000 read: there the effect is `split`, 3,000 tokens write to read.

**Why.** The library prices from usage and breakpoints, not from what an operator says it did. #45 is the
class "reports acting, achieves nothing", and this is the case that the library does not repeat it.

### Case 15: `cachesplit` has nothing to split in the new request shape (#567)

*ID proposal:* `split/marker-not-in-system`. *Related:* E2. *Status:* ready.

**Situation.** The volatile snapshot sits in the second text block of `messages[0]`, after both `system`
breakpoints. `cachesplit` finds no marker in `system` and reports no operation.

**Expected.** No operation, no `split` effect, an empty `Ops`. The thread total is 0 on every step. Both
`system` breakpoints cover stable text, so the prefix is read on every hot turn.

**Variant, and the open point of #567.** The volatile block lies **inside** a span that a `messages[0]`
breakpoint hashes. Step 2 changes only that block. Expected: a break from `messages[0]` with an empty
`ChangeID` (a client-made change, case 4). This variant is the measurement #567 says it did not make:
it shows what an operator would save if it moved that breakpoint.

---

## 8. Content added back and content removed by the client

### Case 16: a fixed restore adds the original back (#481)

*ID proposal:* `rewrite/fixed-restore-cost/hot/5m`. *Related:* C4. *Status:* ready.

**Situation.** An operator compacts a 5,000-token output to a 500-token marker (saves 4,500). On turn 4
the model expands the marker. With `fixed_restore` on, the marker stays and the full 5,000-token
original is appended as a new message at a fixed position near the tail.

| Step | Cache | Saved | Caused |
|---|---|---|---|
| 4 (expand turn) | hot | 4,500 read | 5,000 written (the copy is new) |
| 5 | hot | 4,500 read | 5,000 read |
| 6 | hot | 4,500 read | 5,000 read |

**Expected.** Net per hot turn from step 5: +1,350 − 1,500 = **−150 µ$**. The first restore turn costs
5,000 × $3.75 = 18,750 µ$. **The credit of the original compaction must not be shown without the restore
beside it.** This is #481: the dashboard counted the restore once and the compaction every turn.

**Check.** The restore is a `rewrite` that **grows** the body (`SizeAfter > SizeBefore`, C4). Its
`Caused` tokens are positive and its `Saved` is 0. A library that clamps growth to 0, as cg does for an
added tool (case 3 in `cg-differences.md`), fails this case.

**Open point.** With `fixed_restore` off, the original goes back **in place**, and the compaction is no
longer credited at all. #481 asks whether today's figure handles it. The second variant of the case is
that: step 5 forwards the original at message 7, and the expected saving is 0, not 4,500.

### Case 17: the client removes content by itself (#584)

*ID proposal:* `client-edit/shrink-no-operator`. *Related:* A1, A3. *Status:* ready.

**Situation.** The client drops three tool declarations (8,000 tokens) from `tools` on its own, with
no operator. The decision of #583 and #584 is that what the client removes is not ours to count.

**Expected.**

- `Ops` is empty, so no operator gets a `Saved` figure.
- The cache effect is a break at `tools` with an **empty `ChangeID`** (the whole cache moves from read to
  write), or nothing if the client edited after B\*. In both cases nobody's saving rises.
- The thread total counts no saving for the 8,000 removed tokens.

**Decision.** The repo owner chose option 1 of #584 on 2026-11-10. No recommendation gets credit for a
removal the client makes by itself. A variant that credits such a removal to a `ChangeID` is not part of
this case.

### Case 18: the estimated size is off from what the provider billed (#696)

*ID proposal:* `estimate/billed-ratio-differs`. *Related:* G2. *Status:* needs decision (Q3).

**Situation.** `tool-prune` and a `mask` report `Size` in bytes only. The library converts the bytes
with the request's own ratio (forwarded body bytes ÷ billed input tokens), here 4 bytes per token. The
removal was 40,000 bytes, so the credit is 10,000 tokens. The removed content was JSON tool output,
which has fewer bytes per token than the request on average (3.5), so the provider's real change was
11,400 tokens.

**Expected.**

- Every `PricedOp` built from a converted size has `Estimated: true`. No operator sends a token figure,
  so there is none to leave unchanged.
- The `conservation` check compares billed tokens with the sum of saved and caused. When the conversion is
  off by this much, the check reports a **detail with numbers only** (R7) and does not stop pricing.

**Decision needed.** The request ratio is already the correction #696 asks for, and the library has what it
needs (`Usage`). What is open is whether a content class (`text`, `json`, `binary`) on `Size` is worth
adding to reduce the error (design §11, question 3). The case stays as a test of the **marking** and the
check either way. A content class would add a second expected column.

---

## 9. Summary table

| Case | Issue | Tests | Status |
|---:|---|---|---|
| 1 | #580 | `LastPing` moves on a ping that wrote | ready |
| 2 | #532 | A ping with unknown usage | needs decision |
| 3 | #496 | Break with a `ChangeID` on a warm request | ready |
| 4 | #496 | A break with no operator | ready |
| 5 | #493 | A decision that flips; replay is stable; the change ends | ready, step 4 needs Q12 |
| 6 | #199 | One `ChangeID`, two spans, a break on one | ready |
| 7 | #197 | `unique_change` check across operators | ready |
| 8 | #214 | A `spend` with no rewrite | ready |
| 9 | #232 | Payback over turns, then a cold credit | ready |
| 10 | #47 | Unknown boundary, `penalty_unknown`, gross only | ready |
| 11 | #555 | Client size from billed + saved − caused | needs decision |
| 12 | #175 | Session isolation | ready |
| 13 | #501 | Tenant collision on `ThreadKey` | removed: the host keeps session IDs unique |
| 14 | #45 | No `split` effect when the breakpoint does not move | ready |
| 15 | #567 | Marker absent from `system` | ready |
| 16 | #481 | A restore that grows the body | ready |
| 17 | #584 | A client-made shrink credits nobody | ready |
| 18 | #696 | Estimated size against billed | needs decision (Q3) |

**Open questions these cases touch.** Q3 (estimates, case 18). Q12 (end of a change, cases 5 and 12).
New, not yet in the design: how a ping with unknown usage is reported (case 2); whether `Result` exposes
the client-side token total (case 11).

**Suggested order.** Cases 1, 3, 8 and 16 first: they use rules the spec already decides and each
catches a fault that an issue reported. Then 13 and 2, which are the likely design findings.

## 9a. Cases from the review of context-guru#768

A review of rossoctl/context-guru#768 found library faults. They are issues #9 to #21 of this repository.
Four of them are written here as cases. Each case stated the figure the spec requires and failed until its
fix landed. **All of them pass now** (accountant#9, #14, #20 and #21 are fixed). The last column says what the
library did before the fix.

| Case ID | Issue | What the spec requires | What the library did before the fix |
|---|---|---|---|
| `keepalive/ping-rescue-write-equals-read/5m`, `keepalive/ping-rescue-large-turn/5m` | #9 | A ping read 6,000 tokens and the request read 6,000. The rescue is 6,000 whatever the request wrote (design §4.4 condition 3). | No rescue when the request writes 6,000 or more. |
| `keepalive/ping-rescue-small-turn/5m` | #9 | The same, with 500 tokens written. | Passed. It is the guard that the fix keeps the working case. |
| `keepalive/ping-rescue-ping-fresh-input-300/5m` | #14 | The ping read 3,051 tokens. Its 300 tokens of fresh input are not in the previous body, so the rescue is still 3,051. | 1,775 when the host passes only the ping's usage (`PingUsage`). It passed when the host passed `PingRead`. |
| `keepalive/ping-rescue-ping-fresh-input-0/5m` | #14 | The same, with no fresh input. | Passed. It is the guard. |
| `rewrite/prefix-hash-differs-usage-shows-read/hot/5m` | #21 | The provider read the whole previous body. B\* is at the end of what it read, so a cut after it is a write. | B\* is the start of the system block. |
| `split/tail-unchanged-hash-differs/no-effect` | #20 | The volatile tail did not change, so the split saved nothing: no split effect. | A split effect of 2,500 tokens. |
| `split/tail-unchanged/no-effect-same-request` | #20 | The same request is sent twice and nothing changed. The client body would have read the tail too, so the split saved nothing: no split effect. | A split effect for the tail. |

**Why the hash differs.** A host that hashes a message with its `cache_control` field sees a new hash when the
client moves the mark. The text did not change. These cases model it as a message with a new content id. #20 and #21
have this one cause. #21 asks the library to take B\* from the usage when the hashes disagree. #20 asks it to credit a
split only when the client body would have written the tokens.

### Cases from context-guru#909 (`cachesplit` on a short conversation)

The split must be credited on a short conversation, and must not be credited when only a hash moved. Design
§5.1 states the rule. Two cases pin the two sides.

| Case ID | What happens | Result |
|---|---|---|
| `split/short-conversation/tail-changed` | The entry is 3,170 tokens: 3,000 stable, 150 volatile, 20 and 50 in messages. The client changes its system block. The provider reads 3,000 and writes 220. | The read is within the tolerance (3,000 + 128 + 60 = 3,188 >= 3,170) of the whole extent, but it stops at the split. B* stays before the system block. Split effect: 3,000 x ($3.75 - $0.30) = +$0.01035. |
| `split/tail-unchanged-hash-differs-system/no-effect` | The same shape. The system text is the same, but a cache mark moved onto it, so its hash differs. The provider reads all 3,170 and writes 50. | The read (3,170) passes the forwarded first difference (3,000). The hash difference moved no content. B* is the end of the extent. No split effect: the client body would have read 3,170 too. |

Before the fix for #909, the first case lost its effect: the B\* rule took the read as proof that nothing broke.
A first version of the fix booked a phantom 3,000-token effect (+$0.01035) in the second case. The guard case
pins that.

### Cases from accountant#42 and #43

| Case ID | Issue | What the spec requires | What the library did before the fix |
|---|---|---|---|
| `media/large-image-beside-text/5m` | #42 | A 250,000-byte image (1,000 tokens) beside text. The text ratio leaves the image out: 1,500 tokens over 6,000 text bytes = 0.25. Cutting 6,000 bytes saves 6,000 x 0.25 = 1,500 tokens. | Passed. It is the guard for the working case. |
| `media/big-image-small-conversation/bill-below-media-price/5m` | #42 | A 2,000,000-byte image (8,000 tokens at the library price) in a request billed 2,350. Text forwarded: 3,000 bytes, least 0.05 x 3,000 = 150 tokens. The media gets 2,200. The text cut of 7,000 bytes x 0.05 = 350 tokens, check `media_tokens`. Baseline 10,000 x 0.05 + 2,200 = 2,700; 2,700 - 2,350 = 350. | Nothing priced (`ratio_range`, saved 0). |
| `extent/no-breakpoint-long-body/hot/5m` | #43 | 200 messages of 100 tokens, no breakpoint. The provider read 20,000 tokens, so a 400-token message cut to 100 is past B\*: 300 tokens at the input tier, $0.0009. | The same result, in time that grew with the square of the position count. |

| `media/big-image-hot-request-op-over-media/5m` | #42 | Request 1 of a thread, hot, bill 2,350 below the image price (4,000). Text 10,000 bytes, least 500 tokens, media 1,850. The rewrite over the image is unpriced (`media_tokens`). Bill difference 500 + 3,700 - 2,350 = 1,850, all of it the removed image, so check 6 leaves it out and does not fail. | `conservation` failed too. |
| `media/big-image-host-tokens-stay-exact/5m` | #42 | The same cap, the host counted 1,600 and 800 tokens. Saved 1,600 - 800 = 800, exact, not unpriced. | New behavior, no earlier figure. |

The two `media/` cases above this row are first requests, where check 6 is skipped. That is why they did not show the conservation fault; the hot case does.

The shapes of #42 (Gemini `inlineData` and `inline_data`, Bedrock `source.bytes`, OpenAI `input_audio.data`, an
uppercase `data:IMAGE/` prefix) have no case. A case holds hashes and sizes, not message text (R2), so it cannot show
whether `NewBody` finds a payload. `TestMediaShapesAreDetected` in `internal/engine/media_shapes_test.go` holds each shape
with a 100,000-byte payload and the expected `Media` of 100,000. The cases use the media size a detected shape gives.

**Issues with no case, and why**

- **#10 (no breakpoints).** With no breakpoint every position counts as a breakpoint (design §5.1, §6.2). Cases
  `rewrite/no-breakpoint/input/5m` and `rewrite/no-breakpoint/cut-inside-cache/5m` and the Go tests in
  `internal/engine/nobreakpoint_test.go` cover it. The 128-token rounding rests on the extent tolerance and has
  no case of its own.
- **#12 (bad usage).** The fix is a new `Unpriced` reason. The spec does not name it. A case would invent the
  expected result.
- **#15 (minimum length).** Fixed with `EntryFacts.MinCacheable` (design §5.1, §6.2). Unit tests in
  `internal/engine/mincacheable_test.go` pin it.
- **#19 (`Interaction`).** Design §6.2 now reports the exact case (a span before the ping's extent). The unit test `interaction_test.go` holds the issue's numbers. A generated case waits for the Q1 decision.
- **#16 (the clock) has cases now.** It was fixed in accountant#16: a read in the usage overrules the clock (first
  up to 10 seconds past an `exact` TTL; accountant#41 removed the limit), an out-of-order `At` keeps the newer fingerprint, and a fork is seeded from
  `Thread.Parent` (design §5.2). The cases are in `test/cases/clock-*.json`.
- **#11, #13, #17, #18.** The fault is not a request sequence: a token count the host did not pass (#11), saved state
  (#13), the API shape (#17) and speed (#18).

## 9b. Cases from accountant#40 and #41

Two reviews of context-guru#768 and #893 found that the clock used one TTL for the whole request, and the TTL of the
current request. Six cases pin the fix. The first four have messages a = 2,000, b = 3,000, c = 2,000 tokens, and a change
that shrinks b by 2,000 tokens. The second request adds d = 500 tokens and replays the change. Its saving is 2,000
tokens: the read tier when the phase is hot, the write tier when it is cold. The last two cases have another shape,
described below the table. Prices are the fixture rates (read
$0.30/M, 5m write $3.75/M, 1h write $6.00/M).

| Case ID | Issue | What the spec requires | What the library did before the fix |
|---|---|---|---|
| `ttl/mixed-1h-head-5m-tail/read-after-10-minutes` | #40 | A 1h mark on b, a 5m mark on c. 10 minutes later the provider reads the 3,000-token head. Phase `hot`, saving 2,000 x $0.30/M = $0.00060 (read). | With `Facts.TTL` 5m: `cold`, a 1h write, 2,000 x $6.00/M = $0.01200 (20 times). |
| `ttl/5m-entry-asked-at-1h/cold-after-30-minutes` | #41 | A 5m entry, 30 minutes, the new request asks 1h. The entry is expired: `cold`, saving 2,000 x $6.00/M = $0.01200 (1h write). | `hot`, a read: 2,000 x $0.30/M = $0.00060. |
| `ttl/1h-entry-asked-at-5m/hot-after-10-minutes` | #41 | A 1h entry, 10 minutes, the new request has 5m marks and the provider reads 5,000. `hot`, saving $0.00060 (read). | `cold`, a 5m write: 2,000 x $3.75/M = $0.00750 (12.5 times). |
| `clock/read-beats-clock-past-ttl/hot` | #41 | A 5m entry, a gap of 5m30s, a billed read of 5,000. `hot`, saving $0.00060 (read). | `cold`, a 5m write: $0.00750. |

Two more cases came from review round 1 of the fix. They have the same a, b, c, d messages, and both are about a mixed
entry (a 1h mark on messages[1], a 5m mark on messages[2] or messages[3]):

- `ttl/mixed-dead-tail-read/hot-after-6-minutes` (#40). The change shrinks c from 2,000 to 500 tokens, so it saves
  1,500 tokens. r0 writes 5,500 tokens, 5,000 of them at 1h. At 6 minutes the 1h head is alive and the 5m tail is dead
  on the clock, but the provider billed a read of all 5,500 tokens. The read proves the tail was alive, so the
  boundary is messages[2] and the saving is 1,500 x $0.30/M = $0.00045 (read). Before the fix the extent stopped at
  the head, and the saving was a 5m write, 1,500 x $3.75/M = $0.005625 (12.5 times).
- `ttl/mixed-fork/seeded-while-head-alive` (#40). There is no change and no saving. A subagent forks from the mixed
  entry 10 minutes later and keeps the whole prefix. The 1h head (5,000 tokens) is alive, so the fork is seeded: hot at
  messages[1], no `penalty_unknown`. Before the fix the seed used the 5m entry TTL only, and the phase was unknown.

The case `clock/ttl-edge-past-margin/cold` (accountant#16) now bills no read at 11 seconds past the TTL. The old
version billed a read there and expected `cold`. That rule (a 10-second margin) is gone: a billed read beats the
clock at any gap.

## 9c. Cases from accountant#44 (input validation)

| Case ID | What the spec requires |
|---|---|
| `check/size-above-client-body/unpriced` | An operation reports 2e12 tokens (8e12 bytes) before and after, from a request whose client body is 80,000 bytes. It is `Unpriced` with `size_range`, and check 13 fails. A second operation (5,000 tokens saved at the write tier, +$0.01875) is priced as usual. |
| `check/size-above-client-body/keeps-active-change` | A change is active. A later request reports the same `ChangeID` with an impossible size. The bad report is `Unpriced` (`size_range`) and the active change is still applied again: 5,000 read tokens, $0.00150. |
| `check/size-after-inserting-operator/priced` | A retrieval operator inserts 25,000 tokens. The cmdfilter after it reports a `SizeBefore` of 100,000 bytes, above the 32,000-byte client body but inside the bound (132,000). It stays priced: net -5,000 write tokens, -$0.01875. |
| `check/malformed-rereport-keeps-insertion/priced` | Request 0 stores an active insertion of 25,000 tokens. Request 1 re-reports its `ChangeID` with an impossible `SizeBefore`, and an honest cmdfilter cuts the insertion to 5,000. The bad re-report is `size_range` and replaces nothing. The honest operation stays priced: saves 20,000 write tokens, the insertion causes 25,000, net -5,000 x $3.75/M = -$0.01875. |
| `check/honest-chain-beside-malformed-rereport/priced` | An active insertion of 25,000 tokens; a malformed re-report of its `ChangeID`; and two honest operations (an insertion of 22,500 tokens, a cut of 55,500 to 18,000). Only the re-report is `size_range`. The honest two stay priced: -22,500 +37,500 -25,000 = net -10,000 write tokens x $3.75/M = -$0.0375. |
| `check/bad-call-negative-output/unpriced` | A spend `Call` with `output: -5` is `Unpriced` with `bad_usage`, and the check fails. |
| `check/bad-call-negative-cost/unpriced` | A spend `Call` with `costUSD: -0.008` is `Unpriced` with `bad_usage`, and the check fails. |

A `DryRun` insertion (only its `SizeBefore` is bounded) has no case: an expected op has no `dryRun` field, so the conservation check of the harness would count its hypothetical cost. `TestDryRunInsertionStaysPriced` holds it.

The case format cannot carry the other inputs, so Go tests hold them (`internal/engine/validation_inputs_test.go`):
usage tiers above 2^40 and sums that would wrap an `int` (a case bills what its forwarded body holds), and
`NaN` or `Inf` in `CostUSD` (JSON has no such value).

## 9d. Cases from accountant#49 (a breakpoint the host adds)

| Case ID | What the spec requires |
|---|---|
| `markpremium/added-tail/hot/5m` | The client marks messages[0] (5,000 tokens). The host adds a mark at the last message. The provider reads 5,000 and writes 6,000. Client body: 6,000 input. `markPremium` moves 6,000 from input to write 5m: 6,000 x ($3.75 - $3.00)/M = -$0.00450. |
| `markpremium/added-tail/first-request/5m` | The same on a first request (phase unknown). The client body writes 5,000 and bills 6,000 as input, so the premium is the same, -$0.00450. |
| `markpremium/added-tail/hot/1h` | The same with 1h marks: 6,000 x ($6.00 - $3.00)/M = -$0.01800. |
| `markpremium/host-mark-is-client-mark/cold/5m` | The forwarded marks equal the client's. No `markPremium`. |
| `markpremium/with-mark-text/hot/5m` | The host reports a +4-token rewrite for the mark and adds the breakpoint. The operation prices its 4 tokens (write, -$0.000015). `markPremium` prices the 6,000 shared tokens (-$0.00450) and has the rewrite's `ChangeID`. |
| `markpremium/with-headttl/first-request/1h` | A `headttl` head (1,000, 1h) and a host 1h mark at the tail (2,000 after the client's 5m mark). `ttlPremium` books the head only, 1,000 x $2.25/M = -$0.00225. `markPremium` books 2,000 x $3.00/M = -$0.00600. No token is booked twice. |
| `markpremium/mixed-ttl/1h-inside-5m-last/5m` | The client marks tools[0]. The host marks system[0] at 1h and the last message at 5m. 1,000 tokens at 1h and 2,000 at 5m: -$0.00450. |
| `markpremium/mixed-ttl/5m-inside-1h-last/5m` | The host marks system[0] at 5m and the last message at 1h. 1,000 at 5m and 2,000 at 1h: -$0.00675. |
| `markpremium/with-headttl-and-adding-op/first-request/1h` | As the headttl case, plus an operation that adds 500 tokens inside the range. `ttlPremium` books the head only (-$0.00225), `markPremium` 2,000 tokens (-$0.00600), the operation 500 at 1h (-$0.00300). Total -$0.01125 = the bill difference. |
| `markpremium/headttl-after-client-mark/first-request/1h` | The client's last mark is before the head. `markPremium` books the head with the tail, 3,000 x $3.00/M = -$0.00900. No `ttlPremium`. |
| `markpremium/host-1h-mark-before-client-last/first-request/1h` | headttl, a host 1h mark at messages[0], the client's last mark at messages[2] (5m). The provider writes sys (1,000) and m0 (2,000) at 1h; the client body writes all at 5m. `ttlPremium` books all 3,000 tokens, 3,000 x $2.25/M = -$0.00675 (the head alone is 1,000). |
| `markpremium/adding-op-before-head/first-request/1h` | headttl and an operation that adds a 500-token tool before the head. The operation books its 500 at 1h (-$0.00300). `ttlPremium` books the 1,000-token head only (-$0.00225). Total = the bill difference. |
| `markpremium/host-1h-mark-on-evicted-entry/hot/1h` | The entry was lost early: the provider reads nothing and writes 5,000. The break is in the baseline. The host's 1h mark at messages[0] writes m0 at 1h where the client body wrote it at 5m. `ttlPremium` books 1,000 x $2.25/M = -$0.00225. |

The last three cases come from the review of accountant#50: the last two from round 3, and the evicted-entry case from round 4. `TestEveryTierMoveIsBookedOnce` (`internal/engine/oracle_test.go`) checks the same identity for 4,080 combinations (and four more sets of block sizes) against an independent oracle, in input-token units with the tier rates. Check 6 sums tiers in tokens, so it cannot see a move between tiers.

Every `markPremium` case states `from` and `to`: the range is `(from, to]`.

Not covered by a case: a removed client breakpoint (the inverse). It is out of scope; see the design, §4.4.

## 9e. Cases from accountant#52 to #56, and #136

| Case ID | What the spec requires |
|---|---|
| `markpayback/inside-previous-read/hot/5m` | The next request repeats the body of a host-added mark. The provider reads 11,000 and writes none: no `markPremium`. The client body reads 5,000 and bills 6,000 as input, so `markPayback` moves 6,000 input -> read, +$0.01620 (#52). |
| `markpayback/next-turn/hot/5m` | Turn 1, 40 s later, keeps the client mark and adds none. The provider reads 11,000. `markPayback` 6,000 x ($3.00 - $0.30)/M = +$0.01620 (#52). |
| `markpayback/next-turn/hot/1h` | The same at 1h. Premium -$0.01800, payback +$0.01620: net -$0.00180 over two turns, positive from turn 3 (#52). |
| `markpayback/next-turn-after-expiry/cold/5m` | Turn 1 is 6 minutes later. The entry expired: no payback, and the premium stays (#52). |
| `markpayback/client-moves-mark/hot/5m` | Turn 1 moves the client mark to the newest message. The client body has no entry at the host's mark: it reads 5,000 and writes 6,500. `markPayback` moves 6,000 5m write -> read, 6,000 x ($3.75 - $0.30)/M = +$0.02070 (#52). |
| `markpayback/client-moves-mark-hash-changes/hot/5m` | The same for a host that hashes `cache_control`: moving the client mark changes the hash of `messages[0]`. The provider reads all 11,000, so the full-read rule sets B* to the client's extent, `messages[0]`. The same +$0.02070 (#52). |
| `markpayback/host-entry-not-found/hot/5m` | The provider cannot find the host's entry (lookback). It reads only the client mark's 5,000: no payback (#52). |
| `markpayback/two-conversations-one-thread/hot/5m` | A main conversation (180,000 tokens) and a side conversation (61,000) take turns on one thread. Each request reads its own conversation's entry. The host adds no mark, so no request books a `markPayback`. Before the fix each side request booked about 61,000 tokens, 5m write -> read (#136). |
| `keepalive/ping-rescue-request-reads-less/5m` | The ping read 6,000, the request reads 2,000 after a client edit and writes 20,000. Rescue 2,000 x ($3.75 - $0.30)/M = +$0.00690 (#53). |
| `keepalive/ping-rescue-request-reads-more/5m` | The ping read 4,000, the request reads 6,000 and writes 20,000. Rescue 4,000 x $3.45/M = +$0.01380. Needs an explicit `PingRead` (#53). |
| `keepalive/ping-rescue-large-turn/1h` | A 1h entry, a ping at minute 58, the return at minute 70, writes 20,000. Rescue 6,000 x ($6.00 - $0.30)/M = +$0.03420 (#53). |
| `keepalive/no-ping-large-turn/no-rescue/5m` | The same request with no ping: no rescue. A big write alone never earns one (#53). |
| `check/size-before-at-client-body/priced` | `SizeBefore` equals the client body: priced, no check fails (#54). |
| `check/size-before-one-byte-above-client-body/unpriced` | One byte above: `size_range`. The honest operation beside it stays priced (#54). |
| `check/size-before-negative/unpriced`, `check/size-after-negative/unpriced` | A negative size is `negative_size` on `Unpriced`, with no check (design §6.5) (#54). |
| `split/both-halves-change/no-effect` | The stable half and the tail both change: no split effect (#55). |
| `split/mark-moves-after-first-request/no-effect` | Only a mark moves after a first-request miss: no split effect (#55). |
| `media/over-rewrite-tokens-one-side/unpriced` | A rewrite over media with `Size.Tokens` on one side: `media_tokens`, unpriced (#55). |
| `rewrite/no-cache-control/input/5m` | An explicit-marks provider, no `cache_control`, `MinCacheable` above the body: nothing is cached, no break, the cut saves 2,400 x $3.00/M = +$0.00720 (#55). |
| `ttl/1h-entry-prefix-changes/hot/1h` | A 1h entry alive at 20 minutes, the client edits message 0: hot, a break nobody caused (#56). |
| `ttl/1h-entry-replay/read-after-20-minutes/1h` | The replayed 2,000 tokens are a read, $0.00060, not a write (#56). |
| `ttl/1h-entry-expired/cold-after-70-minutes/1h` | Past the hour: cold, written at 1h, $0.01200 (#56). |
| `ttl/1h-ask-billed-5m/cold-after-10-minutes/5m` | A 1h ask the provider bills at 5m, with `EntryFacts.TTL` 5m: cold at 10 minutes, written at 5m, $0.00750 (#56). |
| `keepalive/ping-rescue-1h-head-5m-tail/tail-only/5m` | A 1h head, a 5m tail, a ping at minute 4, the return at minute 8: rescue on the tail only, +$0.00690 (#56). |
| `keepalive/ping-rescue-1h-thread/across-the-hour/1h` | A ping at minute 59, the return at minute 62: rescue 6,000 x $5.70/M = +$0.03420 (#56). |

## 9f. Cases for a client compaction (the end rule, §4.3)

A change ends when the client edits its body at or before the change, or compacts it. Until now no case
covered the end rule with a compaction. Each case reports one `cmdfilter` change on request 1 and applies
it again on request 2 (+$0.02625 as new content, +$0.00210 as a read), then the client changes its body.

| Case ID | What the spec requires |
|---|---|
| `client-compaction/ends-replay-then-new-change/hot/5m` | The client replaces message 0 with a summary and keeps the last two messages. The provider reads the system block and writes the rest. The old change has no operation on this request or after it, and nothing is replayed across the compaction. The break has an empty `ChangeID` and moves no tokens. Later the same operator shortens a new output: a new change, priced as new content (+$0.02625). |
| `client-compaction/trim-keeps-head-ends-replay/hot/5m` | The client drops m1 to m3 and keeps m0. The first difference is after m0 and before the change, so the change ended. The provider reads the system block and m0 (6,000 tokens) and writes the other 23,500. No operation, and the break moves no tokens. |
| `client-edit/rewrite-in-place-ends-replay/hot/5m` | The client rewrites m2 and keeps the body as long as before, so the change's position still exists. The change ended, with no operation. |
| `client-compaction/tail-edit-keeps-replay/hot/5m` | Negative control. The client rewrites m10, a message after the change. Nothing at or before the change moved, so the change goes on and is priced as a read again (+$0.00210). The break at m10 moves no tokens. The host reports an `auto` compaction here, so the record exists and its list of ended changes is empty. |
| `client-compaction/before-any-change/hot/5m` | A `manual` compaction on a thread where no change ran. The record exists with an empty list of ended changes. Nothing is priced. |
| `client-compaction/tail-compaction-ends-replay/hot/5m` | The client replaces m9 and m10 with a summary and keeps m0 to m8. No operation on this request. This case does not fail when the end rule is removed: with the client's own item forwarded, the change prices at zero either way. It checks the result, not the rule. |
| `client-compaction/two-compactions-each-ends-replay/hot/5m` | Two compactions (head, then middle) in one thread, with a new change after each. Each compaction ends only the change that was running, and each new change is priced as new content (+$0.02625). |

The first two cases end the change because its position no longer exists in the client body. The third ends
it through two rules at once: the client edit, and the restore check (the forwarded item has the client
item's size again, because the operator reported nothing on that request). A host that ends a change
forwards the client's item, so every valid request of this shape triggers both rules. No case can test the
client-edit rule alone. Breaking `clientEdited` on its own fails no case.

Not covered by a case: a compaction that a host forwards with a still-shortened item and no operation. That
is an inconsistent host report, and the sum check flags it.

## 9g. Cases from accountant#60 (a `defer_loading` deferral)

A host that defers tools leaves each definition in the body it forwards, and the provider bills a stub for it.
The host builds the forwarded `Body` as the billed prompt, so a deferred tool has the size of its stub (spec R56).
The deferral is then a shrink of `tools` positions. No new field is needed. Each case defers two tools
(750 and 500 tokens) to stubs of 10 tokens, a saving of 1,230 tokens.

| Case ID | What the spec requires |
|---|---|
| `rewrite/tool-defer-stubs/first-hot-cold/5m` | The first request writes the 1,230 tokens, the hot request reads them, and the cold request, 21 minutes later, writes them again. The sum check and the conservation check hold. The deferral breaks nothing. The cold request has one break, the expired entry, and it moves no tokens. |
| `rewrite/tool-defer-stubs/first-hot-cold/1h` | The same deferral under 1h breakpoints. The second request, 21 minutes later, is hot: a 5m entry would have expired, and the 1h entry has not. It reads the saving. The third request, after the 1h TTL, is cold and writes the saving at the 1h tier. |
| `rewrite/tool-defer-stubs/loaded-later/5m` | The model loads one deferred tool. Its full definition (750 tokens) enters a new message, a rewrite that makes the context larger (R33), with its own `ChangeID`. It is written, as a cost. The other stub keeps the deferral saving of 1,230 tokens. |

The unit tests in `internal/engine/deferral_test.go` cover two more situations. A host that builds the forwarded
`Body` from the wire bytes fails the `sum` check. A deferral with no `ChangeID` is not carried to the next request.

## 9h. Cases from accountant#70 (an in-place change that another operator took over)

Operator X shortens a message in place. Later, operator Y shortens the same message from the client's own size,
and X is no longer applied or reported. The forwarded message has Y's size: not the client's, and not X's size
after. X must end (design Q12). If it stays, the `sum` check counts both savings and fails on every later
request of the session.

| Case ID | What the spec requires |
|---|---|
| `inplace/taken-over-by-another-operator/cold-hot/5m` | Extract shortens m9 from 8,000 to 7,000 tokens (request 1). On request 2, after the entry expired, a sweep shortens m9 to 500 tokens. Only the sweep is priced (7,500 tokens written), and no check fails. On request 3 the sweep is applied again and is the only change left (7,500 tokens read). |

Cause B of the same issue has the same shape. A tail mark and a tool deferral rewrite one message (17,073 bytes).
The host keys the deferral's `ChangeID` on a hash of the message it read, in
`context-guru/proxy/accountant_envelope.go` (`messageOps`). When the mark moves, the deferral reads another
message, gets another `ChangeID`, and does not replace the old one. The mark, the old deferral and the new one
stay active, and on `main` the `sum` check reads `ops=-824 bodies=-381`: 443 bytes too many, the mark's 72 and
the old deferral's 371. The fix ends the old deferral, then the mark. `internal/engine/causeb_test.go` holds both
shapes: the same `ChangeID` (the mark stays) and the hashed `ChangeID`s.

Repro case A of the same issue is a change that adds content. The host adds two tool declarations after the
client's 7. The next request has no tools. The client removed the declarations that the added ones followed, so
both changes end (design Q12). On `main` the end rule looked for the item before them in the new, empty section,
found none, and kept both. The `sum` check then read `section=tools ops=-1285 bodies=0` on every later request.
`internal/engine/added_tools_test.go` holds this shape, the removal of only the client's last tool, and a negative
control (the client appends a tool, and the change stays). Its other tests cover the content that other changes
added before the position: an added item or a span that an earlier change added is taken out (the change stays),
and an item that a later change added is not taken out, on the same request or on a later one (the change ends).

The unit tests in `internal/engine/stale_inplace_test.go` cover the rest of the rule. A change in a chain stays,
also when the second operator reports spans or a wider range. Ending the last change of a chain ends every link.
The rule does not run when a splice is in the state.

### An in-place change whose item a later change deletes (accountant#108)

A pruner deletes the last tool, which holds the client's cache mark. It moves the mark onto the last tool it
keeps: an in-place change, reported once. On a later request the pruner deletes that tool too. The forwarded
body has no item for the mark move, so the restore check and the take-over rule have nothing to compare. If
the mark move stays, the `sum` check fails by the mark's bytes on every later request. The deletion read the
client's own bytes, so the mark move ended (design Q12).

| Case ID | What the spec requires |
|---|---|
| `inplace/deleted-by-a-later-change/cold-hot/5m` | Request 1 deletes nb (600 tokens) and moves the mark onto bash (+10). Request 2 deletes bash (800) and nb, and moves the mark onto read (+10). The bash mark move ends and has no operation. No check fails. Request 3 repeats the prune on a warm cache. |

The case models only the bytes of the mark (+10 tokens). Its breakpoints are not on a tool, because the end rule
does not read breakpoints.

The unit tests are in `internal/engine/deleted_inplace_test.go`. One test stores the deletion as active (its
request never reached `Compute`), and the mark move still ends. Three tests are negative controls:

- The pruner repeats the same prune. The mark move stays.
- A later operator deletes the mark move's output (its size before is the mark move's size after). That is a
  chain, and the mark move stays.
- A trimmer runs after a deletion and trims the next tool. It reports the deleted tool's index, because removals
  are not mapped. It did not read the client's bytes there, so it stays.

## 9i. Cases from accountant#70 (case D: media with no bytes)

A body can hold an image by url, an image by file id, or a PDF. Such a block has no payload bytes. The provider
bills it tokens all the same. The bill is then too high for the text bytes, and check 9 fails. Before the fix, the
reason was `ratio_range`, which says the bill is wrong. The bill was right. `NewBody` marks these blocks in
`PosHash.Unseen` (a host that builds its own `Body` sets it; the cases set it by hand, like `media`). The library then fails `media_unseen`, and prices nothing, as before.

Each case has one request. Forwarded text is 4,000 bytes. The bill is 12,000 tokens: 3.0 tokens a text byte, above 2.0.

| Case ID | What the spec requires |
|---|---|
| `media/unseen-url-image-too-many-tokens/5m` | An image by url. Check and reason: `media_unseen`. |
| `media/unseen-file-id-image-too-many-tokens/5m` | An image by file id. Check and reason: `media_unseen`. |
| `media/unseen-pdf-page-too-many-tokens/5m` | A PDF page, billed by page. Check and reason: `media_unseen`. |
| `media/unseen-small-base64-image-too-many-tokens/5m` | A small base64 image (1,000 bytes, 4 tokens). Its bytes are in the body, so the bill is not explained. Check and reason stay `ratio_range`. |

The exit for a host that knows the real count is `Size.Tokens` on the sizes of the range. The unit tests are in
`internal/engine/media_unseen_test.go`.

## 9j. Cases from accountant#77 (a count for each thinking block)

A host stores the `thinking_tokens` of the response that made each thinking block, and passes it when the block
comes back (`NewBodyCounted`, design D16). The cases set `PosHash.OpaqueCounted` and `PosHash.OpaqueTokens` by
hand. Text is 4 bytes a token. The operator drops one thinking block: its signature goes, and its text stays.

| Case ID | What the spec requires |
|---|---|
| `opaque/counted-thinking-blocks/5m` | Two counted blocks (1,000 and 300 tokens). The ratio takes the counts out: (3,900 - 300) / 14,400 = 0.25. The drop saves the block's own count, 1,000 tokens, not the 12 of the fixed price. On the second request the read extent is found with the counts, and the replay saves 1,000 at the read tier. |
| `opaque/counted-only-block-dropped/5m` | The operator drops the only counted block (1,000 tokens), so the forwarded body holds no count. The guard has nothing to test, and the drop saves 1,000 tokens. |
| `opaque/counted-size-opaque-tokens/5m` | One position holds two blocks (1,000 and 500 tokens). The size of the dropped block sets `Size.OpaqueTokens` 1,000, which wins over the body's count. The drop saves 1,000 tokens. |
| `opaque/counted-size-share/5m` | The same drop with no `Size.OpaqueTokens`, and equal counts (750 each). The size holds half the range's opaque bytes and gets half its count: 750 tokens. |
| `opaque/counted-thinking-media-capped/5m` | A counted block beside an image, with a bill below the media price. No room is left, so the counts are dropped. Check `media_tokens` fails, and `opaque_tokens` does not, because the media is the cause. |
| `opaque/counted-thinking-not-billed/5m` | A model that strips thinking. The count in the forwarded body (4,000) is above the room the bill leaves (2,928). The library drops the counts, uses the fixed price, and fails `opaque_tokens`. The drop saves 16 tokens. |

The unit tests are in `internal/engine/opaque_count_test.go`.

### A read that sets the TTL of the entry (accountant#105)

Source: a measurement on AWS Bedrock, 2026-11-19. The host sets `Provider.ReadSetsTTL` and `EntryFacts.PingTTL`.
Text is 4 bytes a token. Turn 9 caches 10,000 tokens at 5m. A ping at minute 4 reads them and writes nothing.

| Case ID | What the spec requires |
|---|---|
| `keepalive/ping-1h-read-rescue/readsettl/5m` | The ping asks 1h. Turn 10 at minute 25 is past the 5m TTL and inside the hour from the ping. The library credits one `rescue`: 10,000 tokens, write to read. It books no premium, because the ping wrote nothing. |
| `keepalive/ping-1h-read-rescue-ended/readsettl/5m` | The same ping, and turn 10 at minute 74, 70 minutes after the ping. The hour ended. The phase is `cold` and there is no rescue. |
| `keepalive/ping-1h-read/property-off/5m` | The same ping and turn 10, but the host does not set `ReadSetsTTL`. `PingTTL` is ignored. The 5m entry expired at minute 25: `cold`, no rescue. This is the behavior before the property existed. |

The unit tests are in `internal/engine/readsetsttl_test.go`. They also cover the return within 5 minutes
(no rescue), a later 5m read that sets the entry back to 5 minutes, and a 5m ping that shortens a 1h entry.

## 10. Limits of this document

- **The expected figures were computed by hand** from the spec's rules and the issue text. Cases 1, 3,
  9 and 16 pass the conservation check by hand. The others give tokens in words, not a full table,
  and need a number pass when they are written as JSON.
- **The situations are reconstructions.** Each takes its shape from the issue body. The token counts in
  cases 1, 3, 9 and 16 are mine, chosen to make the arithmetic readable. None of them is a figure from
  production traffic.
- **I did not read the code behind the issues**, so a claim such as "`LastPing` must move for a ping that
  wrote" is a requirement from the issue, not a check of the library.
- **Issue state is a snapshot of 2026-10-28.** #580, #567, #496, #493, #555, #199, #324, #696, #586,
  #481, #584 and #501 were open; the others were closed.
