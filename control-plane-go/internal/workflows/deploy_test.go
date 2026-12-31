package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/store"
)

type trace struct {
	mu     sync.Mutex
	steps  []string
	inputs []string // JSON of every activity input, as it would enter history
}

// rec records the step and the serialised input.
func (tr *trace) rec(step string, in any) {
	b, _ := json.Marshal(in)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.steps = append(tr.steps, step)
	tr.inputs = append(tr.inputs, step+" "+string(b))
}

func (tr *trace) get() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.steps)
}

func (tr *trace) in() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.inputs)
}

func (tr *trace) has(s string) bool { return slices.Contains(tr.get(), s) }

func (tr *trace) hasPrefix(p string) bool {
	return slices.ContainsFunc(tr.get(), func(s string) bool { return strings.HasPrefix(s, p) })
}

func strp(s string) *string { return &s }

// appJob keeps RepoURL nil, as LoadJob returns it.
func appJob() store.Job {
	return store.Job{DeploymentID: "d1", Status: store.StatusQueued, CommitSha: "main", ServiceID: "s1",
		ServiceType: store.TypeNodejs, Branch: "main", ProjectID: "p1"}
}

func managedJob() store.Job {
	j := appJob()
	j.ServiceType = store.TypeRedis
	return j
}

// mockAll registers every activity, recording its name in tr. Individual tests
// override single activities by registering their own mock first.
func mockAll(env *testsuite.TestWorkflowEnvironment, tr *trace, job store.Job) {
	mockActivities(env, tr, job, false)
}

// mockActivities is mockAll; skipWait leaves WaitHealthy unmocked, so a test
// can register its own implementation under that name.
func mockActivities(env *testsuite.TestWorkflowEnvironment, tr *trace, job store.Job, skipWait bool) {
	var a *Activities
	env.OnActivity(a.LoadJob, mock.Anything, mock.Anything).Return(job, nil).Maybe()
	env.OnActivity(a.Claim, mock.Anything, mock.Anything).Return(func(_ context.Context, in ClaimInput) (bool, error) {
		tr.rec("claim:"+in.To, in)
		return true, nil
	}).Maybe()
	env.OnActivity(a.ClaimDeploy, mock.Anything, mock.Anything).Return(func(_ context.Context, id string) (bool, error) {
		tr.rec("claim:deploying", id)
		return true, nil
	}).Maybe()
	env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in BuildInput) (BuildOutput, error) {
		tr.rec("build", in)
		return BuildOutput{Image: "reg/s1:main", Providers: []string{}, Settings: job.Settings}, nil
	}).Maybe()
	env.OnActivity(a.MarkBuilt, mock.Anything, mock.Anything).Return(func(_ context.Context, in MarkBuiltInput) error {
		tr.rec("built", in)
		return nil
	}).Maybe()
	env.OnActivity(a.EnsureNetwork, mock.Anything, mock.Anything).Return(func(_ context.Context, p string) (string, error) {
		tr.rec("network", p)
		return "cp-proj-" + p, nil
	}).Maybe()
	env.OnActivity(a.EnsureCredentials, mock.Anything, mock.Anything).Return(func(_ context.Context, j store.Job) error {
		tr.rec("credentials", j)
		return nil
	}).Maybe()
	env.OnActivity(a.EnsureVolume, mock.Anything, mock.Anything).Return(func(_ context.Context, j store.Job) (string, error) {
		tr.rec("volume", j)
		return "cp-vol-s1", nil
	}).Maybe()
	env.OnActivity(a.RetirePrevious, mock.Anything, mock.Anything).Return(func(_ context.Context, in RetireInput) error {
		tr.rec("retire", in)
		return nil
	}).Maybe()
	env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, in RunInput) (RunResult, error) {
		tr.rec("run", in)
		return RunResult{ContainerID: "c1", ContainerName: "cp-" + in.Job.DeploymentID, ContainerPort: 3000}, nil
	}).Maybe()
	env.OnActivity(a.PreDeploy, mock.Anything, mock.Anything).Return(func(_ context.Context, in PreDeployInput) error {
		tr.rec("predeploy", in)
		return nil
	}).Maybe()
	if !skipWait {
		env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(_ context.Context, in WaitInput) (WaitResult, error) {
			tr.rec("healthy", in)
			return WaitResult{Port: in.Port}, nil
		}).Maybe()
	}
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RouteInput) (string, error) {
		tr.rec("route", in)
		return "http://s1.localhost", nil
	}).Maybe()
	env.OnActivity(a.RevertRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RevertInput) error {
		tr.rec("revert", in)
		return nil
	}).Maybe()
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		tr.rec("deployed", in)
		return nil
	}).Maybe()
	env.OnActivity(a.StartLogStream, mock.Anything, mock.Anything).Return(func(_ context.Context, in StreamInput) error {
		tr.rec("logs", in)
		return nil
	}).Maybe()
	env.OnActivity(a.MarkFailed, mock.Anything, mock.Anything).Return(func(_ context.Context, id string) error {
		tr.rec("failed", id)
		return nil
	}).Maybe()
	env.OnActivity(a.RemoveContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, n string) error {
		tr.rec("remove:"+n, n)
		return nil
	}).Maybe()
}

func newWorkflowEnv() *testsuite.TestWorkflowEnvironment {
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterActivity(&Activities{})
	return env
}

func nonRetryable(msg, typ string) error {
	return temporal.NewNonRetryableApplicationError(msg, typ, nil)
}

