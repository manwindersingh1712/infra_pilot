//go:build integration

package build

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// railpackForTest finds the real CLI (RAILPACK_BIN, else PATH) and requires
// the pinned version the golden files were captured with.
func railpackForTest(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("RAILPACK_BIN")
	if bin == "" {
		p, err := exec.LookPath("railpack")
		if err != nil {
			t.Skip("railpack not on PATH and RAILPACK_BIN unset: run scripts/install-railpack.sh 0.46.2 ~/bin")
		}
		bin = p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := CheckRailpack(ctx, runtime.ExecRunner{}, bin, "0.46.2"); err != nil {
		t.Fatal(err)
	}
	return bin
}

// misePluginEntries lists everything under Railpack's mise data dir whose
// name mentions the mise-plugin fixture's probe plugins.
func misePluginEntries(t *testing.T) []string {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(filepath.Join(railpackMiseRoot, "mise"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if strings.Contains(d.Name(), "plugin-probe") {
			found = append(found, p)
		}
		return nil
	})
	return found
}

// TestDetectReal runs Detect with the real railpack 0.46.2 over every
// fixture: builder, providers, start command, hints.
func TestDetectReal(t *testing.T) {
	bin := railpackForTest(t)
	cases := []struct {
		fixture   string
		root      string
		builder   string
		providers []string
		start     string // substring of the start command
		hints     []string
		failed    []string // ErrDetectFailed hints
	}{
		{fixture: "express", builder: "railpack", providers: []string{"node"}, start: "npm run start"},
		{fixture: "nextjs", builder: "railpack", providers: []string{"node"}, start: "npm run start"},
		{fixture: "vite-spa", builder: "railpack", providers: []string{"node"}, start: "caddy run"},
		{fixture: "fastapi", builder: "railpack", providers: []string{"python"}, start: "uvicorn main:app"},
		{fixture: "gohttp", builder: "railpack", providers: []string{"golang"}, start: "./out"},
		{fixture: "dockerfile", builder: "dockerfile"},
		{fixture: "monorepo", root: "apps/api", builder: "railpack", providers: []string{"node"}, start: "npm run start"},
		{fixture: "ignores-port", builder: "railpack", providers: []string{"node"}, start: "npm run start"},
		{fixture: "mise-plugin", builder: "railpack", providers: []string{"node"}, start: "npm run start"},
		{fixture: "no-lockfile", builder: "railpack", providers: []string{"node"}, start: "npm run start", hints: []string{hintNoLockfile}},
		{fixture: "no-start", failed: []string{hintNoStart}},
		{fixture: "empty", failed: []string{hintNoDetect}},
		{fixture: "bad-version", failed: []string{"Requested node 99.1.0 is not available; set a supported version."}},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			e := newDetectEnv(t, tc.fixture)
			b := Builder{R: runtime.ExecRunner{}, Name: "cp-builder", RailpackBin: bin, Log: slog.New(slog.DiscardHandler)}
			dash := store.ServiceSettings{}
			if tc.root != "" {
				dash.RootDirectory = &tc.root
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			res, err := b.Detect(ctx, e.input(dash))
			if tc.failed != nil {
				var df *ErrDetectFailed
				if !errors.As(err, &df) || !slices.Equal(df.Hints, tc.failed) {
					t.Fatalf("want ErrDetectFailed %q, got %v", tc.failed, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("builder=%s providers=%v versions=%v start=%q hints=%q", res.Builder, res.Providers, res.Versions, res.StartCmd, res.Hints)
			if res.Builder != tc.builder {
				t.Fatalf("builder = %q, want %q", res.Builder, tc.builder)
			}
			if tc.builder == "dockerfile" {
				return
			}
			if !slices.Equal(res.Providers, tc.providers) || !strings.Contains(res.StartCmd, tc.start) {
				t.Fatalf("providers %q start %q", res.Providers, res.StartCmd)
			}
			want := tc.hints
			if want == nil {
				want = []string{}
			}
			if !slices.Equal(res.Hints, want) {
				t.Fatalf("hints = %q, want %q", res.Hints, want)
			}
			if _, err := os.Stat(res.PlanPath); err != nil {
				t.Fatalf("plan file: %v", err)
			}
			data, _ := json.Marshal(res)
			for _, p := range []string{e.repo, e.work} {
				if strings.Contains(string(data), p) {
					t.Fatalf("worker path in the result: %s", data)
				}
			}
			// STAFF-9: the committed goldens still match the real CLI (the
			// unit tests replay them).
			var golden railpackInfo
			var goldenPlan railpackPlan
			if err := readRailpackJSON("testdata", "railpack-info-"+tc.fixture+".json", &golden); err != nil {
				t.Fatal(err)
			}
			if err := readRailpackJSON("testdata", "railpack-plan-"+tc.fixture+".json", &goldenPlan); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(golden.DetectedProviders, res.Providers) || goldenPlan.Deploy.StartCommand != res.StartCmd {
				t.Fatalf("golden providers %q start %q differ from the real run: regenerate testdata (Task 4 step 1)",
					golden.DetectedProviders, goldenPlan.Deploy.StartCommand)
			}
			for k := range res.Versions {
				if strings.Contains(k, "probe") {
					t.Fatalf("a plugin-backed tool was resolved: %v", res.Versions)
				}
			}
		})
	}
	// SEC-5: prepare neither fetched nor ran the mise-plugin fixture's asdf
	// and vfox plugins (MISE_SAFE / paranoid mode): nothing named after them
	// exists under Railpack's mise dir (STAFF-9: absolute, not a before/after
	// count, so an entry left by an earlier run fails too), and the subtest
	// checked that no plugin-backed tool was resolved.
	if found := misePluginEntries(t); len(found) != 0 {
		t.Fatalf("plugin entries under %s/mise: %q", railpackMiseRoot, found)
	}
}

// countingRunner runs commands for real and counts railpack invocations
// through every method (STAFF-3: prepare runs through RunEnv or RunStream,
// never Run, so counting in Run alone made the assertion vacuous).
type countingRunner struct {
	railpack atomic.Int32
}

func (c *countingRunner) runner() hookRunner {
	return hookRunner{inner: runtime.ExecRunner{}, hook: func(_ context.Context, name string, _ []string) (bool, string, error) {
		if filepath.Base(name) == "railpack" {
			c.railpack.Add(1)
		}
		return false, "", nil
	}}
}

// SEC-1/VER-1 with the real CLI: links that are lexically inside the repo but
// resolve outside it (through another link) are refused before prepare, so
// Railpack never reads the outside file. Without the guard, prepare took the
// start command from the outside Procfile. The links are created here, in a
// temp dir, never committed.
func TestDetectRealRefusesSymlinkEscape(t *testing.T) {
	bin := railpackForTest(t)
	for name, links := range map[string][][2]string{
		"shallow link": {{"../../..", "a/b/c/s"}, {"a/b/c/s/../outside-procfile", "Procfile"}},
		"self link":    {{".", "s"}, {"s/s/../outside-procfile", "Procfile"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDetectEnv(t, "express")
			outside := filepath.Join(filepath.Dir(e.repo), "outside-procfile")
			if err := os.WriteFile(outside, []byte("web: node OUTSIDE-PROCFILE-SECRET\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, l := range links {
				e.link(t, l[0], l[1])
			}
			r := &countingRunner{}
			b := Builder{R: r.runner(), Name: "cp-builder", RailpackBin: bin, Log: slog.New(slog.DiscardHandler)}
			_, err := b.Detect(context.Background(), e.input(store.ServiceSettings{}))
			if !errors.Is(err, ErrSymlinkEscape) {
				t.Fatalf("want ErrSymlinkEscape, got %v", err)
			}
			if n := r.railpack.Load(); n != 0 {
				t.Fatalf("railpack ran %d times", n)
			}
		})
	}
	// STAFF-3 control: the counter does see prepare (RunEnv), so the 0 above
	// is not vacuous.
	r := &countingRunner{}
	b := Builder{R: r.runner(), Name: "cp-builder", RailpackBin: bin, Log: slog.New(slog.DiscardHandler)}
	if _, err := b.Detect(context.Background(), newDetectEnv(t, "express").input(store.ServiceSettings{})); err != nil {
		t.Fatal(err)
	}
	if n := r.railpack.Load(); n != 1 {
		t.Fatalf("control: railpack counted %d times, want 1", n)
	}
}

// Task 6: with the real CLI, a bare `--env K` takes K's value from prepare's
// process env (RunEnv): the plan lists the allowed names as secrets, honours
// a documented RAILPACK_* name, never holds a value, and a denied name stays
// out of the plan.
func TestDetectRealPassesVariablesByName(t *testing.T) {
	bin := railpackForTest(t)
	e := newDetectEnv(t, "express")
	b := Builder{R: runtime.ExecRunner{}, Name: "cp-builder", RailpackBin: bin, Log: slog.New(slog.DiscardHandler)}
	in := e.input(store.ServiceSettings{})
	in.BuildEnv = map[string]string{"MY_VAR": "s3ntinel-VALUE-9f", "RAILPACK_PACKAGES": "jq", "DOCKER_HOST": "tcp://s3ntinel-VALUE-9f"}
	res, err := b.Detect(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(res.PlanPath)
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		Secrets []string `json:"secrets"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Secrets, []string{"MY_VAR", "RAILPACK_PACKAGES"}) {
		t.Fatalf("plan secrets %q", plan.Secrets)
	}
	if strings.Contains(string(raw), "s3ntinel") || !strings.Contains(string(raw), "jq") {
		t.Fatalf("plan: value present or RAILPACK_PACKAGES ignored")
	}
}
