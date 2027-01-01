package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/worker/build"
)

// Detect preview (Plan 4 Task 11, CTO-3 ruling). The API writes a DetectRun
// row and a detect.requested outbox event in one transaction; the starter
// starts DetectWorkflow(runID). The workflow input is the run ID only: the
// repo URL (it may embed a token) and the variables are read inside the
// Detect activity, never carried in history. The result in history is the
// stored, scrubbed form (the same one the API serves the owner).

// Codes of a failed detect run (store.DetectFailure.Code) that the workflow
// sets itself; the Detect activity sets the others (detectCode).
const (
	DetectCodeUnavailable = "detect_unavailable"
	DetectCodeTimeout     = "detect_timeout"
)

// Detect timeouts. The Detect activity runs at most build.DetectBudget per
// attempt; retries share detectScheduleToClose; the run times out at
// DetectRunTimeout, which stays under store.DetectRunStale (5 min, after
// which the API answers an unfinished run as detect_timeout and the next
// POST replaces it). TestDetectTimeoutsFitTheStaleWindow pins the chain.
const (
	detectShortTimeout    = 5 * time.Second
	detectShortTotal      = 15 * time.Second
	detectScheduleToClose = build.DetectBudget + 10*time.Second
	DetectRunTimeout      = 4*time.Minute + 30*time.Second
	// detectStartMaxAge: a run older than this when StartDetect runs could
	// not finish inside store.DetectRunStale, so StartDetect finishes it as
	// detect_timeout instead of cloning (STAFF-1; outbox or worker lag).
	detectStartMaxAge = store.DetectRunStale - detectScheduleToClose - detectShortTotal
)

func detectShortOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{StartToCloseTimeout: detectShortTimeout, ScheduleToCloseTimeout: detectShortTotal,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2, MaximumAttempts: 4}}
}

// detectOptions: a retryable failure (a transient prepare exit 75, a network
// blip) is retried within detectScheduleToClose; the activity heartbeats, so
// a lost worker is noticed after HeartbeatTimeout.
func detectOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{StartToCloseTimeout: build.DetectBudget, ScheduleToCloseTimeout: detectScheduleToClose,
		HeartbeatTimeout: 30 * time.Second,
		RetryPolicy:      &temporal.RetryPolicy{InitialInterval: 5 * time.Second, BackoffCoefficient: 2, MaximumAttempts: 3}}
}

// DetectOutput is the Detect activity's result: the final status (done or
// failed) and the JSON stored as the run's result (the public DetectResult,
// or a store.DetectFailure).
type DetectOutput struct {
	Status string
	Result json.RawMessage `json:",omitempty"`
}

// FinishDetectInput is FinishDetect's input: Status and Result as Detect
// returned them, or Status failed with a Code the workflow chose (Result is
// then built from the code).
type FinishDetectInput struct {
	RunID  string
	Status string
	Code   string          `json:",omitempty"`
	Result json.RawMessage `json:",omitempty"`
}

// DetectWorkflow runs one detect run: StartDetect (queued → running; a
// finished or deleted run ends here), Detect, FinishDetect. A Detect failure
// after its retries is stored as detect_unavailable, a timeout or a
// cancellation as detect_timeout.
func DetectWorkflow(ctx workflow.Context, runID string) error {
	var a *Activities
	short := workflow.WithActivityOptions(ctx, detectShortOptions())
	var started bool
	if err := workflow.ExecuteActivity(short, a.StartDetect, runID).Get(ctx, &started); err != nil {
		return err
	}
	if !started {
		return nil // superseded or already finished
	}
	var out DetectOutput
	err := workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, detectOptions()), a.Detect, runID).Get(ctx, &out)
	fin := FinishDetectInput{RunID: runID, Status: out.Status, Result: out.Result}
	if err != nil {
		code := DetectCodeUnavailable
		if temporal.IsTimeoutError(err) || temporal.IsCanceledError(err) || ctx.Err() != nil {
			code = DetectCodeTimeout
		}
		workflow.GetLogger(ctx).Warn("detect failed", "detectRunId", runID, "code", code, "error", err)
		fin = FinishDetectInput{RunID: runID, Status: store.DetectFailed, Code: code}
	}
	// FinishDetect always runs on a disconnected context, so a cancel during
	// Detect or during FinishDetect itself still records the outcome and the
	// card stops polling (STAFF-2). Not covered, by design: a cancel or a
	// failure during StartDetect, and a FinishDetect that fails after its
	// retries; the row then stays unfinished and the API answers it as
	// detect_timeout once it is older than store.DetectRunStale. Nothing in
	// the product cancels detect-* workflows today.
	dc, _ := workflow.NewDisconnectedContext(ctx)
	finCtx := workflow.WithActivityOptions(dc, detectShortOptions())
	return workflow.ExecuteActivity(finCtx, a.FinishDetect, fin).Get(finCtx, nil)
}

