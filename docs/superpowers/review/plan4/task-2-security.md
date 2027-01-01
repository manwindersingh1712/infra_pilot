# Plan 4 Task 2: Security review

Commit: `d228b5b` (squashed into `be1b7c6`) (feat(go): service settings validation and railway.json/railway.toml/infrapilot.json config)
Reviewer: Security (role brief `docs/superpowers/agents/security.md`)
Date: 2026-12-29

## Tools

| Tool | Command | Result |
|---|---|---|
| govulncheck | `perl -e 'alarm 180; exec @ARGV or exit 127' "$(go env GOPATH)/bin/govulncheck" ./...` (control-plane-go) | `No vulnerabilities found.` exit 0 |
| gosec | `"$(go env GOPATH)/bin/gosec" -quiet -exclude=G204 ./...` (control-plane-go) | no output, exit 0 |
| gitleaks | `gitleaks git --redact --log-opts=d228b5b^!` (squashed into be1b7c6) (repo root) | `1 commits scanned ... no leaks found` |
| npm audit | not run | `cp-ui/package.json` not changed |

Probes: throwaway `zz_secprobe_test.go` / `zz_secfuzz_test.go` in `internal/svcconfig`, run with `go test -run` and a 90 s `go test -fuzz` over `decode`+`fromMap` (11.9 M execs, no panic, no multi-line error, `Ignored` bounds held). Both files were deleted afterwards. `git status` for `control-plane-go` is clean.

## Checked and clean

