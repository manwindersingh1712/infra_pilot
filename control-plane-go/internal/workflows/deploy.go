package workflows

import (
	"encoding/json"
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/store"
)

// retry matches the Node worker: 1 attempt + 5 retries with backoff.
var retry = &temporal.RetryPolicy{
	InitialInterval:    10 * time.Second,
	BackoffCoefficient: 2,
	MaximumInterval:    5 * time.Minute,
	MaximumAttempts:    6,
}

func shortOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{StartToCloseTimeout: 2 * time.Minute, RetryPolicy: retry}
}

// buildOptions: the buildx step has its own BUILD_TIMEOUT (at most 25 min,
// non-retryable), so StartToClose only catches other stalls. ScheduleToClose
// caps a build that keeps failing or stalling at 45 min in total (STAFF-2).
func buildOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Minute, ScheduleToCloseTimeout: 45 * time.Minute,
		HeartbeatTimeout: time.Minute, RetryPolicy: retry}
}

// claimDeployOptions: a busy service is a retryable ServiceBusy error, retried
// every 5 s (retries add no history events) for up to 30 minutes. If that
// expires the run fails and the row becomes failed, which is accurate: it never ran.
func claimDeployOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second, ScheduleToCloseTimeout: 30 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: 5 * time.Second, BackoffCoefficient: 1},
	}
}

// runOptions: RunContainer pulls an image and starts a container, and
// heartbeats through keepAlive, so it gets its own timeouts and 3 attempts.
func runOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Minute, HeartbeatTimeout: time.Minute,
		// A cancel must not return before docker run ended, or cleanup could
		// run first and miss the container the run is about to create.
		WaitForCancellation: true,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: 10 * time.Second, BackoffCoefficient: 2, MaximumInterval: 5 * time.Minute, MaximumAttempts: 3,
		},
	}
}

// routeOptions: SwitchRoute is one call with no heartbeat. Waiting for a
// cancel makes the workflow see its real outcome before any cleanup runs.
func routeOptions() workflow.ActivityOptions {
	o := shortOptions()
	o.WaitForCancellation = true
	return o
}

// commitOptions: MarkDeployed is the commit point. Once the route switched (or
// the managed container is healthy) it is retried for up to 30 minutes, in a
// context that a cancel does not reach, so a Postgres blip does not orphan the
// container.
func commitOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute, ScheduleToCloseTimeout: 30 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: 5 * time.Second, BackoffCoefficient: 2, MaximumInterval: time.Minute},
	}
}

// preDeployOptions (CTO-6 ruling): one attempt (a pre-deploy command is
// usually a migration and must not be re-run blindly; Railway does not retry
// it either) and StartToClose 15 min (its own image pull plus the 10 min
// command cap RunOnce enforces). PreDeploy heartbeats every 5 s through
// keepAlive, and the worker caps the SDK's heartbeat batching at 5 s
// (worker.Options.MaxHeartbeatThrottleInterval), so a teardown's cancel,
// delivered on a heartbeat, arrives within about 5 s (Verifier OBS-1,
// R2-3). The 60 s HeartbeatTimeout leaves a lost worker failing the step
// within a minute while a slow heartbeat RPC cannot fail a running migration
// (one attempt). A cancel waits for the activity to remove its one-shot
// container.
func preDeployOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 15 * time.Minute, HeartbeatTimeout: time.Minute, WaitForCancellation: true,
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
	}
}

// healthStartToClose is fixed. The probe deadline (HEALTH_TIMEOUT_SECONDS) is
// capped at 600 s in internal/config, so this always exceeds it, with room for
// a first image pull. A constant keeps workflow code free of mutable state.
const healthStartToClose = 12 * time.Minute

// healthOptions allows one attempt: an unhealthy container fails the deploy
// and the previous deployment keeps serving.
func healthOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: healthStartToClose, HeartbeatTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
	}
}