// StartDetect moves the run to running; false means it is finished or gone
// (a newer POST replaced it), so there is nothing to do.
func (a *Activities) StartDetect(ctx context.Context, runID string) (bool, error) {
	if !deploymentIDPattern.MatchString(runID) {
		return false, temporal.NewNonRetryableApplicationError("detect run id is not a cuid", "InvalidInput", nil)
	}
	started, err := a.Store.StartDetectRun(ctx, runID, detectStartMaxAge)
	if err == nil && !started {
		a.Log.Info("detect run not started: finished, replaced or too old", "detectRunId", runID)
	}
	return started, err
}

// Detect clones the service's repo (branch tip) through the build's guarded
// clone path and runs Detect on it, like a build would, without building.
// Failures the same source would repeat are returned as a failed output
// (not an error); other errors are retried by Temporal.
func (a *Activities) Detect(ctx context.Context, runID string) (DetectOutput, error) {
	if !deploymentIDPattern.MatchString(runID) {
		return DetectOutput{}, temporal.NewNonRetryableApplicationError("detect run id is not a cuid", "InvalidInput", nil)
	}
	run, err := a.Store.GetDetectRun(ctx, runID)
	if errors.Is(err, store.ErrNotFound) {
		return DetectOutput{}, notFound("detect run", err)
	}
	if err != nil {
		return DetectOutput{}, err
	}
	svc, err := a.Store.GetService(ctx, run.ServiceID)
	if errors.Is(err, store.ErrNotFound) {
		return DetectOutput{}, notFound("service", err)
	}
	if err != nil {
		return DetectOutput{}, err
	}
	log := a.Log.With("detectRunId", runID, "serviceId", svc.ID)
	if svc.RepoURL == nil || *svc.RepoURL == "" || !store.NeedsRepo(svc.ServiceType) {
		return failedDetect("invalid_build_source", "This service is not built from a repository.")
	}
	if a.Detector == nil {
		return DetectOutput{}, temporal.NewNonRetryableApplicationError("worker_misconfigured", "WorkerMisconfigured", nil)
	}
	// Plaintext stays in this activity: DetectRepo passes the names to
	// prepare and scrubs the values from everything it returns.
	env, err := a.decryptedEnv(ctx, svc.ID)
	if err != nil {
		return DetectOutput{}, err
	}
	// Plan 5 (T1-7): the checked ids, not the stored ones GetService returns.
	repoID, installationID, err := a.Store.ServiceGithubAccess(ctx, svc.ID)
	if errors.Is(err, store.ErrNotFound) {
		return DetectOutput{}, notFound("service", err)
	}
	if err != nil {
		return DetectOutput{}, err
	}
	stop := keepAlive(ctx, 10*time.Second, "detecting")
	defer stop()

	log.Info("detect preview started")
	res, err := a.Detector.DetectRepo(ctx, build.RepoSpec{
		RepoURL: *svc.RepoURL, Branch: svc.Branch, ServiceType: svc.ServiceType, ServiceID: svc.ID,
		WorkDir: filepath.Join(a.Cfg.BuildWorkdir, "detect-"+runID), Settings: svc.Settings, BuildEnv: env,
		GithubInstallationID: installationID, GithubRepoID: repoID,
	})
	summary := !a.BuildLogsFull
	if err != nil {
		if ctx.Err() != nil {
			return DetectOutput{}, ctx.Err()
		}
		code := detectCode(err)
		if code == "" {
			log.Warn("detect preview failed, retrying", "error", err.Error()) // scrubbed by the builder
			return DetectOutput{}, err
		}
		log.Info("detect preview failed", "code", code)
		var hints []string
		for _, h := range failureLines(err, nil, summary, true) {
			hints = append(hints, strings.TrimSuffix(h.Text, " ["+code+"]"))
		}
		return failedDetect(code, hints...)
	}
	if summary {
		// Task 7 ruling 2: outside full build logs raw hints never reach the
		// stored form, so neither the card nor the database sees them.
		res = res.WithoutRawHints()
	}
	if svc.ServiceType == store.TypeDocker {
		res.LegacyImagePorts = a.legacyImagePorts(ctx, log, svc.ID)
	}
	info, err := res.BuildInfo() // the public JSON, capped at 64 KiB (SEC-4)
	if err != nil {
		return DetectOutput{}, temporal.NewNonRetryableApplicationError(err.Error(), "BuildInfo", nil)
	}
	log.Info("detect preview done", "builder", res.Builder, "providers", res.Providers)
	return DetectOutput{Status: store.DetectDone, Result: info}, nil
}

