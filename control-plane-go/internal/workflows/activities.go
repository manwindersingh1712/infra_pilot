package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
	"infrapilot/internal/worker/build"
)

// ContainerRuntime is implemented by runtime.Docker.
type ContainerRuntime interface {
	// Pull pulls a worker-chosen image (built, managed, probe).
	Pull(ctx context.Context, image string) error
	// PullTenant pulls an image service's image with no credentials (Plan 4
	// P2-7 fix round, SEC-1/SEC-2).
	PullTenant(ctx context.Context, image string) error
	// CheckRegistryProtected is nil when the internal registry refuses an
	// anonymous request (runtime.ErrRegistryOpen when it serves it).
	CheckRegistryProtected(ctx context.Context) error
	// RepoDigests lists the local image's "<name>@sha256:<hex>" digests
	// (Plan 4 P2-7 pins an image service's deployment to one).
	RepoDigests(ctx context.Context, image string) ([]string, error)
	DetectContainerPort(ctx context.Context, image string) (int, error)
	// ExposedPorts lists the image's EXPOSEd ports, sorted, without duplicates.
	ExposedPorts(ctx context.Context, image string) ([]int, error)
	Run(ctx context.Context, spec runtime.RunSpec) (string, error)
	Remove(ctx context.Context, name string) error
	// RemoveWithVolumes also removes the container's anonymous volumes
	// (image services, SEC-3).
	RemoveWithVolumes(ctx context.Context, name string) error
	EnsureNetwork(ctx context.Context, name string) error
	VolumeExists(ctx context.Context, name string) bool
	CreateVolume(ctx context.Context, name string) error
	CopyIntoVolume(ctx context.Context, hostDir, volume string) error
	Probe(ctx context.Context, network, host string, port int) error
	// HTTPProbe checks that http://host:port<path> answers 2xx (Plan 4 Task 10).
	HTTPProbe(ctx context.Context, network, host string, port int, path string) error
	// RunOnce runs a one-shot container to completion and returns its exit
	// code; its output goes to out (Plan 4 Task 10, the pre-deploy command).
	RunOnce(ctx context.Context, spec runtime.RunSpec, cmd []string, timeout time.Duration, out io.Writer) (int, error)
	// ListeningPorts lists what the container listens on: reachable ports and,
	// apart, loopback-only sockets (Plan 4 Task 9).
	ListeningPorts(ctx context.Context, containerName string) (runtime.Listening, error)
	// State reports whether the container exists, runs, is restarting, and
	// its restart count (Plan 4 Task 9).
	State(ctx context.Context, name string) (runtime.ContainerState, error)
	// RemoveVolume deletes a named volume; a missing volume is not an error.
	RemoveVolume(ctx context.Context, name string) error
	// ReleaseAlias drops alias from every container on network that does not
	// belong to keepServiceID, keeping its other aliases, and returns the
	// containers it changed (Plan 4 P2-3, SEC-2).
	ReleaseAlias(ctx context.Context, network, alias, keepServiceID string) ([]string, error)
	// Exec runs cmd in the running container (docker exec, no shell on the
	// host) and reports whether it exited 0 (Plan 4 P2-4, ready commands).
	Exec(ctx context.Context, container string, cmd []string) error
	// RemoveServiceContainers removes every container labelled with the service id.
	RemoveServiceContainers(ctx context.Context, serviceID string) error
	// RemoveServiceContainersWithVolumes is the same with their anonymous
	// volumes (image services, SEC-3).
	RemoveServiceContainersWithVolumes(ctx context.Context, serviceID string) error
	// UsedPorts always returns a usable (possibly empty) map; a non-nil error
	// means the docker scan failed and the map may be incomplete.
	UsedPorts(ctx context.Context) (map[int]bool, error)
}

// Router is implemented by runtime.Nginx.
type Router interface {
	UpsertRoute(ctx context.Context, serviceID, containerName string, containerPort int) error
	// RemoveRoute is idempotent.
	RemoveRoute(ctx context.Context, serviceID string) error
	RuntimeURL(serviceID string) string
}

// ImageBuilder is implemented by build.Builder.
type ImageBuilder interface {
	BuildAndPush(ctx context.Context, s build.Spec) (build.BuildResult, error)
}

// RepoDetector is implemented by build.Builder: the detect preview's clone
// and Detect (Plan 4 Task 11).
type RepoDetector interface {
	DetectRepo(ctx context.Context, s build.RepoSpec) (build.DetectResult, error)
}

// LogStarter is implemented by *runtime.Streamer.
type LogStarter interface {
	Start(deploymentID, containerID string)
	// Tail copies the container's last output into the deployment's log and
	// returns how many lines it had.
	Tail(ctx context.Context, deploymentID, containerID string) (int, error)
}

// WorkflowController is the part of the Temporal client TeardownWorkflow uses
// to stop a service's in-flight deploy workflows. client.Client satisfies it.
type WorkflowController interface {
	CancelWorkflow(ctx context.Context, workflowID, runID string) error
	DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
}

type ActivityConfig struct {
	// CancelPollInterval (default 1s) and CancelWaitTimeout (default 3m) bound
	// how long teardown waits for cancelled deploy workflows to close.
	CancelPollInterval time.Duration
	CancelWaitTimeout  time.Duration

	RegistryHost         string
	BuildWorkdir         string
	DefaultContainerPort int // legacy types without EXPOSE; app/image use DefaultAppPort
	PortStart, PortEnd   int
	ExposeManagedPorts   bool
	LegacyVolumeRoot     string
	HealthTimeout        time.Duration
	HealthInterval       time.Duration // default 2s
	// DiscoverAfter is how long the expected port must fail before WaitHealthy
	// looks for the port the app really listens on (default 10s; Task 9).
	DiscoverAfter time.Duration
	// PreDeployTimeout caps the pre-deploy command (default and maximum
	// 10 min, inside preDeployOptions' 15 min; Plan 4 Task 10).
	PreDeployTimeout time.Duration
	// PreDeployPullBackoff is the wait unit between PreDeploy's pull
	// attempts (default 5 s; tests shorten it).
	PreDeployPullBackoff time.Duration
}

type Activities struct {
	Store   *store.Store
	Secrets *secrets.Box
	Docker  ContainerRuntime
	Router  Router
	Builder ImageBuilder
	// Detector runs the detect preview (Plan 4 Task 11); build.Builder.
	Detector RepoDetector
	Logs     LogStarter
	// Temporal cancels deploy workflows during teardown.
	Temporal WorkflowController
	Metrics  *metrics.Worker // may be nil
	Log      *slog.Logger
	Cfg      ActivityConfig
	// BuildLogs receives the tenant-visible build log (Plan 4 Task 7;
	// *logs.Redis in the worker, always wired). nil writes nothing (tests).
	BuildLogs runtime.LogSink
	// BuildLogsFull (BUILD_LOGS) shows the full build output; false is
	// summary mode: only Infra Pilot's own [info]/[hint]/[error] lines
	// (Task 7 ruling 2).
	BuildLogsFull bool
	// Resolver resolves an image service's registry host before every pull
	// (Plan 4 P2-7, SEC-5); nil means net.DefaultResolver.
	Resolver gitsrc.Resolver
}

type ClaimInput struct{ DeploymentID, From, To string }

// MarkBuiltInput: Builder ("dockerfile", "railpack", or "" for a legacy
// build) and Info (the public build info JSON, nil for a legacy build) came
// with Plan 4 Task 5; an older history's input has neither (stored as NULL).
type MarkBuiltInput struct {
	DeploymentID, Image string
	Builder             string
	Info                json.RawMessage `json:",omitempty"` // nil stays nil through history
	// BuiltCommitSha is BuildOutput.CommitSha, stored on the deployment
	// (PROD-3, migration 00007). Activity input data only: no workflow version.
	BuiltCommitSha string `json:",omitempty"`
}

// BuildOutput is BuildImage's result (Plan 4 Task 5; before it, a bare image
// string, see deploy()'s "build-info" version). Info holds only the public,
// scrubbed DetectResult (no env values, no worker paths). Providers and
// Settings travel to the deploy phase through it: the job is loaded before
// the build, so its providers are [] and its settings hold the dashboard
// values only (Task 1 STAFF-1; decisions 2026-12-29). Settings carry the
// owner's commands, so they sit in Temporal history.
type BuildOutput struct {
	Image     string
	Builder   string
	Info      json.RawMessage `json:",omitempty"` // nil (legacy build) stays nil through history
	Providers []string
	Settings  store.ServiceSettings
	// CommitSha is the commit the build checked out (Plan 4 P2-2,
	// INFRAPILOT_GIT_COMMIT_SHA); "" from an older worker or a fake.
	CommitSha string `json:",omitempty"`
}

// BuildInput names the deployment to build, never its repo URL (it may embed
// a token: BuildImage reads it from the store, not from workflow history).
// ServiceName and Slug are the
// ones the deploy loaded at its start (LoadJob), so the build's system
// variables agree with the container's alias and variables when the service
// is renamed mid-deploy (Plan 4 P2-3, P2-2 STAFF-3). A history recorded
// before P2-3 sends neither; the build then reads them from the store.
type BuildInput struct {
	DeploymentID string
	ServiceName  string `json:",omitempty"`
	Slug         string `json:",omitempty"`
}
type RunInput struct {
	Job     store.Job
	Network string
	Volume  string // managed DBs only
}
type RunResult struct {
	ContainerID   string
	ContainerName string
	ContainerPort int
	HostPort      *int
}