// stage records how far a deploy got, so cleanup never undoes live traffic.
//
// routeAttempted is set BEFORE SwitchRoute: an error or cancel there does not
// prove nginx was untouched (file written, reload failed; or a timeout after
// the reload). routeSwitched is set only after SwitchRoute succeeded.
//
// preDeployStarted is set before PreDeploy is scheduled: when the worker
// running it dies, the one-shot container outlives it, so the failure cleanup
// removes it too (fix round 1, STAFF-2/SEC-3).
type stage struct{ preDeployStarted, routeAttempted, routeSwitched, committing, deployed bool }

// DeployWorkflow builds (if needed) and runs one deployment. Its ID is
// DeployWorkflowID(deploymentID), so starting it twice is harmless.
func DeployWorkflow(ctx workflow.Context, deploymentID string) error {
	var a *Activities
	short := workflow.WithActivityOptions(ctx, shortOptions())

	var job store.Job
	if err := workflow.ExecuteActivity(short, a.LoadJob, deploymentID).Get(ctx, &job); err != nil {
		// Nothing starts this deployment again, so it must not stay queued.
		cleanup, _ := workflow.NewDisconnectedContext(ctx)
		cleanup = workflow.WithActivityOptions(cleanup, shortOptions())
		if cerr := workflow.ExecuteActivity(cleanup, a.MarkFailed, deploymentID).Get(cleanup, nil); cerr != nil {
			workflow.GetLogger(ctx).Warn("MarkFailed failed", "deploymentId", deploymentID, "err", cerr)
		}
		return err
	}
	if job.Status != store.StatusQueued {
		return nil // already handled by an earlier run or by the Node worker
	}
	job.RepoURL = nil // may embed a token; never pass it to another activity

	st, err := deploy(ctx, job)
	if err == nil {
		return nil
	}
	// Every warning names the deployment and service, and carries the error.
	warn := func(msg string, err error) {
		workflow.GetLogger(ctx).Warn(msg, "deploymentId", deploymentID, "serviceId", job.ServiceID, "err", err)
	}
	if st.deployed {
		// The deployment is live. Keep it, fail the run so it shows in the UI.
		warn("post-deploy step failed; deployment kept", err)
		return err
	}
	cleanup, _ := workflow.NewDisconnectedContext(ctx)
	cleanup = workflow.WithActivityOptions(cleanup, shortOptions())
	// markFailed records the failure even if the workflow is being cancelled.
	// It never overwrites a deployed row.
	markFailed := func() {
		if cerr := workflow.ExecuteActivity(cleanup, a.MarkFailed, deploymentID).Get(cleanup, nil); cerr != nil {
			warn("MarkFailed failed", cerr)
		}
	}
	switch {
	case st.routeSwitched || st.committing:
		// The new container is serving, or MarkDeployed may have recorded it
		// (failure path 3): keep it. The Plan 3 reconciler cleans up.
		markFailed()
	case st.routeAttempted:
		// Route state unknown. The row stays deploying (it holds the
		// ClaimDeploy lock) until the route is settled, so a queued deployment
		// of the service cannot switch it and have our revert clobber it.
		// Remove the container only once the revert succeeded; if it failed,
		// keep it (it may be serving) for the Plan 3 reconciler. MarkFailed
		// runs last whatever happened above.
		rev := RevertInput{ServiceID: job.ServiceID, DeploymentID: deploymentID}
		if cerr := workflow.ExecuteActivity(cleanup, a.RevertRoute, rev).Get(cleanup, nil); cerr != nil {
			warn("RevertRoute failed; container kept", cerr)
		} else if cerr := workflow.ExecuteActivity(cleanup, a.RemoveContainer, ContainerName(deploymentID)).Get(cleanup, nil); cerr != nil {
			warn("RemoveContainer failed", cerr)
		}
		markFailed()
	default:
		markFailed()
		if st.preDeployStarted {
			if cerr := workflow.ExecuteActivity(cleanup, a.RemoveContainer, PreDeployContainerName(deploymentID)).Get(cleanup, nil); cerr != nil {
				warn("RemoveContainer (pre-deploy) failed", cerr)
			}
		}
		if cerr := workflow.ExecuteActivity(cleanup, a.RemoveContainer, ContainerName(deploymentID)).Get(cleanup, nil); cerr != nil {
			warn("RemoveContainer failed", cerr)
		}
	}
	return err
}

