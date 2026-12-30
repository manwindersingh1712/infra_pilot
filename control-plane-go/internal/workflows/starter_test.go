package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/lucsky/cuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"infrapilot/internal/store"
)

// Fixture ids shaped like real cuids (lowercase alphanumeric, 25 chars).
const (
	depID = "cm0a1b2c3d4e5f6g7h8i9j0k1"
	dep9  = "cm9a1b2c3d4e5f6g7h8i9j0k9"
)

// fakeClient records ExecuteWorkflow calls. The embedded nil interface makes
// any other client method panic, so a test notices if the starter calls one.
type fakeClient struct {
	client.Client
	mu   sync.Mutex
	opts []client.StartWorkflowOptions
	args [][]any
	err  error
}

func (f *fakeClient) ExecuteWorkflow(_ context.Context, o client.StartWorkflowOptions, _ any, args ...any) (client.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opts = append(f.opts, o)
	f.args = append(f.args, args)
	return nil, f.err
}

func TestStarterStartsDeployWorkflowForBothEventTypes(t *testing.T) {
	for _, typ := range []string{store.EventBuildRequested, store.EventDeployRequested} {
		fc := &fakeClient{}
		s := Starter{Client: fc}
		if err := s.Start(context.Background(), typ, []byte(`{"deploymentId":"`+depID+`"}`)); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if len(fc.opts) != 1 {
			t.Fatalf("%s: %d starts", typ, len(fc.opts))
		}
		o := fc.opts[0]
		if o.ID != DeployWorkflowID(depID) || o.ID != "deploy-"+depID || o.TaskQueue != TaskQueue ||
			o.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE {
			t.Fatalf("%s: options %+v", typ, o)
		}
		if len(fc.args[0]) != 1 || fc.args[0][0] != depID {
			t.Fatalf("%s: args %v", typ, fc.args[0])
		}
	}
}

func TestStarterTreatsAlreadyStartedAsSuccess(t *testing.T) {
	already := serviceerror.NewWorkflowExecutionAlreadyStarted("exists", "req", "run")
	s := Starter{Client: &fakeClient{err: already}}
	if err := s.Start(context.Background(), store.EventDeployRequested, []byte(`{"deploymentId":"`+depID+`"}`)); err != nil {
		t.Fatalf("already started must be success, got %v", err)
	}
	// Wrapped errors count too.
	s = Starter{Client: &fakeClient{err: errors.Join(errors.New("ctx"), already)}}
	if err := s.Start(context.Background(), store.EventBuildRequested, []byte(`{"deploymentId":"`+depID+`"}`)); err != nil {
		t.Fatalf("wrapped already started must be success, got %v", err)
	}
}

func TestStarterReturnsOtherErrorsWithDeploymentID(t *testing.T) {
	boom := errors.New("frontend unavailable")
	s := Starter{Client: &fakeClient{err: boom}}
	err := s.Start(context.Background(), store.EventBuildRequested, []byte(`{"deploymentId":"`+dep9+`"}`))
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), dep9) {
		t.Fatalf("err = %v", err)
	}
}