// WaitInput: Discover, DeploymentID and ServiceID came with Plan 4 Task 9
// ("port-discovery"); an older history's input has none of them, so it waits
// on Port only, as before.
type WaitInput struct {
	Network string
	Host    string
	Port    int
	// Discover allows listening-port discovery: app and image services
	// without an explicit target port only.
	Discover     bool   `json:",omitempty"`
	DeploymentID string `json:",omitempty"` // records the discovery warning
	ServiceID    string `json:",omitempty"` // log lines only
	// Path and Timeout came with Plan 4 Task 10 ("predeploy"): the service's
	// healthcheckPath (an HTTP probe that wants a 2xx; "" is the TCP probe)
	// and healthcheckTimeout (0 is HEALTH_TIMEOUT_SECONDS; never above
	// maxHealthTimeout).
	Path    string        `json:",omitempty"`
	Timeout time.Duration `json:",omitempty"`
	// ServiceType is set for managed databases (Plan 4 P2-4): after the TCP
	// probe answers, WaitHealthy runs Managed[ServiceType].ReadyCmd, when the
	// image has one. An activity input only: no workflow version.
	ServiceType string `json:",omitempty"`
}

// PreDeployInput is PreDeploy's input (Plan 4 Task 10). The command is read
// from Job.Settings; the env is decrypted inside the activity.
type PreDeployInput struct {
	Job     store.Job
	Network string
}

// WaitResult is WaitHealthy's result from the "port-discovery" version on:
// the port that answered (Port, or the discovered one) and, when it is not
// Port, the warning recorded on the deployment (ports and fixed words only).
// Warning is informational: the activity already stored it, and the workflow
// does not read it (it shows in history).
type WaitResult struct {
	Port    int
	Warning string `json:",omitempty"`
}
type RouteInput struct {
	ServiceID     string
	ContainerName string
	Port          int
}
type RevertInput struct{ ServiceID, DeploymentID string }
type RetireInput struct{ ServiceID, KeepDeploymentID string }
type DeployedInput struct {
	DeploymentID  string
	ContainerID   string
	HostPort      *int
	ContainerPort int
	RuntimeURL    *string
	VolumePath    *string
}
type StreamInput struct{ DeploymentID, ContainerID string }

func notFound(what string, err error) error {
	return temporal.NewNonRetryableApplicationError(what+" not found", "NotFound", err)
}

func (a *Activities) LoadJob(ctx context.Context, deploymentID string) (store.Job, error) {
	job, err := a.Store.GetJob(ctx, deploymentID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Job{}, notFound("deployment", err)
	}
	// RepoURL may embed a token; it must never enter workflow history.
	// BuildImage reads it from the store.
	job.RepoURL = nil
	// Node-era rows and direct store writes are not normalized; a run with
	// no build (managed, image) uses these settings as they are.
	svcconfig.Normalize(&job.Settings)
	return job, err
}

// Claim moves the row from one status to the next. The workflow ID is unique
// per deployment (REJECT_DUPLICATE), so a row already in the target status is
// this workflow's own retry after a lost result: that is a win, not a loss.
func (a *Activities) Claim(ctx context.Context, in ClaimInput) (bool, error) {
	won, err := a.Store.ClaimDeployment(ctx, in.DeploymentID, in.From, in.To)
	if err != nil || won {
		return won, err
	}
	d, err := a.Store.GetDeployment(ctx, in.DeploymentID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return d.Status == in.To, nil
}

// ClaimDeploy is the service-scoped queued -> deploying claim. While another
// deployment of the service is deploying it returns a retryable ServiceBusy
// error, so the workflow waits (the row stays queued) instead of two deploys of
// one service replacing each other's container and route at the same time.
func (a *Activities) ClaimDeploy(ctx context.Context, deploymentID string) (bool, error) {
	res, err := a.Store.ClaimDeploy(ctx, deploymentID)
	if err != nil {
		return false, err
	}
	if res == store.ClaimBusy {
		return false, temporal.NewApplicationError("service busy", "ServiceBusy")
	}
	return res == store.ClaimWon, nil
}

func (a *Activities) BuildImage(ctx context.Context, in BuildInput) (BuildOutput, error) {
	job, err := a.Store.GetJob(ctx, in.DeploymentID)
	if errors.Is(err, store.ErrNotFound) {
		return BuildOutput{}, notFound("deployment", err)
	}
	if err != nil {
		return BuildOutput{}, err
	}
	if in.Slug != "" {
		job.ServiceName, job.Slug = in.ServiceName, in.Slug
	}
	if job.RepoURL == nil || *job.RepoURL == "" {
		return BuildOutput{}, temporal.NewNonRetryableApplicationError("repoUrl_required_for_build", "MissingRepo", nil)
	}
	svcconfig.Normalize(&job.Settings)
	var env map[string]string
	var refScrub []string
	// A removed JS type (nodejs, nextjs, react) gets no variables: its build
	// fails at once with builder_removed (Plan 4 Task 13 step 5).
	if !build.RemovedBuildType(job.ServiceType) {
		// Plaintext stays in this activity: Detect only scrubs these values
		// from its output (Task 6 passes them to the build as secrets).
		// References are resolved here (P2-6); the parts they resolved to
		// are scrubbed too (STAFF-2 (a)).
		if env, refScrub, err = a.deployEnv(ctx, job); err != nil {
			return BuildOutput{}, err
		}
	}
	// The builder this build runs on: its project's, or its own once anyone
	// was ever given member access to this service alone (its build epoch,
	// which the database raises with every change of those people and never
	// lowers; a viewer's grant does not count). Read in
	// this attempt, never an activity input: a grant changed since the
	// deploy was queued counts, and one that ended does not bring the
	// service back beside the project.
	workspaceID, epoch, err := a.Store.BuildScope(ctx, job.ServiceID)
	if err != nil {
		return BuildOutput{}, err
	}
	scope := build.BuilderScope(job.ProjectID, job.ServiceID, epoch)
	stop := keepAlive(ctx, 20*time.Second, "building")
	defer stop()

	// Task 7: one build log sink per attempt. Close (deferred) flushes it
	// after the [error] lines below. Only BuildAndPush's output and its
	// mapped error reach it: never this activity's own errors (store,
	// decryption), never a worker log line (Task 6a SEC-R2-3).
	//
	// Summary mode (BuildLogsFull false: every non-development worker, Task 7
	// ruling 2): only Infra Pilot's own [info]/[hint]/[error] lines.
	info := activity.GetInfo(ctx)
	attempt, maxAttempts := info.Attempt, int32(0)
	if info.RetryPolicy != nil {
		maxAttempts = info.RetryPolicy.MaximumAttempts
	}
	var sink build.LogSink = build.NopSink{}
	summary := !a.BuildLogsFull
	if a.BuildLogs != nil {
		scrub := append(buildLogScrub(*job.RepoURL, env), refScrub...)
		// Exactly one sink: each starts its drain goroutine (STAFF-R2-1).
		var rs *build.RedisSink
		if summary {
			rs = build.NewSummarySink(a.BuildLogs, job.DeploymentID, scrub)
		} else {
			rs = build.NewRedisSink(a.BuildLogs, job.DeploymentID, scrub)
		}
		defer rs.Close()
		sink = rs
	}
	if line := attemptLine(attempt, maxAttempts); line != "" {
		sink.Notice(build.SourceBuild, line, false)
	}
	if summary {
		sink.Notice(build.SourceBuild, "[info] "+msgSummaryMode, false)
	}

	start := time.Now()
	image := a.Cfg.RegistryHost + "/" + job.ServiceID + ":" + job.CommitSha
	res, err := a.Builder.BuildAndPush(ctx, build.Spec{
		RepoURL: *job.RepoURL, Branch: job.Branch, CommitSha: job.CommitSha, ImageTag: image,
		WorkDir: filepath.Join(a.Cfg.BuildWorkdir, job.DeploymentID), ServiceType: job.ServiceType,
		ServiceID: job.ServiceID, DeploymentID: job.DeploymentID, Settings: job.Settings, BuildEnv: env,
		// Plan 4 P2-2: the system variables, apart from the owner's (not
		// scrubbed, not in the secrets-hash); the builder adds the commit it
		// checked out under VarGitCommitSha.
		SystemEnv: a.systemVars(ctx, job), CommitShaEnv: VarGitCommitSha, ScrubValues: refScrub,
		Log: sink, BuilderScope: scope, BuilderWorkspace: workspaceID,
		// Plan 5: from this attempt's GetJob, checked for a live installation
		// of the project's owner; never from the workflow's job.
		GithubInstallationID: job.GithubInstallationID, GithubRepoID: job.GithubRepoID,
	})
	if err != nil {
		mapped := buildError(err, attempt)
		// A cancelled build (teardown) is not a failure to explain.
		if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			last := isNonRetryableErr(mapped) || (maxAttempts > 0 && attempt >= maxAttempts)
			for _, line := range failureLines(err, mapped, summary, last) {
				sink.Notice(build.SourceBuild, "[error] "+line.Text, line.Raw)
			}
		}
		return BuildOutput{}, mapped
	}
	a.Metrics.ObserveBuild(time.Since(start))
	if res.RepoURL != "" {
		a.storeRenamedRepo(ctx, job, res.RepoURL)
	}

	out := BuildOutput{Image: image, Providers: []string{}, Settings: job.Settings, CommitSha: res.CommitSha}
	if d := res.Detect; d.Builder != "" {
		if summary {
			// Task 11 (ruling 2): outside full build logs buildInfo.hints
			// keeps Infra Pilot's own hints only (filtered in the stored form).
			d = d.WithoutRawHints()
		}
		info, err := d.BuildInfo()
		if err != nil {
			return BuildOutput{}, temporal.NewNonRetryableApplicationError(err.Error(), "BuildInfo", nil)
		}
		out.Builder, out.Info, out.Settings = d.Builder, info, d.Effective.Settings
		if d.Providers != nil {
			out.Providers = d.Providers
		}
	}
	return out, nil
}

