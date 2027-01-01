package api

import (
	"context"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// Plan 4 P2-7 (STAFF-2 / PROD-1 lifted): {projectId, image, name?} creates
// an image service; the image is checked (shape and registry host, SEC-5)
// without DNS; the name defaults to the image's last path component.
func TestCreateImageService(t *testing.T) {
	hs := newHarnessWith(t, func(d *Deps) { d.RegistryHost = "registry.internal.example:5000" })
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	for image, name := range map[string]string{
		"nginx:alpine":                    "nginx",
		"traefik/whoami":                  "whoami",
		"ghcr.io/owner/my_app:1.2":        "my-app",
		"docker.io/library/redis@" + dgst: "redis",
	} {
		rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "image": image})
		expectStatus(t, rec, 200)
		got := decode[map[string]any](t, rec)
		settings := got["settings"].(map[string]any)
		if got["serviceType"] != "image" || got["name"] != name || settings["image"] != image || got["repoUrl"] != nil {
			t.Fatalf("%s: %v", image, got)
		}
	}
	rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "image": "nginx:1.27", "name": "Edge", "serviceType": "image"})
	expectStatus(t, rec, 200)
	if got := decode[map[string]any](t, rec); got["name"] != "Edge" {
		t.Fatalf("typed name %v", got)
	}
	for image, code := range map[string]string{
		"Nginx": "invalid_image", "-v": "invalid_image", "": "invalid_image", "nginx latest": "invalid_image",
		"localhost:5001/other": "image_host_forbidden", "127.0.0.1:5001/x": "image_host_forbidden",
		"169.254.169.254/x": "image_host_forbidden", "registry:5000/x": "image_host_forbidden",
		"registry.internal.example/x": "image_host_forbidden",
		// SEC-5 (P2-7 fix round): a Docker Hub name with a port.
		"docker.io:5000/x": "invalid_image", "index.docker.io:8443/library/nginx": "invalid_image",
		"registry-1.docker.io:443/library/nginx": "invalid_image",
	} {
		rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "image": image})
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"`+code+`"}`)
	}
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "image": 5})
	expectStatus(t, rec, 400)
}

const dgst = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" // gitleaks:allow

// An image service deploys without a build: deploy.requested, ref "latest".
func TestDeployImageService(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeImage)
	resp := decode[map[string]string](t, hs.do("POST", "/services/"+f.ServiceID+"/deploy", hs.token(f.UserID), nil))
	dep, err := hs.st.GetDeployment(context.Background(), resp["deploymentId"])
	if err != nil {
		t.Fatal(err)
	}
	ev := outboxEvents(t)
	if dep.CommitSha != "latest" || ev[len(ev)-1][0] != store.EventDeployRequested {
		t.Fatalf("image deploy: sha=%s outbox=%v", dep.CommitSha, ev)
	}
}

// Empty service (P2-7 carry-forward): {projectId, name?} is an app without
// a repo. It cannot deploy (409 repo_url_required, nothing written) or
// preview until Settings gives it a repo; then it can.
func TestEmptyService(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID})
	expectStatus(t, rec, 200)
	svc := decode[map[string]any](t, rec)
	if svc["serviceType"] != "app" || svc["repoUrl"] != nil || svc["name"] != "app" || svc["branch"] != "main" {
		t.Fatalf("empty service %v", svc)
	}
	id := svc["id"].(string)
	rec = hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "name": "worker", "serviceType": "app"})
	expectStatus(t, rec, 200)

	before := len(outboxEvents(t))
	rec = hs.do("POST", "/services/"+id+"/deploy", tok, nil)
	expectStatus(t, rec, 409)
	expectBody(t, rec, `{"error":"repo_url_required"}`)
	if len(outboxEvents(t)) != before {
		t.Fatal("a refused deploy wrote an event")
	}
	expectStatus(t, hs.do("POST", "/services/"+id+"/detect", tok, nil), 400)

	patchSettings(hs, tok, id, map[string]any{"repoUrl": "https://github.com/x/y"})
	rec = hs.do("POST", "/services/"+id+"/deploy", tok, nil)
	expectStatus(t, rec, 200)
}

// GET /services/{id} (P2-7 carry-forward): the owner's service, credentials
// masked; another user's, a deleted and a malformed id answer 404.
func TestGetService(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	ctx := context.Background()
	if err := hs.st.UpdateServiceSource(ctx, f.ServiceID, ptrTo("https://user:tok-secret@github.com/x/y"), "main"); err != nil {
		t.Fatal(err)
	}
	rec := hs.do("GET", "/services/"+f.ServiceID, tok, nil)
	expectStatus(t, rec, 200)
	got := decode[map[string]any](t, rec)
	if got["id"] != f.ServiceID || got["repoUrl"] == "https://user:tok-secret@github.com/x/y" || got["settings"] == nil || got["slug"] == nil {
		t.Fatalf("service %v", got)
	}
	for _, id := range []string{other.ServiceID, "nope", "a%00b"} {
		rec := hs.do("GET", "/services/"+id, tok, nil)
		expectStatus(t, rec, 404)
		expectBody(t, rec, `{"error":"service_not_found"}`)
	}
	if err := hs.st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, hs.do("GET", "/services/"+f.ServiceID, tok, nil), 404)
	expectStatus(t, hs.do("GET", "/services/"+f.ServiceID, "", nil), 401)
}

// PATCH settings {image}: image services only; validated like create; null
// refused (an image service always has an image).
func TestSettingsImage(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeImage)
	app := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	if s := patchSettings(hs, tok, f.ServiceID, map[string]any{"image": "ghcr.io/o/a:2", "targetPort": 80}); s["image"] != "ghcr.io/o/a:2" || s["targetPort"] != 80.0 {
		t.Fatalf("settings %v", s)
	}
	for _, v := range []any{nil, "", "Nginx", "localhost:5001/x", 7} {
		rec := hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"image": v})
		expectStatus(t, rec, 400)
		if b := decode[map[string]any](t, rec); b["error"] != "invalid_settings" || b["field"] != "image" {
			t.Fatalf("%v: %v", v, b)
		}
	}
	rec := hs.do("PATCH", "/services/"+app.ServiceID+"/settings", hs.token(app.UserID), map[string]any{"image": "nginx"})
	expectStatus(t, rec, 400)
	if b := decode[map[string]any](t, rec); b["field"] != "image" {
		t.Fatalf("app: %v", b)
	}
}

// STAFF-3 (P2-7 fix round): a branch does not apply to a database or an
// image body (400 invalid_request); an app body without a repo still
// answers repo_url_required.
func TestCreateBranchOnlyWithARepo(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	for _, body := range []map[string]any{
		{"projectId": f.ProjectID, "database": "redis", "branch": "main"},
		{"projectId": f.ProjectID, "image": "nginx:alpine", "branch": "main"},
		{"projectId": f.ProjectID, "serviceType": "postgres", "branch": "main"},
	} {
		rec := hs.do("POST", "/services", tok, body)
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"invalid_request"}`)
	}
	rec := hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "branch": "main"})
	expectStatus(t, rec, 400)
	expectBody(t, rec, `{"error":"repo_url_required"}`)
}

