package api

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestCreateAndListServices(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	intruder := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)

	rec := hs.do("POST", "/services", tok, map[string]any{
		"projectId": f.ProjectID, "name": "web", "repoUrl": "https://github.com/x/y",
	})
	expectStatus(t, rec, 200)
	svc := decode[map[string]any](t, rec)
	if svc["serviceType"] != "app" || svc["branch"] != "main" || svc["positionX"] != 0.0 || svc["projectId"] != f.ProjectID {
		t.Fatalf("service %v", svc)
	}
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "name": "cache", "serviceType": "redis"})
	expectStatus(t, rec, 200)
	if decode[map[string]any](t, rec)["repoUrl"] != nil {
		t.Fatal("redis repoUrl should be null")
	}

	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": intruder.ProjectID, "name": "sneaky", "serviceType": "redis"})
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"Project not found"}`)

	good := func(m map[string]any) map[string]any {
		out := map[string]any{"projectId": f.ProjectID, "name": "api", "repoUrl": "https://x.y/z"}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	for name, c := range map[string]struct {
		body map[string]any
		code string
	}{
		"app without repo": {map[string]any{"projectId": f.ProjectID, "name": "api"}, "repo_url_required"},
		"unknown type":     {good(map[string]any{"serviceType": "php"}), "invalid_request"},
		"bad url":          {good(map[string]any{"repoUrl": "not a url"}), "invalid_repo_url"},
		"short name":       {good(map[string]any{"name": "a"}), "invalid_request"},
		"long name":        {good(map[string]any{"name": strings.Repeat("a", 101)}), "invalid_request"},
		"nul in name":      {good(map[string]any{"name": "ap\u0000i"}), "invalid_request"},
		"no project":       {map[string]any{"name": "api", "repoUrl": "https://x.y/z"}, "invalid_request"},
		"file url":         {good(map[string]any{"repoUrl": "file:///etc/passwd"}), "invalid_repo_url"},
		"ext url":          {good(map[string]any{"repoUrl": "ext::sh -c id"}), "invalid_repo_url"},
		"ssh url":          {good(map[string]any{"repoUrl": "ssh://git@h/x"}), "invalid_repo_url"},
		"scp url":          {good(map[string]any{"repoUrl": "git@github.com:x/y.git"}), "invalid_repo_url"},
		"http url":         {good(map[string]any{"repoUrl": "http://x.y/z"}), "invalid_repo_url"},
		"no-break space":   {good(map[string]any{"repoUrl": "https://h/x y"}), "invalid_repo_url"},
		"line separator":   {good(map[string]any{"repoUrl": "https://h/x y"}), "invalid_repo_url"},
		"fullwidth host":   {good(map[string]any{"repoUrl": "https://ｈost/x"}), "invalid_repo_url"},
		"nul in url":       {good(map[string]any{"repoUrl": "https://h/x\u0000"}), "invalid_repo_url"},
		// CTO-4 (Task 6a): literal IPs and localhost names, no DNS in the API.
		"loopback v4 host":       {good(map[string]any{"repoUrl": "https://127.0.0.1/x.git"}), "invalid_repo_url"},
		"loopback v6 host":       {good(map[string]any{"repoUrl": "https://[::1]/x.git"}), "invalid_repo_url"},
		"localhost host":         {good(map[string]any{"repoUrl": "https://localhost/x.git"}), "invalid_repo_url"},
		"localhost any case":     {good(map[string]any{"repoUrl": "https://LocalHost/x.git"}), "invalid_repo_url"},
		"localhost trailing dot": {good(map[string]any{"repoUrl": "https://localhost./x.git"}), "invalid_repo_url"},
		"sub.localhost":          {good(map[string]any{"repoUrl": "https://a.localhost/x.git"}), "invalid_repo_url"},
		"metadata host":          {good(map[string]any{"repoUrl": "https://169.254.169.254/x.git"}), "invalid_repo_url"},
		"mapped metadata host":   {good(map[string]any{"repoUrl": "https://[::ffff:169.254.169.254]/x.git"}), "invalid_repo_url"},
		"public literal ip":      {good(map[string]any{"repoUrl": "https://140.82.112.3/x.git"}), "invalid_repo_url"},
		"inet_aton short form":   {good(map[string]any{"repoUrl": "https://127.1/x.git"}), "invalid_repo_url"},
		"decimal ip":             {good(map[string]any{"repoUrl": "https://2130706433/x.git"}), "invalid_repo_url"},
		"token at loopback":      {good(map[string]any{"repoUrl": "https://tok@127.0.0.1:8443/x.git"}), "invalid_repo_url"},
		"two at signs":           {good(map[string]any{"repoUrl": "https://a:b@c@github.com/x.git"}), "invalid_repo_url"},
		"option branch":          {good(map[string]any{"branch": "--upload-pack=x"}), "invalid_request"},
		"empty branch":           {good(map[string]any{"branch": ""}), "invalid_request"},
		"wrong type serviceType": {good(map[string]any{"serviceType": 5}), "invalid_request"},
	} {
		rec := hs.do("POST", "/services", tok, c.body)
		if rec.Code != 400 {
			t.Errorf("%s: status %d", name, rec.Code)
			continue
		}
		expectBody(t, rec, `{"error":"`+c.code+`"}`)
	}

	all := decode[[]map[string]any](t, hs.do("GET", "/services", tok, nil))
	scoped := decode[[]map[string]any](t, hs.do("GET", "/services?projectId="+f.ProjectID, tok, nil))
	foreign := decode[[]map[string]any](t, hs.do("GET", "/services?projectId="+intruder.ProjectID, tok, nil))
	if len(all) != 3 || len(scoped) != 3 || len(foreign) != 0 {
		t.Fatalf("all=%d scoped=%d foreign=%d", len(all), len(scoped), len(foreign))
	}
	// A project id that cannot exist (NUL byte) is an empty list, not a 500.
	rec = hs.do("GET", "/services?projectId=%00", tok, nil)
	expectStatus(t, rec, 200)
	expectBody(t, rec, `[]`)
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": "a\u0000b", "name": "api", "serviceType": "redis"})
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"Project not found"}`)
	expectStatus(t, hs.do("POST", "/services", "", map[string]any{}), 401)
	expectStatus(t, hs.do("GET", "/services", "", nil), 401)
}

