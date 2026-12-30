package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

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
	Pull(ctx context.Context, image string) error
	DetectContainerPort(ctx context.Context, image string) (int, error)
	// ExposedPorts lists the image's EXPOSEd ports, sorted, without duplicates.
	ExposedPorts(ctx context.Context, image string) ([]int, error)
	Run(ctx context.Context, spec runtime.RunSpec) (string, error)
	Remove(ctx context.Context, name string) error
	EnsureNetwork(ctx context.Context, name string) error
	VolumeExists(ctx context.Context, name string) bool
	CreateVolume(ctx context.Context, name string) error
	CopyIntoVolume(ctx context.Context, hostDir, volume string) error
	Probe(ctx context.Context, network, host string, port int) error
	// RemoveVolume deletes a named volume; a missing volume is not an error.
	RemoveVolume(ctx context.Context, name string) error
	// RemoveServiceContainers removes every container labelled with the service id.
	RemoveServiceContainers(ctx context.Context, serviceID string) error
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

// LogStarter is implemented by *runtime.Streamer.
type LogStarter interface {
	Start(deploymentID, containerID string)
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
}

type Activities struct {
	Store   *store.Store
	Secrets *secrets.Box
	Docker  ContainerRuntime
	Router  Router
	Builder ImageBuilder
	Logs    LogStarter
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
}

type ClaimInput struct{ DeploymentID, From, To string }

// MarkBuiltInput: Builder ("dockerfile", "railpack", or "" for a legacy
// build) and Info (the public build info JSON, nil for a legacy build) came
// with Plan 4 Task 5; an older history's input has neither (stored as NULL).
type MarkBuiltInput struct {
	DeploymentID, Image string
	Builder             string
	Info                json.RawMessage `json:",omitempty"` // nil stays nil through history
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
}

