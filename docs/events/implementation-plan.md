# Events spec implementation plan

Cross-repo plan for implementing `docs/events/events.md`. Phase 1 (the `events` module in this repo) is
done; Phases 2-4 (the other repos and the collector) have not started. Update checkboxes as work
lands.

## Status check

- Accountant prerequisites from §10 are already done on `main`: `PingWindowID` exported, `CheckFailure`
  typed number fields, `Result.ActiveOps`/`OldestActiveTurns`.
- Cortex does **not** yet import `accountant`. The wiring in `cortex-wiring.md` has not landed, so all
  Cortex-side event work (Phase 2, reordered ahead of the `context-guru` proxy integration) is
  blocked on that first.

## Phase 1 — `accountant` repo: build the `events` submodule

§8's proposed API imports `go.opentelemetry.io/otel/log` and `attribute`, not stdlib, so it cannot live in
the root module (R3, `boundary_test.go`). Precedent: `metrics/` already does this as its own module
(`metrics/go.mod`, `replace accountant => ../`). Do the same for `events/`.

- [x] `events/go.mod`: module `github.com/rossoctl/accountant/events`, depends on `otel/log`,
      `otel/attribute`, replaces `accountant` with `../`. (PR, branch `feat/events-module-scaffold`)
- [x] `Hasher`/`NewHasher` (§5 keyed hashing).
- [x] `Producer`/`NewProducer`/`ResourceAttributes` (§6.1).
- [x] `Emitter`/`New`, `Names`, `WithNames`, `WithExtra`, `WithStatsInterval`, `WithStatsExtras` — landed
      at scaffold time with option validation, envelope-only emission (`schema_version`, `event_id`,
      `producer.seq`), seq counting (E7), fail-open (E8). At that point `WithMaxThreads` and
      `ForgetThread` were deferred, since no per-thread state existed yet; both landed later, with the
      per-thread state below.
- [x] `Request`/`Ping`/`Signal` types (shapes only, per §8); `HostFacts`/`PingHostFacts` declared as empty
      placeholder structs — fields land with each §6 group's encoding (follow-up PRs).
- [x] `Emitter.Request` / `.Ping` / `.Signal` / `.Close` / `.ExportErrorHandler` — landed at scaffold time,
      envelope only. The §6.2–§6.14 field encoding and `.ForgetThread` landed later, with the two items
      below.
- [x] Per-thread state for `common_prefix` (bounded by `WithMaxThreads`, `threadstate.go`, a
      `container/list` LRU keyed on session+thread id), `producer.seq` counters, periodic
      `accountant.stats` emission. Landed with the field-encoding integration pass below.
- [x] PR #160 review round 1 (both reviewers blocking): fixed `hash_key_id` missing from the envelope,
      `ResourceAttributes` not re-checking formats (now drops an invalid field, E4), `events/`'s own
      boundary test (otel API only, never the SDK), `host/boundary_test.go` missing `events` in
      `excludedNested`, CI/release jobs and tags for `events/`, `RELEASING.md`/`README.md`/`CLAUDE.md`
      not mentioning `events/`, `ExportErrorHandler` sharing the `refused` counter with E7/E8 (now a
      separate `exportErrors` counter), `WithStatsExtras(nil)` accepted, `Request.Forward` renamed to
      `Forwarded` to match §8.