// STAFF-2 / PROD-1: image is refused at create until the task that makes it
// deployable (P2-7). postgres and mysql are created since P2-4 (below).
// app builds like docker and is accepted.
func TestCreateServiceRefusesUnavailableTypes(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	for _, typ := range []string{store.TypeImage} {
		for _, body := range []map[string]any{
			{"projectId": f.ProjectID, "name": "new-" + typ, "serviceType": typ},
			// Task 11 bodies: {database} for postgres/mysql, {image} for image.
			createBodyFor(f.ProjectID, typ),
		} {
			rec := hs.do("POST", "/services", tok, body)
			expectStatus(t, rec, 400)
			expectBody(t, rec, `{"error":"service_type_not_available"}`)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "Service" WHERE "name" LIKE 'new-%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("refused types created %d rows, err %v", n, err)
	}

	rec := hs.do("POST", "/services", tok, map[string]any{
		"projectId": f.ProjectID, "name": "app", "serviceType": "app", "repoUrl": "https://github.com/x/y",
	})
	expectStatus(t, rec, 200)
	if got := decode[map[string]any](t, rec)["serviceType"]; got != "app" {
		t.Fatalf("app serviceType %v", got)
	}
}

// Plan 4 P2-4 (STAFF-2 / PROD-1): postgres and mysql are created, by the
// {database} body (name defaults to the type) and by serviceType; their
// generated password key is reserved for the env API.
func TestCreateServicePostgresMySQL(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL} {
		rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "database": typ})
		expectStatus(t, rec, 200)
		got := decode[map[string]any](t, rec)
		if got["serviceType"] != typ || got["name"] != typ || got["repoUrl"] != nil {
			t.Fatalf("database %s: %v", typ, got)
		}
		id, _ := got["id"].(string)
		key := store.PostgresPasswordEnv
		if typ == store.TypeMySQL {
			key = store.MySQLPasswordEnv
		}
		rec = hs.do("POST", "/services/"+id+"/env", tok, map[string]any{"key": key, "value": "x"})
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"reserved_env_var"}`)
		expectStatus(t, hs.do("DELETE", "/services/"+id+"/env/"+key, tok, nil), 400)
		// SEC-2: a switch that would turn auth off cannot be set; an old row
		// of that name can still be deleted.
		off := "POSTGRES_HOST_AUTH_METHOD"
		if typ == store.TypeMySQL {
			off = "MYSQL_ALLOW_EMPTY_PASSWORD"
		}
		rec = hs.do("POST", "/services/"+id+"/env", tok, map[string]any{"key": off, "value": "trust"})
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"reserved_env_var"}`)
		if _, err := hs.st.UpsertEnvVar(context.Background(), id, off, "enc:v1:old"); err != nil {
			t.Fatal(err)
		}
		if rec := hs.do("DELETE", "/services/"+id+"/env/"+off, tok, nil); rec.Code >= 300 {
			t.Fatalf("delete %s: %d %s", off, rec.Code, rec.Body)
		}

		rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "name": "db-" + typ, "serviceType": typ})
		expectStatus(t, rec, 200)
		if got := decode[map[string]any](t, rec)["serviceType"]; got != typ {
			t.Fatalf("serviceType body %s: %v", typ, got)
		}
	}
}

// createBodyFor is the Plan 4 Task 11 create body of an unavailable type.
func createBodyFor(projectID, typ string) map[string]any {
	if typ == store.TypeImage {
		return map[string]any{"projectId": projectID, "name": "new-" + typ, "image": "nginx:1.27"}
	}
	return map[string]any{"projectId": projectID, "name": "new-" + typ, "database": typ}
}

func TestCreateServiceBodyErrors(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeRedis)
	tok := hs.token(f.UserID)
	rec := hs.doRaw("POST", "/services", tok, strings.NewReader(`{"projectId":`), nil)
	expectStatus(t, rec, 400)
	rec = hs.doRaw("POST", "/services", tok, strings.NewReader(`{"projectId":"`+f.ProjectID+`","name":"`+strings.Repeat("a", 2<<20)+`"}`), nil)
	expectStatus(t, rec, 413)
}

func TestRepoURLCredentialsMasked(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)

	rec := hs.do("POST", "/services", tok, map[string]any{
		"projectId": f.ProjectID, "name": "private", "repoUrl": "https://tok123@github.com/x/y",
	})
	expectStatus(t, rec, 200)
	created := decode[map[string]any](t, rec)
	if created["repoUrl"] != "https://****@github.com/x/y" {
		t.Fatalf("create response repoUrl %v", created["repoUrl"])
	}
	stored, err := hs.st.GetService(ctx, created["id"].(string))
	if err != nil || stored.RepoURL == nil || *stored.RepoURL != "https://tok123@github.com/x/y" {
		t.Fatalf("store row %+v err %v", stored, err)
	}

	// A token in the query string of a stored (Node-era) URL is masked too.
	q := "https://h/x?token=ghp_Q"
	if _, err := hs.st.CreateService(ctx, store.NewService{
		ProjectID: f.ProjectID, Name: "query", ServiceType: store.TypeNodejs, RepoURL: &q, Branch: "main",
	}); err != nil {
		t.Fatal(err)
	}
	list := hs.do("GET", "/services", tok, nil)
	expectStatus(t, list, 200)
	if body := list.Body.String(); strings.Contains(body, "tok123") || strings.Contains(body, "ghp_Q") ||
		!strings.Contains(body, "https://****@github.com/x/y") {
		t.Fatalf("list leaks or lost the url: %s", body)
	}
}

