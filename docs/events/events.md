# The events module: one structural record for each request, each host call and each ping

Status: design, not implemented. Epic: [rossoctl/accountant#85](https://github.com/rossoctl/accountant/issues/85).

`accountant/events` turns each request, each model call that the proxy makes itself (a host call, §6.15), each
keep-alive ping decision and each client lifecycle signal that a proxy handles into one **structural event**. Each proxy exports its events to **one central collector**. Researchers read the
collected events to study usage patterns, find bottlenecks, and compare caching strategies.

It is a nested Go module, like [`metrics`](../metrics/metrics.md). The root module keeps importing only the standard
library (R3). The module imports OpenTelemetry **API** packages only (§3), never the SDK. The SDK, the exporter and the
collector address belong to the host.

![Laptops, each with an agent and a proxy, send OTel events to one Collector, which writes ClickHouse; researchers query it with SQL](architecture.svg)

Each user's laptop runs a proxy. The proxy forwards LLM traffic as usual and, after each response, emits one
structural event. All proxies export to one OpenTelemetry Collector, which writes one ClickHouse database.
Researchers query that database with SQL (§9).

## 1. Intent

- Researchers need per-request facts from real traffic: sizes, timings, token tiers, cache behaviour, and
  what context-guru and the keeper did. Counters (`metrics`) cannot answer questions about order, gaps or
  one thread's history. Events can.
- Two hosts produce the same kind of traffic: Cortex and the context-guru proxy. One schema, built in one
  module, keeps their events comparable.
- The data leaves the user's machine. So the events carry **structure only**: no text, no names that a
  user wrote, and no identifier in clear.

## 2. Goals, non-goals, anti-goals

Goals:

1. One event for each inference request, one for each model call that the host makes itself (including each
   keep-alive ping decision: sent, refused, failed), and one for each client lifecycle signal.
2. The same schema from Cortex and from the context-guru proxy.
3. A researcher can find every gap in the data: a lost event, a restart, a dropped batch.
4. A researcher can rebuild one thread's sequence of requests and pings, in order, with the idle gaps.
5. A researcher can join one user's sessions across machines, without knowing who the user is.

Non-goals:

1. Live dashboards and alerts. `metrics` does that.
2. Billing or the cost ledger. The event carries tokens; money is optional and never authoritative.
3. Replay of a request. No body is kept, so no request can be replayed.
4. A durable spool on disk. Version 1 buffers in memory only (§9). The schema does not depend on it.

Anti-goals (a failure even if the code works):

1. **Any text from a request or a response reaches the collector.** This includes tool names, file paths,
   model output, error messages from the provider, and host names of private gateways.
2. **A plain hash of an identifier.** The set of user ids is small, so a plain hash can be reversed by trying
   every candidate. All identifiers use a keyed hash (§5).
3. **The event changes the request path.** The emit must not block, must not do I/O, and must not fail a
   request.
4. **Silent gaps.** A drop that the data cannot show makes every rate wrong.

## 3. Constraints

- The host calls an **emit method** (`Request`, `Call`, `Ping`, `Signal`, §8) after the response is finished, never on
  the request path, like `metrics.Observe`.
- An emit method returns fast: no network call, and no lock held across I/O. The OpenTelemetry batch
  processor does the export.
- The module does not keep slices of the `Result` or of the `Body` after an emit method returns.
- The module imports `accountant` and three OpenTelemetry API packages: `go.opentelemetry.io/otel/log` (the
  logger), `go.opentelemetry.io/otel/attribute` (`ResourceAttributes`) and `go.opentelemetry.io/otel`
  (`ErrorHandler`). Nothing else outside the standard library, and never the SDK.
- Every timing that measures a duration comes from one process's monotonic clock. Wall-clock timestamps
  are for order and for joins only. Laptop clocks drift; durations across hosts are never computed.
- Off by default. The host turns it on with an endpoint and a hash key.

## 4. Approaches

| Approach | What it is | Trade-off |
|---|---|---|
| **A. OTLP log events (chosen)** | This module emits OTel log records. Each proxy exports OTLP. One central OpenTelemetry Collector writes columnar storage. | No collector code to write. Buffering is in memory only, so a long offline laptop loses events. `producer.seq` makes the loss visible. |
| B. Own exporter and own collector | HTTP/JSON batches, a disk spool, an ingest service. | Full control of buffering and exact drop counts. A service to write, run and secure, which repeats what the OTel Collector does. |
| C. Export Cortex session events | No new module. | The context-guru proxy gets nothing. The schema follows Cortex internals. |

Chosen: A. It needs no collector code, and both hosts already use OpenTelemetry. A disk spool can come later
without a schema change, because the gap fields (§6.1) do not depend on the transport.

## 5. Identifiers and the keyed hash

All identifiers that the user or the client chose go through one function:

```
id_hash(kind, value) = hex(HMAC-SHA256(key, kind + "\x00" + value)[:16])
```

- `kind` names what the value is: `user`, `session`, `thread`, `request`, `provider_request`, `tenant`,
  `project`, `workload`, `host`, `tool`, `prefix`, `change`, `config`, `call`, or `x.<key>` for a hashed extra. So
  equal values of different kinds do not collide.
- `key` is one secret for each **deployment** (one research study). Every proxy in the deployment has the same
  key, so one user hashes to the same value on every machine. Researchers never get the key.
- `hash_key_id` names the key on every event. A key rotation starts a new `hash_key_id`; hashes do not join across
  key ids. That is intended.
- The module computes the hash (`events.NewHasher(key, hashKeyID)`). Hosts never hash by themselves, so both hosts
  give the same value for the same input.

Where the user id comes from:

The host uses the first value that is set, from this order:

1. The host's own auth identity, when it has one (Cortex: `EventIdentity.Subject` / `Identity.Subject()`
   from an auth plugin).
2. Claude Code sends `metadata.user_id` as a JSON object string in the request body. When that object's
   `account_uuid` is not empty, the value is `a:<account_uuid>`.
3. Else, when the object's `device_id` is not empty, the value is `d:<device_id>`.
4. Else, for the older flat form `user_<hash>_account_<uuid>_session_<uuid>`, the value is
   `l:<the part before _session_>`.
5. The host may use the credential's stable id (an API key id, never the key), as today. This step
   applies to any request where steps 1 to 4 give nothing, Claude Code included; it is not limited to
   other clients. If none of these is set, `user_hash` is absent.

A `metadata.user_id` that matches neither the JSON object form (step 2 or 3) nor the flat form (step 4)
counts as unset, so the host falls through to step 5.

The `a:`, `d:` and `l:` prefixes keep the three Claude Code kinds from colliding with each other. They
also keep the three kinds from colliding with a plain credential id, as long as the host's credential id
never itself starts with `a:`, `d:` or `l:`.

Why the device id is in the rule: with an API key, Claude Code sends an empty `account_uuid`. Measured
2026-12-23 to 2026-12-30 on the central ClickHouse, 43,366 of 43,387 `accountant.request` rows had
`route.billing_mode = api`, and 21 had `subscription`. So the account part alone would leave `user_hash`
absent on about 99.95% of rows. Query behind the count:

```sql
SELECT LogAttributes['route.billing_mode'] bm, count()
FROM default.otel_logs
WHERE EventName = 'accountant.request'
  AND Timestamp >= '2026-12-23 15:19:00' AND Timestamp < '2026-12-30 15:19:00'
GROUP BY bm;
```

This query reproduces 43,366 / 43,387 only while the ClickHouse TTL still holds that window; the TTL can
later drop the rows it measured.

Limits of the device id: it names one Claude Code install, not one person. One person on two machines
gives two different hashes. A move from an API key to an OAuth sign-in also gives a new hash, because the
value moves from `d:` to `a:`. A move from a legacy session to the current form gives a new hash too,
because the value moves from `l:` to `a:` or `d:`. Hashes never join across `hash_key_id` values either
(above).

Thread ids: the accountant's `Thread.ID` and `Thread.Parent` may be host-made (`main`, `sub:3`) or may come
from the client. The module hashes both, except the literal `main`, which it keeps so a researcher can find
the primary thread. A host-made id is not stable across a restart: `sub:3` before and after a restart can be
two different threads. A researcher joins one conversation across a restart on `session_hash`, not on
`thread.id`.

## 6. The event schema

Each event is one OTel log record:

- `EventName` is `accountant.request`, `accountant.call`, `accountant.ping` (deprecated, §6.15.3),
  `accountant.signal` or `accountant.stats`.
- `Timestamp` is the wall time the event describes:
  - request: the receive time, at `t0` (§6.4);
  - call: the start time of the call; for a refused keep-alive, the decision time;
  - ping: the decision time, which is also the send time of a sent ping;
  - signal: the time the host accepted the signal;
  - stats: the time of the snapshot.

  Storage names this column `at` in every typed table (§9.1).
- `ObservedTimestamp` is when the emit method ran.
- The body is empty. All fields are log attributes. Nested groups are OTel map values. Lists are OTel slice
  values.

Notation: `?` marks a field that may be absent. Absent means **unknown**, never zero. A zero is a real zero.

A field or a group can also be absent because it **does not apply**: for example `body.out.*` on a request
that a plugin denied, or `cg.sweep.*` when the sweep did not run. Such a field says so in its Meaning, and
names the field that tells "does not apply" from "unknown". The rule for storage is in §9.1.
Source: **A** the accountant (`Body`, `Breakpoint`, `Usage`, `Result`), **H** the host, **M** this module.

Every field has one prefix, and one prefix is one concern:

| Prefix | Concern | Section |
|---|---|---|
| none, `producer.` | Envelope | §6.1 |
| none, `thread.` | Identity | §6.2 |
| `client.`, `route.`, `model.`, `params.` | Client and route | §6.3 |
| `time.` | Timing | §6.4 |
| `body.in.`, `body.out.` | Request structure | §6.5 |
| `trigger.` | Why the client sent the request | §6.5.1 |
| `tools.` | Tool declarations | §6.5.2 |
| `resp.` | Response | §6.6 |
| `limit.` | Rate-limit, subscription and budget headroom | §6.6.1 |
| `tokens.`, `cost.` | Billed tokens and cost | §6.7 |
| `cache.`, `acct.` | Cache state and the accountant result | §6.8, §6.9 |
| `cg.` | The context-guru engine, its components, the keeper and the keep-alive ping | §6.9.1–§6.10 |
| `call.` | A model call that the host makes itself | §6.15 |
| `plugins` | The Cortex plugins | §6.9.4 |
| `stats.`, `extras` | Producer stats | §6.11 |
| `x.` | Host extras | §6.12 |
| `signal.` | Client lifecycle signal | §6.13 |

A whole group is absent when it does not apply: for example `cg.sweep` when the sweep did not run, or
`plugins` on a context-guru proxy event. §6.14 lists the fields that are **not** recorded because another
field already gives them.

### 6.1 Envelope (every event)

The **producer** is the host process that emits the events: one context-guru proxy, or one Cortex, on one
machine. The envelope says which producer emitted a record, and where the record is in that producer's
sequence.

Fields on every record:

| Field | Type | Source | Meaning |
|---|---|---|---|
| `schema_version` | int | M | `1`. A new field does not change it; a changed meaning does. |
| `event_id` | string | M | Random 128-bit id, hex. Unique for each record. A researcher uses it to remove a record that the exporter sent twice. |
| `hash_key_id` | string | H | The name of the HMAC key that made the hashes of this record (§5). Not unique: every record of a deployment has the same `hash_key_id` until the key is rotated. Two hashes join only if their `hash_key_id` is equal. `NewHasher` accepts only `^[a-z0-9][a-z0-9_.-]{0,31}$`. |
| `producer.seq` | int | M | Starts at 1 for each `producer.run_id`, plus 1 for each event the module receives, all event kinds, before validation (E7). A gap in `seq` is a lost or refused event. |
| `cg.engine.config_hash` | string? | H→M | `id_hash("config", canonical JSON of the engine config)`. Same config, same value. On each record, because a hosted proxy can change a tenant's config inside one run: the host gives the config JSON in `HostFacts`, `CallHostFacts` and `PingHostFacts` (§8). Absent on a host with no engine, and on stats and signal records. |

Fields that do not change inside one run are **OTel resource attributes**, not record attributes. The host
puts them on the `LoggerProvider`'s resource (§9), so they are sent once for each export batch. The collector
stores them in the `ResourceAttributes` column, and the typed tables copy them to columns (§9.1):

| Resource attribute | Column | Source | Meaning |
|---|---|---|---|
| `service.instance.id` | `producer_id` | H | Random id of one install, kept on disk by the host. Not derived from the host name. `NewProducer` accepts only 32 hex characters. |
| `producer.run_id` | `producer_run_id` | M | Random id of one start of the host process. A restart gives a new `run_id`, and `producer.seq` starts again at 1. |
| `service.name` | `producer_kind` | H | `cortex` \| `context-guru-proxy`. |
| `service.version` | `producer_version` | H | Host version. `NewProducer` accepts only a version string (the `client.version` format, §6.3). |
| `producer.accountant.version` | `producer_accountant_version` | M | Accountant module version, read from `runtime/debug.ReadBuildInfo`. |
| `cg.engine.version` | `cg_engine_version` | H | context-guru engine version. Absent when the host has no engine. |

The OTel names `service.*` are used where OTel defines one, so other OTel tools read them too.

### 6.2 Identity (request, call, ping and signal)

| Field | Type | Source | Meaning |
|---|---|---|---|
| `user_hash` | string? | H→M | §5. Cortex: `EventIdentity.Subject`, else the `metadata.user_id` fallback. |
| `session_hash` | string | A→M | `RequestMeta.Session`. |
| `request_hash` | string | A→M | `id_hash("request", RequestMeta.RequestID)`. Hashed even though the proxy makes it, so a host that fills it from a header cannot leak that header. |
| `provider_request_hash` | string? | H→M | Hash of the provider's request id header. Lets a provider-side study join, with the key. |
| `tenant_hash` | string? | H→M | Hash of the account the host keys its state, caps and maps on. Hosted deployments only. `user_hash` is the person; `tenant_hash` is the account. |
| `project_hash` | string? | H→M | Hash of the project id. Tool filtering and tool deferral key their history on it. |
| `workload_hash` | string? | H→M | Cortex only: hash of `EventIdentity.AgentID`, else of the peer's SPIFFE id (`EventTLS.PeerSPIFFEID`). |
| `thread.id` | string | A→M | `main`, or the hash of `Thread.ID`. |
| `thread.parent` | string? | A→M | `main`, or the hash of `Thread.Parent`, as for `thread.id`; absent when the thread has no parent. So a subagent's `thread.parent` equals its parent's `thread.id`. |
| `thread.turn` | int | H | Index of this request in its thread, from 1. It counts within one `producer.run_id` only, and starts again after a restart. So `thread.turn = 1` does not prove a first request: a thread that continues after a restart also starts at 1. The first request of a thread is a request with no earlier request of the same `session_hash` and `thread.id` in any run (the `requests` view, column `first_of_thread`). |

Every identity field is a keyed hash (§5), so its name ends in `_hash`. `thread.id` is a hash too, except the
literal `main`.

`request_hash` and `provider_request_hash` name the same request, from two sides:

- `request_hash` is the **host's** id of the request (`RequestMeta.RequestID`). The host makes it; every
  request has one. It joins the records of this schema, for example a request to its `failed_checks`.
- `provider_request_hash` is the **provider's** id of the request, from its response header (Anthropic
  `request-id`, OpenAI `x-request-id`). It is absent when the request did not reach the provider. The key
  holder can compute it from a provider log or a support ticket, and so find the request in the data.

A ping carries the identity fields and `thread.*` without `request_hash` and `thread.turn`. A sent ping has its
own `provider_request_hash`; a refused ping has none. A call carries the same fields as a ping: its own
`provider_request_hash`, and no `request_hash`. Its parent request is `call.parent_request_hash` (§6.15). A signal carries the identity fields without
`request_hash`, and no `thread.*` (§6.13).

### 6.3 Client and route (request)