// storeRenamedRepo stores a linked repository's current URL (Plan 5, Review
// Focus 5). The image is built already, so a failure is only logged: the next
// build finds the repository by its id again.
func (a *Activities) storeRenamedRepo(ctx context.Context, job store.Job, repoURL string) {
	log := a.Log.With("serviceId", job.ServiceID, "deploymentId", job.DeploymentID,
		"old", gitsrc.RedactURL(*job.RepoURL), "new", gitsrc.RedactURL(repoURL))
	switch updated, err := a.Store.UpdateRepoURLIfUnchanged(ctx, job.ServiceID, *job.RepoURL, repoURL, job.GithubRepoID); {
	case err != nil:
		log.Warn("renamed GitHub repository: the new URL was not stored", "error", err)
	case updated:
		log.Info("renamed GitHub repository: URL updated")
	}
}

// attemptLine starts attempts after the first (ruling 5 / STAFF-1): "[info]
// Attempt N of M" (M from the retry policy, when set); "" on attempt 1.
func attemptLine(attempt, maxAttempts int32) string {
	switch {
	case attempt <= 1:
		return ""
	case maxAttempts > 0:
		return fmt.Sprintf("[info] Attempt %d of %d", attempt, maxAttempts)
	}
	return fmt.Sprintf("[info] Attempt %d", attempt)
}

// isNonRetryableErr reports whether err is a non-retryable application error.
func isNonRetryableErr(err error) bool {
	var appErr *temporal.ApplicationError
	return errors.As(err, &appErr) && appErr.NonRetryable()
}

// buildError maps BuildAndPush's errors. The non-retryable ones carry no
// cause: a wrapped message could carry something from the source. Order
// matters: ErrSymlinkEscape and ErrInvalidRoot wrap gitsrc.ErrInvalid.
//
// attempt is the activity attempt (1-based): a build step killed with exit
// 137 (usually the shared builder's memory cap, so another build may be the
// cause) is retried once, then non-retryable (Task 7 ruling 1). The exit
// code is in the Temporal message only, never in tenant-visible text.
func buildError(err error, attempt int32) error {
	var stepFailed *build.BuildStepFailedError
	if errors.As(err, &stepFailed) {
		if stepFailed.Code == 137 {
			if attempt <= 1 {
				return temporal.NewApplicationError("build_failed: a build step was killed (exit code 137); retrying", "BuildKilled")
			}
			return temporal.NewNonRetryableApplicationError("build_failed: a build step was killed (out of memory?) (exit code 137)", "BuildFailed", nil)
		}
		return temporal.NewNonRetryableApplicationError(fmt.Sprintf("build_failed: a build step exited with an error (exit code %d)", stepFailed.Code), "BuildFailed", nil)
	}
	var df *build.ErrDetectFailed
	var tooLarge *build.RepoTooLargeError
	var unreachable *build.RepoUnreachableError
	var resolveErr *gitsrc.ResolveError
	switch {
	case errors.Is(err, build.ErrBuilderRemoved):
		// Plan 4 Task 13 step 5: the same row fails the same way until it
		// is converted.
		return temporal.NewNonRetryableApplicationError(build.ErrBuilderRemoved.Error(), "BuilderRemoved", nil)
	case errors.Is(err, github.ErrAccessRevoked):
		// Plan 5 (CTO-8): never an anonymous clone, and no retry helps.
		return temporal.NewNonRetryableApplicationError("github_access_revoked: the linked GitHub repository cannot be read", "GithubAccessRevoked", nil)
	case errors.Is(err, github.ErrUnavailable):
		return temporal.NewApplicationError("github_unavailable: GitHub did not answer", "GithubUnavailable")
	case errors.Is(err, build.ErrSymlinkEscape):
		return temporal.NewNonRetryableApplicationError("invalid_build_source: symlink points outside the repository", "InvalidSource", nil)
	case errors.Is(err, build.ErrInvalidRoot):
		msg := "invalid_root_directory"
		var ire *build.InvalidRootError
		if errors.As(err, &ire) && ire.Reason != "" {
			msg += ": " + ire.Reason // Detect's own text: a reason, never the path
		}
		return temporal.NewNonRetryableApplicationError(msg, "InvalidRootDirectory", nil)
	case errors.Is(err, gitsrc.ErrHostForbidden):
		// Task 6a (CTO-4): the repo host is or resolves to a non-public
		// address. Never the address itself (a readable internal probe).
		// A DNS failure (*gitsrc.ResolveError) stays retryable below.
		return temporal.NewNonRetryableApplicationError("repo_host_forbidden: repository host is not allowed", "RepoHostForbidden", nil)
	case errors.As(err, &unreachable):
		// Task 7 (CTO-4): git reached the host, but the repository is
		// missing, private or moved. Fixed text, never git's own words.
		return temporal.NewNonRetryableApplicationError(unreachable.Error(), "RepoUnreachable", nil)
	case errors.As(err, &resolveErr) && resolveErr.NotFound:
		// Task 6a STAFF-2: an authoritative NXDOMAIN does not heal on retry.
		// SERVFAIL and timeouts stay retryable (below).
		return temporal.NewNonRetryableApplicationError("repo_unreachable: "+build.ReasonHostNotFound, "RepoUnreachable", nil)
	case errors.Is(err, gitsrc.ErrInvalid):
		return temporal.NewNonRetryableApplicationError("invalid_build_source", "InvalidSource", nil)
	case errors.As(err, &df):
		// The scrubbed hints, one per line, without the "detect failed:" prefix.
		msg := strings.Join(df.Hints, "\n")
		if msg == "" {
			msg = "detect_failed"
		}
		return temporal.NewNonRetryableApplicationError(msg, "DetectFailed", nil)
	case errors.Is(err, build.ErrWorkerMisconfigured):
		// Another attempt on this worker fails the same way (no frontend or
		// key, a runner without RunEnv); the message says nothing more
		// (tenant-visible).
		return temporal.NewNonRetryableApplicationError("worker_misconfigured", "WorkerMisconfigured", nil)
	case errors.Is(err, build.ErrBuildTimeout):
		// STAFF-2: a hung build would hang again; fail the deployment now.
		// The message names only the step and the limit.
		return temporal.NewNonRetryableApplicationError(err.Error(), "BuildTimeout", nil)
	case errors.As(err, &tooLarge):
		// FS-2: the same source is as large on every retry.
		return temporal.NewNonRetryableApplicationError(tooLarge.Error(), "RepoTooLarge", nil)
	}
	return err // already scrubbed by the builder
}

// Tenant-visible sentences of the [error] lines (Task 5 PROD-2, Task 7
// PROD-1/PROD-4/PROD-5, rulings 1, 4, 5). Fixed text only: never a stderr
// tail, an exit code or a resolver answer. lib/errors.ts (Task 12) uses the
// same sentences.
const (
	msgBuilderRemoved     = "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again. [builder_removed]"
	msgSymlink            = "The repository has a symlink that points outside it; remove or fix the link. [invalid_build_source]"
	msgWorkerMisconfig    = "The build server is misconfigured; this is not a problem with your app. Contact the operator. [worker_misconfigured]"
	msgGithubMisconfig    = "GitHub access on this server is misconfigured; this is not a problem with your repository. [worker_misconfigured]"
	msgGithubRevoked      = "Infra Pilot can no longer read this repository on GitHub. Reconnect it in Settings > Source. [github_access_revoked]"
	msgGithubRetry        = "GitHub did not answer; retrying. [github_unavailable]"
	msgGithubUnavailable  = "GitHub did not answer. Try deploying again in a few minutes. [github_unavailable]"
	msgRepoNotFound       = "Repository not found, or it is private. Check the URL and branch; a private repository must be connected through GitHub. [repo_unreachable]"
	msgRepoRedirect       = "The repository URL redirects (the repository was moved or renamed). Enter its current URL in Settings. [repo_unreachable]"
	msgBranchNotFound     = "Branch not found in the repository. Check the branch name in Settings. [repo_unreachable]"
	msgRepoHost           = "The repository host was not found or is not allowed. Check the repository URL; use a public Git host such as GitHub or GitLab. [repo_unreachable]"
	msgInvalidSource      = "The repository or branch is not valid. Check the repository URL and branch in Settings. [invalid_build_source]"
	msgBuildTimeout       = "The build ran longer than the build time limit and was stopped. [build_timeout]"
	msgBuildStepFailed    = "The build failed: a build step exited with an error. [build_failed]"
	msgBuildStepFailedLog = "The build failed: a build step exited with an error. The [build] lines above show its output. [build_failed]"
	msgBuildKilled        = "The build failed: a build step was killed (out of memory?). [build_failed]"
	msgPushFailed         = "Pushing the image to the registry failed; this is not a problem with your app. [push_failed]"
	msgCloneFailed        = "Cloning the repository failed (network or host error). [clone_failed]"
	msgBuildServer        = "The build failed on the build server. [build_failed]"
	msgDetectFailed       = "Railpack could not create a build plan for this app. [detect_failed]"
	msgSummaryMode        = "Build output is turned off on this server; only hints and the failure reason are shown."
	tagDetectFailed       = " [detect_failed]"
	retrying              = " Retrying."
)

