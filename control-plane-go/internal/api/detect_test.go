package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func detectRows(t *testing.T) (runs, events int) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "DetectRun"`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "OutboxEvent" WHERE "type" = 'detect.requested'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	return runs, events
}

// CTO-3 / STAFF-6: POST writes one run and one detect.requested event in one
// transaction and answers 202; a second POST while the run is unfinished
// returns the same id and writes no event.
func TestStartDetect(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	path := "/services/" + f.ServiceID + "/detect"

	rec := hs.do("POST", path, tok, nil)
	expectStatus(t, rec, 202)
	got := decode[map[string]any](t, rec)
	id, _ := got["id"].(string)
	if id == "" || got["status"] != "queued" || len(got) != 2 {
		t.Fatalf("response %v", got)
	}
	ev := outboxEvents(t)
	if len(ev) != 1 || ev[0][0] != store.EventDetectRequested || ev[0][1] != `{"detectRunId": "`+id+`"}` {
		t.Fatalf("outbox %v", ev)
	}
	rec = hs.do("POST", path, tok, nil)
	expectStatus(t, rec, 202)
	if again := decode[map[string]any](t, rec)["id"]; again != id {
		t.Fatalf("second POST id %v, want %s", again, id)
	}
	// STAFF-4: the existing run's real status.
	if ok, err := hs.st.StartDetectRun(context.Background(), id, time.Hour); err != nil || !ok {
		t.Fatal(ok, err)
	}
	rec = hs.do("POST", path, tok, nil)
	expectStatus(t, rec, 202)
	if got := decode[map[string]any](t, rec); got["id"] != id || got["status"] != "running" {
		t.Fatalf("POST of a running run %v", got)
	}
	if runs, events := detectRows(t); runs != 1 || events != 1 {
		t.Fatalf("%d runs, %d events", runs, events)
	}
	// Finished: the next POST replaces the run and writes a new event.
	if err := hs.st.FinishDetectRun(context.Background(), id, store.DetectDone, json.RawMessage(`{"builder":"railpack"}`)); err != nil {
		t.Fatal(err)
	}
	rec = hs.do("POST", path, tok, nil)
	expectStatus(t, rec, 202)
	if next := decode[map[string]any](t, rec)["id"]; next == id {
		t.Fatal("a finished run was returned again")
	}
	if runs, events := detectRows(t); runs != 1 || events != 2 {
		t.Fatalf("%d runs, %d events", runs, events)
	}
}

// SEC-3: another user's, a deleted and a malformed service answer 404 and
// write nothing; a managed database has nothing to detect.
func TestStartDetectRefusals(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	deleted := testutil.Seed(t, hs.st, store.TypeApp)
	_ = hs.st.SoftDeleteService(ctx, deleted.ServiceID)
	tok := hs.token(f.UserID)
	for name, c := range map[string][2]string{
		"foreign": {other.ServiceID, tok},
		"deleted": {deleted.ServiceID, hs.token(deleted.UserID)},
		"missing": {"cmissing", tok},
		"nul":     {"%00", tok},
	} {
		rec := hs.do("POST", "/services/"+c[0]+"/detect", c[1], nil)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "service_not_found") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	redis := testutil.Seed(t, hs.st, store.TypeRedis)
	rec := hs.do("POST", "/services/"+redis.ServiceID+"/detect", hs.token(redis.UserID), nil)
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"detect_not_applicable"}`)
	expectStatus(t, hs.do("POST", "/services/"+f.ServiceID+"/detect", "", nil), 401)
	if runs, events := detectRows(t); runs != 0 || events != 0 {
		t.Fatalf("refused POSTs left %d runs, %d events", runs, events)
	}
}

// 6 POSTs per minute per user: the 7th answers 429 with Retry-After; another
// user (same address) is not affected.
func TestStartDetectRateLimitPerUser(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	g := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	for i := range detectBurst {
		expectStatus(t, hs.do("POST", "/services/"+f.ServiceID+"/detect", tok, nil), 202)
		_ = i
	}
	rec := hs.do("POST", "/services/"+f.ServiceID+"/detect", tok, nil)
	expectStatus(t, rec, 429)
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	expectStatus(t, hs.do("POST", "/services/"+g.ServiceID+"/detect", hs.token(g.UserID), nil), 202)
	// The GET is not limited by the POST bucket.
	expectStatus(t, hs.do("GET", "/services/"+f.ServiceID+"/detect/cnone", tok, nil), 404)
}

