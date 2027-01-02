package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

type fakeRepo struct {
	id                    int64
	name, defaultBranch   string
	private               bool
	archived, disabled    bool
	empty                 bool
	pushed                string // RFC 3339, "" for null
	branches              []string
	installation, perPage int64 // perPage of the branch list, 0 is 100
}

// fakeRepoAPI is GitHub's repository API: installation tokens that can be
// narrowed to one repository and refused, repo and branch lists with Link
// headers. fail answers a path before anything else.
type fakeRepoAPI struct {
	mu      sync.Mutex
	repos   []fakeRepo
	perPage int // of the repo list
	refuse  func(tokenNo int) bool
	fail    map[string]func(http.ResponseWriter)
	minted  int
	revoked int
	calls   []string
}

func (f *fakeRepoAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	f.calls = append(f.calls, r.Method+" "+p)
	w.Header().Set("Content-Type", "application/json")
	if fn := f.fail[p]; fn != nil {
		fn(w)
		return
	}
	if rest, ok := strings.CutPrefix(p, "/app/installations/"); ok {
		inst, _ := strconv.ParseInt(strings.TrimSuffix(rest, "/access_tokens"), 10, 64)
		var body struct {
			RepositoryIDs []int64 `json:"repository_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, id := range body.RepositoryIDs {
			if !slices.ContainsFunc(f.repos, func(x fakeRepo) bool { return x.id == id && x.installation == inst }) {
				w.WriteHeader(422)
				return
			}
		}
		f.minted++
		w.WriteHeader(201)
		_, _ = fmt.Fprintf(w, `{"token":"ghs_fake%dx%d","expires_at":%q}`, f.minted, inst, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)) // gitleaks:allow
		return
	}
	var tokenNo int
	var inst int64
	if n, _ := fmt.Sscanf(r.Header.Get("Authorization"), "Bearer ghs_fake%dx%d", &tokenNo, &inst); n != 2 || f.refuse != nil && f.refuse(tokenNo) {
		w.WriteHeader(401)
		return
	}
	if p == "/installation/token" {
		f.revoked++
		w.WriteHeader(204)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	// cut is the page's half-open range; it sets the Link header.
	cut := func(total, per int) (int, int) {
		if per == 0 {
			per = 100
		}
		if page*per < total {
			w.Header().Set("Link", `<https://api.github.com/x>; rel="next"`)
		}
		return min((page-1)*per, total), min(page*per, total)
	}
	if p == "/installation/repositories" {
		var list []string
		for _, x := range f.repos {
			if x.installation == inst {
				list = append(list, x.json())
			}
		}
		a, b := cut(len(list), f.perPage)
		_, _ = fmt.Fprintf(w, `{"total_count":%d,"repositories":[%s]}`, len(list), strings.Join(list[a:b], ","))
		return
	}
	for _, x := range f.repos {
		// Any installation token reads a public repository.
		if x.private && x.installation != inst {
			continue
		}
		switch p {
		case fmt.Sprintf("/repositories/%d", x.id):
			_, _ = io.WriteString(w, x.json())
			return
		case "/repos/" + x.name + "/branches":
			a, b := cut(len(x.branches), int(x.perPage))
			list := []string{}
			for _, n := range x.branches[a:b] {
				list = append(list, fmt.Sprintf(`{"name":%q}`, n))
			}
			_, _ = fmt.Fprintf(w, `[%s]`, strings.Join(list, ","))
			return
		}
		if b, ok := strings.CutPrefix(p, "/repos/"+x.name+"/branches/"); ok && slices.Contains(x.branches, b) {
			_, _ = fmt.Fprintf(w, `{"name":%q,"protected":false}`, b)
			return
		}
	}
	w.WriteHeader(404)
}

func (x fakeRepo) json() string {
	pushed := "null"
	if x.pushed != "" {
		pushed = strconv.Quote(x.pushed)
	}
	size := 12
	if x.empty {
		size = 0
	}
	return fmt.Sprintf(`{"size":%d,"archived":%t,"disabled":%t,"id":%d,"full_name":%q,"html_url":"https://github.com/%s","clone_url":"https://github.com/%s.git","default_branch":%q,"private":%t,"pushed_at":%s}`,
		size, x.archived, x.disabled, x.id, x.name, x.name, x.name, x.defaultBranch, x.private, pushed)
}

type repoHarness struct {
	*harness
	gh   *fakeRepoAPI
	logs *bytes.Buffer
}

// newRepoHarness: installation 77 holds acme/web (1) and acme/api (2).
func newRepoHarness(t *testing.T, opts ...func(*Deps)) *repoHarness {
	t.Helper()
	g := &repoHarness{logs: &bytes.Buffer{}, gh: &fakeRepoAPI{fail: map[string]func(http.ResponseWriter){}, repos: []fakeRepo{
		{id: 1, name: "acme/web", defaultBranch: "main", private: true, pushed: "2026-12-01T00:00:00Z", branches: []string{"dev", "main"}, installation: 77},
		{id: 2, name: "acme/api", defaultBranch: "trunk", pushed: "2026-12-30T00:00:00Z", branches: []string{"trunk"}, installation: 77},
		{id: 9, name: "other/public", defaultBranch: "main", branches: []string{"main"}, installation: 99},
	}}}
	srv := httptest.NewServer(g.gh)
	t.Cleanup(srv.Close)
	g.harness = newHarnessWith(t, append([]func(*Deps){func(d *Deps) {
		d.Log = slog.New(slog.NewTextHandler(g.logs, nil))
		d.GitHub = &GitHub{App: &github.App{ID: ghAppID, Key: ghKey(), BaseURL: srv.URL, HTTP: srv.Client()}, Slug: "x",
			StateKey: ghStateKey, States: &fakeTickets{m: map[string]string{}}}
	}}, opts...)...)
	return g
}

func (g *repoHarness) link(userID string, installationID int64) {
	g.t.Helper()
	if err := g.st.LinkInstallation(context.Background(), userID, store.PersonalWorkspaceID(userID), store.GithubInstallation{InstallationID: installationID,
		AccountLogin: "acme", AccountType: "Organization", LinkedByGithubUserID: 1, LinkedByLogin: "octo"}); err != nil {
		g.t.Fatal(err)
	}
}

// seed is a user with a service of the type and installation 77 linked.
func (g *repoHarness) seed(serviceType string) (testutil.Fixture, string) {
	g.t.Helper()
	f := testutil.Seed(g.t, g.st, serviceType)
	g.link(f.UserID, 77)
	return f, g.token(f.UserID)
}

// empty adds an app without a repo.
func (g *repoHarness) empty(tok, projectID string) string {
	g.t.Helper()
	rec := g.do("POST", "/services", tok, map[string]any{"projectId": projectID})
	expectStatus(g.t, rec, 200)
	return decode[ghService](g.t, rec).ID
}