func deploy(ctx workflow.Context, job store.Job) (stage, error) {
	var a *Activities
	var st stage
	short := workflow.WithActivityOptions(ctx, shortOptions())
	managed := store.IsManaged(job.ServiceType)

	claim := func(from, to string) (bool, error) {
		var won bool
		err := workflow.ExecuteActivity(short, a.Claim, ClaimInput{DeploymentID: job.DeploymentID, From: from, To: to}).Get(ctx, &won)
		return won, err
	}

	if !managed && job.Image == nil {
		if won, err := claim(store.StatusQueued, store.StatusBuilding); err != nil || !won {
			return st, err
		}
		var err error
		if job.ServiceType == store.TypeImage &&
			workflow.GetVersion(ctx, "image-service", workflow.DefaultVersion, imageServiceVersion) >= imageServiceVersion {
			// Plan 4 P2-7: a public image is pulled (and pinned), not built.
			job, err = pullStep(ctx, job)
		} else {
			job, err = buildStep(ctx, job)
		}
		if err != nil {
			return st, err
		}
	}
	var deployWon bool
	claimCtx := workflow.WithActivityOptions(ctx, claimDeployOptions())
	if err := workflow.ExecuteActivity(claimCtx, a.ClaimDeploy, job.DeploymentID).Get(ctx, &deployWon); err != nil || !deployWon {
		return st, err
	}

	var network string
	if err := workflow.ExecuteActivity(short, a.EnsureNetwork, job.ProjectID).Get(ctx, &network); err != nil {
		return st, err
	}
	deploySettings := workflow.GetVersion(ctx, "predeploy", workflow.DefaultVersion, preDeployVersion) >= preDeployVersion
	var volume string
	if managed {
		if err := workflow.ExecuteActivity(short, a.EnsureCredentials, job).Get(ctx, nil); err != nil {
			return st, err
		}
		if err := workflow.ExecuteActivity(short, a.EnsureVolume, job).Get(ctx, &volume); err != nil {
			return st, err
		}
		// Two database processes must never share a data directory.
		retire := RetireInput{ServiceID: job.ServiceID, KeepDeploymentID: job.DeploymentID}
		if err := workflow.ExecuteActivity(short, a.RetirePrevious, retire).Get(ctx, nil); err != nil {
			return st, err
		}
	}

	if deploySettings && !managed && job.Settings.PreDeployCommand != nil {
		// Nothing was switched yet: a failure here leaves the previous
		// deployment serving and goes through the default cleanup branch.
		pre := workflow.WithActivityOptions(ctx, preDeployOptions())
		st.preDeployStarted = true
		if err := workflow.ExecuteActivity(pre, a.PreDeploy, PreDeployInput{Job: job, Network: network}).Get(ctx, nil); err != nil {
			return st, err
		}
	}

	var run RunResult
	runCtx := workflow.WithActivityOptions(ctx, runOptions())
	if err := workflow.ExecuteActivity(runCtx, a.RunContainer, RunInput{Job: job, Network: network, Volume: volume}).Get(ctx, &run); err != nil {
		return st, err
	}
	port, err := waitHealthy(ctx, job, network, run, deploySettings)
	if err != nil {
		return st, err
	}

	var runtimeURL *string
	if !managed {
		var url string
		route := RouteInput{ServiceID: job.ServiceID, ContainerName: run.ContainerName, Port: port}
		st.routeAttempted = true
		if err := workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, routeOptions()), a.SwitchRoute, route).Get(ctx, &url); err != nil {
			return st, err
		}
		st.routeSwitched = true
		runtimeURL = &url
	}
	var volumePath *string
	if volume != "" {
		volumePath = &volume
	}
	deployed := DeployedInput{
		DeploymentID: job.DeploymentID, ContainerID: run.ContainerID, HostPort: run.HostPort,
		ContainerPort: port, RuntimeURL: runtimeURL, VolumePath: volumePath,
	}
	st.committing = true
	commit, _ := workflow.NewDisconnectedContext(ctx)
	commit = workflow.WithActivityOptions(commit, commitOptions())
	if err := workflow.ExecuteActivity(commit, a.MarkDeployed, deployed).Get(commit, nil); err != nil {
		return st, err
	}
	st.deployed = true

	// The row is deployed and the route is live: a cancel must not orphan the
	// previous container or skip the log stream. Same disconnected context as
	// the commit; both steps are idempotent.
	post, _ := workflow.NewDisconnectedContext(ctx)
	post = workflow.WithActivityOptions(post, shortOptions())
	if !managed {
		retire := RetireInput{ServiceID: job.ServiceID, KeepDeploymentID: job.DeploymentID}
		if err := workflow.ExecuteActivity(post, a.RetirePrevious, retire).Get(post, nil); err != nil {
			return st, fmt.Errorf("post-deploy %s: %w", "retire", err)
		}
	}
	stream := StreamInput{DeploymentID: job.DeploymentID, ContainerID: run.ContainerID}
	if err := workflow.ExecuteActivity(post, a.StartLogStream, stream).Get(post, nil); err != nil {
		return st, fmt.Errorf("post-deploy %s: %w", "logs", err)
	}
	return st, nil
}

