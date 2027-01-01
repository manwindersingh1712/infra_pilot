# Plan 4 Task 4 — Security review, round 2 (fix round)

**Verdict: APPROVED.** SEC-1 is closed. I attacked the new `root.Stat` check with 20 layouts and the real Railpack 0.46.2. Every layout that resolves outside the repo is refused, and nothing reached the detect output. SEC-3 and SEC-4 are fixed, and so is the `RAILPACK_VERBOSE` startup refusal. SEC-2 is carried forward correctly. The fixes add nothing exploitable. Two new lows are carry-forwards to Tasks 5–7, and two info notes need no action now.

Range: `c6e58a5..a2abb68` (squashed into 746db18) (b2da882 (squashed into 746db18), f0c8ac1 (squashed into 746db18), 315ce26 (squashed into 746db18), 817fda8 (squashed into 746db18), 8df4cb8 (squashed into 746db18), 6a8cb2b (squashed into 746db18), 3ce751f (squashed into 746db18), a2abb68 (squashed into 746db18)), plus the uncommitted plan carry-forwards and the CTO-7 amendment in `decisions.md`.

## Tools

```
go test -race -count=1 ./internal/worker/build/ ./cmd/worker/               ok / ok
RAILPACK_BIN=~/bin/railpack go test -tags integration -race -count=1 \
  ./internal/worker/build/ -run TestDetectReal -v                            PASS (13 fixtures + TestDetectRealRefusesSymlinkEscape x2)
gosec -quiet -exclude=G204 ./internal/worker/build/... ./cmd/worker/...      no issues
gitleaks detect --log-opts=c6e58a5..HEAD                                     8 commits, no leaks
govulncheck ./internal/worker/build/... ./cmd/worker/...                     No vulnerabilities found
go.mod / go.sum                                                              unchanged
```

The adversarial probes ran as an extra test file added only through `go test -overlay` from the scratchpad. No repo file was changed, and the dev stack was not touched.

## SEC-1: verification

**How `os.Root` resolves (Go 1.27, `os/root_openat.go` `doInRoot`).** It opens components in order. A symlink is expanded into the remaining parts. A `..` removes already-resolved parts, and `count > i` returns `errPathEscapes`. Every component before a `..` has therefore been opened as a real directory, with links expanded, before the `..` is applied. That is the kernel's semantics, minus mount points, which a clone cannot create. Limits: 8 symlinks (`rootMaxSymlinks`, ELOOP), 255 steps × 8 `..` restarts (ENAMETOOLONG). Both are refused by the guard, so the check fails closed.

**Probes** (`builds/evil/repo` next to `builds/victim/.nvmrc = 22.99.0-SECRET-OTHER-TENANT`; guard = `checkRepoTree`, kernel = `os.ReadFile`/`EvalSymlinks` on every entry, detect = real `Builder.Detect` with Railpack 0.46.2):

| Layout | Guard | Kernel reaches outside | Detect leak |
|---|---|---|---|
| `s -> .`, `.nvmrc -> s/s/../../victim/.nvmrc` (round-1 PoC) | refused | yes | no (refused) |
| chain `a -> b -> c -> s/s/../..`, `.nvmrc -> a/victim/.nvmrc` | refused | yes | no |
| loop `l1 <-> l2` | refused | – | no |
| in-repo chain of 7 / 8 hops to README.md | allowed | no | no |
| in-repo chain of 9 / 12 hops to README.md | **refused** (os.Root limit 8; kernel allows 40) | no | – (false positive, info) |
| `s -> .`, `.nvmrc -> s/s/later/../../../victim/.nvmrc`, `later/` absent | **allowed** (ENOENT at `later`) | yes once `later/` exists | no (see SEC-R2-1) |
| same, two missing levels `x/y` | allowed | yes once `x/y/` exists | no |
| dir link `apps -> s/s/..` as `rootDirectory` | refused (`invalid_root_directory` first) | yes | no |
| dir link `alias -> sub` as `rootDirectory` | allowed | no | no |
| `d -> sub/deep`, `x -> d/../../README.md` (really inside) | refused (lexical false positive) | no | – |
| `x -> s/s/../repo/README.md` (out and back in) | refused (os.Root false positive) | no | – |
| trailing slash `v -> s/s/../../victim/` | refused | yes | no |
| case-insensitive `S -> .`, `.nvmrc -> s/S/../../victim/.nvmrc` (APFS) | refused | yes | no |
| 8 `s/` + 9 `..` (escape exactly at the link limit) | refused | – | no |
| 120 × `sub/../` then `README.md` (restarts) | allowed | no | no |
| links inside `.git/` (`.git/s -> .`) | refused (walk covers `.git`) | yes | no |
| `a/b/up -> ../../..`, `ab -> a/b`, `.nvmrc -> ab/up/victim/.nvmrc` | refused | yes | no |
| hardlink `.nvmrc` = `victim/.nvmrc` | allowed (a regular file) | yes | no (see info I-2) |

