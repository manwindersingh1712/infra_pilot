package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/convert"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// finishedRun creates a detect run of the service and finishes it with
// status and result (the worker's part, done by hand).
func finishedRun(t *testing.T, st *store.Store, serviceID, status, result string) string {
	t.Helper()
	ctx := context.Background()
	id, _, err := st.CreateDetectRun(ctx, serviceID)
	if err != nil {
		t.Fatal(err)
	}
	if status == store.DetectQueued {
		return id
	}
	if err := st.FinishDetectRun(ctx, id, status, json.RawMessage(result)); err != nil {
		t.Fatal(err)
	}
	return id
}

const dockerResult = `{"builder":"dockerfile","dockerfile":"Dockerfile","providers":[],"versions":{},"hints":[],
	"ignored":[],"warnings":[],"legacyImagePorts":[3000],
	"effective":{"settings":{"builder":"auto","restartPolicy":"on_failure","restartMaxRetries":10},"origin":{"builder":"default"}}}`

func serviceRow(t *testing.T, st *store.Store, id string) store.Service {
	t.Helper()
	svc, err := st.GetService(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

type convertAnswer struct {
	Service  store.Service `json:"service"`
	Applied  bool          `json:"applied"`
	Proposal struct {
		Settings store.ServiceSettings `json:"settings"`
		Changes  []struct {
			Code string `json:"code"`
			Port int    `json:"port"`
			Text string `json:"text"`
		} `json:"changes"`
	} `json:"proposal"`
}

// Plan 4 Task 13: a dry run answers the proposal and writes nothing; the
// conversion sets serviceType=app and the proposed settings, and never
// redeploys; a converted service cannot be converted again.
func TestConvertService(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeDocker)
	tok := hs.token(f.UserID)
	run := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, dockerResult)
	path := "/services/" + f.ServiceID + "/convert"

	rec := hs.do("POST", path, tok, map[string]any{"detectRunId": run, "dryRun": true})
	expectStatus(t, rec, 200)
	got := decode[convertAnswer](t, rec)
	if got.Applied || got.Service.ServiceType != store.TypeDocker || got.Proposal.Settings.TargetPort == nil ||
		*got.Proposal.Settings.TargetPort != 3000 || *got.Proposal.Settings.Builder != "dockerfile" {
		t.Fatalf("dry run %+v", got)
	}
	if len(got.Proposal.Changes) != 2 || got.Proposal.Changes[0].Code != "target_port" || got.Proposal.Changes[0].Port != 3000 ||
		got.Proposal.Changes[1].Code != "node_env_dropped" {
		t.Fatalf("changes %+v", got.Proposal.Changes)
	}
	if svc := serviceRow(t, hs.st, f.ServiceID); svc.ServiceType != store.TypeDocker || svc.Settings.TargetPort != nil {
		t.Fatalf("dry run wrote %+v", svc)
	}

	rec = hs.do("POST", path, tok, map[string]any{"detectRunId": run})
	expectStatus(t, rec, 200)
	got = decode[convertAnswer](t, rec)
	if !got.Applied || got.Service.ServiceType != store.TypeApp {
		t.Fatalf("convert %+v", got)
	}
	svc := serviceRow(t, hs.st, f.ServiceID)
	if svc.ServiceType != store.TypeApp || svc.Settings.TargetPort == nil || *svc.Settings.TargetPort != 3000 ||
		*svc.Settings.Builder != "dockerfile" {
		t.Fatalf("stored %+v", svc)
	}
	var deps, events int
	if err := pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM "Deployment"),
		(SELECT count(*) FROM "OutboxEvent" WHERE "type" <> 'detect.requested')`).Scan(&deps, &events); err != nil {
		t.Fatal(err)
	}
	if deps != 0 || events != 0 {
		t.Fatalf("conversion queued work: %d deployments, %d events", deps, events)
	}
	rec = hs.do("POST", path, tok, map[string]any{"detectRunId": run})
	expectCode(t, rec, 409, "convert_not_applicable")
}

// expectCode checks the status and the {"error": code} body.
func expectCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	expectStatus(t, rec, status)
	if got := decode[map[string]any](t, rec)["error"]; got != code {
		t.Fatalf("error %v, want %s", got, code)
	}
}

// SEC-3: another user's, a deleted and a malformed service answer 404 and
// change nothing.
func TestConvertServiceOwnership(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeDocker)
	other := testutil.Seed(t, hs.st, store.TypeDocker)
	run := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, dockerResult)
	body := map[string]any{"detectRunId": run}

	expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", hs.token(other.UserID), body), 404, "service_not_found")
	expectCode(t, hs.do("POST", "/services/not-an-id!/convert", hs.token(f.UserID), body), 404, "service_not_found")
	if svc := serviceRow(t, hs.st, f.ServiceID); svc.ServiceType != store.TypeDocker {
		t.Fatalf("converted by another user: %+v", svc)
	}
	// A run of another service (even the caller's own) is not this service's.
	otherRun := finishedRun(t, hs.st, other.ServiceID, store.DetectDone, dockerResult)
	expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", hs.token(f.UserID), map[string]any{"detectRunId": otherRun}),
		404, "detect_run_not_found")
	expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", hs.token(f.UserID), map[string]any{}), 404, "detect_run_not_found")
	expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", hs.token(f.UserID), map[string]any{"detectRunId": 7}),
		400, "invalid_request")
	if err := hs.st.SoftDeleteService(context.Background(), f.ServiceID); err != nil {
		t.Fatal(err)
	}
	expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", hs.token(f.UserID), body), 404, "service_not_found")
}

// SEC-5: the type gate runs on the row read under the lock: app, image and
// managed services are not converted; a run that is not done, or finished
// more than an hour ago, is refused.
func TestConvertServiceGates(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	for _, typ := range []string{store.TypeApp, store.TypeRedis, store.TypeMongoDB} {
		f := testutil.Seed(t, hs.st, typ)
		run := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, dockerResult)
		expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", hs.token(f.UserID), map[string]any{"detectRunId": run}),
			409, "convert_not_applicable")
	}
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	path := "/services/" + f.ServiceID + "/convert"
	queued := finishedRun(t, hs.st, f.ServiceID, store.DetectQueued, "")
	expectCode(t, hs.do("POST", path, tok, map[string]any{"detectRunId": queued}), 409, "detect_not_done")
	if _, err := pool.Exec(ctx, `DELETE FROM "DetectRun"`); err != nil {
		t.Fatal(err)
	}
	failed := finishedRun(t, hs.st, f.ServiceID, store.DetectFailed, `{"code":"detect_failed","hints":["no start command"]}`)
	expectCode(t, hs.do("POST", path, tok, map[string]any{"detectRunId": failed}), 409, "detect_not_done")
	done := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, `{"builder":"railpack","providers":["node"]}`)
	if _, err := pool.Exec(ctx, `UPDATE "DetectRun" SET "updatedAt" = now() - interval '61 minutes' WHERE "id" = $1`, done); err != nil {
		t.Fatal(err)
	}
	expectCode(t, hs.do("POST", path, tok, map[string]any{"detectRunId": done}), 409, "detect_stale")
	if svc := serviceRow(t, hs.st, f.ServiceID); svc.ServiceType != store.TypeNodejs {
		t.Fatalf("converted: %+v", svc)
	}
	if _, err := pool.Exec(ctx, `UPDATE "DetectRun" SET "updatedAt" = now() - interval '59 minutes' WHERE "id" = $1`, done); err != nil {
		t.Fatal(err)
	}
	rec := hs.do("POST", path, tok, map[string]any{"detectRunId": done})
	expectStatus(t, rec, 200)
	got := decode[convertAnswer](t, rec)
	if *got.Proposal.Settings.Builder != "auto" || got.Proposal.Settings.TargetPort != nil ||
		len(got.Proposal.Changes) != 1 || got.Proposal.Changes[0].Code != "port_variable" {
		t.Fatalf("nodejs proposal %+v", got.Proposal)
	}
}

// SEC-5: an existing PORT variable must be a port before a legacy service
// becomes app (an app's PORT is checked at write time); invalid stored
// settings are refused with the field. Neither converts.
func TestConvertServicePortAndSettings(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeReact)
	tok := hs.token(f.UserID)
	path := "/services/" + f.ServiceID + "/convert"
	run := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, `{"builder":"railpack","providers":["node","spa"]}`)
	setPort := func(v string) {
		enc, err := hs.box.Encrypt(v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := hs.st.UpsertEnvVar(ctx, f.ServiceID, "PORT", enc); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"abc", "0", "70000", " 80"} {
		setPort(bad)
		expectCode(t, hs.do("POST", path, tok, map[string]any{"detectRunId": run}), 400, "invalid_port_variable")
	}
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "healthcheckPath" = 'health' WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	setPort("5000")
	rec := hs.do("POST", path, tok, map[string]any{"detectRunId": run})
	expectStatus(t, rec, 400)
	if got := decode[map[string]any](t, rec); got["error"] != "invalid_settings" || got["field"] != "healthcheckPath" {
		t.Fatalf("%v", got)
	}
	if svc := serviceRow(t, hs.st, f.ServiceID); svc.ServiceType != store.TypeReact {
		t.Fatalf("converted: %+v", svc)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "healthcheckPath" = NULL WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	rec = hs.do("POST", path, tok, map[string]any{"detectRunId": run})
	expectStatus(t, rec, 200)
	if got := decode[convertAnswer](t, rec); !got.Applied || len(got.Proposal.Changes) != 0 {
		t.Fatalf("with a valid PORT: %+v", got)
	}
}

// STAFF-2 / SEC-1: a settings PATCH deletes the service's finished detect
// runs too, so a preview of the old settings or source cannot convert it.
func TestConvertServiceAfterSettingsPatch(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeDocker)
	tok := hs.token(f.UserID)
	run := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, dockerResult)
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"rootDirectory": "apps/web"}), 200)
	expectCode(t, hs.do("POST", "/services/"+f.ServiceID+"/convert", tok, map[string]any{"detectRunId": run}), 404, "detect_run_not_found")
	if svc := serviceRow(t, hs.st, f.ServiceID); svc.ServiceType != store.TypeDocker {
		t.Fatalf("converted: %+v", svc)
	}
}

// VER-OBS-1: convert.Run holds the service row lock until its transaction
// ends, so a concurrent locker (a settings PATCH) waits. The dry run writes
// nothing, so only the FOR UPDATE read can hold the lock: a Run that read the
// row without it would let the second lock through at once.
func TestConvertRunHoldsTheRowLock(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeDocker)
	run := finishedRun(t, hs.st, f.ServiceID, store.DetectDone, dockerResult)
	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- hs.st.InTx(ctx, func(tx *store.Store) error {
			if _, err := convert.Run(ctx, tx, hs.box, f.ServiceID, run, false); err != nil {
				close(locked)
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	// Release before any Fatal, so the open transaction never blocks the
	// harness's cleanup.
	var once sync.Once
	releaseTx := func() { once.Do(func() { close(release) }) }
	defer releaseTx()
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	err := hs.st.InTx(short, func(tx *store.Store) error {
		_, err := tx.GetServiceForUpdate(short, f.ServiceID)
		return err
	})
	releaseTx()
	if err == nil {
		t.Fatal("the row was not locked while the conversion's transaction was open")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// After the transaction the next locker gets the row at once.
	err = hs.st.InTx(ctx, func(tx *store.Store) error {
		_, err := tx.GetServiceForUpdate(ctx, f.ServiceID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
