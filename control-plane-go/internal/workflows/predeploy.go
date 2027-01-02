package workflows

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"go.temporal.io/sdk/temporal"

	"infrapilot/internal/logs"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/worker/build"
)

// Log sources of the deploy phase (Plan 4 Task 10; one rule, fix round 1
// STAFF-4): the pre-deploy command's output and the lines about the command
// itself (running, finished, exit code, timeout, could not start) go under
// "predeploy"; Infra Pilot's sentences about the service's variables or
// settings and about the health check go under "system", whichever step
// failed, next to the worker's notes on the container stream.
const (
	sourcePreDeploy = "predeploy"
	sourceSystem    = "system"
)

// defaultPreDeployTimeout caps the pre-deploy command (CTO-6 ruling: the
// command gets 10 min inside preDeployOptions' 15 min StartToClose, which
// also covers the image pull). ActivityConfig.PreDeployTimeout may lower it.
const defaultPreDeployTimeout = 10 * time.Minute

// deployNoticeTimeout bounds one deploy-phase notice write, like the build
// log sink's writes.
const deployNoticeTimeout = 2 * time.Second

// Tenant-visible sentences of deploy-phase [error] lines (Task 8 STAFF-1
// (b), Task 10). Fixed text only: never a variable's value, the command or
// docker's own error text. lib/errors.ts (Task 12) uses the same codes.
const (
	msgInvalidPortVar    = "The PORT variable must be a whole number from 1 to 65535. Fix it in Variables. [invalid_port_variable]"
	msgInvalidTargetPort = "Target port must be a whole number from 1 to 65535. Fix it in Settings. [invalid_target_port]"
	msgInvalidSpec       = "A variable has a name or value the container cannot take (names: letters, digits, _ . -; values: one line of valid text). Fix it in Variables. [invalid_spec]"
	msgHealthProbeBroken = "Health check failed: the health probe could not run; this is not a problem with your app. Try deploying again."
	msgNoOutput          = "[info] The container printed nothing."
	hintAppExit137       = "[hint] Exit code 137 usually means the app ran out of memory (the container memory limit applies)."
	tagHealthFailed      = " [health_check_failed]"
	msgPreDeployStart    = "[info] Running the pre-deploy command."
	msgPreDeployDone     = "[info] The pre-deploy command finished."
	msgPreDeployServer   = "The pre-deploy command could not be started on the server; this is not a problem with your app. Try deploying again. [predeploy_failed]"
	notStartedSuffix     = " The new version was not started; the previous deployment, if any, keeps serving. [predeploy_failed]"
	hintExit137          = "[hint] Exit code 137 means the command was killed, usually because it ran out of memory (the container memory limit applies)."
	hintExitShellTail    = " The pre-deploy command runs as sh -c in your image, without its ENTRYPOINT: the image needs sh, and the command must be on its PATH."
)

// exitHint is the fixed [hint] line for a well-known exit code of the
// pre-deploy command (Product D5.4), "" for others. Fixed text only.
func exitHint(code int) string {
	switch code {
	case 127:
		return "[hint] Exit code 127 means a command was not found (126: not executable)." + hintExitShellTail
	case 126:
		return "[hint] Exit code 126 means a command could not be executed (127: not found)." + hintExitShellTail
	case 137:
		return hintExit137
	}
	return ""
}

// humanDuration writes a duration for tenant text (Product D5.1): whole
// seconds below 2 minutes ("60s", "15s"), whole minutes from there ("10
// minutes"), seconds when the minutes are not whole ("150s"). Never Go's
// "1m0s".
func humanDuration(d time.Duration) string {
	if d < time.Second {
		return d.String() // only in tests: every configured timeout is at least 1 s
	}
	sec := int64(d.Round(time.Second) / time.Second)
	if sec >= 120 && sec%60 == 0 {
		return fmt.Sprintf("%d minutes", sec/60)
	}
	return fmt.Sprintf("%ds", sec)
}

// deployFailureLine is the [error] sentence of a non-retryable deploy-phase
// failure caused by the service's own variables or settings, by error type;
// "" for any other error.
func deployFailureLine(err error) string {
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() {
		return ""
	}
	switch appErr.Type() {
	case "InvalidPortVariable":
		return msgInvalidPortVar
	case "InvalidTargetPort":
		return msgInvalidTargetPort
	case "InvalidSpec":
		return msgInvalidSpec
	}
	return imageFailureLine(err)
}

