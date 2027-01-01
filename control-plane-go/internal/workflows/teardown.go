package workflows

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// TeardownWorkflowID is unique per service. The starter uses
// ALLOW_DUPLICATE_FAILED_ONLY: a second delete event never starts a second run
// of a running or completed teardown, but restarts a failed or terminated one.
func TeardownWorkflowID(serviceID string) string { return "teardown-" + serviceID }

type TeardownInput struct {
	ServiceID string `json:"serviceId"`
	PurgeData bool   `json:"purgeData"`
}

// checkServiceID admits only cuid-shaped ids (runtime.ValidServiceID): the id
// goes into a container label filter, a volume name, a route file name and a
// host path.
func checkServiceID(id string) error {
	if !runtime.ValidServiceID(id) {
		return temporal.NewNonRetryableApplicationError("invalid service id", "InvalidInput", nil)
	}
	return nil
}

// teardownRetry retries without limit: teardown has no commit point and every
// step is idempotent, so retrying until the cause (Docker, nginx, Postgres) is
// fixed is correct, and a stuck teardown shows up as a running workflow with a
// failing activity. The interval caps at 5 minutes. Only InvalidInput and
// NotDeleted are permanent. There is deliberately no ScheduleToCloseTimeout.
var teardownRetry = &temporal.RetryPolicy{
	InitialInterval:        10 * time.Second,
	BackoffCoefficient:     2,
	MaximumInterval:        5 * time.Minute,
	MaximumAttempts:        0,
	NonRetryableErrorTypes: []string{"InvalidInput", "NotDeleted"},
}

func teardownOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{StartToCloseTimeout: 2 * time.Minute, RetryPolicy: teardownRetry}
}

// errorLogFromAttempt is the first attempt that logs at Error (earlier ones Warn).
const errorLogFromAttempt = 3

// recordTeardownFailure counts a failed attempt and logs it: Warn for the first
// attempts, Error from attempt 3 on, so a stuck teardown is visible.
func (a *Activities) recordTeardownFailure(step, serviceID string, attempt int32, err error) {
	a.Metrics.TeardownActivityFailed(step)
	if a.Log == nil {
		return
	}
	level := slog.LevelWarn
	if attempt >= errorLogFromAttempt {
		level = slog.LevelError
	}
	a.Log.Log(context.Background(), level, "teardown activity failed",
		"serviceId", clip(serviceID, 40), "step", step, "attempt", attempt, "err", err)
}

// teardownFailed passes err through after recording it. The counter also
// counts attempts that ended with a cancelled context (a worker restart or a
// StartToClose expiry); the 30-minute window of the alert absorbs those.
func (a *Activities) teardownFailed(ctx context.Context, step, serviceID string, err error) error {
	if err != nil {
		a.recordTeardownFailure(step, serviceID, activity.GetInfo(ctx).Attempt, err)
	}
	return err
}

// cancelOptions: CancelServiceDeploys waits for cancelled deploys to close and
// heartbeats while it does.
func cancelOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 6 * time.Minute, HeartbeatTimeout: time.Minute, RetryPolicy: teardownRetry,
	}
}

// TeardownWorkflow removes a deleted service's containers and route, and its
// data volume when PurgeData is set. The service row is already soft-deleted.
// First it stops the service's in-flight deploy workflows (a deploy past
// ClaimDeploy is not otherwise told about the delete), then it removes
// everything.
func TeardownWorkflow(ctx workflow.Context, in TeardownInput) error {
	var a *Activities
	if err := workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, cancelOptions()), a.CancelServiceDeploys, in).Get(ctx, nil); err != nil {
		return err
	}
	return workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, teardownOptions()), a.TeardownService, in).Get(ctx, nil)
}

// CancelServiceDeploys requests cancellation of the DeployWorkflow of every
// queued, building or deploying deployment of the service and waits until they
// have closed (their cleanup removes what they started). A workflow that does
// not exist yet or is gone is fine: a late one stops at LoadJob, which refuses
// deleted services. If one is still running after CancelWaitTimeout the
// activity fails (retryable) rather than let teardown race it.
func (a *Activities) CancelServiceDeploys(ctx context.Context, in TeardownInput) error {
	return a.teardownFailed(ctx, metrics.StepCancel, in.ServiceID, a.cancelServiceDeploys(ctx, in))
}