func outboxEvents(t *testing.T) [][2]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT "type", "payload"::text FROM "OutboxEvent" ORDER BY "createdAt"`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var e [2]string
		if err := rows.Scan(&e[0], &e[1]); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func deploymentCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM "Deployment"`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDeployService(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	node := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(node.UserID)

	rec := hs.do("POST", "/services/"+node.ServiceID+"/deploy", tok, map[string]any{"commitSha": "HEAD"})
	expectStatus(t, rec, 200)
	resp := decode[map[string]string](t, rec)
	dep, _ := hs.st.GetDeployment(ctx, resp["deploymentId"])
	if resp["status"] != "queued" || dep.CommitSha != "HEAD" {
		t.Fatalf("resp %v dep %+v", resp, dep)
	}
	ev := outboxEvents(t)
	if len(ev) != 1 || ev[0][0] != store.EventBuildRequested || ev[0][1] != `{"deploymentId": "`+dep.ID+`"}` {
		t.Fatalf("outbox %v", ev)
	}
	expectStatus(t, hs.do("POST", "/services/"+node.ServiceID+"/deploy", tok, map[string]any{"commitSha": "ab"}), 400)

	redis := testutil.Seed(t, hs.st, store.TypeRedis)
	rec = hs.do("POST", "/services/"+redis.ServiceID+"/deploy", tok, nil)
	expectStatus(t, rec, 404) // not the caller's service
	expectBody(t, rec, `{"error":"service_not_found"}`)

	resp = decode[map[string]string](t, hs.do("POST", "/services/"+redis.ServiceID+"/deploy", hs.token(redis.UserID), nil))
	dep, _ = hs.st.GetDeployment(ctx, resp["deploymentId"])
	ev = outboxEvents(t)
	if dep.CommitSha != "latest" || ev[len(ev)-1][0] != store.EventDeployRequested {
		t.Fatalf("managed deploy: sha=%s outbox=%v", dep.CommitSha, ev)
	}
}

func TestDeployDefaultsToTheServiceBranch(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	for branch, want := range map[string]string{"master": "master", "main": "main", "feature/x": "HEAD", "v1": "HEAD"} {
		rec := hs.do("POST", "/services", tok, map[string]any{
			"projectId": f.ProjectID, "name": "b-" + strings.ReplaceAll(branch, "/", "-"),
			"repoUrl": "https://github.com/x/y", "branch": branch,
		})
		expectStatus(t, rec, 200)
		id := decode[map[string]any](t, rec)["id"].(string)
		resp := decode[map[string]string](t, hs.do("POST", "/services/"+id+"/deploy", tok, nil))
		dep, err := hs.st.GetDeployment(ctx, resp["deploymentId"])
		if err != nil || dep.CommitSha != want {
			t.Errorf("branch %q: commitSha %q (err %v), want %q", branch, dep.CommitSha, err, want)
		}
	}
}

func TestDeployRejectsUnsafeRefsAndUnknownServices(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/deploy"
	for _, sha := range []string{"--upload-pack=touch /tmp/pwn", "-abc", "a..bc", "feature/x", "ab", "", "abc\u0000d", strings.Repeat("a", 101)} {
		rec := hs.do("POST", base, tok, map[string]any{"commitSha": sha})
		if rec.Code != 400 {
			t.Errorf("commitSha %q: status %d", sha, rec.Code)
			continue
		}
		expectBody(t, rec, `{"error":"invalid_request"}`)
	}
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"commitSha": "abcdef1234"}), 200)
	rec := hs.doRaw("POST", base, tok, strings.NewReader(`{"commitSha":`), nil)
	expectStatus(t, rec, 400)
	if deploymentCount(t) != 1 || len(outboxEvents(t)) != 1 {
		t.Fatalf("rejected requests left rows: %d deployments, %v", deploymentCount(t), outboxEvents(t))
	}

	// Invalid, missing and foreign ids are indistinguishable.
	other := testutil.Seed(t, hs.st, store.TypeNodejs)
	for name, id := range map[string]string{"foreign": other.ServiceID, "missing": "cabc123missing", "nul": "%00", "bad utf8": "%ff", "too long": strings.Repeat("a", 65)} {
		rec := hs.do("POST", "/services/"+id+"/deploy", tok, nil)
		if rec.Code != 404 {
			t.Errorf("%s: status %d", name, rec.Code)
			continue
		}
		expectBody(t, rec, `{"error":"service_not_found"}`)
	}
	expectStatus(t, hs.do("POST", base, "", nil), 401)
	if deploymentCount(t) != 1 {
		t.Fatal("a denied deploy created a deployment")
	}
}