Conclusions:
- Each link is resolved completely, every component included, from its real directory (WalkDir never descends through a directory link, and the kernel resolves a relative target from the real parent directory). Combining links therefore cannot hide an escape: the last link's full resolution escapes and is refused. The two links that only point near the root are refused too, because they escape themselves. The "one link at a time" premise now holds.
- **Case-insensitive FS / Linux.** Both checks consult the real filesystem, not strings. On APFS, `s` resolves to `S`, and os.Root and the kernel agree. Linux is case-sensitive, and `doInRoot` is the same code on both (`root_openat.go`, unix). Unicode normalisation (APFS NFD) is covered the same way.
- **Dangling links** stay allowed, as the amendment says. They are safe only while no directory is created inside the clone between the walk and the last host read of it (SEC-R2-1).
- `railpack prepare` writes nothing into the source tree. I took a snapshot of name, mode, size and mtime for all 13 fixtures before and after a real Detect: unchanged. `writeDockerfile` (legacy) creates only a regular file (`O_EXCL` through `os.Root`), so it cannot complete a dangling path, which needs a directory. The invariant holds today.
- The new unit and integration rows (`self link climbs out`, `shallow link climbs out`, `through a dir link`, `dangling but outside`, `loop`) plus `TestDetectInRepoSymlinksAreFine` (`self`, `self/self/README.md`, `sub/../README.md`) pin the fix.

**The CTO-7 amendment** (`decisions.md` 2026-12-30, plan Task 4 step 1 and the "as built" note) is accurate. The Task 5, 6, 7, 11, 12 and 13 carry-forwards match the round-1 report and the Staff and Verifier findings.

## Other fixes checked

- **SEC-3** (`scrub.go` `secretForms`): adds the Go-`%q` form, the JSON form (HTML-escaped and plain) and each line of a multi-line value, all ≥ 8 bytes and sorted longest first. Probed: `"`, `\`, `\n`, `\t`, `<&>`, single-quoted, Python-style `\"`/`\n` are all redacted. Gaps: see SEC-R2-2.
- **`RAILPACK_VERBOSE`.** `checkRailpackVerbose(os.LookupEnv)` runs in `run()` after `godotenv.Load()`, so a `.env` value is caught too, and before `CheckRailpack` and any worker or activity starts. An empty value counts. The message names the variable, not its value. The per-Detect check now returns the neutral `ErrWorkerMisconfigured`, and the plan maps it in Task 5 to a non-retryable `worker_misconfigured`.
- **SEC-4.** `hintsFor` dedupes through a map and stops at `maxHints`. `hintNoStart` replaces the last slot. `scrubber.hints` applies the cap again after scrubbing. This is one pass over the logs.
- **STAFF-14 / STAFF-8 / STAFF-13 side effects.** `fileState` uses `Lstat` through the context root, and a symlinked Dockerfile is never followed. The `notRegularHint` text holds the validated `dockerfilePath` only, scrubbed. Re-scrubbing the already-scrubbed hint in `railpack()` is idempotent. IDs added with `b.Log.With` go on a Builder copy, are not user-controlled, and are not secrets.
- **The `mergeSettings` package var.** Acceptable. It is unexported, so only `build` package code can reassign it. Production never writes it, so there is no race. The single test restores it with `t.Cleanup`, and the package has no `t.Parallel`. This is not a security seam: anything able to reassign it already runs inside the worker. If tests in this package ever go parallel, the race detector will flag the test, not production.

## Findings

### [SEC-R2-1] severity: low — the dangling-link allowance depends on nothing creating directories in the clone after the walk (carry-forward to Task 5)
where: `control-plane-go/internal/worker/build/builder.go` `checkRepoTree` (`!errors.Is(err, fs.ErrNotExist)`); later Task 5 `BuildImage` and `BuildAndPush`

problem: `s -> .` plus `.nvmrc -> s/s/later/../../../victim/.nvmrc` passes the guard while `later/` is absent: os.Root stops with ENOENT at `later`, and lexically the path is inside. If anything then creates the directory `later/` in the clone before Railpack, the buildx client or another host-side reader opens `.nvmrc`, the link reads `builds/victim/.nvmrc`. Reproduced by creating `later/` after the guard: the kernel read the secret. Today nothing creates directories in the clone after the walk (verified above), so this is not exploitable. It is an invariant that Task 5 could break unnoticed, for example by writing a plan or helper file into a subdirectory of the clone, or by running anything with the clone as its working directory that creates directories.