- **Config file opening.** `root.Lstat` then `root.Open` then `f.Stat`. Probed: an in-repo symlink (`railway.json -> real.json`), a dangling symlink, a FIFO, a directory: all `railway.json: must be a regular file` (wraps `ErrInvalid`), and the FIFO does not block. Out-of-repo escape through a symlinked parent: `root.OpenRoot("apps")` with `apps -> /outside` gives `openat apps: path escapes from parent`. Size: exactly 65536 bytes loads, 65537 gives `config file too large (max 64 KiB)`; the read goes through `io.LimitReader(f, 64 KiB + 1)`, never `ReadFile`.
- **TOCTOU (Lstat → Open).** A swap between the two calls could only turn the file into an in-repo symlink (os.Root still refuses escapes, and `f.Stat` refuses the rest) or a FIFO, which would block `Open`. Neither is reachable: a git checkout only creates regular files, symlinks and gitlinks, and no repo code runs on the worker while the clone is read. No finding. (Optional hardening: open with `O_NONBLOCK` via `root.OpenFile`.)
- **Errors never echo content.** JSON and TOML parse errors are discarded and replaced by `invalid JSON` / `invalid TOML` (BurntSushi's `ParseError` quotes the offending line, so this matters). Probed with a `SECRETVALUE123` in a syntax error (JSON and TOML) and as a wrong-typed `build` value: none of the error strings contain it. Type and enum errors name only the key (`deploy.healthcheckTimeout must be a whole number`). OS errors name only the relative file name (`config file railway.json: openat railway.json: permission denied`).
- **JSON bombs.** 64 KiB of `[` or `{"a":` fails in 1 to 5 ms (`encoding/json` depth limit 10000). No aliases/anchors exist in JSON or TOML, so no billion-laughs expansion.
- **Numbers.** `1e3`, `30.0` (TOML float), a 60000-digit integer, a TOML int64 overflow: all refused. `-0` → 0, TOML `0x1e` → 30 (valid TOML). Range checks happen in `Validate` on the merged result (healthcheckTimeout 1..600, retries 0..100), and `integer` refuses anything outside int32 first.
- **rootDirectory from a file.** Top-level and nested (`build.rootDirectory: "../../etc"`) are both ignored, listed in `Ignored`, and produce the warning. `Merge` never takes `rootDirectory`, `image` or `targetPort` from the repo (`merge.go:28,35,36`).
- **Path traversal in `relPath`.** `..`, `../x`, `a/../b`, `a/..`, `a\..\b`, `..\x`, `/etc`, `\x`, NUL and > 255 bytes are refused. `%2e%2e/x`, `U+2024 U+2024/x` (one-dot leader) and fullwidth `．．/x` pass, which is fine: they are literal names, nothing URL-decodes or NFKC-normalises them, and `os.Root` resolves them literally in Task 4.
- **healthcheckPath.** CR, LF, space, DEL, non-ASCII refused; CRLF cannot reach an HTTP request line. What passes (`//evil.com/x`, `/@evil.com`, `/\evil`, `/?q=$(id)`, backticks, `;`, quotes) is harmless as long as Task 10 builds the URL as `http://<host>:<port>` + path in one argv element with no shell, which the plan already requires (see Notes for later tasks).
- **Ignored-key bounds.** At most 20 keys, each at most 100 bytes of valid UTF-8, C0/C1 controls replaced (`\x1b[31mred` → `?[31mred`), invalid UTF-8 in JSON keys arrives as U+FFFD, invalid UTF-8 in TOML is a parse error. The fuzz run asserts both bounds.
- **Dependency.** `github.com/BurntSushi/toml v1.6.0`: maintained, govulncheck clean. Its quadratic behaviour is SEC-1.

## Findings

[SEC-1] severity: high
where: control-plane-go/internal/svcconfig/repoconfig.go:134-139 (`decode`, TOML branch)
problem: BurntSushi/toml takes time and memory quadratic in the depth of a dotted key, a `[a.a.a…]` table header or nested inline tables/arrays. One 64 KiB `railway.toml` in any user's repo makes the worker allocate about 17 GB of live heap and spend about 20 s of CPU. `LoadRepoConfig` runs in the worker (Detect, every build), so one tenant can OOM the shared worker process, interrupting every tenant's activities, and Temporal retries the activity, which repeats the crash. In `docker-compose.prod.yml` the `worker` service has no `mem_limit`, so the host OOM killer may take Postgres or Temporal instead. A single `POST /services/:id/detect` or deploy is enough; the 6/min detect rate limit does not help.
evidence (Apple M-series, no `-race`; peak sampled with `runtime.ReadMemStats` every 20 ms):
```
railway.toml = strings.Repeat("a.", k) + "b=1"
  8 KiB   259 ms
  16 KiB  1.0 s   peakHeap=1148MB
  32 KiB  4.2 s
  64 KiB  19.5 s  peakHeap=17449MB  totalAlloc=40005MB
x = {a={a=...1}}  (64 KiB)   15.2 s  totalAlloc=29489MB
x = {a={a=...     (64 KiB, invalid)  11.4 s (fails only at the end)
[a.a.a...b]       (64 KiB)   3.2 s
"a"."a"..."b"=1   (64 KiB)   4.2 s
1000 dots + b=1   (2 KiB)    20 ms   totalAlloc=42MB
```
The JSON path is not affected (64 KiB of nesting fails in 1 to 5 ms).
fix: Bound the structure before calling the TOML decoder, since the 64 KiB byte cap does not bound the cost. For example, in `decode` before `toml.NewDecoder`:
```go
const maxTOMLStructure = 512
if bytes.Count(data, []byte(".")) > maxTOMLStructure ||
	bytes.Count(data, []byte("{"))+bytes.Count(data, []byte("[")) > maxTOMLStructure {
	return nil, fileErr(name, "config file too complex")
}
```
(Counting bytes also counts dots inside strings; 512 is far above a real Railway config, and the error names no content.) Add a regression test: the 64 KiB dotted-key file and the 64 KiB nested-inline-table file each return `ErrInvalid` quickly and allocate under, say, 64 MB (`runtime.MemStats.TotalAlloc` delta). Applying the same count to JSON is optional (not needed for cost) but keeps the two formats symmetric.

[SEC-2] severity: low
where: control-plane-go/internal/svcconfig/repoconfig.go:349-354 (`boundKeys`)
problem: Only C0/C1 controls are replaced. Unicode format and separator characters pass into `Ignored`, which the UI shows to the user ("ignored: …"): bidi overrides (U+202E, U+2066..2069), zero-width characters (U+200B..U+200D, U+FEFF), and line/paragraph separators (U+2028/2029). A repo can make an ignored key display as a different, legitimate-looking name (Trojan Source style), or break the line in a log or plain-text rendering.
evidence: key `"‮evil x"` comes back unchanged: `ignored=[... "‮evil x"]`.
fix: Replace any rune with `!unicode.IsPrint(r)` (this covers Cc, Cf, Zl and Zp; ordinary letters, including non-ASCII ones, stay) with `?`, keeping the current byte bound. Add the probe key to the existing `boundKeys` test.

[SEC-3] severity: low
where: control-plane-go/internal/svcconfig/settings.go:113-137 (`relPath`)
problem: `rootDirectory`/`dockerfilePath` accept invalid UTF-8 (`a\xffb`), C1 controls (`a\u0085b`), bidi overrides (`‮a`) and a leading `-` (`-f`, `--help`). None of this escapes the repo (os.Root resolves the real tree in Task 4), but these values are shown in the Settings tab and the detect card, and will be written into argv by Task 5. The plan's rule says `filepath.Clean`; the code does not clean, so `a/./b`, `a//b`, `x/.`, `./` and `./.` are stored unnormalised (the `..` check on raw elements is equivalent for traversal, so this is not a bypass).
evidence: probe `Validate(ServiceSettings{RootDirectory: &p})` returned nil for `"a\xffb"`, `"a\u0085b"`, `"‮a"`, `"-f"`, `"--help"`, `"a/./b"`, `"./"`, `"x/."`.
fix: In `relPath`, require `utf8.ValidString(p)` and refuse runes with `!unicode.IsPrint(r)` (keep allowing ordinary non-ASCII names). Either refuse a leading `-` per element or make sure (Task 5) the Dockerfile path is only ever passed as `<ContextDir>/<Dockerfile>` (absolute, joined), never bare. Optionally store `path.Clean(strings.ReplaceAll(p, `\`, "/"))` so `dockerfilePath` values like `x/.` and `./` that name a directory are visible as such; Task 4's regular-file `Lstat` already refuses them at build time.

## Notes for later tasks (not findings in this commit)

- **Task 4 must call `Validate` on the `Merge` result** before anything uses `Effective`. `LoadRepoConfig` maps but does not validate: a repo `healthcheckPath "/a b\r\nHost: x"` (TOML `\u0000`/`\r\n` escapes) and a `startCommand "x\ry"` load without error and are refused only by `Validate(Merge(...).Settings)` (probed). A test in Task 4 should pin this, and the 400/`detect_failed` message should say the value came from the config file (field name and file name only).
- **Commands (Tasks 4, 5, 10, 13).** `buildCommand` and `preDeployCommand` may contain LF, CR, ESC, VT, FF, U+2028; `startCommand` refuses only CR/LF; a `preDeployCommand` array element with a newline produces a multi-line joined command. That is fine for `sh -c` inside the container and for `--env RAILPACK_BUILD_CMD=<v>` as one argv element. It is not fine anywhere a command is interpolated into a generated Dockerfile (a newline adds instructions) or written by the worker into a log line (terminal escapes, fake log lines). Task 5/13 legacy `GenerateDockerfile` must never take a user command; Task 10 never logs the command string (plan already says so).
- **Task 10 `HTTPProbe`.** Pass `http://<host>:<port>` + path as one argv element to `wget` with no shell; the fixed authority makes `//evil.com`, `/@evil.com` and `/\evil` plain paths. busybox `wget` follows redirects chosen by the app; the probe container must stay on the service's own project network only, so a redirect reaches nothing the app itself could not.
- **Errors that do not wrap `ErrInvalid`.** OS errors from `Lstat`/`Open`/`Read` (for example `permission denied`) are returned unwrapped, so Task 4 will treat them as retryable. A git checkout cannot produce an unreadable file, so retrying is acceptable; just do not map these to a user-facing message that includes the error text beyond the file name.

## Verdict

RESULT: FINDINGS (high 1, low 2)

REQUEST CHANGES: SEC-1 must be fixed (with its regression test) before Task 4 wires `LoadRepoConfig` into the worker. SEC-2 and SEC-3 are small and can go in the same fix commit.