func TestDeployDeletedServiceIs404(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	if err := hs.st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	rec := hs.do("POST", "/services/"+f.ServiceID+"/deploy", hs.token(f.UserID), nil)
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"service_not_found"}`)
	if deploymentCount(t) != 0 || len(outboxEvents(t)) != 0 {
		t.Fatal("deploy of a deleted service left rows")
	}
}

// Plan 4 Part 1 gate STAFF-4/PROD-G3: a Node/Next/React service cannot build
// any more, so its deploy answers 409 builder_removed and writes nothing; a
// legacy docker service still deploys.
func TestDeployRemovedBuilderTypesIs409(t *testing.T) {
	hs := newHarness(t)
	for _, typ := range []string{store.TypeNodejs, store.TypeNextjs, store.TypeReact} {
		f := testutil.Seed(t, hs.st, typ)
		rec := hs.do("POST", "/services/"+f.ServiceID+"/deploy", hs.token(f.UserID), map[string]any{"commitSha": "HEAD"})
		expectStatus(t, rec, 409)
		expectBody(t, rec, `{"error":"builder_removed"}`)
	}
	if deploymentCount(t) != 0 || len(outboxEvents(t)) != 0 {
		t.Fatal("a refused deploy left rows")
	}
	docker := testutil.Seed(t, hs.st, store.TypeDocker)
	expectStatus(t, hs.do("POST", "/services/"+docker.ServiceID+"/deploy", hs.token(docker.UserID), nil), 200)
}

func TestServiceEnvIsEncryptedAndMasked(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"

	rec := hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": "s3cret"})
	expectStatus(t, rec, 200)
	if v := decode[map[string]any](t, rec); v["value"] != "********" || v["key"] != "API_KEY" {
		t.Fatalf("set response %v", v)
	}
	raw, _ := hs.st.EnvMap(ctx, f.ServiceID)
	if !secrets.IsEncrypted(raw["API_KEY"]) {
		t.Fatalf("stored value not encrypted: %q", raw["API_KEY"])
	}

	if _, err := hs.st.UpsertEnvVar(ctx, f.ServiceID, "LEGACY", "plain"); err != nil { // written by the Node API before encryption
		t.Fatal(err)
	}
	masked := decode[[]map[string]any](t, hs.do("GET", base, tok, nil))
	revealed := decode[[]map[string]any](t, hs.do("GET", base+"?reveal=true", tok, nil))
	if len(masked) != 2 || masked[0]["value"] != "********" || masked[1]["value"] != "********" ||
		revealed[0]["value"] != "s3cret" || revealed[1]["value"] != "plain" {
		t.Fatalf("masked %v revealed %v", masked, revealed)
	}
	if body := hs.do("GET", base, tok, nil).Body.String(); strings.Contains(body, "s3cret") || strings.Contains(body, "enc:v1:") {
		t.Fatalf("masked list leaks: %s", body)
	}
	// Setting an existing key replaces the value (still one row).
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": "n3w"}), 200)
	revealed = decode[[]map[string]any](t, hs.do("GET", base+"?reveal=true", tok, nil))
	if len(revealed) != 2 || revealed[0]["value"] != "n3w" {
		t.Fatalf("after overwrite %v", revealed)
	}

	for _, body := range []map[string]any{
		{"key": "", "value": "x"}, {"key": "B"}, {"key": "A B", "value": "x"}, {"key": "A=B", "value": "x"},
		{"key": "#X", "value": "x"}, {"key": "-X", "value": "x"}, {"key": ".X", "value": "x"},
		{"key": "Kéy", "value": "x"}, {"key": "K\u0000", "value": "x"}, {"key": strings.Repeat("A", 257), "value": "x"},
		{"key": "OK", "value": "a\nb"}, {"key": "OK", "value": "a\rb"}, {"key": "OK", "value": "a\u0000b"},
		{"key": "OK", "value": strings.Repeat("v", 32<<10+1)},
	} {
		rec := hs.do("POST", base, tok, body)
		if rec.Code != 400 {
			t.Errorf("%.40v: status %d", body, rec.Code)
		}
	}
	// Keys the worker accepts (dash, dot, leading digit) and an empty value are fine.
	for _, key := range []string{"BAD-KEY", "my.key", "1ST", "_X", strings.Repeat("A", 256)} {
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": key, "value": ""}), 200)
	}

	rec = hs.do("DELETE", base+"/API_KEY", tok, nil)
	expectBody(t, rec, `{"deleted":true}`)
	if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); raw["API_KEY"] != "" {
		t.Fatal("key not deleted")
	}
	// Unknown and unstorable keys answer the same way.
	for _, key := range []string{"NOPE", "%00", "%ff"} {
		rec = hs.do("DELETE", base+"/"+key, tok, nil)
		expectStatus(t, rec, 200)
		expectBody(t, rec, `{"deleted":true}`)
	}
}

func TestServiceEnvOwnership(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	other := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	if _, err := hs.st.UpsertEnvVar(ctx, other.ServiceID, "KEEP", "v"); err != nil {
		t.Fatal(err)
	}
	deleted := testutil.Seed(t, hs.st, store.TypeNodejs)
	if err := hs.st.SoftDeleteService(ctx, deleted.ServiceID); err != nil {
		t.Fatal(err)
	}

	for name, id := range map[string]string{
		"foreign": other.ServiceID, "missing": "cabc123missing", "nul": "%00", "bad utf8": "%ff",
		"too long": strings.Repeat("a", 65),
	} {
		for _, c := range []struct {
			method, suffix string
			body           any
		}{
			{"GET", "/env", nil}, {"GET", "/env?reveal=true", nil},
			{"POST", "/env", map[string]any{"key": "X", "value": "y"}},
			{"DELETE", "/env/KEEP", nil},
		} {
			rec := hs.do(c.method, "/services/"+id+c.suffix, tok, c.body)
			if rec.Code != 404 || rec.Body.String() != `{"error":"service_not_found"}`+"\n" {
				t.Errorf("%s %s %s: %d %s", name, c.method, c.suffix, rec.Code, rec.Body.String())
			}
		}
	}
	// A soft-deleted service's own owner cannot reach its env either.
	expectStatus(t, hs.do("GET", "/services/"+deleted.ServiceID+"/env", hs.token(deleted.UserID), nil), 404)
	expectStatus(t, hs.do("GET", "/services/"+other.ServiceID+"/env", "", nil), 401)

	raw, _ := hs.st.EnvMap(ctx, other.ServiceID)
	if len(raw) != 1 || raw["KEEP"] != "v" {
		t.Fatalf("the intruder changed another tenant's env: %v", raw)
	}
}

func TestServiceEnvBodyErrors(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"
	expectStatus(t, hs.doRaw("POST", base, tok, strings.NewReader(`{"key":`), nil), 400)
	expectStatus(t, hs.doRaw("POST", base, tok, strings.NewReader(`{"key":"A","value":1}`), nil), 400)
	expectStatus(t, hs.doRaw("POST", base, tok, strings.NewReader(`{"key":"A","value":"`+strings.Repeat("v", 2<<20)+`"}`), nil), 413)
}

func TestDeleteServiceQueuesTeardown(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeRedis)
	tok := hs.token(f.UserID)

	expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID, hs.token("someone-else"), nil), 404)
	if _, err := hs.st.GetService(ctx, f.ServiceID); err != nil || len(outboxEvents(t)) != 0 {
		t.Fatalf("a foreign delete changed state: %v %v", err, outboxEvents(t))
	}

	rec := hs.do("DELETE", "/services/"+f.ServiceID+"?purgeData=true", tok, nil)
	expectStatus(t, rec, 202)
	expectBody(t, rec, `{"deleted":true}`)
	if _, err := hs.st.GetService(ctx, f.ServiceID); err == nil {
		t.Fatal("service still visible")
	}
	ev := outboxEvents(t)
	if len(ev) != 1 || ev[0][0] != store.EventTeardownRequested ||
		ev[0][1] != `{"purgeData": true, "serviceId": "`+f.ServiceID+`"}` {
		t.Fatalf("outbox %v", ev)
	}
	rec = hs.do("DELETE", "/services/"+f.ServiceID+"?purgeData=false", tok, nil)
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"service_not_found"}`)
	if len(outboxEvents(t)) != 1 {
		t.Fatal("a repeated delete queued a second teardown")
	}
	// Gone from every owner-scoped read.
	if list := decode[[]map[string]any](t, hs.do("GET", "/services", tok, nil)); len(list) != 0 {
		t.Fatalf("deleted service listed: %v", list)
	}
}