func TestDeployBuiltService(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	want := []string{"claim:building", "build", "built", "claim:deploying", "network", "run", "healthy", "route", "deployed", "retire", "logs"}
	if got := tr.get(); !slices.Equal(got, want) {
		t.Fatalf("steps:\n got %v\nwant %v", got, want)
	}
	// FWD-A1: BuildImage gets only the deployment ID; the built image reaches RunContainer.
	for _, in := range tr.in() {
		if strings.HasPrefix(in, "build ") && in != `build {"DeploymentID":"d1"}` {
			t.Fatalf("build input = %s", in)
		}
		if strings.HasPrefix(in, "run ") && !strings.Contains(in, `"Image":"reg/s1:main"`) {
			t.Fatalf("run input lacks the built image: %s", in)
		}
	}
}

// Task 5 (decisions 2026-12-29): the build's builder and info reach
// MarkBuilt, and its providers and effective settings (a railway.json
// healthcheckPath over an empty dashboard) replace the job's before the
// deploy phase.
func TestDeployCarriesBuildOutputToTheDeployPhase(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	info := json.RawMessage(`{"builder":"railpack","providers":["node"]}`)
	env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in BuildInput) (BuildOutput, error) {
		tr.rec("build", in)
		return BuildOutput{Image: "reg/s1:main", Builder: "railpack", Info: info, Providers: []string{"node"},
			Settings:  store.ServiceSettings{HealthcheckPath: strp("/health"), RestartPolicy: "on_failure"},
			CommitSha: "0123456789abcdef0123456789abcdef01234567"}, nil
	}).Once()
	var built MarkBuiltInput
	env.OnActivity(a.MarkBuilt, mock.Anything, mock.Anything).Return(func(_ context.Context, in MarkBuiltInput) error {
		tr.rec("built", in)
		built = in
		return nil
	}).Once()
	var ran store.Job
	env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, in RunInput) (RunResult, error) {
		tr.rec("run", in)
		ran = in.Job
		return RunResult{ContainerID: "c1", ContainerName: "cp-d1", ContainerPort: 3000}, nil
	}).Once()
	job := appJob()
	job.ServiceType = store.TypeApp
	job.Providers = []string{}
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	if built.Builder != "railpack" || string(built.Info) != string(info) || built.Image != "reg/s1:main" {
		t.Fatalf("MarkBuilt input %+v", built)
	}
	if ran.Image == nil || *ran.Image != "reg/s1:main" || !slices.Equal(ran.Providers, []string{"node"}) ||
		ran.Settings.HealthcheckPath == nil || *ran.Settings.HealthcheckPath != "/health" {
		t.Fatalf("RunContainer job %+v", ran)
	}
	// Plan 4 P2-2: the commit the build checked out (INFRAPILOT_GIT_COMMIT_SHA).
	if ran.GitCommitSha != "0123456789abcdef0123456789abcdef01234567" || ran.CommitSha != "main" {
		t.Fatalf("RunContainer job commit %q / %q", ran.GitCommitSha, ran.CommitSha)
	}
}

// Plan 4 Task 8 (Task 1 review STAFF-1): LoadJob has no providers yet, the
// build's providers reach the real RunContainer, so a node build's container
// gets NODE_ENV=production and a python build's does not; both get PORT=8080.
func TestDeployNodeEnvFollowsBuildProviders(t *testing.T) {
	for _, tc := range []struct {
		provider string
		wantNode bool
	}{{"node", true}, {"python", false}} {
		t.Run(tc.provider, func(t *testing.T) {
			e := newEnv(t)
			e.docker.portErr = errors.New("no exposed ports") // a Railpack image exposes none
			job := e.job(t, store.TypeApp)
			job.RepoURL = nil
			job.Providers = []string{}

			env, tr := newWorkflowEnv(), &trace{}
			var a *Activities
			env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in BuildInput) (BuildOutput, error) {
				tr.rec("build", in)
				return BuildOutput{Image: "reg/" + job.ServiceID + ":main", Builder: "railpack", Providers: []string{tc.provider}}, nil
			}).Once()
			var ran store.Job
			env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(ctx context.Context, in RunInput) (RunResult, error) {
				tr.rec("run", in)
				ran = in.Job
				return e.acts.RunContainer(ctx, in)
			}).Once()
			mockAll(env, tr, job)
			env.ExecuteWorkflow(DeployWorkflow, job.DeploymentID)

			if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
				t.Fatalf("err = %v", env.GetWorkflowError())
			}
			if !slices.Equal(ran.Providers, []string{tc.provider}) {
				t.Fatalf("RunContainer providers %v", ran.Providers)
			}
			spec := e.docker.specs[0]
			if node, ok := spec.Env["NODE_ENV"]; ok != tc.wantNode || (ok && node != "production") {
				t.Fatalf("NODE_ENV %q set=%v", node, ok)
			}
			if spec.Env["PORT"] != "8080" || spec.ContainerPort != DefaultAppPort {
				t.Fatalf("PORT %q port %d", spec.Env["PORT"], spec.ContainerPort)
			}
		})
	}
}