// deployNotice writes one of Infra Pilot's own lines ("[error] ...",
// "[info] ...") to the deployment's log through BuildLogs (nil writes
// nothing). Bounded by deployNoticeTimeout; a failure is logged and never
// fails the deploy. A cancelled activity (teardown) writes nothing.
func (a *Activities) deployNotice(ctx context.Context, deploymentID, serviceID, source, msg string) {
	if a.BuildLogs == nil || ctx.Err() != nil {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deployNoticeTimeout)
	defer cancel()
	e := logs.Entry{DeploymentID: deploymentID, Source: source, Message: msg, Timestamp: logs.FormatTime(time.Now())}
	if err := a.BuildLogs.Write(wctx, e); err != nil {
		a.Log.Warn("writing a deploy log line failed", "deploymentId", deploymentID, "serviceId", serviceID, "error", err)
	}
}

// PreDeploy runs the service's pre-deploy command (settings
// preDeployCommand, Railway's "pre-deploy command", usually a migration) in a
// one-shot container of the new image, before the new container starts
// (Plan 4 Task 10). It gets the app's env (appEnv: the same PORT and
// NODE_ENV), the project network (so it reaches the databases), the usual
// limits and capabilities, and a 10 min cap. The command runs as
// `sh -c <command>` inside the container (the image's entrypoint is
// replaced); the worker runs no shell and never logs the command or puts it
// in an error.
//
// Output goes to the deployment's log under "predeploy", scrubbed of the
// service's variable values. A non-zero exit is the non-retryable
// "predeploy_failed: exit <n>"; preDeployOptions allows one attempt anyway
// (CTO-6: a migration must not be re-run blindly). Managed services and a
// job without a command do nothing.
func (a *Activities) PreDeploy(ctx context.Context, in PreDeployInput) error {
	job := in.Job
	if job.Settings.PreDeployCommand == nil || store.IsManaged(job.ServiceType) {
		return nil
	}
	err := a.preDeploy(ctx, in)
	var appErr *temporal.ApplicationError
	switch {
	case err == nil, ctx.Err() != nil, errors.Is(err, context.Canceled):
	case deployFailureLine(err) != "":
		// The service's variables or settings: "system", as from RunContainer.
		a.deployNotice(ctx, job.DeploymentID, job.ServiceID, sourceSystem, "[error] "+deployFailureLine(err))
	case errors.As(err, &appErr) && appErr.Type() == "PreDeployFailed":
		// preDeploy wrote its own line.
	default:
		a.deployNotice(ctx, job.DeploymentID, job.ServiceID, sourcePreDeploy, "[error] "+msgPreDeployServer)
	}
	return err
}

