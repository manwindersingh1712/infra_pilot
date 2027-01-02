package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lucsky/cuid"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
)

// A private route without an entry in routeRoles, or an entry without a route,
// fails here. What each entry says is checked by TestEveryRouteAsEveryRole.
func TestEveryPrivateRouteHasARole(t *testing.T) {
	hs := newHarness(t)
	rr := &recordingRouter{mux: http.NewServeMux()}
	hs.srv.routes(rr)
	for _, p := range rr.patterns {
		_, known := routeRoles[p]
		if public := slices.Contains(publicRoutes, p); known == public {
			t.Errorf("%q: in routeRoles %v, public %v", p, known, public)
		}
	}
	for p, rr2 := range routeRoles {
		if !slices.Contains(rr.patterns, p) {
			t.Errorf("routeRoles has %q, which is no route", p)
		}
		for _, r := range []store.Role{rr2.role, rr2.reveal, rr2.self} {
			if r != "" && !r.Valid() {
				t.Errorf("%q: unknown role %q", p, r)
			}
		}
	}
}

// A route that is missing in the table is closed, also to a valid token.
func TestPrivateRouteWithoutARoleIsClosed(t *testing.T) {
	hs := newHarness(t)
	mux := http.NewServeMux()
	mux.Handle("GET /new", hs.srv.private(func(http.ResponseWriter, *http.Request) { t.Error("the handler ran") }))
	req := httptest.NewRequest("GET", "/new", nil)
	req.Header.Set("Authorization", "Bearer "+hs.token("u1"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	expectStatus(t, rec, 500)
}

// roleWorld is one shared workspace with something behind every route, and a
// user of each role. Installation n holds repository n; connectable is an
// organisation's installation that nobody linked.
type roleWorld struct {
	ws, project, app, app2, db, legacy, dep, conn string
	detect, legacyDetect, invite, target          string
	n, connectable                                int64
	tok, id                                       map[store.Role]string
}

const stranger store.Role = "stranger"

var worldRoles = []store.Role{stranger, store.RoleViewer, store.RoleMember, store.RoleAdmin, store.RoleOwner}

type roleHarness struct {
	*repoHarness
	oauth  *fakeGitHub
	worlds int64
}

// newRoleHarness answers both the repository calls and the connect flow.
func newRoleHarness(t *testing.T) *roleHarness {
	t.Helper()
	h := &roleHarness{oauth: &fakeGitHub{orgRole: map[string]string{}, suspend: map[int64]bool{}, account: map[int64]string{}, fail: map[string]func(http.ResponseWriter){}}}
	h.repoHarness = newRepoHarness(t, func(d *Deps) {
		mux := http.NewServeMux()
		mux.Handle("/user", h.oauth)
		mux.Handle("/user/", h.oauth)
		mux.Handle("/login/", h.oauth)
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { h.gh.ServeHTTP(w, r) })
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		d.GitHub.App = &github.App{ID: ghAppID, Key: ghKey(), BaseURL: srv.URL, OAuthURL: srv.URL + "/login/oauth/access_token", HTTP: srv.Client()}
		d.GitHub.ClientID, d.GitHub.ClientSecret = "Iv1.fake", ghSecret
	})
	return h
}

func (h *roleHarness) newUser() (id, tok string) {
	h.t.Helper()
	u, err := h.st.CreateUser(context.Background(), cuid.New()+"@test.local", "h", nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return u.ID, h.token(u.ID)
}

func (h *roleHarness) member(workspaceID, userID string, role store.Role) {
	h.t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,$3)
		ON CONFLICT ("workspaceId","userId") DO UPDATE SET "role" = EXCLUDED."role"`, workspaceID, userID, role); err != nil {
		h.t.Fatal(err)
	}
}

func (h *roleHarness) world() *roleWorld {
	t, ctx := h.t, context.Background()
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h.worlds++
	w := &roleWorld{n: 1001 + 2*h.worlds, connectable: 900000 + 2*h.worlds, tok: map[store.Role]string{}, id: map[store.Role]string{}}
	for _, r := range worldRoles {
		w.id[r], w.tok[r] = h.newUser()
	}
	ws, err := h.st.CreateWorkspace(ctx, w.id[store.RoleOwner], "Team")
	must(err)
	w.ws = ws.ID
	for _, r := range []store.Role{store.RoleViewer, store.RoleMember, store.RoleAdmin} {
		h.member(w.ws, w.id[r], r)
	}
	w.target, _ = h.newUser()
	h.member(w.ws, w.target, store.RoleMember)
	inv, err := h.st.CreateInvite(ctx, w.ws, w.id[store.RoleOwner], "guest@x.co", store.RoleViewer, cuid.New(), store.RoleAdmin)
	must(err)
	w.invite = inv.ID
	p, err := h.st.CreateProject(ctx, "secret-project", w.id[store.RoleOwner], w.ws, store.RoleOwner)
	must(err)
	w.project = p.ID
	repo := "https://github.com/acme/thing"
	service := func(name, typ string) string {
		n := store.NewService{ProjectID: w.project, Name: name, ServiceType: typ, Branch: "main"}
		if typ == store.TypeApp || typ == store.TypeNodejs {
			n.RepoURL = &repo
		}
		svc, err := h.st.CreateService(ctx, n)
		must(err)
		return svc.ID
	}
	w.app, w.app2, w.db, w.legacy = service("app", store.TypeApp), service("app2", store.TypeApp), service("db", "redis"), service("old", store.TypeNodejs)
	d, err := h.st.CreateDeployment(ctx, w.app, "main")
	must(err)
	w.dep = d.ID
	c, err := h.st.CreateConnection(ctx, w.app, w.db, nil)
	must(err)
	w.conn = c.ID
	for id, run := range map[string]*string{w.app: &w.detect, w.legacy: &w.legacyDetect} {
		var err error
		*run, _, err = h.st.CreateDetectRun(ctx, id)
		must(err)
	}
	enc, err := h.box.Encrypt("hunter2-secret")
	must(err)
	_, err = h.st.UpsertEnvVar(ctx, w.app, "TOKEN", enc)
	must(err)
	_, err = h.st.SetProjectVar(ctx, w.project, "SHARED", enc)
	must(err)
	must(h.st.LinkInstallation(ctx, w.id[store.RoleOwner], w.ws, store.GithubInstallation{InstallationID: w.n, AccountLogin: "acme", AccountType: "Organization"}))
	h.gh.mu.Lock()
	h.gh.repos = append(h.gh.repos, fakeRepo{id: w.n, name: fmt.Sprintf("acme/r%d", w.n), defaultBranch: "main", private: true, branches: []string{"main"}, installation: w.n})
	h.gh.mu.Unlock()
	h.oauth.mu.Lock()
	h.oauth.visible = []int64{w.connectable}
	h.oauth.mu.Unlock()
	return w
}

// snapshot is the content of every table a route can change.
func (h *roleHarness) snapshot() string {
	h.t.Helper()
	var parts []string
	for _, tbl := range []string{"User", "Workspace", "WorkspaceMember", "WorkspaceInvite", "Project", "ProjectVariable", "Service", "ServiceConnection", "EnvVar", "Deployment", "DetectRun", "OutboxEvent", "GithubInstallation"} {
		var sum string
		if err := pool.QueryRow(context.Background(), `SELECT md5(COALESCE(string_agg(t::text, '|' ORDER BY t::text), '')) FROM "`+tbl+`" t`).Scan(&sum); err != nil {
			h.t.Fatal(err)
		}
		parts = append(parts, sum)
	}
	return strings.Join(parts, " ")
}

// roleCase is one request and who may make it. It is written out on purpose,
// not read from routeRoles: a change of either must be made twice.
type roleCase struct {
	pattern string
	query   string
	body    func(w *roleWorld) any
	path    func(w *roleWorld) string // the pattern's wildcards, by default from paths
	min     store.Role                // "" is open to every signed-in user
	ok      int
}

func body(v any) func(*roleWorld) any { return func(*roleWorld) any { return v } }

type obj = map[string]any

var roleCases = []roleCase{
	{pattern: "GET /workspaces", ok: 200},
	{pattern: "POST /workspaces", body: body(obj{"name": "Mine"}), ok: 200},
	{pattern: "PATCH /workspaces/{id}", body: body(obj{"name": "Renamed"}), min: store.RoleAdmin, ok: 200},
	{pattern: "DELETE /workspaces/{id}", min: store.RoleOwner, ok: 409}, // it has a project
	{pattern: "GET /workspaces/{id}/members", min: store.RoleViewer, ok: 200},
	{pattern: "PATCH /workspaces/{id}/members/{userId}", body: body(obj{"role": "viewer"}), min: store.RoleAdmin, ok: 200},
	{pattern: "PATCH /workspaces/{id}/members/{userId}", body: body(obj{"role": "owner"}), min: store.RoleOwner, ok: 200},
	{pattern: "DELETE /workspaces/{id}/members/{userId}", min: store.RoleAdmin, ok: 204},
	{pattern: "GET /workspaces/{id}/invites", min: store.RoleAdmin, ok: 200},
	{pattern: "POST /workspaces/{id}/invites", body: body(obj{"email": "new@x.co", "role": "member"}), min: store.RoleAdmin, ok: 200},
	{pattern: "DELETE /workspaces/{id}/invites/{inviteId}", min: store.RoleAdmin, ok: 204},
	{pattern: "POST /invites/preview", body: body(obj{"token": strings.Repeat("a", 43)}), ok: 404},
	{pattern: "POST /invites/accept", body: body(obj{"token": strings.Repeat("a", 43)}), ok: 404},

	{pattern: "POST /projects", body: func(w *roleWorld) any { return obj{"name": "New", "workspaceId": w.ws} }, min: store.RoleMember, ok: 200},
	{pattern: "GET /projects", query: "workspaceId={ws}", min: store.RoleViewer, ok: 200},
	{pattern: "GET /projects/{id}", min: store.RoleViewer, ok: 200},
	{pattern: "GET /projects/{id}/variables", min: store.RoleViewer, ok: 200},
	{pattern: "GET /projects/{id}/variables", query: "reveal=true", min: store.RoleMember, ok: 200},
	{pattern: "POST /projects/{id}/variables", body: body(obj{"key": "A", "value": "b"}), min: store.RoleMember, ok: 200},
	{pattern: "DELETE /projects/{id}/variables/{key}", min: store.RoleMember, ok: 200},
	{pattern: "GET /projects/{id}/references", min: store.RoleViewer, ok: 200},
	{pattern: "GET /projects/{id}/canvas", min: store.RoleViewer, ok: 200},
	{pattern: "PUT /projects/{id}/canvas", body: func(w *roleWorld) any {
		return obj{"services": []obj{{"id": w.app, "positionX": 5, "positionY": 6}}}
	}, min: store.RoleMember, ok: 200},
	{pattern: "POST /projects/{id}/canvas/auto-layout", min: store.RoleMember, ok: 200},

	{pattern: "POST /services", body: func(w *roleWorld) any { return obj{"projectId": w.project, "name": "fresh"} }, min: store.RoleMember, ok: 200},
	{pattern: "POST /services", body: func(w *roleWorld) any {
		return obj{"projectId": w.project, "github": obj{"installationId": w.n, "repoId": w.n, "branch": "main"}}
	}, min: store.RoleMember, ok: 200},
	{pattern: "GET /services/{id}", min: store.RoleViewer, ok: 200},
	{pattern: "PATCH /services/{id}", body: body(obj{"name": "other"}), min: store.RoleMember, ok: 200},
	{pattern: "DELETE /services/{id}", min: store.RoleMember, ok: 202},
	{pattern: "POST /services/{id}/deploy", min: store.RoleMember, ok: 200},
	{pattern: "GET /services/{id}/env", min: store.RoleViewer, ok: 200},
	{pattern: "GET /services/{id}/env", query: "reveal=true", min: store.RoleMember, ok: 200},
	{pattern: "GET /services/{id}/env", query: "keys=TOKEN&reveal=true", min: store.RoleMember, ok: 200},
	{pattern: "POST /services/{id}/env", body: body(obj{"key": "A", "value": "b"}), min: store.RoleMember, ok: 200},
	{pattern: "DELETE /services/{id}/env/{key}", min: store.RoleMember, ok: 200},
	{pattern: "GET /services/{id}/connect", path: dbPath, min: store.RoleViewer, ok: 200},
	{pattern: "GET /services/{id}/connect", path: dbPath, query: "reveal=true", min: store.RoleMember, ok: 200},
	{pattern: "PATCH /services/{id}/settings", body: body(obj{"targetPort": 3000}), min: store.RoleMember, ok: 200},
	{pattern: "POST /services/{id}/detect", min: store.RoleMember, ok: 202},
	{pattern: "GET /services/{id}/detect/{runId}", min: store.RoleViewer, ok: 200},
	{pattern: "POST /services/{id}/convert", path: func(w *roleWorld) string { return w.legacy }, // its run is not done
		body: func(w *roleWorld) any { return obj{"detectRunId": w.legacyDetect} }, min: store.RoleMember, ok: 409},
	{pattern: "POST /services/{id}/position", body: body(obj{"positionX": 9, "positionY": 9}), min: store.RoleMember, ok: 200},
	{pattern: "POST /services/connections", body: func(w *roleWorld) any { return obj{"sourceId": w.app2, "targetId": w.db} }, min: store.RoleMember, ok: 200},
	{pattern: "POST /services/connections", body: func(w *roleWorld) any { return obj{"sourceId": w.app, "targetId": w.app} }, min: store.RoleMember, ok: 400},
	{pattern: "DELETE /services/connections/{id}", path: func(w *roleWorld) string { return w.conn }, min: store.RoleMember, ok: 200},

	{pattern: "GET /github/status", query: "workspaceId={ws}", min: store.RoleViewer, ok: 200},
	{pattern: "POST /github/installations", min: store.RoleAdmin, ok: 200}, // the state is made in the test
	{pattern: "DELETE /github/installations/{installationId}", min: store.RoleAdmin, ok: 204},
	{pattern: "GET /github/repos", query: "installationId={n}", min: store.RoleMember, ok: 200},
	{pattern: "GET /github/repos/{repoId}/branches", query: "installationId={n}", min: store.RoleMember, ok: 200},
	{pattern: "POST /github/signin/start", ok: 200},
	{pattern: "POST /github/signin", body: body(obj{"code": "x", "state": "y", "verifier": "z"}), ok: 400},
	{pattern: "DELETE /github/signin", body: body(obj{}), ok: 204},

	{pattern: "GET /logs/deployments/{id}", path: depPath, min: store.RoleViewer, ok: 200},
	{pattern: "POST /logs/deployments/{id}/stream-ticket", path: depPath, min: store.RoleViewer, ok: 200},
	{pattern: "GET /logs/health", ok: 200},

	// Without a filter these list what the caller can see: TestListsAreFiltered.
	{pattern: "GET /services", ok: 200},
	{pattern: "GET /deployments", ok: 200},
}

func dbPath(w *roleWorld) string  { return w.db }
func depPath(w *roleWorld) string { return w.dep }

func (c roleCase) url(w *roleWorld) (method, url string) {
	method, p, _ := strings.Cut(c.pattern, " ")
	id := w.app
	switch {
	case c.path != nil:
		id = c.path(w)
	case strings.HasPrefix(p, "/projects/"):
		id = w.project
	case strings.HasPrefix(p, "/workspaces/"):
		id = w.ws
	}
	n := fmt.Sprint(w.n)
	r := strings.NewReplacer("{id}", id, "{userId}", w.target, "{inviteId}", w.invite, "{key}", "TOKEN", "{runId}", w.detect,
		"{installationId}", n, "{repoId}", n, "{n}", n, "{ws}", w.ws)
	if c.query != "" {
		p += "?" + c.query
	}
	return method, r.Replace(p)
}

// send makes the request from an address of its own, past the per-address
// limits.
func (h *roleHarness) send(method, url, tok string, v any) *httptest.ResponseRecorder {
	h.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		h.t.Fatal(err)
	}
	if v == nil {
		b = nil
	}
	addrCount++
	return h.doFrom(fmt.Sprintf("10.%d.%d.%d:1", addrCount>>16&255, addrCount>>8&255, addrCount&255), method, url, tok, bytes.NewReader(b), nil)
}

var addrCount int

// connectState is a state of the user's for the workspace, as it would be
// after their role changed.
func (h *roleHarness) connectState(userID, workspaceID string) string {
	h.t.Helper()
	subject := connectSubject(userID, workspaceID)
	nonce, err := h.srv.GitHub.States.Issue(context.Background(), subject)
	if err != nil {
		h.t.Fatal(err)
	}
	return github.NewState(ghStateKey, subject, nonce, time.Now())
}

// Every route as a stranger, a viewer, a member, an admin and an owner: who
// may not is told 404 or 403 and changes nothing.
func TestEveryRouteAsEveryRole(t *testing.T) {
	h := newRoleHarness(t)
	for p := range routeRoles {
		if !slices.ContainsFunc(roleCases, func(c roleCase) bool { return c.pattern == p }) {
			t.Errorf("%q has no case", p)
		}
	}
	for _, c := range roleCases {
		t.Run(strings.ReplaceAll(c.pattern+" "+c.query, "/", "_"), func(t *testing.T) {
			h.t = t
			for _, role := range worldRoles {
				w := h.world()
				method, url := c.url(w)
				var v any
				if c.body != nil {
					v = c.body(w)
				}
				if c.pattern == "POST /github/installations" {
					v = obj{"code": ghCode, "state": h.connectState(w.id[role], w.ws), "installationId": w.connectable}
				}
				before := h.snapshot()
				rec := h.send(method, url, w.tok[role], v)
				switch {
				case c.min == "" || role != stranger && role.AtLeast(c.min):
					if rec.Code != c.ok {
						t.Errorf("%s: %d %s, want %d", role, rec.Code, rec.Body, c.ok)
					}
					continue
				case role == stranger:
					if rec.Code != 404 || strings.Contains(rec.Body.String(), "secret") {
						t.Errorf("stranger: %d %s", rec.Code, rec.Body)
					}
				default:
					if rec.Code != 403 || rec.Body.String() != `{"error":"role_forbidden"}`+"\n" {
						t.Errorf("%s: %d %s, want 403 role_forbidden", role, rec.Code, rec.Body)
					}
				}
				if h.snapshot() != before {
					t.Errorf("%s: a refused request changed the database", role)
				}
			}
		})
	}
}
