package workflows_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/temporalproto"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"

	"infrapilot/internal/store"
	"infrapilot/internal/workflows"
)

// detectHistory is a real DetectWorkflow history (Plan 4 Task 11, the first
// version), written by TestE2ERecordDetectHistory and replayed by
// TestDetectWorkflowReplay. detectFailedHistory is the error path of the same
// version (Detect fails non-retryably, FinishDetect records
// detect_unavailable; fix round 1 STAFF-3), written by
// TestE2ERecordDetectFailedHistory.
const (
	detectHistory       = "testdata/detect_history.json"
	detectFailedHistory = "testdata/detect_history_failed.json"
)

// failRunPrefix makes the fake Detect fail non-retryably.
const failRunPrefix = "faildetect"

// fakeDetectActs stands in for the detect activities (same names as
// workflows.Activities' methods): an in-memory run row.
type fakeDetectActs struct {
	mu     sync.Mutex
	status map[string]string
	result map[string]json.RawMessage
	code   map[string]string
}

func (f *fakeDetectActs) StartDetect(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.status[id]; s != store.DetectQueued && s != store.DetectRunning {
		return false, nil
	}
	f.status[id] = store.DetectRunning
	return true, nil
}

func (f *fakeDetectActs) Detect(_ context.Context, id string) (workflows.DetectOutput, error) {
	if strings.HasPrefix(id, failRunPrefix) {
		return workflows.DetectOutput{}, temporal.NewNonRetryableApplicationError("detect run not found", "NotFound", nil)
	}
	return workflows.DetectOutput{Status: store.DetectDone, Result: json.RawMessage(`{"builder":"railpack","providers":["node"]}`)}, nil
}

func (f *fakeDetectActs) FinishDetect(_ context.Context, in workflows.FinishDetectInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[in.RunID], f.result[in.RunID], f.code[in.RunID] = in.Status, in.Result, in.Code
	return nil
}

func runDetect(t *testing.T, c client.Client, id string) (*fakeDetectActs, client.WorkflowRun) {
	t.Helper()
	tq := "e2e-detect-" + rid()
	acts := &fakeDetectActs{status: map[string]string{id: store.DetectQueued}, result: map[string]json.RawMessage{}, code: map[string]string{}}
	wk := worker.New(c, tq, worker.Options{Identity: "e2e-worker"})
	wk.RegisterWorkflow(workflows.DetectWorkflow)
	wk.RegisterActivity(acts)
	if err := wk.Start(); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	t.Cleanup(wk.Stop)
	run, err := c.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: workflows.DetectWorkflowID(id), TaskQueue: tq, WorkflowRunTimeout: workflows.DetectRunTimeout,
	}, workflows.DetectWorkflow, id)
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}
	t.Cleanup(func() { _ = c.TerminateWorkflow(context.Background(), run.GetID(), run.GetRunID(), "e2e cleanup") })
	if err := getWithin(t, run); err != nil {
		t.Fatalf("detect workflow: %v", err)
	}
	return acts, run
}

// A real server runs DetectWorkflow end to end: the run is started, detected
// and finished done.
func TestE2EDetectWorkflow(t *testing.T) {
	c := e2eClient(t)
	id := rid()
	acts, _ := runDetect(t, c, id)
	if acts.status[id] != store.DetectDone || string(acts.result[id]) == "" {
		t.Fatalf("run %s: %q %s", id, acts.status[id], acts.result[id])
	}
}

func TestE2ERecordDetectHistory(t *testing.T) {
	recordDetect(t, "RECORD_DETECT_HISTORY", detectHistory, "recordeddetect000001")
}

// The error path on a real server: the row ends failed / detect_unavailable.
func TestE2EDetectWorkflowErrorPath(t *testing.T) {
	c := e2eClient(t)
	id := failRunPrefix + rid()
	acts, _ := runDetect(t, c, id)
	if acts.status[id] != store.DetectFailed || len(acts.result[id]) != 0 {
		// FinishDetect gets Code, not Result, on the error path.
		t.Fatalf("run %s: %q %s", id, acts.status[id], acts.result[id])
	}
	if acts.code[id] != workflows.DetectCodeUnavailable {
		t.Fatalf("code %q", acts.code[id])
	}
}

func TestE2ERecordDetectFailedHistory(t *testing.T) {
	recordDetect(t, "RECORD_DETECT_FAILED_HISTORY", detectFailedHistory, failRunPrefix+"recorded0001")
}

func recordDetect(t *testing.T, env, file, id string) {
	t.Helper()
	_ = e2eAddr(t)
	if os.Getenv(env) != "1" {
		t.Skip("set " + env + "=1 to rewrite " + file)
	}
	c := e2eClient(t)
	_, run := runDetect(t, c, id)
	iter := c.GetWorkflowHistory(context.Background(), run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	b, err := temporalproto.CustomJSONMarshalOptions{Indent: "  "}.Marshal(historyFrom(t, iter))
	if err != nil {
		t.Fatal(err)
	}
	b = stickyName.ReplaceAll(b, []byte(`"name": "sticky-queue"`))
	if err := os.WriteFile(file, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}