func (g *repoHarness) patch(tok, id string, body any) *httptest.ResponseRecorder {
	g.t.Helper()
	return g.do("PATCH", "/services/"+id+"/settings", tok, body)
}

// refetch makes the next list read GitHub again.
func (g *repoHarness) refetch() { g.srv.githubTokens.dropLists(77) }

// through puts fn in front of the fake GitHub.
func (g *repoHarness) through(fn func(*http.Request)) {
	g.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fn(r)
		g.gh.ServeHTTP(w, r)
	}))
	g.t.Cleanup(srv.Close)
	g.srv.GitHub.App.BaseURL = srv.URL
}

func (g *repoHarness) callCount() int {
	g.gh.mu.Lock()
	defer g.gh.mu.Unlock()
	return len(g.gh.calls)
}

func (g *repoHarness) failWith(path string, status int, hdr map[string]string) {
	g.gh.mu.Lock()
	defer g.gh.mu.Unlock()
	g.gh.fail[path] = func(w http.ResponseWriter) {
		for k, v := range hdr {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
	}
}

type ghService struct {
	ID, Name, ServiceType, Branch string
	RepoURL                       *string
	AutoDeploy                    bool
	Github                        *struct {
		InstallationID *int64
		RepoID         int64
		FullName       string
		AccountLogin   *string
		Connected      bool
	}
}

func (s ghService) linked(repoID, installationID int64) bool {
	return s.Github != nil && s.Github.RepoID == repoID && s.Github.InstallationID != nil &&
		*s.Github.InstallationID == installationID && s.Github.Connected
}

func (g *repoHarness) get(tok, id string) ghService {
	g.t.Helper()
	rec := g.do("GET", "/services/"+id, tok, nil)
	expectStatus(g.t, rec, 200)
	return decode[ghService](g.t, rec)
}

type repoList struct {
	Repos []struct {
		ID                      int64
		FullName, DefaultBranch string
		Private                 bool
		Archived, Empty         bool
		PushedAt                *string
	}
	HasNext, Truncated bool
}

func (l repoList) ids() []int64 {
	out := []int64{}
	for _, r := range l.Repos {
		out = append(out, r.ID)
	}
	return out
}

func expectField(t *testing.T, rec *httptest.ResponseRecorder, field, message string) {
	t.Helper()
	expectStatus(t, rec, 400)
	m := decode[map[string]string](t, rec)
	if m["error"] != "invalid_settings" || m["field"] != field || message != "" && m["message"] != message {
		t.Fatalf("got %v, want field %q message %q", m, field, message)
	}
}

func TestListReposForeignInstallation(t *testing.T) {
	g := newRepoHarness(t)
	_, _ = g.seed(store.TypeApp)
	b := testutil.Seed(t, g.st, store.TypeApp)
	tok := g.token(b.UserID)
	for _, q := range []string{"installationId=77", "installationId=12345", "installationId=0", "installationId=-77", "installationId=x", "installationId=077", ""} {
		expectError(t, g.do("GET", "/github/repos?"+q, tok, nil), 404, "github_installation_not_found")
		expectError(t, g.do("GET", "/github/repos/1/branches?"+q, tok, nil), 404, "github_installation_not_found")
	}
	if g.callCount() != 0 {
		t.Errorf("GitHub was called: %v", g.gh.calls)
	}
}

func TestGithubReposOff(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	link := map[string]any{"installationId": 77, "repoId": 1}
	expectError(t, hs.do("GET", "/github/repos?installationId=77", tok, nil), 404, "github_not_configured")
	expectError(t, hs.do("GET", "/github/repos/1/branches?installationId=77", tok, nil), 404, "github_not_configured")
	expectError(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"github": link}), 404, "github_not_configured")
	link["branch"] = "main"
	expectError(t, hs.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "github": link}), 404, "github_not_configured")
	// Unlinking works without the integration.
	expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"github": nil}), 200)
}

func TestListReposFilterSortPaging(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	g.gh.repos = append(g.gh.repos,
		fakeRepo{id: 3, name: "acme/Website", defaultBranch: "main", pushed: "2026-12-31T00:00:00Z", installation: 77},
		fakeRepo{id: 4, name: "acme/new", defaultBranch: "main", installation: 77})
	g.gh.perPage = 2 // the newest repo is on GitHub's second page
	list := func(q string) repoList {
		t.Helper()
		rec := g.do("GET", "/github/repos?installationId=77"+q, tok, nil)
		expectStatus(t, rec, 200)
		return decode[repoList](t, rec)
	}
	l := list("")
	if !slices.Equal(l.ids(), []int64{3, 2, 1, 4}) || l.HasNext {
		t.Fatalf("repos %+v", l)
	}
	if r := l.Repos[2]; r.FullName != "acme/web" || !r.Private || r.DefaultBranch != "main" || r.PushedAt == nil || *r.PushedAt != "2026-12-01T00:00:00.000Z" || l.Repos[3].PushedAt != nil {
		t.Errorf("repo %+v", r)
	}
	if l := list("&q=%20WEB%20"); !slices.Equal(l.ids(), []int64{3, 1}) {
		t.Errorf("filtered %v", l.ids())
	}
	rec := g.do("GET", "/github/repos?installationId=77&q=nothing", tok, nil)
	expectBody(t, rec, `{"repos":[],"hasNext":false,"truncated":false}`)
	for _, q := range []string{"&page=0", "&page=-1", "&page=x", "&page=11", "&q=" + strings.Repeat("a", 201)} {
		expectError(t, g.do("GET", "/github/repos?installationId=77"+q, tok, nil), 400, "invalid_request")
	}

	// Our own pages hold 100.
	g.refetch()
	g.gh.perPage = 100
	for i := range int64(120) {
		g.gh.repos = append(g.gh.repos, fakeRepo{id: 1000 + i, name: fmt.Sprintf("acme/many-%d", i), installation: 77})
	}
	if l := list("&page=1"); len(l.Repos) != 100 || !l.HasNext || l.Repos[0].ID != 3 {
		t.Errorf("page 1: %d repos, next %t", len(l.Repos), l.HasNext)
	}
	if l := list("&page=2"); len(l.Repos) != 24 || l.HasNext {
		t.Errorf("page 2: %d repos, next %t", len(l.Repos), l.HasNext)
	}
	if l := list("&page=3"); len(l.Repos) != 0 || l.HasNext {
		t.Errorf("page 3: %d repos, next %t", len(l.Repos), l.HasNext)
	}
	if g.gh.minted != 1 {
		t.Errorf("%d tokens minted, want the cached one", g.gh.minted)
	}
}

func TestListReposRevoked(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	g.failWith("/app/installations/77/access_tokens", 404, nil)
	expectError(t, g.do("GET", "/github/repos?installationId=77", tok, nil), 409, "github_access_revoked")
}

