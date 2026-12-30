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
	// Anchored at the start of the message and matched against its first
	// line only (Task 7 SEC-R2-2): Railpack wraps mise's own error text into
	// the same message, and a match inside that tail would mint an
	// "authored" hint from text mise (or a plugin) printed. Rule 1 must be
	// the whole line, so it cannot match a prefix of a longer wrapped line.
	{re: regexp.MustCompile(`^failed to resolve version (\S+) of (\S+)$`)},
	{re: regexp.MustCompile("^package `([^`]+)` not available in Mise after trying versions: ([^\\s,]+)"), pkgFirst: true},
	{re: regexp.MustCompile("^failed to get latest version for package `([^`]+)` after trying versions: ([^\\s,:]+)"), pkgFirst: true},
}

// noise are railpack messages that say nothing the user must act on.
var noise = []string{
	"detected, assuming",        // "package-lock.json detected, assuming npm"
	"script start.sh not found", // the shell provider's probe
}

// Hint is one detect hint and its origin (Task 7 ruling 2). Raw is set when
// the text is not Infra Pilot's own: a Railpack message passed through, a
// version hint whose captured strings are not plain, prepare's stderr. Raw
// hints are shown only where full build logs are (summary mode drops them:
// prepare runs on the worker host with network, so passthrough text could
// read back what it fetched).
type Hint struct {
	Text string
	Raw  bool
}

// authored wraps Infra Pilot's own hint texts.
func authored(texts ...string) []Hint {
	out := make([]Hint, 0, len(texts))
	for _, t := range texts {
		out = append(out, Hint{Text: t})
	}
	return out
}

// hintTexts are the texts of hs.
func hintTexts(hs []Hint) []string {
	out := make([]string, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.Text)
	}
	return out
}

// plainVersionRe is what hintVersion's captured package and version must
// look like for the hint to count as Infra Pilot's own (ruling 2).
var plainVersionRe = regexp.MustCompile(`^[A-Za-z0-9._+~^<>=*@-]{1,64}$`)

// hintFor maps one log entry to a hint. ok is false when the entry yields no
// hint (info/suggestion levels without a rule, or noise).
func hintFor(l railpackLog) (Hint, bool) {
	msg := strings.ToLower(l.Msg)
	switch {
	case strings.Contains(msg, "no start command"):
		return Hint{Text: hintNoStart}, true
	case strings.Contains(msg, "no node package manager detected"),
		strings.Contains(msg, "for more deterministic installs"):
		return Hint{Text: hintNoLockfile}, true
	case strings.Contains(msg, "could not determine how to build the app"):
		return Hint{Text: hintNoDetect}, true
	}
	first, _, _ := strings.Cut(l.Msg, "\n")
	for _, r := range versionRules {
		if m := r.re.FindStringSubmatch(first); m != nil {
			pkg, version := m[2], m[1]
			if r.pkgFirst {
				pkg, version = m[1], m[2]
			}
			pkg, version = strings.Trim(pkg, "`"), strings.TrimRight(version, ".")
			raw := !plainVersionRe.MatchString(pkg) || !plainVersionRe.MatchString(version)
			return Hint{Text: hintVersion(pkg, version), Raw: raw}, true
		}
	}
	for _, n := range noise {
		if strings.Contains(msg, n) {
			return Hint{}, false
		}
	}
	switch strings.ToLower(l.Level) {
	case "warn", "warning", "error":
		// Unknown messages pass through as they are (raw): the scrubber
		// (scrubber.taggedHints) puts them on one line and truncates them,
		// after scrubbing, so a secret is never cut in half first.
		return Hint{Text: l.Msg, Raw: true}, true
	}
	return Hint{}, false
}

// hintsFor turns railpack's result into deduplicated one-liners, in log
// order, at most maxHints (SEC-4: a map for the dedupe and an early stop, so a
// huge info file costs one pass). noStart adds the start-command hint when no
// message did, in the last slot if the list is full. A failed result without
// any hint gets the could-not-detect hint (nothing detected) or a generic one.
// The result is never nil; scrubbing, the one-line form and the length cap
// are the caller's (scrubber.hints), which applies the count cap again after
// scrubbing.
func hintsFor(info railpackInfo, noStart bool) []Hint {
	out := []Hint{}
	seen := map[string]struct{}{}
	add := func(h Hint) {
		if _, dup := seen[h.Text]; h.Text == "" || dup || len(out) == maxHints {
			return
		}
		seen[h.Text] = struct{}{}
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
			out[maxHints-1] = Hint{Text: hintNoStart}
		} else {
			add(Hint{Text: hintNoStart})
		}
	}
	if !info.Success && len(out) == 0 {
		if len(info.DetectedProviders) == 0 {
			add(Hint{Text: hintNoDetect})
		} else {
			add(Hint{Text: hintNoPlan})
		}
	}
	return out
}
