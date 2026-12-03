# CLAUDE.md - accountant

`accountant` is the context optimization saving tracker: a stdlib-only Go library that prices context
operations in tokens per billing tier. See [README.md](README.md) and [docs/](docs/).

## Rules

- Go 1.26, module `github.com/rossoctl/accountant`, package `accountant`. **The module imports only the standard
  library** (R3). `boundary_test.go` fails on any other import. Hosts (context-guru, Cortex) import
  `accountant`, never the reverse. Do not add host code, host names or host paths to Go files.
- `host/` is a nested module, `github.com/rossoctl/accountant/host`, for the shared host runtime a
  provider-API proxy needs (request/usage parsing, the request lifecycle, bounded stores;
  accountant#150). It may additionally import `github.com/tidwall/gjson` and `/sjson`, nothing else
  non-standard besides this repo's own root module; `host/boundary_test.go` fails on any other
  import. The "generic, no host concept" rule and the no-host-names rule apply to it exactly as to
  the root module -- see `docs/cortex-wiring.md` for what a host still keeps itself.
- `events/` is a nested module, `github.com/rossoctl/accountant/events`, for structural event
  collection (accountant#85): one OTel log record for each request and each keep-alive ping. It may
  additionally import the OpenTelemetry logs API only -- `go.opentelemetry.io/otel`,
  `go.opentelemetry.io/otel/log` and `go.opentelemetry.io/otel/attribute` -- never the OTel SDK,
  nothing else non-standard besides this repo's own root module; `events/boundary_test.go` fails on
  any other import. See `docs/events/events.md` for the schema.
- **The accountant is generic.** It knows cache tiers, the concept of a rate (the host's `SizedPricer`, never a rate value), ratios, operations, pings, misses and
  requests. It has no concept of one host: not the sweep, not a keep-alive substitute, not a preset, not
  a host component name. A host reports plain facts, for example context-guru's
  `KeepAliveReport.SweepAnswerUSD`. The host keeps any split that depends on its own concepts. A PR that
  needs a host concept goes back to the host. Do not add it here.
- The public API is `accountant.go` only: type aliases for `internal/engine`. A new exported name in the engine
  must be added there, or listed as hidden in `api_test.go`, or that test fails. Hosts import `accountant`
  and `accountant/test/cases`, never `internal/engine`.
- `Compute` is deterministic and does no I/O (R26). The one exception is a `log/slog` warning for each
  failed check.
- Cases in `test/cases/*.json` are generated. Edit `test/gen/gen_cases.py`, then run
  `go generate ./test/cases`. Never edit a JSON case by hand.

## Development procedure

1. Work on a branch. Do not commit to `main`.
2. Before a push, run these from the repo root. All three must be clean:
   - `gofmt -l .` (it must print nothing; always give it a path)
   - `go vet ./...`
   - `go test ./...`
   If you changed `metrics/`, `host/` or `events/`, run the same three from inside that directory
   too: each is its own Go module, and `./...` from the repo root does not reach into it.
3. If you changed a dependency or removed an import, run `go mod tidy -diff`. CI gates on it.
   A nested module's `go.mod` requires the root module at a real version (a tag or a `main`
   pseudo-version), never `v0.0.0`. If a nested module starts to use newer root code, raise that
   version in a follow-up PR after the root change merges. See `RELEASING.md`.
4. If you changed `test/gen/gen_cases.py`, run `go generate ./test/cases`. CI fails when the JSON cases are
   out of date.
5. If you change the behavior of `Compute`, update `docs/` in the same PR. The spec and the design
   are the source of truth. A code change that the docs do not describe is a bug.
6. **Commits: DCO sign-off is mandatory** (`git commit -s`). Author as the repo owner. AI attribution
   uses `Assisted-By: Claude (Anthropic AI) <noreply@anthropic.com>`; never `Co-Authored-By` or a
   "Generated with" line. Conventional-commit titles (`feat:`, `fix:`, `refactor:`, `docs:`).
7. Open a PR. End the PR body with the same `Assisted-By` line.

## Review process

Every PR gets two independent reviews before it is offered for merge. Do not wait for the user to ask.

- Fix each finding, or reply on the PR with the reason and proof. Reply to every finding.
- The budget is 2 rounds. Only the user grants more; you may ask.
- Run the `offload-review` skill (`.claude/skills/offload-review`, script `scripts/offload-review.sh`).
  Run it in the main session, not in a subagent. It starts two reviewers, and each posts a review on
  the PR. After the PR merges or closes, run `scripts/offload-review.sh <pr> --cleanup`.
- On macOS, set `OFFLOAD_CLAUDE_MODEL` if the reviewer backend must use a given model. Set
  `OFFLOAD_REVIEW_SCOPE` to limit what the reviewers read (for example, to skip generated JSON cases).

## How to write for me: ASD-STE100 style

Applies to every message the user must read: chat replies, issues, PRs, PR reviews, commit messages,
docs.

Write in the style of ASD-STE100 (Simplified Technical English). Less prose, less jargon.

- **Short sentences.** One idea per sentence. About 20 words at most in an instruction, 25 in a
  description.
- **Simple, common words.** Use one word for one meaning, and keep it the same all the way through.
  Prefer "use" to "leverage", "start" to "initiate", "help" to "facilitate".
- **Active voice.** Say who does what: "The sweep removes 2 outputs", not "2 outputs are removed".
- **No jargon without need.** If a technical term is necessary, say what it means the first time.
- **Lead with the result.** Then the facts, as numbered or bulleted points with real numbers.
- **Lists over paragraphs.** Bold the key fact in a point when it helps a fast reader.
- **No filler.** No hedging, no restating the question, no closing recap.

**Issues and PRs especially.** The description must be easy to read for someone who did not do the
work. Use short sections such as *Summary*, *What we found*, *Why it happens*, *Proposal* (or
*What changed* / *How it was tested* for a PR), *Open questions*. Put deeper technical detail in a
separate *Technical notes* section at the end.
