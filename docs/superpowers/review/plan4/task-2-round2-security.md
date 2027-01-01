# Plan 4 Task 2: Security re-review, fix round 1

Range: `d228b5b..3dc70dd` (squashed into be1b7c6) (SEC-1 `08a3b5c` (squashed into `be1b7c6`), SEC-2 `20ec9fc` (squashed into `be1b7c6`), SEC-3/STAFF-1 `d927dcc` (squashed into `be1b7c6`), STAFF-2 `a70e614` (squashed into `be1b7c6`), `9f235ae` (squashed into `be1b7c6`), `60fbba6` (squashed into `be1b7c6`), tests `02b53f2` (squashed into `be1b7c6`), plan `3dc70dd` (squashed into `be1b7c6`))
Reviewer: Security (role brief `docs/superpowers/agents/security.md`)
Round-1 report: `docs/superpowers/review/plan4/task-2-security.md`
Date: 2026-12-29

## Tools

| Tool | Command | Result |
|---|---|---|
| govulncheck | `perl -e 'alarm 180; exec @ARGV or exit 127' "$(go env GOPATH)/bin/govulncheck" ./...` (control-plane-go) | `No vulnerabilities found.` exit 0 |
| gosec (installed binary) | `"$(go env GOPATH)/bin/gosec" -quiet ./...` | Not usable: every file gives `could not import ... export data version 5 is greater than maximum supported version 4`. The binary is older than the go1.27 toolchain, so it ran without type information. The round-1 "clean" gosec result probably had the same problem. |
| gosec (current) | `go run github.com/securego/gosec/v2/cmd/gosec@latest -quiet -no-fail ./...` | No type errors. 4 issues, all in `internal/runtime` (not touched in this range): G204 `logstream.go:61` and `exec.go:64` (the argv runner, no shell, known false positive), G104 `docker.go:296,300` (`os.Remove` cleanup on an error path). Nothing in `internal/svcconfig`. |
| gitleaks | `gitleaks git --redact --log-opts=d228b5b..3dc70dd` (squashed into be1b7c6) (repo root) | `8 commits scanned ... no leaks found` |
| npm audit | not run | `cp-ui/package.json` not changed |

Probes: a throwaway `internal/svcconfig/zz_secprobe2_test.go` calling `decode` and then `fromMap`. Each case was timed, `TotalAlloc` was measured as a delta, and live heap was sampled every 5 ms. The file was deleted afterwards. `git status --short control-plane-go` is clean, and `go test ./internal/svcconfig` passes. Machine: Apple M-series, go1.27.5, no `-race`.

## SEC-1 re-attack (structure guard)

The guard is sound for what it targets. TOML can only nest through dotted keys (`.`), table headers and arrays (`[`) and inline tables (`{`), so 512 of each limits the depth to about 512, and every depth-only bomb now costs little. Results for 64 KiB inputs (or the largest input under the limits):

