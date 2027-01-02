package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"infrapilot/internal/auth"
)

func (g *ghHarness) post(path, tok string, body any) *httptest.ResponseRecorder {
	g.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		g.t.Fatal(err)
	}
	g.addrs++ // a new address each time, past the per-address bucket
	return g.doFrom(fmt.Sprintf("203.0.113.%d:1", g.addrs), "POST", path, tok, bytes.NewReader(b), nil)
}

func (g *ghHarness) start(path, tok string) githubSignInStart {
	g.t.Helper()
	rec := g.post(path, tok, map[string]any{})
	expectStatus(g.t, rec, 200)
	return decode[githubSignInStart](g.t, rec)
}

func finishBody(s githubSignInStart) map[string]any {
	return map[string]any{"code": ghCode, "state": s.State, "verifier": s.Verifier}
}

func (g *ghHarness) signIn() *httptest.ResponseRecorder {
	g.t.Helper()
	return g.post("/auth/github/finish", "", finishBody(g.start("/auth/github/start", "")))
}

func (g *ghHarness) turnOn(tok string) *httptest.ResponseRecorder {
	g.t.Helper()
	return g.post("/github/signin", tok, finishBody(g.start("/github/signin/start", tok)))
}

func TestAuthMethods(t *testing.T) {
	for want, h := range map[string]*harness{`"github":false`: newHarness(t), `"github":true`: newGithubHarness(t).harness} {
		rec := h.do("GET", "/auth/methods", "", nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%d %s, want %s", rec.Code, rec.Body, want)
		}
	}
	expectError(t, newHarness(t).do("POST", "/auth/github/start", "", strings.NewReader("{}")), 404, "github_not_configured")
}

