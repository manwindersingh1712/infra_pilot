# Plan 4 Task 4 — Security review (`build.Detect`)

**Verdict: CHANGES REQUIRED.** One high finding (SEC-1): the CTO-7 symlink guard is bypassable, and the bypass was reproduced with the real Railpack 0.46.2 CLI. A repo can read another tenant's files, and so can `/proc/*/environ` on the Linux worker. The rest is sound: `os.Root` use, the argv, the `RAILPACK_VERBOSE` refusal, the caps, exit-code mapping and scrubbing. The four lows are carry-forwards, and none of them blocks this task once SEC-1 is fixed.

Range: `97bdda3..c6e58a5` (squashed into 89d0642, 746db18) (d6aa401 (squashed into 746db18) fixtures and golden files, c6e58a5 (squashed into 746db18) `build.Detect`).
Reviewed against: plan Task 4 (incl. Task 3 carry-forwards SEC-1/SEC-2/SEC-5/STAFF-7, step 7, Global Constraints, Review Focus 2/4), decisions 2026-12-29 (CTO-1, CTO-2, CTO-7).

## Tools

```
go test -race -count=1 ./internal/worker/build/                                   ok  (1.9s)
RAILPACK_BIN=~/bin/railpack go test -tags integration -race -count=1 \
  ./internal/worker/build/ -run TestDetectReal -v                                 PASS (13 fixtures, incl. mise-plugin, bad-version)
gosec -quiet -exclude=G204 ./internal/worker/build/... ./cmd/worker/...           no issues
gitleaks detect --log-opts=97bdda3..c6e58a5                                       2 commits, no leaks
govulncheck ./internal/worker/build/...                                           No vulnerabilities found
go.mod / go.sum                                                                    unchanged (no new dependencies)
```

## Findings

### [SEC-1] severity: high — the lexical symlink check is bypassed through an in-repo symlink component
where: `control-plane-go/internal/worker/build/builder.go` `escapesRepo` (~line 160) and its call in `checkRepoTree` (~line 125)

