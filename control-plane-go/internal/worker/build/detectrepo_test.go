package build

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func repoSpec(t *testing.T) RepoSpec {
	return RepoSpec{RepoURL: "https://example.com/r.git", Branch: "main", ServiceType: store.TypeApp,
		ServiceID: "svc1", WorkDir: filepath.Join(t.TempDir(), "detect-run1")}
}

// Task 11: the preview clones the branch tip through the guarded clone (one
// network step, the checked address pinned), before prepare, never fetches,
// and leaves no work dir behind.
func TestDetectRepoClonesThroughTheGuardThenDetects(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	s := repoSpec(t)
	res, err := newRailpackBuilder(r.FakeRunner).DetectRepo(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if res.Builder != BuilderRailpack || !slices.Equal(res.Providers, []string{"node"}) || res.StartCmd == "" {
		t.Fatalf("result %+v", res)
	}
	var order []string
	for _, c := range r.Calls() {
		switch {
		case c.Name == "git":
			sub := gitSub(c.Args)
			order = append(order, "git "+sub)
			if sub == "clone" {
				joined := strings.Join(c.Args, " ")
				if !strings.Contains(joined, "http.curloptResolve=example.com:443:"+publicAddr) ||
					!strings.Contains(joined, "http.followRedirects=false") || !strings.Contains(joined, "--branch main") {
					t.Fatalf("clone not pinned: %q", c.Args)
				}
			}
		case isPrepare(c):
			order = append(order, "prepare")
		default:
			order = append(order, c.Name)
		}
	}
	if !slices.Equal(order, []string{"git clone", "prepare"}) {
		t.Fatalf("calls %q, want exactly the clone then prepare", order)
	}
	if _, err := os.Stat(s.WorkDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("work dir left behind: %v", err)
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), s.WorkDir) || strings.Contains(string(b), t.TempDir()) {
		t.Fatalf("result names a worker path: %s", b)
	}
}

// A forbidden host is refused before git runs (Task 6a guard), and a bad
// branch before anything.
func TestDetectRepoRefusals(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	b := newRailpackBuilder(r.FakeRunner)
	b.Resolver = resolverOf("10.0.0.5")
	if _, err := b.DetectRepo(context.Background(), repoSpec(t)); !errors.Is(err, gitsrc.ErrHostForbidden) {
		t.Fatalf("private host: %v", err)
	}
	s := repoSpec(t)
	s.Branch = "--upload-pack=x"
	if _, err := newRailpackBuilder(r.FakeRunner).DetectRepo(context.Background(), s); !errors.Is(err, gitsrc.ErrInvalid) {
		t.Fatalf("bad branch: %v", err)
	}
	if n := len(r.Calls()); n != 0 {
		t.Fatalf("%d commands ran", n)
	}
}

// The preview caps the clone step and prepare, whatever the worker's own
// settings, so the run fits DetectBudget.
func TestDetectRepoBudget(t *testing.T) {
	// The workflow's timeouts are derived from DetectBudget and pinned against
	// store.DetectRunStale in internal/workflows (TestDetectTimeoutsFitTheStaleWindow).
	b := newRailpackBuilder(&testutil.FakeRunner{})
	for _, c := range []struct{ prepare, step time.Duration }{{0, 0}, {10 * time.Minute, 10 * time.Minute}} {
		b.PrepareTimeout, b.gitStepTimeout = c.prepare, c.step
		d := b.forDetect()
		if d.stepTimeout() != DetectCloneTimeout || d.prepareTimeout() != DetectPrepareTimeout {
			t.Fatalf("%v: caps %s %s", c, d.stepTimeout(), d.prepareTimeout())
		}
	}
	b.PrepareTimeout, b.gitStepTimeout = 30*time.Second, 20*time.Second
	if d := b.forDetect(); d.stepTimeout() != 20*time.Second || d.prepareTimeout() != 30*time.Second {
		t.Fatalf("shorter settings not kept: %s %s", d.stepTimeout(), d.prepareTimeout())
	}
}

// Errors that are not typed are scrubbed: a variable value and the work dir
// never leave DetectRepo.
func TestDetectRepoScrubsUntypedErrors(t *testing.T) {
	const sentinel = "SENTINEL-detect-value-0123456789"
	s := repoSpec(t)
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" {
			return "", errors.New("clone failed at " + s.WorkDir + " with " + sentinel)
		}
		return "", nil
	}}
	s.BuildEnv = map[string]string{"API_KEY": sentinel}
	_, err := newRailpackBuilder(r).DetectRepo(context.Background(), s)
	if err == nil || strings.Contains(err.Error(), sentinel) || strings.Contains(err.Error(), s.WorkDir) {
		t.Fatalf("err %v", err)
	}
}

// Task 11 / ruling 2: the stored form outside full build logs keeps only
// Infra Pilot's own hints, in order, and never null.
func TestWithoutRawHints(t *testing.T) {
	d := DetectResult{Builder: BuilderRailpack}
	d.setHints([]Hint{{Text: hintNoLockfile}, {Text: "warn: http://169.254.169.254 says SECRET", Raw: true}, {Text: hintRailpackConfig}})
	got := d.WithoutRawHints()
	if !slices.Equal(got.Hints, []string{hintNoLockfile, hintRailpackConfig}) || slices.Contains(got.HintRaw, true) {
		t.Fatalf("hints %q raw %v", got.Hints, got.HintRaw)
	}
	if len(d.Hints) != 3 {
		t.Fatal("the receiver changed")
	}
	// SEC-1: a versions entry that is not plain is dropped too.
	d.Versions = map[string]string{"node": "22.11.0", "python": "path:/etc/passwd says x", "we ird": "1"}
	if v := d.WithoutRawHints().Versions; len(v) != 1 || v["node"] != "22.11.0" || len(d.Versions) != 3 {
		t.Fatalf("versions %v", v)
	}
	all := DetectResult{Builder: BuilderRailpack}
	all.setHints([]Hint{{Text: "x", Raw: true}})
	info, err := all.WithoutRawHints().BuildInfo()
	if err != nil || !strings.Contains(string(info), `"hints":[]`) {
		t.Fatalf("info %s %v", info, err)
	}
}