func TestDeleteServiceDefaultsToKeepingData(t *testing.T) {
	hs := newHarness(t)
	for _, typ := range []string{store.TypeDocker, store.TypeNodejs, store.TypeNextjs, store.TypeReact} {
		g := testutil.Seed(t, hs.st, typ)
		expectStatus(t, hs.do("DELETE", "/services/"+g.ServiceID, hs.token(g.UserID), nil), 202)
		ev := outboxEvents(t)
		if last := ev[len(ev)-1][1]; last != `{"purgeData": false, "serviceId": "`+g.ServiceID+`"}` {
			t.Errorf("%s: payload %s", typ, last)
		}
	}
	for _, q := range []string{"", "?purgeData=", "?purgeData=false", "?other=1"} {
		g := testutil.Seed(t, hs.st, store.TypeNodejs)
		expectStatus(t, hs.do("DELETE", "/services/"+g.ServiceID+q, hs.token(g.UserID), nil), 202)
		ev := outboxEvents(t)
		if last := ev[len(ev)-1][1]; last != `{"purgeData": false, "serviceId": "`+g.ServiceID+`"}` {
			t.Errorf("query %q: payload %s", q, last)
		}
	}
}

// Ruling 2: only absent, empty, true and false are accepted, and a bad value is
// refused before anything commits.
func TestDeleteServiceRejectsInvalidPurgeData(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	for _, q := range []string{"?purgeData=TRUE", "?purgeData=True", "?purgeData=1", "?purgeData=yes", "?purgeData=0", "?purgeData=%20true",
		"?purgeData=true&purgeData=false", "?purgeData=false&purgeData=true", "?purgeData=true&purgeData=", "?purgeData=null"} {
		rec := hs.do("DELETE", "/services/"+f.ServiceID+q, tok, nil)
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"invalid_purge_data"}`)
		if _, err := hs.st.GetService(context.Background(), f.ServiceID); err != nil {
			t.Fatalf("%s: service was deleted: %v", q, err)
		}
		if len(outboxEvents(t)) != 0 {
			t.Fatalf("%s: outbox row written", q)
		}
	}
	// A foreign caller still sees 404, not a validation answer.
	expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID+"?purgeData=bad", hs.token("someone-else"), nil), 404)
	// true is accepted.
	expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID+"?purgeData=true", tok, nil), 202)
}

// Ruling 3: a managed database needs an explicit choice.
func TestDeleteManagedServiceRequiresExplicitPurgeChoice(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	// Plan 4 Task 1: every managed type (store.IsManaged), Postgres and MySQL included.
	for _, typ := range []string{store.TypeRedis, store.TypeMongoDB, store.TypePostgres, store.TypeMySQL} {
		f := testutil.Seed(t, hs.st, typ)
		tok := hs.token(f.UserID)
		for _, q := range []string{"", "?purgeData=", "?other=1"} {
			rec := hs.do("DELETE", "/services/"+f.ServiceID+q, tok, nil)
			expectStatus(t, rec, 400)
			expectBody(t, rec, `{"error":"purge_choice_required"}`)
			if _, err := hs.st.GetService(ctx, f.ServiceID); err != nil {
				t.Fatalf("%s %q: soft deleted: %v", typ, q, err)
			}
		}
		if len(outboxEvents(t)) != 0 {
			t.Fatalf("%s: outbox row written without a choice", typ)
		}
		// A foreign caller learns nothing: 404, not 400.
		expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID, hs.token("someone-else"), nil), 404)
		// A bad value is invalid_purge_data, not a missing choice.
		rec := hs.do("DELETE", "/services/"+f.ServiceID+"?purgeData=yes", tok, nil)
		expectBody(t, rec, `{"error":"invalid_purge_data"}`)
	}
	for _, c := range []struct{ typ, q, want string }{
		{store.TypeRedis, "?purgeData=false", "false"}, {store.TypeRedis, "?purgeData=true", "true"},
		{store.TypeMongoDB, "?purgeData=false", "false"}, {store.TypeMongoDB, "?purgeData=true", "true"},
		{store.TypePostgres, "?purgeData=false", "false"}, {store.TypeMySQL, "?purgeData=true", "true"},
	} {
		f := testutil.Seed(t, hs.st, c.typ)
		expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID+c.q, hs.token(f.UserID), nil), 202)
		ev := outboxEvents(t)
		if last := ev[len(ev)-1][1]; last != `{"purgeData": `+c.want+`, "serviceId": "`+f.ServiceID+`"}` {
			t.Errorf("%s %s: payload %s", c.typ, c.q, last)
		}
	}
}

func TestDeleteServiceRejectsBadIDs(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeRedis)
	tok := hs.token(f.UserID)
	for _, id := range []string{"%00", "%ff", strings.Repeat("a", 65), "cabc123missing", "..%2fx"} {
		rec := hs.do("DELETE", "/services/"+id, tok, nil)
		expectStatus(t, rec, 404)
		expectBody(t, rec, `{"error":"service_not_found"}`)
	}
	expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID, "", nil), 401)
	if len(outboxEvents(t)) != 0 {
		t.Fatal("a rejected delete queued a teardown")
	}
}

func TestConcurrentDeletesQueueOneTeardown(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	const n = 8
	codes := make(chan int, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			codes <- hs.do("DELETE", "/services/"+f.ServiceID, tok, nil).Code
		}()
	}
	close(start)
	got := map[int]int{}
	for i := 0; i < n; i++ {
		got[<-codes]++
	}
	if got[202] != 1 || got[404] != n-1 || len(outboxEvents(t)) != 1 {
		t.Fatalf("codes %v, outbox %v", got, outboxEvents(t))
	}
}

// SEC-1 / STAFF-1: the worker generates the managed password and keeps it in
// the env table; the API must not let a caller overwrite or drop it.
func TestManagedPasswordKeysAreReserved(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	for _, c := range []struct{ typ, key string }{
		{store.TypeRedis, "REDIS_PASSWORD"}, {store.TypeMongoDB, "MONGO_INITDB_ROOT_PASSWORD"},
	} {
		f := testutil.Seed(t, hs.st, c.typ)
		tok := hs.token(f.UserID)
		base := "/services/" + f.ServiceID + "/env"
		if _, err := hs.st.UpsertEnvVar(ctx, f.ServiceID, c.key, "generated"); err != nil {
			t.Fatal(err)
		}
		rec := hs.do("POST", base, tok, map[string]any{"key": c.key, "value": "attacker"})
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"reserved_env_var"}`)
		rec = hs.do("DELETE", base+"/"+c.key, tok, nil)
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"reserved_env_var"}`)
		if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); raw[c.key] != "generated" {
			t.Fatalf("%s: managed password changed: %q", c.typ, raw[c.key])
		}
		// Other keys on a managed service stay writable.
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "OTHER", "value": "v"}), 200)
	}
	// The same names are ordinary on a non-managed service.
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	base := "/services/" + f.ServiceID + "/env"
	for _, key := range []string{"REDIS_PASSWORD", "MONGO_INITDB_ROOT_PASSWORD"} {
		expectStatus(t, hs.do("POST", base, hs.token(f.UserID), map[string]any{"key": key, "value": "mine"}), 200)
		expectStatus(t, hs.do("DELETE", base+"/"+key, hs.token(f.UserID), nil), 200)
	}
}

// P2-5 STAFF-1: the managed images' settings the published variables
// describe (user, database, port, data dir) cannot be set: 400
// reserved_env_var, nothing stored. A row written before can still be
// deleted, and the names stay ordinary on other types.
func TestManagedSetupKeysAreReserved(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	for _, c := range []struct{ typ, key string }{
		{store.TypePostgres, "POSTGRES_USER"}, {store.TypePostgres, "POSTGRES_DB"}, {store.TypePostgres, "PGDATA"},
		{store.TypePostgres, "PGPORT"}, {store.TypeMySQL, "MYSQL_DATABASE"}, {store.TypeMySQL, "MYSQL_TCP_PORT"},
		{store.TypeMongoDB, "MONGO_INITDB_ROOT_USERNAME"},
		// P2-5 re-review RR-1/RR-2: whole image namespaces.
		{store.TypeMySQL, "MYSQL_USER"}, {store.TypeMySQL, "MYSQL_PASSWORD"}, {store.TypeMySQL, "MYSQL_ROOT_HOST"},
		{store.TypePostgres, "POSTGRES_INITDB_ARGS"}, {store.TypeMongoDB, "MONGO_INITDB_DATABASE"},
	} {
		f := testutil.Seed(t, hs.st, c.typ)
		tok := hs.token(f.UserID)
		base := "/services/" + f.ServiceID + "/env"
		rec := hs.do("POST", base, tok, map[string]any{"key": c.key, "value": "other"})
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"reserved_env_var"}`)
		if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); raw[c.key] != "" {
			t.Fatalf("%s %s stored: %q", c.typ, c.key, raw[c.key])
		}
		if _, err := hs.st.UpsertEnvVar(ctx, f.ServiceID, c.key, "enc:v1:old"); err != nil {
			t.Fatal(err)
		}
		expectStatus(t, hs.do("DELETE", base+"/"+c.key, tok, nil), 200)
		if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); raw[c.key] != "" {
			t.Fatalf("%s %s not deleted", c.typ, c.key)
		}
	}
	f := testutil.Seed(t, hs.st, store.TypeApp)
	for _, key := range []string{"POSTGRES_USER", "PGDATA", "MYSQL_DATABASE", "MYSQL_PASSWORD", "MONGO_INITDB_ROOT_USERNAME"} {
		expectStatus(t, hs.do("POST", "/services/"+f.ServiceID+"/env", hs.token(f.UserID), map[string]any{"key": key, "value": "mine"}), 200)
	}
}