// failureLines are the [error] lines of a failed build attempt, each with
// its origin (raw lines are dropped by a summary sink). summary: the sink
// shows no tool output (BUILD_LOGS off). last: no retry follows (the mapped
// error is non-retryable, or this was the last attempt); otherwise the line
// ends with " Retrying.".
func failureLines(err, mapped error, summary, last bool) []build.Hint {
	var df *build.ErrDetectFailed
	var ire *build.InvalidRootError
	var ru *build.RepoUnreachableError
	var re *gitsrc.ResolveError
	var bs *build.BuildStepFailedError
	var tl *build.RepoTooLargeError
	one := func(msg string) []build.Hint {
		if !last {
			msg += retrying
		}
		return []build.Hint{{Text: msg}}
	}
	switch {
	case errors.Is(err, build.ErrBuilderRemoved):
		return one(msgBuilderRemoved)
	case errors.Is(err, github.ErrAccessRevoked):
		return one(msgGithubRevoked)
	case errors.Is(err, github.ErrUnavailable):
		if last {
			return one(msgGithubUnavailable)
		}
		return []build.Hint{{Text: msgGithubRetry}} // says it retries itself
	case errors.Is(err, build.ErrGitHubMisconfigured): // before ErrWorkerMisconfigured, which it wraps
		return one(msgGithubMisconfig)
	case errors.Is(err, build.ErrSymlinkEscape):
		return one(msgSymlink)
	case errors.Is(err, build.ErrInvalidRoot):
		reason := "is invalid"
		if errors.As(err, &ire) && ire.Reason != "" {
			reason = ire.Reason
		}
		return one("Root Directory " + reason + ". Fix it in Settings. [invalid_root_directory]")
	case errors.As(err, &ru):
		switch ru.Reason {
		case build.ReasonRepoRedirect:
			return one(msgRepoRedirect)
		case build.ReasonBranchNotFound:
			return one(msgBranchNotFound)
		}
		return one(msgRepoNotFound)
	case errors.Is(err, gitsrc.ErrHostForbidden), errors.As(err, &re) && re.NotFound:
		// Ruling 4: one sentence for both, so a tenant cannot tell an
		// internal name that resolves from one that does not.
		return one(msgRepoHost)
	case errors.Is(err, gitsrc.ErrInvalid):
		return one(msgInvalidSource)
	case errors.As(err, &df):
		return detectFailedLines(df.Tagged(), summary)
	case errors.Is(err, build.ErrWorkerMisconfigured):
		return one(msgWorkerMisconfig)
	case errors.Is(err, build.ErrBuildTimeout):
		return one(msgBuildTimeout)
	case errors.As(err, &tl):
		return one("The " + tl.Error() + ". Remove large files from the repository or set a Root Directory. [repo_too_large]")
	case errors.As(err, &bs):
		switch {
		case bs.Code == 137:
			return one(msgBuildKilled)
		case summary:
			return one(msgBuildStepFailed)
		}
		return one(msgBuildStepFailedLog)
	case errors.As(err, &re):
		return one(msgCloneFailed) // SERVFAIL, timeout: retryable lookup
	}
	// Retryable infra failures (PROD-1): a short fixed sentence; the
	// scrubbed error text stays in Temporal and the worker log.
	switch msg := err.Error(); {
	case strings.HasPrefix(msg, "docker push"):
		return one(msgPushFailed)
	case strings.HasPrefix(msg, "git "):
		return one(msgCloneFailed)
	}
	return one(msgBuildServer)
}

// detectFailedLines are a detect failure's hints with " [detect_failed]" on
// the last one (PROD-5). A summary sink drops raw hints, so in summary mode
// only Infra Pilot's own are kept, and with none left the fixed sentence is
// written instead (ruling 2).
func detectFailedLines(hints []build.Hint, summary bool) []build.Hint {
	var out []build.Hint
	for _, h := range hints {
		if summary && h.Raw {
			continue
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return []build.Hint{{Text: msgDetectFailed}}
	}
	out[len(out)-1].Text += tagDetectFailed
	return out
}

// buildLogScrub are the values the build log sink masks on top of the
// builder's own scrubber (defence in depth): the variable values and the
// repo URL with its credentials (gitsrc.URLSecrets).
func buildLogScrub(repoURL string, env map[string]string) []string {
	userinfo, query := gitsrc.URLSecrets(repoURL)
	var out []string
	if len(userinfo)+len(query) > 0 { // a public URL is not a secret
		out = append(out, repoURL)
	}
	out = append(out, userinfo...)
	out = append(out, query...)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, env[k])
	}
	return out
}

func (a *Activities) MarkBuilt(ctx context.Context, in MarkBuiltInput) error {
	info := in.Info
	if string(bytes.TrimSpace(info)) == "null" {
		info = nil // a JSON null is no build info: store NULL
	}
	err := a.Store.MarkBuilt(ctx, in.DeploymentID, in.Image, in.Builder, info)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("deployment", err)
	}
	if err != nil || in.BuiltCommitSha == "" {
		return err
	}
	// The commit is display data (the deployment card): a value that is not a
	// full hex id is dropped with a WARN, never failing the deploy.
	if err := a.Store.SetBuiltCommitSha(ctx, in.DeploymentID, in.BuiltCommitSha); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return notFound("deployment", err)
		}
		if ctx.Err() != nil {
			return err
		}
		a.Log.Warn("built commit not stored", "deploymentId", in.DeploymentID, "error", err)
	}
	return nil
}

func (a *Activities) EnsureNetwork(ctx context.Context, projectID string) (string, error) {
	name := NetworkName(projectID)
	return name, a.Docker.EnsureNetwork(ctx, name)
}

// EnsureCredentials stores an encrypted random password for a managed DB on
// first deploy. A non-empty password that already exists is never replaced.
// An empty stored value (raw or encrypted; whitespace counts as a value, as in
// RunContainer) would start the database without auth, so it is replaced.
// Both writes are conditional (insert-if-absent, compare-and-swap on the
// observed stored value), so racing or retried calls converge on one password.
func (a *Activities) EnsureCredentials(ctx context.Context, job store.Job) error {
	m, ok := Managed[job.ServiceType]
	if !ok {
		return nil
	}
	password, err := secrets.RandomPassword()
	if err != nil {
		return err
	}
	enc, err := a.Secrets.Encrypt(password)
	if err != nil {
		return err
	}
	for range 5 {
		env, err := a.Store.EnvMap(ctx, job.ServiceID)
		if err != nil {
			return err
		}
		raw, present := env[m.PasswordEnv]
		var done bool
		if !present {
			done, err = a.Store.InsertEnvVarIfAbsent(ctx, job.ServiceID, m.PasswordEnv, enc)
		} else {
			plain, derr := a.Secrets.Decrypt(raw)
			if derr != nil {
				return fmt.Errorf("env var %s: %w", m.PasswordEnv, derr)
			}
			if plain != "" {
				replace, rerr := a.replaceUnusedPassword(ctx, job)
				if rerr != nil || !replace {
					return rerr
				}
			}
			done, err = a.Store.ReplaceEnvVarIfEquals(ctx, job.ServiceID, m.PasswordEnv, raw, enc)
		}
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		// Lost a race: re-read; the winner's value is normally non-empty now.
	}
	return fmt.Errorf("could not store a password for %s after repeated conflicts", m.PasswordEnv)
}

// replaceUnusedPassword decides whether EnsureCredentials replaces a
// non-empty postgres/mysql password it did not generate in this deployment
// (Plan 4 P2-4, SEC-1): POST /services refused these types before P2-4, so a
// stored password was written some other way. It is replaced only while no
// other deployment of the service ever left queued (none reached deployed,
// and none could have run initdb on the volume with it); a WARN names the
// key, never the value. A retry of this deployment's activity sees only its
// own deployment, so it may replace a password nothing used yet. Every other
// case, and every other type, keeps the stored value.
func (a *Activities) replaceUnusedPassword(ctx context.Context, job store.Job) (bool, error) {
	if job.ServiceType != store.TypePostgres && job.ServiceType != store.TypeMySQL {
		return false, nil
	}
	started, err := a.Store.HasOtherStartedDeployment(ctx, job.ServiceID, job.DeploymentID)
	if err != nil || started {
		return false, err
	}
	a.Log.Warn("replacing a managed database password that the worker did not generate; no deployment has used it yet",
		"serviceId", job.ServiceID, "deploymentId", job.DeploymentID, "key", Managed[job.ServiceType].PasswordEnv)
	return true, nil
}

// EnsureVolume returns the managed DB's named volume, creating it on first
// use. Only Redis copies Node-era data from the legacy host directory: Node
// never persisted Mongo data there (it moves through the Task 27 runbook).
// The copy is idempotent (marker file), so retries and later deploys are safe.
func (a *Activities) EnsureVolume(ctx context.Context, job store.Job) (string, error) {
	name := VolumeName(job.ServiceID)
	if !a.Docker.VolumeExists(ctx, name) {
		if err := a.Docker.CreateVolume(ctx, name); err != nil {
			return "", err
		}
	}
	if job.ServiceType == store.TypeRedis {
		if dir := a.legacyDir(job); dirExists(dir) {
			if err := a.Docker.CopyIntoVolume(ctx, dir, name); err != nil {
				return "", err
			}
		}
	}
	return name, nil
}