// portDiscoveryVersion is the "port-discovery" change (Plan 4 Task 9):
// WaitHealthy returns a WaitResult, and the port in it (the container port,
// or the one the app was found listening on) is the one SwitchRoute and
// MarkDeployed use. RevertRoute re-points nginx from the stored port, so the
// stored port must be the one that answered.
const portDiscoveryVersion workflow.Version = 1

// preDeployVersion is the "predeploy" change (Plan 4 Task 10): PreDeploy runs
// before RunContainer when the job's settings have a pre-deploy command, and
// WaitInput carries the service's healthcheckPath and healthcheckTimeout. The
// restart policy needs no version: RunContainer reads it from the job inside
// the activity.
const preDeployVersion workflow.Version = 1

// waitHealthy runs WaitHealthy and returns the port to route to.
// deploySettings (the "predeploy" version) adds the service's health check
// path and timeout (non-managed services only).
func waitHealthy(ctx workflow.Context, job store.Job, network string, run RunResult, deploySettings bool) (int, error) {
	var a *Activities
	health := workflow.WithActivityOptions(ctx, healthOptions())
	wait := WaitInput{Network: network, Host: run.ContainerName, Port: run.ContainerPort}
	if workflow.GetVersion(ctx, "port-discovery", workflow.DefaultVersion, portDiscoveryVersion) == workflow.DefaultVersion {
		// A history from before Task 9: no discovery, the result is unused.
		return run.ContainerPort, workflow.ExecuteActivity(health, a.WaitHealthy, wait).Get(ctx, nil)
	}
	// Only app and image services without an explicit target port: the owner
	// who set a target port asked for that port, legacy types keep EXPOSE and
	// managed databases have a fixed port.
	wait.Discover = !store.IsManaged(job.ServiceType) && !store.IsLegacyBuildType(job.ServiceType) && job.Settings.TargetPort == nil
	wait.DeploymentID, wait.ServiceID = job.DeploymentID, job.ServiceID
	if store.IsManaged(job.ServiceType) {
		wait.ServiceType = job.ServiceType // the ready command (Plan 4 P2-4)
	}
	if deploySettings && !store.IsManaged(job.ServiceType) {
		if p := job.Settings.HealthcheckPath; p != nil {
			wait.Path = *p
		}
		if t := job.Settings.HealthcheckTimeout; t != nil && *t > 0 {
			wait.Timeout = time.Duration(*t) * time.Second // the activity caps it at 600 s
		}
	}
	var res WaitResult
	if err := workflow.ExecuteActivity(health, a.WaitHealthy, wait).Get(ctx, &res); err != nil {
		return 0, err
	}
	if res.Port < 1 || res.Port > 65535 {
		// A result from a WaitHealthy that predates WaitResult (an activity
		// that ran on an old worker during the upgrade) has no payload: the
		// SDK's FromPayloads(nil) leaves res zero
		// (TestDeployOldWorkerWaitHealthyFallsBack). A zero port also lands here.
		return run.ContainerPort, nil
	}
	if !wait.Discover && res.Port != run.ContainerPort {
		return 0, temporal.NewNonRetryableApplicationError("health check answered on an unexpected port", "BadWaitResult", nil)
	}
	return res.Port, nil
}