// A run from before Task 5 (no "build-info" marker) keeps the old path: only
// the image is used, MarkBuilt gets no builder or info, the loaded providers
// and settings stay. Its BuildImage may run on an upgraded worker and return
// a BuildOutput; the image is still read from it.
func TestDeployDefaultVersionKeepsTheOldBuildPath(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnGetVersion("build-info", workflow.DefaultVersion, buildInfoVersion).Return(workflow.DefaultVersion)
	env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in BuildInput) (BuildOutput, error) {
		tr.rec("build", in)
		return BuildOutput{Image: "reg/s1:main", Builder: "railpack", Providers: []string{"node"},
			Settings: store.ServiceSettings{HealthcheckPath: strp("/health")}}, nil
	}).Once()
	var built MarkBuiltInput
	env.OnActivity(a.MarkBuilt, mock.Anything, mock.Anything).Return(func(_ context.Context, in MarkBuiltInput) error {
		tr.rec("built", in)
		built = in
		return nil
	}).Once()
	var ran store.Job
	env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, in RunInput) (RunResult, error) {
		tr.rec("run", in)
		ran = in.Job
		return RunResult{ContainerID: "c1", ContainerName: "cp-d1", ContainerPort: 3000}, nil
	}).Once()
	job := appJob()
	job.Providers = []string{}
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	if built.DeploymentID != "d1" || built.Image != "reg/s1:main" || built.Builder != "" || built.Info != nil {
		t.Fatalf("MarkBuilt input %+v", built)
	}
	if ran.Image == nil || *ran.Image != "reg/s1:main" || len(ran.Providers) != 0 || ran.Settings.HealthcheckPath != nil {
		t.Fatalf("RunContainer job %+v", ran)
	}
}

func TestLegacyBuildResultDecodes(t *testing.T) {
	for raw, want := range map[string]string{
		`"reg/s1:main"`:                       "reg/s1:main",
		`{"Image":"reg/s1:abc","Builder":""}`: "reg/s1:abc",
	} {
		var r legacyBuildResult
		if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Image != want {
			t.Fatalf("%s: %+v (%v)", raw, r, err)
		}
	}
	var r legacyBuildResult
	if err := json.Unmarshal([]byte(`42`), &r); err == nil {
		t.Fatal("a number is not a build result")
	}
}

func TestDeployManagedStopsPreviousBeforeStart(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	mockAll(env, tr, managedJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
	want := []string{"claim:deploying", "network", "credentials", "volume", "retire", "run", "healthy", "deployed", "logs"}
	if got := tr.get(); !slices.Equal(got, want) {
		t.Fatalf("steps:\n got %v\nwant %v", got, want)
	}
}

// Plan 4 Task 1: a postgres/mysql deploy takes the managed path (no build)
// and fails at RunContainer with image_not_built_yet (no Managed entry until
// Part 2 Task 4): the deployment is marked failed and no route is touched.
func TestDeployPostgresMySQLFailsImageMissingUntilManagedEntry(t *testing.T) {
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL} {
		env, tr := newWorkflowEnv(), &trace{}
		var a *Activities
		env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, in RunInput) (RunResult, error) {
			tr.rec("run", in)
			if _, ok := Managed[in.Job.ServiceType]; ok || in.Job.Image != nil {
				return RunResult{ContainerID: "c1", ContainerName: "cp-d1"}, nil
			}
			return RunResult{}, nonRetryable("image_not_built_yet", "ImageMissing")
		}).Once()
		job := appJob()
		job.ServiceType = typ
		mockAll(env, tr, job)
		env.ExecuteWorkflow(DeployWorkflow, "d1")

		err := env.GetWorkflowError()
		got := tr.get()
		if err == nil || !strings.Contains(err.Error(), "image_not_built_yet") || tr.has("build") || tr.has("claim:building") ||
			tr.has("healthy") || tr.has("route") || tr.has("deployed") || !tr.has("failed") {
			t.Fatalf("%s: err=%v steps=%v", typ, err, got)
		}
	}
}

// Failure path 1: before SwitchRoute the new container is removed and the row marked failed.
func TestHealthFailureRemovesContainer(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(WaitResult{}, errors.New("not reachable")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("err = %v", err)
	}
	got := tr.get()
	if slices.Contains(got, "route") || slices.Contains(got, "retire") || slices.Contains(got, "deployed") {
		t.Fatalf("traffic must not switch after a failed health check: %v", got)
	}
	if !slices.Equal(got[len(got)-2:], []string{"failed", "remove:cp-d1"}) {
		t.Fatalf("cleanup steps: %v", got)
	}
	env.AssertExpectations(t)
}

// Failure path 2: SwitchRoute errored, so the route state is unknown. The route
// is reverted, the container is removed only after the revert succeeded, and
// the row is marked failed last (it holds the ClaimDeploy lock until then).
func TestSwitchRouteErrorRevertsRouteThenRemoves(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return("", nonRetryable("nginx reload failed", "Route")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil {
		t.Fatal("want error")
	}
	got := tr.get()
	if want := []string{"run", "healthy", "revert", "remove:cp-d1", "failed"}; !slices.Equal(got[len(got)-len(want):], want) || tr.has("deployed") {
		t.Fatalf("steps: %v", got)
	}
	if in := tr.in(); !slices.Contains(in, `revert {"ServiceID":"s1","DeploymentID":"d1"}`) {
		t.Fatalf("inputs: %v", in)
	}
}

// If the revert fails the container is kept: it may be serving.
func TestSwitchRouteErrorRevertFailsKeepsContainer(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return("", nonRetryable("nginx reload failed", "Route")).Once()
	env.OnActivity(a.RevertRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RevertInput) error {
		tr.rec("revert", in)
		return nonRetryable("nginx still down", "Route")
	}).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil {
		t.Fatal("want error")
	}
	got := tr.get()
	if want := []string{"revert", "failed"}; !slices.Equal(got[len(got)-2:], want) || tr.hasPrefix("remove:") || tr.has("deployed") || tr.has("retire") {
		t.Fatalf("steps: %v", got)
	}
	env.AssertExpectations(t)
}

