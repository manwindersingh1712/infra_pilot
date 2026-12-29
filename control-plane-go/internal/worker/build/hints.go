package build

import (
	"fmt"
	"regexp"
	"strings"
)

// One-line hints for the detect card and the build log (Plan 4 Task 4 step
// 6). Each rule is golden-tested against what the real railpack wrote for the
// fixtures (hints_test.go).
const (
	hintNoStart        = "No start command found. Add a `start` script to package.json, a Procfile, or set Start Command in Settings."
	hintNoLockfile     = "No lockfile found; installs are slower and not reproducible. Commit package-lock.json, pnpm-lock.yaml or yarn.lock."
	hintNoDetect       = "Could not detect a language. Add a Dockerfile, or see the supported languages: https://railpack.com."
	hintNoPlan         = "Railpack could not create a build plan for this app."
	hintRailpackConfig = "railpack.json found: Railpack applies it on top of these settings."
)

func hintVersion(pkg, version string) string {
	return fmt.Sprintf("Requested %s %s is not available; set a supported version.", pkg, version)
}

// railpackLog is one entry of the info file's "logs" (railpack writes the
// keys as "Level" and "Msg"; encoding/json matches them case-insensitively).
type railpackLog struct {
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// versionRules match railpack/mise messages about a version that cannot be
// resolved (core/mise/mise.go). Each captures the package and the version;
// pkgFirst says which group comes first.
var versionRules = []struct {
	re       *regexp.Regexp
	pkgFirst bool
}{
	{re: regexp.MustCompile(`failed to resolve version (\S+) of (\S+)`)},
	{re: regexp.MustCompile("package `([^`]+)` not available in Mise after trying versions: ([^\\s,]+)"), pkgFirst: true},
	{re: regexp.MustCompile("failed to get latest version for package `([^`]+)` after trying versions: ([^\\s,:]+)"), pkgFirst: true},
}

// noise are railpack messages that say nothing the user must act on.
var noise = []string{
	"detected, assuming",        // "package-lock.json detected, assuming npm"
	"script start.sh not found", // the shell provider's probe
}

// hintFor maps one log entry to a hint. ok is false when the entry yields no
// hint (info/suggestion levels without a rule, or noise).
func hintFor(l railpackLog) (string, bool) {
	msg := strings.ToLower(l.Msg)
	switch {
	case strings.Contains(msg, "no start command"):
		return hintNoStart, true
	case strings.Contains(msg, "no node package manager detected"),
		strings.Contains(msg, "for more deterministic installs"):
		return hintNoLockfile, true
	case strings.Contains(msg, "could not determine how to build the app"):
		return hintNoDetect, true
	}
	for _, r := range versionRules {
		if m := r.re.FindStringSubmatch(l.Msg); m != nil {
			pkg, version := m[2], m[1]
			if r.pkgFirst {
				pkg, version = m[1], m[2]
			}
			return hintVersion(strings.Trim(pkg, "`"), strings.TrimRight(version, ".")), true
		}
	}
	for _, n := range noise {
		if strings.Contains(msg, n) {
			return "", false
		}
	}
	switch strings.ToLower(l.Level) {
	case "warn", "warning", "error":
		// Unknown messages pass through as they are: the scrubber
		// (scrubber.hints) puts them on one line and truncates them, after
		// scrubbing, so a secret is never cut in half first.
		return l.Msg, true
	}
	return "", false
}

// hintsFor turns railpack's result into deduplicated one-liners, in log
// order, at most maxHints (SEC-4: a map for the dedupe and an early stop, so a
// huge info file costs one pass). noStart adds the start-command hint when no
// message did, in the last slot if the list is full. A failed result without
// any hint gets the could-not-detect hint (nothing detected) or a generic one.
// The result is never nil; scrubbing, the one-line form and the length cap
// are the caller's (scrubber.hints), which applies the count cap again after
// scrubbing.
func hintsFor(info railpackInfo, noStart bool) []string {
	out := []string{}
	seen := map[string]struct{}{}
	add := func(h string) {
		if _, dup := seen[h]; h == "" || dup || len(out) == maxHints {
			return
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	for _, l := range info.Logs {
		if len(out) == maxHints {
			break
		}
		if h, ok := hintFor(l); ok {
			add(h)
		}
	}
	if _, has := seen[hintNoStart]; noStart && !has {
		if len(out) == maxHints {
			out[maxHints-1] = hintNoStart
		} else {
			add(hintNoStart)
		}
	}
	if !info.Success && len(out) == 0 {
		if len(info.DetectedProviders) == 0 {
			add(hintNoDetect)
		} else {
			add(hintNoPlan)
		}
	}
	return out
}