// legacyDir is the Node-era host directory for the service's data. A stored
// volumePath is used only when it is an absolute path strictly inside
// LegacyVolumeRoot after symlinks are resolved; anything else (including a
// path that does not exist) falls back to <root>/<serviceId>. If that default
// is itself a symlink leaving the root, "" is returned (no legacy data). The
// symlink-resolved path is returned, so swapping a link after the check cannot
// redirect the bind mount. An empty LegacyVolumeRoot (LEGACY_VOLUME_ROOT=off)
// disables the feature: "" is returned.
func (a *Activities) legacyDir(job store.Job) string {
	if a.Cfg.LegacyVolumeRoot == "" {
		return ""
	}
	root := filepath.Clean(a.Cfg.LegacyVolumeRoot)
	def := filepath.Join(a.Cfg.LegacyVolumeRoot, job.ServiceID)
	if job.VolumePath != nil {
		p := *job.VolumePath
		if filepath.IsAbs(p) {
			if resolved, ok := insideRoot(root, filepath.Clean(p)); ok {
				return resolved
			}
		}
		a.Log.Warn("ignoring stored volume path outside the legacy volume root", "deploymentId", job.DeploymentID)
	}
	if _, err := os.Lstat(def); err == nil {
		resolved, ok := insideRoot(root, def)
		if !ok {
			a.Log.Warn("ignoring legacy volume directory that leaves the legacy volume root", "deploymentId", job.DeploymentID)
			return ""
		}
		return resolved
	}
	return def
}

// insideRoot reports whether p exists and, with symlinks resolved on both
// sides, lies strictly inside root. It returns the resolved p. A missing path
// is not inside.
func insideRoot(root, p string) (string, bool) {
	rr, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	rp, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(rr, rp)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rp, true
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// RetirePrevious removes containers of the service's other deployments and
// records them as stopped.
func (a *Activities) RetirePrevious(ctx context.Context, in RetireInput) error {
	old, err := a.Store.ListLiveDeployments(ctx, in.ServiceID, in.KeepDeploymentID)
	if err != nil {
		return err
	}
	if len(old) == 0 {
		return nil
	}
	remove, err := a.containerRemover(ctx, in.ServiceID)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(old))
	for _, d := range old {
		if err := remove(ctx, ContainerName(d.ID)); err != nil {
			return err
		}
		ids = append(ids, d.ID)
	}
	return a.Store.MarkStopped(ctx, ids)
}