func (a *Activities) preDeploy(ctx context.Context, in PreDeployInput) error {
	job := in.Job
	// With the worker's 5 s heartbeat throttle cap, a teardown's cancel
	// arrives within about 5 s (Verifier OBS-1, R2-3).
	stop := keepAlive(ctx, 5*time.Second, "pre-deploy")
	defer stop()
	if job.Image == nil {
		return temporal.NewNonRetryableApplicationError("image_not_built_yet", "ImageMissing", nil)
	}
	env, refScrub, err := a.deployEnv(ctx, job) // plaintext stays in this activity
	if err != nil {
		return err
	}
	spec := runtime.RunSpec{
		Image: *job.Image, Name: PreDeployContainerName(job.DeploymentID), Network: in.Network,
		Labels: containerLabels(job), CapAdd: TenantCaps,
	}
	// Fails with invalid_port_variable / invalid_target_port before the
	// command runs, like RunContainer would.
	if spec.Env, _, err = appEnv(job, env, a.systemVars(ctx, job)); err != nil {
		return err
	}
	if err := spec.Validate(); err != nil {
		return temporal.NewNonRetryableApplicationError(err.Error(), "InvalidSpec", nil)
	}
	// The command has not run yet, so a failed pull is retried here
	// (STAFF-6); the activity itself has one attempt (CTO-6).
	pull := a.Docker.Pull
	if job.ServiceType == store.TypeImage {
		// SEC-5: the registry host is checked before every pull (P2-7), per
		// attempt (fix round, STAFF-1: a DNS blip is retried like the pull);
		// then the open-registry check and the tenant context (SEC-1/SEC-2).
		pull = func(ctx context.Context, image string) error { return a.guardedTenantPull(ctx, job.ServiceID, image) }
		spec.Tenant = true
	}
	if err := a.pullWithRetry(ctx, spec.Image, pull); err != nil {
		return err
	}

	scrub := append(slices.Collect(maps.Values(env)), refScrub...) // P2-6 STAFF-2 (a)
	var sink build.LogSink = build.NopSink{}
	var out io.WriteCloser = nopWriteCloser{}
	if a.BuildLogs != nil {
		s := build.NewOutputSink(a.BuildLogs, job.DeploymentID, sourcePreDeploy, "pre-deploy", scrub)
		defer s.Close()
		sink, out = s, build.NewOutputWriter(s, sourcePreDeploy, scrub)
	}
	// The command's cap ends before the activity's StartToClose (a slow pull
	// eats into it), so the timeout branch and its [error] line always win
	// (STAFF-3).
	dl, hasDL := ctx.Deadline()
	timeout := commandTimeout(a.preDeployTimeout(), dl, hasDL, time.Now())
	if timeout < minPreDeployRun {
		sink.Notice(sourcePreDeploy, "[error] "+msgPreDeployServer, false)
		return temporal.NewNonRetryableApplicationError("predeploy_failed: not enough time left to run the command", "PreDeployFailed", nil)
	}
	sink.Notice(sourcePreDeploy, msgPreDeployStart, false)
	code, err := a.Docker.RunOnce(ctx, spec, []string{"sh", "-c", *job.Settings.PreDeployCommand}, timeout, out)
	_ = out.Close()
	switch {
	case errors.Is(err, runtime.ErrRunOnceTimeout):
		sink.Notice(sourcePreDeploy, fmt.Sprintf("[error] The pre-deploy command ran longer than %s and was stopped.", humanDuration(timeout))+notStartedSuffix, false)
		return temporal.NewNonRetryableApplicationError(fmt.Sprintf("predeploy_failed: timed out after %s", humanDuration(timeout)), "PreDeployFailed", nil)
	case err != nil:
		return err // docker's failure or a cancel; never the command's output
	case code != 0:
		sink.Notice(sourcePreDeploy, fmt.Sprintf("[error] The pre-deploy command exited with code %d.", code)+notStartedSuffix, false)
		if h := exitHint(code); h != "" {
			sink.Notice(sourcePreDeploy, h, false)
		}
		return temporal.NewNonRetryableApplicationError(fmt.Sprintf("predeploy_failed: exit %d", code), "PreDeployFailed", nil)
	}
	sink.Notice(sourcePreDeploy, msgPreDeployDone, false)
	a.Log.Info("pre-deploy command finished", "deploymentId", job.DeploymentID, "serviceId", job.ServiceID)
	return nil
}

// preDeployMargin is kept between the command's cap and the activity's
// deadline (room to remove the container and write the [error] line);
// minPreDeployRun is the least time a command is started with.
const (
	preDeployMargin = 30 * time.Second
	minPreDeployRun = 30 * time.Second
)

// commandTimeout is the pre-deploy command's cap: max, but never closer than
// preDeployMargin to the activity's deadline.
func commandTimeout(maxRun time.Duration, deadline time.Time, hasDeadline bool, now time.Time) time.Duration {
	if !hasDeadline {
		return maxRun
	}
	return min(maxRun, deadline.Sub(now)-preDeployMargin)
}

// pullAttempts bounds PreDeploy's own pull retries.
const pullAttempts = 3

// pullWithRetry pulls image up to pullAttempts times, waiting
// PreDeployPullBackoff (default 5 s) times the attempt number in between.
// A non-retryable error (a refused image: guard, open registry) returns at
// once.
func (a *Activities) pullWithRetry(ctx context.Context, image string, pull func(context.Context, string) error) error {
	backoff := a.Cfg.PreDeployPullBackoff
	if backoff <= 0 {
		backoff = 5 * time.Second
	}
	var err error
	for i := 1; i <= pullAttempts; i++ {
		if err = pull(ctx, image); err == nil || ctx.Err() != nil || isNonRetryableErr(err) {
			return err
		}
		if i < pullAttempts {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(i) * backoff):
			}
		}
	}
	return err
}

func (a *Activities) preDeployTimeout() time.Duration {
	if t := a.Cfg.PreDeployTimeout; t > 0 && t < defaultPreDeployTimeout {
		return t
	}
	return defaultPreDeployTimeout
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }
