package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
	"infrapilot/internal/tickets"
)

const (
	ghCode   = "fakeoauthcode0003"             // gitleaks:allow
	ghSecret = "fake-client-secret-value-0003" // gitleaks:allow
	ghUser   = "ghu_fakeUserTokenValue0003"    // gitleaks:allow
	ghAppID  = 1001
)

var ghKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

var ghStateKey = bytes.Repeat([]byte{9}, 32)

// fakeGitHub answers the calls of the connect flow. visible is what
// GET /user/installations returns (all of this App); fail overrides a path's
// answer.
type fakeGitHub struct {
	mu      sync.Mutex
	visible []int64
	suspend map[int64]bool
	fail    map[string]func(http.ResponseWriter)
	calls   []string
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	if fn := f.fail[r.URL.Path]; fn != nil {
		fn(w)
		return
	}
	switch p := r.URL.Path; p {
	case "/login/oauth/access_token":
		_ = r.ParseForm()
		if r.PostForm.Get("client_id") != "Iv1.fake" || r.PostForm.Get("client_secret") != ghSecret || r.PostForm.Get("code") != ghCode {
			_, _ = io.WriteString(w, `{"error":"bad_verification_code"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"bearer","expires_in":28800,"refresh_token":"ghr_fake"}`, ghUser)
	case "/user":
		_, _ = io.WriteString(w, `{"id":2001,"login":"octo-dev"}`)
	case "/user/installations":
		list := []string{`{"id":9999,"app_id":5}`} // another App's
		for _, id := range f.visible {
			list = append(list, fmt.Sprintf(`{"id":%d,"app_id":%d}`, id, ghAppID))
		}
		_, _ = fmt.Fprintf(w, `{"installations":[%s]}`, strings.Join(list, ","))
	default:
		id, err := strconv.ParseInt(strings.TrimPrefix(p, "/app/installations/"), 10, 64)
		if err != nil {
			w.WriteHeader(404)
			return
		}
		kind, susp := "User", "null"
		if id%2 == 0 {
			kind = "Organization"
		}
		if f.suspend[id] {
			susp = `"2027-01-01T00:00:00Z"`
		}
		_, _ = fmt.Fprintf(w, `{"id":%d,"account":{"login":"acct-%d","type":%q},"suspended_at":%s}`, id, id, kind, susp)
	}
}

func (f *fakeGitHub) set(path string, status int, hdr map[string]string, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[path] = func(w http.ResponseWriter) {
		for k, v := range hdr {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func (f *fakeGitHub) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type ghHarness struct {
	*harness
	gh     *fakeGitHub
	states *fakeTickets
	logs   *bytes.Buffer // read only after the requests returned
}

func newGithubHarness(t *testing.T, opts ...func(*Deps)) *ghHarness {
	t.Helper()
	g := &ghHarness{gh: &fakeGitHub{suspend: map[int64]bool{}, fail: map[string]func(http.ResponseWriter){}},
		states: &fakeTickets{m: map[string]string{}}, logs: &bytes.Buffer{}}
	srv := httptest.NewServer(g.gh)
	t.Cleanup(srv.Close)
	g.harness = newHarnessWith(t, append([]func(*Deps){func(d *Deps) {
		d.Log = slog.New(slog.NewTextHandler(g.logs, nil))
		d.GitHub = &GitHub{
			App:  &github.App{ID: ghAppID, Key: ghKey(), BaseURL: srv.URL, OAuthURL: srv.URL + "/login/oauth/access_token", HTTP: srv.Client()},
			Slug: "infra-pilot-test", ClientID: "Iv1.fake", ClientSecret: ghSecret, StateKey: ghStateKey, States: g.states,
		}
	}}, opts...)...)
	return g
}

type ghStatus struct {
	Configured    bool
	InstallURL    string
	AuthorizeURL  string
	Installations []struct {
		InstallationID                                      int64
		AccountLogin, AccountType, LinkedByLogin, ManageURL string
		Suspended                                           bool
	}
}

func (s ghStatus) ids() []int64 {
	out := []int64{}
	for _, i := range s.Installations {
		out = append(out, i.InstallationID)
	}
	return out
}

func (g *ghHarness) user(email string) (id, tok string) {
	g.t.Helper()
	u, err := g.st.CreateUser(context.Background(), email, "h", nil)
	if err != nil {
		g.t.Fatal(err)
	}
	return u.ID, g.token(u.ID)
}

func (g *ghHarness) status(tok string) ghStatus {
	g.t.Helper()
	rec := g.do("GET", "/github/status", tok, nil)
	expectStatus(g.t, rec, 200)
	return decode[ghStatus](g.t, rec)
}

func (g *ghHarness) state(tok string) string {
	g.t.Helper()
	u, err := url.Parse(g.status(tok).InstallURL)
	if err != nil {
		g.t.Fatal(err)
	}
	return u.Query().Get("state")
}

func (g *ghHarness) connect(tok, state string, installationID any) *httptest.ResponseRecorder {
	g.t.Helper()
	body := map[string]any{"code": ghCode, "state": state}
	if installationID != nil {
		body["installationId"] = installationID
	}
	return g.do("POST", "/github/installations", tok, body)
}

func expectError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	expectStatus(t, rec, status)
	expectBody(t, rec, `{"error":"`+code+`"}`)
}

func (g *ghHarness) noGitHubCall() {
	g.t.Helper()
	if c := g.gh.called(); len(c) != 0 {
		g.t.Errorf("GitHub was called: %v", c)
	}
}

func TestGithubStatusOff(t *testing.T) {
	hs := newHarness(t)
	for _, r := range [][2]string{{"GET", "/github/status"}, {"POST", "/github/installations"}, {"DELETE", "/github/installations/77"}} {
		expectStatus(t, hs.do(r[0], r[1], "", nil), 401)
		expectError(t, hs.do(r[0], r[1], hs.token("u1"), nil), 404, "github_not_configured")
	}
}

func TestGithubStatusURLs(t *testing.T) {
	g := newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	rec := g.do("GET", "/github/status", tok, nil)
	expectStatus(t, rec, 200)
	if !strings.Contains(rec.Body.String(), `"installations":[]`) {
		t.Errorf("no empty list in %s", rec.Body)
	}
	st := decode[ghStatus](t, rec)
	state := strings.TrimPrefix(st.InstallURL, "https://github.com/apps/infra-pilot-test/installations/new?state=")
	if !st.Configured || st.AuthorizeURL != "https://github.com/login/oauth/authorize?client_id=Iv1.fake&state="+state {
		t.Fatalf("status %+v", st)
	}
	u, nonce, err := github.ParseState(ghStateKey, state, time.Now())
	if err != nil || u != uid || g.states.m[nonce] != uid {
		t.Fatalf("state of %q, nonce bound to %q, %v", u, g.states.m[nonce], err)
	}
	if again := g.state(tok); again == state {
		t.Error("the state is reused")
	}
	if len(g.tickets.m) != 0 {
		t.Error("the nonce went to the stream ticket store")
	}
	g.noGitHubCall()
}

func TestConnectHappyPath(t *testing.T) {
	g := newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	g.gh.visible = []int64{77, 78}
	g.gh.suspend[78] = true
	rec := g.connect(tok, g.state(tok), 77)
	expectStatus(t, rec, 200)
	st := decode[ghStatus](t, rec)
	// Only the installation the user just made is linked, not 78.
	if !slices.Equal(st.ids(), []int64{77}) || !st.Configured || st.InstallURL == "" || st.AuthorizeURL == "" {
		t.Fatalf("status %+v", st)
	}
	i := st.Installations[0]
	if i.AccountLogin != "acct-77" || i.AccountType != "User" || i.LinkedByLogin != "octo-dev" || i.Suspended ||
		i.ManageURL != "https://github.com/settings/installations/77" {
		t.Errorf("installation %+v", i)
	}
	row, err := g.st.InstallationForUser(context.Background(), uid, 77)
	if err != nil || row.LinkedByGithubUserID != 2001 {
		t.Errorf("row %+v %v", row, err)
	}
	// An organisation's suspended installation is linked and shown as such.
	expectStatus(t, g.connect(tok, g.state(tok), 78), 200)
	i = g.status(tok).Installations[1]
	if !i.Suspended || i.AccountType != "Organization" || i.ManageURL != "https://github.com/organizations/acct-78/settings/installations/78" {
		t.Errorf("installation %+v", i)
	}
}

func TestConnectStateForOtherUser(t *testing.T) {
	g := newGithubHarness(t)
	_, a := g.user("a@x.co")
	_, b := g.user("b@x.co")
	g.gh.visible = []int64{77}
	state := g.state(a)
	expectError(t, g.connect(b, state, 77), 400, "github_state_invalid")
	g.noGitHubCall()
	// B's attempt did not burn A's state.
	expectStatus(t, g.connect(a, state, 77), 200)
}

// The nonce's stored user is checked too, not only the signed one.
func TestConnectNonceOfOtherUser(t *testing.T) {
	g := newGithubHarness(t)
	aID, a := g.user("a@x.co")
	nonce, _ := g.states.Issue(context.Background(), "someone-else")
	expectError(t, g.connect(a, github.NewState(ghStateKey, aID, nonce, time.Now()), nil), 400, "github_state_invalid")
	g.noGitHubCall()
}

func TestConnectStateReplay(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	g.gh.visible = []int64{77}
	state := g.state(tok)
	expectStatus(t, g.connect(tok, state, 77), 200)
	before := len(g.gh.called())
	expectError(t, g.connect(tok, state, 77), 400, "github_state_invalid")
	if len(g.gh.called()) != before {
		t.Error("a replayed state reached GitHub")
	}
}

// A failed exchange consumed the state as well.
func TestConnectStateIsSpentByFailure(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	g.gh.set("/login/oauth/access_token", 200, nil, `{"error":"bad_verification_code"}`)
	state := g.state(tok)
	expectError(t, g.connect(tok, state, nil), 400, "github_code_invalid")
	expectError(t, g.connect(tok, state, nil), 400, "github_state_invalid")
}

func TestConnectMissingState(t *testing.T) {
	g := newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	nonce, _ := g.states.Issue(context.Background(), uid)
	for name, body := range map[string]any{
		"no state":      map[string]any{"code": ghCode, "installationId": 77},
		"empty state":   map[string]any{"code": ghCode, "state": ""},
		"garbage":       map[string]any{"code": ghCode, "state": "v1.a.b.c.d"},
		"bare nonce":    map[string]any{"code": ghCode, "state": nonce},
		"expired":       map[string]any{"code": ghCode, "state": github.NewState(ghStateKey, uid, nonce, time.Now().Add(-11*time.Minute))},
		"other key":     map[string]any{"code": ghCode, "state": github.NewState(bytes.Repeat([]byte{1}, 32), uid, nonce, time.Now())},
		"unknown nonce": map[string]any{"code": ghCode, "state": github.NewState(ghStateKey, uid, "never-issued", time.Now())},
	} {
		rec := g.do("POST", "/github/installations", tok, body)
		if rec.Code != 400 || rec.Body.String() != `{"error":"github_state_invalid"}`+"\n" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	g.noGitHubCall()
	if g.states.m[nonce] != uid {
		t.Error("a refused state consumed the nonce")
	}
}

func TestConnectBadBody(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	state := g.state(tok)
	for name, body := range map[string]map[string]any{
		"no code":       {"state": state},
		"long code":     {"state": state, "code": strings.Repeat("a", 513)},
		"string id":     {"state": state, "code": ghCode, "installationId": "77"},
		"zero id":       {"state": state, "code": ghCode, "installationId": 0},
		"negative id":   {"state": state, "code": ghCode, "installationId": -1},
		"fractional id": {"state": state, "code": ghCode, "installationId": 1.5},
	} {
		rec := g.do("POST", "/github/installations", tok, body)
		if rec.Code != 400 || rec.Body.String() != `{"error":"invalid_request"}`+"\n" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	g.noGitHubCall()
	expectStatus(t, g.connect(tok, state, nil), 200) // the state is still good
}

// Q4: without installationId every visible installation is linked; one held
// by another user is a 409 and stays theirs.
func TestConnectViaAuthorizeLinksAll(t *testing.T) {
	g := newGithubHarness(t)
	_, a := g.user("a@x.co")
	otherID, other := g.user("b@x.co")
	g.gh.visible = []int64{77, 78}
	rec := g.connect(a, g.state(a), nil)
	expectStatus(t, rec, 200)
	if ids := decode[ghStatus](t, rec).ids(); !slices.Equal(ids, []int64{77, 78}) {
		t.Fatalf("linked %v", ids)
	}

	// 78 is held by A and 81 was uninstalled meanwhile; 79 and 80 still link.
	g.gh.visible = []int64{78, 79, 81, 80}
	g.gh.set("/app/installations/81", 404, nil, `{}`)
	expectError(t, g.connect(other, g.state(other), nil), 409, "github_installation_linked")
	if ids := g.status(other).ids(); !slices.Equal(ids, []int64{79, 80}) {
		t.Errorf("the other user has %v", ids)
	}
	if ids := g.status(a).ids(); !slices.Equal(ids, []int64{77, 78}) {
		t.Errorf("A has %v", ids)
	}
	if _, err := g.st.InstallationForUser(context.Background(), otherID, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another App's installation: %v", err)
	}
	// Nothing visible: an empty list, not an error.
	_, c := g.user("c@x.co")
	g.gh.visible = nil
	rec = g.connect(c, g.state(c), nil)
	expectStatus(t, rec, 200)
	if ids := decode[ghStatus](t, rec).ids(); len(ids) != 0 {
		t.Errorf("linked %v", ids)
	}
}

// GitHub failing halfway links nothing.
func TestConnectReadsBeforeLinking(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	g.gh.visible = []int64{77, 78}
	g.gh.set("/app/installations/78", 502, nil, ``)
	expectError(t, g.connect(tok, g.state(tok), nil), 503, "github_unavailable")
	if ids := g.status(tok).ids(); len(ids) != 0 {
		t.Errorf("linked %v", ids)
	}
}

func TestConnectInstallationNotVisibleToGithubUser(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	g.gh.visible = []int64{77}
	for _, id := range []int64{78, 9999} { // not visible; another App's
		expectError(t, g.connect(tok, g.state(tok), id), 403, "github_installation_forbidden")
	}
	if ids := g.status(tok).ids(); len(ids) != 0 {
		t.Errorf("linked %v", ids)
	}
	if c := g.gh.called(); slices.Contains(c, "GET /app/installations/78") {
		t.Errorf("calls %v", c)
	}
}

func TestConnectLinkedByOther(t *testing.T) {
	g := newGithubHarness(t)
	_, a := g.user("a@x.co")
	_, b := g.user("b@x.co")
	g.gh.visible = []int64{77}
	expectStatus(t, g.connect(a, g.state(a), 77), 200)
	expectError(t, g.connect(b, g.state(b), 77), 409, "github_installation_linked")
	if len(g.status(b).ids()) != 0 || len(g.status(a).ids()) != 1 {
		t.Error("the installation moved")
	}
	// The same user may connect again.
	expectStatus(t, g.connect(a, g.state(a), 77), 200)
}

// T1-4: after A disconnects, B may link the installation, and nothing of A's
// comes back to life.
func TestRelinkByOtherUserAfterRemoval(t *testing.T) {
	g, ctx := newGithubHarness(t), context.Background()
	a := testutil.Seed(t, g.st, store.TypeApp)
	tokA := g.token(a.UserID)
	bID, b := g.user("b@x.co")
	g.gh.visible = []int64{77}
	expectStatus(t, g.connect(tokA, g.state(tokA), 77), 200)
	repo, inst := int64(42), int64(77)
	if err := g.st.SetServiceGithub(ctx, a.ServiceID, &repo, &inst, nil, true); err != nil {
		t.Fatal(err)
	}
	rec := g.do("DELETE", "/github/installations/77", tokA, nil)
	expectStatus(t, rec, 204)
	if rec.Body.Len() != 0 {
		t.Errorf("204 with body %q", rec.Body)
	}
	if ids := g.status(tokA).ids(); len(ids) != 0 {
		t.Errorf("A still has %v", ids)
	}
	expectStatus(t, g.connect(b, g.state(b), 77), 200)
	if _, err := g.st.InstallationForUser(ctx, bID, 77); err != nil {
		t.Fatal(err)
	}
	svc, err := g.st.GetService(ctx, a.ServiceID)
	if err != nil || svc.GithubInstallationID != nil || svc.GithubRepoID == nil || *svc.GithubRepoID != 42 {
		t.Errorf("A's service: %+v %v", svc, err)
	}
	if _, i, err := g.st.ServiceGithubAccess(ctx, a.ServiceID); err != nil || i != 0 {
		t.Errorf("A's service can use installation %d, %v", i, err)
	}
	targets, err := g.st.PushTargets(ctx, 42, "main")
	if err != nil || len(targets) != 1 || targets[0].InstallationID != nil || targets[0].InstallationOwner != nil {
		t.Errorf("push targets %+v %v", targets, err)
	}
	expectError(t, g.connect(tokA, g.state(tokA), 77), 409, "github_installation_linked")
}

func TestDisconnectForeign(t *testing.T) {
	g := newGithubHarness(t)
	_, a := g.user("a@x.co")
	_, b := g.user("b@x.co")
	g.gh.visible = []int64{77}
	expectStatus(t, g.connect(a, g.state(a), 77), 200)
	expectError(t, g.do("DELETE", "/github/installations/77", b, nil), 404, "github_installation_not_found")
	for _, id := range []string{"78", "0", "-77", "+77", "abc", "077", "99999999999999999999"} {
		expectError(t, g.do("DELETE", "/github/installations/"+id, a, nil), 404, "github_installation_not_found")
	}
	if len(g.status(a).ids()) != 1 {
		t.Error("the installation is gone")
	}
	expectStatus(t, g.do("DELETE", "/github/installations/77", a, nil), 204)
	expectError(t, g.do("DELETE", "/github/installations/77", a, nil), 404, "github_installation_not_found")
}

func TestGithubStatusRateLimited(t *testing.T) {
	g := newGithubHarness(t)
	_, a := g.user("a@x.co")
	_, b := g.user("b@x.co")
	for range 30 {
		expectStatus(t, g.do("GET", "/github/status", a, nil), 200)
	}
	rec := g.do("GET", "/github/status", a, nil)
	expectError(t, rec, 429, "too_many_requests")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if len(g.states.m) != 30 {
		t.Errorf("%d nonces, want 30", len(g.states.m))
	}
	expectStatus(t, g.do("GET", "/github/status", b, nil), 200) // per user, same address
}

func TestConnectRateLimited(t *testing.T) {
	g := newGithubHarness(t)
	_, a := g.user("a@x.co")
	_, b := g.user("b@x.co")
	post := func(tok string) int { return g.do("POST", "/github/installations", tok, map[string]any{}).Code }
	for range 10 {
		if c := post(a); c != 400 {
			t.Fatalf("status %d", c)
		}
	}
	if c := post(a); c != 429 {
		t.Errorf("11th attempt: %d", c)
	}
	if c := post(b); c != 400 {
		t.Errorf("another user: %d", c)
	}
	// And the login routes' per-address bucket.
	g = newGithubHarness(t, func(d *Deps) { d.AuthBurst = 1 })
	_, a = g.user("a@x.co")
	_, b = g.user("b@x.co")
	post(a)
	if c := post(b); c != 429 {
		t.Errorf("another user at the same address: %d", c)
	}
}

func TestConnectGithubErrors(t *testing.T) {
	const token, install = "/login/oauth/access_token", "/app/installations/77"
	type answer struct {
		path   string
		status int
		hdr    map[string]string
		body   string
	}
	for name, c := range map[string]struct {
		answer
		want       int
		code       string
		level      string
		retryAfter string
	}{
		"code refused":     {answer{token, 200, nil, `{"error":"bad_verification_code"}`}, 400, "github_code_invalid", "", ""},
		"unverified email": {answer{token, 200, nil, `{"error":"unverified_user_email"}`}, 400, "github_email_unverified", "", ""},
		"wrong secret":     {answer{token, 200, nil, `{"error":"incorrect_client_credentials"}`}, 503, "github_unavailable", "ERROR", ""},
		"unknown client":   {answer{token, 404, nil, `{}`}, 503, "github_unavailable", "ERROR", ""},
		"no token expiry":  {answer{token, 200, nil, `{"access_token":"` + ghUser + `","token_type":"bearer"}`}, 503, "github_unavailable", "ERROR", ""},
		"GitHub down":      {answer{"/user", 502, nil, ``}, 503, "github_unavailable", "WARN", ""},
		"rate limited":     {answer{"/user/installations", 429, map[string]string{"Retry-After": "17"}, ``}, 503, "github_unavailable", "WARN", "17"},
		"token refused":    {answer{"/user/installations", 401, nil, `{}`}, 409, "github_access_revoked", "", ""},
		"app auth":         {answer{install, 401, nil, `{}`}, 503, "github_unavailable", "ERROR", ""},
		"uninstalled":      {answer{install, 404, nil, `{}`}, 409, "github_access_revoked", "", ""},
		"odd answer":       {answer{"/user", 200, nil, `{}`}, 503, "github_unavailable", "ERROR", ""},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGithubHarness(t)
			_, tok := g.user("a@x.co")
			g.gh.visible = []int64{77}
			g.gh.set(c.path, c.status, c.hdr, c.body)
			rec := g.connect(tok, g.state(tok), 77)
			expectError(t, rec, c.want, c.code)
			if ra := rec.Header().Get("Retry-After"); ra != c.retryAfter {
				t.Errorf("Retry-After %q", ra)
			}
			out := g.logs.String()
			for _, l := range []string{"WARN", "ERROR"} {
				if strings.Contains(out, "level="+l) != (l == c.level) {
					t.Errorf("want level %q in the log:\n%s", c.level, out)
				}
			}
			if c.level != "" && !strings.Contains(out, "github call failed") {
				t.Errorf("log:\n%s", out)
			}
			if len(g.status(tok).ids()) != 0 {
				t.Error("linked")
			}
		})
	}
}

func TestGithubStateStoreFailureIs500(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	state := g.state(tok)
	g.states.redeemErr = errors.New("redis down")
	expectError(t, g.connect(tok, state, nil), 500, "internal_error")
	g.noGitHubCall()
}

func TestNoSecretInResponsesOrLogs(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	g.gh.visible = []int64{77}
	var out strings.Builder
	var states []string
	try := func(id any) {
		s := g.state(tok)
		states = append(states, s, strings.Split(s, ".")[2])
		rec := g.connect(tok, s, id)
		_, _ = fmt.Fprint(&out, rec.Header(), rec.Body.String())
	}
	try(77)
	try(78)
	echo := fmt.Sprintf(`{"error":%q,"message":%q}`, ghSecret+ghCode, ghUser)
	for _, p := range []string{"/app/installations/77", "/user/installations", "/user", "/login/oauth/access_token"} {
		for _, status := range []int{401, 500, 200} {
			g.gh.set(p, status, nil, echo)
			if len(states) < 2*9 { // below the 10/min limit
				try(77)
			}
		}
	}
	_, _ = fmt.Fprintf(&out, "%v %+v %#v", g.srv.GitHub, *g.srv.GitHub, g.srv.GitHub)
	g.srv.Log.Info("deps", "github", g.srv.GitHub)
	for _, secret := range []string{ghCode, ghSecret, ghUser, "ghr_fake", ghKey().D.String()} {
		if strings.Contains(out.String(), secret) || strings.Contains(g.logs.String(), secret) {
			t.Errorf("%.6s... leaked", secret)
		}
	}
	for _, s := range states {
		if strings.Contains(g.logs.String(), s) {
			t.Error("a state or nonce is in the log")
		}
	}
	if !strings.Contains(g.logs.String(), "github installation linked") {
		t.Errorf("no audit line:\n%s", g.logs)
	}
}

// Q2: a nonce is no stream ticket and a stream ticket no nonce, through the
// routes and against a real Redis.
func TestStateAndStreamTicketsDisjoint(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ctr, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	redisURL, _ := ctr.ConnectionString(ctx)
	stream, err := tickets.New(redisURL, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	states, err := tickets.NewWithPrefix(redisURL, 10*time.Minute, "github-state:")
	if err != nil {
		t.Fatal(err)
	}
	defer states.Close()
	g := newGithubHarness(t, func(d *Deps) { d.Tickets, d.GitHub.States = stream, states })
	f := testutil.Seed(t, g.st, store.TypeApp)
	tok := g.token(f.UserID)
	dep, err := g.st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}

	state := g.state(tok)
	_, nonce, _ := github.ParseState(ghStateKey, state, time.Now())
	expectStatus(t, g.do("GET", "/logs/deployments/"+dep.ID+"/stream?ticket="+nonce, "", nil), 401)
	expectStatus(t, g.connect(tok, state, nil), 200) // still unspent

	// Even a stream ticket whose value is the user id is no nonce.
	ticket, err := stream.Issue(ctx, f.UserID)
	if err != nil {
		t.Fatal(err)
	}
	expectError(t, g.connect(tok, github.NewState(ghStateKey, f.UserID, ticket, time.Now()), nil), 400, "github_state_invalid")
	if v, err := stream.Redeem(ctx, ticket); err != nil || v != f.UserID {
		t.Errorf("the connect attempt spent the stream ticket: %q %v", v, err)
	}
}
