# Releasing accountant

A release is four semver git tags on the same `main` commit: `vX.Y.Z`, `metrics/vX.Y.Z`,
`host/vX.Y.Z` and `events/vX.Y.Z`. The Go module proxy serves the tags. There is no binary to build.
Pushing a `v*` tag runs [.github/workflows/release.yaml](.github/workflows/release.yaml).

## Why four tags

The repo has four Go modules:

- `github.com/rossoctl/accountant` (the root, stdlib only).
- `github.com/rossoctl/accountant/metrics` (in `metrics/`, imports OpenTelemetry).
- `github.com/rossoctl/accountant/host` (in `host/`, the shared host runtime, accountant#150).
- `github.com/rossoctl/accountant/events` (in `events/`, structural event collection, imports the
  OpenTelemetry logs API, accountant#85).

Go finds a nested module only from a tag that starts with its folder name: `metrics/vX.Y.Z`,
`host/vX.Y.Z`, `events/vX.Y.Z`. A tag `vX.Y.Z` does not version any nested module. Without the
extra tags, a host must pin a nested module to a commit pseudo-version. Hosts pin tags, never
commits. So each release has all four tags, with the same version number.

## The root requirement in a nested module

`metrics/go.mod`, `host/go.mod` and `events/go.mod` each use `replace github.com/rossoctl/accountant => ../`.
Inside this repo, the `replace` builds each nested module against the root code at the same commit.

Go uses a `replace` only in the main module. A host that imports a nested module ignores the nested
module's `replace`. So the nested module's `require` of the root module is the only minimum it can set
for the root module. Go takes the highest version that any module requires (MVS).

- **The `require` names a real root version: a tag or a `main` pseudo-version.** Never use `v0.0.0`.
  With `v0.0.0`, the host's own root pin wins, even when that pin is older than the root code the
  nested module was tested with. The build then mixes versions, and no test checks the mix.
- **Raise the `require` when a nested module starts to need newer root code.** A commit cannot name its
  own pseudo-version. So merge the root change first. Then raise the `require` in a second PR.
- `TestNestedModulesRequireARealRootVersion` (`nested_require_test.go`) fails on a placeholder version.
  It cannot check that the version is new enough. That stays a review item.

A host should still require all four modules at the same version. The nested module's `require` is a
floor, not a replacement for that rule.

## Choose the version

While the version is below 1.0, use these rules:

- MINOR (`v0.2.0`): a change that alters `Compute` results, or a change to the public API in
  `accountant.go`, or a change to the generated cases in `test/cases/`. Hosts import these cases,
  so a case change can break a host test.
- PATCH (`v0.1.2`): a fix that changes none of the above.

Say in the PR title which kind a change is, so the release notes show it.

## Steps

1. Merge the work to `main`. Wait for CI to pass on `main`.
2. Fetch and check out `main`: `git fetch origin main && git checkout origin/main`.
3. Create all four tags on the same commit:
   ```
   git tag -s vX.Y.Z -m "vX.Y.Z"
   git tag -s metrics/vX.Y.Z -m "metrics/vX.Y.Z"
   git tag -s host/vX.Y.Z -m "host/vX.Y.Z"
   git tag -s events/vX.Y.Z -m "events/vX.Y.Z"
   ```
4. Push the tags in two commands. Do not push all four at once.
   ```
   git push origin metrics/vX.Y.Z host/vX.Y.Z events/vX.Y.Z
   git push origin vX.Y.Z
   ```
   - GitHub creates no push event for a tag when more than three tags are pushed at once. The
     workflow then does not run. Each command above pushes at most three tags.
   - Push the nested-module tags first. The workflow checks that they exist on the remote when the
     `vX.Y.Z` tag arrives.
   - Push the `vX.Y.Z` tag alone, last. Only a `v*` tag starts the workflow. A nested-module tag
     alone is not checked.
5. Wait for the Release workflow. It does these things:
   - It fails if the tag is not semver or the commit is not on `main`.
   - It fails if `metrics/vX.Y.Z`, `host/vX.Y.Z` or `events/vX.Y.Z` is missing, does not point to a
     commit, or is on another commit.
     - Missing: the message names the commands that create and push the tag.
     - Not a commit: the Go module proxy cannot serve such a tag. The message names the commands to delete it and create it again on the release commit.
     - On another commit: the message says not to move a published tag. Publish the next PATCH version.
     After you fix a missing tag or a tag that is not a commit, re-run the workflow: Actions, the failed run, Re-run. A push of a nested-module tag alone does not start a run.
   - It runs the same checks as `ci.yaml`, for the root module and for each nested module (`metrics`, `host`, `events`).
   - It asks the Go module proxy for all four tags before it creates the release. A tag that Go rejects as a version fails here, and no release is made.
   - It creates the GitHub Release with generated notes. A tag with a `-suffix` is a pre-release.
6. Confirm the GitHub Release exists: `gh release view vX.Y.Z --repo rossoctl/accountant`.
   If the workflow did not create it, do one of these, and say which one in the release PR or issue:
   - Re-run the workflow (Actions, the run, Re-run), when the cause is a fixed tag or a transient error.
   - Create the release by hand: `gh release create vX.Y.Z --verify-tag --generate-notes`.
     Add `--prerelease` for a tag with a `-suffix`.
7. Bump each host. Bump all four modules to the same version:
   `go get github.com/rossoctl/accountant@vX.Y.Z github.com/rossoctl/accountant/metrics@vX.Y.Z github.com/rossoctl/accountant/host@vX.Y.Z github.com/rossoctl/accountant/events@vX.Y.Z && go mod tidy`.
   The hosts are context-guru and Cortex.

## If a release is wrong

Do not move or delete a published tag. This holds for `vX.Y.Z`, `metrics/vX.Y.Z`, `host/vX.Y.Z` and
`events/vX.Y.Z`. The Go module proxy caches each tag for good.
Fix the problem and publish the next PATCH version. If the bad version must not be used,
add a `retract` directive for it to `go.mod`. Do this in `metrics/go.mod`, `host/go.mod` and
`events/go.mod` too when the nested module's tag is bad.

## History

- `metrics/v0.8.0` did not come from the workflow. A maintainer created it by hand on 2026-11-25, after the fact,
  on commit 52dd9e6 (the commit of `v0.8.0`). Before it, hosts pinned `metrics` to a commit pseudo-version.
  From the next release, the `metrics` tag became part of the process.
- `host/` was added for accountant#150 (2026-12-01). Its first release follows the same four-tag process
  from the start; there is no pre-`host` history for it to carry.
- `events/` was added for accountant#85 (2026-12-02). Its first release follows the same process; there
  is no pre-`events` history for it to carry.