| Field | Type | Source | Meaning |
|---|---|---|---|
| `client.name` | enum | H | `claude-code` \| `codex` \| `other`. Parsed from `User-Agent`. Cortex: `EventClient.Name`. |
| `client.version` | string? | H→M | Version of a known agent only. The module keeps it only if it matches `^\d+\.\d+\.\d+([-.][0-9A-Za-z.]{1,16})?$`; otherwise the field is absent. Absent for `other`. |
| `route.provider` | enum | H | `anthropic` \| `openai` \| `bedrock` \| `vertex` \| `gateway` \| `other`. |
| `route.dialect` | enum | H | `messages` \| `chat` \| `responses` \| `completions` \| `other`. |
| `route.host_hash` | string | H→M | Hash of the upstream host. A private gateway name never leaves in clear. |
| `route.billing_mode` | enum | A | `api` \| `subscription` \| `unknown`. |
| `route.redirected` | bool? | H | A plugin sent the request to another host than the client asked for (Cortex `RequestedHost`). The requested host is not sent. |
| `model.requested` | string | H | Model the client asked for. |
| `model.sent` | string | A | `RequestMeta.Model`. |
| `model.key` | string? | A | `RequestMeta.ModelKey`: the model apart from the spelling of its id. For example `claude-sonnet-4-5`, `claude-sonnet-4-5-20250929` and a gateway's `aws/…` id of the same model can share one key. The accountant compares the key, not the id, when it decides whether the model changed. Absent when the host gives none. A host can use `accountant.ModelKeyOf(id)` to compute one from a provider's model id, and pass the result as `RequestMeta.ModelKey`; the accountant does not call it on its own. |
| `model.context_window` | int? | H | The model's context window in force for this request, in tokens (for example 200,000, or 1,000,000 with the 1M option). Not the size of this request; that is `body.out.*.S.tokens`. Every window share needs it. |
| `model.context_window_exact` | bool? | H | The window comes from the model catalogue, not from a default guess. |
| `params.stream` | bool | H | |
| `params.max_tokens` | int? | H | |
| `params.effort` | enum? | A | `RequestMeta.Params["effort"]`: `low` \| `medium` \| `high` \| `xhigh` \| `max` \| `other`. |
| `params.thinking_mode` | enum? | H | `enabled` \| `adaptive` \| `disabled` \| `between_tools` \| `other`. |
| `params.thinking_budget` | int? | H | |
| `params.tool_choice` | enum? | H | `auto` \| `any` \| `tool` \| `none` \| `other`. The tool name is not sent. |
| `params.temperature` | float? | H | |
| `params.top_p` | float? | H | |
| `params.retry` | int? | H | Client retry count (`x-stainless-retry-count`), when the client sends it. |

Model ids are provider catalogue names, not user text. The module accepts only strings that match
`^[A-Za-z0-9._:/@-]{1,96}$`; any other value becomes `other`.

### 6.4 Timing (request)

All `_ms` fields are durations on the proxy's monotonic clock, from `t0` = the proxy read the first byte of
the request. The wall time at `t0` is the record `Timestamp` (`at` in storage); it is not sent a second time.
The wall time of the forward is `at` + `body_read_ms` + `pipeline_ms`.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `time.tz_offset_min` | int? | H | The user's offset from UTC, in minutes. Gives the local hour and the day of the week. |
| `time.body_read_ms` | int | H | `t0` to the last request byte. |
| `time.pipeline_ms` | int? | H | Last request byte to the forward. Includes compaction. Does not apply when the request was not forwarded (`resp.error_kind` `denied`). |
| `time.cg_engine_ms` | int? | H | context-guru engine time inside `pipeline_ms`. |
| `time.connect_ms` | int? | H | Dial and TLS to upstream; absent when a pooled connection was used. |
| `time.ttfb_ms` | int? | H | Forward to the first response byte. |
| `time.first_token_ms` | int? | H | Forward to the first content delta (stream only). |
| `time.response_end_ms` | int? | H | Forward to the last response byte. Does not apply when the request was not forwarded. |
| `time.total_ms` | int | H | `t0` to the last byte sent to the client. Cortex: `SessionEvent.Duration`. |

The idle gaps are not sent. The `requests` view computes them from the previous request of the same
thread: the same `(producer_id, producer_run_id, session_hash, thread_id)` (§9.1). `thread_id` alone is not
enough, because `main` is the id of the main thread in every session.