// A cancel during SwitchRoute is waited for (WaitForCancellation), then the
// route state is treated as unknown.
func TestCancelDuringSwitchRouteReverts(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return(func(ctx context.Context, _ RouteInput) (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
			return "http://s1.localhost", nil
		}
	}).Once()
	mockAll(env, tr, appJob())
	env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	got := tr.get()
	if env.GetWorkflowError() == nil || tr.has("deployed") ||
		!slices.Equal(got[len(got)-3:], []string{"revert", "remove:cp-d1", "failed"}) {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), got)
	}
}

func TestRunContainerFailureMarksFailed(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(RunResult{}, nonRetryable("bad spec", "InvalidSpec")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	got := tr.get()
	if env.GetWorkflowError() == nil || tr.has("route") || tr.has("revert") ||
		!slices.Equal(got[len(got)-2:], []string{"failed", "remove:cp-d1"}) {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), got)
	}
}

// Failure path 1 for managed services: DB failure after RunContainer, before MarkDeployed.
func TestManagedHealthFailureAfterRunRemovesContainer(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(WaitResult{}, errors.New("not reachable")).Once()
	mockAll(env, tr, managedJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	got := tr.get()
	if env.GetWorkflowError() == nil || tr.has("route") || tr.has("deployed") ||
		!slices.Equal(got[len(got)-2:], []string{"failed", "remove:cp-d1"}) {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), got)
	}
}

// Failure path 3 for managed services: once MarkDeployed has started the
// container may be recorded as the live one, so it is kept.
func TestManagedMarkDeployedExhaustedKeepsContainer(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(nonRetryable("db down", "DB")).Once()
	mockAll(env, tr, managedJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil || !tr.has("failed") || tr.hasPrefix("remove:") || tr.has("logs") {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

// SEC-2: MarkDeployed is the commit point. A few failures after the route
// switched are retried (5 s, doubling) and the deployment ends deployed.
func TestMarkDeployedRetriedAfterRouteSwitch(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	calls := 0
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		calls++
		if calls <= 4 {
			return errors.New("db blip")
		}
		tr.rec("deployed", in)
		return nil
	})
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if calls != 5 || !tr.has("deployed") || tr.has("failed") || tr.hasPrefix("remove:") || !tr.has("logs") {
		t.Fatalf("calls=%d steps=%v", calls, tr.get())
	}
}

// The commit survives a cancel that arrives while MarkDeployed is retrying.
func TestMarkDeployedSurvivesCancellation(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	calls := 0
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		calls++
		if calls <= 2 {
			return errors.New("db blip")
		}
		tr.rec("deployed", in)
		return nil
	})
	mockAll(env, tr, appJob())
	env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if !tr.has("deployed") || !tr.has("retire") || !tr.has("logs") || tr.has("failed") || tr.hasPrefix("remove:") {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

// STAFF-8: a cancel that arrives right after MarkDeployed committed must not
// skip RetirePrevious or StartLogStream: they run on a disconnected context.
func TestPostCommitStepsSurviveCancellation(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		tr.rec("deployed", in)
		env.CancelWorkflow() // lands once the commit is done
		return nil
	})
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	got := tr.get()
	if want := []string{"deployed", "retire", "logs"}; !slices.Equal(got[len(got)-3:], want) || tr.has("failed") || tr.hasPrefix("remove:") {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), got)
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("want a clean finish, got %v", err)
	}
}

// STAFF-7: on path 2 MarkFailed is the last step, even when the revert and the
// remove fail (cleanup failures are warnings), so the row keeps the
// ClaimDeploy lock until the route is settled.
func TestPath2MarkFailedIsLast(t *testing.T) {
	cases := map[string]func(env *testsuite.TestWorkflowEnvironment, a *Activities, tr *trace){
		"clean": func(*testsuite.TestWorkflowEnvironment, *Activities, *trace) {},
		"revert fails": func(env *testsuite.TestWorkflowEnvironment, a *Activities, tr *trace) {
			env.OnActivity(a.RevertRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RevertInput) error {
				tr.rec("revert", in)
				return nonRetryable("x", "Route")
			}).Once()
		},
		"remove fails": func(env *testsuite.TestWorkflowEnvironment, a *Activities, _ *trace) {
			env.OnActivity(a.RemoveContainer, mock.Anything, mock.Anything).Return(nonRetryable("x", "Docker")).Once()
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			env, tr := newWorkflowEnv(), &trace{}
			var a *Activities
			env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return("", nonRetryable("reload", "Route")).Once()
			setup(env, a, tr)
			mockAll(env, tr, appJob())
			env.ExecuteWorkflow(DeployWorkflow, "d1")
			got := tr.get()
			if env.GetWorkflowError() == nil || len(got) == 0 || got[len(got)-1] != "failed" {
				t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), got)
			}
		})
	}
}

// Failure path 3: MarkDeployed failed for good after the route switched. The
// serving container and route stay and nothing is retired.
func TestMarkDeployedExhaustedKeepsContainer(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(nonRetryable("db down", "DB")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	got := tr.get()
	if env.GetWorkflowError() == nil {
		t.Fatal("want error")
	}
	if !slices.Contains(got, "route") || !slices.Contains(got, "failed") {
		t.Fatalf("steps: %v", got)
	}
	if tr.hasPrefix("remove:") || tr.has("retire") || tr.has("logs") {
		t.Fatalf("the serving container must be kept and nothing retired: %v", got)
	}
	env.AssertExpectations(t)
}

// Failure path 4: after MarkDeployed the row stays deployed, no cleanup runs, the run fails visibly.
func TestRetireFailureAfterDeployKeepsDeployment(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.RetirePrevious, mock.Anything, mock.Anything).Return(nonRetryable("docker rm failed", "Docker")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), "post-deploy retire") {
		t.Fatalf("err = %v", err)
	}
	if !tr.has("deployed") || tr.has("failed") || tr.hasPrefix("remove:") || tr.has("logs") {
		t.Fatalf("steps: %v", tr.get())
	}
}

func TestLogStreamFailureKeepsDeployment(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.StartLogStream, mock.Anything, mock.Anything).Return(nonRetryable("stream", "Logs")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), "post-deploy logs") {
		t.Fatalf("err = %v", err)
	}
	if !tr.has("deployed") || tr.has("failed") || tr.hasPrefix("remove:") {
		t.Fatalf("steps: %v", tr.get())
	}
}

func TestManagedLogStreamFailureKeepsDeployment(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.StartLogStream, mock.Anything, mock.Anything).Return(nonRetryable("stream", "Logs")).Once()
	mockAll(env, tr, managedJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil || !tr.has("deployed") || tr.has("failed") || tr.hasPrefix("remove:") {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

// The build is skipped when the image exists.
func TestPrebuiltImageSkipsBuild(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	job := appJob()
	job.Image = strp("reg/s1:prebuilt")
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
	want := []string{"claim:deploying", "network", "run", "healthy", "route", "deployed", "retire", "logs"}
	if got := tr.get(); !slices.Equal(got, want) {
		t.Fatalf("steps:\n got %v\nwant %v", got, want)
	}
	found := false
	for _, in := range tr.in() {
		if strings.HasPrefix(in, "run ") {
			found = strings.Contains(in, `"Image":"reg/s1:prebuilt"`)
		}
	}
	if !found {
		t.Fatalf("RunContainer must get the existing image: %v", tr.in())
	}
}

// A lost claim is a silent no-op, before and after the build.
func TestDeployLostClaimIsANoop(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.Claim, mock.Anything, mock.Anything).Return(false, nil).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() != nil || len(tr.get()) != 0 {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

func TestDeployLostDeployClaimEndsWithoutCleanup(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.Claim, mock.Anything, ClaimInput{DeploymentID: "d1", From: store.StatusQueued, To: store.StatusBuilding}).Return(true, nil).Once()
	env.OnActivity(a.ClaimDeploy, mock.Anything, "d1").Return(false, nil).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() != nil || tr.has("failed") || tr.hasPrefix("remove:") || tr.has("run") {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

func busyErr() error { return temporal.NewApplicationError("service busy", "ServiceBusy") }

// STAFF-2: a deploy of the same service is running. The claim retries every 5 s
// (the row stays queued) and the deploy goes ahead once the claim wins.
func TestServiceBusyRetriesThenDeploys(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	calls := 0
	env.OnActivity(a.ClaimDeploy, mock.Anything, mock.Anything).Return(func(_ context.Context, id string) (bool, error) {
		calls++
		if calls <= 3 {
			return false, busyErr()
		}
		tr.rec("claim:deploying", id)
		return true, nil
	})
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if calls != 4 || !tr.has("deployed") || tr.has("failed") {
		t.Fatalf("calls=%d steps=%v", calls, tr.get())
	}
}

// STAFF-2: after ScheduleToClose (30 min of busy) the run takes failure path 1.
func TestServiceBusyExpiredMarksFailed(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.ClaimDeploy, mock.Anything, mock.Anything).Return(false, busyErr())
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil {
		t.Fatal("want error")
	}
	got := tr.get()
	if tr.has("run") || tr.has("route") || !slices.Equal(got[len(got)-2:], []string{"failed", "remove:cp-d1"}) {
		t.Fatalf("steps = %v", got)
	}
}

func TestDeployMissingRepoIsNotRetried(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).
		Return(BuildOutput{}, nonRetryable("repoUrl_required_for_build", "MissingRepo")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil || !tr.has("failed") {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
	env.AssertExpectations(t)
}

func TestDeploySkipsWhenNotQueued(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	job := appJob()
	job.Status = store.StatusDeployed
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() != nil || len(tr.get()) != 0 {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

func TestDeployLoadJobFailureEndsWithoutCleanup(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.LoadJob, mock.Anything, mock.Anything).Return(store.Job{}, nonRetryable("deployment not found", "NotFound")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil || len(tr.get()) != 0 {
		t.Fatalf("err=%v steps=%v", env.GetWorkflowError(), tr.get())
	}
}

// Cleanup must run even when the workflow is cancelled mid-deploy.
func TestCancellationStillRunsCleanup(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(ctx context.Context, in WaitInput) (WaitResult, error) {
		select {
		case <-ctx.Done():
			return WaitResult{}, ctx.Err()
		case <-time.After(5 * time.Second):
			return WaitResult{Port: in.Port}, nil
		}
	}).Once()
	mockAll(env, tr, appJob())
	env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil {
		t.Fatal("a cancelled deploy must report an error")
	}
	got := tr.get()
	if tr.has("route") || tr.has("deployed") || len(got) < 2 || !slices.Equal(got[len(got)-2:], []string{"failed", "remove:cp-d1"}) {
		t.Fatalf("cleanup after cancel: %v", got)
	}
}

// Nothing secret may enter activity inputs, even if a job carried a repo URL.
func TestNoRepoURLInActivityInputsOrErrors(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	job := appJob()
	job.RepoURL = strp("https://ghp_SECRET9@example.com/x.git")
	var a *Activities
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(WaitResult{}, errors.New("not reachable")).Once()
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if env.GetWorkflowError() == nil {
		t.Fatal("want error")
	}
	if len(tr.in()) == 0 {
		t.Fatal("no inputs recorded")
	}
	for _, in := range tr.in() {
		if strings.Contains(in, "ghp_") || strings.Contains(in, "example.com") {
			t.Fatalf("secret in activity input: %s", in)
		}
	}
	if strings.Contains(env.GetWorkflowError().Error(), "ghp_") {
		t.Fatalf("secret in error: %v", env.GetWorkflowError())
	}
}

// capLog collects workflow log lines as "level msg k=v ...".
type capLog struct {
	mu    sync.Mutex
	lines []string
}

func (c *capLog) add(level, msg string, kv []any) {
	var b strings.Builder
	b.WriteString(level + " " + msg)
	for i := 0; i+1 < len(kv); i += 2 {
		fmt.Fprintf(&b, " %v=%v", kv[i], kv[i+1])
	}
	c.mu.Lock()
	c.lines = append(c.lines, b.String())
	c.mu.Unlock()
}
func (c *capLog) Debug(m string, kv ...any) { c.add("DEBUG", m, kv) }
func (c *capLog) Info(m string, kv ...any)  { c.add("INFO", m, kv) }
func (c *capLog) Warn(m string, kv ...any)  { c.add("WARN", m, kv) }
func (c *capLog) Error(m string, kv ...any) { c.add("ERROR", m, kv) }

func (c *capLog) warns() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, l := range c.lines {
		if strings.HasPrefix(l, "WARN ") {
			out = append(out, l)
		}
	}
	return out
}

// STAFF-5: every cleanup warning names the deployment, the service and the error.
func TestCleanupWarningsCarryIdsAndError(t *testing.T) {
	cases := []struct {
		name  string
		setup func(env *testsuite.TestWorkflowEnvironment, a *Activities)
		want  []string // message fragments, one warning each
	}{
		{"markfailed and remove fail", func(env *testsuite.TestWorkflowEnvironment, a *Activities) {
			env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(WaitResult{}, nonRetryable("probe", "Health")).Once()
			env.OnActivity(a.MarkFailed, mock.Anything, mock.Anything).Return(nonRetryable("boom-markfailed", "DB")).Once()
			env.OnActivity(a.RemoveContainer, mock.Anything, mock.Anything).Return(nonRetryable("boom-remove", "Docker")).Once()
		}, []string{"MarkFailed failed", "boom-markfailed", "RemoveContainer failed", "boom-remove"}},
		{"revert fails", func(env *testsuite.TestWorkflowEnvironment, a *Activities) {
			env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return("", nonRetryable("reload", "Route")).Once()
			env.OnActivity(a.RevertRoute, mock.Anything, mock.Anything).Return(nonRetryable("boom-revert", "Route")).Once()
		}, []string{"RevertRoute failed", "boom-revert"}},
		{"post-deploy failure", func(env *testsuite.TestWorkflowEnvironment, a *Activities) {
			env.OnActivity(a.RetirePrevious, mock.Anything, mock.Anything).Return(nonRetryable("boom-retire", "Docker")).Once()
		}, []string{"post-deploy step failed", "boom-retire"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var s testsuite.WorkflowTestSuite
			lg := &capLog{}
			s.SetLogger(lg)
			env := s.NewTestWorkflowEnvironment()
			env.RegisterActivity(&Activities{})
			tr := &trace{}
			var a *Activities
			tc.setup(env, a)
			mockAll(env, tr, appJob())
			env.ExecuteWorkflow(DeployWorkflow, "d1")

			warns := lg.warns()
			joined := strings.Join(warns, "\n")
			for _, frag := range tc.want {
				if !strings.Contains(joined, frag) {
					t.Fatalf("no warning with %q in:\n%s", frag, joined)
				}
			}
			for _, w := range warns {
				if !strings.Contains(w, "deploymentId=d1") || !strings.Contains(w, "serviceId=s1") || !strings.Contains(w, "err=") {
					t.Fatalf("warning lacks deploymentId, serviceId or err: %s", w)
				}
			}
		})
	}
}

// A trace test only: it shows the activity sequence repeats. Determinism itself
// is checked statically by the workflowcheck CI step.
func TestDeployTraceIsStableAcrossRuns(t *testing.T) {
	var first []string
	for i := range 3 {
		env, tr := newWorkflowEnv(), &trace{}
		mockAll(env, tr, appJob())
		env.ExecuteWorkflow(DeployWorkflow, "d1")
		if env.GetWorkflowError() != nil {
			t.Fatal(env.GetWorkflowError())
		}
		if i == 0 {
			first = tr.get()
		} else if !slices.Equal(first, tr.get()) {
			t.Fatalf("run %d differs: %v vs %v", i, tr.get(), first)
		}
	}
}

func TestActivityOptions(t *testing.T) {
	s := shortOptions()
	if s.StartToCloseTimeout != 2*time.Minute || s.RetryPolicy.MaximumAttempts != 6 {
		t.Fatalf("short = %+v", s)
	}
	if b := buildOptions(); b.StartToCloseTimeout != 30*time.Minute || b.HeartbeatTimeout != time.Minute || b.RetryPolicy.MaximumAttempts != 6 {
		t.Fatalf("build = %+v", b)
	}
	r := runOptions()
	if !r.WaitForCancellation {
		t.Fatal("RunContainer must wait for cancellation: cleanup may only run after docker run ended")
	}
	if !routeOptions().WaitForCancellation {
		t.Fatal("SwitchRoute must wait for cancellation: its outcome decides the cleanup")
	}
	if r.StartToCloseTimeout != 10*time.Minute || r.HeartbeatTimeout != time.Minute || r.RetryPolicy.MaximumAttempts != 3 {
		t.Fatalf("run = %+v", r)
	}
	if r.RetryPolicy == shortOptions().RetryPolicy {
		t.Fatal("RunContainer must not share the short retry policy")
	}
	m := commitOptions()
	if m.StartToCloseTimeout != time.Minute || m.ScheduleToCloseTimeout != 30*time.Minute || m.RetryPolicy.InitialInterval != 5*time.Second ||
		m.RetryPolicy.BackoffCoefficient != 2 || m.RetryPolicy.MaximumInterval != time.Minute || m.RetryPolicy.MaximumAttempts != 0 {
		t.Fatalf("commit = %+v", m)
	}
	c := claimDeployOptions()
	if c.StartToCloseTimeout != 30*time.Second || c.ScheduleToCloseTimeout != 30*time.Minute ||
		c.RetryPolicy.InitialInterval != 5*time.Second || c.RetryPolicy.BackoffCoefficient != 1 || c.RetryPolicy.MaximumAttempts != 0 {
		t.Fatalf("claimDeploy = %+v", c)
	}
	if b := buildOptions(); b.ScheduleToCloseTimeout != 45*time.Minute {
		t.Fatalf("build ScheduleToClose = %s", b.ScheduleToCloseTimeout)
	}
	if healthStartToClose != 11*time.Minute {
		t.Fatalf("healthStartToClose = %s", healthStartToClose)
	}
	h := healthOptions()
	if h.RetryPolicy.MaximumAttempts != 1 || h.StartToCloseTimeout != 11*time.Minute || h.HeartbeatTimeout != 30*time.Second {
		t.Fatalf("health = %+v", h)
	}
	// CTO-6: one attempt (a migration is not re-run blindly), 15 min.
	p := preDeployOptions()
	if p.RetryPolicy.MaximumAttempts != 1 || p.StartToCloseTimeout != 15*time.Minute || p.HeartbeatTimeout != time.Minute ||
		!p.WaitForCancellation || p.ScheduleToCloseTimeout != 0 {
		t.Fatalf("predeploy = %+v", p)
	}
}

// Plan 4 Task 9: the port WaitHealthy found is the one SwitchRoute and
// MarkDeployed get (RevertRoute later re-points nginx from the stored port).
// Real RunContainer and WaitHealthy on a fake runtime: the app ignores
// PORT=8080 and listens on 3000.
func TestDeployRoutesToTheDiscoveredPort(t *testing.T) {
	e := newEnv(t)
	e.docker.portErr = errors.New("no exposed ports")
	e.acts.Cfg.DiscoverAfter = time.Millisecond
	e.docker.open = map[int]bool{3000: true}
	e.docker.listening = []int{3000}
	job := e.job(t, store.TypeApp)
	job.RepoURL = nil

	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(ctx context.Context, in RunInput) (RunResult, error) {
		tr.rec("run", in)
		return e.acts.RunContainer(ctx, in)
	}).Once()
	var wait WaitInput
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(ctx context.Context, in WaitInput) (WaitResult, error) {
		tr.rec("healthy", in)
		wait = in
		return e.acts.WaitHealthy(ctx, in)
	}).Once()
	var route RouteInput
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RouteInput) (string, error) {
		tr.rec("route", in)
		route = in
		return "http://s1.localhost", nil
	}).Once()
	var deployed DeployedInput
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		tr.rec("deployed", in)
		deployed = in
		return nil
	}).Once()
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, job.DeploymentID)

	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	if !wait.Discover || wait.Port != 8080 || wait.DeploymentID != job.DeploymentID || wait.ServiceID != job.ServiceID {
		t.Fatalf("WaitHealthy input %+v", wait)
	}
	if route.Port != 3000 || deployed.ContainerPort != 3000 {
		t.Fatalf("route port %d, stored port %d; want 3000", route.Port, deployed.ContainerPort)
	}
	d, err := e.st.GetDeployment(context.Background(), job.DeploymentID)
	mustT(t, err)
	if len(d.Warnings) != 1 || d.Warnings[0] != "App listens on port 3000, not on PORT=8080; traffic was routed to 3000. Set Target port to 3000 in Settings to make this permanent." {
		t.Fatalf("warnings %v", d.Warnings)
	}
}

// Discovery is asked for only for app and image services without a target
// port; whatever port WaitHealthy returns reaches the route and the row.
func TestDeployPortDiscoveryScope(t *testing.T) {
	target := 5000
	for _, c := range []struct {
		name      string
		typ       string
		target    *int
		result    WaitResult
		discover  bool
		wantPort  int
		wantError string
	}{
		{"app", store.TypeApp, nil, WaitResult{Port: 3000, Warning: "w"}, true, 3000, ""},
		{"image", store.TypeImage, nil, WaitResult{Port: 3000, Warning: "w"}, true, 3000, ""},
		{"app answers on its port", store.TypeApp, nil, WaitResult{Port: 3080}, true, 3080, ""},
		{"app with a target port", store.TypeApp, &target, WaitResult{Port: 3080}, false, 3080, ""},
		{"legacy nodejs", store.TypeNodejs, nil, WaitResult{Port: 3080}, false, 3080, ""},
		{"legacy docker", store.TypeDocker, nil, WaitResult{Port: 3080}, false, 3080, ""},
		{"managed redis", store.TypeRedis, nil, WaitResult{Port: 3080}, false, 3080, ""},
		// A zero result (the absent payload of a pre-Task 9 worker is
		// TestDeployOldWorkerWaitHealthyFallsBack).
		{"zero result", store.TypeApp, nil, WaitResult{}, true, 3080, ""},
		{"other port without discovery", store.TypeApp, &target, WaitResult{Port: 3000}, false, 0, "unexpected port"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, tr := newWorkflowEnv(), &trace{}
			var a *Activities
			job := appJob()
			job.ServiceType = c.typ
			job.Settings.TargetPort = c.target
			if c.typ == store.TypeImage {
				job.Image = strp("nginx:alpine")
			}
			env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, in RunInput) (RunResult, error) {
				tr.rec("run", in)
				return RunResult{ContainerID: "c1", ContainerName: "cp-d1", ContainerPort: 3080}, nil
			}).Once()
			var wait WaitInput
			env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(_ context.Context, in WaitInput) (WaitResult, error) {
				tr.rec("healthy", in)
				wait = in
				return c.result, nil
			}).Once()
			var route RouteInput
			env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RouteInput) (string, error) {
				tr.rec("route", in)
				route = in
				return "http://s1.localhost", nil
			}).Maybe()
			var deployed DeployedInput
			env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
				tr.rec("deployed", in)
				deployed = in
				return nil
			}).Maybe()
			mockAll(env, tr, job)
			env.ExecuteWorkflow(DeployWorkflow, "d1")

			if wait.Discover != c.discover || wait.Port != 3080 || wait.DeploymentID != "d1" {
				t.Fatalf("WaitHealthy input %+v", wait)
			}
			if c.wantError != "" {
				if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), c.wantError) || tr.has("route") || tr.has("deployed") {
					t.Fatalf("err=%v steps=%v", err, tr.get())
				}
				return
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if deployed.ContainerPort != c.wantPort || (!store.IsManaged(c.typ) && route.Port != c.wantPort) {
				t.Fatalf("route %d, stored %d, want %d", route.Port, deployed.ContainerPort, c.wantPort)
			}
		})
	}
}

