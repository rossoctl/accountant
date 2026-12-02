# Events spec implementation plan

Cross-repo plan for implementing `docs/events/events.md`. Not yet started; nothing here is committed
behavior. Update checkboxes as work lands.

## Status check

- Accountant prerequisites from §10 are already done on `main`: `PingWindowID` exported, `CheckFailure`
  typed number fields, `Result.ActiveOps`/`OldestActiveTurns`.
- Cortex does **not** yet import `accountant`. The wiring in `cortex-wiring.md` has not landed, so all
  Cortex-side event work (Phase 3) is blocked on that first.

## Phase 1 — `accountant` repo: build the `events` submodule

§8's proposed API imports `go.opentelemetry.io/otel/log` and `attribute`, not stdlib, so it cannot live in
the root module (R3, `boundary_test.go`). Precedent: `metrics/` already does this as its own module
(`metrics/go.mod`, `replace accountant => ../`). Do the same for `events/`.

- [x] `events/go.mod`: module `github.com/rossoctl/accountant/events`, depends on `otel/log`,
      `otel/attribute`, replaces `accountant` with `../`. (PR, branch `feat/events-module-scaffold`)
- [x] `Hasher`/`NewHasher` (§5 keyed hashing).
- [x] `Producer`/`NewProducer`/`ResourceAttributes` (§6.1).
- [x] `Emitter`/`New`, `Names`, `WithNames`, `WithExtra`, `WithStatsInterval`, `WithStatsExtras` — scaffold
      only: option validation, envelope-only emission (`schema_version`, `event_id`, `producer.seq`),
      seq counting (E7), fail-open (E8). `WithMaxThreads` and `ForgetThread` deferred: no per-thread state
      exists yet because no request-body encoding exists yet.
- [x] `Request`/`Ping`/`Signal` types (shapes only, per §8); `HostFacts`/`PingHostFacts` declared as empty
      placeholder structs — fields land with each §6 group's encoding (follow-up PRs).
- [x] `Emitter.Request` / `.Ping` / `.Signal` / `.Close` / `.ExportErrorHandler` — envelope only, no
      §6.2–§6.13 field encoding yet. `.ForgetThread` not yet added (see above).
- [ ] Per-thread state for `common_prefix` (bounded by `WithMaxThreads`), `producer.seq` counters,
      periodic `accountant.stats` emission. (seq counting is done; `common_prefix` state and the
      periodic — as opposed to close-time-only — stats snapshot are still open.)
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
- [ ] Test fixtures from the §11 checklist: restart/new `run_id`, refused ping, rescue window, E2
      reflection test, fuzz test on attribute strings, failed `sum` check with numbers, one MCP tool
      request, each signal, a Cortex request a plugin denied (no `Compute`), host enum with no declared
      list.
- [ ] `docs/events/events.md`: flip §8 from "proposed" to implemented; record the left-to-builder
      decisions actually made.

## Phase 2 — `context-guru` repo

- [ ] Config: `events.enabled`, `events.endpoint`, `events.token`, `events.hash_key_file`,
      `events.hash_key_id`.
- [ ] Persisted `service.instance.id` on first start.
- [ ] Monotonic timing points (`t0`, last request byte, forward, connect, first byte, first token, end)
      and per-thread memory of previous `t0`/response end for the §6.4 gaps.
- [ ] Build `LoggerProvider` + OTLP/HTTP exporter + `events.NewProducer`/`ResourceAttributes`, construct
      the `Emitter`.
- [ ] Fill `HostFacts` from the proxy's request/response parsing and the engine's components/keeper.
- [ ] Emit `Ping` from the keeper's keep-alive decisions, `Signal` from `POST /signal`.
- [ ] Declare `Names` (operators, components, plugins, builtin tools, presets, per-component/plugin
      reasons, host enums) and the §6.12 extras (open question 7's `booked.*` dollar figures land here,
      as extras, for now).
- [ ] Hook `Close` into shutdown.

## Phase 3 — `cortex` repo (blocked on `cortex-wiring.md` landing + accountant import)

- [ ] Same config/timing/thread-memory scaffolding as Phase 2.
- [ ] Fill the schema from `SessionEvent` per the mapping table in §10 (session/request hashes, identity,
      client, route, timing, response, inference, tokens).
- [ ] `plugins` from `Invocations`, ping decisions from the `context-guru` plugin's keep-alive logic.
- [ ] No `Signal` events (no client-signal route today).
- [ ] Depends on open question 6: does the context-guru engine run inside Cortex via plugin (does Cortex
      send `cg.*` at all).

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