| View column | Computed as |
|---|---|
| `gap_prev_start_ms` | This `at` minus the previous request's `at`. The accountant measures the cache gap the same way. |
| `gap_prev_end_ms` | This `at` minus (the previous request's `at` + `time.total_ms`). The user's think time plus tool time. |
| `gap_last_ping_ms` | This `at` minus the `at` of the last sent ping of the thread in the gap. |

These are wall-clock differences on one machine. A clock step between two rows makes one gap wrong. The view
sets a gap to NULL when the run changed, or when the `gaps` view has a missing `producer.seq` between the two
rows: the lost record may be a request of this thread. A missing seq of another thread also gives NULL, so
the rule loses some good gaps, but never keeps a wrong one.

### 6.5 Request structure (request)

Two copies: `body.in.*` is the body the client sent; `body.out.*` is the body that went upstream. Both come
from the accountant `Body` values the host already builds with `NewBody`. `body.out.*` does not apply when
the request was not forwarded (`resp.error_kind` `denied`).

For each section `S` in `tools`, `system`, `messages`:

| Field | Type | Source | Meaning |
|---|---|---|---|
| `<copy>.S.count` | int | A | Positions in the section: the next section's `Body.Start` offset (or `len(Body.Pos)`) minus this one's. |
| `<copy>.S.bytes` | int | A | Sum of `PosHash.Bytes`. |
| `<copy>.S.media_bytes` | int | A | Sum of `PosHash.Media`. |
| `<copy>.S.tokens` | int? | H | Tokens of the section. Absent when the host did not count them. |
| `<copy>.S.max_bytes` | int | A | Largest position in the section. |

One field for each copy, not for each section:

| Field | Type | Source | Meaning |
|---|---|---|---|
| `<copy>.tokens_basis` | enum? | H | How `S.tokens` was counted: `provider` (the provider's count call, exact) \| `estimate` (a local estimate) \| `other`. |

A **position** is one entry that the host gives to `NewBody(tools, system, messages)`: one tool declaration,
one system block, or one message. `Body.Start` gives the first position of each section.

Example: the host calls `NewBody` with 3 tool declarations, 2 system blocks and 5 messages. Then
`Body.Start = [0, 3, 5]` and `len(Body.Pos) = 10`, so:

```
body.in.tools.count    = 3 - 0  = 3
body.in.system.count   = 5 - 3  = 2
body.in.messages.count = 10 - 5 = 5
```

If context-guru removed one tool and two messages, `body.out.tools.count = 2` and `body.out.messages.count = 3`.

`S.tokens` is a count of tokens, not a byte figure. `tokens_basis` says if the provider counted them
(exact) or the host estimated them. A researcher who needs exact figures keeps only `provider`.

Message shape, counts only (`body.in.*` and `body.out.*`), source H:

| Field | Meaning |
|---|---|
| `<copy>.msg.user`, `.assistant` | Messages by role. |
| `<copy>.blk.text`, `.tool_use`, `.tool_result`, `.thinking` | Content blocks by type. |
| `<copy>.blk.image.base64`, `.url`, `.file` | Image blocks by source. A url or file source has no bytes in the body. |
| `<copy>.blk.document.base64`, `.url`, `.file`, `.text` | Document blocks by source. |
| `<copy>.tool_result.bytes`, `.tool_result.max_bytes` | Size of tool results, total and largest. |
| `<copy>.opaque_bytes` | Bytes the provider bills but the client cannot read: thinking signatures, `redacted_thinking.data`, OpenAI `encrypted_content`, Gemini `thoughtSignature`. They change the ratio of tokens to bytes. |

The role sequence is **not** recorded.

Example. The client sends these 5 messages:

| # | Role | Content blocks |
|---|---|---|
| 1 | user | 1 text ("fix the bug"), 1 image (base64, 80,000 bytes) |
| 2 | assistant | 1 thinking (with a signature of 1,200 bytes), 1 text, 2 tool_use (`Read`, `Bash`) |
| 3 | user | 2 tool_result: `Read` (4,800 bytes), `Bash` (600 bytes) |
| 4 | assistant | 1 text |
| 5 | user | 1 text |

The host counts them like this. Only the numbers are sent:

```
body.in.msg.user              = 3      messages 1, 3, 5
body.in.msg.assistant         = 2      messages 2, 4
body.in.blk.text              = 4      one each in messages 1, 2, 4, 5
body.in.blk.thinking          = 1      message 2
body.in.blk.tool_use          = 2      message 2
body.in.blk.tool_result       = 2      message 3
body.in.blk.image.base64      = 1      message 1
body.in.tool_result.bytes     = 5400   4,800 + 600
body.in.tool_result.max_bytes = 4800   the Read result
body.in.opaque_bytes          = 1200   the thinking signature
body.in.messages.media_bytes  = 80000  the image (§6.5, from NewBody)
```

So a researcher sees that the conversation has one tool loop, one image and one thinking block. The text and
the file contents are not sent. A tool name is sent only if it is on the built-in allowlist (§6.5.2).

Cache structure:

| Field | Type | Source | Meaning |
|---|---|---|---|
| `<copy>.breakpoints` | list of `{section, index, ttl}` | A | `Breakpoint` values. Positions only. |
| `<copy>.prefix_at_breakpoints` | list of string | A→M | `id_hash("prefix", PosHash.Hash)` at each breakpoint. Equal values mean an equal prefix, across requests and users of the deployment. |
| `<copy>.prefix_at_messages` | list of `{hash, bytes}` | A→M | At every position of the `messages` section: `hash` is `id_hash("prefix", PosHash.Hash)` at that position (same hashing as `prefix_at_breakpoints`); `bytes` is the cumulative byte count of the whole body (`tools`, `system` and `messages`) from position 0 up to and including it. Equal hashes mean an equal prefix up to that message, at message granularity rather than only at breakpoints. `body.out` only; sent only when the host turns this on (off by default, since a long thread's full list adds noticeably to every request). |
| `<copy>.common_prefix` | `{section, index, bytes}`? | M | Longest prefix shared with the previous forwarded body of the thread, from the cumulative hashes. Absent on the first request. |

### 6.5.1 Trigger (request)

What made the client send this request. The host derives it from the structure of the client body, and from
the previous request of the thread. It reads no text.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `trigger.kind` | enum | H | See the table below. |
| `trigger.basis` | enum | H | `structure` (from the body shape), `header` (the client said so), `heuristic` (a size or timing rule), `other`. Researchers can filter out `heuristic`. |
| `trigger.tool_results_by` | map tool key → int | H→M | `tool_result` blocks in the last user message, by tool (tool key: §6.5.2). The total is the sum of the map. Empty when the last user message has no `tool_result`. |
| `trigger.tool_errors` | int? | H | Of those, how many have `is_error` set. |
| `trigger.tool_result_bytes` | int? | H | Bytes of those blocks. |
| `trigger.parallel` | bool? | H | The previous response asked for more than one tool call, and this request returns them together. |

`trigger.kind` values:

| Value | Rule (the host checks in this order; the first match wins) | Basis |
|---|---|---|
| `retry` | The client body hash equals the previous request's in the thread, or the client sent a retry count above 0. | `structure` or `header` |
| `compaction` | The host set `RequestMeta.Compaction` on this request. | as the host knows it |
| `subagent_start` | First request of a thread that has a `Thread.Parent`. | `structure` |
| `side_call` | A request outside the main loop: no tools and at most 2 messages in a thread that had tools, such as a title or summary call. | `heuristic` |
| `background` | The last user message reports that a background task finished. | `structure` |
| `teammate` | The last user message carries a message from another agent of the same team. | `structure` |
| `tool_result` | The last message is a user message whose blocks are all `tool_result`. | `structure` |
| `user_prompt` | The last message is a user message with at least one text or media block and no `tool_result`. | `structure` |
| `mixed` | The last user message has both `tool_result` and text blocks (a user interjection during a tool loop). | `structure` |
| `continuation` | The last message is an assistant message (prefill), or the previous response stopped with `pause_turn` or `max_tokens`. | `structure` |
| `other` | None of the above. | |

Example. The previous response asked for two tools, `Read` and `Bash`. The client runs both and sends the
results in one user message. The `Bash` result has `is_error` set:

```
trigger.kind              = tool_result     the last user message holds only tool_result blocks
trigger.basis             = structure
trigger.tool_results_by   = {Read: 1, Bash: 1}   2 results
trigger.tool_errors       = 1
trigger.tool_result_bytes = 5400
trigger.parallel          = true            two tool calls, returned together
```

With the gap since the previous response (`gap_prev_end_ms`, §6.4), the trigger separates different waits:

- `tool_result`: the gap is mostly tool execution time.
- `user_prompt`: the gap is the user's think time.
- `background`, `teammate`: the gap is the time of work that ran outside this thread.

Keep-alive pings are not requests and have their own event (§6.10). A ping never has a `trigger`.

### 6.5.2 Tool declarations (request)

`tools.decl` is a list, one map per tool declaration in the **client** body, in order, then one map per
declaration that the host added. The forwarded body has no list of its own: `state` says what happened to each
declaration on the way upstream. So one list shows both bodies, and `body.out.tools.count` equals the entries
whose `state` is `sent` or `added`.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `id` | string | H→M | `id_hash("tool", name + "\x00" + canonical JSON of the input schema)`. The same declaration has the same id across requests and users. |
| `name` | enum? | H→M | The tool name, only if it is in the client's built-in allowlist (`Names.BuiltinTools`: `Bash`, `Read`, `Grep`, …). Absent for every other tool. |
| `kind` | enum | H | `builtin` \| `mcp` \| `custom` \| `other`. |
| `bytes` | int | H | Size of the declaration. |
| `tokens` | int? | H | Measured tokens of the declaration. |
| `state` | enum | H | `sent` (in the forwarded body) \| `deferred` (held back for a later load) \| `removed` (filtered out) \| `added` (not in the client body: the host added it to the forwarded body, for example its own tool search). |
| `search` | bool | H | The declaration is a tool-search tool: a provider's server tool of a tool-search type, the client's own tool search, or the host's. A provider accepts at most one in a request. |

`tools.decl` is a list, so storage cannot tell "no tools" from "unknown" (§9.1). `tools.decl_known` (bool, H)
is true when the host parsed the declarations; an empty list with `tools.decl_known` true means no tools.

A **tool key** is the allowlisted `name` when there is one, else the `id`. `trigger.tool_results_by` and
`resp.tool_use_by` use tool keys, so they join to `tools.decl`.

The name of an MCP or custom tool is chosen by a user or a server, so it never leaves in clear (anti-goal 1).

### 6.6 Response (request)

| Field | Type | Source | Meaning |
|---|---|---|---|
| `resp.status` | int | H | Status sent to the client. |
| `resp.error_kind` | enum? | H | `upstream_timeout` \| `upstream_refused` \| `upstream_dns` \| `upstream_tls` \| `upstream_error` \| `client_canceled` \| `proxy_error` \| `rate_limited` \| `overloaded` \| `denied` \| `other`. `denied`: a gate refused the request, and it did not go upstream (Cortex `Phase=denied`); the gate is the `plugins` entry with `action` `deny` (§6.9.4). Never the error text. |
| `resp.stop_reason` | enum? | H | `end_turn` \| `tool_use` \| `max_tokens` \| `stop_sequence` \| `pause_turn` \| `refusal` \| `other`. |
| `resp.bytes` | int? | H | Response body bytes as received from upstream. Does not apply when the request was not forwarded. |
| `resp.blk.text`, `.thinking` | int? | H | Output blocks by type. |
| `resp.tool_use_by` | map tool key → int | H→M | The tool calls of the response, by tool (§6.5.2). The number of tool calls is the sum of the map. The tool the agent waits for is here. |
| `resp.sse_buffered` | bool? | H | The host buffered the stream before it sent it to the client. This adds latency. |

### 6.6.1 Limits (request)

Headroom at the response. The host reads it from the provider's response headers, or from its own budget:

- `limit.api.*`: the API rate-limit headers, `anthropic-ratelimit-{input-tokens,requests}-{remaining,limit}`
  (and the provider's equivalents). `left_pct` is `remaining / limit`.
- `limit.sub.*`: the subscription headers, `anthropic-ratelimit-unified-{5h,7d}-{utilization,reset,status}`.
  They are present only on a subscription login.
- `limit.budget.*`: the host's own daily budget, when it has one.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `limit.api.tokens_left_pct` | int? | H | Remaining input-token limit, percent. |
| `limit.api.requests_left_pct` | int? | H | The same for requests. |
| `limit.sub.5h.util_pct` | int? | H | Subscription 5-hour window: the used share, percent. The header gives a 0..1 fraction. |
| `limit.sub.5h.reset_at` | timestamp? | H | When the 5-hour window resets. The header gives a Unix time. |
| `limit.sub.5h.status` | enum? | H | `allowed` \| `allowed_warning` \| `rejected` \| `other`. |
| `limit.sub.7d.util_pct`, `.reset_at`, `.status` | | H | The same for the 7-day window. |
| `limit.budget.used_pct` | int? | H | Share of the host's daily budget used. Cortex: `cost` event, `DailyTotalUSD / DailyMaxUSD`. |

On a subscription, a saving matters most near the plan limit. So `limit.sub.*` sets the value of every lever
there.

### 6.6.2 Provider error class (request and call)

An upstream error has a class. The host reads it from the error response with its own classifier. The class has
no text: the error message can quote tool names, field paths and parts of the input (anti-goal 1). So the host
keeps only the provider's error type, a fixed class, and the numbers that the message states.

The request uses the prefix `resp.error.`. The call event (§6.15) uses `call.error.` with the same members.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `resp.error.provider_type` | enum? | H | The provider's `error.type`: `invalid_request_error` \| `authentication_error` \| `permission_error` \| `not_found_error` \| `request_too_large` \| `rate_limit_error` \| `api_error` \| `overloaded_error` \| `billing_error` \| `timeout_error` \| `server_error` \| `insufficient_quota` \| `other`. |
| `resp.error.class` | enum? | H | `prompt_too_long` (the prompt is over the model's limit) \| `max_tokens_too_large` (`max_tokens` is over the model's limit) \| `request_too_large` (the body is over the size limit) \| `other`. Absent when the host did not classify the error. |
| `resp.error.prompt_tokens` | int? | H | The prompt size that the message states, in tokens. |
| `resp.error.max_tokens` | int? | H | The `max_tokens` that the message states. |
| `resp.error.limit_tokens` | int? | H | The limit that the message states, in tokens (for example the context window). |

The host fills `ResponseFacts.Error` (and `CallFacts.Error`, `LateCallInput.Error`) with
`events.ErrorClass(providerType, class, promptTokens, maxTokens, limitTokens)`. It is the one mapping from
a classifier's result to the group:

- If both strings are empty and no number is kept, it gives nil. The group is absent, not empty.
- A number of 0 or less is absent: the message did not state it.
- A number above the `int` range (only on a 32-bit build) is absent too. The function never gives a cut
  number.
- The strings pass unchanged. The encoder applies the allowlists above.

A host with `providerfacts.ClassifyProviderError` (§10) passes the fields of its result in order:
`events.ErrorClass(pe.Type, pe.Class, pe.PromptTokens, pe.MaxTokens, pe.Limit)`.

`resp.error_kind` (§6.6) stays a closed list of kinds: transport failures, host failures and the upstream error status (`rate_limited`, `overloaded`, `upstream_error`). `resp.error.*` adds the class beside it. A
mid-stream error on a 200 stream is out of scope in this version.

### 6.7 Tokens and cost (request)

`tokens.*` are token counts that the provider reported in its usage. They are absent when the response has
no usage (an upstream error, a denied request); a 0 is a real 0. `cost.*` are money, computed by the host.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `tokens.input` | int? | A | `Usage.Input` (uncached). |
| `tokens.cache_read` | int? | A | `Usage.CacheRead`. |
| `tokens.cache_write_5m` | int? | A | `Usage.CacheWrite - Usage.CacheWrite1h`. |
| `tokens.cache_write_1h` | int? | A | `Usage.CacheWrite1h`. |
| `tokens.output` | int? | H | Output tokens, including reasoning. |
| `tokens.reasoning` | int? | H | Reasoning part of output, when the provider says. |
| `cost.amount` | float? | H | Only if the host has a `Pricer` and `route.billing_mode` is `api`. In the unit `cost.currency`. Never authoritative. |
| `cost.estimated` | bool? | H | The `Pricer` said estimated. |
| `cost.source` | enum? | H | `gateway` (the gateway's own figure) \| `modelled` (priced from tokens). Cortex: `cost.Source`. |
| `cost.provenance` | enum? | H | `authoritative` \| `configured` \| `discovered` \| `bundled`. Cortex: `cost.Provenance`. |
| `cost.currency` | enum? | H | `usd` \| `credits` \| `other`. The unit of `cost.amount` and of the booked extras. Present whenever the record has a money field; absent only when it has none. |
| `cost.refused` | enum? | H | The host refused a cost figure: `cost_implausible` \| `usage_implausible` \| `incomplete` \| `other`. Cortex: `cost.RejectedReason`, `cost.Incomplete`. |

### 6.8 Cache state and accountant result (request)

`cache.*` (except `cache.host_*`), `acct.*` and `acct.ops` come from the `Result` of `Compute`. A host does not
call `Compute` for a request that failed before a response, or that a plugin denied (cortex-wiring.md §W5.3, "A failed request").
On such a request these fields do not apply, and `acct.computed` is false. Storage keeps them `Nullable` for
this reason (§9.1).

| Field | Type | Source | Meaning |
|---|---|---|---|
| `acct.computed` | bool | M | The host gave a `Result` (`Request.Result` is not nil). When false, every field below that comes from `Result` does not apply. `cache.host_*`, `acct.estimate_held` (H) and the `EntryFacts` fields (`cache.entry_ttl_s`, `cache.lifetime`, `cache.min_cacheable`, `cache.shared_warm`) still apply when the host has them. |

| Field | Type | Source | Meaning |
|---|---|---|---|
| `cache.phase` | enum | A | `Result.Phase`: `hot` \| `cold` \| `unknown`. |
| `cache.host_phase` | enum? | H | The host's own cold decision: `hot` \| `cold` \| `unknown`. A difference from `cache.phase` shows that the host's cold clock and the accountant disagree. |
| `cache.host_miss_reason` | enum? | H | The host's label for a cache miss. Kept next to `cache.effects`, so a wrong label can be found. |
| `cache.entry_ttl_s` | int? | A | `EntryFacts.TTL` in seconds. |
| `cache.lifetime` | enum | A | `exact` \| `minimum` \| `unknown`. |
| `cache.min_cacheable` | int? | A | `EntryFacts.MinCacheable`. |
| `cache.boundary` | `{section, index}`? | A | `Result.Boundary`. |
| `cache.shared_warm` | `{section, index}`? | A | `EntryFacts.SharedWarm`. |
| `cache.effects` | list | A | One map per `CacheEffect`: `kind`, `cause?`, `ttl?`, `in_baseline`, `estimated`, `from?`, `to?`, `saved` and `caused` as tier maps, `change` (§6.9). |
| `acct.recomputed` | bool | A | `Result.Recomputed`. |
| `acct.failed_checks` | list | A | One map per `CheckFailure` (§6.8.1). |
| `acct.unpriced` | list of string | A | `Unpriced.Reason` values. |
| `acct.compaction` | enum? | A | `manual` \| `auto` \| `unknown`. |
| `acct.baseline_compaction.point` | int? | A | `BaselineCompaction.Point` (R58): the compaction point in tokens that applied. Absent when `Result.BaselineCompaction` is nil (no point applies). |
| `acct.baseline_compaction.fired` | bool? | A | `BaselineCompaction.Fired`: true on the request where the baseline reached the point and compacted. Same absence rule as `acct.baseline_compaction.point`. |
| `acct.baseline_compaction.at` | `{section, index}`? | A | `BaselineCompaction.At`: the last client position the baseline has summarized. Absent when `Result.BaselineCompaction` is nil, and absent on top of that when `At` itself is nil (not compacted yet). |
| `acct.baseline_compaction.not_booked` | int? | A | `BaselineCompaction.NotBooked`: tokens of saving left out because the span lies in the summarized part. Same absence rule as `acct.baseline_compaction.point`. |
| `acct.interaction` | tier map | A | `Result.Interaction`: on a rescued request, the tokens the client body would have billed cold. |
| `acct.interaction_caused` | tier map | A | `Result.InteractionCaused`: what the operations already book for those tokens. Price `interaction` minus `interaction_caused`, as the host does (design.md §6.2). |
| `acct.storage_tokens` | int? | A | `Result.StorageTokens`. |
| `acct.active_ops` | int? | A | Active rewrite and setting operations in the thread state. A count that keeps rising shows a stale operation. `Result.ActiveOps`. |
| `acct.oldest_op_turns` | int? | A | Requests of the thread since the oldest active operation entered the thread state. `Result.OldestActiveTurns`. |
| `acct.estimate_held` | bool? | H | The host held a price estimate instead of the measured figure. |

A tier map is `{input, cache_write_5m, cache_write_1h, cache_read}`, the `TierTokens` fields.

`acct.active_ops` is `Result.ActiveOps`, and `acct.oldest_op_turns` is `Result.OldestActiveTurns`
(design.md §6.3, accountant#91).

- `acct.active_ops` is the count of rewrite and setting operations still active after the request. It
  includes an observe-mode change (`DryRun`): it is in the thread state, so a stale one grows that state too.
- `acct.oldest_op_turns` is the requests since the oldest of them entered the thread state, in observe
  mode or not. A switch from observe mode to enforce does not start the age again.
- A change can stay active for the whole session. Do not alert on `acct.oldest_op_turns` alone.
- After a restore from a snapshot older than these fields, the age starts again at the restore.
- Leave both fields absent when `Unpriced` holds `end_request_missing`, and for a standalone result
  (`ComputeStandalone`). Those results do not read the thread state, so they give 0.

### 6.8.1 Failed checks

The accountant runs consistency checks on each request (design.md §6.5). Each check compares what the
operations claim with what the bodies or the bill show. `acct.failed_checks` lists only the checks that
**failed**, one map for each `CheckFailure`, with the numbers behind it. An empty list means that every check
passed. Numbers only; `CheckFailure.Detail` is not sent.

| Field | Type | Meaning |
|---|---|---|
| `name` | enum | `CheckFailure.Check`: one of the accountant's `Check*` constants, else `other`. Today: `sum` \| `unique_change` \| `spans` \| `conservation` \| `shared_warm` \| `bad_usage` \| `ratio_range` \| `media_unseen` \| `breakpoints` \| `media_tokens` \| `opaque_tokens` \| `size_tokens` \| `size_range`. A module test compares this list with the constants, so a new check cannot become `other` unseen. |
| `fatal` | bool | `CheckFailure.Fatal()`. |
| `operator` | enum? | `CheckFailure.Operator`, from the operator allowlist (§6.9), else `other`. Absent when the check is not about one operator (for example `sum`). |
| `section` | enum? | `tools` \| `system` \| `messages`. Set for `sum` and `shared_warm` only. |
| `index` | int? | The position, when the check is about one position (`shared_warm`). |
| `unit` | enum? | `bytes` \| `tokens`. The unit of `want` and `got`, and of `limit`. It depends only on `name`; the accountant gives it (`CheckFailure.Unit()`), so the module keeps no table of its own. Absent when the entry has no `want` and `got`. |
| `want`, `want_after` | int? | What the bodies or the bill show. `want_after` only for a check with a before and an after side. |
| `got`, `got_after` | int? | What the operations claim. `got_after` the same. |
| `claims` | int? | `sum` only: the spans of applied operations in `section`. `got` is the net of their bytes, so claims that cancel give `got` 0. 0 means no applied operation claims the section. |
| `limit`, `limit_after` | int? | `size_range` only: the size limit before (after), in `unit`. |
| `tokens`, `tokens_after` | int? | `size_tokens` only: the tokens before (after) of the span, or of the operation with no spans, that failed. Only the side that failed is set. |
| `bytes`, `bytes_after` | int? | `size_tokens` only: the bytes of the same side. |
| `ratio_min`, `ratio_max` | float? | `size_tokens` only: the bounds of the ratio (below). |

What the numbers are, for each check that has them:

| Check | `unit` | `want` (`want_after`) | `got` (`got_after`) | Other fields |
|---|---|---|---|---|
| `sum` | bytes | Bytes the bodies changed in `section` | Bytes the operations claim for `section`, as a net | `section`, `claims` (the spans of applied operations in `section`) |
| `conservation` | tokens | The bill difference | Tokens the operations claim | |
| `spans` | bytes | Span bytes before (after) the change | The operation's bytes before (after) | |
| `size_range` | bytes | — | The bytes before (after) of the operation, or of its span, that is over the limit | `limit`, `limit_after`. A limit is a rule, not a claim, so it is not in `want`. |
| `size_tokens` | — | — | — | `tokens`, `tokens_after`, `bytes`, `bytes_after`, `ratio_min`, `ratio_max`. Two units and no difference, so the numbers are not in `want` and `got`. See below. |
| `media_tokens` | tokens | Tokens billed | The media price | |
| `opaque_tokens` | tokens | Tokens billed | The tokens counted for the opaque bytes | |

The other checks have no numbers, only `name`, `fatal` and the position fields. `shared_warm` has `section` and `index`.

The difference is `want - got`; it is not sent. It has a meaning for every entry that has `want` and `got`, because
the two have the same unit. An entry with `got` and no `want` (`size_range`) is left out of a difference.

A number field is absent when the check has no such number. 0 is a real value (`sum` can have `want` 0), so
the accountant must mark presence, and the module must not send 0 for an absent number.

Some numbers in `Detail` have no field. They are not sent, because no query of this section needs them:

- `media_tokens`: the media tokens after the cap.
- `opaque_tokens`: the opaque bytes that have a count, and all the opaque bytes.
- `size_tokens`: the numbers of the side that did not fail.
- `bad_usage`, `ratio_range`, `media_unseen`, `breakpoints` of the request: the usage, the breakpoint count and the
  forwarded bytes; `media_unseen` also the unseen media blocks.
- `bad_usage` of one spend operation: the call usage, output and cost.

If a query needs one of them, add a field here and in `CheckFailure` first.

A `size_tokens` entry has only the side that failed: `tokens` and `bytes` for before, `tokens_after` and
`bytes_after` for after. The other side passed, or had no count and was not checked. A side fails when tokens ÷ bytes
is above `ratio_max`, or tokens ÷ text bytes is below `ratio_min`. The text bytes are the bytes less the media and
opaque bytes; they are not sent, so a query must not repeat the rule from these numbers.

How to debug with it. Example (accountant#70): one entry is
`{name: sum, fatal: true, section: messages, unit: bytes, want: 12000, got: 13285}`. The
operations claim 1,285 bytes more than the bodies show in the messages section, so an operation is stale: it
claims a change that is no longer in the body.

1. Find which checks fail, and where:

   ```sql
   SELECT name, operator, section, count() AS failures, avg(want - got) AS avg_delta
   FROM failed_checks
   WHERE at >= now() - INTERVAL 1 DAY
   GROUP BY name, operator, section ORDER BY failures DESC;
   ```

2. If one check and section has a constant delta, one operation is the cause. `sum` has no `operator`, so
   read the `acct.ops` of the same request (the `ops` view). A stale operation is usually a re-applied one
   (`reapplied` true), which has no `at`. Match it by `change` to the earlier request of the thread that first
   reported it: there `at.section` and the sizes are set. If the delta
   grows over the turns of a thread, an operation was not retired. Read `acct.active_ops` and
   `acct.oldest_op_turns` on the same thread to confirm.
3. If `fatal` is true, the figures of that request are not measured. The `requests` view gives this as the
   column `reliable` (no fatal failed check), equal to `Result.Reliable()`. Leave those requests out of a
   saving study.

The module reads the numbers from the typed fields of `CheckFailure` (#90): `Section`, `Index`, `Want`, `WantAfter`,
`Got`, `GotAfter`, `Claims`, `Limit`, `LimitAfter`, `Tokens`, `TokensAfter`, `Bytes`, `BytesAfter`, `RatioMin` and `RatioMax`,
each nil when absent, and `unit` from `CheckFailure.Unit()`. It never parses `Detail`, a formatted string whose shape
differs for each check.

### 6.9 Operations (request)

`acct.ops` is a list, one map per `PricedOp` of `Result.Ops`: the operations of this request, then the active
operations that the accountant applied again.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `kind` | enum | A | `rewrite` \| `spend` \| `setting` \| `other`. |
| `operator` | enum | A | Operator name. Accepted only from the host's allowlist (`WithNames`), else `other`. |
| `change` | string | A→M | `id_hash("change", ChangeID)`. The same change on later requests has the same value. |
| `reapplied` | bool | A→M | An active operation applied again (its `OpID` starts with `active:`), not one of this request. |
| `dry_run` | bool | A | |
| `saved`, `caused` | tier map | A | |
| `estimated` | bool | A | |
| `size_before`, `size_after` | `{bytes, tokens?, media_bytes}`? | A | From the input `Operation` with the same `ID` (`Request.Ops`). Absent when `reapplied`: a re-applied operation has no input in this request. |
| `marker_bytes` | int? | H | Bytes of the marker the operation left in the body. Gross minus `marker_bytes` is the net removal. |
| `at` | `{section, index}`? | A | First touched position, from the same `Operation`. Absent when `reapplied`. |
| `applied_call` | string? | H→M | Rewrite only. `id_hash("call", id)` of the host call whose result this rewrite applied (`OpsHostFacts.AppliedCalls`). Equals the `call.id` of that call's event (§6.15). Absent when the rewrite applied no host call's result. |
| `call` | map? | A, H | Spend only. See below. |

`call`, for a spend operation (a model call that context-guru made, such as a summary or a sweep question):

| Field | Type | Source | Meaning |
|---|---|---|---|
| `model`, `route.host_hash` | | A | `ModelCall.Model`, `ModelCall.Host`. As in §6.3. |
| `tokens` | tier map + `output` | A | `ModelCall.Usage`. As in §6.7. |
| `detached` | bool | A | `ModelCall.Detached`: the call ran after the response. |
| `component` | enum | H | The component that made the call (§6.9.2). |
| `purpose` | enum | H | `summary` \| `sweep_question` \| `extract` \| `other`. |
| `cold` | bool? | H | The cache was cold when the call was made. |
| `escalated` | bool? | H | The call went to a larger model after a first attempt. |
| `candidate_tokens` | int? | H | Tokens the call could remove. |
| `accepted` | bool? | H | The answer was used. |
| `rejection` | enum? | H | Why the answer was not used. From `Names.Enums["acct.ops.call.rejection"]` (§8). |
| `latency_ms` | int? | H | |
| `id` | string? | H→M | `id_hash("call", CallFacts.ID)`. Equals the `call.id` of the call's own event (§6.15). The double-count rule (§6.15.2) needs it. |
| `reason` | enum? | H | Why the host made the call, as `call.reason` (§6.15). |
| `cost` | float? | H | What the call cost, in `cost.currency`: the provider's or the gateway's own figure (`CallUsage.CostUSD`, in US dollars) when it reports one (a finite value above 0) and `cost.currency` is `usd`, else the host's price in `cost.currency` (`accountant.CallCost`). `events.CallCostOf` applies this rule (§6.15.4). The host never sends a dollar figure under another currency. The sum over a request is the cost of the inline host calls of that request. The full cost of the host's own model calls is counted from the `accountant.call` events (§6.15.2), because a late call is in no request's `acct.ops`. |

The host gives the H fields for each spend operation in `HostFacts.Calls`, keyed by the operation's `ID`.

A keep-alive ping is not a spend operation of a request. A ping of `cg.ping.kind` `sweep_question` or
`summary` (§6.10) is priced by the accountant on its own. A call that the host makes **during** a request is
a spend operation of that request, also when its answer is not used. A **late** call (held until after the
response, or run in the background) is in no request's `acct.ops`.

So the cost of the host's own model calls is counted from the `accountant.call` events (§6.15). Each host
call has one such event, inline or late, and each keep-alive has one. The double-count rule is in §6.15.2.

### 6.9.1 Context-guru engine (request)

The host gives the context-guru summary, source H. The `cg.*` fields come from the engine, so a host that
runs the engine sends them. On a host without the engine, the whole `cg.*` group does not apply;
`cg_engine_version` (§6.1) is absent there. Storage keeps every `cg.*` column `Nullable` for this reason.

| Field | Type | Meaning |
|---|---|---|
| `cg.mode` | enum | `observe` \| `enforce`. |
| `cg.applied` | bool | The forwarded body is the compacted one. |
| `cg.fallback_reason` | enum? | Why the original body was forwarded in `enforce` mode: `bypassed` \| `below_threshold` \| `wire_order` \| `count_changed` \| `panic` \| `other`. Does not apply when `cg.applied` is true or `cg.mode` is `observe`. |
| `cg.cache_aware` | bool | The cache-aware pipeline ran. |
| `cg.preset` | enum | Engine preset: the list of preset names that the engine version exports, plus `custom` (no preset) and `other`. The host passes the list in `Names.Presets`. |
| `cg.tokens_before`, `cg.tokens_after` | int | Engine counts, whole request. |
| `cg.frozen_tokens` | int | Prefix left alone for cache safety. |
| `cg.prefix_rewritten` | bool? | A change landed inside the previous turn's cached prefix. Absent when unknown. |
| `cg.saved_gross`, `cg.saved_unique` | int | Engine tokens. |
| `cg.attempted_tokens` | int? | Tokens the engine tried to remove. |
| `cg.restored_tokens` | int? | Tokens it put back. |
| `cg.compaction_point` | int? | The token count at which the client compacts. The denominator of every window share. |
| `cg.compaction_point_source` | enum? | `measured` \| `assumed` \| `window_fallback` \| `other`. |
| `cg.components` | list | One map per engine component that ran (§6.9.2). |
| `cg.sweep.*` | | The sweep, below. Does not apply when the sweep is not in `cg.components`. |
| `cg.expand.*` | | Expand, below. Does not apply when no expand was possible. |
| `cg.defer.*` | | Tool deferral, below. Does not apply when deferral is not in `cg.components`. |
| `cg.split.*` | | The cache split, below. Does not apply when the split is not in `cg.components`. |
| `cg.summary.*` | | The summarizer, below. Does not apply when the summarizer is not in `cg.components`. |
| `cg.ka.*` | | The keeper's view (§6.9.3). |

Component groups:

| Field | Type | Meaning |
|---|---|---|
| `cg.sweep.applied_cold`, `.applied_warm` | int | Sweep rewrites on a cold and on a warm cache. |
| `cg.sweep.referenced_later` | int | Swept items that the agent referenced later. |
| `cg.sweep.false_ref`, `.false_ref_warm` | int | Swept items whose later reference was false. |
| `cg.sweep.reapplied` | int | Rewrites applied again in the same session. |
| `cg.sweep.warm_gate` | enum? | The gate that decided a warm rewrite. |
| `cg.sweep.warm_rewrite_tokens` | int? | |
| `cg.expand.calls`, `.tokens` | int | Expand calls, and the tokens they restored. |
| `cg.expand.mismatches` | int? | Expand calls whose returned bytes do not match the stored original: the hash of what `expand` returned differs from the hash of the original. Should be 0. Absent until the host's `expand` checks the hash. No other field can give it. |
| `cg.expand.by_origin` | list | `{origin, calls, tokens, first}`: `origin` (enum) is the operator that made the marker, from the operator allowlist; `first` is a first expand of that marker. |
| `cg.defer.list_tokens` | int | Tokens of the list of deferred tools. |
| `cg.defer.loads`, `.wrong_guesses`, `.searches`, `.dropped_searches`, `.direct_calls`, `.retries_400` | int | |
| `cg.defer.client_search_disabled` | enum? | Why the client's own tool search is off. |
| `cg.defer.probe` | enum? | Outcome of the deferral probe. |
| `cg.split.stable_tokens` | int | Tokens in the stable part of the split. |
| `cg.split.tail_hash` | string | `id_hash("prefix", …)` of the cumulative hash at the end of the stable part. Equal values mean an equal stable part. |
| `cg.summary.gate_basis` | enum | `thread` \| `session`: what the summary gate read. |
| `cg.summary.gate_tokens` | int | The billed input the gate compared. |
| `cg.summary.reserve_written`, `.reserve_used` | int? | Tokens of the summary reserve. |
| `cg.summary.reserve_age_s` | int? | |

Note: `cg.expand.reverts` was removed. No host implementation, or review thread, ever defined what
it should count, distinct from `cg.expand.calls`. Re-add it only with a real definition and a host
that can measure it.

Note: `cg.summary.refresh` moved to the keep-alive ping, as `cg.ping.summary_refresh` (§6.10) and
`call.keepalive.summary_refresh` (§6.15). It is a decision the keeper makes for one keep-alive ping
(replace the ping with a summary call that grows an existing `pre_expiry` reserve, or send a plain
ping), not a fact about the request: no request event exists at decision time
(context-guru#1910). An existing `request_events` row keeps its `cg_summary_refresh` value: the move
is not a backfill. A query that spans the switch reads `cg_summary_refresh` on a row from before it,
and `cg_ping_summary_refresh` on a row from after it (§9.1).

### 6.9.2 Context-guru components (request)

`cg.components` is a list, one map per engine component that ran. `acct.ops` lists only priced operations.
This list also shows a component that skipped, was gated, reverted, or acted with no operation.

| Field | Type | Meaning |
|---|---|---|
| `name` | enum | From the host's allowlist (`WithNames`), else `other`. |
| `action` | enum | `acted` \| `skipped` \| `gated` \| `reverted` \| `error`. |
| `reason` | enum? | The skip, gate or error reason, from the component's declared enum. Never the error text. |
| `mutated` | bool | The component changed the body. |
| `first` | bool? | A fresh act, not a replay of an earlier one. |
| `saved_gross`, `saved_unique` | int? | Engine tokens. |
| `duration_ms` | int? | |
| `gates` | map enum → int | How many times each gate fired. |

### 6.9.3 The keeper's view (request)

`cg.ka.*` is the keeper's view after the response: why the agent waits, and the ping plan for the gap that
starts now. The ping events of that gap (§6.10) record what happened to the plan.

| Field | Type | Meaning |
|---|---|---|
| `cg.ka.wait_cause` | enum? | `own_tool` \| `background` \| `human` \| `teammate` \| `done` \| `none`. |
| `cg.ka.wait_timeout_ms` | int? | The timeout of the awaited tool, when known. |
| `cg.ka.wake_due_ms` | int? | When a Monitor or a scheduled wake-up is due, from `t0`. |
| `cg.ka.open_background` | int? | Open background tasks. |
| `cg.ka.open_teammate` | int? | Open teammates. |
| `cg.ka.strategy` | enum? | The strategy in force. Does not apply when `cg.ka.held` is false; `cg.ka.skip_reason` then says why. |
| `cg.ka.granted_ttl_s` | int? | The TTL the keeper granted the entry. |
| `cg.ka.planned_pings` | int? | |
| `cg.ka.planned_offsets_ms` | list of int | The planned ping times, from `t0`. Empty when no ping is planned. Each ping event repeats its own as `cg.ping.scheduled_offset_ms`, because the keeper can change the plan inside a window. |
| `cg.ka.held` | bool? | The keeper holds the entry. |
| `cg.ka.skip_reason` | enum? | Why the keeper holds no entry: the keeper's `Reason*` values. |
| `cg.ka.cfg.min_prefix_tokens` | int? | The prefix floor that the keeper **applied to this wait**, after every config layer. A host can have more than one floor (for example one for a tool wait and one for a person); this field is the one in force for this request's `cg.ka.wait_cause`. A value that differs from the expected default shows a config layer that hides a new default. |
| `cg.ka.cfg.max_pings` | int? | Effective setting. |
| `cg.ka.cfg.max_body_bytes` | int? | Effective setting. |

`cg.engine.config_hash` shows **that** a setting changed. `cg.ka.cfg.*` shows **what** it is, for the settings
that the checks read.

### 6.9.4 Cortex plugins (request)

`plugins` is a list, one map per entry in Cortex `Invocations.Inbound` and `Invocations.Outbound`.

| Field | Type | Meaning |
|---|---|---|
| `name` | enum | `Invocation.Plugin`, from the host's allowlist (`WithNames`), else `other`. |
| `direction` | enum | `inbound` \| `outbound`. |
| `phase` | enum | `request` \| `response`. |
| `action` | enum | `Invocation.Action`, including `deny`. |
| `reason` | enum? | `Invocation.Reason`, only if it is in the plugin's declared enum, else `other`. |
| `mutated` | bool | The plugin wrote the body (the `body-mutation` record names it). |
| `shadow` | bool | `Invocation.Shadow`. |
| `late` | bool | `Invocation.Late`. |
| `duration_ms` | int? | When the plugin reports it. |

The plugin events in `SessionEvent.Plugins` are free JSON, so they are not copied. The host maps the ones it
knows to schema fields (§10).

### 6.10 Keep-alive ping (`accountant.ping`)

**Deprecated.** A keep-alive is now an `accountant.call` event with `call.reason` `keepalive` (§6.15). The
module still sends `accountant.ping` for one deprecation period, so hosts that pin an older version and the
`ping_events` table keep working. §6.15.3 gives the rules.

One event for each ping **decision** the keeper reaches, so a refusal is visible too. It carries §6.1 and
§6.2 (see §6.2 for what a ping leaves out), plus the fields below. The keeper's plan (`cg.ka.*`, §6.9.3) is
on the request that opened the window, not on each ping, because it does not change between the pings of one
window.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `cg.ping.window` | string | A→M | `id_hash("change", ChangeID)` of the keep-alive window (`ka:<thread>:<window>`). Equals the `change` of the rescue effect on the thread's next request. |
| `cg.ping.kind` | enum | H | `plain` \| `sweep_question` \| `summary` \| `extra_slot` \| `manual` \| `other`. |
| `cg.ping.index` | int | H | 1 for the first ping of the window, then 2, … |
| `cg.ping.outcome` | enum | H | `sent` \| `refused` \| `failed`. |
| `cg.ping.refuse_reason` | enum? | H | `cost_ceiling` \| `below_min_prefix` \| `max_pings` \| `too_large` \| `thinking_enabled` \| `not_opted_in` \| `done` \| `over_budget` \| `no_credential` \| `credential_expired` \| `dead_credential` \| `model_unpriced` \| `unsupported_route` \| `route_breaker` \| `evicted_bytes` \| `evicted_count` \| `shutdown` \| `other`. `evicted_bytes` and `evicted_count`: the host's per-tenant hold cap evicted the hold, by its bytes or by its count. An earlier host sends `evicted`, with no split: read it as either. |
| `cg.ping.scheduled_offset_ms` | int? | H | When the timer was due, relative to the previous request's `t0`. Does not apply to a `manual` ping. The idle time at the decision is the ping's `at` minus the previous request's `at` (the `pings` view, column `idle_ms`); the timer lateness is `idle_ms` minus this field. |
| `cg.ping.prefix_tokens` | int? | H | Billed prefix the ping would replay. |
| `cg.ping.projected_cost` | float? | H | Cost the keeper projected, in `cg.ping.currency`. |
| `cg.ping.status` | int? | H | Upstream status (sent and failed only). |
| `cg.ping.error_kind` | enum? | H | As `resp.error_kind`, without `denied` and `client_canceled`, which a ping cannot have. |
| `cg.ping.latency_ms` | int? | H | Send to last byte. |
| `cg.ping.tokens` | (tier map + `output`)? | A | `Ping.Usage`. Sent pings only. This rule is for the `accountant.ping` event; the `ping_events` copy of a keep-alive `accountant.call` (§9.1, `ping_events_call_mv`) keeps tokens for every outcome, also `failed`. |
| `cg.ping.cost` | float? | H | As `cost.amount`, in `cg.ping.currency`. |
| `cg.ping.currency` | enum? | H | As `cost.currency`. Present whenever `projected_cost` or `cost` is present. A query that adds ping costs groups by it. |
| `cg.ping.summary_refresh` | enum? | H | `paid` \| `not_worth_it` \| `other`. The keeper's decision, for this ping only, to replace it with a summary call that grows an existing `pre_expiry` reserve: `paid` when the expected saving covers the extra cost (the summary call is sent), `not_worth_it` when it does not (a plain ping is sent). Absent when the decision does not apply, for example a session's first reserve (not a refresh). |

A ping uses the model and the route of the request that opened its window, so it does not repeat
`model.*` and `route.*`. The `pings` view joins them from that request.

The `max_pings` in force is `cg.ka.cfg.max_pings`.

The outcome of a ping (did it save the next turn?) is on the **next request** of the thread: a `rescue`
effect in `cache.effects` with `change` equal to `cg.ping.window`, and the view column `gap_last_ping_ms`. A window whose
thread sends no next request has no rescue; a researcher sees that as a ping event with no matching request.

All pings of one window share one `cg.ping.window`, and the next request has at most one rescue for it. So a
rescue belongs to the **window**, not to one ping. Analysis of keep-alive value is per window (`ping_windows`,
§9.1).

### 6.11 Producer stats (`accountant.stats`)

Every 60 seconds, and at shutdown. `New` starts the 60s ticker by default; `WithStatsInterval`
overrides the period, never turns the ticker off. A host must call `Close` to stop the ticker and
emit the final snapshot. It carries §6.1 plus counters since `run_id` started:

| Field | Meaning |
|---|---|
| `stats.emitted` | Events handed to the OTel logger. |
| `stats.refused` | Events the module refused. There are two causes: a validation rule in §7 failed, or a `Call` with reason `keepalive` came in the default mode (§6.15.3). |
| `stats.export_errors` | Export errors reported to `events.ExportErrorHandler`, when the host wires it. A count of errors, not of records: one error can stand for a whole batch. The OTel error handler is global, so it can also count errors of the host's other telemetry. Read it as a signal, not as a loss figure. |
| `stats.uptime_s` | |
| `stats.extra_dropped` | Extra values the module dropped (§6.12): an undeclared key, a wrong type, or a value out of range. |
| `extras` | The extra declarations of this run (§6.12): a list of `{key, type, enum?, unit?}`. |

`producer.seq` shows **that** events are missing. `stats.*` shows **where** they were lost: refused here,
or lost after `emitted`. A refused event also leaves a gap in `producer.seq` (E7), so the lost events of a run
are the missing seqs minus `stats.refused`.

Three things have similar names:

| Name | Where | What it is |
|---|---|---|
| `stats.*` | `accountant.stats` only | The module's own counters for this run. |
| `extras` | `accountant.stats` only | The **declarations** of this run's extras: key, type, enum values. It is the schema of the `x.*` fields. |
| `x.<service.name>.<key>` | request, ping and stats records | The extra **values** (§6.12). |

### 6.12 Host extras

A host can add its own fields to a request, call, ping or stats event, without a change to this schema. These
fields are **extras**. They follow the same "structure only" rule as every other field.

1. **The host declares each extra once, at `New`.** A declaration has a key, a type and, optionally, a unit:

   ```go
   events.WithExtra("sweep_ms", events.Duration)
   events.WithExtra("tier", events.Enum("a", "b", "c"))
   events.WithExtra("tenant", events.Hashed)
   ```

2. **The host fills values for each event** in `Request.Extra`, `Call.Extra` or `Ping.Extra`, a map from key to value. For
   the stats event, the host gives a function at `New` (`WithStatsExtras`), which the module calls at each
   snapshot.
3. **Types.** An extra is one of these:

   | Type | Value | Sent as |
   |---|---|---|
   | `Int` | int64, at most 2^53 in size | int; a larger value is dropped and counted, because storage keeps it as a double |
   | `Float` | float64, finite | double |
   | `Bool` | bool | bool |
   | `Duration` | `time.Duration` | int, milliseconds |
   | `Enum(values...)` | string from the list | string; a value outside the list becomes `other` |
   | `Hashed` | any string | `id_hash("x." + key, value)` (§5); the raw value never leaves the module |

   There is **no free string type**.
4. **Key format.** A key matches `^[a-z][a-z0-9_]{0,31}$`. An enum value matches the same pattern.
   `WithExtra` returns an error for any other key or enum value, so a bad declaration fails at startup, not
   per request.
5. **Namespace.** The module sends each extra as `x.<service.name>.<key>`, for example
   `x.context-guru-proxy.restart_grace`. An extra cannot collide with a
   schema field, and two hosts' extras with the same key stay apart.
6. **Undeclared or wrong values are dropped, not the event.** The module drops a value whose key is
   undeclared, whose type does not match, or which is not finite. It counts each drop in
   `stats.extra_dropped`. The rest of the event goes out.
7. **The declarations are in the data.** Each `accountant.stats` event carries `extras`, the declarations
   of the run. A researcher reads there what an extra is and since which `run_id` it exists.
8. **Limits.** A host declares at most 64 extras. One event carries at most 64 extra values.
9. **Meaning.** Extras do not change `schema_version`. If the meaning of an extra changes, the host uses
   a new key. An extra that many hosts need becomes a schema field in a later version.

Storage keeps extras in two map columns, so a new extra needs no table change: `x_num Map(String, Float64)`
for `Int`, `Float`, `Bool` and `Duration`, and `x_str Map(String, String)` for `Enum` and `Hashed`. The map
key is the bare `<key>`, because the column `producer_kind` already gives the host: a researcher writes
`x_num['restart_grace']`.

The context-guru proxy declares these extras. They exist only in that host.

| Key | Type | Event | Meaning |
|---|---|---|---|
| `booked_preset` | `Float` | request | The **pipeline's** saving: the cost the request would have had with no pipeline component, minus `cost.amount`. It leaves out the levers below, which the proxy books apart. So `cost.amount` + `booked_preset` is the pipeline baseline (the dashboard's `baseline_cost_usd`), and the pipeline share is `booked_preset` ÷ (`cost.amount` + `booked_preset`). |
| `booked_keepalive`, `booked_defer`, `booked_manual` | `Float` | request | The savings of the levers that the proxy books apart from `booked_preset`: keep-alive credit (gross, before the cost of the pings), the net of tool deferral (its searches and loads taken off), and a manual ping (net). |
| `acc_fallback` | `Enum` | request | Why the proxy did not accept the accountant's figure, and booked its own: the reason of the first gate that failed, in the order of cortex-wiring.md §W6.5. `unpriced` \| `server_held_history` \| `no_result` \| `ops_dropped` \| `observe` \| `check_sum` \| `check_unique_change` \| `check_spans` \| `check_other` \| `size_unknown` (only in log lines of proxy versions before context-guru #1529) \| `implausible_size` \| `figure_without_row` \| `duplicate_name` \| `acted_without_figure`. Absent when the proxy accepted the figure. It is a host decision with host inputs (`OpsDropped`, a server-held history), so no view can compute it again. |
| `booked_low` | `Float` | request | On a request whose pipeline saving was held as an estimate (`acct.estimate_held`), the floor of that held saving: every removed token priced at the read rate. |
| `billed_token_factor` | `Float` | request | Tokens per token, not bytes per token. The proxy counts tokens with its own tokenizer, and the provider bills more tokens for the same text. The factor is billed tokens divided by the proxy's count, measured for each model family: 1.6857 for Sonnet and Opus, 1.3686 for Haiku, 1.0 when the family was not measured. The proxy multiplies its booked savings by it. |
| `billed_token_factor_measured` | `Bool` | request | The factor was measured for this family. |
| `restart_grace` | `Bool` | request | The restart grace applied to this request. |
| `state_loaded` | `Bool` | request | The session state was found on disk after a restart. |
| `tenant_rebuilt` | `Bool` | request | The tenant configuration changed, and the proxy rebuilt the pipeline. |
| `lost_credit`, `manual_holds` | `Int` | stats | Snapshots of the proxy's counters. |

All `booked_*` values are in `cost.currency`, and none is authoritative (non-goal 2). A wrong booked figure is a
defect, so the figures are recorded. The provider's own cache saving (cache reads priced at the fresh rate) is
**not** a booked saving and is not sent: it is the provider's, not Context Guru's, and it can be computed from
`tokens.cache_read`. The key `booked_cache` is retired: a host must not declare it, and it is never used again
with another meaning (E3).

### 6.13 Client signal (`accountant.signal`)

One event for each client lifecycle signal that the host accepts. A client hook (Claude Code or Codex) posts
the signal to the host; the host checks it and gives it to the keeper. Today only the context-guru proxy has
this route (`POST /signal`). It carries §6.1, and §6.2 without `request_hash` and `thread.*`, because a hook
names only the session.

| Field | Type | Source | Meaning |
|---|---|---|---|
| `signal.event` | enum | H | `session_start` \| `session_end` \| `notification` \| `other`. |
| `signal.kind` | enum | H | The hook's reason. `session_end`: `clear` \| `resume` \| `logout` \| `prompt_input_exit` \| `other`. `session_start`: `startup` \| `resume` \| `clear` \| `fork` \| `compact` \| `other`. `notification`: `permission_prompt` \| `elicitation_dialog` \| `idle_prompt` \| `other`. |
| `signal.effect` | enum | H | What the keeper did: `retired` (it dropped the session's entries) \| `recorded` (no action). |

A signal is best effort: a hook can time out, or run before the host is up. So a session with no
`session_end` event did not necessarily continue. Absent is unknown (E4).

With signals, a researcher can separate "the ping failed" from "the user ended the session" and from "the
agent waited on a permission prompt".

### 6.14 Fields not recorded

These values are not sent, because other fields already give them. A host must not add them as extras.

| Value | Computed from |
|---|---|
| The original body was forwarded | `cg.mode` `enforce` and `cg.applied` false; the cause is `cg.fallback_reason`. |
| The tool the agent waits for | `resp.tool_use_by` of the previous response. |
| Subscription in use; a limit was seen | `route.billing_mode` `subscription`; a present `limit.sub.*`. |
| Pings in a gap; a manual ping | The ping events of the window; `cg.ping.kind` `manual`. |
| Tokens by cache effect kind (keep-alive, TTL, ended, total) | Sum of `cache.effects` by `kind`. |
| Saved and caused tokens, and savings, for each component | Sum of `acct.ops` by `operator`. |
| Cost of the host's own model calls | The `calls` view (§9.1). It adds three terms (§6.15.2): the `call.cost` of the `accountant.call` events; the `cg.ping.cost` of the `accountant.ping` events of a run that still sends them; and the `acct.ops[].call.cost` of the spend entries whose `call.id` has no `call_events` row in the same session, whether because the host sends no call events or because a call event was lost. |
| Expands caused by the sweep | `cg.expand.by_origin` with `origin` `sweep`. |
| Deferred and filtered tool counts and tokens | `tools.decl` by `state`. |
| A digest of the tool declarations | `tools.decl[].id`. |
| The pipeline baseline; the total saving; the provider's cache saving | `cost.amount` + `booked_preset`; the `savings` view (§9.1); `tokens.cache_read` at the fresh rate minus the read rate. |
| A deferral rebuild; a turn-off after a 400; two search tools in one request | The derived columns of §9.1. |
| Tool use per session; tool history per project | `tools.decl`, the tool-key maps, `session_hash` and `project_hash`. |
| Names of the failed checks | `acct.failed_checks[].name`. |
| Main thread or subagent (Cortex `AgentRole`) | `thread.id` is `main` or not. |
| The wall time of the request and of the forward | The record `Timestamp` (`at`); `at` + `time.body_read_ms` + `time.pipeline_ms`. |
| The number of tool results; of tool calls | The sum of `trigger.tool_results_by`; of `resp.tool_use_by`. |
| The request is reliable | No entry of `acct.failed_checks` has `fatal` (the `requests` view, column `reliable`). |
| Fallback of the engine because of observe mode | `cg.mode` `observe`. This is not `acc_fallback` `observe`, which is the first gate of the host that failed (§6.12). |
| The idle time of a ping; its model and route | The ping's `at` minus the previous request's `at`; the request that opened the window. |
| Requests that hit a disabled client search | `cg.defer.client_search_disabled` on the requests. |
| Which usage tiers the provider reported | A tier the provider did not report is absent (E4). |
| Message count, tool count, total tokens, bytes up | `body.*.S.count`, `tokens.*`, `body.out.*.S.bytes`. |
| A hash of the whole body | Not sent: an unkeyed body hash is anti-goal 2. `body.*.prefix_at_breakpoints` covers equality. |

### 6.15 Host call (`accountant.call`)

One event for each model call that the **host itself** makes, not a request that a client sent through the
host. Examples: a summary, a question to a model, a probe, a retry after an upstream error, and a keep-alive
ping. The call can be:

- **inline**: it runs during a request, and is a spend operation of that request (§6.9);
- **late**: it runs after the response (the host holds it), or in the background. It is in no request's
  `acct.ops`, so this event is its only record.

The event carries §6.1 and §6.2 without `request_hash` and `thread.turn` (§6.2), plus the fields below. A
keep-alive also has one event for each refused decision, as `accountant.ping` has (§6.10).

| Field | Type | Source | Meaning |
|---|---|---|---|
| `call.id` | string? | H→M | `id_hash("call", Call.ID)`. The host's id of the call, unique in the session. Equals `acct.ops[].call.id` of the call's spend operation and `acct.ops[].applied_call` of a later rewrite that applied its result (§6.9). On a converted ping, absent unless the ping stands in for a committed call (§6.15.3). |
| `call.parent_request_hash` | string? | H→M | `id_hash("request", Call.ParentRequestID)`: the request that started the call. Equals that request's `request_hash`. Absent when no request started it. |
| `call.reason` | enum? | H | Why the host made the call. The built-in value is `keepalive`. The host declares every other value in `Names.Enums["call.reason"]` (for example `inline`, `deferred`, `retry_after_error`), else `other`. |
| `call.component` | enum? | H | As `acct.ops[].call.component` (§6.9.2). |
| `call.purpose` | enum? | H | As `acct.ops[].call.purpose`: `summary` \| `sweep_question` \| `extract` \| `other`. |
| `call.outcome` | enum? | H | `sent` \| `refused` \| `failed`. `refused`: the host decided not to send the call (a keep-alive decision); the event has no tokens and no cost. |
| `call.model` | string? | A | `ModelCall.Model`. As in §6.3. |
| `call.route.host_hash` | string? | A→M | `id_hash("host", ModelCall.Host)`. |
| `call.tokens` | (tier map + `output`)? | A | `ModelCall.Usage`, as `acct.ops[].call.tokens`. Absent when the response had no usage (`Call.UsagePresent` false). |
| `call.detached` | bool | A | `ModelCall.Detached`: the call finished after the request it served was answered. |
| `call.status` | int? | H | Upstream status (sent and failed only). |
| `call.error_kind` | enum? | H | As `resp.error_kind`, without `denied` and `client_canceled`. |
| `call.error.*` | | H | The provider error class (§6.6.2). |
| `call.latency_ms` | int? | H | Send to last byte. |
| `call.cost` | float? | H | What the call cost, in `call.currency`, as `acct.ops[].call.cost`. |
| `call.currency` | enum? | H | As `cost.currency`. Present whenever `call.cost` or `call.keepalive.projected_cost` is present. |

`call.keepalive.*` holds the §6.10 fields that only a keep-alive has. The module sends the group only when
`call.reason` is `keepalive`; for any other reason it does not apply.

| Field | As in §6.10 |
|---|---|
| `call.keepalive.window` | `cg.ping.window` (the same hash, so the rescue join is unchanged) |
| `call.keepalive.kind` | `cg.ping.kind` |
| `call.keepalive.index` | `cg.ping.index` |
| `call.keepalive.refuse_reason` | `cg.ping.refuse_reason` |
| `call.keepalive.scheduled_offset_ms` | `cg.ping.scheduled_offset_ms` |
| `call.keepalive.prefix_tokens` | `cg.ping.prefix_tokens` |
| `call.keepalive.projected_cost` | `cg.ping.projected_cost`, in `call.currency` |
| `call.keepalive.summary_refresh` | `cg.ping.summary_refresh` |

`cg.ping.outcome`, `.status`, `.error_kind`, `.latency_ms`, `.tokens`, `.cost` and `.currency` become the
generic `call.*` fields of the same meaning.

#### 6.15.1 Why `keepalive` is built in

The accountant already knows the keep-alive ping: `PingOps`, `PingWindowID` and the `rescue` effect are its
own. The views need one fixed value to find a keep-alive call (`ping_windows`, `savings`), and the module needs
it for the switch of §6.15.3. Every other reason names a host concept, so the host declares it.

#### 6.15.2 The double-count rule

**Count each host call once, from `call_events`.**

1. A host that emits `accountant.call` emits one for **every** host call: inline, late and keep-alive.
2. An inline call is also a spend operation of its parent request. The host sets `CallFacts.ID` to the
   call's `Call.ID`, so `acct.ops[].call.id` equals `call.id`. The spend operation is a view of the same
   call: a query never adds the `acct.ops[].call.cost` of an entry that has a `call.id`.
3. A spend operation with no `call.id` comes from a host that sends no call events. A query counts it from
   `acct.ops`. So the host cost is the sum of `call_events.call_cost`, plus the `acct.ops[].call.cost` of
   the entries with no `call.id`, plus the `ping_events.cg_ping_cost` (§6.15.3). The `calls` view (§9.1)
   does this sum once. That view is a little wider than this rule: it also counts a spend entry whose
   `call.id` *has* a value but no matching `call_events` row in the same session, for example when the
   call event was lost. With the literal rule above, such a cost would be counted nowhere.
4. Rule 3 is safe only if rule 2 holds: a host that emits a call event for an inline call and leaves
   `CallFacts.ID` empty counts that call twice. A host must not do this.

#### 6.15.3 The deprecation of `accountant.ping`

**One run sends each keep-alive under one event name only.** The switch is the option `WithKeepAliveCalls`:

| Mode | `Ping` emits | `Call` with reason `keepalive` |
|---|---|---|
| Default (no option) | `accountant.ping`, as before | refused: it takes a `producer.seq`, counts in `stats.refused`, and emits nothing |
| `WithKeepAliveCalls` | `accountant.call` with reason `keepalive` | `accountant.call` |

- So a run never sends one keep-alive as both a ping and a call, also when the host code calls both methods.
- With `WithKeepAliveCalls`, the module cannot find a duplicate: a converted ping has no `call.id` unless
  `Ping.CallID` is set. So a host calls only one of `Ping` and `Call` for one keep-alive decision.
- A plain ping that the module converts has no `call.id` and no `call.parent_request_hash`:
  `accountant.Ping` carries neither, and `Ping.CallID` is `""`. A `cg.ping.kind` that is also a purpose
  value (`summary`, `sweep_question`) sets `call.purpose`.
- A ping that is a committed keep-alive substitute (context-guru#1844) sets `Ping.CallID` to that call's
  `Call.ID`. The module hashes it into `call.id` the same way as `Call.ID`, so `acct.ops[].applied_call`
  of a later rewrite that applied the substitute's summary joins exactly this ping's own event, instead
  of naming a call with no event. `call.parent_request_hash` stays absent either way: a ping never carries
  a parent request.
- The deprecated `accountant.ping` path (no `WithKeepAliveCalls`) is unchanged: `Ping.CallID` has no
  effect on it, because `cg.ping.*` has no id field to carry it.
- "No keep-alive is in both" holds for the records the module emits, not for the stored tables (§9.1): the
  `ping_events_call_mv` copies every keep-alive `accountant.call` into `ping_events` too, so the two typed
  tables both hold it. A consumer of the typed tables counts keep-alives from `ping_events` alone: the mv's
  copy is already there, so `ping_events` holds every keep-alive once, under either event name. A consumer
  that must read `call_events` instead counts from the `event_name = 'accountant.ping'` rows of `ping_events`
  plus the `call_events` with `call_reason = 'keepalive'`.
- After one deprecation period, `WithKeepAliveCalls` becomes the default, and `Ping` and `accountant.ping`
  are removed. The `ping_events` table keeps its old rows.

Host work: build `Call` for every host call. Set `CallFacts.ID` on the spend operation of an inline call,
and `OpsHostFacts.AppliedCalls` on a later rewrite that applies a call's result. Turn on
`WithKeepAliveCalls` when the keeper emits through `Call`.

#### 6.15.4 How a host sends a late call

A late call has no request event to carry it. So the host sends it with two shared calls. The host does not
price the call or set the `call.*` fields itself.

`BuildLateCall` is for a call that the host sent. Its `call.outcome` is `sent` or `failed`, never `refused`.
For a call that the host decided not to send, the host builds the `Call` itself with outcome `refused`.

1. Price the call: `price := accountant.CallCost(accountant.CallPriceInput{Call, Model, At, Endpoint}, pricer)`.
   - `CallCost` uses the rule that `accountant.Figure` uses for the call of a spend operation. So an inline
     call and a late call of the same usage cost the same.
   - The rates are at the call's own model and at the call's own prompt size, never at the size of the
     parent request.
   - For `Endpoint`, give the value that the parent request gives `FigureInput.Endpoint`.
   - `price.Cost()` is nil when the call is unpriced. `price.Unpriced` gives the reason: `ping_result_unknown`
     (no usage), `bad_usage` (check 8), or `no_rate` (the pricer has no rate for the model).
2. Build the event: `c := events.BuildLateCall(events.LateCall{...})`, then `emitter.Call(c)`.
   - Give `Cost: price.Cost()` and `Currency`, the unit of the host's rates (`usd`, `credits` or `other`).
   - Give the host fields: `Reason`, `Component`, `Purpose`, `Status`, `Failure`, `Error`, `LatencyMs`.
     Declare each `Reason` value in `Names.Enums["call.reason"]`, else it is sent as `other`.

`BuildLateCall` sets these fields from the facts:

| Field | Rule |
|---|---|
| `call.detached` | Always true. |
| `call.tokens` | Present when the call has usage (a `CallUsage` field is not 0). |
| `call.outcome` | `failed` when `Failure` is not `FailureNone` or `Status` is 400 or above, else `sent`. |
| `call.status` | `Status`, when it is above 0. |
| `call.error_kind` | `ErrorKind(Status, Failure)` (§10.1). |
| `call.cost` | `CallCostOf(Call, Cost, Currency)`: the cost the response stated (`CallUsage.CostUSD`) when it states one (a finite value above 0) and `Currency` is `usd`, else `Cost`. Absent when both are unknown. |
| `call.currency` | `Currency`, when `call.cost` is present. |

An inline call uses the same two price steps for `acct.ops[].call.cost`: `CallFacts.Cost =
events.CallCostOf(call, accountant.CallCost(...).Cost(), currency)`. Then the inline spend operation and the
call event of the same call have the same cost (§6.15.2).

## 7. Rules

1. **E1 Structure only.** No identifier leaves in clear: every id that a host or a client could fill is hashed (§5). A string field is one of: an enum value, a hash from §5, a version, a model id
   (§6.3), an operator, component, plugin or built-in tool name from its allowlist (§8), or a random id that
   the module made, or one of the two host ids with a format check: `hash_key_id` (§6.1) and
   `service.instance.id` (§6.1). The module checks each string in the emit method, and the two host ids in
   `NewHasher` and `NewProducer`. An enum outside its list becomes `other`. A model id or a name that fails
   its check becomes `other`.
2. **E2 No free text type.** The host-facing input types have no field of type `string` for content. A test
   walks the input types by reflection and fails on a string field that is not listed in an allowlist with
   its rule (like `api_test.go`).
3. **E3 Collector allowlist.** The central collector drops a record whose resource has no `producer.run_id`,
   and every attribute that is not in its allowlist (a `transform` processor in front of storage). This is the
   second check of E1. A new field does not change `schema_version` (§6.1), so the allowlist is not keyed on
   it: the allowlist is the union of the fields of every module version, a field name is never used again
   with another meaning, and the deployment updates the allowlist **before** it ships a module version with
   a new field. A field that the allowlist does not know yet is dropped, so the order matters. For keys under
   `x.`, the collector checks the value, not the name: it keeps an int, a double, a bool, a string that matches
   `^[0-9a-f]{32}$` (a hash) or `^[a-z][a-z0-9_]{0,31}$` (an enum value), and drops anything else.
   Nested values (`acct.ops`, `acct.failed_checks`, `cache.effects`, `cg.components`, `cg.expand.by_origin`,
   `plugins`, `tools.decl`, the tool-key maps, the breakpoint lists) are checked one level later: the
   materialized views (§9.1) extract only the known keys of each nested map, with typed `JSONExtract` calls.
   An unknown nested key, or a value of the wrong type, is never stored.
4. **E4 Absent is unknown.** The module never writes a zero for a value the host did not give.
5. **E5 Fast emit.** An emit method does no I/O and holds no lock across I/O. It updates the per-thread state
   under a short lock, calls `log.Logger.Emit` and returns.
6. **E6 No retained slices.** The module copies what it needs from `Body` and `Result` before it returns.
7. **E7 One sequence.** The module takes the next `producer.seq` for every event it receives, **before** it
   validates the event. So a refused event uses a number, shows as a gap, and is matched by `stats.refused`.
8. **E8 Fail open.** A panic inside the module is recovered and counted as refused. The request is not affected.
9. **E9 Declared extras only.** A host field outside this schema is sent only as a declared extra (§6.12). The
   module drops an undeclared key or a value of the wrong type, and counts it. No extra type carries free text.

## 8. Module API

This is the implemented API of `github.com/rossoctl/accountant/events` (accountant#85, PR #166). The
signatures below are the real ones; each Go file carries the full doc comment for its own piece. This
section also records the decisions the design left to the builder.

```go
package events // github.com/rossoctl/accountant/events

type Hasher struct{ /* key, hashKeyID */ }
func NewHasher(key []byte, hashKeyID string) (*Hasher, error) // key at least 32 bytes
func (h *Hasher) HashKeyID() string // the hash_key_id this Hasher was built with (§6.1)

type Producer struct {
    ID, Kind, Version string // §6.1
    EngineVersion     string // optional; a version string, checked like client.version
    RunID             string // set by NewProducer: random, one for each process start
}
// New and ResourceAttributes check the formats again, so a Producer built by hand cannot skip them.
func NewProducer(id, kind, version string) (Producer, error) // checks the formats of §6.1

// ResourceAttributes gives the §6.1 resource attributes of p. The host adds them to the resource of the
// LoggerProvider it builds, before it calls New. It uses only the OTel API (attribute), not the SDK.
func ResourceAttributes(p Producer) []attribute.KeyValue

type Emitter struct{ /* logger, hasher, producer, run id, seq, counters */ }
func New(l log.Logger, h *Hasher, p Producer, opts ...Option) (*Emitter, error)
// Names is every name the host may send in clear. A name outside its list becomes "other" (E1).
type Names struct {
    Operators    []string            // §6.9 acct.ops[].operator, failed_checks, cg.expand.by_origin
    Components   []string            // §6.9.2 cg.components[].name
    Plugins      []string            // §6.9.4 plugins[].name
    BuiltinTools []string            // §6.5.2 tools.decl[].name
    Presets      []string            // §6.9.1 cg.preset
    Reasons      map[string][]string // the reason enum of each component and plugin, keyed
                                     // "component:<name>" or "plugin:<name>", so the two never collide
    Enums        map[string][]string // the values of every other host enum, keyed by field name:
                                     // "cg.sweep.warm_gate", "cg.defer.client_search_disabled",
                                     // "cg.defer.probe", "cg.ka.strategy", "cg.ka.skip_reason",
                                     // "cache.host_miss_reason", "acct.ops.call.rejection",
                                     // "call.reason" (also acct.ops[].call.reason; "keepalive" is built in)
}
// A host enum field with no declared list is sent as "other". New returns an error for a value of
// Reasons or Enums that does not match the enum-value format of §6.12. The other lists hold names
// (operators such as "context-guru.mask", tools such as "Bash"), checked as names, not as enum values.
func WithNames(n Names) Option
func WithStatsInterval(d time.Duration) Option          // §6.11; default 60s, this overrides the period; d must be > 0
func WithExtra(key string, t ExtraType) Option          // §6.12; New returns its error
func WithStatsExtras(f func() map[string]any) Option    // §6.12; called at each stats snapshot
func WithMaxThreads(n int) Option                       // bound of the per-thread state; default 1024
func WithPrefixAtMessages() Option                      // §6.5; turns on body.out.prefix_at_messages, off by default
func WithKeepAliveCalls() Option                        // §6.15.3; Ping emits accountant.call, and Call accepts reason keepalive

type ExtraType struct{ /* kind, enum values */ }
var Int, Float, Bool, Duration, Hashed ExtraType
func Enum(values ...string) ExtraType

// Request is what the host gives for one request, after Compute, or after a failure with no Compute.
type Request struct {
    Meta                accountant.RequestMeta
    Thread              accountant.Thread
    Client, Forwarded   accountant.Body // body.in, body.out
    ClientBP, ForwardBP []accountant.Breakpoint
    Facts               accountant.EntryFacts
    Ops                 []accountant.Operation // the inputs, for §6.9 sizes and positions; matched to PricedOp.OpID.
                                               // An empty or repeated ID matches nothing: those fields stay absent
    Usage               accountant.Usage
    UsagePresent        bool // false when the response carried no usage at all: tokens.* is then absent, not zero (§6.7)
    Result              *accountant.Result // nil when the host did not call Compute: acct.computed is false
    Host                HostFacts // §6.2–§6.9.4 fields marked H, in one sub-struct per prefix; pointers for optional values
    Extra               map[string]any // §6.12; declared keys only
}
func (e *Emitter) Request(r Request)

// HostFacts has one sub-struct for each prefix of §6, so a host fills only the groups it has.
type HostFacts struct {
    Identity                  IdentityFacts  // §6.2
    Route                     RouteFacts     // §6.3
    Timing                    TimingFacts    // §6.4
    Response                  ResponseFacts  // §6.6, including ToolUseBy (resp.tool_use_by, by raw tool name)
    Limits                    LimitFacts     // §6.6.1
    StructureIn, StructureOut StructureFacts // §6.5 body.in/body.out; StructureOut does not apply when not forwarded
    Trigger                   TriggerFacts   // §6.5.1
    ToolDecls                 []ToolDecl     // §6.5.2 tools.decl
    ToolDeclsKnown            bool           // tools.decl_known
    Cost                      CostFacts      // §6.7 H fields (tokens.output/.reasoning, cost.*)
    Cache                     CacheHostFacts // §6.8 H fields (cache.host_phase/.host_miss_reason, acct.estimate_held)
    Ops                       OpsHostFacts   // §6.9 H fields (acct.ops[].marker_bytes and .call, keyed by Operation.ID)
    CG                        *CGEngineFacts // §6.9.1–§6.9.3; nil when the host has no engine
    Plugins                   []PluginFact   // §6.9.4
    ConfigJSON                string         // engine config JSON; hashed into cg.engine.config_hash (§6.1), never sent
}

// ResponseFacts holds the §6.6 Response fields. Every field but Status is optional (E4: absent is
// unknown).
type ResponseFacts struct {
    Status      int
    ErrorKind   *string
    StopReason  *string
    Bytes       *int
    BlkText     *int
    BlkThinking *int
    ToolUseBy   map[string]int // resp.tool_use_by (H→M, §6.5.2), by raw tool name; resolved to tool keys at encode
    SSEBuffered *bool
    Error       *ErrorClassFacts // resp.error.* (§6.6.2); nil when the host has no class
}

// ErrorClassFacts is the class of one upstream error (§6.6.2). It never holds the error text.
type ErrorClassFacts struct {
    ProviderType string // allowlisted provider error.type, else "other"
    Class        string // prompt_too_long | max_tokens_too_large | request_too_large | other
    PromptTokens, MaxTokens, LimitTokens *int
}

// OpsHostFacts holds the §6.9 H fields, keyed by Operation.ID.
type OpsHostFacts struct {
    MarkerBytes  map[string]int
    Calls        map[string]CallFacts // acct.ops[].call; CallFacts.ID and .Reason join to the call event (§6.15)
    AppliedCalls map[string]string    // rewrite op ID -> Call.ID whose result it applied (acct.ops[].applied_call)
}

type Ping struct {
    Ping   accountant.Ping // as for PingOps. A refused ping fills Session, ThreadID, Model and Host too;
                           // only Usage stays zero
    Window string          // the keep-alive window id: accountant.PingWindowID(thread, window start), the
                           // same id PingOps puts in PingFacts.PingWindow; the module hashes it
    ParentThreadID string  // thread.parent (§6.2): the thread this one was forked from, hashed the same
                           // way as a request's; "" when the thread has no parent (accountant.Ping has no
                           // Parent field, so the host gives it here)
    CallID string          // the committed call this ping stands in for (that call's Call.ID), hashed
                           // into call.id the same way as Call.ID; "" for a plain ping (§6.15.3)
    Host   PingHostFacts   // §6.10 fields marked H, the §6.2 identity (without request_hash and thread.turn), and
                           // the config JSON for cg.engine.config_hash
    Extra  map[string]any  // §6.12; declared keys only
}
func (e *Emitter) Ping(p Ping) // Deprecated (§6.15.3); with WithKeepAliveCalls it emits accountant.call

// PingHostFacts holds everything a host gives for one accountant.ping event beyond the envelope.
type PingHostFacts struct {
    Identity   IdentityFacts  // §6.2, without request_hash and thread.turn (a ping carries neither)
    Fields     PingHostFields // §6.10 cg.ping.* fields
    ConfigJSON string         // as HostFacts.ConfigJSON
}

// Call is one model call that the host makes itself (§6.15).
type Call struct {
    Session         string
    Thread          accountant.Thread
    ID              string    // the host's call id, unique in the session; hashed into call.id
    ParentRequestID string    // RequestMeta.RequestID of the request that started it; hashed into call.parent_request_hash
    At              time.Time // the start time of the call; the record Timestamp
    Call            accountant.ModelCall // model, host, usage, Detached; Params is not sent
    UsagePresent    bool                 // false: call.tokens is absent, not zero
    Host            CallHostFacts
    Extra           map[string]any
}
func (e *Emitter) Call(c Call) // refuses reason "keepalive" without WithKeepAliveCalls

const ReasonKeepAlive = "keepalive" // the one built-in call.reason

type CallHostFacts struct {
    Identity   IdentityFacts   // §6.2, without request_hash and thread.turn
    Fields     CallHostFields  // §6.15 call.* fields
    KeepAlive  *KeepAliveFacts // call.keepalive.*; sent only for reason "keepalive"
    ConfigJSON string
}
type CallHostFields struct {
    Reason, Component, Purpose, Outcome, ErrorKind, Currency string
    Status, LatencyMs *int
    Error             *ErrorClassFacts
    Cost              *float64
}
type KeepAliveFacts struct {
    Window, Kind, RefuseReason              string
    Index, ScheduledOffsetMs, PrefixTokens *int
    ProjectedCost                          *float64
}

// LateCall is one late host call (§6.15.4). BuildLateCall turns it into a Call.
type LateCall struct {
    Session                    string
    Thread                     accountant.Thread
    ID, ParentRequestID        string
    At                         time.Time
    Call                       accountant.ModelCall // BuildLateCall sets Detached
    Cost                       *float64             // accountant.CallCost(...).Cost(); nil: unpriced
    Currency                   string               // usd | credits | other
    Reason, Component, Purpose string
    Status                     int                  // 0: no response
    Failure                    Failure
    Error                      *ErrorClassFacts
    LatencyMs                  *int
    Identity                   IdentityFacts
    ConfigJSON                 string
    Extra                      map[string]any
}
func BuildLateCall(l LateCall) Call
func CallCostOf(c accountant.ModelCall, priced *float64, currency string) *float64 // the §6.9 cost rule

// Signal is one client lifecycle signal that the host accepted (§6.13).
type Signal struct {
    Session, User, Tenant string // hashed by the module; never sent in clear
    Event, Kind, Effect   string // enums of §6.13
}
func (e *Emitter) Signal(s Signal)

func (e *Emitter) ForgetThread(session, thread string) // the host calls it when it drops the thread
func (e *Emitter) Close() // emits the last accountant.stats event
func (e *Emitter) ExportErrorHandler() otel.ErrorHandler
```

A refused ping has no `PingOps` call, so the host cannot read `PingFacts.PingWindow`. The accountant exports
the rule that `PingOps` uses (`PingWindowID`), and the host calls it for every decision, so the window id
has one format in one place. This is one of the accountant changes of §10.

The module computes `common_prefix`, so it keeps, for each thread, a copy of the cumulative hashes of the
last forwarded body. Two rules bound that state:

1. `WithMaxThreads(n)`: when a new thread would exceed `n`, the module drops the thread it used least
   recently. The next request of that thread has no `common_prefix`.
2. `ForgetThread`: the host calls it when it drops a thread from its own stores. The accountant's `Trackers`
   also drop threads by themselves (§W5.3 in [`cortex-wiring.md`](../cortex-wiring.md)), and the host is not
   told which. So the module's state and the accountant's state are bounded on their own and do not stay
   matched. That is safe: a thread the module dropped only loses `common_prefix` on its next request.

The per-thread state is a `container/list` LRU (`threadstate.go`), keyed on the request's own
`RequestMeta.Session` and `Thread.ID` (`threadKey`, not re-hashed: the key never leaves the module). `put`
stores a copy of the forwarded body's position hashes (`Body.Pos`), never the host's own `Body`, because the
host may reuse or mutate its own backing array once `Request` returns (E6); both `get` and `put` move the
thread to the front, and a `put` past `WithMaxThreads` evicts from the back.

Left to the builder, decided while building:

- `cg.engine.config_hash` (§6.1) and `acct.interaction`/`acct.interaction_caused` (§6.8) had no owner across
  the parallel field-encoding branches. They land on `HostFacts.ConfigJSON`/`PingHostFacts.ConfigJSON`
  (hashed by `Emitter.encodeConfigHash`), and on `encodeCacheAcct` alongside the rest of §6.8.
- `body.out`, `common_prefix` and the per-thread state update are all skipped on a denied response
  (`resp.error_kind` `denied`): the request never went upstream, so none of them applies (§6.5, §6.6).
- Every `TierTokens`-shaped JSON value — `cache.effects[].saved`/`.caused`, `acct.ops[].saved`/`.caused`,
  `acct.ops[].call.tokens`, `cg.ping.tokens`, `acct.interaction`/`.interaction_caused` — always writes all
  four tier fields once its `TierTokens` is computed, never an omit-zero subset (the `tierMap` convention,
  `cacheacct.go`). The parallel branches wrote some of these with omit-zero; review round 1 unified them.
- The §6.5.2 tool-key rule (the allowlisted name, else the hashed `id`) resolves `resp.tool_use_by` the same
  way it resolves `trigger.tool_results_by` (`toolKey`/`toolKeyMap`, `tooldecl.go`): both join to
  `tools.decl` by the same key, and neither leaks an unallowlisted name.
- `plugins[].action` (§6.9.4) names no closed list, so the module cannot normalize an unknown value to
  `other` the way it does for a declared enum. It keeps the host's value verbatim, after a format check only
  (the same pattern a declared `Names.Enums` value must match); see the judgment-call note in `plugins.go`.

## 9. Transport and the central collector

1. Each host calls `NewProducer`, builds an OTel `LoggerProvider` with a batch processor, the OTLP/HTTP
   exporter, and a resource that holds `ResourceAttributes(p)`, and passes `provider.Logger("accountant/events")`
   and `p` to `New`. If the host already has a `LoggerProvider` for other logs, it builds a second one for
   events, because one resource cannot hold two `service.name` values.
2. Export goes over TLS to the collector endpoint, with a bearer token for each deployment.
   A deployment may turn the bearer token off and rely on TLS and the private network alone, as a
   deliberate, recorded choice for its first rollout. `context-guru`'s `deploy/events-collector/`
   made this choice (its README names it); the collector config keeps the `bearertokenauth`
   extension in place, commented out, for the real-authentication work to reuse.
3. The central collector is the OpenTelemetry Collector (contrib distribution), with:
   - the `otlp` receiver and the `bearertokenauth` extension,
   - a `transform`/`filter` processor that applies E3,
   - the `clickhouse` exporter, which writes to the database in §9.1.
4. Buffering is in memory, in the batch processor (default queue 2048 records). An offline laptop loses what
   overflows the queue; `producer.seq` shows the gap. A disk spool is later work (non-goal 4).

### 9.1 Storage and access

**Decided: one live ClickHouse database**, shared by all researchers of a deployment. The volume is small:
100 users at about 2,000 requests a day is about 200,000 events a day, about 1 GB before compression. The
estimate is rough: a request with many tools is larger (`tools.decl`), so measure it with the test fixtures. So
ClickHouse is chosen for the queries (wide scans, window functions over threads, `Map` and array columns),
not for scale.

**Landing table.** The Collector's `clickhouse` exporter writes its own fixed table, `otel_logs`. Every
attribute goes into one `LogAttributes Map(String, String)` column, so numbers arrive as strings, and nested
groups arrive as JSON text. Researchers do not query this table.

**Typed tables.** Materialized views read each new `otel_logs` row and write it to one typed table for each
`EventName`:

| Table | From | Sort key |
|---|---|---|
| `request_events` | `accountant.request` | `(session_hash, thread_id, at)` |
| `call_events` | `accountant.call` | `(session_hash, thread_id, at)` |
| `ping_events` | `accountant.ping` (deprecated, §6.15.3) and the keep-alive `accountant.call` rows (`call.reason` `keepalive`) | `(session_hash, thread_id, at)` |
| `signal_events` | `accountant.signal` | `(session_hash, at)` |
| `stats_events` | `accountant.stats` | `(producer_id, producer_run_id, producer_seq)` |

- The sort keys favour reading one thread in order. A query that filters only on time gets monthly partition
  pruning and then scans the month. At this volume that is acceptable. If time-only queries become slow, add
  a `minmax` skip index on the time column.
- Dotted names become underscores: `tokens.cache_read` → `tokens_cache_read`.
- `ping_events` has a column `event_name`: `'accountant.ping'` for an old-style ping row, `'accountant.call'`
  for a keep-alive call, written by a second materialized view, `ping_events_call_mv`. It reads the
  `otel_logs` rows with `EventName = 'accountant.call'` and `call.reason = 'keepalive'`, and writes each one
  to `ping_events` with `event_name = 'accountant.call'`. It copies `producer_seq` (from `producer.seq`) and
  `at` as they are, so they match the row's `call_events` copy, and the identity columns (`session_hash`,
  `thread_id`, and the other §6.2 identity hashes) and the §6.1 resource columns as they are. It sets
  `request_hash` and `thread_turn` to `NULL`, because no `accountant.call` event carries `request_hash` or
  `thread.turn` (§6.15 intro): the call event carries no `request_hash` to copy. It maps each `call.keepalive.*`
  field to the `cg_ping_*` column of the same meaning (`window`, `kind`, `index`, `refuse_reason`,
  `scheduled_offset_ms`, `prefix_tokens`, `projected_cost`, `summary_refresh`), and these generic `call.*` fields to a
  `cg_ping_*` column: `call.outcome` → `cg_ping_outcome`, `call.status` → `cg_ping_status`, `call.error_kind`
  → `cg_ping_error_kind`, `call.latency_ms` → `cg_ping_latency_ms`, `call.tokens` (`input`, `cache_read`,
  `cache_write_5m`, `cache_write_1h`, `output`) → the matching `cg_ping_tokens_*` column, `call.cost` →
  `cg_ping_cost`, `call.currency` → `cg_ping_currency`. The `call.tokens` mapping has no condition on
  `call.outcome`: the copy keeps tokens for every outcome, also a `failed` one, because a failed call that
  carries usage was billed, so its tokens are real (§6.15: `call.tokens` is "Present when the call has
  usage"). §6.10's "Sent pings only" rule for `cg.ping.tokens` (§6.10) holds for `accountant.ping` rows
  only; it does not bind this mv's rows, so a sum of `cg_ping_tokens_*` over `ping_events` can differ
  between an old-style ping and a new-style keep-alive call for the same failed outcome. So
  `ping_events` holds `cg_ping_summary_refresh` for both event names: from `cg.ping.summary_refresh`
  on an old-style ping row, and from `call.keepalive.summary_refresh` on a keep-alive call row, by
  this mv's mapping above.
  - Because of this mv, `ping_events` holds every keep-alive once, under either event name, and `pings` and
    `ping_windows` (below) read every row of `ping_events` and never read `call_events`: the mv already put
    the keep-alive's row there. The `calls` and `gaps` views instead read `call_events` directly, so they
    filter `ping_events` down to its `event_name = 'accountant.ping'` rows only, or they would count a
    new-style keep-alive twice.
  - A keep-alive call sent before this mv existed, or during an outage of it, still has a `call_events` row.
    The `--backfill-calls` upgrade step (context-guru's `upgrade-sql.sh`) replays this mv's own `SELECT`
    over `otel_logs` for a given cutoff, the same way it replays `call_events_mv`, so it backfills the row's
    `ping_events` copy too, for any row still inside the `otel_logs` retention window. So `pings` and
    `ping_windows` need no special deploy order against the mv: a gap the mv's downtime left behind closes
    once the backfill runs.
- Every typed table has the column `at DateTime64(3)`, the record's `Timestamp` (§6), and partitions on it.
  The nested `acct.ops[].at` is a position, not a time, and is a different column (`acct_ops.at`).
- The resource attributes of §6.1 are copied from `ResourceAttributes` to typed columns (`producer_id`,
  `producer_run_id`, `producer_kind`, `producer_version`, `producer_accountant_version`, `cg_engine_version`)
  in every typed table, so no query reads the map.
- Each list (`acct.ops`, `acct.failed_checks`, `cache.effects`, `cg.components`, `cg.expand.by_origin`, `plugins`,
  `tools.decl`) becomes an array of named tuples, parsed with `JSONExtract`. Each tool-key map becomes a
  `Map(String, UInt32)` column.
- Extras become two map columns, `x_num Map(String, Float64)` and `x_str Map(String, String)` (§6.12).
- A scalar field becomes a `Nullable` column when the field **or its group** can be absent: every `?` field,
  and every field of a group that can "not apply" (`body.out.*`, `cache.*` and `acct.*` when `acct.computed` is false, `cg.*`, each `cg.*` sub-group). An absent
  value is stored as `NULL`, so E4 holds in storage: a `NULL` is unknown or not applicable, a `0` is a real
  zero. Only a field that every record of its table has is a plain column.
- ClickHouse has no `Nullable(Array)`, `Nullable(Map)` or `Nullable(Tuple)`. So:
  - a list or a map is never `Nullable`. Absent is stored as empty. Where "unknown" differs from "none", a
    flag says it: `tools.decl_known` (§6.5.2), and `acct.failed_checks` is always sent, empty when every check
    passed;
  - a group such as `cache.boundary`, `cache.shared_warm` or `common_prefix` becomes one `Nullable` column for
    each member (`cache_boundary_section`, `cache_boundary_index`);
  - inside a list of tuples, an optional member is a `Nullable` tuple member (for example
    `acct_ops.size_before_bytes Nullable(Int64)`).
- Many optional fields are absent on most rows. So each typed table sets
  `nullable_serialization_version = 'allow_sparse'`. With it, a `Nullable` column that is mostly `NULL`
  stores only its non-`NULL` values and their positions, with no null map. Without it, every `Nullable`
  column stores a value and a null-map byte for every row. The flag needs ClickHouse 25.12 or later, and it
  is off by default. `ratio_of_defaults_for_sparse_serialization` (default 0.9375) sets the share of
  `NULL`s at which a column becomes sparse.
- Partition by month of `at`. Retention is a table `TTL` on `at`, set for each deployment. The `otel_logs`
  table has a short `TTL` (7 days), because the typed tables hold the data.

**Curated views.** Researchers query these views:

| View | One row is |
|---|---|
| `requests` | one request: the core columns (identity, client, route, model, time, tokens, cost, cache, trigger, response), the computed gaps (§6.4), `reliable` (§6.8.1), `first_of_thread` and `pipeline_share` (below). The other groups are in their own views, so `SELECT *` stays readable. |
| `request_shape` | one request: `body.in.*`, `body.out.*`, `tools.decl_known`, `limit.*` |
| `cg_requests` | one request: every `cg.*` column, including `cg.ka.*` |
| `ops`, `failed_checks`, `cache_effects`, `components`, `plugin_calls`, `tool_decls` | one entry of the list of that name, with the request's `at`, identity and `thread_id`, so no query needs `ARRAY JOIN` |
| `calls` | one host call: every `call_events` row, plus each `acct.ops` spend entry whose `call.id` has no `call_events` row in the same `session_hash` (`reason` NULL, `parent_request_hash` = the request's `request_hash`), plus each `event_name = 'accountant.ping'` row of `ping_events` as a call with `reason` `keepalive`. The second part is wider than §6.15.2 rule 3: it also counts a spend entry whose call event was lost, not only one with no `call.id`, so that cost is counted once instead of nowhere. It can count twice only if a call event has a different `session_hash` than its request; the booking rules have no such path, because a late call keeps its parent request's session. So each host call is one row, and a cost query sums one column by `currency`. |
| `pings` | one ping decision, with `idle_ms` and the model and route of the request that opened its window. Reads every row of `ping_events`, both event names, and never reads `call_events`: the `ping_events_call_mv` already copied each keep-alive call's row there. |
| `ping_windows` | one keep-alive window, from every row of `ping_events` (both event names; it does not read `call_events`, for the same reason as `pings`): its pings (sent, refused, failed), their total cost and its `currency`, the idle time of the last sent ping, and the next request of its thread joined on `cg.ping.window` = rescue `change`, with `rescued` (bool) and the rescued tokens. A window with no next request has `rescued` NULL. |
| `threads` | one thread: request count, first and last time, tokens by tier, cache hit ratio, trigger counts |
| `signals` | one client signal, with the session's next request, if there is one |
| `gaps` | one gap in `producer.seq`: `producer_id`, `producer_run_id`, first missing seq, `missing` count. Reads the `producer_seq` of `request_events`, `call_events`, `signal_events`, `stats_events`, and only the `event_name = 'accountant.ping'` rows of `ping_events`. Before `call_events` existed, each `accountant.call` row's seq looked like a gap, because no typed table carried it; `gaps` now reads `call_events` too, so it does not. The `ping_events` filter keeps the mv's copy of a keep-alive call from adding its seq a second time: a repeated seq does not create a gap by itself, but it would make the same seq look used by two different records. |
| `savings` | one `producer_id`, day and currency: the total saving, as the dashboard's `total_saved_usd`. It is `booked_preset` − the cost of the `calls` rows whose `reason` is not `keepalive` + (`booked_keepalive` − the cost of the sent `calls` rows with `reason` `keepalive` and a kind that is not `manual`) + `booked_manual` + `booked_defer`. `booked_manual` is net, so a manual ping's cost is not taken off a second time. The view does not join the request and call sides on currency; it unions them, grouped by `(producer_id, day, currency)`, so each side's cost sums into the group of its own currency. On the request side it groups by `coalesce(cost_currency, 'usd')`; a request with no `cost.currency` has no money field (§6.7) and so adds only zeros to its `usd` group. On the call side it groups by `coalesce(call_currency, 'usd')`. (X2, K5) |

**Derived columns.** Some checks need a value that other fields give. The views compute each one once, so
each monitor does not write it again, and no field sends it twice (§6.14). A column can read fields of
another view's group (for example `defer_rebuild` reads `cache.phase` and `tools.decl`): the view joins them
from the typed table, so a researcher never joins by hand.

| View, column | Computed as | Used by (context-guru `docs/invariants.md`) |
|---|---|---|
| `requests.reliable` | No entry of `acct.failed_checks` has `fatal`. | saving studies, K11 |
| `requests.first_of_thread` | No earlier request of the same `session_hash` and `thread.id`, in any `producer_run_id`. NULL when the answer cannot be known: (1) a run of the same `producer_id` that holds rows of this session has a `producer.seq` gap at or before this row's `at`, so the earlier request may be the lost one, also after a restart; or (2) the session has rows near the `TTL` horizon (its first kept row is less than 1 day after now − `TTL`), so earlier rows may be deleted. A session that lasts more than 1 day can still look new; the margin is a choice. | X4 |
| `requests.pipeline_share` | `booked_preset` ÷ (`cost.amount` + `booked_preset`). A query that sums it over many requests sums the two parts first, and groups by `cost.currency`. | X6 |
| `request_shape.search_tools_sent` | The entries of `tools.decl` with `search` true and `state` `sent` or `added`. More than 1 is a breach. | D6 |
| `request_shape.defer_rebuild` | `none`, or `proven` / `unproven`: the `state` of a `tools.decl` entry changed against the previous request of the thread, on a request with `cache.phase` `cold` (`proven`) or not (`unproven`). | D2 |
| `request_shape.defer_turned_off` | `cg.defer.retries_400` > 0, and no deferred tool on the later requests of the thread. | D5 |
| `ping_windows.manual`, `ping_windows.held_bytes` | The window has a ping with `cg.ping.kind` `manual`; the sum of `body.out.S.bytes`, for `S` in `tools`, `system` and `messages`, of the request that opened it. | K13, K14 |

**Access.**

1. Each researcher has one read-only ClickHouse account. Only the Collector's account can write.
2. Access is over TLS, and only through the deployment's VPN or SSO proxy. No public port.
3. Each researcher account has a settings profile: `max_execution_time`, `max_memory_usage`, and a quota on
   queries for each hour. So one heavy query cannot slow down ingest. If load grows, add a read replica for
   researchers.
4. The hash key (§5) is never stored in the database or given to a researcher account.

**Clients.** Researchers use any ClickHouse client:

- SQL: `clickhouse-client`, DataGrip or DBeaver.
- Notebooks: `clickhouse-connect` (Python), which returns pandas or Polars frames. R and Julia have drivers.
- Shared charts, optional: Grafana or Superset on the same database.

```python
import clickhouse_connect
db = clickhouse_connect.get_client(host="events.example", username="alice", password=..., secure=True)
df = db.query_df("SELECT * FROM requests WHERE at >= now() - INTERVAL 7 DAY")
```

**Example queries.**

Cache hit ratio by trigger, last 7 days:

```sql
SELECT trigger_kind,
       sum(tokens_cache_read) / sum(tokens_input + tokens_cache_read
                                   + tokens_cache_write_5m + tokens_cache_write_1h) AS hit_ratio,
       count() AS requests
FROM requests
WHERE at >= now() - INTERVAL 7 DAY
GROUP BY trigger_kind ORDER BY requests DESC;
```

Keep-alive value: share of windows with a sent ping that rescued the next request, by idle time:

```sql
SELECT intDiv(last_sent_idle_ms, 60000) AS idle_min, avg(rescued) AS rescue_rate,
       count() AS windows, currency, sum(ping_cost) AS cost
FROM ping_windows WHERE sent > 0 AND rescued IS NOT NULL
GROUP BY idle_min, currency ORDER BY idle_min, currency;
```

Missing events for each producer run (lost or refused; subtract `stats.refused` for the lost ones, §6.11):

```sql
SELECT producer_id, producer_run_id, sum(missing) AS lost
FROM gaps GROUP BY producer_id, producer_run_id HAVING lost > 0;
```

## 10. Host work

| Host | Work |
|---|---|
| context-guru proxy | Already imports accountant. Build the `Emitter`; fill `HostFacts` from the proxy's request timing and response parse, the engine's components and the keeper; emit a `Ping` event from the keeper for each decision; emit a `Signal` event from `keeper.signal` (the `POST /signal` route); declare the extras of §6.12; hook `Close` to shutdown. |
| Cortex | Imports accountant only after the wiring in [`cortex-wiring.md`](../cortex-wiring.md) lands. Timing comes from the listener; response facts from `inference-parser`; `plugins` from `Invocations`; ping decisions from the `context-guru` plugin's keep-alive. Cortex has no client signal route today, so it sends no `accountant.signal`. |

Cortex fills the schema from its `SessionEvent` like this. A field that is not listed is not sent (§6.14).
`user_hash` is the one exception: Cortex reads it by the §5 order, not from one `SessionEvent` field
alone, because step 2 to 4 of that order need the request body, not just `SessionEvent`.

| `SessionEvent` | Schema field |
|---|---|
| `SessionID`, `RequestID` | `session_hash`, `request_hash` |
| `Identity.Subject`, else the `metadata.user_id` body field by the §5 order | `user_hash` |
| `Identity.AgentID`, else `TLS.PeerSPIFFEID` | `workload_hash` |
| `Client.Name`, `Client.Version` | `client.name`, `client.version` |
| `Host`; `RequestedHost` set | `route.host_hash`; `route.redirected` |
| `At`, `Duration` | the record `Timestamp`, `time.total_ms` |
| `StatusCode`, `Error.Kind` | `resp.status`, `resp.error_kind` |
| `Phase` `denied` | `resp.error_kind` `denied`, and the denying `plugins` entry |
| `BytesDown` | `resp.bytes` |
| `Invocations.Inbound`, `.Outbound` | `plugins` |
| `Plugins["body-mutation"]` | `plugins[].mutated` |
| `Plugins["toolprune"]` | a `plugins` entry, and `tools.decl[].state` `removed` |
| `Plugins["cost"]` | `cost.amount`, `cost.source`, `cost.provenance`, `cost.currency`, `cost.refused`, `limit.budget.used_pct` |
| `Inference.Model`, `.RequestedModel` | `model.sent`, `model.requested` |
| `Inference.Temperature`, `.TopP`, `.MaxTokens`, `.Stream`, `.ToolChoice` | `params.*` |
| `Inference.FinishReason`, `.ToolCalls` | `resp.stop_reason`, `resp.tool_use_by` |
| `Inference.ToolResults[].IsError` | `trigger.tool_errors` |
| `Inference.InputTokens`, `.CacheReadTokens`, `.CacheWriteTokens`, `.OutputTokens`, `.ReasoningTokens` | `tokens.*` |

Not sent from Cortex: `Seq` (`producer.seq` covers gaps), `Tunnel` and `TunnelReason` (not inference),
`HTTPMethod` and `HTTPPath` (a path segment can hold a secret), `Client.Raw`, `Identity.Scopes`,
`Error.Message`, the TLS version and cipher, `AgentRole` (§6.14), `IsAction`, and every content field.

The accountant needs one more change for this schema: `PingWindowID` is exported (§8). `CheckFailure` has the
typed number fields (§6.8.1, accountant#90), and `Result` has the count and the age of the active operations
(§6.8, accountant#91).

Both hosts need:

1. Config: `events.enabled`, `events.endpoint`, `events.token`, `events.hash_key_file`, `events.hash_key_id`.
2. A persisted `service.instance.id` (random, created on first start).
3. Monotonic timing points: `t0`, last request byte, forward, connect, first byte, first token, end.
4. Per-thread memory of the previous `t0` and response end, for the gaps.

### 10.1 Shared host helpers

Hosts do not write their own mapping to `HostFacts`. They call these helpers, so every host fills the same
fields by the same rule.

```go
package events

type TimingPoints struct {
    Start, LastRequestByte, Forward, FirstByte, FirstToken, End time.Time // zero: not seen
    Connect       time.Duration
    ConnectReused bool
}
func TimingFromPoints(p TimingPoints) TimingFacts // §6.4 anchor pairs

type RouteInput struct{ Tenant, Project, Provider, ModelRequested, ClientName, ClientVersion string }
type ResponseInput struct {
    Status      int
    Failure     Failure
    StopReason  string
    SSEBuffered *bool
}
func ResponseFromInput(r ResponseInput) ResponseFacts
func BuildHostFacts(route RouteInput, resp ResponseInput, timing TimingPoints) HostFacts

type Failure string // FailureNone, FailureUpstreamTimeout, ...Refused, ...DNS, ...TLS, FailureUpstream,
                    // FailureClientCanceled, FailureProxy, FailureDenied
func ErrorKind(status int, f Failure) string        // resp.error_kind, "" when none
func FailureOf(err error, clientGone bool) Failure  // classifies a Go transport error
func ErrorClass(providerType, class string, promptTokens, maxTokens, limitTokens int64) *ErrorClassFacts // resp.error.*, call.error.*; nil when none
```

The `resp.error_kind` rule (§6.6):

1. If the host gives a `Failure`, the kind is that value. A value outside the §6.6 list is "other" (E1).
2. If the status is 429, the kind is `rate_limited`.
3. If the status is 529, the kind is `overloaded`.
4. If the status is 400 or above, the kind is `upstream_error`: the upstream answered with an error.
   `resp.status` holds the exact status, and `resp.error.*` (§6.6.2) the class of a 4xx.
5. Else the kind is absent.

A host that writes an error status itself (a gate refusal, a read limit) gives its own `Failure`, so that
status never reads as `upstream_error`.

A host maps each of its own errors to one `Failure`. `FailureOf` does this for a Go error of an upstream
call. A transport cause (DNS, TLS, refused) wins over a client that left at the same time.

The provider error class is in the host module: `providerfacts.ClassifyProviderError(status, body)`. It
gives the provider's error type, a fixed class (`prompt_too_long`, `max_tokens_too_large`,
`request_too_large`) and the numbers of the message (prompt tokens, max tokens, limit). It never keeps the
message text. `events.ErrorClass(pe.Type, pe.Class, pe.PromptTokens, pe.MaxTokens, pe.Limit)`
maps its result to `resp.error.*` and `call.error.*` (§6.6.2).

## 11. Left to the builder

- The exact Go names of `HostFacts` and `PingHostFacts`, and which fields are pointers.
- How the module encodes nested groups (map values or flattened dotted keys), as long as the collector
  transform and the storage schema match it.
- The DDL of the typed tables, the materialized views and the curated views (§9.1).
- The exact rule for `side_call`, `background` and `teammate` for each client. The rules above are the default.
- The enum values of each component's and plugin's `reason`, of `cg.sweep.warm_gate`,
  `cg.defer.client_search_disabled`, `cg.defer.probe`, `cg.ka.strategy`, `cg.ka.skip_reason` and
  `cache.host_miss_reason`. Each host declares them, and a new value is a new enum value, never free text.
- Test fixtures. At least: one thread of three requests with one ping and a rescue; one request for each
  `trigger.kind`; a refused ping; two pings in one window and one rescue; a restart (new `run_id`); the E2 reflection test; a fuzz test that no input string reaches an attribute unchecked;
  an extra of each type, an undeclared extra and a wrong-type extra (dropped and counted); a failed `sum` check
  with its numbers; a request with one MCP tool (its name is not sent); each signal; a Cortex request that a
  plugin denied (no `Compute`); a refused ping; a host enum with no declared list (sent as `other`).

## 12. Open questions

1. Is `model.requested`/`model.sent` acceptable under "structure only"? This design keeps model ids, with a
   format check, because caching and pricing research depends on them. The format check still lets a client put
   up to 96 characters of its own choosing there. The stricter option is an allowlist of known model ids, with
   `other` for the rest.
2. Consent: does each user opt in at install, or does the deployment owner decide? The design assumes the
   deployment owner turns it on.
3. Who holds the hash key, and is it per study or per organisation?
4. Deletion on request: a user may ask for deletion of their data (for example under GDPR). The key holder can
   compute that user's `user_hash`, and a delete by `user_hash` then removes the user's rows. Who does this,
   and within what time? Rows with no `user_hash` cannot be found this way. Because the id source falls
   back from `a:` to `d:`, and an older session can still give the `l:` form (§5), one person can have
   more than one `user_hash`: one for each account id, device id, legacy id and credential id they used
   (for example, one person with two API keys has two hashes). A delete request may need to cover more
   than one hash.
5. Built-in tool names (`tools.decl[].name`) are sent in clear, from an allowlist of the client's own tools. Is
   that acceptable under "structure only"? The stricter option sends only the hashed `id`.
6. Does the context-guru engine run in Cortex, through the `context-guru` plugin? If it does, Cortex fills
   `cg.*` too. If it does not, `cg.*` exists only in the context-guru proxy's events, and its groups could
   become extras instead. Extras hold scalars only, so `cg.expand.by_origin` and `cg.components` would then
   need another form.
7. The booked dollars are extras of the context-guru proxy (§6.12). Cortex also computes avoided cost. If both
   hosts book the same figures, they become a schema group (`booked.*`, not authoritative).
8. Is `tenant_hash` needed in deployments that are not hosted? This design makes it optional, and absent there.