problem: `escapesRepo` cleans `dir(link)/target` lexically, treating every component as a plain directory. The kernel, and Railpack's plain `os.ReadFile`, resolve a symlink component first and apply `..` to the result. A repo with `s -> .` passes the check: lexically it is `"."`, inside. So does a link such as `.nvmrc -> s/s/../../victim/.nvmrc`, which lexically is `s/victim/.nvmrc`, also inside. On disk, `s/s` is the repo root and `../..` climbs two levels above it. Each link passes on its own, so the "chain caught at the link that escapes" argument fails, because no single link escapes lexically. With enough `s/` components the `..` run reaches `/` (it clamps there), so any absolute path is readable: another tenant's clone under `BUILD_WORKDIR`, `/proc/self/environ`, or `/proc/1/environ` (the container env of PID 1, which includes `ENV_ENCRYPTION_KEY` and `DATABASE_URL`, even after Task 6's base env).

evidence (scratch dir, real CLI; no repo files changed):
```
builds/victim/.nvmrc            = "22.99.0-SECRET-FROM-OTHER-TENANT"
builds/evil/repo/s              -> .
builds/evil/repo/.nvmrc         -> s/s/../../victim/.nvmrc

escapesRepo(".nvmrc", "s/s/../../victim/.nvmrc") = false     # guard passes
root.Stat(".nvmrc")  -> "statat .nvmrc: path escapes from parent"   # os.Root sees it

railpack prepare builds/evil/repo ...   -> exit 1, info.json logs:
  {Level: error, Msg: "failed to resolve version 22.99.0-SECRET-FROM-OTHER-TENANT of node"}
```
`hintFor` turns that line into the hint `Requested node 22.99.0-SECRET-FROM-OTHER-TENANT is not available; set a supported version.` That hint becomes `ErrDetectFailed.Hints`, which feeds the detect card, the `DetectRun` row and the build log. Unknown warn/error messages would pass the content through as well, up to 300 runes. The scrubber does not help, because the content is neither a secret it knows nor a worker path. The existing tests (`TestDetectSymlinkGuard`, `TestEscapesRepo`) only cover links that escape lexically on their own, so they pass.

Reachability today: `Detect` is not wired yet (Task 5 wires `BuildImage`, Task 11 wires `DetectWorkflow`). Once wired, this is a cross-tenant and worker-secret read on the production worker, which I would rate critical. It must be fixed before Task 5 merges, and the fix is small.

fix: keep the lexical check, which is cheap and gives a clear refusal for the plain cases, and also resolve every symlink through the walk's `os.Root`. `os.Root` follows links with real semantics and refuses any resolution that leaves the root:
```go
if d.Type()&fs.ModeSymlink != 0 {
    target, err := root.Readlink(p)
    if err != nil { return err }
    if escapesRepo(p, target) { return ErrSymlinkEscape }
    // A component of the target may itself be a symlink (s -> .), so a lexical
    // check is not enough: resolve it the way the kernel does, inside the root.
    if _, err := root.Stat(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
        return ErrSymlinkEscape   // "path escapes from parent", ELOOP, ...
    }
    return nil
}
```
A dangling in-repo link still passes, because the kernel cannot read through it either. A loop (`ELOOP`) is refused, which is acceptable and also blocks Railpack. Add tests to `TestDetectSymlinkGuard`, for both builders:
- `s -> .` with `.nvmrc -> s/s/../../x`;
- a deeper variant `s/s/s/s/s/s/s/s/../../../../../../../../etc/hostname` (lexically `etc/hostname`);
- `d -> sub/deep` with `x -> d/../../../y`.

Also add `s -> .` alone and `alias -> sub` to `TestDetectInRepoSymlinksAreFine`.

The CTO-7 ruling and plan step 1 say "checked lexically per link (a chain is caught at the link that escapes)". That premise is false for symlink-in-the-middle paths, so the ruling text needs this amendment. The amendment is stricter and stays inside the ruling's intent.

### [SEC-2] severity: low — Railpack's own host reads are only partly covered by the symlink guard (carry-forward to Task 6, plus a backlog item)
where: `railpack.go` `railpack()` argv and environment; Task 6 `prepareDenied`

problem: the guard closes symlinks. Railpack also joins repo- and user-supplied relative paths to the source on the host, and `filepath.Join` cleans `..`, so the host read escapes without any symlink. `RAILPACK_CONFIG_FILE` is already on the CTO-2 deny-list. The 0.46.2 binary also reads path-valued config names that the Task 6 allow-list would pass through: `RAILPACK_STATIC_FILE_ROOT`, `RAILPACK_SPA_OUTPUT_DIR` and `RAILPACK_PHP_ROOT_DIR` (from `strings` on the binary).

Probes run here, all negative:
- `--env` values are not comma-split. `--env "RAILPACK_START_CMD=node index.js,RAILPACK_CONFIG_FILE=../../etc/hosts,FOO=bar"` became one start command, so a repo `railway.json` `buildCommand`/`startCommand` cannot inject extra `--env` names.
- An npm `workspaces: ["../../victim/*"]` did not surface the victim's `package.json`/`engines`.

Not reachable in Task 4, because no user variables reach `prepare`.

fix: Task 6 checks path-valued `RAILPACK_*` names before passing them to `prepare`, either by denying them like `RAILPACK_CONFIG_FILE` or by validating them like `rootDirectory` (relative, no `..`, no NUL), with a table row each. Backlog, defence in depth before multi-tenant production: run `prepare` under a uid that cannot read other build dirs or the worker's `/proc`, or in a throwaway container with only the clone mounted read-only. Then any Railpack read path we have not found cannot reach another tenant.

### [SEC-3] severity: low — the scrubber matches only the literal bytes of a secret (carry-forward to Tasks 6/7)
where: `railpack.go` `newScrubber` (~line 302)

problem: the scrubber replaces exact values. A tool that prints a value Go-quoted (`%q`: `\"`, `\\`, `\n`, `é`) or JSON-escaped in stderr defeats it. A multi-line value printed across lines does too. That is harmless in Task 4: no values reach `prepare`, and the `info.json` log messages are JSON-decoded before scrubbing. From Task 6 on, `prepare` gets the values as process env, and Task 7 streams build output.

fix: when a secret is added, also add `strconv.Quote(v)` with its quotes stripped, its JSON-escaped form (`json.Marshal` with the quotes stripped) and, for multi-line values, each line of ≥ 8 bytes. Add a test row with a value containing `"` and a newline.

### [SEC-4] severity: low — `hintsFor` dedupes with a quadratic scan over every log entry
where: `hints.go` `hintsFor` (~line 92)

problem: `out` grows without bound (`slices.Contains` on every add) over all `info.Logs`, while the 20-hint cap is applied later in `scrubber.hints`. A 4 MiB info file with ~100k distinct warn messages means ~10^10 comparisons inside the activity. Railpack's log volume is small and not directly repo-driven, so this is hardening only.

fix: stop adding once `len(out) == maxHints` (keep room for the `noStart`/fallback hint), or dedupe with a `map[string]struct{}`.

## Mandatory focus items checked (no finding)

- **`os.Root` use.** The repo, `rootDirectory` (`repo.OpenRoot`), the Dockerfile and `railpack.json` (`Lstat` through the context root) and the info/plan reads (`os.OpenRoot(workDir)`, `Lstat` regular, `LimitReader(4 MiB + 1)`) are all rooted. `Validate` runs before `OpenRoot` (STAFF-1/3), so `a/../b` and 300-byte names give `ErrInvalidRoot`. A `rootDirectory` reached through an in-repo symlink (`link -> sub`) is accepted by `os.Root` and stays inside; Railpack gets `<repo>/link`, which the kernel resolves inside the repo. One that escapes (`link -> s/s/../..`) is refused by `repo.OpenRoot` (ErrInvalidRoot). The tree walk also covers everything under it once SEC-1 is fixed. The work dir is checked to be outside the repo, and stale plan/info files are removed first. Railpack writes them into our own dir, so a repo cannot redirect those writes.
- **TOCTOU between the walk and `prepare`.** Nothing writes to the clone between `checkRepoTree` and `prepare` in `Detect`: no git, no generated Dockerfile, and mise runs in safe mode with its data under `/tmp/railpack`. The clone is not mounted into any tenant container, so no other actor can swap a file. The residual is Railpack's own reads (SEC-2), not a race.
- **prepare argv.** `prepare <ctx> --hide-pretty-plan --plan-out <work>/railpack-plan.json --info-out <work>/railpack-info.json [--env RAILPACK_BUILD_CMD=…] [--env RAILPACK_START_CMD=…]`. No `--verbose` or log-level flag (pinned by `TestDetectPrepareArgs`), and no user values (sentinel). A flag can't be injected: the context dir is absolute and every `--env` value starts with `RAILPACK_`. A start command such as `-x --verbose` stays one value (test row). There is no comma splitting (SEC-2 probe). Commands in the argv are allowed by the plan (not secret).
- **`RAILPACK_VERBOSE`.** `os.LookupEnv` refuses even an empty value, before `prepare` runs (`TestDetectRefusesRailpackVerbose`). That is stricter than Railpack's own truthiness check, which is right. mise's `MISE_DEBUG`/`MISE_LOG_LEVEL` cannot reach mise, because Railpack starts mise with a fresh env (CTO ruling fact).
- **4 MiB caps.** Over the cap gives a non-retryable `ErrDetectFailed` with a fixed message and no content. Accepted: the result is deterministic for the same source, so a retry gains nothing.
- **Exit codes.** 1 means read the info file: hints, else the scrubbed stderr tail, cut after scrubbing. 75 is retryable with a fixed message. Unknown codes, e.g. a Railpack panic exiting 2, are retryable with only the code in the error and the scrubbed cause in the worker log. Accepted: bounded by the BuildImage retry policy (3 attempts), and no raw stderr is wrapped into the returned error.
- **Scrubbing.** The scrub list holds the token (unexported `githubToken`, set only by tests until Task 6), values of ≥ 8 bytes, repo URL userinfo/password (raw, path- and query-escaped), query values, `userinfoRe`, the repo/work/`BUILD_WORKDIR`/`/tmp/railpack` paths with their `EvalSymlinks` forms (macOS `/private`), sorted longest first. Scrubbing happens before every truncation (hints, stderr tail, commands, versions). ESC, C0/C1 and Unicode format characters (bidi overrides, zero-width) become spaces, and everything is one-lined. The 8-byte minimum is pinned with `"prod"` surviving. `TestDetectScrubsPrepareOutput` covers the token, a user value, the repo password, the paths, ESC and `/tmp/railpack` across success, exit-1-info and exit-1-stderr, in the result JSON, the error, the hints and the logs. The hand-rolled `urlSecrets` instead of `gitsrc.Scrub` is accepted. `prepare` never sees the repo URL, and `userinfoRe` masks any `scheme://user@`; a short user name is not masked alone, by design.
- **Hints from unknown Railpack messages.** They pass through only at warn/error level, scrubbed, one line, ≤ 300 runes, ≤ 20 in all. No terminal escape or newline survives, so the build log cannot be injected into and no fake log line can be forged. The UI renders text (React escaping). The content of a tenant's own repo files echoed in a hint is the tenant's own data, except via SEC-1.
- **mise-plugin.** The integration test passes. The golden info shows `mise.toml`'s `asdf:`/`vfox:` tools were not resolved (only the `node` default), and line 137 asserts no plugin-backed tool resolved. The "no plugin dir appeared" check alone proves little, because the probe plugins do not exist upstream and a fetch attempt would fail without leaving a directory. The resolved-packages assertion is the meaningful one. Acceptable, no finding.

## Engineer deviations

| Deviation | Ruling |
|---|---|
| `Builder.WorkRoot`, `DetectInput.RepoURL` (scrub inputs only) | Accept. Neither is logged or returned. |
| `githubToken` unexported, unset until Task 6 | Accept. It keeps the token from being wired before `RunEnv` exists (Task 3 SEC-1/SEC-2). Task 6 must set it from config and keep it out of `LogValue`. |
| `checkRepoTree` also runs inside `Detect` | Accept, and it is required: `DetectWorkflow` (Task 11) calls `Detect` without `BuildAndPush`. |
| Symlink guard applies to Dockerfile builds (two old tests changed) | Accept. The buildx client reads `-f`/`.dockerignore` on the host, and a uniform rule is simpler. A repo with a committed absolute symlink now fails non-retryable, with a clear message. |
| > 4 MiB info/plan becomes non-retryable `detect_failed` | Accept (deterministic). |
| Unknown exit codes retryable | Accept (bounded retries, no output leak). |

## Carry-forwards

- Before Task 5: SEC-1 (fix and tests). Amend the CTO-7 text in the plan (step 1) and in decisions to say "lexical, plus resolution through `os.Root`".
- Task 6: SEC-2 (path-valued `RAILPACK_*` names), SEC-3 (escaped forms in the scrub list), wiring `githubToken`.
- Backlog, before multi-tenant production: SEC-2 sandboxing of `prepare` (separate uid or container).

RESULT: FINDINGS (critical 0, high 1, medium 0, low 3)