func (a *Activities) cancelServiceDeploys(ctx context.Context, in TeardownInput) error {
	if err := checkServiceID(in.ServiceID); err != nil {
		return err
	}
	// Same guard as TeardownService: only a soft-deleted service has its deploys cancelled.
	if _, err := a.deletedService(ctx, in.ServiceID); err != nil {
		if errors.Is(err, errNoService) {
			return nil
		}
		return err
	}
	ids, err := a.Store.ListOpenDeploymentIDs(ctx, in.ServiceID)
	if err != nil {
		return err
	}
	poll, wait := a.Cfg.CancelPollInterval, a.Cfg.CancelWaitTimeout
	if poll <= 0 {
		poll = time.Second
	}
	if wait <= 0 {
		wait = 3 * time.Minute
	}
	deadline := time.Now().Add(wait)
	for _, id := range ids {
		wfID := DeployWorkflowID(id)
		if err := a.Temporal.CancelWorkflow(ctx, wfID, ""); err != nil {
			var nf *serviceerror.NotFound
			if errors.As(err, &nf) {
				continue
			}
			return fmt.Errorf("cancel %s: %w", wfID, err)
		}
		for {
			activity.RecordHeartbeat(ctx, wfID)
			resp, err := a.Temporal.DescribeWorkflowExecution(ctx, wfID, "")
			var nf *serviceerror.NotFound
			if errors.As(err, &nf) {
				break
			}
			if err != nil {
				return fmt.Errorf("describe %s: %w", wfID, err)
			}
			if resp.GetWorkflowExecutionInfo().GetStatus() != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("deploy workflow %s still running after %s", wfID, wait)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(poll):
			}
		}
	}
	return nil
}

// errNoService marks a well-formed id with no Service row (a no-op success).
var errNoService = errors.New("service does not exist")

// deletedService loads the service in any state and refuses (non-retryable
// NotDeleted) one that is not soft-deleted, so a stray event can never touch a
// live service. errNoService means there is no such row.
func (a *Activities) deletedService(ctx context.Context, id string) (store.ServiceAnyState, error) {
	svc, err := a.Store.GetServiceAnyState(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.ServiceAnyState{}, errNoService
	}
	if err != nil {
		return store.ServiceAnyState{}, err
	}
	if svc.DeletedAt == nil {
		return store.ServiceAnyState{}, temporal.NewNonRetryableApplicationError("service is not deleted", "NotDeleted", nil)
	}
	return svc, nil
}

// TeardownService is idempotent: retries remove what is left, and a service
// that is already torn down succeeds. It refuses a service that is not
// soft-deleted, so a stray event can never remove a live service. The volume
// goes only for an exact PurgeData == true, and only the volume named after
// this (validated) service id.
func (a *Activities) TeardownService(ctx context.Context, in TeardownInput) error {
	return a.teardownFailed(ctx, metrics.StepTeardown, in.ServiceID, a.teardownService(ctx, in))
}

func (a *Activities) teardownService(ctx context.Context, in TeardownInput) error {
	if err := checkServiceID(in.ServiceID); err != nil {
		return err
	}
	svc, err := a.deletedService(ctx, in.ServiceID)
	if err != nil {
		if errors.Is(err, errNoService) {
			a.Log.Warn("teardown: service does not exist; nothing to do", "serviceId", in.ServiceID)
			return nil
		}
		return err
	}
	// SEC-3 (P2-7 fix round): an image service's containers go with their
	// anonymous volumes; named cp-vol-* volumes are never touched by -v.
	remove, removeAll := a.Docker.Remove, a.Docker.RemoveServiceContainers
	if svc.ServiceType == store.TypeImage {
		remove, removeAll = a.Docker.RemoveWithVolumes, a.Docker.RemoveServiceContainersWithVolumes
	}

	// Deployments still queued/building/deploying will never run now.
	if _, err := a.Store.FailOpenDeployments(ctx, in.ServiceID); err != nil {
		return err
	}
	live, err := a.Store.ListLiveDeployments(ctx, in.ServiceID, "")
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(live))
	for _, d := range live {
		if err := remove(ctx, ContainerName(d.ID)); err != nil {
			return err
		}
		ids = append(ids, d.ID)
	}
	// Containers no row points at (a cancelled deploy that had started one).
	if err := removeAll(ctx, in.ServiceID); err != nil {
		return err
	}
	if err := a.Store.MarkStopped(ctx, ids); err != nil {
		return err
	}
	if err := a.Router.RemoveRoute(ctx, in.ServiceID); err != nil {
		return err
	}
	if in.PurgeData {
		if err := a.Docker.RemoveVolume(ctx, VolumeName(in.ServiceID)); err != nil {
			return err
		}
		if err := a.removeLegacyData(in.ServiceID); err != nil {
			return err
		}
	}
	return a.Store.ScrubDeletedService(ctx, in.ServiceID, !in.PurgeData)
}

// removeLegacyData deletes the Node-era host directory <LegacyVolumeRoot>/<serviceId>
// (the only place EnsureVolume copies legacy data from by default). It goes
// through os.Root, so a symlink at that name is removed as a link and never
// followed out of the root. A missing root or directory is fine.
func (a *Activities) removeLegacyData(serviceID string) error {
	if a.Cfg.LegacyVolumeRoot == "" {
		return nil
	}
	root, err := os.OpenRoot(a.Cfg.LegacyVolumeRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(serviceID); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove legacy data: %w", err)
	}
	return nil
}