// Task 9 fix round STAFF-5: a v1 workflow whose WaitHealthy runs on a
// pre-Task 9 worker gets no result payload (the old activity returns only
// an error). The workflow routes and stores the container port.
func TestDeployOldWorkerWaitHealthyFallsBack(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	oldWait := func(_ context.Context, in WaitInput) error {
		tr.rec("healthy", in)
		return nil
	}
	env.RegisterActivityWithOptions(oldWait, activity.RegisterOptions{Name: "WaitHealthy", DisableAlreadyRegisteredCheck: true})
	var route RouteInput
	var a *Activities
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RouteInput) (string, error) {
		tr.rec("route", in)
		route = in
		return "http://s1.localhost", nil
	}).Once()
	var deployed DeployedInput
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		tr.rec("deployed", in)
		deployed = in
		return nil
	}).Once()
	job := appJob()
	job.ServiceType = store.TypeApp
	mockActivities(env, tr, job, true)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if !tr.has("healthy") {
		t.Fatalf("the error-only WaitHealthy did not run: %v", tr.get())
	}
	if route.Port != 3000 || deployed.ContainerPort != 3000 { // mockAll's RunResult port
		t.Fatalf("route %d stored %d, want 3000", route.Port, deployed.ContainerPort)
	}
}

// Task 9 fix round VER-1: a history from before "port-discovery" (version
// forced to DefaultVersion) runs the old branch: no discovery fields, the
// container port routed and stored, whatever the activity returns.
func TestDeployPortDiscoveryOldBranch(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	env.OnGetVersion("port-discovery", workflow.DefaultVersion, portDiscoveryVersion).Return(workflow.DefaultVersion)
	var a *Activities
	var wait WaitInput
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(_ context.Context, in WaitInput) (WaitResult, error) {
		tr.rec("healthy", in)
		wait = in
		return WaitResult{Port: 4000}, nil // ignored by the old branch
	}).Once()
	var route RouteInput
	env.OnActivity(a.SwitchRoute, mock.Anything, mock.Anything).Return(func(_ context.Context, in RouteInput) (string, error) {
		tr.rec("route", in)
		route = in
		return "http://s1.localhost", nil
	}).Once()
	var deployed DeployedInput
	env.OnActivity(a.MarkDeployed, mock.Anything, mock.Anything).Return(func(_ context.Context, in DeployedInput) error {
		tr.rec("deployed", in)
		deployed = in
		return nil
	}).Once()
	job := appJob()
	job.ServiceType = store.TypeApp // would discover on the new branch
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if wait != (WaitInput{Network: "cp-proj-p1", Host: "cp-d1", Port: 3000}) {
		t.Fatalf("old-branch WaitHealthy input %+v", wait)
	}
	if route.Port != 3000 || deployed.ContainerPort != 3000 {
		t.Fatalf("route %d stored %d, want RunResult.ContainerPort 3000", route.Port, deployed.ContainerPort)
	}
}

// P2-3 STAFF-3: the workflow hands BuildImage the name and slug LoadJob
// returned at the deploy's start, so a rename during the build cannot reach
// the build's system variables.
func TestDeployPassesStartIdentityToBuild(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	job := appJob()
	job.ServiceType, job.ServiceName, job.Slug = store.TypeApp, "API Server", "api-server"
	var got BuildInput
	var a *Activities
	env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in BuildInput) (BuildOutput, error) {
		got = in
		return BuildOutput{Image: "reg/s1:main", Providers: []string{}}, nil
	})
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")
	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	if want := (BuildInput{DeploymentID: "d1", ServiceName: "API Server", Slug: "api-server"}); got != want {
		t.Fatalf("BuildImage input %+v, want %+v", got, want)
	}
}
