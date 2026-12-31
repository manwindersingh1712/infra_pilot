package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// Plan 4 Task 11: the three create bodies, the derived name and the retired
// legacy types.
func TestCreateServiceBodies(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	intruder := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)

	rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "repoUrl": "https://github.com/x/y.git"})
	expectStatus(t, rec, 200)
	svc := decode[map[string]any](t, rec)
	settings := svc["settings"].(map[string]any)
	if svc["serviceType"] != "app" || svc["name"] != "y" || svc["branch"] != "main" ||
		settings["builder"] != "auto" || settings["rootDirectory"] != nil || settings["restartPolicy"] != "on_failure" {
		t.Fatalf("repo create %v", svc)
	}
	for url, want := range map[string]string{
		"https://github.com/acme/My_Cool.App.GIT/":         "my-cool-app",
		"https://gitlab.com/g/sub/svc-api":                 "svc-api",
		"https://github.com/x/---.git":                     "app",
		"https://github.com/x/" + strings.Repeat("ab", 60): strings.Repeat("ab", 31) + "a",
	} {
		rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "repoUrl": url, "branch": "dev"})
		expectStatus(t, rec, 200)
		if got := decode[map[string]any](t, rec); got["name"] != want || got["branch"] != "dev" {
			t.Errorf("%s: name %v branch %v, want %q", url, got["name"], got["branch"], want)
		}
	}
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "repoUrl": "https://github.com/x/y", "name": "  Web API  "})
	expectStatus(t, rec, 200)
	if got := decode[map[string]any](t, rec)["name"]; got != "Web API" {
		t.Fatalf("explicit name %v", got)
	}

	for _, db := range []string{"redis", "mongodb"} {
		rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "database": db})
		expectStatus(t, rec, 200)
		if got := decode[map[string]any](t, rec); got["serviceType"] != db || got["name"] != db || got["repoUrl"] != nil {
			t.Fatalf("database %s: %v", db, got)
		}
	}
	// Today's UI sends serviceType for a database; still accepted.
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "name": "cache", "serviceType": "redis"})
	expectStatus(t, rec, 200)

	for name, c := range map[string]struct {
		body map[string]any
		code string
	}{
		"postgres":            {map[string]any{"projectId": f.ProjectID, "database": "postgres"}, "service_type_not_available"},
		"mysql":               {map[string]any{"projectId": f.ProjectID, "database": "mysql"}, "service_type_not_available"},
		"image":               {map[string]any{"projectId": f.ProjectID, "image": "nginx:1.27"}, "service_type_not_available"},
		"unknown database":    {map[string]any{"projectId": f.ProjectID, "database": "sqlite"}, "invalid_request"},
		"app type as db":      {map[string]any{"projectId": f.ProjectID, "database": "app"}, "invalid_request"},
		"repo and database":   {map[string]any{"projectId": f.ProjectID, "database": "redis", "repoUrl": "https://github.com/x/y"}, "invalid_request"},
		"repo and image":      {map[string]any{"projectId": f.ProjectID, "image": "x", "repoUrl": "https://github.com/x/y"}, "invalid_request"},
		"type disagrees":      {map[string]any{"projectId": f.ProjectID, "serviceType": "redis", "repoUrl": "https://github.com/x/y"}, "invalid_request"},
		"app without repo":    {map[string]any{"projectId": f.ProjectID, "serviceType": "app"}, "repo_url_required"},
		"nothing":             {map[string]any{"projectId": f.ProjectID}, "repo_url_required"},
		"literal ip":          {map[string]any{"projectId": f.ProjectID, "repoUrl": "https://10.0.0.1/x.git"}, "invalid_repo_url"},
		"bad branch":          {map[string]any{"projectId": f.ProjectID, "repoUrl": "https://github.com/x/y", "branch": "-x"}, "invalid_request"},
		"short name":          {map[string]any{"projectId": f.ProjectID, "repoUrl": "https://github.com/x/y", "name": "a"}, "invalid_request"},
		"no project":          {map[string]any{"repoUrl": "https://github.com/x/y"}, "invalid_request"},
		"database wrong type": {map[string]any{"projectId": f.ProjectID, "database": 7}, "invalid_request"},
	} {
		rec := hs.do("POST", "/services", tok, c.body)
		if rec.Code != 400 || rec.Body.String() != `{"error":"`+c.code+`"}`+"\n" {
			t.Errorf("%s: %d %s, want %s", name, rec.Code, rec.Body.String(), c.code)
		}
	}
	// Legacy build types are retired for new services, with or without a repo.
	for _, typ := range []string{"docker", "nodejs", "nextjs", "react"} {
		for _, body := range []map[string]any{
			{"projectId": f.ProjectID, "serviceType": typ, "repoUrl": "https://github.com/x/y"},
			{"projectId": f.ProjectID, "serviceType": typ},
		} {
			rec := hs.do("POST", "/services", tok, body)
			expectStatus(t, rec, 400)
			expectBody(t, rec, `{"error":"service_type_retired"}`)
		}
	}
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": intruder.ProjectID, "repoUrl": "https://github.com/x/y"})
	expectStatus(t, rec, 404)
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM "Service" WHERE "projectId" = $1`, intruder.ProjectID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("intruder project has %d services (%v)", n, err)
	}
}

func patchSettings(hs *harness, tok, id string, body any) map[string]any {
	hs.t.Helper()
	rec := hs.do("PATCH", "/services/"+id+"/settings", tok, body)
	expectStatus(hs.t, rec, 200)
	return decode[map[string]any](hs.t, rec)["settings"].(map[string]any)
}

// Every bad field (the Task 2 table) is 400 invalid_settings naming the field,
// with the unit and the limit in the message (Task 10 Product); nothing is
// stored.
func TestPatchSettingsValidates(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	path := "/services/" + f.ServiceID + "/settings"
	patchSettings(hs, tok, f.ServiceID, map[string]any{"startCommand": "npm start"})

	for name, c := range map[string]struct {
		body  map[string]any
		field string
		msg   string
	}{
		"root dotdot":        {map[string]any{"rootDirectory": "../x"}, "rootDirectory", "rootDirectory must not contain .."},
		"root absolute":      {map[string]any{"rootDirectory": "/etc"}, "rootDirectory", "rootDirectory must be a relative path inside the repository"},
		"root option":        {map[string]any{"rootDirectory": "-x"}, "rootDirectory", ""},
		"root long":          {map[string]any{"rootDirectory": strings.Repeat("a", 256)}, "rootDirectory", "rootDirectory must be at most 255 bytes"},
		"builder":            {map[string]any{"builder": "nixpacks"}, "builder", "builder must be auto, dockerfile or railpack"},
		"dockerfile":         {map[string]any{"dockerfilePath": "../Dockerfile"}, "dockerfilePath", ""},
		"start newline":      {map[string]any{"startCommand": "a\nb"}, "startCommand", "startCommand must be a single line"},
		"build too long":     {map[string]any{"buildCommand": strings.Repeat("x", 4097)}, "buildCommand", "buildCommand must be at most 4096 bytes"},
		"predeploy nul":      {map[string]any{"preDeployCommand": "a\u0000b"}, "preDeployCommand", ""},
		"health path":        {map[string]any{"healthcheckPath": "health"}, "healthcheckPath", "healthcheckPath must start with /"},
		"health space":       {map[string]any{"healthcheckPath": "/a b"}, "healthcheckPath", ""},
		"health timeout":     {map[string]any{"healthcheckTimeout": 601}, "healthcheckTimeout", "healthcheckTimeout must be between 1 and 600 seconds"},
		"health timeout 0":   {map[string]any{"healthcheckTimeout": 0}, "healthcheckTimeout", "healthcheckTimeout must be between 1 and 600 seconds"},
		"timeout string":     {map[string]any{"healthcheckTimeout": "30"}, "healthcheckTimeout", "healthcheckTimeout must be a whole number or null"},
		"timeout fraction":   {map[string]any{"healthcheckTimeout": 1.5}, "healthcheckTimeout", ""},
		"policy":             {map[string]any{"restartPolicy": "sometimes"}, "restartPolicy", "restartPolicy must be on_failure, always or never"},
		"retries":            {map[string]any{"restartMaxRetries": 101}, "restartMaxRetries", "restartMaxRetries must be between 0 and 100"},
		"retries negative":   {map[string]any{"restartMaxRetries": -1}, "restartMaxRetries", "restartMaxRetries must be between 0 and 100"},
		"port":               {map[string]any{"targetPort": 0}, "targetPort", "targetPort must be between 1 and 65535"},
		"port high":          {map[string]any{"targetPort": 70000}, "targetPort", ""},
		"start not string":   {map[string]any{"startCommand": 5}, "startCommand", "startCommand must be a string or null"},
		"one bad among good": {map[string]any{"startCommand": "x", "targetPort": 0}, "targetPort", ""},
	} {
		rec := hs.do("PATCH", path, tok, c.body)
		got := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != 400 || got["error"] != "invalid_settings" || got["field"] != c.field || (c.msg != "" && got["message"] != c.msg) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	for name, body := range map[string]string{
		"unknown key": `{"numReplicas":2}`,
		"image":       `{"image":"nginx"}`,
		"not object":  `[1]`,
		"malformed":   `{"startCommand":`,
		"trailing":    `{} {}`,
	} {
		rec := hs.doRaw("PATCH", path, tok, strings.NewReader(body), nil)
		expectStatus(t, rec, 400)
		if !strings.Contains(rec.Body.String(), "invalid_request") {
			t.Errorf("%s: %s", name, rec.Body.String())
		}
	}
	rec := hs.doRaw("PATCH", path, tok, strings.NewReader(`{"startCommand":"`+strings.Repeat("a", 2<<20)+`"}`), nil)
	expectStatus(t, rec, 413)

	svc, _ := hs.st.GetService(context.Background(), f.ServiceID)
	if svc.Settings.StartCommand == nil || *svc.Settings.StartCommand != "npm start" || svc.Settings.TargetPort != nil {
		t.Fatalf("a refused PATCH changed the row: %+v", svc.Settings)
	}
}

// A partial PATCH changes only its keys; null clears (NOT NULL settings back
// to their defaults); Normalize runs before Validate (Task 2 STAFF-1).
func TestPatchSettingsMergesClearsAndNormalizes(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	all := map[string]any{
		"rootDirectory": "apps/api", "builder": "railpack", "dockerfilePath": "docker/Dockerfile",
		"buildCommand": "npm run build", "startCommand": "npm start", "preDeployCommand": "npm run migrate",
		"healthcheckPath": "/healthz", "healthcheckTimeout": 120, "restartPolicy": "always",
		"restartMaxRetries": 3, "targetPort": 8080,
	}
	got := patchSettings(hs, tok, f.ServiceID, all)
	for k, v := range all {
		want := v
		if n, ok := v.(int); ok {
			want = float64(n)
		}
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	// Partial: only startCommand changes.
	got = patchSettings(hs, tok, f.ServiceID, map[string]any{"startCommand": "node server.js"})
	if got["startCommand"] != "node server.js" || got["buildCommand"] != "npm run build" || got["targetPort"] != 8080.0 {
		t.Fatalf("partial %v", got)
	}
	// Normalize: "" is null, paths are cleaned, "." is the repo root (null).
	got = patchSettings(hs, tok, f.ServiceID, map[string]any{"startCommand": "", "rootDirectory": "./apps//api/", "buildCommand": "   "})
	if got["startCommand"] != nil || got["rootDirectory"] != "apps/api" || got["buildCommand"] != nil {
		t.Fatalf("normalize %v", got)
	}
	got = patchSettings(hs, tok, f.ServiceID, map[string]any{"rootDirectory": "."})
	if got["rootDirectory"] != nil {
		t.Fatalf("root . %v", got)
	}
	// null clears; the NOT NULL settings go back to their defaults.
	clear := map[string]any{}
	for k := range all {
		clear[k] = nil
	}
	got = patchSettings(hs, tok, f.ServiceID, clear)
	for k, v := range got {
		switch k {
		case "builder":
			if v != "auto" {
				t.Errorf("builder %v", v)
			}
		case "restartPolicy":
			if v != "on_failure" {
				t.Errorf("restartPolicy %v", v)
			}
		case "restartMaxRetries":
			if v != 10.0 {
				t.Errorf("restartMaxRetries %v", v)
			}
		default:
			if v != nil {
				t.Errorf("%s = %v after null", k, v)
			}
		}
	}
	// An empty body changes nothing.
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, nil), 200)
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{}), 200)
}

// Ownership (another user's, deleted, malformed → 404), managed databases
// (no settings), and Product D4: a legacy type may clear targetPort, never
// set it.
func TestPatchSettingsOwnershipAndTypes(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	deleted := testutil.Seed(t, hs.st, store.TypeApp)
	_ = hs.st.SoftDeleteService(ctx, deleted.ServiceID)
	for name, id := range map[string]string{"foreign": other.ServiceID, "deleted": deleted.ServiceID, "missing": "cmissing", "nul": "%00"} {
		tk := tok
		if name == "deleted" {
			tk = hs.token(deleted.UserID)
		}
		rec := hs.do("PATCH", "/services/"+id+"/settings", tk, map[string]any{"startCommand": "x"})
		if rec.Code != 404 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if svc, _ := hs.st.GetService(ctx, other.ServiceID); svc.Settings.StartCommand != nil {
		t.Fatal("a foreign PATCH changed the row")
	}
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", "", map[string]any{}), 401)

	redis := testutil.Seed(t, hs.st, store.TypeRedis)
	rec := hs.do("PATCH", "/services/"+redis.ServiceID+"/settings", hs.token(redis.UserID), map[string]any{"restartPolicy": "never"})
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"settings_not_supported"}`)

	node := testutil.Seed(t, hs.st, store.TypeNodejs)
	ntok := hs.token(node.UserID)
	rec = hs.do("PATCH", "/services/"+node.ServiceID+"/settings", ntok, map[string]any{"targetPort": 3000})
	expectStatus(t, rec, 400)
	got := decode[map[string]any](t, rec)
	if got["error"] != "invalid_settings" || got["field"] != "targetPort" || got["message"] != msgTargetPortLegacy {
		t.Fatalf("legacy targetPort %v", got)
	}
	got2 := patchSettings(hs, ntok, node.ServiceID, map[string]any{"targetPort": nil, "startCommand": "node a.js"})
	if got2["targetPort"] != nil || got2["startCommand"] != "node a.js" {
		t.Fatalf("legacy clear %v", got2)
	}
}

