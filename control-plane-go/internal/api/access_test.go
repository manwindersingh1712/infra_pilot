package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/logs"
	"infrapilot/internal/store"
)

// guestOf makes a guest of the world with grants {column: {target: role}}.
func (h *roleHarness) guestOf(w *roleWorld, grants ...[3]string) (id, tok string) {
	h.t.Helper()
	id, tok = h.newUser()
	h.member(w.ws, id, store.RoleGuest)
	for _, g := range grants {
		if _, err := pool.Exec(context.Background(), `INSERT INTO "AccessGrant" ("id","workspaceId","userId","`+g[0]+`","role") VALUES ($1,$2,$3,$4,$5)`,
			id+g[1], w.ws, id, g[1], g[2]); err != nil {
			h.t.Fatal(err)
		}
	}
	return id, tok
}

// setVar stores a variable of a service as its owner wrote it.
func (h *roleHarness) setVar(service, key, value string) {
	h.t.Helper()
	enc, err := h.box.Encrypt(value)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.st.UpsertEnvVar(context.Background(), service, key, enc); err != nil {
		h.t.Fatal(err)
	}
}

// hiddenWorld is a world whose other services have names and ids to look for.
func hiddenWorld(t *testing.T, h *roleHarness) (w *roleWorld, hidden []string) {
	t.Helper()
	w = h.world()
	if _, err := h.st.RenameService(context.Background(), w.db, "topsecretdb"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RenameService(context.Background(), w.app2, "hiddenapp"); err != nil {
		t.Fatal(err)
	}
	h.setVar(w.app, "DB", "${{topsecretdb.REDIS_URL}}")
	h.setVar(w.app, "S", "${{shared.SHARED}}")
	h.setVar(w.app2, "APPURL", "http://${{app.INFRAPILOT_PRIVATE_DOMAIN}}")
	return w, []string{"topsecretdb", "hiddenapp", w.db, w.app2, w.legacy, w.conn, "SHARED"}
}

func noneOf(t *testing.T, what, body string, hidden []string) {
	t.Helper()
	for _, h := range hidden {
		if strings.Contains(body, h) {
			t.Errorf("%s names %q: %s", what, h, body)
		}
	}
}

// Nothing a person of one service reads names what is around it.
func TestHiddenSiblingsDoNotLeak(t *testing.T) {
	h := newRoleHarness(t)
	w, hidden := hiddenWorld(t, h)
	dep2, err := h.st.CreateDeployment(context.Background(), w.app2, "main")
	if err != nil {
		t.Fatal(err)
	}
	hidden = append(hidden, dep2.ID)
	if err := h.st.AddDeploymentWarning(context.Background(), w.dep, "Variable DB: the value of topsecretdb.X holds another reference, which was used as written. References are resolved one level only."); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"viewer", "member"} {
		_, tok := h.guestOf(w, [3]string{"serviceId", w.app, role})
		for _, url := range []string{"/projects", "/projects/" + w.project, "/projects/" + w.project + "/canvas", "/projects/" + w.project + "/references",
			"/services", "/services?projectId=" + w.project, "/services/" + w.app, "/services/" + w.app + "/env", "/deployments", "/deployments/" + w.dep,
			"/deployments?serviceId=" + w.app, "/deployments?serviceId=" + w.app2, "/workspaces"} {
			rec := h.send("GET", url, tok, nil)
			if rec.Code != 200 {
				t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
			}
			noneOf(t, role+" "+url, strings.ReplaceAll(rec.Body.String(), "SHARED_", ""), hidden)
		}
		canvas := decode[struct{ Services, Connections []map[string]any }](t, h.send("GET", "/projects/"+w.project+"/canvas", tok, nil))
		if len(canvas.Services) != 1 || len(canvas.Connections) != 0 {
			t.Errorf("canvas %+v", canvas)
		}
		p := decode[map[string]any](t, h.send("GET", "/projects/"+w.project, tok, nil))
		if keys := slices.Sorted(maps.Keys(p)); !slices.Equal(keys, []string{"id", "name", "role", "workspaceId"}) || p["role"] != "guest" {
			t.Errorf("project %v", p)
		}
		if svc := decode[map[string]any](t, h.send("GET", "/services/"+w.app, tok, nil)); svc["role"] != role {
			t.Errorf("service role %v", svc["role"])
		}
	}
	// A viewer of the project sees all of it, and the service's own people read
	// the value they may reveal.
	viewer := h.send("GET", "/services/"+w.app+"/env", w.tok[store.RoleViewer], nil).Body.String()
	_, tok := h.guestOf(w, [3]string{"serviceId", w.app, "member"})
	revealed := h.send("GET", "/services/"+w.app+"/env?reveal=true&keys=DB", tok, nil).Body.String()
	for _, b := range []string{viewer, revealed} {
		if !strings.Contains(b, "${{topsecretdb.REDIS_URL}}") {
			t.Errorf("own variable is missing: %s", b)
		}
	}
	noneOf(t, "another key", revealed, []string{"shared.SHARED"})
	// Only the project changes the address, so neither answer tells of a
	// hidden service. Another spelling of the name is the member's.
	for _, name := range []string{"renamed", "hiddenapp"} {
		if rec := h.send("PATCH", "/services/"+w.app, tok, obj{"name": name}); rec.Code != 403 || rec.Body.String() != `{"error":"role_forbidden","field":"name"}`+"\n" {
			t.Errorf("rename to %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	rec := h.send("PATCH", "/services/"+w.app, tok, obj{"name": "App"})
	if rec.Code != 200 {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	noneOf(t, "the rename", rec.Body.String(), hidden)
	if got := decode[map[string]any](t, rec); fmt.Sprint(got["referencedBy"]) != "[]" || got["role"] != "member" {
		t.Errorf("rename answer %v", got)
	}
}

// A grant on a deployment shows its state, its logs, and its service's name.
func TestDeploymentGrantShowsTheDeployment(t *testing.T) {
	h := newRoleHarness(t)
	w, hidden := hiddenWorld(t, h)
	ctx := context.Background()
	if err := h.st.MarkBuilt(ctx, w.dep, "img", "dockerfile", json.RawMessage(`{"builder":"dockerfile","providers":["go"],"effective":{"settings":{"startCommand":"run-me"}}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "hostPort" = 20001, "containerId" = 'cafe', "volumePath" = 'vol' WHERE "id" = $1`, w.dep); err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddDeploymentWarning(ctx, w.dep, "Superseded by a newer push (abcdef1)."); err != nil {
		t.Fatal(err)
	}
	_, tok := h.guestOf(w, [3]string{"deploymentId", w.dep, "viewer"})
	hidden = append(hidden, "abcdef1", "run-me", "20001", "cafe", `"vol"`, "github.com", "acme")
	for _, url := range []string{"/deployments", "/deployments/" + w.dep, "/projects", "/services", "/projects/" + w.project + "/canvas", "/projects/" + w.project + "/references"} {
		rec := h.send("GET", url, tok, nil)
		if rec.Code != 200 {
			t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
		}
		noneOf(t, url, rec.Body.String(), hidden)
	}
	d := decode[map[string]any](t, h.send("GET", "/deployments/"+w.dep, tok, nil))
	if d["id"] != w.dep || d["role"] != "viewer" || fmt.Sprint(d["buildInfo"]) != "map[builder:dockerfile providers:[go]]" {
		t.Errorf("deployment %v", d)
	}
	if svc, _ := d["service"].(map[string]any); len(svc) != 5 || svc["id"] != w.app || svc["name"] != "app" || svc["slug"] != "app" || svc["serviceType"] != "app" || svc["projectId"] != w.project {
		t.Errorf("its service %v", d["service"])
	}
	if rec := h.send("POST", "/logs/deployments/"+w.dep+"/stream-ticket", tok, nil); rec.Code != 200 {
		t.Errorf("ticket: %d %s", rec.Code, rec.Body)
	}
	if fmt.Sprint(d["warnings"]) != "[Superseded by a newer push.]" {
		t.Errorf("warnings %v", d["warnings"])
	}
	// The service's own viewer sees the rest.
	_, tok = h.guestOf(w, [3]string{"serviceId", w.app, "viewer"})
	if b := h.send("GET", "/deployments/"+w.dep, tok, nil).Body.String(); !strings.Contains(b, "run-me") || !strings.Contains(b, "(abcdef1)") || !strings.Contains(b, "20001") {
		t.Errorf("as a viewer of the service: %s", b)
	}
}

// Every reference a member of one service may not write.
func TestReferenceRule(t *testing.T) {
	h := newRoleHarness(t)
	w, _ := hiddenWorld(t, h)
	member := [3]string{"serviceId", w.app, "member"}
	_, tok := h.guestOf(w, member)
	_, withDB := h.guestOf(w, member, [3]string{"serviceId", w.db, "member"})
	_, seesDB := h.guestOf(w, member, [3]string{"serviceId", w.db, "viewer"})
	_, seesProject := h.guestOf(w, member, [3]string{"projectId", w.project, "viewer"})
	_, ofProject := h.guestOf(w, [3]string{"projectId", w.project, "member"})
	set := func(tok, key, value, refused string) {
		t.Helper()
		before := h.snapshot()
		rec := h.send("POST", "/services/"+w.app+"/env", tok, obj{"key": key, "value": value})
		if refused == "" {
			if rec.Code != 200 {
				t.Errorf("%s=%s: %d %s", key, value, rec.Code, rec.Body)
			}
			return
		}
		if want := `{"error":"reference_forbidden","reference":"` + refused + `"}` + "\n"; rec.Code != 403 || rec.Body.String() != want {
			t.Errorf("%s=%s: %d %s, want %s", key, value, rec.Code, rec.Body, want)
		}
		if h.snapshot() != before {
			t.Errorf("%s=%s was stored", key, value)
		}
	}
	for _, tok := range []string{tok, seesDB, seesProject, w.tok[store.RoleViewer]} {
		if tok == w.tok[store.RoleViewer] { // a viewer of the workspace with a grant on the service
			if _, err := pool.Exec(context.Background(), `INSERT INTO "AccessGrant" ("id","workspaceId","userId","serviceId","role") VALUES ('v',$1,$2,$3,'member')`, w.ws, w.id[store.RoleViewer], w.app); err != nil {
				t.Fatal(err)
			}
		}
		set(tok, "X", "${{topsecretdb.REDIS_URL}}", "topsecretdb.REDIS_URL")
		set(tok, "X", "${{ nothing.THERE }}", "nothing.THERE") // like a hidden one
		set(tok, "X", "${{TOPSECRETDB.REDIS_URL}}", "TOPSECRETDB.REDIS_URL")
		set(tok, "X", "a ${{shared.SHARED}} b", "shared.SHARED")
		set(tok, "X", "${{app.TOKEN}}${{topsecretdb.REDIS_URL}}", "topsecretdb.REDIS_URL")
		set(tok, "DB", "${{topsecretdb.REDISPASSWORD}}", "topsecretdb.REDISPASSWORD") // another key of it
		set(tok, "S", "${{topsecretdb.REDIS_URL}}", "topsecretdb.REDIS_URL")          // held by another variable
		set(tok, "X", "${{app.TOKEN}} ${{x}}", "")
		set(tok, "DB", "redis ${{topsecretdb.REDIS_URL}}", "") // it was there
		set(tok, "S", "x${{shared.SHARED}}", "")
	}
	set(withDB, "X", "${{topsecretdb.REDIS_URL}}", "")
	set(withDB, "X", "${{shared.SHARED}}", "shared.SHARED")
	set(ofProject, "X", "${{topsecretdb.REDIS_URL}} ${{shared.SHARED}}", "")

	// Dropped once, it cannot be written again.
	if rec := h.send("DELETE", "/services/"+w.app+"/env/DB", tok, nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	set(tok, "DB", "${{topsecretdb.REDIS_URL}}", "topsecretdb.REDIS_URL")

	set(tok, "ME", "${{app.TOKEN}}", "")
	if rec := h.send("PATCH", "/services/"+w.app, tok, obj{"name": "moved"}); rec.Code != 403 {
		t.Errorf("rename: %d %s", rec.Code, rec.Body)
	}
	if rec := h.send("PATCH", "/services/"+w.app, ofProject, obj{"name": "moved"}); rec.Code != 200 {
		t.Errorf("rename by the project: %d %s", rec.Code, rec.Body)
	}
}

// A connection suggests a secret only to who can reveal it.
func TestSuggestionNeedsBothEnds(t *testing.T) {
	h := newRoleHarness(t)
	w := h.world()
	_, tok := h.guestOf(w, [3]string{"serviceId", w.app2, "member"}, [3]string{"serviceId", w.db, "viewer"})
	if rec := h.send("POST", "/services/connections", tok, obj{"sourceId": w.app2, "targetId": w.db}); rec.Code != 403 || strings.Contains(rec.Body.String(), "REDIS_URL") {
		t.Errorf("viewer of the database: %d %s", rec.Code, rec.Body)
	}
	_, tok = h.guestOf(w, [3]string{"serviceId", w.app2, "member"}, [3]string{"serviceId", w.db, "member"})
	if rec := h.send("POST", "/services/connections", tok, obj{"sourceId": w.app2, "targetId": w.db}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "REDIS_URL") {
		t.Errorf("member of both: %d %s", rec.Code, rec.Body)
	}
}

// The source of a service stays what it is for its own members; a form that
// sends it back unchanged is saved.
func TestSourceNeedsTheProject(t *testing.T) {
	h := newRoleHarness(t)
	w := h.world()
	ctx := context.Background()
	image := "nginx:1"
	img, err := h.st.CreateService(ctx, store.NewService{ProjectID: w.project, Name: "img", ServiceType: store.TypeImage, Image: &image, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "repoUrl" = 'https://user:pw@github.com/acme/thing' WHERE "id" = $1`, w.app); err != nil { // gitleaks:allow
		t.Fatal(err)
	}
	_, tok := h.guestOf(w, [3]string{"serviceId", w.app, "member"}, [3]string{"serviceId", img.ID, "member"})
	shown, _ := decode[map[string]any](t, h.send("GET", "/services/"+w.app, tok, nil))["repoUrl"].(string)
	link := obj{"installationId": w.n, "repoId": w.n}
	for _, c := range []struct {
		id    string
		body  obj
		field string
	}{
		{w.app, obj{"repoUrl": "https://github.com/acme/other"}, "repoUrl"},
		{w.app, obj{"repoUrl": nil}, "repoUrl"},
		{w.app, obj{"github": link}, "github"},
		{w.app, obj{"github": nil}, "github"},
		{img.ID, obj{"image": "nginx:2"}, "image"},
		{w.app, obj{"repoUrl": shown, "branch": "dev", "targetPort": 3000}, ""},
		{img.ID, obj{"image": "nginx:1", "targetPort": 80}, ""},
	} {
		rec := h.send("PATCH", "/services/"+c.id+"/settings", tok, c.body)
		if c.field == "" && rec.Code != 200 || c.field != "" && (rec.Code != 403 || rec.Body.String() != `{"error":"role_forbidden","field":"`+c.field+`"}`+"\n") {
			t.Errorf("%v: %d %s", c.body, rec.Code, rec.Body)
		}
	}
	svc, err := h.st.GetService(ctx, w.app)
	if err != nil || *svc.RepoURL != "https://user:pw@github.com/acme/thing" || svc.Branch != "dev" { // gitleaks:allow
		t.Errorf("the source changed: %v %v", svc, err)
	}
	// A project's member who is a guest of the workspace may not use its GitHub.
	_, tok = h.guestOf(w, [3]string{"projectId", w.project, "member"})
	for method, req := range map[string]struct {
		url  string
		body obj
	}{
		"POST":  {"/services", obj{"projectId": w.project, "github": obj{"installationId": w.n, "repoId": w.n, "branch": "main"}}},
		"PATCH": {"/services/" + w.app + "/settings", obj{"repoUrl": fmt.Sprintf("https://github.com/acme/r%d", w.n), "github": link}},
	} {
		if rec := h.send(method, req.url, tok, req.body); rec.Code != 403 {
			t.Errorf("%s with the workspace's GitHub: %d %s", method, rec.Code, rec.Body)
		}
	}
	if rec := h.send("PATCH", "/services/"+w.app+"/settings", tok, obj{"repoUrl": "https://github.com/acme/other"}); rec.Code != 200 {
		t.Errorf("a public repository: %d %s", rec.Code, rec.Body)
	}
}

// From an invite to one service to the end of it, through the API.
func TestGuestStory(t *testing.T) {
	var logged strings.Builder
	h := newRoleHarness(t)
	h.srv.Log = slog.New(slog.NewTextHandler(&logged, nil))
	w := h.world()
	owner, admin := w.tok[store.RoleOwner], w.tok[store.RoleAdmin]
	_, gina := h.registered("gina@x.co")
	target := func(typ, id string) obj { return obj{"type": typ, "id": id} }
	invites, here := "/workspaces/"+w.ws+"/invites", obj{"target": target("service", w.app), "role": "member"}
	expect := func(rec *httptest.ResponseRecorder, code int, body string) {
		t.Helper()
		if rec.Code != code || body != "" && rec.Body.String() != body+"\n" {
			t.Fatalf("%d %s, want %d %s", rec.Code, rec.Body, code, body)
		}
	}
	many := make([]obj, store.MaxInviteGrants+1)
	for i := range many {
		many[i] = obj{"target": target("service", fmt.Sprint("s", i)), "role": "viewer"}
	}
	for _, c := range []struct {
		role   string
		grants any
		code   int
		body   string
	}{
		{"guest", nil, 400, `{"error":"invalid_request","field":"grants"}`},
		{"guest", many, 400, `{"error":"invalid_request","field":"grants"}`},
		{"guest", []obj{here, here}, 400, `{"error":"invalid_request","field":"grants"}`},
		{"guest", []obj{{"target": target("workspace", w.ws), "role": "viewer"}}, 400, `{"error":"invalid_request","field":"grants"}`},
		{"guest", []obj{{"target": target("deployment", w.dep), "role": "member"}}, 400, `{"error":"invalid_role"}`},
		{"guest", []obj{{"target": target("service", w.app), "role": "admin"}}, 400, `{"error":"invalid_role"}`},
		{"guest", []obj{{"target": target("service", "nope"), "role": "viewer"}}, 404, `{"error":"target_not_found"}`},
		{"guest", []obj{{"target": target("service", "\x00"), "role": "viewer"}}, 404, `{"error":"target_not_found"}`},
		{"owner", []obj{here}, 400, `{"error":"invalid_role"}`},
	} {
		expect(h.send("POST", invites, admin, obj{"email": "gina@x.co", "role": c.role, "grants": c.grants}), c.code, c.body)
	}
	type grant struct {
		ID, Role string
		Target   struct{ Type, ID, Name, ProjectID, ProjectName, ServiceID, ServiceName string }
	}
	rec := h.send("POST", invites, admin, obj{"email": "gina@x.co", "role": "guest", "grants": []obj{here}})
	expect(rec, 200, "")
	inv := decode[struct {
		Token  string
		Grants []grant
	}](t, rec)
	if len(inv.Grants) != 1 || inv.Grants[0].Target.Name != "app" || inv.Grants[0].Target.ProjectName != "secret-project" {
		t.Fatalf("invite %+v", inv)
	}
	rec = h.send("POST", "/invites/preview", gina, obj{"token": inv.Token})
	expect(rec, 200, "")
	if p := decode[struct {
		Role   string
		Grants []grant
	}](t, rec); p.Role != "guest" || len(p.Grants) != 1 || p.Grants[0].Target.ServiceName != "app" {
		t.Fatalf("preview %+v", p)
	}
	expect(h.send("POST", "/invites/accept", gina, obj{"token": inv.Token}), 200, "")
	expect(h.send("POST", "/services/"+w.app+"/deploy", gina, nil), 200, "")
	expect(h.send("GET", "/workspaces/"+w.ws+"/members", gina, nil), 403, `{"error":"role_forbidden"}`)
	expect(h.send("GET", "/github/status?workspaceId="+w.ws, gina, nil), 403, `{"error":"role_forbidden"}`)
	expect(h.send("GET", "/services/"+w.app2, gina, nil), 404, `{"error":"service_not_found"}`)
	if ws := h.send("GET", "/workspaces", gina, nil).Body.String(); !strings.Contains(ws, `"role":"guest"`) {
		t.Errorf("workspaces %s", ws)
	}

	// The admin sees who reaches what, and why.
	type access struct {
		UserID, Email, Role string
		Grants              []grant
		Via                 []struct{ From, Role, GrantID string }
	}
	find := func(url string) (out access) {
		t.Helper()
		for _, a := range decode[[]access](t, h.send("GET", url, admin, nil)) {
			if a.Email == "gina@x.co" {
				out = a
			}
		}
		return out
	}
	g := find("/workspaces/" + w.ws + "/access")
	if g.Role != "guest" || len(g.Grants) != 1 || g.Grants[0].Role != "member" {
		t.Fatalf("workspace access %+v", g)
	}
	if a := find("/services/" + w.app + "/access"); a.Role != "member" || len(a.Via) != 1 || a.Via[0].From != "service" || a.Via[0].GrantID != g.Grants[0].ID {
		t.Errorf("service access %+v", a)
	}
	if a := find("/projects/" + w.project + "/access"); a.UserID != "" {
		t.Errorf("project access %+v", a)
	}
	if a := find("/deployments/" + w.dep + "/access"); a.Role != "member" {
		t.Errorf("deployment access %+v", a)
	}

	// Changed, then removed: both count at once.
	grants := "/workspaces/" + w.ws + "/members/" + g.UserID + "/grants"
	expect(h.send("PUT", grants, admin, obj{"role": "viewer"}), 400, `{"error":"invalid_request","field":"target"}`)
	expect(h.send("PUT", grants, admin, obj{"target": target("service", w.app), "role": "owner"}), 400, `{"error":"invalid_role"}`)
	expect(h.send("PUT", grants, admin, obj{"target": target("service", "nope"), "role": "viewer"}), 404, `{"error":"target_not_found"}`)
	expect(h.send("PUT", "/workspaces/"+w.ws+"/members/nobody/grants", admin, here), 404, `{"error":"member_not_found"}`)
	expect(h.send("PUT", "/workspaces/"+w.ws+"/members/"+w.id[store.RoleOwner]+"/grants", admin, here), 403, `{"error":"role_forbidden"}`)
	expect(h.send("PUT", grants, admin, obj{"target": target("service", w.app), "role": "viewer"}), 200, "")
	expect(h.send("POST", "/services/"+w.app+"/deploy", gina, nil), 403, `{"error":"role_forbidden"}`)
	expect(h.send("DELETE", grants+"/nope", owner, nil), 404, `{"error":"grant_not_found"}`)
	expect(h.send("DELETE", grants+"/"+g.Grants[0].ID, owner, nil), 204, "")
	expect(h.send("GET", "/services/"+w.app, gina, nil), 404, `{"error":"service_not_found"}`)
	expect(h.send("GET", "/projects?workspaceId="+w.ws, gina, nil), 200, `[]`)
	expect(h.send("DELETE", "/workspaces/"+w.ws+"/members/"+g.UserID, gina, nil), 204, "") // a guest can leave
	expect(h.send("GET", "/projects?workspaceId="+w.ws, gina, nil), 404, `{"error":"workspace_not_found"}`)

	audit := logged.String()
	for _, line := range []string{"access given", "access removed", "service:" + w.app + ":member", "from=member to=viewer", "grantId=" + g.Grants[0].ID} {
		if !strings.Contains(audit, line) {
			t.Errorf("no %q in the audit lines:\n%s", line, audit)
		}
	}
	for _, private := range []string{"gina@x.co", inv.Token, "secret-project"} {
		if strings.Contains(audit, private) {
			t.Errorf("the audit lines hold %q", private)
		}
	}
}

// A guest's workspace does not say how many people it has, or since when.
func TestWorkspaceOfAGuest(t *testing.T) {
	h := newRoleHarness(t)
	w := h.world()
	_, guest := h.guestOf(w)
	for who, c := range map[string]struct {
		tok  string
		want bool
	}{"guest": {guest, false}, "viewer": {w.tok[store.RoleViewer], true}} {
		for _, ws := range decode[[]map[string]any](t, h.send("GET", "/workspaces", c.tok, nil)) {
			if ws["id"] != w.ws {
				continue
			}
			_, count := ws["memberCount"]
			_, created := ws["createdAt"]
			if count != c.want || created != c.want || ws["name"] == nil {
				t.Errorf("%s: %v", who, ws)
			}
		}
	}
}

// The log of a deployment names other services only to who may see the project:
// in the history, in the stream's history and live.
func TestLogsHideOtherServices(t *testing.T) {
	sf := newStreamFixture(t, func(d *Deps) { d.Stream.Recheck = 20 * time.Millisecond })
	ctx := context.Background()
	ws, owner := store.PersonalWorkspaceID(sf.user), sf.hs.token(sf.user)
	line := logs.Entry{DeploymentID: sf.dep.ID, Source: "system", Timestamp: logs.FormatTime(time.Now()),
		Message: "[error] Variable A references secretdb.X, but the service secretdb has no variable X. It publishes HIDDEN_URL. Fix the reference in Variables. [unknown_reference]"}
	sf.hs.hot.entries[sf.dep.ID] = []logs.Entry{line}
	u, err := sf.hs.st.CreateUser(ctx, "guest@x.co", "h", nil)
	if err != nil {
		t.Fatal(err)
	}
	tok := sf.hs.token(u.ID)
	if _, err := pool.Exec(ctx, `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,'guest')`, ws, u.ID); err != nil {
		t.Fatal(err)
	}
	grants := "/workspaces/" + ws + "/members/" + u.ID + "/grants"
	give := func(level, id string) string {
		rec := sf.hs.do("PUT", grants, owner, obj{"target": obj{"type": level, "id": id}, "role": "viewer"})
		expectStatus(t, rec, 200)
		out, _ := decode[map[string]any](t, rec)["id"].(string)
		return out
	}
	shows := func(what, body string, named bool) {
		t.Helper()
		if strings.Contains(body, "secretdb") != named || strings.Contains(body, "HIDDEN_URL") != named || strings.Contains(body, "[reference_error]") == named {
			t.Errorf("%s: %s", what, body)
		}
	}
	url := "/logs/deployments/" + sf.dep.ID
	history := func(what, tok string, named bool) {
		t.Helper()
		for _, q := range []string{"", "?search=secretdb", "?sources=system"} {
			rec := sf.hs.do("GET", url+q, tok, nil)
			expectStatus(t, rec, 200)
			shows(what+q, rec.Body.String(), named)
		}
	}
	history("owner", owner, true)
	give("deployment", sf.dep.ID)
	history("deployment", tok, false)
	give("service", sf.dep.ServiceID)
	history("service", tok, false)
	svc, err := sf.hs.st.GetService(ctx, sf.dep.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	onProject := give("project", svc.ProjectID)
	history("project", tok, true)

	ticket := decode[map[string]string](t, sf.hs.do("POST", url+"/stream-ticket", tok, nil))["ticket"]
	resp, _ := sf.open(t, ticket)
	rd := &sseReader{t: t, rd: bufio.NewReader(resp.Body)}
	shows("stream history", rd.next().data, true)
	sf.hs.live.ch <- line
	shows("live", rd.next().data, true)
	// The stream goes on with the grant on the service, and hides them from now on.
	expectStatus(t, sf.hs.do("DELETE", grants+"/"+onProject, owner, nil), 204)
	time.Sleep(300 * time.Millisecond)
	sf.hs.live.ch <- line
	shows("live, without the project", rd.next().data, false)

	ticket = decode[map[string]string](t, sf.hs.do("POST", url+"/stream-ticket", tok, nil))["ticket"]
	resp, _ = sf.open(t, ticket)
	rd = &sseReader{t: t, rd: bufio.NewReader(resp.Body)}
	shows("a new stream", rd.next().data, false)
}