// legacyPortsTimeout bounds the lookup (inspect, pull, inspect), so a slow
// pull cannot fail the detect run it only adds a field to (STAFF-3).
var legacyPortsTimeout = 60 * time.Second

// legacyImagePorts is the EXPOSEd ports of a legacy docker service's last
// deployed image (Plan 4 Task 13, Task 8 PROD-2: the conversion proposes the
// single one as the target port): [] when the image EXPOSEs none, nil when
// the service never deployed or the image cannot be inspected (not even after
// a pull from the registry), or when the lookup takes longer than
// legacyPortsTimeout. Best effort: a failure only drops the field.
func (a *Activities) legacyImagePorts(ctx context.Context, log *slog.Logger, serviceID string) *[]int {
	ctx, cancel := context.WithTimeout(ctx, legacyPortsTimeout)
	defer cancel()
	image, err := a.Store.LastDeployedImage(ctx, serviceID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Warn("detect preview: reading the last deployed image failed", "error", err)
		}
		return nil
	}
	ports, err := a.Docker.ExposedPorts(ctx, image)
	if err != nil && !errors.Is(err, runtime.ErrNoExposedPorts) && ctx.Err() == nil {
		// Not on this host any more (pruned): pull it from the registry once.
		if perr := a.Docker.Pull(ctx, image); perr == nil {
			ports, err = a.Docker.ExposedPorts(ctx, image)
		}
	}
	switch {
	case errors.Is(err, runtime.ErrNoExposedPorts):
		return &[]int{}
	case err != nil && ctx.Err() != nil:
		return nil // timed out (or the activity ended): no field, no noise
	case err != nil:
		log.Warn("detect preview: the last deployed image's ports are unknown")
		return nil
	}
	return &ports
}

// failedDetect is a failed output with its code and hints.
func failedDetect(code string, hints ...string) (DetectOutput, error) {
	if hints == nil {
		hints = []string{}
	}
	b, err := json.Marshal(store.DetectFailure{Code: code, Hints: hints})
	if err != nil {
		return DetectOutput{}, err
	}
	return DetectOutput{Status: store.DetectFailed, Result: b}, nil
}

// detectCode maps DetectRepo's errors that the same source would repeat to
// the run's failure code (Task 4 review STAFF-4); "" means retryable. The
// order follows buildError: ErrSymlinkEscape and ErrInvalidRoot wrap
// gitsrc.ErrInvalid. NXDOMAIN and a forbidden host share repo_unreachable
// (Task 7 ruling 4).
func detectCode(err error) string {
	var df *build.ErrDetectFailed
	var tl *build.RepoTooLargeError
	var ru *build.RepoUnreachableError
	var re *gitsrc.ResolveError
	switch {
	case errors.Is(err, github.ErrAccessRevoked):
		return "github_access_revoked"
	case errors.Is(err, build.ErrSymlinkEscape):
		return "invalid_build_source"
	case errors.Is(err, build.ErrInvalidRoot):
		return "invalid_root_directory"
	case errors.Is(err, gitsrc.ErrHostForbidden), errors.As(err, &ru), errors.As(err, &re) && re.NotFound:
		return "repo_unreachable"
	case errors.Is(err, gitsrc.ErrInvalid):
		return "invalid_build_source"
	case errors.As(err, &df):
		return "detect_failed"
	case errors.Is(err, build.ErrWorkerMisconfigured):
		return "worker_misconfigured"
	case errors.As(err, &tl):
		return "repo_too_large"
	}
	return ""
}

// FinishDetect stores the run's final status and result. A run that a newer
// POST deleted is superseded: nothing to store, and not an error (STAFF-6).
func (a *Activities) FinishDetect(ctx context.Context, in FinishDetectInput) error {
	result := in.Result
	if in.Code != "" {
		out, err := failedDetect(in.Code)
		if err != nil {
			return err
		}
		result = out.Result
	}
	err := a.Store.FinishDetectRun(ctx, in.RunID, in.Status, result)
	if errors.Is(err, store.ErrNotFound) {
		a.Log.Info("detect run superseded", "detectRunId", in.RunID)
		return nil
	}
	if err == nil {
		outcome := in.Status
		if in.Status == store.DetectFailed {
			var f store.DetectFailure
			_ = json.Unmarshal(result, &f)
			outcome = f.Code
		}
		a.Metrics.DetectFinished(outcome)
	}
	return err
}