// STAFF-4: two concurrent PATCHes of different fields both survive (the row
// is locked for the read-merge-write).
func TestPatchSettingsConcurrentFieldsBothSurvive(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	for i := range 10 {
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for j, body := range []map[string]any{{"startCommand": "start-" + string(rune('a'+i))}, {"buildCommand": "build-" + string(rune('a'+i))}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[j] = hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, body).Code
			}()
		}
		wg.Wait()
		svc, err := hs.st.GetService(context.Background(), f.ServiceID)
		if err != nil || codes[0] != 200 || codes[1] != 200 {
			t.Fatalf("codes %v err %v", codes, err)
		}
		s := svc.Settings
		if s.StartCommand == nil || *s.StartCommand != "start-"+string(rune('a'+i)) || s.BuildCommand == nil || *s.BuildCommand != "build-"+string(rune('a'+i)) {
			t.Fatalf("round %d lost an update: start %v build %v", i, s.StartCommand, s.BuildCommand)
		}
	}
}

// Task 8 PROD-3: PORT for an app or image service must be a port; legacy
// types pass it through.
func TestSetEnvRefusesBadPortForApp(t *testing.T) {
	hs := newHarness(t)
	app := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(app.UserID)
	base := "/services/" + app.ServiceID + "/env"
	for _, v := range []string{"abc", "0", "65536", "", " 80", "+80", "8080x", "١٢٣"} {
		rec := hs.do("POST", base, tok, map[string]any{"key": "PORT", "value": v})
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_port_variable") {
			t.Errorf("PORT %q: %d %s", v, rec.Code, rec.Body.String())
		}
	}
	for _, v := range []string{"1", "8080", "65535", "03000"} {
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "PORT", "value": v}), 200)
	}
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "OTHER_PORT", "value": "abc"}), 200)
	node := testutil.Seed(t, hs.st, store.TypeNodejs)
	expectStatus(t, hs.do("POST", "/services/"+node.ServiceID+"/env", hs.token(node.UserID), map[string]any{"key": "PORT", "value": "abc"}), 200)
}