func setRun(t *testing.T, id, status string, result string, age time.Duration) {
	t.Helper()
	var res any
	if result != "" {
		res = result
	}
	if _, err := pool.Exec(context.Background(),
		`UPDATE "DetectRun" SET "status" = $2, "result" = $3::jsonb, "createdAt" = now() - $4::bigint * interval '1 millisecond' WHERE "id" = $1`,
		id, status, res, age.Milliseconds()); err != nil {
		t.Fatal(err)
	}
}

// GET answers each state; an unfinished run older than 5 min is
// detect_timeout; a run of another service or user is 404.
func TestGetDetect(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	id, _, err := hs.st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/services/" + f.ServiceID + "/detect/" + id
	get := func() map[string]any {
		t.Helper()
		rec := hs.do("GET", path, tok, nil)
		expectStatus(t, rec, 200)
		return decode[map[string]any](t, rec)
	}
	if got := get(); got["status"] != "queued" || got["id"] != id || len(got) != 2 {
		t.Fatalf("queued %v", got)
	}
	setRun(t, id, "running", "", time.Minute)
	if got := get(); got["status"] != "running" || len(got) != 2 {
		t.Fatalf("running %v", got)
	}
	for _, st := range []string{"queued", "running"} {
		setRun(t, id, st, "", store.DetectRunStale+time.Second)
		got := get()
		if got["status"] != "failed" || got["code"] != "detect_timeout" || got["hints"] == nil || len(got["hints"].([]any)) != 0 {
			t.Fatalf("stale %s %v", st, got)
		}
	}
	result := `{"builder":"railpack","providers":["node"],"effective":{"settings":{},"origin":{"startCommand":"railway.json"}},"configFile":"railway.json","ignored":[],"warnings":[],"hints":[]}`
	setRun(t, id, "done", result, time.Minute)
	got := get()
	res, _ := got["result"].(map[string]any)
	if got["status"] != "done" || res["builder"] != "railpack" || res["configFile"] != "railway.json" || res["ignored"] == nil || got["code"] != nil {
		t.Fatalf("done %v", got)
	}
	setRun(t, id, "failed", `{"code":"detect_failed","hints":["No start command found."]}`, time.Minute)
	got = get()
	if got["status"] != "failed" || got["code"] != "detect_failed" || got["hints"].([]any)[0] != "No start command found." || got["result"] != nil {
		t.Fatalf("failed %v", got)
	}
	setRun(t, id, "failed", "", time.Minute)
	if got := get(); got["code"] != "detect_failed" || len(got["hints"].([]any)) != 0 {
		t.Fatalf("failed without result %v", got)
	}

	// Ownership: another user's service, a run of another service of the same
	// user, a malformed or missing run id: all 404.
	other := testutil.Seed(t, hs.st, store.TypeApp)
	sib, err := hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "sib", ServiceType: store.TypeApp,
		RepoURL: ptrTo("https://github.com/x/y"), Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"foreign user":    {"/services/" + f.ServiceID + "/detect/" + id, hs.token(other.UserID)},
		"foreign service": {"/services/" + other.ServiceID + "/detect/" + id, tok},
		"other service":   {"/services/" + sib.ID + "/detect/" + id, tok},
		"missing run":     {"/services/" + f.ServiceID + "/detect/cmissing", tok},
		"nul run":         {"/services/" + f.ServiceID + "/detect/%00", tok},
		"bad utf8 run":    {"/services/" + f.ServiceID + "/detect/%ff", tok},
	} {
		rec := hs.do("GET", c[0], c[1], nil)
		if rec.Code != 404 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	expectStatus(t, hs.do("GET", path, "", nil), 401)
}

func ptrTo(s string) *string { return &s }

