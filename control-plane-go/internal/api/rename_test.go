package api

import (
	"context"
	"encoding/json"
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