// Plan 4 P2-2: INFRAPILOT_ names are system variables. Writing one answers
// 400 reserved_variable on every service type, in any letter case; nothing is
// stored. A Node-era row with the prefix can still be deleted (the worker
// overrides it at run time anyway).
func TestSystemVariablePrefixIsReserved(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	for _, typ := range []string{store.TypeApp, store.TypeRedis} {
		f := testutil.Seed(t, hs.st, typ)
		tok := hs.token(f.UserID)
		base := "/services/" + f.ServiceID + "/env"
		for _, key := range []string{"INFRAPILOT_X", "INFRAPILOT_SERVICE_ID", "infrapilot_public_domain", "Infrapilot_"} {
			rec := hs.do("POST", base, tok, map[string]any{"key": key, "value": "spoof"})
			expectStatus(t, rec, 400)
			expectBody(t, rec, `{"error":"reserved_variable"}`)
		}
		if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); len(raw) != 0 {
			t.Fatalf("%s: stored %v", typ, raw)
		}
		// Look-alikes are ordinary names.
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "MY_INFRAPILOT_X", "value": "v"}), 200)
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "INFRAPILOT", "value": "v"}), 200)

		if _, err := hs.st.UpsertEnvVar(ctx, f.ServiceID, "INFRAPILOT_OLD", "legacy"); err != nil {
			t.Fatal(err)
		}
		expectStatus(t, hs.do("DELETE", base+"/INFRAPILOT_OLD", tok, nil), 200)
		if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); raw["INFRAPILOT_OLD"] != "" {
			t.Fatalf("%s: Node-era INFRAPILOT_ row not deleted", typ)
		}
	}
	// Another user's service is still 404 first.
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	rec := hs.do("POST", "/services/"+f.ServiceID+"/env", hs.token(other.UserID), map[string]any{"key": "INFRAPILOT_X", "value": "v"})
	expectStatus(t, rec, 404)
}