func TestListReposUnavailable(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	g.failWith("/installation/repositories", 503, map[string]string{"Retry-After": "7"})
	rec := g.do("GET", "/github/repos?installationId=77", tok, nil)
	expectError(t, rec, 503, "github_unavailable")
	if rec.Header().Get("Retry-After") != "7" {
		t.Errorf("Retry-After %q", rec.Header().Get("Retry-After"))
	}
	// A wrong App key is this server's fault (T2-2).
	g.failWith("/app/installations/77/access_tokens", 401, nil)
	g.srv.githubTokens.Invalidate(77)
	expectError(t, g.do("GET", "/github/repos?installationId=77", tok, nil), 503, "github_unavailable")
	if !strings.Contains(g.logs.String(), "level=ERROR") || strings.Contains(g.logs.String(), "ghs_") {
		t.Errorf("logs: %s", g.logs)
	}
}

func TestListReposRetriesAfterInvalidToken(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	for _, path := range []string{"/github/repos?installationId=77", "/github/repos/1/branches?installationId=77"} {
		g.refetch()
		expectStatus(t, g.do("GET", path, tok, nil), 200) // the token is cached
		g.refetch()
		last := g.gh.minted
		g.gh.refuse = func(n int) bool { return n <= last }
		expectStatus(t, g.do("GET", path, tok, nil), 200)
		if g.gh.minted != last+1 {
			t.Errorf("%s: %d mints, want 1", path, g.gh.minted-last)
		}
		// A second 401 is an outage, after one more mint.
		g.refetch()
		last = g.gh.minted
		g.gh.refuse = func(int) bool { return true }
		expectError(t, g.do("GET", path, tok, nil), 503, "github_unavailable")
		if g.gh.minted != last+1 {
			t.Errorf("%s: %d mints, want 1", path, g.gh.minted-last)
		}
		g.gh.refuse = nil
	}
	// Refused between two pages: the list starts over, without duplicates.
	g.gh.perPage = 1
	g.refetch()
	asked := 0
	g.gh.refuse = func(int) bool { asked++; return asked == 2 }
	rec := g.do("GET", "/github/repos?installationId=77", tok, nil)
	expectStatus(t, rec, 200)
	if l := decode[repoList](t, rec); !slices.Equal(l.ids(), []int64{2, 1}) {
		t.Errorf("repos after a retry %v", l.ids())
	}
}

func TestBranchesHideInvalid(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	g.gh.repos[0].branches = []string{"-rf", "a..b", "feature/x", "main"}
	expectBody(t, g.do("GET", "/github/repos/1/branches?installationId=77", tok, nil),
		`{"branches":["feature/x","main"],"defaultBranch":"main","hasNext":false,"hiddenBranches":2,"empty":false,"truncated":false}`)
	g.gh.repos[0].defaultBranch, g.gh.repos[0].perPage = "a..b", 2
	g.refetch()
	expectBody(t, g.do("GET", "/github/repos/1/branches?installationId=77", tok, nil),
		`{"branches":[],"defaultBranch":null,"hasNext":true,"hiddenBranches":2,"empty":false,"truncated":false}`)
	expectBody(t, g.do("GET", "/github/repos/1/branches?installationId=77&page=2", tok, nil),
		`{"branches":["feature/x","main"],"defaultBranch":null,"hasNext":false,"hiddenBranches":0,"empty":false,"truncated":false}`)
	for _, id := range []string{"0", "x", "-1", "01"} {
		expectError(t, g.do("GET", "/github/repos/"+id+"/branches?installationId=77", tok, nil), 404, "github_repo_not_found")
	}
	expectError(t, g.do("GET", "/github/repos/1/branches?installationId=77&page=0", tok, nil), 400, "invalid_request")
	// A repository the installation cannot read.
	expectError(t, g.do("GET", "/github/repos/555/branches?installationId=77", tok, nil), 409, "github_access_revoked")
}

func TestGithubListRateLimit(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	for range githubListBurst {
		expectStatus(t, g.do("GET", "/github/repos?installationId=77", tok, nil), 200)
	}
	rec := g.do("GET", "/github/repos/1/branches?installationId=77", tok, nil)
	expectStatus(t, rec, 429)
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	other := testutil.Seed(t, g.st, store.TypeApp)
	expectStatus(t, g.do("GET", "/github/repos?installationId=77", g.token(other.UserID), nil), 404)
}

func TestCreateFromGithubSetsLinkAndAutoDeploy(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	body := map[string]any{"projectId": f.ProjectID, "github": map[string]any{"installationId": 77, "repoId": 1, "branch": "dev"}}
	rec := g.do("POST", "/services", tok, body)
	expectStatus(t, rec, 200)
	raw := decode[map[string]any](t, rec)
	if _, has := raw["githubRepoId"]; has {
		t.Error("githubRepoId is still top-level")
	}
	if _, has := raw["githubInstallationId"]; has {
		t.Error("githubInstallationId is still top-level")
	}
	svc := decode[ghService](t, rec)
	if svc.Name != "web" || svc.ServiceType != store.TypeApp || svc.Branch != "dev" || svc.RepoURL == nil ||
		*svc.RepoURL != "https://github.com/acme/web" || !svc.AutoDeploy || !svc.linked(1, 77) ||
		svc.Github.FullName != "acme/web" || svc.Github.AccountLogin == nil || *svc.Github.AccountLogin != "acme" {
		t.Fatalf("service %s", rec.Body)
	}
	if got := g.get(tok, svc.ID); !got.linked(1, 77) || !got.AutoDeploy {
		t.Errorf("read back %+v", got)
	}
	// The default name still gets a suffix, and nothing is deployed.
	rec = g.do("POST", "/services", tok, body)
	expectStatus(t, rec, 200)
	if n := decode[ghService](t, rec).Name; n != "web-2" {
		t.Errorf("second name %q", n)
	}
	if deploymentCount(t) != 0 {
		t.Error("create deployed")
	}
	// Both narrowed tokens were given back.
	if g.gh.minted != 2 || g.gh.revoked != 2 {
		t.Errorf("minted %d, revoked %d", g.gh.minted, g.gh.revoked)
	}
}

// The choice travels with the create, so no push can deploy in between.
func TestCreateFromGithubAutoDeployChoice(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	link := map[string]any{"installationId": 77, "repoId": 1, "branch": "dev"}
	for _, on := range []bool{false, true} {
		rec := g.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "github": link, "autoDeploy": on})
		expectStatus(t, rec, 200)
		svc := decode[ghService](t, rec)
		if got := g.get(tok, svc.ID); svc.AutoDeploy != on || got.AutoDeploy != on || !got.linked(1, 77) {
			t.Errorf("autoDeploy %v: answered %v, stored %+v", on, svc.AutoDeploy, got)
		}
	}
	for name, body := range map[string]map[string]any{
		"without github": {"projectId": f.ProjectID, "repoUrl": "https://github.com/acme/web", "autoDeploy": false},
		"database":       {"projectId": f.ProjectID, "database": "redis", "autoDeploy": true},
		"not a boolean":  {"projectId": f.ProjectID, "github": link, "autoDeploy": "no"},
	} {
		t.Run(name, func(t *testing.T) { expectError(t, g.do("POST", "/services", tok, body), 400, "invalid_request") })
	}
}