- [x] Field-encoding logic for every table in §6.1–§6.13, the §6.14 "fields not recorded" list, and the
      validation rules in §7 (E1 unknown enum → `other`, E3 filtering, E4 null vs zero, E7 seq-before-
      validation). Built across 6 parallel branches, one spec-group each, each landing in its own new
      files only (no shared file touched except the 3 small `emitter.go` additions the stats/ping/signal
      branch made: an `emitted` counter, a `started` timestamp, and the periodic-stats ticker), then one
      integration pass wired everything into `Emitter.Request`/`.Ping`/`.Signal`/`.Close` and
      `HostFacts`/`PingHostFacts` and resolved the cross-branch overlaps:
    - [x] §6.2 Identity, §6.3 Client/route (`identity.go`).
    - [x] §6.4 Timing, §6.6 Response, §6.6.1 Limits (`timing.go`, `response.go`).
    - [x] §6.5 Request structure, §6.5.1 Trigger, §6.5.2 Tool declarations (`structure.go`, `trigger.go`,
          `tooldecl.go`).
    - [x] §6.7 Tokens/cost, §6.8 Cache/acct result, §6.8.1 Failed checks (`tokenscost.go`,
          `cacheacct.go`, `failedchecks.go`).
    - [x] §6.9 Operations, §6.9.1–6.9.3 CG engine/components/keeper (`ops.go`, `cgengine.go`,
          `components.go`, `keeper.go`).
    - [x] §6.9.4 Plugins, §6.10 Ping, §6.11 Stats, §6.13 Signal, bounded per-thread state
          (`plugins.go`, `ping_encode.go`, `stats.go`, `signal_encode.go`, `threadstate.go`).
    - [x] Integration pass: cherry-picked all 6 branches onto one, deduped 3 independently-written
          `enumOrOther`-shaped E1 helpers and 2 independently-written `tierMap`/`jsonAttr` pairs down to
          one canonical copy each (kept the "always write every tier" `tierMapJSON` convention, since
          `TierTokens` is always fully computed; renamed the ops/cg-engine branch's own omit-zero
          versions to `opsTierMap`/`opsJSONAttr` rather than forcing a semantic merge — worth unifying
          later), deduped 3 test-helper collisions (`boolAttr`, `hasAttr`), added the two fields nobody
          claimed (`acct.interaction`/`acct.interaction_caused`, folded into `encodeCacheAcct`; the
          `cg.engine.config_hash` envelope field, now on `HostFacts.ConfigJSON` /
          `PingHostFacts.ConfigJSON`), and fixed 3 host-name mentions in non-test comments that only the
          root module's `TestNoHostNamesInGoFiles` catches (it doesn't run from inside `events/`, so no
          branch's own local check could have caught it). `body.out`/`common_prefix`/the per-thread
          state update are skipped when `resp.error_kind` is `denied` (request not forwarded, §6.5/§6.6).
          All green under `go1.26.4` (this repo's pinned version) and the newer local toolchain, with
          `-race`, at the repo root and in `host`/`metrics`/`events`.
    - [x] Review round 1 on PR #166 (both reviewers blocking, 12 findings, 8 confirmed by both):
          `Timestamp` was the emit time instead of the event's own time (`Request.Meta.At`/`Ping.Ping.At`,
          now with `ObservedTimestamp` set separately); §6.12 extras were declared but their values never
          encoded (new `extravalue.go`, real `stats.extra_dropped` counting, `WithStatsExtras` now
          actually called); `resp.tool_use_by` was missing entirely; `trigger.tool_results_by` (and the
          new `resp.tool_use_by`) carried raw host tool names instead of tool keys (new
          `(e *Emitter) toolKey`/`toolKeyMap` in `tooldecl.go`, allowlisted name else the declaration's
          hashed id); `acct.ops[].call.model` and `cg.ping.currency` had no format/enum check;
          `cg.components[].gates` keys and `plugins[].action` had no enum-value-format check (neither has
          a closed list, so a format check is what E1 can enforce); the per-thread `common_prefix` state
          kept a pointer into the host's own `Body` instead of a copy (E6: `threadstate.go`'s `put` now
          copies `Pos`); a ping (or request) on the primary thread with `ThreadID` `""` hashed `""` instead
          of normalizing to the literal `"main"`; the omit-zero tier-map convention
          (`opsTierMap`/`opsUsageTierMap`) was inconsistent with `cache.effects`/`acct.interaction`'s
          always-write-every-tier convention, now unified (`tierMap`, new `callUsageTierMap`,
          `acct.storage_tokens` always written too); `callMap` fabricated a `call` map with `"other"`/zero
          values when there was nothing to report, now `nil` in that case; no §7 E2 reflection test
          existed, now `e2_test.go` walks every host-facing input type by reflection and fails on a
          string-shaped field with no allowlist entry naming its rule. Round 2: both reviewers approved.
          Fix commit `f0122fd`, merged to `main` as part of PR #166 (`0eceb88`).
- [x] Test fixtures from the §11 checklist, now all landed. One thread of three requests with one ping
      and a rescue, a refused ping, two pings in one window and one rescue, a restart (new `run_id`), a
      fuzz test that no input string reaches an attribute unchecked, a failed `sum` check with its
      numbers, a request with one MCP tool, each signal, a plugin-denied request with no `Compute`, and a
      host enum with no declared list all landed in PR #172 (`test/events-s11-fixtures-v2`, merged
      `ccc93d9`); one request per `trigger.kind` and an extra of each type/an undeclared extra/a
      wrong-type extra were already covered by `trigger_test.go` and `extravalue_test.go` from PR #166;
      the E2 reflection test is `e2_test.go`, also from PR #166. §11 says "a Cortex request that a plugin
      denied"; this repo cannot build a Cortex request, so the fixture (`TestPluginDeniedRequestHasNoComputeButPluginEncodes`)
      uses a generic one instead — same shape, no Cortex-specific fields to assert.