// containerRemover is how a service's retired containers go: an image
// service's with their anonymous volumes (`docker rm -f -v`, Plan 4 P2-7 fix
// round, SEC-3: image services are Go-only, so the Node-era reason to keep
// anonymous volumes does not apply), every other service's without (backlog:
// app containers join the anonymous-volume prune item).
func (a *Activities) containerRemover(ctx context.Context, serviceID string) (func(context.Context, string) error, error) {
	svc, err := a.Store.GetServiceAnyState(ctx, serviceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil && svc.ServiceType == store.TypeImage {
		return a.Docker.RemoveWithVolumes, nil
	}
	return a.Docker.Remove, nil
}

// RunContainer starts the deployment's container. A non-retryable failure
// caused by the service's own settings or variables also writes one fixed
// [error] line to the deployment's log (Task 8 STAFF-1 (b), Task 10).
func (a *Activities) RunContainer(ctx context.Context, in RunInput) (RunResult, error) {
	res, err := a.runContainer(ctx, in)
	if line := deployFailureLine(err); line != "" {
		a.deployNotice(ctx, in.Job.DeploymentID, in.Job.ServiceID, sourceSystem, "[error] "+line)
	}
	return res, err
}

// ownedDomain is the private domain RunContainer adds (and releases from
// other services' containers): PrivateDomain of the deploy's start slug, but
// only while the service still has that slug and is not deleted (P2-3
// STAFF-2/SEC-1). A deploy that started before a rename, or that runs after
// the service was deleted, must not take the domain from the service that
// owns it now: it gets "" (svc-<id> only); its INFRAPILOT_* variables keep
// the start snapshot until the next deploy.
func (a *Activities) ownedDomain(ctx context.Context, job store.Job) (string, error) {
	domain := PrivateDomain(job.Slug)
	if domain == "" {
		return "", nil
	}
	cur, err := a.Store.GetJob(ctx, job.DeploymentID)
	if errors.Is(err, store.ErrNotFound) { // service soft-deleted (or the deployment gone)
		slog.Info("service deleted during the deploy: no private domain", "serviceId", job.ServiceID,
			"deploymentId", job.DeploymentID, "domain", domain)
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the service's current name: %w", err)
	}
	if cur.Slug != job.Slug {
		slog.Info("service renamed during the deploy: the private domain applies on the next deploy",
			"serviceId", job.ServiceID, "deploymentId", job.DeploymentID, "domain", domain)
		return "", nil
	}
	return domain, nil
}

func (a *Activities) runContainer(ctx context.Context, in RunInput) (RunResult, error) {
	// One source for the name and slug (P2-2 STAFF-3): the job the deploy
	// loaded at its start, so the alias and INFRAPILOT_PRIVATE_DOMAIN agree.
	job := a.withIdentity(ctx, in.Job)
	stop := keepAlive(ctx, 20*time.Second, "running") // image pulls can outlast the heartbeat timeout
	defer stop()
	env, _, err := a.deployEnv(ctx, job) // plaintext stays in this activity: never a result, input or heartbeat
	if err != nil {
		return RunResult{}, err
	}
	spec := runtime.RunSpec{
		Name:    ContainerName(job.DeploymentID),
		Network: in.Network,
		Aliases: []string{ServiceAlias(job.ServiceID)},
		Labels:  containerLabels(job),
	}
	// Plan 4 P2-3: the private domain <slug>.internal, for apps and managed
	// databases alike; never the bare slug (P2-1 ruling 2). Data inside this
	// activity, so no workflow version.
	domain, err := a.ownedDomain(ctx, job)
	if err != nil {
		return RunResult{}, err
	}
	if domain != "" {
		spec.Aliases = append(spec.Aliases, domain)
	}
	if m, ok := Managed[job.ServiceType]; ok {
		spec.Image, spec.ContainerPort, spec.Volume, spec.Cmd = m.Image, m.Port, in.Volume, m.Cmd
		spec.VolumeTarget, spec.Tmpfs, spec.CapAdd = m.DataDir, m.Tmpfs, m.CapAdd
		spec.Restart = "unless-stopped" // databases always restart (Task 10)
		if env[m.PasswordEnv] == "" {
			// Defence in depth: never start a managed DB without auth.
			return RunResult{}, temporal.NewNonRetryableApplicationError("managed_password_empty", "PasswordMissing", nil)
		}
		spec.Env = managedEnvFor(a.Log, job, m, env, a.systemVars(ctx, job))
		if a.Cfg.ExposeManagedPorts {
			if spec.PublishPort, err = a.allocatePort(ctx); err != nil {
				return RunResult{}, err
			}
		}
	} else {
		if job.Image == nil {
			return RunResult{}, temporal.NewNonRetryableApplicationError("image_not_built_yet", "ImageMissing", nil)
		}
		spec.Image = *job.Image
		var appPort int // app/image services only (Plan 4 Task 8); legacy types keep EXPOSE
		if spec.Env, appPort, err = appEnv(job, env, a.systemVars(ctx, job)); err != nil {
			return RunResult{}, err
		}
		spec.Restart = restartPolicy(job.Settings)
		// Node-era env rows were never validated: fail before the slow pull.
		if err := spec.Validate(); err != nil {
			return RunResult{}, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidSpec", nil)
		}
		pull := a.Docker.Pull
		if job.ServiceType == store.TypeImage {
			// SEC-5 (P2-7): the registry host is guarded before every pull;
			// the fix round adds the open-registry check and the tenant
			// client context (SEC-1/SEC-2), also for docker run itself.
			pull = func(ctx context.Context, image string) error { return a.pullGuarded(ctx, job.ServiceID, image) }
			spec.Tenant = true
		}
		if err := pull(ctx, spec.Image); err != nil {
			return RunResult{}, err
		}
		if appPort == 0 {
			port, err := a.Docker.DetectContainerPort(ctx, spec.Image)
			if err != nil {
				port = a.Cfg.DefaultContainerPort
			}
			spec.ContainerPort = port
		} else {
			spec.ContainerPort = appPort
			if job.Settings.TargetPort == nil {
				a.warnExposedPort(ctx, job, spec.Image, appPort)
			}
		}
		spec.CapAdd = TenantCaps
	}

	if domain != "" {
		// SEC-2: no other service's container may keep answering for the
		// domain (a renamed service not redeployed since, or a deleted one
		// whose teardown has not finished): drop it from that container,
		// which keeps its svc-<id>. The service's own previous container
		// keeps it until it is retired, like svc-<id>.
		released, err := a.Docker.ReleaseAlias(ctx, in.Network, domain, job.ServiceID)
		if err != nil {
			return RunResult{}, fmt.Errorf("release private domain: %w", err)
		}
		for _, c := range released {
			slog.Info("private domain moved from another service's container", "serviceId", job.ServiceID,
				"deploymentId", job.DeploymentID, "domain", domain, "container", c)
		}
	}

	id, err := a.Docker.Run(ctx, spec)
	if errors.Is(err, runtime.ErrInvalidSpec) {
		// Retrying cannot help. The message names keys only, never values; no cause.
		return RunResult{}, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidSpec", nil)
	}
	if err != nil {
		return RunResult{}, err
	}
	res := RunResult{ContainerID: id, ContainerName: spec.Name, ContainerPort: spec.ContainerPort}
	if spec.PublishPort > 0 {
		p := spec.PublishPort
		res.HostPort = &p
	}
	return res, nil
}

// containerLabels are the labels of every container of a deployment (the
// teardown finds them by cp.serviceId).
func containerLabels(job store.Job) map[string]string {
	return map[string]string{"cp.deploymentId": job.DeploymentID, "cp.serviceId": job.ServiceID, "cp.projectId": job.ProjectID}
}

// appEnv is the env and port decision of a non-managed service's containers,
// shared by RunContainer and PreDeploy so the pre-deploy command sees the
// app's PORT and NODE_ENV (Task 8 STAFF-6): NODE_ENV=production for a node
// build or a legacy type; for app/image services PORT from appContainerPort
// (the owner's own PORT wins); then the owner's variables; the system
// variables (sys, Plan 4 P2-2) last, over any variable of the same name.
// port is 0 for a legacy type (RunContainer reads EXPOSE after the pull).
// An invalid PORT variable or target port is a non-retryable error.
func appEnv(job store.Job, env, sys map[string]string) (map[string]string, int, error) {
	legacy := store.IsLegacyBuildType(job.ServiceType)
	base := map[string]string{}
	if legacy || slices.Contains(job.Providers, "node") {
		base["NODE_ENV"] = "production"
	}
	port := 0
	if !legacy {
		var err error
		if port, err = appContainerPort(job.Settings.TargetPort, env); err != nil {
			return nil, 0, err
		}
		base["PORT"] = strconv.Itoa(port)
	}
	return merge(merge(base, env), sys), port, nil
}

// managedEnv is a managed database's env: the image's fixed variables, the
// service's, then the system variables, which override a Node-era row
// (P2-2).
func managedEnv(m ManagedImage, env, sys map[string]string) map[string]string {
	return merge(merge(m.Env, env), sys)
}

// managedEnvFor is managedEnv without the owner variables that would turn the
// database's authentication off (store.AuthDisablingEnvKey, review SEC-2) or
// change what its published variables describe (store.ManagedSetupEnvKey,
// P2-5 STAFF-1: the image's value holds). The API refuses to set them; a row
// written before that is dropped here with a WARN naming the key, the type,
// the service and the deployment (P2-4 re-review RR-2), never the value.
func managedEnvFor(log *slog.Logger, job store.Job, m ManagedImage, env, sys map[string]string) map[string]string {
	var kept map[string]string
	for k := range env {
		msg := ""
		switch {
		case store.AuthDisablingEnvKey(job.ServiceType, k):
			msg = "managed database: dropped a variable that would turn authentication off"
		case store.ManagedSetupEnvKey(job.ServiceType, k):
			msg = "managed database: dropped a variable that would change its published connection settings"
		default:
			continue
		}
		if kept == nil {
			kept = maps.Clone(env)
		}
		delete(kept, k)
		log.Warn(msg, "key", k, "serviceType", job.ServiceType,
			"serviceId", job.ServiceID, "deploymentId", job.DeploymentID)
	}
	if kept != nil {
		env = kept
	}
	return managedEnv(m, env, sys)
}

// defaultRestartMaxRetries is restartMaxRetries when unset (the column
// default, svcconfig.DefaultRestartMaxRetries).
const defaultRestartMaxRetries = 10

// restartPolicy maps the service's restart policy to docker's (Plan 4 Task
// 10): always → unless-stopped (every container's policy before Task 10),
// never → no, on_failure (the default, also "") → on-failure:<N> with N the
// restartMaxRetries (default 10, at most 100). on_failure with 0 retries is
// no: docker reads on-failure:0 as "no limit". Managed databases keep
// unless-stopped (set in RunContainer).
func restartPolicy(s store.ServiceSettings) string {
	switch s.RestartPolicy {
	case "always":
		return "unless-stopped"
	case "never":
		return "no"
	}
	n := defaultRestartMaxRetries
	if s.RestartMaxRetries != nil {
		n = min(*s.RestartMaxRetries, 100)
	}
	if n <= 0 {
		return "no"
	}
	return "on-failure:" + strconv.Itoa(n)
}

// DefaultAppPort is the PORT an app or image service gets when neither a
// target port nor its own PORT variable is set (Railway's default). Legacy
// types keep DEFAULT_CONTAINER_PORT (ActivityConfig.DefaultContainerPort).
const DefaultAppPort = 8080

// appContainerPort picks an app/image service's port: the target port
// setting, else the owner's PORT variable, else DefaultAppPort. A PORT that is
// not a plain number from 1 to 65535, or a target port outside that range, is
// a non-retryable error; the message never repeats the value.
func appContainerPort(target *int, env map[string]string) (int, error) {
	if target != nil {
		// The DB CHECK and svcconfig.Validate already bound it; checked again
		// here because the value arrives as workflow input (SEC-2).
		if *target < 1 || *target > 65535 {
			return 0, temporal.NewNonRetryableApplicationError(
				"invalid_target_port: the target port must be from 1 to 65535", "InvalidTargetPort", nil)
		}
		return *target, nil
	}
	v, ok := env["PORT"]
	if !ok {
		return DefaultAppPort, nil
	}
	if p, ok := runtime.ParsePort(v); ok {
		return p, nil
	}
	return 0, temporal.NewNonRetryableApplicationError(
		"invalid_port_variable: the PORT variable must be a whole number from 1 to 65535", "InvalidPortVariable", nil)
}

// warnExposedPort records a deployment warning when the image EXPOSEs exactly
// one port and it is not the port the app was told. The text holds ports and
// fixed wording only. An image without EXPOSE, or a failed inspect, records
// nothing; a failed store write is logged. Neither fails the deploy: the
// warning is advice.
func (a *Activities) warnExposedPort(ctx context.Context, job store.Job, image string, port int) {
	exposed, err := a.Docker.ExposedPorts(ctx, image)
	if err != nil || len(exposed) != 1 || exposed[0] == port {
		return
	}
	msg := exposedPortWarning(exposed[0], port)
	if err := a.Store.AddDeploymentWarning(ctx, job.DeploymentID, msg); err != nil {
		a.Log.Warn("recording the exposed-port warning failed", "deploymentId", job.DeploymentID, "serviceId", job.ServiceID, "error", err)
	}
}

// exposedPortWarning is the deployment warning for an image that EXPOSEs
// only the port exposed while the app was given PORT=port.
func exposedPortWarning(exposed, port int) string {
	return fmt.Sprintf("Image declares port %d (EXPOSE); the app was given PORT=%d. This is fine if the app reads PORT. "+
		"If it does not answer, set Target port to %d in Settings.", exposed, port, exposed)
}

// defaultDiscoverAfter is ActivityConfig.DiscoverAfter's default.
const defaultDiscoverAfter = 10 * time.Second

// WaitHealthy polls a TCP probe until the container accepts connections on
// in.Port or HealthTimeout passes.
//
// With in.Discover (Plan 4 Task 9), once in.Port has failed for DiscoverAfter
// (at most half of HealthTimeout), each round also lists what the container
// listens on. A round whose listing shows in.Port, reachable or on loopback,
// does not discover (the app bound PORT: it is about to answer, or it is
// bound to localhost and the error says so). When two consecutive listings
// show the same single reachable port other than in.Port and it answers the
// probe, WaitHealthy returns that port and records a warning on the
// deployment. Loopback-only sockets are never candidates.
//
// Each discovery round also reads the container's state. A container that is
// gone, not running, restarting, or whose restart count grew since the last
// round (Docker reports Running=true through a restart-policy crash loop) is
// "down"; down in two consecutive rounds ends the wait at once.
//
// Heartbeat budget (HeartbeatTimeout 30 s): a heartbeat follows every docker
// step; the longest is ListeningPorts (at most 15 s) or a timed-out
// HTTPProbe (10 s plus at most 5 s to remove its container, R2-5); Probe and
// State are at most 10 s each, the interval 2 s.
//
// With in.Path (Plan 4 Task 10, the service's healthcheckPath) every probe is
// an HTTP GET that must answer 2xx (HTTPProbe), the discovered port's too.
// in.Timeout (the service's healthcheckTimeout) replaces HEALTH_TIMEOUT_SECONDS
// when set; either is capped at maxHealthTimeout. A failure that is not a
// cancel also writes one [error] line to the deployment's log: the error's
// own text (ports, loopback addresses, the path and fixed words), or, when
// the probe itself could not run, a fixed sentence instead of docker's error.
func (a *Activities) WaitHealthy(ctx context.Context, in WaitInput) (WaitResult, error) {
	res, line, err := a.waitForHealth(ctx, in)
	if err != nil && line != "" && in.DeploymentID != "" {
		a.failedOutput(ctx, in)
		a.deployNotice(ctx, in.DeploymentID, in.ServiceID, sourceSystem, "[error] "+capitalize(line)+tagHealthFailed)
	}
	return res, err
}

// failedOutput puts what the app itself printed into the deployment's log
// before the failure cleanup removes its container: the log stream starts only
// after MarkDeployed, so without it "check the deploy logs" leads nowhere. The
// output is the container's own, unscrubbed like its stream. Then come the
// exit code, when it is not running, or a line saying it printed nothing. Best
// effort: a failure here is logged and changes nothing else.
func (a *Activities) failedOutput(ctx context.Context, in WaitInput) {
	if a.Logs == nil || ctx.Err() != nil {
		return
	}
	activity.RecordHeartbeat(ctx, in.Host)
	// Of a container that is gone, docker would print its own error instead.
	if st, err := a.Docker.State(ctx, in.Host); err == nil && !st.Exists {
		return
	}
	activity.RecordHeartbeat(ctx, in.Host)
	n, err := a.Logs.Tail(ctx, in.DeploymentID, in.Host)
	if err != nil {
		a.Log.Warn("reading the failed container's output failed", "deploymentId", in.DeploymentID, "serviceId", in.ServiceID, "error", err)
	} else if n == 0 {
		a.deployNotice(ctx, in.DeploymentID, in.ServiceID, sourceSystem, msgNoOutput)
	}
	activity.RecordHeartbeat(ctx, in.Host)
	st, err := a.Docker.State(ctx, in.Host)
	if err != nil || !st.Exists || (st.Running && !st.Restarting) {
		return
	}
	a.deployNotice(ctx, in.DeploymentID, in.ServiceID, sourceSystem, fmt.Sprintf("[info] The container exited with code %d.", st.ExitCode))
	if st.ExitCode == 137 {
		a.deployNotice(ctx, in.DeploymentID, in.ServiceID, sourceSystem, hintAppExit137)
	}
}

// capitalize upper-cases an ASCII first letter: the tenant line of a health
// failure starts like every other [error] sentence (Product D5.2); the Go
// error keeps "health check failed: ...".
func capitalize(s string) string {
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-'a'+'A') + s[1:]
	}
	return s
}

