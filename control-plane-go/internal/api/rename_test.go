package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// P2-1 (CTO-5): PATCH /services/{id} renames a service: body {name} only,
// owner-checked (404), name cleaned like a project's, the slug recomputed in
// the same transaction (kept when it is a candidate of the new base), 409
// name_taken when another live service of the
// project has that slug.
func TestRenameService(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp) // "svc"
	tok := hs.token(f.UserID)
	path := "/services/" + f.ServiceID

	rec := hs.do("PATCH", path, tok, map[string]any{"name": "  API Server  "})
	expectStatus(t, rec, 200)
	got := decode[map[string]any](t, rec)
	if got["name"] != "API Server" || got["slug"] != "api-server" || got["id"] != f.ServiceID {
		t.Fatalf("rename %v", got)
	}
	if _, has := got["settings"]; !has {
		t.Fatalf("rename answer is not the service: %v", got)
	}
	if svc, _ := hs.st.GetService(ctx, f.ServiceID); svc.Name != "API Server" || svc.Slug != "api-server" {
		t.Fatalf("stored %+v", svc)
	}

	// Clash with another live service's slug (case and punctuation fold).
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "database": "redis", "name": "Cache"})
	expectStatus(t, rec, 200)
	cacheID := decode[map[string]any](t, rec)["id"].(string)
	rec = hs.do("PATCH", path, tok, map[string]any{"name": "cache!"})
	expectStatus(t, rec, 409)
	expectBody(t, rec, `{"error":"name_taken"}`)
	if svc, _ := hs.st.GetService(ctx, f.ServiceID); svc.Name != "API Server" {
		t.Fatalf("a refused rename changed the row: %+v", svc)
	}
	// Renaming to its own slug is fine; a managed database can be renamed.
	expectStatus(t, hs.do("PATCH", path, tok, map[string]any{"name": "api server"}), 200)
	expectStatus(t, hs.do("PATCH", "/services/"+cacheID, tok, map[string]any{"name": "Redis Cache"}), 200)

	// Create clashes answer 409 too.
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "database": "mongodb", "name": "API-Server"})
	expectStatus(t, rec, 409)
	expectBody(t, rec, `{"error":"name_taken"}`)
	// A defaulted name (no "name" in the body) takes the next free -N
	// instead (P2-1 fix round, PROD-1/STAFF-2).
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "repoUrl": "https://github.com/x/api-server.git"})
	expectStatus(t, rec, 200)
	var auto struct{ ID, Name, Slug string }
	if err := json.Unmarshal(rec.Body.Bytes(), &auto); err != nil || auto.Name != "api-server-2" || auto.Slug != "api-server-2" {
		t.Fatalf("defaulted name: %s %v", rec.Body.String(), err)
	}
	// A rename that keeps the base keeps the stored slug (CTO P2-1 ruling 3).
	rec = hs.do("PATCH", "/services/"+auto.ID, tok, map[string]any{"name": "API Server"})
	expectStatus(t, rec, 200)
	if got := decode[map[string]any](t, rec); got["name"] != "API Server" || got["slug"] != "api-server-2" {
		t.Fatalf("cosmetic rename: %v", got)
	}

	// "shared" is reserved (CTO P2-1 ruling 2): a typed name is 400
	// name_reserved on create and rename; a defaulted one becomes shared-2.
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "database": "redis", "name": "Shared"})
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"name_reserved","message":"This name is reserved."}`)
	rec = hs.do("PATCH", path, tok, map[string]any{"name": "shared"})
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"name_reserved","message":"This name is reserved."}`)
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "repoUrl": "https://github.com/x/shared.git"})
	expectStatus(t, rec, 200)
	if err := json.Unmarshal(rec.Body.Bytes(), &auto); err != nil || auto.Name != "shared-2" || auto.Slug != "shared-2" {
		t.Fatalf("defaulted reserved name: %s %v", rec.Body.String(), err)
	}
	rec = hs.do("PATCH", "/services/"+auto.ID, tok, map[string]any{"name": "Shared"})
	expectStatus(t, rec, 200)
	if got := decode[map[string]any](t, rec); got["name"] != "Shared" || got["slug"] != "shared-2" {
		t.Fatalf("shared-2 renamed to Shared: %v", got)
	}

	// A soft-deleted service frees its slug.
	if err := hs.st.SoftDeleteService(ctx, cacheID); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, hs.do("PATCH", path, tok, map[string]any{"name": "redis-cache"}), 200)

	// Bad bodies: 400 invalid_request, nothing changes.
	for _, body := range []string{
		`{}`, `{"name":null}`, `{"name":5}`, `{"name":"x"}`, `{"name":"   "}`,
		`{"name":"a\u0000b"}`, `{"name":"` + strings.Repeat("a", 101) + `"}`,
		`{"name":"ok name","startCommand":"x"}`, `[]`, `{"name":"ok"} {}`,
	} {
		rec := hs.doRaw("PATCH", path, tok, strings.NewReader(body), nil)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"invalid_request"`) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if svc, _ := hs.st.GetService(ctx, f.ServiceID); svc.Name != "redis-cache" {
		t.Fatalf("a bad body changed the row: %+v", svc)
	}

	// Ownership: another user's, deleted, missing, malformed → 404.
	other := testutil.Seed(t, hs.st, store.TypeApp)
	deleted := testutil.Seed(t, hs.st, store.TypeApp)
	_ = hs.st.SoftDeleteService(ctx, deleted.ServiceID)
	for name, id := range map[string]string{"foreign": other.ServiceID, "deleted": deleted.ServiceID, "missing": "cmissing", "nul": "%00"} {
		tk := tok
		if name == "deleted" {
			tk = hs.token(deleted.UserID)
		}
		rec := hs.do("PATCH", "/services/"+id, tk, map[string]any{"name": "taken over"})
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "service_not_found") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if svc, _ := hs.st.GetService(ctx, other.ServiceID); svc.Name != "svc" {
		t.Fatal("a foreign rename changed the row")
	}
	expectStatus(t, hs.do("PATCH", path, "", map[string]any{"name": "no token"}), 401)
}

// GATE-STAFF-1: a rename that changes the slug answers referencedBy, the
// names of the project's other live services whose variables reference the
// old slug (${{<old>.KEY}}); a rename that keeps the slug answers []. Other
// projects, deleted services, shared and look-alike namespaces never count.
func TestRenameListsReferencingServices(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp) // "svc"
	tok := hs.token(f.UserID)
	create := func(projectID, name string, body map[string]any) string {
		t.Helper()
		body["projectId"], body["name"] = projectID, name
		rec := hs.do("POST", "/services", tok, body)
		expectStatus(t, rec, 200)
		return decode[map[string]any](t, rec)["id"].(string)
	}
	setVar := func(id, key, value string) {
		t.Helper()
		expectStatus(t, hs.do("POST", "/services/"+id+"/env", tok, map[string]any{"key": key, "value": value}), 200)
	}
	db := create(f.ProjectID, "db", map[string]any{"database": "postgres"})
	api := create(f.ProjectID, "api", map[string]any{"repoUrl": "https://github.com/x/api.git"})
	web := create(f.ProjectID, "Web", map[string]any{"repoUrl": "https://github.com/x/web.git"})
	lookalike := create(f.ProjectID, "other", map[string]any{"repoUrl": "https://github.com/x/o.git"})
	gone := create(f.ProjectID, "gone", map[string]any{"repoUrl": "https://github.com/x/g.git"})
	// Written before references were bound (no targets): they go by the slug,
	// so a rename leaves them behind.
	unbound := func(id, key, value string) {
		t.Helper()
		enc, err := hs.box.Encrypt(value)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := hs.st.UpsertEnvVar(ctx, id, key, enc); err != nil {
			t.Fatal(err)
		}
	}
	unbound(api, "DATABASE_URL", "${{db.DATABASE_URL}}")
	unbound(web, "H", "host=${{ db.PGHOST }} port=${{db.PGPORT}}")
	// Bound: it follows the rename and needs no hand.
	setVar(lookalike, "BOUND", "${{db.PGHOST}}")
	setVar(lookalike, "A", "${{dbx.X}} ${{shared.db}} db.PGHOST ${{db}}")
	setVar(gone, "B", "${{db.PGHOST}}")
	if err := hs.st.SoftDeleteService(ctx, gone); err != nil {
		t.Fatal(err)
	}
	// Another project of the same owner with its own "db" reference.
	rec := hs.do("POST", "/projects", tok, map[string]any{"name": "p2"})
	expectStatus(t, rec, 200)
	p2 := decode[map[string]any](t, rec)["id"].(string)
	elsewhere := create(p2, "api", map[string]any{"repoUrl": "https://github.com/x/api.git"})
	setVar(elsewhere, "X", "${{db.PGHOST}}")

	rename := func(id, name string) []any {
		t.Helper()
		rec := hs.do("PATCH", "/services/"+id, tok, map[string]any{"name": name})
		expectStatus(t, rec, 200)
		got := decode[map[string]any](t, rec)
		refs, ok := got["referencedBy"].([]any)
		if !ok || got["id"] != id {
			t.Fatalf("answer %v", got)
		}
		return refs
	}
	if got := rename(db, "Main DB"); len(got) != 2 || got[0] != "api" || got[1] != "Web" {
		t.Fatalf("referencedBy %v", got)
	}
	// The slug stays main-db: nothing to update.
	if got := rename(db, "main db"); len(got) != 0 {
		t.Fatalf("cosmetic rename referencedBy %v", got)
	}
	// Nobody references "api".
	if got := rename(api, "backend"); len(got) != 0 {
		t.Fatalf("referencedBy %v", got)
	}
}

// RC-STAFF-1: a value that does not decrypt is skipped with one WARN per
// service (service id and key, never the value). RC-SEC-1: past the scan
// cap (rows or bytes) referencedBy is omitted, and the UI falls back to its
// generic text.
func TestRenameReferencedByUndecryptableAndCap(t *testing.T) {
	var buf bytes.Buffer
	hs := newHarnessWith(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&buf, nil)) })
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	create := func(name string, body map[string]any) string {
		t.Helper()
		body["projectId"], body["name"] = f.ProjectID, name
		rec := hs.do("POST", "/services", tok, body)
		expectStatus(t, rec, 200)
		return decode[map[string]any](t, rec)["id"].(string)
	}
	db := create("db", map[string]any{"database": "postgres"})
	api := create("api", map[string]any{"repoUrl": "https://github.com/x/api.git"})
	bad := create("bad", map[string]any{"repoUrl": "https://github.com/x/bad.git"})
	enc, err := hs.box.Encrypt("${{db.DATABASE_URL}}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hs.st.UpsertEnvVar(ctx, api, "U", enc); err != nil { // from before references were bound
		t.Fatal(err)
	}
	for _, k := range []string{"BROKEN_A", "BROKEN_B"} {
		if _, err := hs.st.UpsertEnvVar(ctx, bad, k, "enc:v1:not-a-ciphertext-value"); err != nil {
			t.Fatal(err)
		}
	}
	rename := func(name string) map[string]any {
		t.Helper()
		rec := hs.do("PATCH", "/services/"+db, tok, map[string]any{"name": name})
		expectStatus(t, rec, 200)
		return decode[map[string]any](t, rec)
	}
	got := rename("main")
	if r, ok := got["referencedBy"].([]any); !ok || len(r) != 1 || r[0] != "api" {
		t.Fatalf("referencedBy %v", got["referencedBy"])
	}
	logs := buf.String()
	if n := strings.Count(logs, "skipped for referencedBy"); n != 1 || !strings.Contains(logs, "serviceId="+bad) ||
		!strings.Contains(logs, "key=BROKEN_A") || strings.Contains(logs, "not-a-ciphertext") {
		t.Fatalf("want one WARN naming the service and key, never the value:\n%s", logs)
	}

	for _, c := range []struct {
		name        string
		rows, bytes int
	}{{"rows", 1, 1 << 20}, {"bytes", 1000, 10}} {
		t.Run(c.name, func(t *testing.T) {
			defer func(r, b int) { referenceScanMaxRows, referenceScanMaxBytes = r, b }(referenceScanMaxRows, referenceScanMaxBytes)
			referenceScanMaxRows, referenceScanMaxBytes = c.rows, c.bytes
			got := rename("db-" + c.name)
			if _, ok := got["referencedBy"]; ok {
				t.Fatalf("referencedBy past the cap: %v", got["referencedBy"])
			}
		})
	}
}
