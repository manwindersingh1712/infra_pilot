package workflows_test

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"

	"infrapilot/internal/workflows"
)

// recordedHistory is the file TestE2ERecordDeployHistory writes: a history of
// the newest DeployWorkflow version.
const recordedHistory = "testdata/deploy_history_predeploy.json"

// replayedHistories are real DeployWorkflow histories, one per workflow
// version, all recorded from a real Temporal server:
//   - deploy_history.json: before Plan 4 Task 5 (BuildImage returned the
//     image string; no "build-info" marker);
//   - deploy_history_build_info.json: "build-info" version 1 (BuildOutput,
//     MarkBuilt with builder and info);
//   - deploy_history_port_discovery.json: "port-discovery" version 1
//     (WaitHealthy returns a WaitResult; its port is routed and stored);
//   - deploy_history_predeploy.json: "predeploy" version 1 (PreDeploy before
//     RunContainer; WaitInput carries the health check path and timeout).
//   - deploy_history_image_service.json: an image service, "image-service"
//     version 1 (PullImage and MarkBuilt instead of the build; Plan 4 P2-7).
var replayedHistories = []string{"testdata/deploy_history.json", "testdata/deploy_history_build_info.json",
	"testdata/deploy_history_port_discovery.json", recordedHistory, imageHistory}

// imageHistory is the file TestE2ERecordImageDeployHistory writes.
const imageHistory = "testdata/deploy_history_image_service.json"

// TestDeployWorkflowReplay replays every recorded history against the current
// DeployWorkflow. It needs no server. A failure means the workflow code
// changed in a way that breaks running workflows (non-determinism): version
// the change with workflow.GetVersion and record a history of the new version
// (scripts/e2e-temporal.sh --record, after pointing recordedHistory at a new
// file); never re-record an old version's file.
func TestDeployWorkflowReplay(t *testing.T) {
	for _, h := range replayedHistories {
		t.Run(filepath.Base(h), func(t *testing.T) {
			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflow(workflows.DeployWorkflow)
			if err := r.ReplayWorkflowHistoryFromJSONFile(log.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h); err != nil {
				t.Fatalf("replay: %v", err)
			}
		})
	}
}

// TestDetectWorkflowReplay replays the recorded DetectWorkflow histories
// (Plan 4 Task 11, first version: the happy path and the error path). A change to DetectWorkflow that fails it
// needs workflow.GetVersion and a new recorded history
// (RECORD_DETECT_HISTORY=1 scripts/e2e-temporal.sh, pointing detectHistory
// at a new file); never re-record an old version's file.
func TestDetectWorkflowReplay(t *testing.T) {
	for _, h := range []string{detectHistory, detectFailedHistory} {
		t.Run(filepath.Base(h), func(t *testing.T) {
			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflow(workflows.DetectWorkflow)
			if err := r.ReplayWorkflowHistoryFromJSONFile(log.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h); err != nil {
				t.Fatalf("replay: %v", err)
			}
		})
	}
}