func TestCreateFromGithubRefused(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	other := testutil.Seed(t, g.st, store.TypeApp)
	g.link(other.UserID, 99)
	create := func(projectID string, inst, repo any) *httptest.ResponseRecorder {
		return g.do("POST", "/services", tok, map[string]any{"projectId": projectID,
			"github": map[string]any{"installationId": inst, "repoId": repo, "branch": "main"}})
	}
	expectError(t, create(f.ProjectID, 99, 9), 404, "github_installation_not_found")
	expectStatus(t, create(other.ProjectID, 77, 1), 404)
	expectError(t, create(f.ProjectID, 0, 1), 400, "invalid_request")
	expectError(t, create(f.ProjectID, 77, -1), 400, "invalid_request")
	expectError(t, create(f.ProjectID, "77", 1), 400, "invalid_request")
	if g.callCount() != 0 {
		t.Errorf("GitHub was called: %v", g.gh.calls)
	}
	// Another installation's public repository is readable with our token, but
	// it would never get a push: refused.
	expectError(t, create(f.ProjectID, 77, 9), 409, "github_access_revoked")
}

func TestCreateFromGithubUnknownBranch(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	create := func(branch any) *httptest.ResponseRecorder {
		src := map[string]any{"installationId": 77, "repoId": 1}
		if branch != nil {
			src["branch"] = branch
		}
		return g.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "github": src})
	}
	for _, b := range []any{"nope", "a..b", "", nil} {
		rec := create(b)
		expectStatus(t, rec, 400)
		expectBody(t, rec, `{"error":"invalid_request","field":"branch"}`)
	}
	// However many branches there are, one is read (T4-4).
	g.gh.repos[0].branches = append(slices.Repeat([]string{"b"}, 1200), "feature/late")
	before := g.callCount()
	expectStatus(t, create("feature/late"), 200)
	if n := g.callCount() - before; n != 4 { // mint, repository, branch, revoke
		t.Errorf("%d GitHub calls: %v", n, g.gh.calls[before:])
	}
}

func TestCreateFromGithubMixedBodies(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	for k, v := range map[string]string{"repoUrl": "https://github.com/acme/web", "image": "nginx", "database": "redis", "branch": "main", "serviceType": "image"} {
		rec := g.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, k: v,
			"github": map[string]any{"installationId": 77, "repoId": 1, "branch": "main"}})
		if rec.Code != 400 || rec.Body.String() != `{"error":"invalid_request"}`+"\n" {
			t.Errorf("%s: %d %s", k, rec.Code, rec.Body)
		}
	}
	if g.callCount() != 0 {
		t.Errorf("GitHub was called: %v", g.gh.calls)
	}
}

func TestLinkRequiresSameRepo(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp) // builds example/app
	link := map[string]any{"github": map[string]any{"installationId": 77, "repoId": 1}}
	expectField(t, g.patch(tok, f.ServiceID, link), "github", "This service builds a different repository. Change the repository URL first.")
	for _, u := range []string{"https://github.com/acme/web", "https://github.com/ACME/Web.git", "https://GitHub.com/acme/web/"} {
		if got := patchOK(g, tok, f.ServiceID, map[string]any{"repoUrl": u}); got.Github != nil && u == "https://github.com/acme/web" {
			t.Errorf("%s: linked %+v", u, got)
		}
		got := patchOK(g, tok, f.ServiceID, link)
		if !got.linked(1, 77) || got.AutoDeploy || *got.RepoURL != u || got.Branch != "main" {
			t.Errorf("%s: %+v", u, got)
		}
	}
	for _, u := range []string{"https://gitlab.com/acme/web", "https://github.com/acme/web/tree/main", "https://github.com:8443/acme/web"} {
		patchOK(g, tok, f.ServiceID, map[string]any{"repoUrl": u})
		expectField(t, g.patch(tok, f.ServiceID, link), "github", "")
	}
	// The new URL and the link can come together.
	if got := patchOK(g, tok, f.ServiceID, map[string]any{"repoUrl": "https://github.com/acme/web", "github": link["github"], "autoDeploy": true}); !got.linked(1, 77) || !got.AutoDeploy {
		t.Errorf("url and link: %+v", got)
	}
	// Linking again keeps auto-deploy; unlinking keeps the URL.
	if got := patchOK(g, tok, f.ServiceID, link); !got.AutoDeploy {
		t.Error("relinking turned auto-deploy off")
	}
	// Except when the URL now names another repository (deleted and recreated).
	old, inst := int64(42), int64(77)
	if err := g.st.SetServiceGithub(context.Background(), f.ServiceID, &old, &inst, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := patchOK(g, tok, f.ServiceID, link); got.AutoDeploy || !got.linked(1, 77) {
		t.Errorf("another repo id: %+v", got)
	}
	got := patchOK(g, tok, f.ServiceID, map[string]any{"github": nil})
	if got.Github != nil || got.AutoDeploy || *got.RepoURL != "https://github.com/acme/web" {
		t.Errorf("unlinked: %+v", got)
	}
}

func patchOK(g *repoHarness, tok, id string, body any) ghService {
	g.t.Helper()
	rec := g.patch(tok, id, body)
	expectStatus(g.t, rec, 200)
	return decode[ghService](g.t, rec)
}

