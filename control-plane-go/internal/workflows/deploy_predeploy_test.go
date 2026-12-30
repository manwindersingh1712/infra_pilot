package workflows

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/store"
)

// Plan 4 Task 10 (Task 2 review STAFF-R2-1): repo-file deploy keys take
// effect. The build's effective settings (railway.json deploy.healthcheckPath
// "/health", restartPolicyType NEVER, preDeployCommand "true") over an empty
// dashboard reach the real PreDeploy, RunContainer and WaitHealthy on a fake
// runtime: the pre-deploy command runs first, the container gets --restart
// no, and the probe is an HTTP GET of /health.
func TestDeployRepoFileDeployKeysTakeEffect(t *testing.T) {
	e := newEnv(t)
	e.docker.portErr = errors.New("no exposed ports")
	e.docker.httpStatus = map[int]int{8080: 200}
	job := e.job(t, store.TypeApp)
	job.RepoURL = nil
	job.Settings = store.ServiceSettings{} // empty dashboard

	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.BuildImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in BuildInput) (BuildOutput, error) {
		tr.rec("build", in)
		return BuildOutput{Image: "reg/s1:main", Builder: "railpack", Providers: []string{"node"},
			Settings: store.ServiceSettings{HealthcheckPath: strp("/health"), RestartPolicy: "never", PreDeployCommand: strp("true")}}, nil
	}).Once()
	env.OnActivity(a.PreDeploy, mock.Anything, mock.Anything).Return(func(ctx context.Context, in PreDeployInput) error {
		tr.rec("predeploy", in)
		return e.acts.PreDeploy(ctx, in)
	}).Once()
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
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, job.DeploymentID)

	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	want := []string{"claim:building", "build", "built", "claim:deploying", "network", "predeploy", "run", "healthy", "route", "deployed", "retire", "logs"}
	if got := tr.get(); !slices.Equal(got, want) {
		t.Fatalf("steps:\n got %v\nwant %v", got, want)
	}
	if len(e.docker.onceCmds) != 1 || !slices.Equal(e.docker.onceCmds[0], []string{"sh", "-c", "true"}) {
		t.Fatalf("RunOnce %v", e.docker.onceCmds)
	}
	if e.docker.onceSpecs[0].Env["PORT"] != "8080" || e.docker.onceSpecs[0].Env["NODE_ENV"] != "production" {
		t.Fatalf("pre-deploy env %v", e.docker.onceSpecs[0].Env)
	}
	if got := e.docker.specs[0].Restart; got != "no" {
		t.Fatalf("restart %q", got)
	}
	if wait.Path != "/health" || !slices.Contains(e.docker.calls, "http cp-"+job.DeploymentID+":8080/health") {
		t.Fatalf("wait %+v calls %v", wait, e.docker.calls)
	}
}

// A failed pre-deploy command fails the deployment before anything ran or
// switched: MarkFailed and RemoveContainer (the default cleanup branch), no
// RunContainer, no route and no revert; the previous deployment is untouched.
func TestDeployPreDeployFailureKeepsTheOldDeployment(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.PreDeploy, mock.Anything, mock.Anything).Return(func(_ context.Context, in PreDeployInput) error {
		tr.rec("predeploy", in)
		return nonRetryable("predeploy_failed: exit 3", "PreDeployFailed")
	}).Once()
	job := appJob()
	job.ServiceType = store.TypeApp
	job.Settings.PreDeployCommand = strp("node migrate.js")
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "predeploy_failed: exit 3") {
		t.Fatalf("err = %v", err)
	}
	// STAFF-2: the pre-deploy container is removed too (a dead worker leaves it).
	want := []string{"claim:building", "build", "built", "claim:deploying", "network", "predeploy", "failed", "remove:cp-pre-d1", "remove:cp-d1"}
	if got := tr.get(); !slices.Equal(got, want) {
		t.Fatalf("steps:\n got %v\nwant %v", got, want)
	}
	if tr.hasPrefix("retire") || tr.hasPrefix("revert") || tr.hasPrefix("route") {
		t.Fatalf("the old deployment must be untouched: %v", tr.get())
	}
}

