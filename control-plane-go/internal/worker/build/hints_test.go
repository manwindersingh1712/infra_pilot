package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func readInfo(t *testing.T, fixture string) railpackInfo {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "railpack-info-"+fixture+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var info railpackInfo
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	return info
}

// Golden test of every hint rule against what the real railpack 0.46.2 wrote
// for the fixtures (testdata/railpack-info-*.json).
func TestHintsGolden(t *testing.T) {
	cases := []struct {
		fixture string
		noStart bool
		want    []string
	}{
		{fixture: "express", want: []string{}},
		{fixture: "nextjs", want: []string{}},
		{fixture: "vite-spa", want: []string{}},
		{fixture: "fastapi", want: []string{}},
		{fixture: "gohttp", want: []string{}},
		{fixture: "monorepo", want: []string{}},
		{fixture: "mise-plugin", want: []string{}},
		{fixture: "no-start", noStart: true, want: []string{hintNoStart}},
		{fixture: "no-lockfile", want: []string{hintNoLockfile}},
		{fixture: "bad-version", want: []string{"Requested node 99.1.0 is not available; set a supported version."}},
		{fixture: "empty", want: []string{hintNoDetect}},
		{fixture: "dockerfile", want: []string{hintNoDetect}},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			got := noScrub.hints(hintsFor(readInfo(t, tc.fixture), tc.noStart))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("hints = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHintRules(t *testing.T) {
	cases := []struct {
		name    string
		logs    []railpackLog
		noStart bool
		success bool
		want    []string
	}{
		{name: "no start from the condition alone", noStart: true, success: true, want: []string{hintNoStart}},
		{name: "no start message", success: true, logs: []railpackLog{{Level: "warn", Msg: "No start command detected. Specify..."}}, want: []string{hintNoStart}},
		{name: "deduplicated", noStart: true, success: true,
			logs: []railpackLog{{Level: "warn", Msg: "No start command detected."}, {Level: "warn", Msg: "no start command found"}}, want: []string{hintNoStart}},
		{name: "lockfile suggestion", success: true,
			logs: []railpackLog{{Level: "suggestion", Msg: "Add a `package-lock.json` for more deterministic installs"}}, want: []string{hintNoLockfile}},
		{name: "mise not available", logs: []railpackLog{{Level: "error",
			Msg: "package `zig` not available in Mise after trying versions: 0.99.0, ^0.99.0. Try installing as apt package instead"}},
			want: []string{"Requested zig 0.99.0 is not available; set a supported version."}},
		{name: "latest version failed", logs: []railpackLog{{Level: "error",
			Msg: "failed to get latest version for package `python` after trying versions: 2.1: failed to run mise command"}},
			want: []string{"Requested python 2.1 is not available; set a supported version."}},
		{name: "nothing detected without a message", want: []string{hintNoDetect}},
		{name: "noise dropped", success: true, logs: []railpackLog{{Level: "warn", Msg: "package-lock.json detected, assuming npm"},
			{Level: "warn", Msg: "script start.sh not found"}, {Level: "info", Msg: "Detected Node"},
			{Level: "suggestion", Msg: "Specify the package manager and version explicitly"}}, want: []string{}},
		{name: "unknown warning passes through, collapsed and truncated", success: true,
			logs: []railpackLog{{Level: "warn", Msg: "first line\n\n  second\tline " + strings.Repeat("x", 400)}},
			want: []string{("first line second line " + strings.Repeat("x", 400))[:maxHintRunes]}},
		{name: "unknown error passes through", success: true, logs: []railpackLog{{Level: "error", Msg: "Bad config"}}, want: []string{"Bad config"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := railpackInfo{Success: tc.success, Logs: tc.logs}
			if tc.success {
				info.DetectedProviders = []string{"node"}
			}
			got := noScrub.hints(hintsFor(info, tc.noStart))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("hints = %q, want %q", got, tc.want)
			}
		})
	}
}

// SEC-4: a huge info file is cut at maxHints in one pass, and a missing start
// command still gets its hint (in the last slot).
func TestHintsForStopsAtMaxHints(t *testing.T) {
	logs := make([]railpackLog, 0, 200_000)
	for i := range 200_000 {
		logs = append(logs, railpackLog{Level: "warn", Msg: "warning " + strconv.Itoa(i)})
	}
	got := hintsFor(railpackInfo{Success: true, DetectedProviders: []string{"node"}, Logs: logs}, true)
	if len(got) != maxHints || got[0] != "warning 0" || got[maxHints-1] != hintNoStart {
		t.Fatalf("%d hints, first %q, last %q", len(got), got[0], got[len(got)-1])
	}
	got = hintsFor(railpackInfo{Success: true, DetectedProviders: []string{"node"}, Logs: logs}, false)
	if len(got) != maxHints || got[maxHints-1] != "warning 19" {
		t.Fatalf("last %q", got[len(got)-1])
	}
}