func TestLinkRefusals(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	patchOK(g, tok, f.ServiceID, map[string]any{"repoUrl": "https://github.com/acme/web"})
	ok := map[string]any{"installationId": 77, "repoId": 1}
	for name, v := range map[string]any{
		"string": "x", "array": []int{1}, "no ids": map[string]any{}, "no repo": map[string]any{"installationId": 77},
		"zero": map[string]any{"installationId": 77, "repoId": 0}, "text id": map[string]any{"installationId": "77", "repoId": 1},
		"unknown key":                      map[string]any{"installationId": 77, "repoId": 1, "x": 1},
		"branch of a service that has one": map[string]any{"installationId": 77, "repoId": 1, "branch": "main"},
	} {
		if rec := g.patch(tok, f.ServiceID, map[string]any{"github": v}); rec.Code != 400 || decode[map[string]string](t, rec)["field"] != "github" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	for _, v := range []any{nil, "true", 1} {
		expectField(t, g.patch(tok, f.ServiceID, map[string]any{"autoDeploy": v}), "autoDeploy", "")
	}
	expectError(t, g.patch(tok, f.ServiceID, map[string]any{"github": map[string]any{"installationId": 99, "repoId": 9}}), 404, "github_installation_not_found")
	if g.callCount() != 0 {
		t.Errorf("GitHub was called: %v", g.gh.calls)
	}

	// Other service types.
	img := testutil.Seed(t, g.st, store.TypeImage)
	db := testutil.Seed(t, g.st, store.TypeRedis)
	for k, v := range map[string]any{"github": ok, "autoDeploy": false} {
		expectField(t, g.patch(g.token(img.UserID), img.ServiceID, map[string]any{k: v}), k, k+" applies only to services built from a repository")
		expectError(t, g.patch(g.token(db.UserID), db.ServiceID, map[string]any{k: v}), 400, "settings_not_supported")
	}
	// Another user's service.
	expectError(t, g.patch(g.token(img.UserID), f.ServiceID, map[string]any{"github": ok}), 404, "service_not_found")
	// A revoked installation links nothing.
	g.failWith("/app/installations/77/access_tokens", 403, nil)
	expectError(t, g.patch(tok, f.ServiceID, map[string]any{"github": ok, "startCommand": "x"}), 409, "github_access_revoked")
	if got := g.get(tok, f.ServiceID); got.Github != nil {
		t.Errorf("linked %+v", got)
	}
}

func TestLinkEmptyServiceSetsSource(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	src := func(repo int, branch any) map[string]any {
		m := map[string]any{"installationId": 77, "repoId": repo}
		if branch != nil {
			m["branch"] = branch
		}
		return m
	}
	// The default branch.
	id := g.empty(tok, f.ProjectID)
	if _, err := pool.Exec(context.Background(), `INSERT INTO "DetectRun" ("id", "serviceId", "status", "updatedAt") VALUES ('old', $1, 'done', now())`, id); err != nil {
		t.Fatal(err)
	}
	got := patchOK(g, tok, id, map[string]any{"github": src(2, nil)})
	if !got.linked(2, 77) || got.Branch != "trunk" || *got.RepoURL != "https://github.com/acme/api" || got.AutoDeploy {
		t.Errorf("default branch: %+v", got)
	}
	if runs, _ := detectRows(t); runs != 0 {
		t.Errorf("%d detect runs kept", runs)
	}
	// A given branch, and auto-deploy asked for.
	id = g.empty(tok, f.ProjectID)
	for _, b := range []any{"nope", "a..b", "", 1} {
		expectField(t, g.patch(tok, id, map[string]any{"github": src(1, b)}), "branch", "")
	}
	expectField(t, g.patch(tok, id, map[string]any{"github": src(1, nil), "branch": "dev"}), "branch", "")
	if got := g.get(tok, id); got.RepoURL != nil || got.Github != nil {
		t.Errorf("a refused link changed %+v", got)
	}
	got = patchOK(g, tok, id, map[string]any{"github": src(1, "dev"), "autoDeploy": true})
	if !got.linked(1, 77) || got.Branch != "dev" || !got.AutoDeploy {
		t.Errorf("given branch: %+v", got)
	}
	// A default branch Infra Pilot cannot build must be replaced by a choice.
	g.gh.repos[0].defaultBranch = "a..b"
	id = g.empty(tok, f.ProjectID)
	expectField(t, g.patch(tok, id, map[string]any{"github": src(1, nil)}), "branch", "")
	if deploymentCount(t) != 0 || len(outboxEvents(t)) != 0 {
		t.Error("linking deployed")
	}
}

func TestRepoURLChangeUnlinks(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	rec := g.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID,
		"github": map[string]any{"installationId": 77, "repoId": 1, "branch": "main"}})
	expectStatus(t, rec, 200)
	id := decode[ghService](t, rec).ID
	// Another branch, another setting, the same URL or another spelling of it
	// keep the link.
	for _, body := range []map[string]any{{"branch": "dev"}, {"startCommand": "x"},
		{"repoUrl": "https://github.com/acme/web"}, {"repoUrl": "https://github.com/acme/web"}, {"repoUrl": "https://github.com/acme/web.git"},
		{"repoUrl": "https://GitHub.com/ACME/Web//"}, {"repoUrl": "https://user:pw@github.com/acme/web.git/"}, // gitleaks:allow
		{"repoUrl": "https://github.com/acme/web"}} {
		if got := patchOK(g, tok, id, body); !got.linked(1, 77) || !got.AutoDeploy {
			t.Errorf("%v: %+v", body, got)
		}
	}
	expectField(t, g.patch(tok, id, map[string]any{"repoUrl": "https://github.com/acme/api", "autoDeploy": true}), "autoDeploy", "")
	got := patchOK(g, tok, id, map[string]any{"repoUrl": "https://github.com/acme/api"})
	if got.Github != nil || got.AutoDeploy || *got.RepoURL != "https://github.com/acme/api" {
		t.Errorf("after the URL change: %+v", got)
	}
	// Both stored ids are gone: a build clones a linked service's repository
	// by its id and would write that one's URL back over the new one.
	row, err := g.st.GetService(context.Background(), id)
	if err != nil || row.GithubRepoID != nil || row.GithubInstallationID != nil {
		t.Errorf("stored ids %v %v, %v", row.GithubRepoID, row.GithubInstallationID, err)
	}
	if repo, inst, err := g.st.ServiceGithubAccess(context.Background(), id); err != nil || repo != 0 || inst != 0 {
		t.Errorf("a build would use repo %d, installation %d, %v", repo, inst, err)
	}
}

// A Settings form opened before a rename and saved after a build stored the
// new URL sends its changed fields only, so the link and the new URL stay.
func TestRepoRenamedWhileEditing(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	patchOK(g, tok, f.ServiceID, map[string]any{"repoUrl": "https://github.com/acme/web", "github": map[string]any{"installationId": 77, "repoId": 1}, "autoDeploy": true})
	if ok, err := g.st.UpdateRepoURLIfUnchanged(context.Background(), f.ServiceID, "https://github.com/acme/web", "https://github.com/acme/site.git", 1); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// The last body types the new name by hand.
	for _, body := range []map[string]any{{"startCommand": "x", "branch": "dev"}, {"repoUrl": "https://github.com/acme/site"}} {
		got := patchOK(g, tok, f.ServiceID, body)
		if !got.linked(1, 77) || !got.AutoDeploy || got.Github.FullName != "acme/site" {
			t.Errorf("%v: %+v", body, got)
		}
	}
}