// The first sign-in makes an account, the next one finds it, by GitHub's id
// even when the email and the login have changed.
func TestGithubSignInCreatesThenFinds(t *testing.T) {
	g := newGithubHarness(t)
	s := g.start("/auth/github/start", "")
	u, err := url.Parse(s.AuthorizeURL)
	if err != nil || u.Host != "github.com" || u.Query().Get("state") != s.State || u.Query().Get("client_id") != "Iv1.fake" || strings.Contains(s.AuthorizeURL, s.Verifier) {
		t.Fatalf("start %+v %v", s, err)
	}
	rec := g.post("/auth/github/finish", "", finishBody(s))
	expectStatus(t, rec, 200)
	first := decode[authResponse](t, rec)
	if first.User.Email != "octo@octo.dev" || first.RefreshToken == "" {
		t.Fatalf("user %+v", first.User)
	}
	expectStatus(t, g.do("GET", "/projects", first.Token, nil), 200)

	g.gh.set("/user", 200, nil, `{"id":2001,"login":"renamed"}`)
	g.gh.set("/user/emails", 200, nil, `[{"email":"new@octo.dev","primary":true,"verified":true}]`)
	rec = g.signIn()
	expectStatus(t, rec, 200)
	if again := decode[authResponse](t, rec); again.User.ID != first.User.ID {
		t.Fatalf("second sign-in made %+v", again.User)
	}
	// The account has no password anyone knows, and keeps its only sign-in.
	expectError(t, g.do("DELETE", "/github/signin", first.Token, nil), 409, "github_signin_only")
	for _, secret := range []string{ghUser, ghSecret, ghCode, s.Verifier, s.State} {
		if strings.Contains(g.logs.String(), secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
}

// An account with the same email, in any letter case, is never signed in to:
// its email was never verified (pre-hijacking).
func TestGithubSignInNeverMatchesByEmail(t *testing.T) {
	g := newGithubHarness(t)
	g.user("Octo@Octo.dev")
	expectError(t, g.signIn(), 409, "github_email_in_use")
}

func TestGithubSignInWithoutEmail(t *testing.T) {
	g := newGithubHarness(t)
	g.gh.set("/user/emails", 403, nil, `{"message":"Resource not accessible by integration"}`)
	expectError(t, g.signIn(), 409, "github_email_missing")
	g.gh.set("/user", 200, nil, `{"id":2001,"login":"octo-dev","email":"public@octo.dev"}`)
	expectStatus(t, g.signIn(), 200)
}

// A state works once, in the browser that began, for what it was made for.
func TestGithubSignInStateIsBound(t *testing.T) {
	g := newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	_, other := g.user("b@x.co")
	finish := func(path, tok string, s githubSignInStart) {
		t.Helper()
		expectError(t, g.post(path, tok, finishBody(s)), 400, "github_state_invalid")
	}
	s := g.start("/auth/github/start", "")
	finish("/auth/github/finish", "", githubSignInStart{State: s.State, Verifier: g.start("/auth/github/start", "").Verifier}) // another browser's
	finish("/auth/github/finish", "", s)                                                                                       // the try above used it up
	finish("/auth/github/finish", "", githubSignInStart{State: g.start("/auth/github/start", "").State})
	finish("/auth/github/finish", "", githubSignInStart{State: "v1.signin.x.9999999999.y", Verifier: "v"})
	finish("/github/signin", tok, g.start("/auth/github/start", ""))
	finish("/auth/github/finish", "", g.start("/github/signin/start", tok))
	finish("/github/signin", other, g.start("/github/signin/start", tok))
	finish("/auth/github/finish", "", githubSignInStart{State: g.state(tok)})
	finish("/github/signin", tok, githubSignInStart{State: g.state(tok), Verifier: "v"})
	expectError(t, g.connect(tok, g.start("/github/signin/start", tok).State, nil), 400, "github_state_invalid")
	g.noGitHubCall()
	if login, err := g.st.GithubSignIn(context.Background(), uid); err != nil || login != nil {
		t.Fatalf("%v %v", login, err)
	}
}

func TestGithubSignInTurnOnAndOff(t *testing.T) {
	g := newGithubHarness(t)
	ctx := context.Background()
	uid, tok := g.user("a@x.co")
	_, other := g.user("b@x.co")
	if s := g.do("GET", "/github/status", tok, nil).Body.String(); !strings.Contains(s, `"signInLogin":null`) {
		t.Fatal(s)
	}
	// Connecting repositories does not turn it on.
	g.gh.visible = []int64{77}
	expectStatus(t, g.connect(tok, g.state(tok), nil), 200)
	if _, err := g.st.GetUserByGithubID(ctx, ghUserID); err == nil {
		t.Fatal("a connect turned sign-in on")
	}

	expectStatus(t, g.turnOn(tok), 200)
	expectStatus(t, g.turnOn(tok), 200) // again is fine
	if s := g.do("GET", "/github/status", tok, nil).Body.String(); !strings.Contains(s, `"signInLogin":"octo-dev"`) {
		t.Fatal(s)
	}
	expectError(t, g.turnOn(other), 409, "github_signin_taken")
	rec := g.signIn()
	expectStatus(t, rec, 200)
	if got := decode[authResponse](t, rec).User.ID; got != uid {
		t.Fatalf("signed in as %s", got)
	}

	expectStatus(t, g.do("DELETE", "/github/signin", tok, nil), http.StatusNoContent)
	expectStatus(t, g.do("DELETE", "/github/signin", tok, nil), http.StatusNoContent)
	rec = g.signIn() // now an unknown GitHub user: a new account
	expectStatus(t, rec, 200)
	if got := decode[authResponse](t, rec).User.ID; got == uid {
		t.Fatal("still signs in after it was turned off")
	}
}

// The failures of GitHub answer like a connect's, and the account's stored
// password is a real hash, so a login costs the same as for any account.
func TestGithubSignInErrors(t *testing.T) {
	g := newGithubHarness(t)
	s := g.start("/auth/github/start", "")
	b := finishBody(s)
	b["code"] = "wrong"
	expectError(t, g.post("/auth/github/finish", "", b), 400, "github_code_invalid")
	b["code"] = ""
	expectError(t, g.post("/auth/github/finish", "", b), 400, "invalid_request")
	g.gh.set("/user/emails", 500, nil, `{}`)
	expectError(t, g.signIn(), 503, "github_unavailable")
	g.gh.set("/user/emails", 200, nil, `[{"email":"octo@octo.dev","primary":true,"verified":true}]`)
	expectStatus(t, g.signIn(), 200)
	u, err := g.st.GetUserByEmail(context.Background(), "octo@octo.dev")
	if err != nil || !strings.HasPrefix(u.Password, "$2") || auth.CheckPassword(u.Password, "") {
		t.Fatalf("hash %q %v", u.Password, err)
	}
	expectError(t, g.post("/auth/login", "", map[string]string{"email": "octo@octo.dev", "password": "password1"}), 401, "invalid_credentials")
	if !slices.Contains(g.gh.called(), "GET /user/emails") {
		t.Fatal("emails not read")
	}
}

func TestGithubSignInRateLimited(t *testing.T) {
	g := newGithubHarness(t)
	for i := range githubSignInBurst + 1 {
		rec := g.doFrom("203.0.113.250:1", "POST", "/auth/github/start", "", strings.NewReader("{}"), nil)
		if want := map[bool]int{true: 200, false: 429}[i < githubSignInBurst]; rec.Code != want {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
}