// Plan 4 Part 1 gate SEC-G1/STAFF-2: the PORT check reads the type under
// the service's row lock. A conversion to app that holds the lock when the
// write arrives commits first, so a bad PORT is refused (before the fix the
// check read the committed nodejs row and the write succeeded).
func TestSetEnvPortCheckWaitsForTheRowLock(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	var rec *httptest.ResponseRecorder
	done := make(chan struct{})
	err := hs.st.InTx(ctx, func(tx *store.Store) error {
		if _, err := tx.GetServiceForUpdate(ctx, f.ServiceID); err != nil {
			return err
		}
		if err := tx.ConvertServiceType(ctx, f.ServiceID, store.TypeNodejs, store.TypeApp); err != nil {
			return err
		}
		go func() {
			defer close(done)
			rec = hs.do("POST", "/services/"+f.ServiceID+"/env", tok, map[string]any{"key": "PORT", "value": "abc"})
		}()
		select {
		case <-done:
			t.Error("the env write did not wait for the row lock")
		case <-time.After(500 * time.Millisecond):
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_port_variable") {
		t.Fatalf("PORT=abc after the conversion: %d %s", rec.Code, rec.Body.String())
	}
	vars, err := hs.st.ListEnvVars(ctx, f.ServiceID)
	if err != nil || len(vars) != 0 {
		t.Fatalf("a refused PORT was stored: %v %v", vars, err)
	}
}

// Fix round 1 PROD-1: PATCH changes repoUrl and branch with create's checks;
// errors name the field, never the value; the answer masks credentials.
func TestPatchSettingsSource(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	path := "/services/" + f.ServiceID + "/settings"

	rec := hs.do("PATCH", path, tok, map[string]any{"repoUrl": "https://tok123@github.com/x/new.git", "branch": "release/1", "startCommand": "x"})
	expectStatus(t, rec, 200)
	got := decode[map[string]any](t, rec)
	if got["repoUrl"] != "https://****@github.com/x/new.git" || got["branch"] != "release/1" || got["settings"].(map[string]any)["startCommand"] != "x" {
		t.Fatalf("response %v", got)
	}
	svc, _ := hs.st.GetService(ctx, f.ServiceID)
	if *svc.RepoURL != "https://tok123@github.com/x/new.git" || svc.Branch != "release/1" {
		t.Fatalf("row %v %v", *svc.RepoURL, svc.Branch)
	}
	// Branch alone keeps the repo.
	rec = hs.do("PATCH", path, tok, map[string]any{"branch": "master"})
	expectStatus(t, rec, 200)
	if svc, _ := hs.st.GetService(ctx, f.ServiceID); svc.Branch != "master" || *svc.RepoURL != "https://tok123@github.com/x/new.git" {
		t.Fatalf("branch only %v %v", *svc.RepoURL, svc.Branch)
	}

	for name, c := range map[string]struct {
		body  map[string]any
		field string
		msg   string
	}{
		"http":         {map[string]any{"repoUrl": "http://github.com/x/y"}, "repoUrl", "repoUrl must be a public https:// repository URL"},
		"literal ip":   {map[string]any{"repoUrl": "https://10.0.0.1/x.git"}, "repoUrl", "repoUrl must be a public https:// repository URL"},
		"localhost":    {map[string]any{"repoUrl": "https://localhost/x.git"}, "repoUrl", "repoUrl must be a public https:// repository URL"},
		"null repo":    {map[string]any{"repoUrl": nil}, "repoUrl", "repoUrl must be a public https:// repository URL"},
		"number repo":  {map[string]any{"repoUrl": 5}, "repoUrl", "repoUrl must be a public https:// repository URL"},
		"bad branch":   {map[string]any{"branch": "--upload-pack=x"}, "branch", "branch is not a valid branch name"},
		"empty branch": {map[string]any{"branch": ""}, "branch", "branch is not a valid branch name"},
		"null branch":  {map[string]any{"branch": nil}, "branch", "branch is not a valid branch name"},
		"good + bad":   {map[string]any{"repoUrl": "https://github.com/x/ok", "branch": "a..b"}, "branch", "branch is not a valid branch name"},
	} {
		rec := hs.do("PATCH", path, tok, c.body)
		got := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != 400 || got["error"] != "invalid_settings" || got["field"] != c.field || got["message"] != c.msg {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if svc, _ := hs.st.GetService(ctx, f.ServiceID); svc.Branch != "master" || *svc.RepoURL != "https://tok123@github.com/x/new.git" {
		t.Fatal("a refused PATCH changed the source")
	}

	// A legacy repo type may change its source; an image service may not; a
	// managed database has no settings at all; another user gets 404.
	node := testutil.Seed(t, hs.st, store.TypeNodejs)
	expectStatus(t, hs.do("PATCH", "/services/"+node.ServiceID+"/settings", hs.token(node.UserID), map[string]any{"branch": "dev"}), 200)
	img, err := hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "img", ServiceType: store.TypeImage, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	rec = hs.do("PATCH", "/services/"+img.ID+"/settings", tok, map[string]any{"repoUrl": "https://github.com/x/y"})
	if got := decode[map[string]any](t, rec); rec.Code != 400 || got["field"] != "repoUrl" || got["message"] != "repoUrl applies only to services built from a repository" {
		t.Fatalf("image %d %v", rec.Code, got)
	}
	redis := testutil.Seed(t, hs.st, store.TypeRedis)
	rec = hs.do("PATCH", "/services/"+redis.ServiceID+"/settings", hs.token(redis.UserID), map[string]any{"repoUrl": "https://github.com/x/y"})
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"settings_not_supported"}`)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	expectStatus(t, hs.do("PATCH", "/services/"+other.ServiceID+"/settings", tok, map[string]any{"branch": "x"}), 404)
	if svc, _ := hs.st.GetService(ctx, other.ServiceID); svc.Branch != "main" {
		t.Fatal("a foreign PATCH changed the branch")
	}
}