func TestAutoDeployWithoutLink(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	const msg = "Auto-deploy needs a repository connected through GitHub."
	expectField(t, g.patch(tok, f.ServiceID, map[string]any{"autoDeploy": true}), "autoDeploy", msg)
	expectStatus(t, g.patch(tok, f.ServiceID, map[string]any{"autoDeploy": false}), 200)
	expectField(t, g.patch(tok, f.ServiceID, map[string]any{"autoDeploy": true, "github": nil}), "autoDeploy", msg)

	link := map[string]any{"repoUrl": "https://github.com/acme/web", "github": map[string]any{"installationId": 77, "repoId": 1}}
	patchOK(g, tok, f.ServiceID, link)
	if got := patchOK(g, tok, f.ServiceID, map[string]any{"autoDeploy": true}); !got.AutoDeploy || !got.linked(1, 77) {
		t.Errorf("on: %+v", got)
	}
	// Access removed: it can be turned off, not on.
	if err := g.st.UnlinkInstallation(context.Background(), store.PersonalWorkspaceID(f.UserID), 77); err != nil {
		t.Fatal(err)
	}
	if got := patchOK(g, tok, f.ServiceID, map[string]any{"autoDeploy": false}); got.AutoDeploy || got.Github == nil {
		t.Errorf("off: %+v", got)
	}
	expectField(t, g.patch(tok, f.ServiceID, map[string]any{"autoDeploy": true}), "autoDeploy", msg)
}

func TestServiceGithubConnected(t *testing.T) {
	g := newRepoHarness(t)
	ctx := context.Background()
	f, tok := g.seed(store.TypeApp)
	repo, inst := int64(1), int64(77)
	if err := g.st.SetServiceGithub(ctx, f.ServiceID, &repo, &inst, nil, true); err != nil {
		t.Fatal(err)
	}
	list := func() ghService {
		t.Helper()
		l := decode[[]ghService](t, g.do("GET", "/services?projectId="+f.ProjectID, tok, nil))
		if len(l) != 1 {
			t.Fatalf("services %+v", l)
		}
		return l[0]
	}
	if s := list(); !s.linked(1, 77) || s.Github.FullName != "example/app" {
		t.Errorf("linked: %+v", s.Github)
	}
	rec := g.do("PATCH", "/services/"+f.ServiceID, tok, map[string]any{"name": "renamed"})
	if s := decode[ghService](t, rec); !s.linked(1, 77) {
		t.Errorf("rename answer: %s", rec.Body)
	}
	if err := g.st.MarkInstallation(ctx, 77, store.InstallationSuspended); err != nil {
		t.Fatal(err)
	}
	if s := list(); s.Github == nil || s.Github.Connected || s.Github.InstallationID == nil || *s.Github.AccountLogin != "acme" {
		t.Errorf("suspended: %+v", s.Github)
	}
	if err := g.st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(f.UserID), 77); err != nil {
		t.Fatal(err)
	}
	if s := list(); s.Github == nil || s.Github.Connected || s.Github.InstallationID != nil || s.Github.AccountLogin != nil || s.Github.RepoID != 1 {
		t.Errorf("disconnected: %+v", s.Github)
	}
	// Left behind by a link racing a disconnect, now another user's.
	other := testutil.Seed(t, g.st, store.TypeApp)
	g.link(other.UserID, 77)
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "githubInstallationId" = 77 WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if s := list(); s.Github.Connected || s.Github.InstallationID != nil || s.Github.AccountLogin != nil {
		t.Errorf("another user's installation: %+v", s.Github)
	}
}