// CTO ruling 4 (P2-7 fix round): the build-only settings are refused on an
// image service (the worker would ignore them); null and "" still clear a
// stored value; other services keep them.
func TestSettingsImageRefusesBuildOnlyKeys(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeImage)
	tok := hs.token(f.UserID)
	for key, words := range map[string]string{
		"startCommand": "start command", "rootDirectory": "root directory", "builder": "builder",
		"dockerfilePath": "Dockerfile path", "buildCommand": "build command",
	} {
		value := any("node server.js")
		switch key {
		case "builder":
			value = "dockerfile"
		case "rootDirectory":
			value = "apps/api"
		case "dockerfilePath":
			value = "Dockerfile"
		}
		rec := hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{key: value})
		expectStatus(t, rec, 400)
		b := decode[map[string]any](t, rec)
		if b["error"] != "invalid_settings" || b["field"] != key || b["message"] != words+" applies only to services built from a repository" {
			t.Fatalf("%s: %v", key, b)
		}
		for _, clear := range []any{nil, ""} {
			expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{key: clear}), 200)
		}
	}
	// A stored value (written before the rule) can be cleared.
	ctx := context.Background()
	if err := hs.st.UpdateServiceSettings(ctx, f.ServiceID, store.ServiceSettings{Image: ptrTo("nginx:alpine"), StartCommand: ptrTo("old")}); err != nil {
		t.Fatal(err)
	}
	if s := patchSettings(hs, tok, f.ServiceID, map[string]any{"startCommand": nil}); s["startCommand"] != nil {
		t.Fatalf("not cleared: %v", s)
	}
	// Deploy settings stay allowed on image services; apps keep the build keys.
	patchSettings(hs, tok, f.ServiceID, map[string]any{"preDeployCommand": "true", "healthcheckPath": "/", "targetPort": 80})
	app := testutil.Seed(t, hs.st, store.TypeApp)
	patchSettings(hs, hs.token(app.UserID), app.ServiceID, map[string]any{"startCommand": "node server.js", "builder": "dockerfile"})
}