func TestStarterRejectsPoisonEvents(t *testing.T) {
	fc := &fakeClient{}
	s := Starter{Client: fc}
	cases := map[string][2]string{
		"unknown type":  {"unknown.event", `{"deploymentId":"` + depID + `"}`},
		"empty object":  {store.EventBuildRequested, `{}`},
		"not an object": {store.EventBuildRequested, `"dep-1"`},
		"array":         {store.EventBuildRequested, `[]`},
		"malformed":     {store.EventBuildRequested, `{"deploymentId":`},
		"empty id":      {store.EventDeployRequested, `{"deploymentId":""}`},
		"non-string id": {store.EventDeployRequested, `{"deploymentId":7}`},
	}
	for name, c := range cases {
		if err := s.Start(context.Background(), c[0], []byte(c[1])); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if len(fc.opts) != 0 {
		t.Fatalf("poison events started %d workflows", len(fc.opts))
	}
}

func TestStarterRejectsMalformedDeploymentIDsPermanently(t *testing.T) {
	long := strings.Repeat("a", 5000)
	for name, id := range map[string]string{
		"short legacy":  "dep-1",
		"uppercase":     strings.ToUpper(depID),
		"path":          "../../etc/passwd" + depID,
		"control chars": "abc\u001b[31m\ndef" + depID,
		"too long":      long,
		"space":         depID + " x",
		"unicode":       "cm0a1b2c3d4e5f6g7h8i9jé1",
	} {
		fc := &fakeClient{}
		payload, _ := json.Marshal(map[string]string{"deploymentId": id})
		err := Starter{Client: fc}.Start(context.Background(), store.EventBuildRequested, payload)
		if !errors.Is(err, store.ErrOutboxPermanent) {
			t.Errorf("%s: err = %v, want ErrOutboxPermanent", name, err)
			continue
		}
		if len(fc.opts) != 0 {
			t.Errorf("%s: Start reached Temporal", name)
		}
		msg := err.Error()
		if len(msg) > 200 {
			t.Errorf("%s: error text is %d bytes, must cap the echoed id", name, len(msg))
		}
		for _, r := range msg {
			if r < 0x20 || r == 0x7f {
				t.Errorf("%s: error text has control char %q", name, r)
			}
		}
	}
}

func TestRealCuidsPassTheIDCheck(t *testing.T) {
	for range 50 {
		fc := &fakeClient{}
		id := cuid.New()
		if err := (Starter{Client: fc}).Start(context.Background(), store.EventBuildRequested, []byte(`{"deploymentId":"`+id+`"}`)); err != nil {
			t.Fatalf("cuid %q rejected: %v", id, err)
		}
	}
}

const svcID = "cm1a1b2c3d4e5f6g7h8i9j0k1"

func TestStarterStartsTeardownOnce(t *testing.T) {
	for payload, purge := range map[string]bool{
		`{"serviceId":"` + svcID + `","purgeData":true}`:  true,
		`{"serviceId":"` + svcID + `","purgeData":false}`: false,
		`{"serviceId":"` + svcID + `"}`:                   false,
	} {
		fc := &fakeClient{}
		if err := (Starter{Client: fc}).Start(context.Background(), store.EventTeardownRequested, []byte(payload)); err != nil {
			t.Fatalf("%s: %v", payload, err)
		}
		o := fc.opts[0]
		// Teardown is restartable after a failed run; a completed one stays unique.
		if o.ID != "teardown-"+svcID || o.TaskQueue != TaskQueue ||
			o.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY {
			t.Fatalf("options %+v", o)
		}
		if in, ok := fc.args[0][0].(TeardownInput); !ok || in.ServiceID != svcID || in.PurgeData != purge {
			t.Fatalf("%s: args %+v", payload, fc.args[0])
		}
	}
	// A second event for the same service maps to the same workflow ID, and the
	// server's "already started" is success.
	already := serviceerror.NewWorkflowExecutionAlreadyStarted("exists", "req", "run")
	if err := (Starter{Client: &fakeClient{err: already}}).Start(context.Background(), store.EventTeardownRequested, []byte(`{"serviceId":"`+svcID+`"}`)); err != nil {
		t.Fatal(err)
	}
}

func TestStarterRejectsBadTeardownPayloadsPermanently(t *testing.T) {
	for name, payload := range map[string]string{
		"empty":            `{}`,
		"not object":       `"x"`,
		"malformed":        `{"serviceId":`,
		"bad id":           `{"serviceId":"../etc"}`,
		"uppercase id":     `{"serviceId":"` + "CM1A1B2C3D4E5F6G7H8I9J0K1" + `"}`,
		"unknown field":    `{"serviceId":"` + svcID + `","volume":"cp-vol-other"}`,
		"trailing data":    `{"serviceId":"` + svcID + `"} {}`,
		"duplicate purge":  `{"serviceId":"` + svcID + `","purgeData":false,"purgeData":true}`,
		"deployment shape": `{"deploymentId":"` + depID + `"}`,
	} {
		fc := &fakeClient{}
		err := (Starter{Client: fc}).Start(context.Background(), store.EventTeardownRequested, []byte(payload))
		if !errors.Is(err, store.ErrOutboxPermanent) {
			t.Errorf("%s: err = %v, want ErrOutboxPermanent", name, err)
		}
		if len(fc.opts) != 0 {
			t.Errorf("%s: started a workflow", name)
		}
	}
}

func TestStarterTaskQueueOverride(t *testing.T) {
	fc := &fakeClient{}
	if err := (Starter{Client: fc, TaskQueue: "tq-x"}).Start(context.Background(), store.EventTeardownRequested, []byte(`{"serviceId":"`+svcID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if fc.opts[0].TaskQueue != "tq-x" {
		t.Fatalf("task queue %q", fc.opts[0].TaskQueue)
	}
}

func TestStarterLogsServiceIDOfRejectedTeardownEvent(t *testing.T) {
	var buf bytes.Buffer
	s := Starter{Client: &fakeClient{}, Log: slog.New(slog.NewTextHandler(&buf, nil))}
	err := s.Start(context.Background(), store.EventTeardownRequested, []byte(`{"serviceId":"`+svcID+`","volume":"x"}`))
	if !errors.Is(err, store.ErrOutboxPermanent) {
		t.Fatalf("err = %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "serviceId="+svcID) {
		t.Fatalf("log = %q", out)
	}
	// A payload with no usable id still logs, without inventing one.
	buf.Reset()
	_ = s.Start(context.Background(), store.EventTeardownRequested, []byte(`[]`))
	if !strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("log = %q", buf.String())
	}
	// A hostile id is clipped.
	buf.Reset()
	_ = s.Start(context.Background(), store.EventTeardownRequested, []byte(`{"serviceId":"`+strings.Repeat("A", 5000)+`"}`))
	if buf.Len() > 1000 {
		t.Fatalf("log line is %d bytes", buf.Len())
	}
}

// Ruling 2: only the exact JSON literal true purges; any other purgeData value
// starts the workflow with PurgeData=false and logs a warning with the serviceId.
func TestStarterMalformedPurgeDataMeansNoPurgeAndWarns(t *testing.T) {
	for name, raw := range map[string]string{
		"string true": `"true"`, "number": `1`, "zero": `0`, "null": `null`, "object": `{}`,
		"array": `[true]`, "upper": `"TRUE"`, "empty string": `""`,
	} {
		for _, order := range []string{
			`{"serviceId":"` + svcID + `","purgeData":` + raw + `}`,
			`{"purgeData":` + raw + `,"serviceId":"` + svcID + `"}`,
		} {
			var buf bytes.Buffer
			fc := &fakeClient{}
			err := (Starter{Client: fc, Log: slog.New(slog.NewTextHandler(&buf, nil))}).Start(context.Background(), store.EventTeardownRequested, []byte(order))
			if err != nil || len(fc.args) != 1 {
				t.Fatalf("%s: err %v starts %d", name, err, len(fc.args))
			}
			if in := fc.args[0][0].(TeardownInput); in.PurgeData || in.ServiceID != svcID {
				t.Errorf("%s: input %+v, want PurgeData=false", name, in)
			}
			if out := buf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "serviceId="+svcID) {
				t.Errorf("%s: log %q", name, out)
			}
		}
	}
	// absent, true and false do not warn.
	for _, payload := range []string{`{"serviceId":"` + svcID + `"}`, `{"serviceId":"` + svcID + `","purgeData":true}`, `{"serviceId":"` + svcID + `","purgeData":false}`} {
		var buf bytes.Buffer
		if err := (Starter{Client: &fakeClient{}, Log: slog.New(slog.NewTextHandler(&buf, nil))}).Start(context.Background(), store.EventTeardownRequested, []byte(payload)); err != nil || buf.Len() != 0 {
			t.Errorf("%s: err %v log %q", payload, err, buf.String())
		}
	}
	// A huge value is clipped in the log.
	var buf bytes.Buffer
	_ = (Starter{Client: &fakeClient{}, Log: slog.New(slog.NewTextHandler(&buf, nil))}).Start(context.Background(), store.EventTeardownRequested,
		[]byte(`{"serviceId":"`+svcID+`","purgeData":"`+strings.Repeat("x", 5000)+`"}`))
	if buf.Len() > 1000 {
		t.Fatalf("log is %d bytes", buf.Len())
	}
	// Still strict elsewhere: a duplicate purgeData key stays permanent.
	err := (Starter{Client: &fakeClient{}}).Start(context.Background(), store.EventTeardownRequested, []byte(`{"serviceId":"`+svcID+`","purgeData":null,"purgeData":true}`))
	if !errors.Is(err, store.ErrOutboxPermanent) {
		t.Fatalf("duplicate key: %v", err)
	}
}

// Plan 4 Task 11 (CTO-3): detect.requested starts DetectWorkflow(runID) as
// detect-<runId> on the deployments queue with the run timeout; a bad
// payload is permanent and starts nothing.
func TestStarterStartsDetectWorkflow(t *testing.T) {
	fc := &fakeClient{}
	s := Starter{Client: fc}
	if err := s.Start(context.Background(), store.EventDetectRequested, []byte(`{"detectRunId":"`+depID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if len(fc.opts) != 1 {
		t.Fatalf("%d starts", len(fc.opts))
	}
	o := fc.opts[0]
	if o.ID != "detect-"+depID || o.TaskQueue != TaskQueue || o.WorkflowRunTimeout != DetectRunTimeout ||
		o.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE {
		t.Fatalf("options %+v", o)
	}
	if len(fc.args[0]) != 1 || fc.args[0][0] != depID {
		t.Fatalf("args %v", fc.args[0])
	}

	already := serviceerror.NewWorkflowExecutionAlreadyStarted("exists", "req", "run")
	if err := (Starter{Client: &fakeClient{err: already}}).Start(context.Background(), store.EventDetectRequested,
		[]byte(`{"detectRunId":"`+depID+`"}`)); err != nil {
		t.Fatalf("already started: %v", err)
	}

	fc = &fakeClient{}
	s = Starter{Client: fc}
	for name, p := range map[string]string{
		"empty":     `{}`,
		"not json":  `{"detectRunId":`,
		"number":    `{"detectRunId":7}`,
		"path":      `{"detectRunId":"../../x` + depID + `"}`,
		"uppercase": `{"detectRunId":"` + strings.ToUpper(depID) + `"}`,
		"other key": `{"deploymentId":"` + depID + `"}`,
	} {
		err := s.Start(context.Background(), store.EventDetectRequested, []byte(p))
		if !errors.Is(err, store.ErrOutboxPermanent) {
			t.Errorf("%s: err %v, want permanent", name, err)
		}
	}
	if len(fc.opts) != 0 {
		t.Fatalf("bad payloads started %d workflows", len(fc.opts))
	}
}