fix (either one):
- Task 5 keeps the invariant explicit. Nothing creates a directory inside the clone after `checkRepoTree`/`Detect`. Plan and info files go to the work dir outside the repo, as now. Any file the build writes into the clone uses `os.Root` with `O_EXCL`, like `writeDockerfile`. State it in the plan's Task 5 carry-forwards and in the `checkRepoTree` comment.
- Or harden the guard. On ENOENT, refuse when the target contains a `..` component. A dangling link that climbs is not a legitimate repo layout, and the cost is one `strings.Contains` check. Add the `dangling-later` row (`s/s/later/../../../victim/.nvmrc`) to `TestDetectSymlinkGuard`.

I recommend the second: it removes the invariant instead of documenting it.

### [SEC-R2-2] severity: low — scrubber gaps: ASCII-escaped forms, and whitespace-only lines of multi-line values (carry-forward to Tasks 6/7)
where: `control-plane-go/internal/worker/build/scrub.go` `secretForms`

problem:
1. Non-ASCII secrets printed ASCII-escaped are not masked. `héllo-sécret-1` survives as `héllo-sécret-1` in Go `%+q`/`strconv.QuoteToASCII` output, and in Python's `json.dumps` default (`ensure_ascii=True`), which a Python build tool printing its env or config would emit. Non-BMP characters appear as `\U0001f600` (Go) or a surrogate pair `😀` (JSON). The same applies to a single line of a multi-line value printed quoted, because per-line forms are literal only.
2. A multi-line value with a whitespace-only line of ≥ 8 bytes, such as an indented YAML or PEM block, adds `"        "` as a secret. Every run of 8 spaces in the output then becomes `[redacted]`: `indent:        x` became `indent:[redacted]x`. This is mangling, not a leak. It does make build logs unreadable for that tenant and invites someone to "fix" it by weakening the scrubber.

Not reachable in Task 4, because no values reach `prepare`. It becomes reachable in Task 6 (values in prepare's env) and Task 7 (build output streamed).

fix: in `secretForms`, add `strconv.QuoteToASCII(v)` without its quotes and a JSON-ASCII form (`\uXXXX` for every rune > 0x7E, with surrogate pairs above the BMP), and apply the same forms to each line. Skip lines that are empty after `strings.TrimSpace`. Add test rows for `héllo-sécret-1` in `%+q`/ASCII JSON, and for a value with a whitespace-only line, checking that `indent:        x` survives.

### Info (no action now)

- **I-1. False positives and messages.** A legitimate in-repo chain of 9 or more links, or a link that leaves the root and comes back in (`s/s/../repo/x`), is refused, as is a loop. All of them get the message "symlink points outside the repository". These fail closed, are very rare in real repos, and are acceptable. Task 13's dry run already lists `invalid_build_source` failures separately (STAFF-3). Also, the unit row `deep self link to /etc` (20 `s/`) is refused through ELOOP, not through the escape check. The `self link climbs out` row and the integration rows do pin the escape path, so coverage is fine. A ≤ 8-hop deep row would make the intent explicit.
- **I-2. Hardlinks.** A hardlink to an outside file is a regular file to `lstat` and `os.Root`, so the guard cannot see it, and the kernel reads the outside content. It is not reachable: a git tree cannot represent a hardlink, the clone is https-only (`gitSafe` refuses `file://`, so no `--local` object hardlinking), and only `.git/objects` would ever be hardlinked, never the worktree. Keep it in mind if a non-git source (a tarball upload) is ever added. Extracting such a source must refuse hardlinks, and the round-1 SEC-2 backlog item (sandboxing `prepare`) would cover it too.

## Round-1 findings

| ID | Status |
|---|---|
| SEC-1 high (symlink guard bypass) | **Closed** (b2da882 (squashed into 746db18); verified above with the real CLI) |
| SEC-2 low (Railpack path-valued `RAILPACK_*`, sandbox) | Carried to Task 6 and the backlog (plan text present) |
| SEC-3 low (escaped forms) | **Fixed** (817fda8 (squashed into 746db18)). Remaining gaps are SEC-R2-2 |
| SEC-4 low (quadratic dedupe) | **Fixed** (8df4cb8 (squashed into 746db18)) |

RESULT: FINDINGS (critical 0, high 0, medium 0, low 2) — APPROVED, the lows are carry-forwards