// The settings reach the steps: timeout and path in WaitInput, the command
// in the PreDeploy input (the job), for a prebuilt image too. A managed
// service gets neither, nor a PreDeploy.
func TestDeployDeploySettingsScope(t *testing.T) {
	settings := store.ServiceSettings{PreDeployCommand: strp("true"), HealthcheckPath: strp("/up"), HealthcheckTimeout: intp(30)}
	for _, c := range []struct {
		name    string
		typ     string
		image   bool
		wantPre bool
	}{
		{"app", store.TypeApp, false, true},
		{"image", store.TypeImage, true, true},
		{"legacy", store.TypeNodejs, false, true},
		{"redis", store.TypeRedis, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, tr := newWorkflowEnv(), &trace{}
			var a *Activities
			var wait WaitInput
			env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(_ context.Context, in WaitInput) (WaitResult, error) {
				tr.rec("healthy", in)
				wait = in
				return WaitResult{Port: in.Port}, nil
			}).Once()
			var pre PreDeployInput
			env.OnActivity(a.PreDeploy, mock.Anything, mock.Anything).Return(func(_ context.Context, in PreDeployInput) error {
				tr.rec("predeploy", in)
				pre = in
				return nil
			}).Maybe()
			job := appJob()
			job.ServiceType = c.typ
			job.Settings = settings
			if c.image {
				img := "nginx:alpine"
				job.Image = &img
			}
			mockAll(env, tr, job)
			env.ExecuteWorkflow(DeployWorkflow, "d1")
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if tr.has("predeploy") != c.wantPre {
				t.Fatalf("steps %v", tr.get())
			}
			if c.wantPre {
				if pre.Network != "cp-proj-p1" || pre.Job.Settings.PreDeployCommand == nil || *pre.Job.Settings.PreDeployCommand != "true" {
					t.Fatalf("PreDeploy input %+v", pre)
				}
				if i, j := slices.Index(tr.get(), "predeploy"), slices.Index(tr.get(), "run"); i < 0 || j < i {
					t.Fatalf("PreDeploy must run before RunContainer: %v", tr.get())
				}
				if wait.Path != "/up" || wait.Timeout != 30*time.Second {
					t.Fatalf("wait %+v", wait)
				}
			} else if wait.Path != "" || wait.Timeout != 0 {
				t.Fatalf("managed wait %+v", wait)
			}
		})
	}
}

// A history from before Task 10 (no "predeploy" marker): no PreDeploy and no
// path or timeout in WaitInput, even when the settings have them.
func TestDeployPreDeployOldBranch(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	env.OnGetVersion("predeploy", workflow.DefaultVersion, preDeployVersion).Return(workflow.DefaultVersion)
	var a *Activities
	var wait WaitInput
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(_ context.Context, in WaitInput) (WaitResult, error) {
		tr.rec("healthy", in)
		wait = in
		return WaitResult{Port: in.Port}, nil
	}).Once()
	job := appJob()
	job.ServiceType = store.TypeApp
	job.Settings = store.ServiceSettings{PreDeployCommand: strp("true"), HealthcheckPath: strp("/up"), HealthcheckTimeout: intp(30)}
	mockAll(env, tr, job)
	env.ExecuteWorkflow(DeployWorkflow, "d1")
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if tr.has("predeploy") || wait.Path != "" || wait.Timeout != 0 || !wait.Discover {
		t.Fatalf("steps %v wait %+v", tr.get(), wait)
	}
}

// STAFF-5 / STAFF-2: a teardown's cancel during PreDeploy (the activity waits
// for cancellation: TestActivityOptions), then the default cleanup runs: MarkFailed,
// both containers removed, no route, no revert, no RunContainer. A PreDeploy
// lost to a heartbeat timeout (dead worker) is cleaned up the same way.
func TestDeployPreDeployCancelAndHeartbeatTimeout(t *testing.T) {
	for _, c := range []struct {
		name string
		pre  func(ctx context.Context, in PreDeployInput) error
	}{
		{"cancel", func(ctx context.Context, _ PreDeployInput) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
				return nil
			}
		}},
		{"heartbeat timeout", func(context.Context, PreDeployInput) error {
			return temporal.NewHeartbeatTimeoutError()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, tr := newWorkflowEnv(), &trace{}
			var a *Activities
			env.OnActivity(a.PreDeploy, mock.Anything, mock.Anything).Return(func(ctx context.Context, in PreDeployInput) error {
				tr.rec("predeploy", in)
				return c.pre(ctx, in)
			}).Once()
			job := appJob()
			job.ServiceType = store.TypeApp
			job.Settings.PreDeployCommand = strp("node migrate.js")
			mockAll(env, tr, job)
			if c.name == "cancel" {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
			}
			env.ExecuteWorkflow(DeployWorkflow, "d1")
			if env.GetWorkflowError() == nil {
				t.Fatal("want a failed run")
			}
			got := tr.get()
			want := []string{"predeploy", "failed", "remove:cp-pre-d1", "remove:cp-d1"}
			if len(got) < len(want) || !slices.Equal(got[len(got)-len(want):], want) {
				t.Fatalf("steps %v", got)
			}
			if tr.has("run") || tr.hasPrefix("route") || tr.hasPrefix("revert") {
				t.Fatalf("nothing after PreDeploy may run: %v", got)
			}
		})
	}
}

// A run without a pre-deploy command never removes a pre-deploy container.
func TestDeployFailureWithoutPreDeployRemovesOnlyTheApp(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(WaitResult{}, nonRetryable("health check failed", "x")).Once()
	mockAll(env, tr, appJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")
	if env.GetWorkflowError() == nil || tr.has("remove:cp-pre-d1") || !tr.has("remove:cp-d1") {
		t.Fatalf("steps %v", tr.get())
	}
}