| Input | Time | TotalAlloc | Peak heap | Result |
|---|---|---|---|---|
| `a.a.…b=1`, 512 dots (deepest accepted) | 8 ms | 23 MB | 4 MB | loads |
| 512 dots, 120-byte bare segments (62 KB) | 34 ms | 135 MB | 28 MB | loads |
| 512 dots, 110-byte quoted segments | 33 ms | 120 MB | 28 MB | loads |
| `x=[[[…` 256 deep, 32k elements | 6 ms | 6.6 MB | 2.6 MB | loads |
| inline tables 256 deep, wide inner table | 64 ms | 226 MB | 133 MB | invalid TOML |
| 128 `[[a]]` array tables plus keys | <1 ms | 0.5 MB | — | invalid (redefinition) |
| `[[a.a.a.b]]` ×128 | <1 ms | 0.2 MB | — | loads |
| ~12k top-level keys `xx=1` | 14 ms | 17 MB | 7 MB | loads, `Ignored` capped at 20 |
| ~12k keys under `[deploy]` | 11 ms | 15 MB | 9.5 MB | loads, capped |
| 64 KiB bare key, `\u`/`\U` escapes, `"""\` line continuations, `'''` literal, comments, whitespace, blank lines | ≤ 1.5 ms | ≤ 0.8 MB | — | loads |
| 32k-element int array / 16k-element string array | 3 to 6 ms | 4 to 7 MB | 5 MB | loads |
| 64 KiB float or int digits, `1e1000`, `0x7fff…` ×N | ≤ 4 ms | ≤ 5 MB | — | invalid / loads |
| datetimes / floats ×N | — | — | — | refused by the dot count (each one contains a `.`) |
| duplicate key at the end of 64 KiB | 4 ms | 6 MB | — | invalid TOML |

Counting `.` inside quoted keys and strings is correct: quoted dotted keys still nest, so they have to count.

The remaining cost is **depth × number of keys**. That is SEC-4 below.

## SEC-2, SEC-3 and the other checks

- **SEC-2 (fixed).** `boundKeys` now replaces every `!unicode.IsPrint` rune, which covers Cc, Cf (bidi overrides, ZWSP, BOM), Zl/Zp and non-ASCII spaces. It does this before truncating to 100 bytes, and `ToValidUTF8` cleans up a rune cut by the truncation. U+FFFD from invalid JSON UTF-8 is printable and stays, which is fine.
- **SEC-3 (fixed).** Probed `Normalize` then `Validate` on `rootDirectory` (and `<p>/Dockerfile` as `dockerfilePath`):
  - Refused: `"a\xffb"` (must be valid UTF-8), `"a\u0085b"`, `"‮a"`, `"a​b"`, `" x"` (control or invisible), `-f`, `--help`, `x/-f`, `./-f` (cleaned to `-f`, then refused), `a\-f` (backslash counts as a separator), `a/./../b` (left uncleaned, so `..` is refused).
  - Accepted and cleaned: `a/./b` → `a/b`, `a//b` → `a/b`, `x/.` → `x`, `./` → nil (repo root).
  - Accepted unchanged: `café/x`.
  - `cleanPath` skips `path.Clean` whenever a `..` element is present, so `a/../b` cannot become `b` and slip past the check. Correct.
- **Normalize never writes through the caller's pointers.** The caller's `""` and `"   "` were unchanged after `Normalize` set the fields to nil. `cleanPath` returns `&c`, a new string, and `normalizeAndValidate` normalizes a local `store.ServiceSettings`, then copies its pointers back into `cfg`.
- **Repo-file errors never echo values.** I put `SECRETVALUE123` into each of these: an out-of-range `healthcheckTimeout` (next to a `startCommand` containing it), a `healthcheckPath` with a space, `dockerfilePath` `../…` and `-…`, a multi-line `startCommand`, and an unknown `restartPolicyType`. Every error is `railway.toml: <file key> <fixed reason>`, and none contains the value. Every `FieldError.Reason` in `settings.go` is either a constant or formats only the numeric limits. `normalizeAndValidate` returns a non-FieldError as is, but `Validate` returns only `*FieldError`.
- **`enumValue` (OBS-1).** It maps only to fixed outputs, so a `-` → `_` swap cannot widen what is accepted.
- **Open question: counting dots inside strings.** I accept this false positive. A real `railway.toml` has under about 20 dots (the `$schema` URL has 3; `node dist/main.js` and `Dockerfile.prod` add one or two each). Reaching 512 would take an abnormal file, and the error names no content. Suggestion only, not a finding: Task 4 / Task 11 could make the user-facing text say why, for example "railway.toml: config file too complex (more than 512 '.', or more than 512 '[' and '{' combined)", so a user who hits it with a long command can tell.

## Findings

[SEC-4] severity: medium
where: control-plane-go/internal/svcconfig/repoconfig.go:150-156 (`decode`, TOML guard)
problem: The guard limits depth but not the number of keys, and BurntSushi/toml copies and joins the whole table path for every key: the parser context, the `keyInfo`/`implicits` maps, and `MetaData.decoded` / `context.add(k).String()` in `unify`. Work and memory are therefore O(header depth × number of keys). A 64 KiB `railway.toml` made of one 511-dot table header followed by about 12,000 short keys (`aa=1`) passes the guard and costs 150 to 230 ms, 0.45 to 0.74 GB of `TotalAlloc` and 270 to 380 MB of live heap per decode. This is about 50 times better than round 1 (17 GB), but it is still a lot of memory from one tenant's file. The worker sets no `MaxConcurrentActivityExecutionSize` (Temporal's default is 1000) and has no `mem_limit`, so a handful of concurrent detects and builds of such repos, from one or several services, can push the shared worker into the GB range.
evidence:
```
[a.a.…(511 dots)…b]  + ~12.9k keys "xx=1"     136-264 ms  total=478-957 MB  peak=299-453 MB
[(63-byte segs)×511 dots…] + keys            226 ms      total=741 MB      peak=381 MB
[(quoted 43-byte segs)×511] + keys           407 ms*     total=1.3 GB*     peak=441 MB   (*decode ran twice in that run)
[a.a.…(255 dots)…b] + keys                   77-134 ms   total=245-489 MB  peak=165-196 MB
[a.a.…(64 dots)…b]  + keys                   20 ms       total=65 MB       peak=40 MB
Linear in depth at a fixed key count; linear in key count at a fixed depth.

With the number of '=' capped (simulated):
  511-dot header (120-byte segs) + 512 keys    43 ms  total=177 MB  peak=73 MB
  511-dot header (120-byte segs) + 256 keys    28 ms  total=119 MB  peak=40 MB
  511-dot header (1-byte segs)   + 512 keys     7-17 ms  total=25 MB  peak=16 MB
```
fix: Also limit the number of keys. Every TOML key other than a table header needs an `=`, and table headers are already counted through `[`. Add `bytes.Count(data, []byte("=")) > maxTOMLStructure` to the same check, with the same "config file too complex" error. A real config has about 15 keys, plus a few `=` inside commands such as `NODE_ENV=production`. Simulated with a 512 cap, the worst case found drops to about 45 ms, 177 MB total and 73 MB peak. A cap of 256 gives 28 ms, 119 MB and 40 MB. Add a regression case to `TestLoadRepoConfigTooComplex`: a 511-dot header followed by 64 KiB of `xx=1` lines is refused in under a second and allocates under 50 MB. Also update the `maxTOMLStructure` comment to say the bound covers depth × keys.

## Notes (not findings)

- `gosec` in `$(go env GOPATH)/bin` is too old for go1.27, so it type-checks nothing. Reinstall it (`go install github.com/securego/gosec/v2/cmd/gosec@latest`) or update the role brief's command. Otherwise every "gosec clean" result is AST-only.
- The `elapsed > time.Second` bound in `complexity_test.go` may be tight under `-race` on a loaded CI runner. The 50 MiB alloc bound is the meaningful assertion.
- The worker sets no activity concurrency limit. Once Task 4 wires `LoadRepoConfig` and the build activities into the worker, consider setting `MaxConcurrentActivityExecutionSize` and a `mem_limit` on the worker service, as defence in depth against every per-activity memory cost, not only this one.

## Verdict

RESULT: FINDINGS (medium 1)

REQUEST CHANGES. SEC-1, SEC-2 and SEC-3 are fixed and hold up under re-attack. SEC-4 is what remains of SEC-1, depth × keys: about 0.3 to 0.4 GB of live heap per 64 KiB file. The fix is one more byte count (`=`, ≤ 512) plus a regression case, and it should land before Task 4 wires `LoadRepoConfig` into the worker.