// maxHealthTimeout caps a health wait (HEALTH_TIMEOUT_SECONDS and
// healthcheckTimeout are both at most 600 s); healthStartToClose (12 min)
// exceeds it.
const maxHealthTimeout = 600 * time.Second

// healthTimeout is in.Timeout when set, else HEALTH_TIMEOUT_SECONDS, never
// above maxHealthTimeout.
func (a *Activities) healthTimeout(in WaitInput) time.Duration {
	t := a.Cfg.HealthTimeout
	if in.Timeout > 0 {
		t = in.Timeout
	}
	return min(t, maxHealthTimeout)
}

// probe is the health probe of one port: HTTP on in.Path when set, else TCP.
func (a *Activities) probe(ctx context.Context, in WaitInput, port int) error {
	if in.Path != "" {
		return a.Docker.HTTPProbe(ctx, in.Network, in.Host, port, in.Path)
	}
	return a.Docker.Probe(ctx, in.Network, in.Host, port)
}

// waitForHealth is WaitHealthy without the log line; line is the failure's
// tenant-visible text ("" for a cancel).
func (a *Activities) waitForHealth(ctx context.Context, in WaitInput) (WaitResult, string, error) {
	interval := a.Cfg.HealthInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	timeout := a.healthTimeout(in)
	discoverAfter := a.Cfg.DiscoverAfter
	if discoverAfter <= 0 {
		discoverAfter = defaultDiscoverAfter
	}
	// A short health timeout (from 1 s) still leaves room to discover.
	discoverAfter = min(discoverAfter, timeout/2)
	start := time.Now()
	deadline := start.Add(timeout)
	w := waitState{in: in}
	for {
		activity.RecordHeartbeat(ctx, in.Host)
		err := a.probe(ctx, in, in.Port)
		if err == nil {
			if err = a.ready(ctx, in); err == nil {
				return WaitResult{Port: in.Port}, "", nil
			}
		}
		if in.Discover && time.Since(start) >= discoverAfter && ctx.Err() == nil {
			activity.RecordHeartbeat(ctx, in.Host)
			res, done, derr := a.discoverRound(ctx, &w)
			if derr != nil {
				return WaitResult{}, derr.Error(), derr // fixed words and the port only
			}
			if done {
				return res, "", nil
			}
		}
		if time.Now().After(deadline) {
			if in.Discover && !w.listed && !w.listFailed && ctx.Err() == nil {
				activity.RecordHeartbeat(ctx, in.Host)
				w.list(ctx, a)
			}
			line, herr := a.healthError(in, timeout, err, w)
			return WaitResult{}, line, herr
		}
		select {
		case <-ctx.Done():
			return WaitResult{}, "", ctx.Err()
		case <-time.After(interval):
		}
	}
}

// errNotReady: the managed database accepts connections, but its ready
// command has not succeeded yet (Plan 4 P2-4).
var errNotReady = errors.New("the database did not report ready")

// ready runs the managed database's ready command, when it has one. Its
// output is never kept: a failure is errNotReady.
func (a *Activities) ready(ctx context.Context, in WaitInput) error {
	m, ok := Managed[in.ServiceType]
	if !ok || len(m.ReadyCmd) == 0 {
		return nil
	}
	if err := a.Docker.Exec(ctx, in.Host, m.ReadyCmd); err != nil {
		return errNotReady
	}
	return nil
}

// waitState is what WaitHealthy's discovery remembers between rounds.
type waitState struct {
	in         WaitInput
	last       runtime.Listening // the last successful listing
	listed     bool              // a listing has succeeded
	listFailed bool              // the latest listing failed
	warned     bool              // the listing failure was logged at WARN
	candidate  int               // the single candidate of the previous round, 0 for none
	probed     map[int]bool      // candidate ports that were probed
	stopped    int               // consecutive rounds with the container down
	restarts   int               // the highest restart count seen
}

// list runs ListeningPorts. A failure is logged with the IDs, at WARN the
// first time only (a crashed container fails every round), and never fails
// the deploy by itself.
func (w *waitState) list(ctx context.Context, a *Activities) bool {
	l, err := a.Docker.ListeningPorts(ctx, w.in.Host)
	if err != nil {
		w.listFailed = true
		if ctx.Err() == nil {
			lvl := slog.LevelDebug
			if !w.warned {
				lvl, w.warned = slog.LevelWarn, true
			}
			a.Log.Log(ctx, lvl, "listing the container's listening ports failed",
				"deploymentId", w.in.DeploymentID, "serviceId", w.in.ServiceID, "error", err)
		}
		return false
	}
	w.last, w.listed, w.listFailed = l, true, false
	return true
}

// discoverRound runs one discovery round. done means res is the answer; an
// error means stop waiting (the container is gone).
func (a *Activities) discoverRound(ctx context.Context, w *waitState) (res WaitResult, done bool, err error) {
	in := w.in
	ok := w.list(ctx, a)
	activity.RecordHeartbeat(ctx, in.Host)
	if a.containerDown(ctx, w) {
		if w.stopped++; w.stopped >= 2 {
			msg := fmt.Sprintf("health check failed: the app's container stopped or keeps restarting before anything answered on port %d. "+
				"The app may have crashed or exited; check the deploy logs.", in.Port)
			return WaitResult{}, false, errors.New(msg)
		}
	} else {
		w.stopped = 0
	}
	activity.RecordHeartbeat(ctx, in.Host)
	if !ok {
		w.candidate = 0
		return WaitResult{}, false, nil
	}
	ports := w.last.Ports
	if w.portBound(in.Port) || len(ports) != 1 {
		// PORT is bound (it will answer, or it is on localhost), or there is
		// no single candidate.
		w.candidate = 0
		return WaitResult{}, false, nil
	}
	p := ports[0]
	if w.candidate != p {
		w.candidate = p // seen once; route only if the next listing agrees
		return WaitResult{}, false, nil
	}
	if w.probed == nil {
		w.probed = map[int]bool{}
	}
	w.probed[p] = true
	if a.probe(ctx, in, p) != nil {
		return WaitResult{}, false, nil
	}
	msg := fmt.Sprintf("App listens on port %d, not on PORT=%d; traffic was routed to %d. Set Target port to %d in Settings to make this permanent.",
		p, in.Port, p, p)
	if in.DeploymentID != "" {
		if err := a.Store.AddDeploymentWarning(ctx, in.DeploymentID, msg); err != nil {
			a.Log.Warn("recording the port-discovery warning failed", "deploymentId", in.DeploymentID, "serviceId", in.ServiceID, "error", err)
		}
		// PROD-5: the routed warning says what the EXPOSE one said, for the
		// same port; keep only one of them.
		if err := a.Store.RemoveDeploymentWarning(ctx, in.DeploymentID, exposedPortWarning(p, in.Port)); err != nil {
			a.Log.Warn("removing the exposed-port warning failed", "deploymentId", in.DeploymentID, "serviceId", in.ServiceID, "error", err)
		}
	}
	a.Log.Info("routing to the discovered port", "deploymentId", in.DeploymentID, "serviceId", in.ServiceID, "expected", in.Port, "port", p)
	return WaitResult{Port: p, Warning: msg}, true, nil
}

// containerDown reads the container's state: gone, not running, restarting,
// or restarted since the last round (its restart count grew; the container
// is new, so any restart counts) is down. A failed inspect is not down.
func (a *Activities) containerDown(ctx context.Context, w *waitState) bool {
	st, err := a.Docker.State(ctx, w.in.Host)
	if err != nil {
		return false
	}
	grew := st.RestartCount > w.restarts
	w.restarts = max(w.restarts, st.RestartCount)
	return !st.Exists || !st.Running || st.Restarting || grew
}

// portBound reports whether the last listing shows port, reachable or on a
// loopback address.
func (w *waitState) portBound(port int) bool {
	return slices.Contains(w.last.Ports, port) ||
		slices.ContainsFunc(w.last.Loopback, func(ap netip.AddrPort) bool { return int(ap.Port()) == port })
}

// maxLoopbackShown is how many loopback addresses the failure text names.
const maxLoopbackShown = 3