func TestDeploymentCommitURL(t *testing.T) {
	sha, built := strings.Repeat("a", 40), strings.Repeat("b", 40)
	web := "acme/web"
	const gh = "https://github.com/acme/web"
	str := func(s string) *string { return &s }
	for name, c := range map[string]struct {
		repo   *string
		commit string
		built  *string
		want   string
	}{
		"requested sha":    {&web, sha, nil, gh + "/commit/" + sha},
		"built preferred":  {&web, sha, &built, gh + "/commit/" + built},
		"branch and built": {&web, "main", &built, gh + "/commit/" + built},
		"branch only":      {&web, "main", nil, ""},
		"short sha":        {&web, sha[:7], nil, ""},
		"sha256":           {&web, strings.Repeat("a", 64), nil, ""},
		"upper case":       {&web, strings.ToUpper(sha), nil, gh + "/commit/" + sha},
		"no repo":          {nil, sha, nil, ""},
		"not a name":       {str("acme/web/tree"), sha, nil, ""},
	} {
		got := ""
		if u := commitURL(store.Deployment{SourceRepo: c.repo, CommitSha: c.commit, BuiltCommitSha: c.built}); u != nil {
			got = *u
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}

	// A deployment keeps the repository it was queued for (T4-5).
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	for _, u := range []string{"https://github.com/example/app.git", "https://github.com/other/thing"} {
		expectStatus(t, hs.do("PATCH", "/services/"+f.ServiceID+"/settings", tok, map[string]any{"repoUrl": u}), 200)
		expectStatus(t, hs.do("POST", "/services/"+f.ServiceID+"/deploy", tok, map[string]any{"commitSha": sha}), 200)
	}
	for _, q := range []string{"", "?serviceId=" + f.ServiceID} {
		l := decode[[]map[string]any](t, hs.do("GET", "/deployments"+q, tok, nil))
		if len(l) != 2 || l[0]["commitUrl"] != "https://github.com/other/thing/commit/"+sha ||
			l[1]["commitUrl"] != "https://github.com/example/app/commit/"+sha || l[0]["trigger"] != "manual" {
			t.Errorf("%q: %v", q, l)
		}
		if _, has := l[0]["sourceRepo"]; has {
			t.Error("sourceRepo is in the answer")
		}
	}
}

// Ten slow pages are read side by side, at most 4 at a time (T4-1).
func TestListReposReadsPagesConcurrently(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	for i := range int64(1200) {
		g.gh.repos = append(g.gh.repos, fakeRepo{id: 1000 + i, name: fmt.Sprintf("acme/many-%04d", i), installation: 77})
	}
	var now, peak atomic.Int32
	g.through(func(r *http.Request) {
		if r.URL.Path != "/installation/repositories" {
			return
		}
		n := now.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(50 * time.Millisecond)
		now.Add(-1)
	})
	rec := g.do("GET", "/github/repos?installationId=77&q=many-0900", tok, nil)
	expectStatus(t, rec, 200)
	if l := decode[repoList](t, rec); !slices.Equal(l.ids(), []int64{1900}) || !l.Truncated {
		t.Errorf("a repository on page 10: %v, truncated %t", l.ids(), l.Truncated)
	}
	if p := peak.Load(); p != 4 {
		t.Errorf("%d pages at a time, want 4", p)
	}
	if n := g.callCount(); n != 11 {
		t.Errorf("%d calls, want a mint and 10 pages", n)
	}
	// Page 10 of ours is the last one.
	l := decode[repoList](t, g.do("GET", "/github/repos?installationId=77&page=10", tok, nil))
	if len(l.Repos) != 100 || l.HasNext || !l.Truncated {
		t.Errorf("page 10: %d repos, next %t, truncated %t", len(l.Repos), l.HasNext, l.Truncated)
	}
}

func TestGithubListsAreCached(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	other := testutil.Seed(t, g.st, store.TypeApp)
	paths := []string{"/github/repos?installationId=77", "/github/repos/1/branches?installationId=77"}
	read := func(want bool, what string) {
		t.Helper()
		for _, p := range paths {
			before := g.callCount()
			expectStatus(t, g.do("GET", p, tok, nil), 200)
			if got := g.callCount() > before; got != want {
				t.Errorf("%s: %s asked GitHub: %t, want %t", what, p, got, want)
			}
		}
	}
	read(true, "first")
	read(false, "second")
	first := g.do("GET", paths[0]+"&q=web", tok, nil).Body.String()
	// A search does not change what is cached.
	if again := decode[repoList](t, g.do("GET", paths[0], tok, nil)); !slices.Equal(again.ids(), []int64{2, 1}) || !strings.Contains(first, "acme/web") {
		t.Errorf("after a search: %v", again.ids())
	}
	if before := g.callCount(); true {
		expectStatus(t, g.do("GET", "/github/repos/2/branches?installationId=77", tok, nil), 200)
		expectStatus(t, g.do("GET", paths[1]+"&page=2", tok, nil), 200)
		if n := g.callCount() - before; n != 4 {
			t.Errorf("another repository and page: %d calls, want 4", n)
		}
	}
	// Nobody else is served from it.
	for _, p := range paths {
		expectError(t, g.do("GET", p, g.token(other.UserID), nil), 404, "github_installation_not_found")
	}
	// What a webhook calls drops the token and the lists, of 77 only.
	g.srv.githubTokens.Invalidate(99)
	read(false, "another installation invalidated")
	minted := g.gh.minted
	g.srv.githubTokens.Invalidate(77)
	read(true, "invalidated")
	if g.gh.minted != minted+1 {
		t.Errorf("%d mints after Invalidate, want 1", g.gh.minted-minted)
	}
	// A minute later.
	g.srv.githubTokens.now = func() time.Time { return time.Now().Add(githubListTTL + time.Second) }
	read(true, "expired")
	g.srv.githubTokens.now = time.Now
	g.srv.githubTokens.Invalidate(77)
	read(true, "invalidated again")
	// Disconnecting drops both; a new link of the same user starts afresh.
	expectStatus(t, g.do("DELETE", "/github/installations/77", tok, nil), 204)
	expectError(t, g.do("GET", paths[0], tok, nil), 404, "github_installation_not_found")
	g.link(f.UserID, 77)
	minted = g.gh.minted
	read(true, "after a disconnect")
	if g.gh.minted != minted+1 {
		t.Error("the token outlived the disconnect")
	}
	// A refused token drops the lists read with it, not only the one asked for.
	last := g.gh.minted
	g.gh.refuse = func(n int) bool { return n <= last }
	expectStatus(t, g.do("GET", "/github/repos/2/branches?installationId=77", tok, nil), 200)
	read(true, "after a 401")
	// A failure is not kept.
	g.refetch()
	g.failWith("/installation/repositories", 502, nil)
	expectStatus(t, g.do("GET", paths[0], tok, nil), 503)
	delete(g.gh.fail, "/installation/repositories")
	expectStatus(t, g.do("GET", paths[0], tok, nil), 200)
}

// Searches that arrive together make one read, which outlives the client
// that started it.
func TestGithubListSingleFlight(t *testing.T) {
	g := newRepoHarness(t)
	_, tok := g.seed(store.TypeApp)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	g.through(func(r *http.Request) {
		if r.URL.Path == "/installation/repositories" {
			once.Do(func() { close(started) })
			<-release
		}
	})
	get := func(ctx context.Context) int {
		req := httptest.NewRequestWithContext(ctx, "GET", "/github/repos?installationId=77", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		g.h.ServeHTTP(rec, req)
		return rec.Code
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { get(ctx) })
	<-started
	for range 5 {
		wg.Go(func() {
			if c := get(context.Background()); c != 200 {
				t.Errorf("status %d", c)
			}
		})
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := g.callCount(); n != 2 { // mint, one page
		t.Errorf("%d calls: %v", n, g.gh.calls)
	}
}

func TestGithubListCacheIsBounded(t *testing.T) {
	c := newGithubCache(&github.App{ID: 1, Key: ghKey()})
	read := 0
	get := func(repo int64) {
		v, err := cachedList(context.Background(), c, listKey{installationID: 77, repoID: repo, page: 1}, func(context.Context) (int64, error) {
			read++
			return repo, nil
		})
		if err != nil || v != repo {
			t.Fatal(v, err)
		}
	}
	for i := range int64(maxGithubLists + 50) {
		get(i + 1)
	}
	if len(c.lists) > maxGithubLists {
		t.Errorf("%d lists kept", len(c.lists))
	}
	before := read
	get(maxGithubLists + 50) // the newest is there, the oldest is not
	if get(1); read != before+1 {
		t.Errorf("%d reads, want 1", read-before)
	}
	// A list whose read was overtaken by Invalidate is not kept.
	key := listKey{installationID: 5}
	if _, err := cachedList(context.Background(), c, key, func(context.Context) (int, error) { c.Invalidate(5); return 1, nil }); err != nil {
		t.Fatal(err)
	}
	if _, has := c.lists[key]; has {
		t.Error("a stale list was kept")
	}
	// A panic releases the callers waiting for it.
	func() {
		defer func() { _ = recover() }()
		_, _ = cachedList(context.Background(), c, key, func(context.Context) (int, error) { panic("x") })
	}()
	if v, err := cachedList(context.Background(), c, key, func(context.Context) (int, error) { return 7, nil }); v != 7 || err != nil {
		t.Errorf("after a panic: %d %v", v, err)
	}
}

func TestGithubRepoFlags(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	g.gh.repos[0].archived = true
	g.gh.repos = append(g.gh.repos,
		fakeRepo{id: 3, name: "acme/off", disabled: true, installation: 77},
		fakeRepo{id: 4, name: "acme/new", defaultBranch: "main", empty: true, installation: 77})
	l := decode[repoList](t, g.do("GET", "/github/repos?installationId=77", tok, nil))
	if !slices.Equal(l.ids(), []int64{2, 1, 4}) || l.Truncated {
		t.Fatalf("%+v", l)
	}
	if l.Repos[0].Archived || l.Repos[0].Empty || !l.Repos[1].Archived || l.Repos[1].Empty || !l.Repos[2].Empty {
		t.Errorf("flags %+v", l.Repos)
	}
	// Without a commit there is no branch, whatever GitHub calls the default.
	expectBody(t, g.do("GET", "/github/repos/4/branches?installationId=77", tok, nil),
		`{"branches":[],"defaultBranch":null,"hasNext":false,"hiddenBranches":0,"empty":true,"truncated":false}`)
	src := map[string]any{"installationId": 77, "repoId": 4}
	expectField(t, g.patch(tok, g.empty(tok, f.ProjectID), map[string]any{"github": src}), "branch",
		msgDefaultNotInRepo)
	src["branch"] = "main"
	expectBody(t, g.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "github": src}), `{"error":"invalid_request","field":"branch"}`)
	// More branches than are listed.
	g.gh.repos[1].branches = slices.Repeat([]string{"b"}, 1001)
	b := decode[map[string]any](t, g.do("GET", "/github/repos/2/branches?installationId=77&page=10", tok, nil))
	if b["hasNext"] != false || b["truncated"] != true {
		t.Errorf("page 10 of 11: next %v, truncated %v", b["hasNext"], b["truncated"])
	}
}

func TestLinkRenamedRepository(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	id := f.ServiceID
	link := map[string]any{"installationId": 77, "repoId": 1}
	patchOK(g, tok, id, map[string]any{"repoUrl": "https://github.com/acme/web.git", "github": link, "autoDeploy": true})
	if got := patchOK(g, tok, id, map[string]any{"github": link}); *got.RepoURL != "https://github.com/acme/web.git" {
		t.Errorf("relinking rewrote the URL to %s", *got.RepoURL)
	}
	// Disconnected, renamed, connected again: the stored id names it.
	if err := g.st.UnlinkInstallation(context.Background(), store.PersonalWorkspaceID(f.UserID), 77); err != nil {
		t.Fatal(err)
	}
	g.link(f.UserID, 77)
	g.gh.repos[0].name = "acme/site"
	got := patchOK(g, tok, id, map[string]any{"github": link})
	if !got.linked(1, 77) || !got.AutoDeploy || *got.RepoURL != "https://github.com/acme/site" || got.Branch != "main" {
		t.Errorf("relinked: %+v %s", got, *got.RepoURL)
	}
	// Another repository with its own id is still refused, and so is the old
	// name given next to the link.
	expectField(t, g.patch(tok, id, map[string]any{"github": map[string]any{"installationId": 77, "repoId": 2}}), "github", msgGithubOtherRepo)
	expectField(t, g.patch(tok, id, map[string]any{"repoUrl": "https://github.com/acme/web", "github": link}), "github", msgGithubOtherRepo)
	// The new name together with the same id keeps auto-deploy.
	g.gh.repos[0].name = "acme/site2"
	got = patchOK(g, tok, id, map[string]any{"repoUrl": "https://github.com/acme/site2", "github": link})
	if !got.linked(1, 77) || !got.AutoDeploy || *got.RepoURL != "https://github.com/acme/site2" {
		t.Errorf("new name and link: %+v", got)
	}
	// Alone, another name is another repository.
	if got = patchOK(g, tok, id, map[string]any{"repoUrl": "https://github.com/acme/site3"}); got.Github != nil || got.AutoDeploy {
		t.Errorf("new name alone: %+v", got)
	}
	// After an unlink no id is stored, so only the name counts.
	expectField(t, g.patch(tok, id, map[string]any{"github": link}), "github", msgGithubOtherRepo)
}

func TestAutoDeployNeedsAnApp(t *testing.T) {
	for _, typ := range []string{store.TypeDocker, store.TypeNodejs, store.TypeNextjs, store.TypeReact} {
		g := newRepoHarness(t)
		f, tok := g.seed(typ)
		body := map[string]any{"repoUrl": "https://github.com/acme/web", "github": map[string]any{"installationId": 77, "repoId": 1}}
		if got := patchOK(g, tok, f.ServiceID, body); !got.linked(1, 77) || got.AutoDeploy {
			t.Errorf("%s: %+v", typ, got)
		}
		expectField(t, g.patch(tok, f.ServiceID, map[string]any{"autoDeploy": true}), "autoDeploy", "Switch this service to auto-detect first.")
		patchOK(g, tok, f.ServiceID, map[string]any{"autoDeploy": false})
	}
}

// The installation is disconnected, or handed to another user, between the
// check and the write.
func TestLinkRacesDisconnect(t *testing.T) {
	for _, handover := range []bool{false, true} {
		g := newRepoHarness(t)
		ctx := context.Background()
		f, tok := g.seed(store.TypeApp)
		b := testutil.Seed(t, g.st, store.TypeApp)
		patchOK(g, tok, f.ServiceID, map[string]any{"repoUrl": "https://github.com/acme/web"})
		g.through(func(r *http.Request) {
			if r.URL.Path != "/repositories/1" {
				return
			}
			_ = g.st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(f.UserID), 77)
			if handover {
				_ = g.st.LinkInstallation(ctx, b.UserID, store.PersonalWorkspaceID(b.UserID), store.GithubInstallation{InstallationID: 77, AccountLogin: "b", AccountType: "User", LinkedByLogin: "b"})
			}
		})
		src := map[string]any{"installationId": 77, "repoId": 1}
		expectError(t, g.patch(tok, f.ServiceID, map[string]any{"github": src, "startCommand": "zz"}), 404, "github_installation_not_found")
		if row, err := g.st.GetService(ctx, f.ServiceID); err != nil || row.GithubRepoID != nil || row.Settings.StartCommand != nil {
			t.Errorf("handover %t: partial write %+v %v", handover, row, err)
		}
		_ = g.st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(b.UserID), 77)
		g.link(f.UserID, 77)
		src["branch"] = "main"
		rec := g.do("POST", "/services", tok, map[string]any{"projectId": f.ProjectID, "github": src})
		expectStatus(t, rec, 200)
		if s := decode[ghService](t, rec); s.Github == nil || s.Github.Connected || s.Github.InstallationID != nil {
			t.Errorf("handover %t: created %+v", handover, s.Github)
		}
	}
}

// The narrowed token is given back when the client has gone, and a failed
// revocation leaks nothing.
func TestGithubTokenRevokedAfterCancel(t *testing.T) {
	g := newRepoHarness(t)
	f, tok := g.seed(store.TypeApp)
	ctx, cancel := context.WithCancel(context.Background())
	g.through(func(r *http.Request) {
		if r.URL.Path == "/repositories/1" {
			cancel()
		}
	})
	body := fmt.Sprintf(`{"projectId":%q,"github":{"installationId":77,"repoId":1,"branch":"main"}}`, f.ProjectID)
	req := httptest.NewRequestWithContext(ctx, "POST", "/services", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	g.h.ServeHTTP(httptest.NewRecorder(), req)
	if g.gh.minted != 1 || g.gh.revoked != 1 {
		t.Errorf("minted %d, revoked %d", g.gh.minted, g.gh.revoked)
	}
	g.failWith("/installation/token", 500, nil)
	rec := g.doRaw("POST", "/services", tok, strings.NewReader(body), nil)
	expectStatus(t, rec, 200)
	if l := g.logs.String(); !strings.Contains(l, "github token not revoked") || strings.Contains(l+rec.Body.String(), "ghs_") {
		t.Errorf("log %s", l)
	}
}
