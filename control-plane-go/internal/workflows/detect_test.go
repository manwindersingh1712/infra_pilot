package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
	"infrapilot/internal/worker/build"
)

// fakeDetector stands in for build.Builder.DetectRepo.
type fakeDetector struct {
	mu    sync.Mutex
	specs []build.RepoSpec
	res   build.DetectResult
	err   error
	// errs, when set, are returned one per call (then res).
	errs []error
}

func (f *fakeDetector) DetectRepo(_ context.Context, s build.RepoSpec) (build.DetectResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, s)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return build.DetectResult{}, err
	}
	return f.res, f.err
}

// detectRun seeds a service of typ and a queued detect run of it.
func (e env) detectRun(t *testing.T, typ string) (testutil.Fixture, string) {
	t.Helper()
	f := testutil.Seed(t, e.st, typ)
	id, created, err := e.st.CreateDetectRun(context.Background(), f.ServiceID)
	if err != nil || !created {
		t.Fatalf("create run: %v %v", created, err)
	}
	return f, id
}

func (e env) runRow(t *testing.T, id string) store.DetectRun {
	t.Helper()
	run, err := e.st.GetDetectRun(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func failure(t *testing.T, raw json.RawMessage) store.DetectFailure {
	t.Helper()
	var f store.DetectFailure
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("result %s: %v", raw, err)
	}
	return f
}

// railpackResult is a done detect with one authored and one raw hint.
func railpackResult() build.DetectResult {
	d := build.DetectResult{Builder: build.BuilderRailpack, Providers: []string{"node"}, Versions: map[string]string{"node": "22.11.0"},
		StartCmd: "npm start", Ignored: []string{}, Warnings: []string{}}
	d.Hints = []string{"No lockfile found; installs are slower and not reproducible. Commit package-lock.json, pnpm-lock.yaml or yarn.lock.",
		"warn: http://169.254.169.254 says SECRET"}
	d.HintRaw = []bool{false, true}
	return d
}

func (e env) withDetector(d *fakeDetector) env {
	e.acts.Detector = d
	return e
}

// The activity reads the repo and variables from the store (never from
// history), works in <BUILD_WORKDIR>/detect-<runId>, and stores the public
// result; outside full build logs raw hints are dropped (ruling 2).
func TestDetectActivityDone(t *testing.T) {
	for _, full := range []bool{false, true} {
		e := newEnv(t)
		det := &fakeDetector{res: railpackResult()}
		e = e.withDetector(det)
		e.acts.BuildLogsFull = full
		f, runID := e.detectRun(t, store.TypeApp)
		ctx := context.Background()
		enc, _ := e.acts.Secrets.Encrypt("v4lue-of-the-var")
		if _, err := e.st.UpsertEnvVar(ctx, f.ServiceID, "API_KEY", enc); err != nil {
			t.Fatal(err)
		}
		val, err := e.run(t, e.acts.Detect, runID)
		if err != nil {
			t.Fatal(err)
		}
		var out DetectOutput
		if err := val.Get(&out); err != nil {
			t.Fatal(err)
		}
		if out.Status != store.DetectDone {
			t.Fatalf("status %q", out.Status)
		}
		var got map[string]any
		if err := json.Unmarshal(out.Result, &got); err != nil {
			t.Fatal(err)
		}
		hints := got["hints"].([]any)
		if full != (len(hints) == 2) || strings.Contains(string(out.Result), "169.254") != full {
			t.Fatalf("full=%v: hints %v", full, hints)
		}
		if got["builder"] != "railpack" || got["ignored"] == nil || got["warnings"] == nil {
			t.Fatalf("result %s", out.Result)
		}
		s := det.specs[0]
		if s.RepoURL != "https://github.com/example/app.git" || s.Branch != "main" || s.ServiceID != f.ServiceID ||
			s.WorkDir != filepath.Join("/tmp/cp-builds", "detect-"+runID) || s.BuildEnv["API_KEY"] != "v4lue-of-the-var" {
			t.Fatalf("spec %+v", s)
		}
		if !strings.Contains(e.logBuf.String(), "detectRunId="+runID) {
			t.Fatalf("log lines lack the run id: %s", e.logBuf.String())
		}
	}
}

// Plan 4 Task 13 (Task 8 PROD-2): a legacy docker service's detect result
// carries the EXPOSEd ports of its last deployed image ([] for none; absent
// when it never deployed or the image cannot be inspected, after one pull);
// other types never inspect.
func TestDetectActivityLegacyImagePorts(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		typ      string
		deployed bool
		exposed  []int
		portErr  error
		pullWait bool
		want     string // the legacyImagePorts JSON, "" for absent
		calls    []string
	}{
		{name: "never deployed", typ: store.TypeDocker, want: ""},
		{name: "one port", typ: store.TypeDocker, deployed: true, exposed: []int{3000}, want: "[3000]",
			calls: []string{"exposed"}},
		{name: "two ports", typ: store.TypeDocker, deployed: true, exposed: []int{80, 443}, want: "[80,443]",
			calls: []string{"exposed"}},
		{name: "none", typ: store.TypeDocker, deployed: true, portErr: runtime.ErrNoExposedPorts, want: "[]",
			calls: []string{"exposed"}},
		{name: "inspect fails", typ: store.TypeDocker, deployed: true, portErr: errors.New("no such image"), want: "",
			calls: []string{"exposed", "pull reg:5001/img:1", "exposed"}},
		{name: "slow pull times out: no field, no warning", typ: store.TypeDocker, deployed: true, portErr: errors.New("no such image"),
			pullWait: true, want: "", calls: []string{"exposed", "pull reg:5001/img:1"}},
		{name: "app never inspects", typ: store.TypeApp, deployed: true, exposed: []int{3000}, want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t).withDetector(&fakeDetector{res: build.DetectResult{Builder: build.BuilderDockerfile,
				Providers: []string{}, Ignored: []string{}, Warnings: []string{}}})
			e.docker.exposed, e.docker.portErr, e.docker.pullWait = c.exposed, c.portErr, c.pullWait
			defer func(d time.Duration) { legacyPortsTimeout = d }(legacyPortsTimeout)
			legacyPortsTimeout = 50 * time.Millisecond
			f, runID := e.detectRun(t, c.typ)
			if c.deployed {
				dep, err := e.st.CreateDeployment(ctx, f.ServiceID, "main")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "status" = 'deployed', "image" = 'reg:5001/img:1' WHERE "id" = $1`, dep.ID); err != nil {
					t.Fatal(err)
				}
			}
			val, err := e.run(t, e.acts.Detect, runID)
			if err != nil {
				t.Fatal(err)
			}
			var out DetectOutput
			if err := val.Get(&out); err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(out.Result, &got); err != nil {
				t.Fatal(err)
			}
			if string(got["legacyImagePorts"]) != c.want {
				t.Fatalf("legacyImagePorts %s, want %q (result %s)", got["legacyImagePorts"], c.want, out.Result)
			}
			if !slices.Equal(e.docker.calls, c.calls) {
				t.Fatalf("docker calls %v, want %v", e.docker.calls, c.calls)
			}
			if c.pullWait && strings.Contains(e.logBuf.String(), "ports are unknown") {
				t.Fatalf("timeout logged: %s", e.logBuf.String())
			}
		})
	}
}

// Task 4 review STAFF-4: each failure the same source would repeat is a
// failed result with its code and Infra Pilot's sentence (never the [code]
// tag); a retryable error is returned to Temporal.
func TestDetectActivityFailureCodes(t *testing.T) {
	df := &build.ErrDetectFailed{Hints: []string{"No start command found. Add a `start` script to package.json, a Procfile, or set Start Command in Settings.", "raw railpack text"}, Raw: []bool{false, true}}
	rawOnly := &build.ErrDetectFailed{Hints: []string{"raw only"}, Raw: []bool{true}}
	cases := []struct {
		name  string
		err   error
		full  bool
		code  string
		hints []string
	}{
		{"symlink", build.ErrSymlinkEscape, false, "invalid_build_source", []string{"The repository has a symlink that points outside it; remove or fix the link."}},
		{"root missing (PROD-4)", &build.InvalidRootError{Reason: "does not exist, is not a directory or is outside the repository"}, false, "invalid_root_directory",
			[]string{"Root Directory does not exist, is not a directory or is outside the repository. Fix it in Settings."}},
		{"root", &build.InvalidRootError{Reason: "must not contain .."}, false, "invalid_root_directory", []string{"Root Directory must not contain ... Fix it in Settings."}},
		{"bad source", gitsrc.ErrInvalid, false, "invalid_build_source", []string{"The repository or branch is not valid. Check the repository URL and branch in Settings."}},
		{"not found", &build.RepoUnreachableError{Reason: build.ReasonRepoNotFound}, false, "repo_unreachable", []string{"Repository not found, or it is private. Check the URL and branch; a private repository must be connected through GitHub."}},
		{"branch not found (PROD-2)", &build.RepoUnreachableError{Reason: build.ReasonBranchNotFound}, false, "repo_unreachable", []string{"Branch not found in the repository. Check the branch name in Settings."}},
		{"forbidden", gitsrc.ErrHostForbidden, false, "repo_unreachable", []string{"The repository host was not found or is not allowed. Check the repository URL; use a public Git host such as GitHub or GitLab."}},
		{"nxdomain", &gitsrc.ResolveError{NotFound: true, Err: errors.New("no such host 10.9.9.9")}, false, "repo_unreachable", []string{"The repository host was not found or is not allowed. Check the repository URL; use a public Git host such as GitHub or GitLab."}},
		{"too large", &build.RepoTooLargeError{Limit: 1 << 20}, false, "repo_too_large", nil},
		{"misconfigured", build.ErrWorkerMisconfigured, false, "worker_misconfigured", []string{"The build server is misconfigured; this is not a problem with your app. Contact the operator."}},
		{"detect summary", df, false, "detect_failed", []string{df.Hints[0]}},
		{"detect full", df, true, "detect_failed", df.Hints},
		{"detect raw only summary", rawOnly, false, "detect_failed", []string{"Railpack could not create a build plan for this app."}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t).withDetector(&fakeDetector{err: c.err})
			e.acts.BuildLogsFull = c.full
			_, runID := e.detectRun(t, store.TypeApp)
			val, err := e.run(t, e.acts.Detect, runID)
			if err != nil {
				t.Fatal(err)
			}
			var out DetectOutput
			_ = val.Get(&out)
			got := failure(t, out.Result)
			if out.Status != store.DetectFailed || got.Code != c.code {
				t.Fatalf("out %+v %+v", out, got)
			}
			if c.hints != nil && !slices.Equal(got.Hints, c.hints) {
				t.Fatalf("hints %q, want %q", got.Hints, c.hints)
			}
			if len(got.Hints) == 0 || strings.Contains(strings.Join(got.Hints, " "), "["+c.code+"]") || strings.Contains(string(out.Result), "10.9.9.9") {
				t.Fatalf("hints %q", got.Hints)
			}
		})
	}

	e := newEnv(t).withDetector(&fakeDetector{err: errors.New("prepare: exit status 75")})
	_, runID := e.detectRun(t, store.TypeApp)
	if _, err := e.run(t, e.acts.Detect, runID); err == nil || isNonRetryable(err) {
		t.Fatalf("a transient error must be retryable: %v", err)
	}
}

// A service without a repo (managed) and a malformed run id never reach the
// detector.
func TestDetectActivityRefusals(t *testing.T) {
	det := &fakeDetector{}
	e := newEnv(t).withDetector(det)
	_, runID := e.detectRun(t, store.TypeRedis)
	val, err := e.run(t, e.acts.Detect, runID)
	if err != nil {
		t.Fatal(err)
	}
	var out DetectOutput
	_ = val.Get(&out)
	if out.Status != store.DetectFailed || failure(t, out.Result).Code != "invalid_build_source" {
		t.Fatalf("managed: %+v", out)
	}
	if _, err := e.run(t, e.acts.Detect, "../x"); !isNonRetryableType(err, "InvalidInput") {
		t.Fatalf("bad id: %v", err)
	}
	if _, err := e.run(t, e.acts.Detect, "cmissingrun00000000000000"); !isNonRetryableType(err, "NotFound") {
		t.Fatalf("missing run: %v", err)
	}
	if len(det.specs) != 0 {
		t.Fatalf("detector ran %d times", len(det.specs))
	}
}

func (e env) runDetectWorkflow(t *testing.T, runID string, setup func(*testsuite.TestWorkflowEnvironment)) error {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	wf := s.NewTestWorkflowEnvironment()
	wf.RegisterActivity(e.acts)
	if setup != nil {
		setup(wf)
	}
	wf.ExecuteWorkflow(DetectWorkflow, runID)
	if !wf.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	return wf.GetWorkflowError()
}

// DetectWorkflow in the Temporal test env writes the row (fake builder).
func TestDetectWorkflowWritesTheRun(t *testing.T) {
	e := newEnv(t).withDetector(&fakeDetector{res: railpackResult()})
	_, runID := e.detectRun(t, store.TypeApp)
	if err := e.runDetectWorkflow(t, runID, nil); err != nil {
		t.Fatal(err)
	}
	run := e.runRow(t, runID)
	if run.Status != store.DetectDone || !strings.Contains(string(run.Result), `"builder": "railpack"`) && !strings.Contains(string(run.Result), `"builder":"railpack"`) {
		t.Fatalf("run %+v %s", run, run.Result)
	}

	e = newEnv(t).withDetector(&fakeDetector{err: build.ErrSymlinkEscape})
	_, runID = e.detectRun(t, store.TypeApp)
	if err := e.runDetectWorkflow(t, runID, nil); err != nil {
		t.Fatal(err)
	}
	if run := e.runRow(t, runID); run.Status != store.DetectFailed || failure(t, run.Result).Code != "invalid_build_source" {
		t.Fatalf("run %+v %s", run, run.Result)
	}
}

// A retryable error that outlasts the retries is detect_unavailable; a
// timeout is detect_timeout; both still finish the row.
func TestDetectWorkflowErrorCodes(t *testing.T) {
	var a *Activities
	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"unavailable": {temporal.NewNonRetryableApplicationError("boom", "X", nil), DetectCodeUnavailable},
		"timeout":     {temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_SCHEDULE_TO_CLOSE, nil), DetectCodeTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t).withDetector(&fakeDetector{})
			_, runID := e.detectRun(t, store.TypeApp)
			err := e.runDetectWorkflow(t, runID, func(wf *testsuite.TestWorkflowEnvironment) {
				wf.OnActivity(a.Detect, mock.Anything, runID).Return(DetectOutput{}, c.err)
			})
			if err != nil {
				t.Fatal(err)
			}
			run := e.runRow(t, runID)
			if got := failure(t, run.Result); run.Status != store.DetectFailed || got.Code != c.code || got.Hints == nil {
				t.Fatalf("run %+v %s", run, run.Result)
			}
		})
	}
}

// A run that is finished (or was deleted by a newer POST) is not detected
// again, and a run deleted while Detect ran is superseded (no error).
func TestDetectWorkflowSupersededRuns(t *testing.T) {
	det := &fakeDetector{res: railpackResult()}
	e := newEnv(t).withDetector(det)
	_, runID := e.detectRun(t, store.TypeApp)
	if err := e.st.FinishDetectRun(context.Background(), runID, store.DetectFailed, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.runDetectWorkflow(t, runID, nil); err != nil || len(det.specs) != 0 {
		t.Fatalf("err %v, detector ran %d times", err, len(det.specs))
	}

	var a *Activities
	_, runID = e.detectRun(t, store.TypeApp)
	err := e.runDetectWorkflow(t, runID, func(wf *testsuite.TestWorkflowEnvironment) {
		wf.OnActivity(a.Detect, mock.Anything, runID).Return(func(ctx context.Context, id string) (DetectOutput, error) {
			// A newer POST deletes this run while it is being detected.
			if _, err := pool.Exec(ctx, `DELETE FROM "DetectRun" WHERE "id" = $1`, id); err != nil {
				return DetectOutput{}, err
			}
			return DetectOutput{Status: store.DetectDone, Result: json.RawMessage(`{"builder":"railpack"}`)}, nil
		})
	})
	if err != nil {
		t.Fatalf("superseded run: %v", err)
	}
}

// Cancelling the workflow while Detect runs still records detect_timeout.
func TestDetectWorkflowCancelRecordsTimeout(t *testing.T) {
	var a *Activities
	e := newEnv(t).withDetector(&fakeDetector{})
	_, runID := e.detectRun(t, store.TypeApp)
	_ = e.runDetectWorkflow(t, runID, func(wf *testsuite.TestWorkflowEnvironment) {
		wf.OnActivity(a.Detect, mock.Anything, runID).After(time.Minute).Return(DetectOutput{Status: store.DetectDone}, nil)
		wf.RegisterDelayedCallback(wf.CancelWorkflow, time.Second)
	})
	run := e.runRow(t, runID)
	if run.Status != store.DetectFailed || failure(t, run.Result).Code != DetectCodeTimeout {
		t.Fatalf("run %+v %s", run, run.Result)
	}
}

// The workflow's timeouts nest inside the API's stale window: the short
// steps, the Detect retries and the run timeout all end before
// store.DetectRunStale, so a run is finished before the API calls it
// detect_timeout (Task 4 review timing carry-forward).
func TestDetectTimeoutsFitTheStaleWindow(t *testing.T) {
	if build.DetectBudget > detectScheduleToClose {
		t.Fatalf("one Detect attempt (%s) does not fit its ScheduleToClose (%s)", build.DetectBudget, detectScheduleToClose)
	}
	if sum := 2*detectShortTotal + detectScheduleToClose; sum > DetectRunTimeout {
		t.Fatalf("activities need %s, run timeout %s", sum, DetectRunTimeout)
	}
	if detectStartMaxAge < time.Minute {
		t.Fatalf("a run must be startable for at least 1 min after it is created, got %s", detectStartMaxAge)
	}
	if detectStartMaxAge+detectScheduleToClose+detectShortTotal > store.DetectRunStale {
		t.Fatalf("a run started at the last moment cannot finish inside the stale window")
	}
	if DetectRunTimeout+15*time.Second > store.DetectRunStale {
		t.Fatalf("run timeout %s leaves no margin under the stale window %s", DetectRunTimeout, store.DetectRunStale)
	}
}

// Task 11 (ruling 2, stored form): outside full build logs buildInfo.hints
// keeps Infra Pilot's own hints only; with full logs the raw one stays.
func TestBuildImageBuildInfoDropsRawHintsInSummaryMode(t *testing.T) {
	for _, full := range []bool{false, true} {
		e := newEnv(t)
		e.acts.BuildLogsFull = full
		j := e.job(t, store.TypeApp)
		e.builder.res = build.BuildResult{Detect: railpackResult()}
		val, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
		if err != nil {
			t.Fatal(err)
		}
		var out BuildOutput
		if err := val.Get(&out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out.Info), "169.254") != full || !strings.Contains(string(out.Info), "No lockfile found") {
			t.Fatalf("full=%v: info %s", full, out.Info)
		}
	}
}

// STAFF-1: a run that waited too long (outbox or worker lag) is finished as
// detect_timeout by StartDetect and never cloned. STAFF-6: outcomes are counted.
func TestDetectWorkflowRefusesTooOldRunsAndCountsOutcomes(t *testing.T) {
	det := &fakeDetector{res: railpackResult()}
	e := newEnv(t).withDetector(det)
	_, runID := e.detectRun(t, store.TypeApp)
	if _, err := pool.Exec(context.Background(),
		`UPDATE "DetectRun" SET "createdAt" = now() - $2::bigint * interval '1 millisecond' WHERE "id" = $1`,
		runID, (detectStartMaxAge + time.Second).Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if err := e.runDetectWorkflow(t, runID, nil); err != nil {
		t.Fatal(err)
	}
	run := e.runRow(t, runID)
	if run.Status != store.DetectFailed || failure(t, run.Result).Code != DetectCodeTimeout || len(det.specs) != 0 {
		t.Fatalf("run %+v %s, detector ran %d times", run, run.Result, len(det.specs))
	}

	_, runID = e.detectRun(t, store.TypeApp)
	if err := e.runDetectWorkflow(t, runID, nil); err != nil {
		t.Fatal(err)
	}
	if m := scrape(t, e.metrics); !strings.Contains(m, `cp_detect_runs_total{outcome="done"} 1`) {
		t.Fatalf("metrics:\n%s", m)
	}
}