// BuildInput carries only the deployment ID: the repo URL may embed a token,
// so BuildImage reads it from the store instead of workflow history.
type BuildInput struct{ DeploymentID string }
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
type WaitInput struct {
	Network string
	Host    string
	Port    int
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
	if job.RepoURL == nil || *job.RepoURL == "" {
		return BuildOutput{}, temporal.NewNonRetryableApplicationError("repoUrl_required_for_build", "MissingRepo", nil)
	}
	svcconfig.Normalize(&job.Settings)
	var env map[string]string
	if build.UsesDetect(job.ServiceType) {
		// Plaintext stays in this activity: Detect only scrubs these values
		// from its output (Task 6 passes them to the build as secrets).
		if env, err = a.decryptedEnv(ctx, job.ServiceID); err != nil {
			return BuildOutput{}, err
		}
	}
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
		scrub := buildLogScrub(*job.RepoURL, env)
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
		Log: sink,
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

	out := BuildOutput{Image: image, Providers: []string{}, Settings: job.Settings}
	if d := res.Detect; d.Builder != "" {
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
	msgSymlink            = "The repository has a symlink that points outside it; remove or fix the link. [invalid_build_source]"
	msgWorkerMisconfig    = "The build server is misconfigured; this is not a problem with your app. Contact the operator. [worker_misconfigured]"
	msgRepoNotFound       = "Repository not found, or it is private. Check the URL and branch; private repositories are not supported yet. [repo_unreachable]"
	msgRepoRedirect       = "The repository URL redirects (the repository was moved or renamed). Enter its current URL in Settings. [repo_unreachable]"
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
	case errors.Is(err, build.ErrSymlinkEscape):
		return one(msgSymlink)
	case errors.Is(err, build.ErrInvalidRoot):
		reason := "is invalid"
		if errors.As(err, &ire) && ire.Reason != "" {
			reason = ire.Reason
		}
		return one("Root Directory " + reason + ". Fix it in Settings. [invalid_root_directory]")
	case errors.As(err, &ru):
		if ru.Reason == build.ReasonRepoRedirect {
			return one(msgRepoRedirect)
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
	return err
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
				return nil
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
	ids := make([]string, 0, len(old))
	for _, d := range old {
		if err := a.Docker.Remove(ctx, ContainerName(d.ID)); err != nil {
			return err
		}
		ids = append(ids, d.ID)
	}
	return a.Store.MarkStopped(ctx, ids)
}

func (a *Activities) RunContainer(ctx context.Context, in RunInput) (RunResult, error) {
	job := in.Job
	stop := keepAlive(ctx, 20*time.Second, "running") // image pulls can outlast the heartbeat timeout
	defer stop()
	env, err := a.decryptedEnv(ctx, job.ServiceID) // plaintext stays in this activity: never a result, input or heartbeat
	if err != nil {
		return RunResult{}, err
	}
	spec := runtime.RunSpec{
		Name:    ContainerName(job.DeploymentID),
		Network: in.Network,
		Aliases: []string{ServiceAlias(job.ServiceID)},
		Labels: map[string]string{
			"cp.deploymentId": job.DeploymentID, "cp.serviceId": job.ServiceID, "cp.projectId": job.ProjectID,
		},
	}
	if m, ok := Managed[job.ServiceType]; ok {
		spec.Image, spec.ContainerPort, spec.Volume, spec.Cmd = m.Image, m.Port, in.Volume, m.Cmd
		spec.VolumeTarget, spec.Tmpfs, spec.CapAdd = m.DataDir, m.Tmpfs, m.CapAdd
		if env[m.PasswordEnv] == "" {
			// Defence in depth: never start a managed DB without auth.
			return RunResult{}, temporal.NewNonRetryableApplicationError("managed_password_empty", "PasswordMissing", nil)
		}
		spec.Env = merge(m.Env, env)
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
		legacy := store.IsLegacyBuildType(job.ServiceType)
		base := map[string]string{}
		if legacy || slices.Contains(job.Providers, "node") {
			base["NODE_ENV"] = "production"
		}
		appPort := 0 // app/image services only (Plan 4 Task 8); legacy types keep EXPOSE
		if !legacy {
			if appPort, err = appContainerPort(job.Settings.TargetPort, env); err != nil {
				return RunResult{}, err
			}
			base["PORT"] = strconv.Itoa(appPort) // the owner's own PORT (merged below) wins
		}
		spec.Env = merge(base, env)
		// Node-era env rows were never validated: fail before the slow pull.
		if err := spec.Validate(); err != nil {
			return RunResult{}, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidSpec", nil)
		}
		if err := a.Docker.Pull(ctx, spec.Image); err != nil {
			return RunResult{}, err
		}
		if legacy {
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
	msg := fmt.Sprintf("Image declares port %d (EXPOSE); the app was given PORT=%d. This is fine if the app reads PORT. "+
		"If it does not answer, set Target port to %d in Settings.", exposed[0], port, exposed[0])
	if err := a.Store.AddDeploymentWarning(ctx, job.DeploymentID, msg); err != nil {
		a.Log.Warn("recording the exposed-port warning failed", "deploymentId", job.DeploymentID, "serviceId", job.ServiceID, "error", err)
	}
}

// WaitHealthy polls a TCP probe until the container accepts connections or
// HealthTimeout passes.
func (a *Activities) WaitHealthy(ctx context.Context, in WaitInput) error {
	interval := a.Cfg.HealthInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	deadline := time.Now().Add(a.Cfg.HealthTimeout)
	for {
		activity.RecordHeartbeat(ctx, in.Host)
		err := a.Docker.Probe(ctx, in.Network, in.Host, in.Port)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s:%d not reachable after %s: %w", in.Host, in.Port, a.Cfg.HealthTimeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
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
	return a.Docker.Remove(ctx, name)
}

func (a *Activities) decryptedEnv(ctx context.Context, serviceID string) (map[string]string, error) {
	raw, err := a.Store.EnvMap(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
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