// SEC-2: a reveal leaves an audit line with who/what/which request, and never
// the keys or values themselves.
func TestRevealIsLoggedWithoutSecrets(t *testing.T) {
	var buf bytes.Buffer
	hs := newHarnessWith(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&buf, nil)) })
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "TOP_SECRET_KEY", "value": "hunter2-value"}), 200)

	buf.Reset()
	expectStatus(t, hs.do("GET", base, tok, nil), 200)
	if strings.Contains(buf.String(), "reveal") {
		t.Fatalf("a masked read logged a reveal: %s", buf.String())
	}
	rec := hs.do("GET", base+"?reveal=true", tok, nil)
	expectStatus(t, rec, 200)
	out := buf.String()
	for _, want := range []string{"env revealed", "serviceId=" + f.ServiceID, "userId=" + f.UserID, "requestId=" + rec.Header().Get("X-Request-ID")} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	for _, leak := range []string{"TOP_SECRET_KEY", "hunter2-value"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q: %s", leak, out)
		}
	}
}

// PROD-1: a client that echoes the masked placeholder back must never replace
// a real secret with it.
func TestMaskedPlaceholderIsNotAcceptedAsValue(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": "real"}), 200)
	rec := hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": "********"})
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"invalid_env_var"}`)
	revealed := decode[[]map[string]any](t, hs.do("GET", base+"?reveal=true", tok, nil))
	if len(revealed) != 1 || revealed[0]["value"] != "real" {
		t.Fatalf("secret overwritten: %v", revealed)
	}
	if raw, _ := hs.st.EnvMap(ctx, f.ServiceID); len(raw) != 1 {
		t.Fatalf("rows %v", raw)
	}
	// Only the exact placeholder is refused.
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": "*******"}), 200)
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": "********!"}), 200)
}

// STAFF-3: encoding/json turns invalid UTF-8 in a value into U+FFFD before the
// handler sees it, so no separate validity check on the value is needed.
func TestEnvValueInvalidUTF8IsReplacedByDecoder(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"
	expectStatus(t, hs.doRaw("POST", base, tok, strings.NewReader("{\"key\":\"K\",\"value\":\"a\xffb\"}"), nil), 200)
	revealed := decode[[]map[string]any](t, hs.do("GET", base+"?reveal=true", tok, nil))
	if len(revealed) != 1 || revealed[0]["value"] != "a�b" {
		t.Fatalf("stored %q", revealed)
	}
}

// failOutboxInserts makes every INSERT into "OutboxEvent" raise, so the second
// statement of a handler's transaction fails after the first succeeded.
func failOutboxInserts(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`CREATE FUNCTION test_fail_outbox() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'outbox down'; END $$`,
		`CREATE TRIGGER test_fail_outbox BEFORE INSERT ON "OutboxEvent" FOR EACH ROW EXECUTE FUNCTION test_fail_outbox()`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_fail_outbox ON "OutboxEvent"`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_fail_outbox()`)
	})
}

// STAFF-4a: the soft delete and the teardown event commit together.
func TestDeleteServiceIsAtomicWithItsOutboxEvent(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	failOutboxInserts(t)
	expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID, hs.token(f.UserID), nil), 500)
	if _, err := hs.st.GetService(context.Background(), f.ServiceID); err != nil {
		t.Fatalf("service soft-deleted although its teardown event failed: %v", err)
	}
	if len(outboxEvents(t)) != 0 {
		t.Fatal("outbox rows after a failed delete")
	}
}

// STAFF-4b: the deployment row and its outbox event commit together.
func TestDeployServiceIsAtomicWithItsOutboxEvent(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	failOutboxInserts(t)
	expectStatus(t, hs.do("POST", "/services/"+f.ServiceID+"/deploy", hs.token(f.UserID), nil), 500)
	if n := deploymentCount(t); n != 0 {
		t.Fatalf("%d deployment rows left although the outbox event failed", n)
	}
}

// deleteAfterOwnershipCheck returns a Deps option whose store soft-deletes the
// service right after the handler's ownership lookup, so the next statement
// meets a service that has just disappeared (the race the handlers answer 404).
func deleteAfterOwnershipCheck(t *testing.T, serviceID *string) func(*Deps) {
	t.Helper()
	testutil.NeedDB(t, pool) // skips under -short before pool is touched
	cfg := pool.Config().Copy()
	cfg.ConnConfig.Tracer = &afterOwnerLookup{fn: func() {
		_, err := pool.Exec(context.Background(), `UPDATE "Service" SET "deletedAt" = now() WHERE "id" = $1`, *serviceID)
		if err != nil {
			t.Error(err)
		}
	}}
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	return func(d *Deps) { d.Store = store.New(traced) }
}

type afterOwnerLookup struct {
	once sync.Once
	fn   func()
}

func (a *afterOwnerLookup) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (a *afterOwnerLookup) TraceQueryEnd(_ context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if strings.Contains(d.CommandTag.String(), "SELECT") {
		a.once.Do(a.fn)
	}
}

// STAFF-4c: a delete that lands between the ownership check and the write is a
// plain 404 and leaves nothing behind.
func TestDeployRacingADeleteIs404(t *testing.T) {
	var id string
	hs := newHarnessWith(t, deleteAfterOwnershipCheck(t, &id))
	f := testutil.Seed(t, hs.st, store.TypeApp)
	id = f.ServiceID
	rec := hs.do("POST", "/services/"+f.ServiceID+"/deploy", hs.token(f.UserID), nil)
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"service_not_found"}`)
	if deploymentCount(t) != 0 || len(outboxEvents(t)) != 0 {
		t.Fatal("the raced deploy left rows")
	}
}