// buildInfoVersion is the "build-info" change (Plan 4 Task 5): BuildImage
// returns a BuildOutput instead of the image string, MarkBuilt stores the
// builder and the build info, and the build's providers and effective
// settings replace the job's (they are known only after Detect).
const buildInfoVersion workflow.Version = 1

// buildStep runs BuildImage and MarkBuilt and returns the job with its image
// (and, from buildInfoVersion on, its providers and effective settings) set.
func buildStep(ctx workflow.Context, job store.Job) (store.Job, error) {
	var a *Activities
	short := workflow.WithActivityOptions(ctx, shortOptions())
	buildCtx := workflow.WithActivityOptions(ctx, buildOptions())
	in := BuildInput{DeploymentID: job.DeploymentID, ServiceName: job.ServiceName, Slug: job.Slug}

	if workflow.GetVersion(ctx, "build-info", workflow.DefaultVersion, buildInfoVersion) == workflow.DefaultVersion {
		// A history from before Task 5. Its BuildImage result is the image
		// string, unless the activity ran on an upgraded worker (an old run
		// whose build was retried after the upgrade): then it is a
		// BuildOutput, and only its image is used, as before.
		var res legacyBuildResult
		if err := workflow.ExecuteActivity(buildCtx, a.BuildImage, in).Get(ctx, &res); err != nil {
			return job, err
		}
		image := res.Image
		if image == "" {
			return job, temporal.NewNonRetryableApplicationError("build result has no image", "BadBuildResult", nil)
		}
		if err := workflow.ExecuteActivity(short, a.MarkBuilt, MarkBuiltInput{DeploymentID: job.DeploymentID, Image: image}).Get(ctx, nil); err != nil {
			return job, err
		}
		job.Image = &image
		return job, nil
	}

	var out BuildOutput
	if err := workflow.ExecuteActivity(buildCtx, a.BuildImage, in).Get(ctx, &out); err != nil {
		return job, err
	}
	built := MarkBuiltInput{DeploymentID: job.DeploymentID, Image: out.Image, Builder: out.Builder, Info: out.Info,
		BuiltCommitSha: out.CommitSha}
	if err := workflow.ExecuteActivity(short, a.MarkBuilt, built).Get(ctx, nil); err != nil {
		return job, err
	}
	job.Image = &out.Image
	job.Providers = out.Providers
	if job.Providers == nil {
		job.Providers = []string{}
	}
	job.Settings = out.Settings
	// Plan 4 P2-2: the checked-out commit (INFRAPILOT_GIT_COMMIT_SHA). Data
	// from the activity result only: no new command, so no GetVersion; an
	// older result has none and the field stays "".
	job.GitCommitSha = out.CommitSha
	return job, nil
}

// legacyBuildResult is a pre-Task 5 BuildImage result: a JSON string, or a
// BuildOutput object when the activity ran on an upgraded worker. The data
// converter calls UnmarshalJSON; workflow code only reads Image.
type legacyBuildResult struct{ Image string }

func (r *legacyBuildResult) UnmarshalJSON(b []byte) error {
	var image string
	if err := json.Unmarshal(b, &image); err == nil {
		r.Image = image
		return nil
	}
	var out BuildOutput
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}
	r.Image = out.Image
	return nil
}