// healthError is the timeout error: it names the port and, for a probe that
// ran and got no answer, says so instead of the bare docker exit status
// (Task 5 OBS-2). With discovery it says what the container listens on
// (Product's sentences, Task 9 review PROD-2/PROD-3). The text holds ports,
// loopback addresses from /proc/net/tcp and fixed words only; another probe
// failure (docker itself) keeps its cause for the operator (never for a
// tenant-visible line, Task 10).
//
// line is the tenant-visible text of the [error] line (Task 10, Task 9
// carry-forward): the message itself, except when the probe could not run
// (docker's own failure), which gets msgHealthProbeBroken instead. With a
// health check path, an app that answered with another status gets its own
// sentence (the status code only) and no listening-ports suffix: the port
// answers.
func (a *Activities) healthError(in WaitInput, timeout time.Duration, probeErr error, w waitState) (line string, err error) {
	var status *runtime.HTTPStatusError
	if errors.As(probeErr, &status) {
		msg := fmt.Sprintf("health check failed: %s on port %d did not answer with a 2xx status within %s (last answer: HTTP %d). "+
			"Make the app answer 2xx there, or change Healthcheck path in Settings.", in.Path, in.Port, humanDuration(timeout), status.Code)
		return msg, errors.New(msg)
	}
	if errors.Is(probeErr, errNotReady) {
		msg := fmt.Sprintf("health check failed: the database accepts connections on port %d but did not report ready within %s; "+
			"check the deploy logs", in.Port, humanDuration(timeout))
		return msg, errors.New(msg)
	}
	msg := fmt.Sprintf("health check failed: nothing answered on port %d within %s", in.Port, humanDuration(timeout))
	broken := !errors.Is(probeErr, runtime.ErrNoAnswer)
	if broken {
		msg = fmt.Sprintf("health check failed: the probe of port %d did not succeed within %s: %v", in.Port, humanDuration(timeout), probeErr)
	}
	tenant := func(msg string) (string, error) {
		if broken {
			return msgHealthProbeBroken, errors.New(msg)
		}
		return msg, errors.New(msg)
	}
	if !in.Discover {
		return tenant(msg)
	}
	l := w.last
	onLoopback := slices.DeleteFunc(slices.Clone(l.Loopback), func(ap netip.AddrPort) bool { return int(ap.Port()) != in.Port })
	switch {
	case w.listFailed || !w.listed:
		msg += "; could not read the app's ports (the container may have stopped; check the deploy logs)"
	case len(onLoopback) > 0 && !slices.Contains(l.Ports, in.Port):
		// R2-1: PORT itself is bound to localhost; say so before any other port.
		msg += fmt.Sprintf("; the app listens on %s, which cannot be reached from outside the container. "+
			"Listen on 0.0.0.0, port %d from the PORT variable.", loopbackList(onLoopback), in.Port)
	case len(l.Ports) == 1 && (l.Ports[0] == in.Port || w.probed[l.Ports[0]]):
		msg += fmt.Sprintf("; listening ports: %d; port %d is open but did not answer", l.Ports[0], l.Ports[0])
	case len(l.Ports) == 1:
		msg += fmt.Sprintf("; listening ports: %d", l.Ports[0])
	case len(l.Ports) > 1:
		msg += fmt.Sprintf("; listening ports: %s (set Target port in Settings to choose one)", joinInts(l.Ports))
	case len(l.Loopback) > 0:
		msg += fmt.Sprintf("; the app listens only on %s, which cannot be reached from outside the container. "+
			"Listen on 0.0.0.0, port %d from the PORT variable.", loopbackList(l.Loopback), in.Port)
	default:
		msg += fmt.Sprintf("; nothing is listening. The app may have exited or still be starting; check the deploy logs. "+
			"It must listen on 0.0.0.0, port %d from the PORT variable.", in.Port)
	}
	return tenant(msg)
}

// joinInts writes ports as "3000, 4000".
func joinInts(ports []int) string {
	s := make([]string, len(ports))
	for i, p := range ports {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ", ")
}

// loopbackList writes at most maxLoopbackShown addresses ("127.0.0.1:8000",
// "[::1]:8000"), then "and N more".
func loopbackList(l []netip.AddrPort) string {
	s := make([]string, 0, maxLoopbackShown)
	for _, ap := range l[:min(len(l), maxLoopbackShown)] {
		s = append(s, ap.String())
	}
	out := strings.Join(s, ", ")
	if n := len(l) - maxLoopbackShown; n > 0 {
		out += fmt.Sprintf(" and %d more", n)
	}
	return out
}

// SwitchRoute points <serviceId>.<domain> at the new container and returns the URL.
func (a *Activities) SwitchRoute(ctx context.Context, in RouteInput) (string, error) {
	if err := a.Router.UpsertRoute(ctx, in.ServiceID, in.ContainerName, in.Port); err != nil {
		return "", err
	}
	return a.Router.RuntimeURL(in.ServiceID), nil
}

// RevertRoute puts the service's route back to what it was before this
// deployment's SwitchRoute: the newest other deployment that is deployed, not
// stopped and has a container, or no route at all. It decides from the
// database, never from the failed call, so it is idempotent and safe to retry.
func (a *Activities) RevertRoute(ctx context.Context, in RevertInput) error {
	live, err := a.Store.ListLiveDeployments(ctx, in.ServiceID, in.DeploymentID)
	if err != nil {
		return err
	}
	for i := len(live) - 1; i >= 0; i-- { // ListLiveDeployments is oldest first
		if d := live[i]; d.Status == store.StatusDeployed && d.ContainerPort != nil {
			return a.Router.UpsertRoute(ctx, in.ServiceID, ContainerName(d.ID), *d.ContainerPort)
		}
	}
	return a.Router.RemoveRoute(ctx, in.ServiceID)
}

// MarkDeployed records the running container. The deployed counter is
// best-effort: if the worker dies after the increment and before Temporal
// records completion, the retry counts again. This is accepted for counters.
func (a *Activities) MarkDeployed(ctx context.Context, in DeployedInput) error {
	err := a.Store.MarkDeployed(ctx, in.DeploymentID, store.DeployedInfo{
		ContainerID: in.ContainerID, HostPort: in.HostPort, ContainerPort: in.ContainerPort,
		RuntimeURL: in.RuntimeURL, VolumePath: in.VolumePath,
	})
	if errors.Is(err, store.ErrNotFound) {
		return notFound("deployment", err)
	}
	if err != nil {
		return err
	}
	if d, err := a.Store.GetDeployment(ctx, in.DeploymentID); err == nil {
		a.Metrics.DeploymentFinished(metrics.OutcomeDeployed, time.Since(d.CreatedAt.Time))
	}
	return nil
}

func (a *Activities) StartLogStream(_ context.Context, in StreamInput) error {
	a.Logs.Start(in.DeploymentID, in.ContainerID)
	return nil
}

// MarkFailed never overwrites a deployed row. The failed counter moves only
// when a row actually changed.
func (a *Activities) MarkFailed(ctx context.Context, deploymentID string) error {
	changed, err := a.Store.MarkFailed(ctx, deploymentID)
	if err != nil {
		return err
	}
	if changed {
		a.Metrics.DeploymentFinished(metrics.OutcomeFailed, 0)
	}
	return nil
}

func (a *Activities) RemoveContainer(ctx context.Context, name string) error {
	// GATE-STAFF-2: a pre-deploy container (the deploy's failure cleanup)
	// goes with its anonymous volumes, like RunOnce removes it; it never
	// mounts a named volume.
	if strings.HasPrefix(name, PreDeployContainerName("")) {
		return a.Docker.RemoveWithVolumes(ctx, name)
	}
	return a.Docker.Remove(ctx, name)
}

func (a *Activities) decryptedEnv(ctx context.Context, serviceID string) (map[string]string, error) {
	raw, err := a.Store.EnvMap(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	return a.decryptEnv(serviceID, raw)
}

// decryptedEnvKeys is decryptedEnv limited to keys (GATE-SEC-1).
func (a *Activities) decryptedEnvKeys(ctx context.Context, serviceID string, keys []string) (map[string]string, error) {
	raw, err := a.Store.EnvMapKeys(ctx, serviceID, keys)
	if err != nil {
		return nil, err
	}
	return a.decryptEnv(serviceID, raw)
}

func (a *Activities) decryptEnv(serviceID string, raw map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if store.IsSystemVarKey(k) {
			// Plan 4 P2-2: the INFRAPILOT_ namespace belongs to the system
			// variables; only a Node-era row can hold such a name. It never
			// reaches a build or container (the real ones are set over the
			// rest). Its value is not decrypted or logged.
			a.Log.Warn("ignoring a service variable in the reserved INFRAPILOT_ namespace", "serviceId", serviceID, "key", k)
			continue
		}
		plain, err := a.Secrets.Decrypt(v)
		if err != nil {
			return nil, fmt.Errorf("env var %s: %w", k, err)
		}
		out[k] = plain
	}
	return out, nil
}

// allocatePort picks a host port used neither by a running container nor by
// a live deployment row. Only managed DBs in dev publish ports. A failed
// docker scan is logged and the database view alone is used.
func (a *Activities) allocatePort(ctx context.Context) (int, error) {
	used, err := a.Docker.UsedPorts(ctx)
	if err != nil {
		a.Log.Warn("docker port scan failed; allocating from database state only", "error", err)
	}
	if used == nil {
		used = map[int]bool{}
	}
	dbPorts, err := a.Store.UsedHostPorts(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range dbPorts {
		used[p] = true
	}
	return runtime.PickFreePort(a.Cfg.PortStart, a.Cfg.PortEnd, used)
}

// keepAlive heartbeats every interval until the returned stop func is called,
// so long builds don't hit the heartbeat timeout.
func keepAlive(ctx context.Context, every time.Duration, details string) func() {
	activity.RecordHeartbeat(ctx, details)
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				activity.RecordHeartbeat(ctx, details)
			}
		}
	}()
	return func() { close(done) }
}

// merge returns base overlaid with overrides, without modifying either.
func merge(base, overrides map[string]string) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, overrides)
	return out
}