func TestDeleteRacingADeleteIs404(t *testing.T) {
	var id string
	hs := newHarnessWith(t, deleteAfterOwnershipCheck(t, &id))
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	id = f.ServiceID
	rec := hs.do("DELETE", "/services/"+f.ServiceID, hs.token(f.UserID), nil)
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"service_not_found"}`)
	if len(outboxEvents(t)) != 0 {
		t.Fatal("the raced delete queued a teardown")
	}
}

// Contract: GET /services/:id/env?reveal=true&keys=A,B decrypts only the listed
// keys; every other key stays listed with the masked placeholder. Unknown keys
// are ignored, at most 50 keys, and reveal without keys keeps revealing all.
func TestRevealKeyFilter(t *testing.T) {
	var buf bytes.Buffer
	hs := newHarnessWith(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&buf, nil)) })
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"
	for k, v := range map[string]string{"A": "value-a", "B": "value-b", "C": "value-c"} {
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": k, "value": v}), 200)
	}
	byKey := func(rec *httptest.ResponseRecorder) map[string]string {
		t.Helper()
		expectStatus(t, rec, 200)
		out := map[string]string{}
		for _, e := range decode[[]map[string]any](t, rec) {
			out[e["key"].(string)] = e["value"].(string)
		}
		return out
	}
	eq := func(name string, got, want map[string]string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
			return
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: got %v, want %v", name, got, want)
				return
			}
		}
	}
	const m = "********"
	eq("one key", byKey(hs.do("GET", base+"?reveal=true&keys=B", tok, nil)), map[string]string{"A": m, "B": "value-b", "C": m})
	eq("two keys, spaces and empties", byKey(hs.do("GET", base+"?reveal=true&keys=A,%20C,,", tok, nil)), map[string]string{"A": "value-a", "B": m, "C": "value-c"})
	eq("unknown keys ignored", byKey(hs.do("GET", base+"?reveal=true&keys=NOPE,B,%00,%ff", tok, nil)), map[string]string{"A": m, "B": "value-b", "C": m})
	eq("duplicates", byKey(hs.do("GET", base+"?reveal=true&keys=B,B,B", tok, nil)), map[string]string{"A": m, "B": "value-b", "C": m})
	eq("empty keys reveals nothing", byKey(hs.do("GET", base+"?reveal=true&keys=", tok, nil)), map[string]string{"A": m, "B": m, "C": m})
	eq("keys without reveal stays masked", byKey(hs.do("GET", base+"?keys=B", tok, nil)), map[string]string{"A": m, "B": m, "C": m})
	eq("reveal=false with keys", byKey(hs.do("GET", base+"?reveal=false&keys=B", tok, nil)), map[string]string{"A": m, "B": m, "C": m})
	eq("reveal without keys is unchanged", byKey(hs.do("GET", base+"?reveal=true", tok, nil)), map[string]string{"A": "value-a", "B": "value-b", "C": "value-c"})

	// Only the requested values are decrypted: a corrupt value under another key
	// cannot make the filtered reveal fail.
	if _, err := hs.st.UpsertEnvVar(context.Background(), f.ServiceID, "BROKEN", "enc:v1:not-valid"); err != nil {
		t.Fatal(err)
	}
	eq("other keys are not decrypted", byKey(hs.do("GET", base+"?reveal=true&keys=A", tok, nil)),
		map[string]string{"A": "value-a", "B": m, "C": m, "BROKEN": m})
	expectStatus(t, hs.do("GET", base+"?reveal=true", tok, nil), 500) // unfiltered reveal still decrypts everything

	// 50 keys are accepted, 51 are refused.
	names := make([]string, 51)
	for i := range names {
		names[i] = fmt.Sprintf("K%d", i)
	}
	expectStatus(t, hs.do("GET", base+"?reveal=true&keys="+strings.Join(names[:50], ","), tok, nil), 200)
	rec := hs.do("GET", base+"?reveal=true&keys="+strings.Join(names, ","), tok, nil)
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"invalid_request"}`)

	// Ownership is unchanged, and the audit log still holds ids only.
	expectStatus(t, hs.do("GET", base+"?reveal=true&keys=A", hs.token("intruder"), nil), 404)
	buf.Reset()
	rec = hs.do("GET", base+"?reveal=true&keys=A", tok, nil)
	expectStatus(t, rec, 200)
	out := buf.String()
	for _, want := range []string{"env revealed", "serviceId=" + f.ServiceID, "userId=" + f.UserID, "filtered=true", "revealedKeys=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	for _, leak := range []string{"value-a", "keys=", "BROKEN"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q: %s", leak, out)
		}
	}
}