- [x] `docs/events/events.md`: flip §8 from "proposed" to implemented; record the left-to-builder
      decisions actually made. Done in PR #171 (`docs/events-flip-s8`, merged `46f45a8`).
- [x] `body.out.prefix_at_messages` (§6.5): a `{hash, bytes}` entry at every position of the messages
      section, not only at breakpoints, gated behind the off-by-default `WithPrefixAtMessages` option
      (`structure.go`'s `encodePrefixAtMessages`, `emitter.go`).

## Phase 2 — `cortex` repo (blocked on `cortex-wiring.md` landing + accountant import)

Reordered ahead of the `context-guru` proxy integration (was Phase 3): Cortex is the priority
host. The blocker has not cleared yet — Cortex does not import `accountant` as of this writing
(no `cortex-wiring.md` wiring has landed) — so this phase cannot start until that import lands.

- [ ] Config: `events.enabled`, `events.endpoint`, `events.token`, `events.hash_key_file`,
      `events.hash_key_id`.
- [ ] Persisted `service.instance.id` on first start.
- [ ] Monotonic timing points (`t0`, last request byte, forward, connect, first byte, first token, end)
      and per-thread memory of previous `t0`/response end for the §6.4 gaps.
- [ ] Build `LoggerProvider` + OTLP/HTTP exporter + `events.NewProducer`/`ResourceAttributes`, construct
      the `Emitter`.
- [ ] Fill the schema from `SessionEvent` per the mapping table in §10 (session/request hashes, identity,
      client, route, timing, response, inference, tokens).
- [ ] `plugins` from `Invocations`, ping decisions from the `context-guru` plugin's keep-alive logic.
- [ ] No `Signal` events (no client-signal route today).
- [ ] Depends on open question 6: does the context-guru engine run inside Cortex via plugin (does Cortex
      send `cg.*` at all).

## Phase 3 — `context-guru` repo

A scoped sub-plan for this phase, mapped onto concrete context-guru files, is in context-guru's
own `docs/accountant/events-integration-plan.md` (written while this phase was still numbered
Phase 2; the phase number in that doc's text is now stale, the technical content is not).

- [ ] Config: `events.enabled`, `events.endpoint`, `events.token`, `events.hash_key_file`,
      `events.hash_key_id`.
- [ ] Persisted `service.instance.id` on first start.
- [ ] Monotonic timing points (same shape as Phase 2's) and per-thread memory of previous
      `t0`/response end for the §6.4 gaps.
- [ ] Build `LoggerProvider` + OTLP/HTTP exporter + `events.NewProducer`/`ResourceAttributes`, construct
      the `Emitter`.
- [ ] Fill `HostFacts` from the proxy's request/response parsing and the engine's components/keeper.
- [ ] Emit `Ping` from the keeper's keep-alive decisions, `Signal` from `POST /signal`.
- [ ] Declare `Names` (operators, components, plugins, builtin tools, presets, per-component/plugin
      reasons, host enums) and the §6.12 extras (open question 7's `booked.*` dollar figures land here,
      as extras, for now).
- [ ] Hook `Close` into shutdown.

## Phase 4 — Central collector infra

A different stack from the existing Prometheus one in `context-guru/deploy/central/` (push-based
metrics/dashboards). §9's collector is OTel-logs-over-OTLP → ClickHouse, for research queries. Needs its
own deploy path, e.g. `deploy/events-collector/`, same `deploy.sh`/`install.sh` pattern as `central`.

- [ ] Collector config: `otlp` receiver, `bearertokenauth` extension, `transform`/`filter` processor for
      E3, `clickhouse` exporter.
- [ ] ClickHouse DDL: `otel_logs` landing table (short TTL), 4 typed tables (`request_events`,
      `ping_events`, `signal_events`, `stats_events`) via materialized views.
- [ ] Curated views: `requests`, `request_shape`, `cg_requests`, the list-entry views (`ops`,
      `failed_checks`, `cache_effects`, `components`, `plugin_calls`, `tool_decls`), `pings`,
      `ping_windows`, `threads`, `signals`, `gaps`, `savings`.
- [ ] Access: per-researcher read-only accounts, TLS + VPN/SSO only, per-account resource quotas, hash
      key never stored in the DB.

## Before building: open questions (§12) worth resolving first

Cheap to answer now, expensive to rework later:

- [ ] #6 — Cortex and `cg.*`: does the engine run inside Cortex via the context-guru plugin?
- [ ] #2 — Consent model: per-user opt-in, or deployment owner decides?
- [ ] #3 — Who holds the hash key: per study, or per organisation?
- [ ] #7 — `booked.*`: real schema group, or stay as extras on each host?