// Deployment JSON carries builder, buildInfo and warnings: null/null/[] for a
// legacy build; a failed deployment keeps its builder and buildInfo (OBS-5).
func TestDeploymentJSONBuildFields(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	legacy, _ := hs.st.CreateDeployment(ctx, f.ServiceID, "main")
	built, _ := hs.st.CreateDeployment(ctx, f.ServiceID, "main")
	info := json.RawMessage(`{"builder":"railpack","providers":["node"],"hints":[]}`)
	if err := hs.st.MarkBuilt(ctx, built.ID, "reg/x:main", "railpack", info); err != nil {
		t.Fatal(err)
	}
	if err := hs.st.AddDeploymentWarning(ctx, built.ID, "app listens on 3000"); err != nil {
		t.Fatal(err)
	}
	if err := hs.st.SetBuiltCommitSha(ctx, built.ID, "0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.st.MarkFailed(ctx, built.ID); err != nil {
		t.Fatal(err)
	}
	deps := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+f.ServiceID, tok, nil))
	byID := map[string]map[string]any{}
	for _, d := range deps {
		byID[d["id"].(string)] = d
	}
	l, b := byID[legacy.ID], byID[built.ID]
	// PROD-3: builtCommitSha is null without a build, the commit after one.
	if v, ok := l["builtCommitSha"]; !ok || v != nil || b["builtCommitSha"] != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("builtCommitSha legacy %v built %v", l["builtCommitSha"], b["builtCommitSha"])
	}
	if l["builder"] != nil || l["buildInfo"] != nil || l["warnings"] == nil || len(l["warnings"].([]any)) != 0 {
		t.Fatalf("legacy %v", l)
	}
	bi, _ := b["buildInfo"].(map[string]any)
	if b["status"] != "failed" || b["builder"] != "railpack" || bi["builder"] != "railpack" || b["warnings"].([]any)[0] != "app listens on 3000" {
		t.Fatalf("built %v", b)
	}
}

// Fix round 2 R2-3: a run deleted between CreateDetectRun and the status
// read answers queued, never an error (so never a 404 for a live service).
func TestExistingRunStatus(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	if st, err := existingRunStatus(ctx, hs.st, "cgonerun0000000000000"); err != nil || st != store.DetectQueued {
		t.Fatalf("deleted run: %q %v", st, err)
	}
	id, _, _ := hs.st.CreateDetectRun(ctx, f.ServiceID)
	_, _ = hs.st.StartDetectRun(ctx, id, time.Hour)
	if st, err := existingRunStatus(ctx, hs.st, id); err != nil || st != store.DetectRunning {
		t.Fatalf("running run: %q %v", st, err)
	}
}

// Fix round 2 R2-1: a settings PATCH deletes the unfinished run (a preview
// of the old settings), and so is a finished run (Task 13 STAFF-2: it could
// otherwise still drive a conversion); another service's run stays.
func TestPatchSettingsSupersedesDetectRuns(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	exists := func(id string) bool {
		_, err := hs.st.GetDetectRun(ctx, id)
		return err == nil
	}
	open, _, _ := hs.st.CreateDetectRun(ctx, f.ServiceID)
	// A finished run next to it (CreateDetectRun deletes finished runs, so
	// it is inserted after).
	if _, err := pool.Exec(ctx, `INSERT INTO "DetectRun" ("id","serviceId","status","updatedAt") VALUES ('cdonerun000000000000', $1, 'done', now())`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	otherRun, _, _ := hs.st.CreateDetectRun(ctx, other.ServiceID)
	// A refused PATCH changes nothing.
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"targetPort": 0}), 400)
	if !exists(open) {
		t.Fatal("a refused PATCH deleted the run")
	}
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"branch": "dev"}), 200)
	if exists(open) || exists("cdonerun000000000000") || !exists(otherRun) {
		t.Fatalf("open %v done %v other %v", exists(open), exists("cdonerun000000000000"), exists(otherRun))
	}
	// The next POST creates a fresh run.
	rec := hs.do("POST", "/services/"+f.ServiceID+"/detect", tok, nil)
	expectStatus(t, rec, 202)
	if id := decode[map[string]any](t, rec)["id"]; id == open {
		t.Fatal("POST returned the superseded run")
	}
}
