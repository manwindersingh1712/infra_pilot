package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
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
	rec := g.post(path, tok, map[string]any{"password": ghPassword})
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

// signUp signs in as a GitHub user without an account and asks for one.
func (g *ghHarness) signUp() *httptest.ResponseRecorder {
	g.t.Helper()
	s := g.start("/auth/github/start", "")
	rec := g.post("/auth/github/finish", "", finishBody(s))
	if rec.Code != 200 {
		return rec
	}
	ticket := decode[newAccountBody](g.t, rec).NewAccount.Ticket
	if ticket == "" {
		g.t.Fatalf("no account was offered: %s", rec.Body)
	}
	return g.post("/auth/github/create", "", map[string]string{"ticket": ticket, "verifier": s.Verifier})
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
	q := u.Query()
	if sum := sha256.Sum256([]byte(s.Verifier)); len(s.Verifier) != 43 || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatalf("no PKCE: %s", s.AuthorizeURL)
	}
	rec := g.post("/auth/github/finish", "", finishBody(s))
	expectStatus(t, rec, 200)
	if g.gh.pkce != s.Verifier {
		t.Fatalf("GitHub was not sent the verifier: %q", g.gh.pkce)
	}
	offer := decode[newAccountBody](t, rec).NewAccount
	if offer.Login != "octo-dev" || offer.Email != "octo@octo.dev" || strings.Contains(rec.Body.String(), "token") {
		t.Fatalf("offer %s", rec.Body)
	}
	if _, err := g.st.GetUserByGithubID(context.Background(), ghUserID); err == nil {
		t.Fatal("an account was made before anyone asked for it")
	}
	// The offer is for this browser, once; a state's nonce is no ticket.
	expectError(t, g.post("/auth/github/create", "", map[string]string{"ticket": offer.Ticket, "verifier": "other"}), 400, "github_state_invalid")
	expectError(t, g.post("/auth/github/create", "", map[string]string{"ticket": offer.Ticket, "verifier": s.Verifier}), 400, "github_state_invalid")
	other := g.start("/auth/github/start", "")
	expectError(t, g.post("/auth/github/create", "", map[string]string{"ticket": strings.Split(other.State, ".")[2], "verifier": other.Verifier}), 400, "github_state_invalid")
	rec = g.signUp()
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
	expectStatus(t, g.signUp(), 200)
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
	if s := g.do("GET", "/github/status", tok, nil).Body.String(); !strings.Contains(s, `"signInLogin":null`) || !strings.Contains(s, `"hasPassword":true`) {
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

	// Turning it off asks for the password too: a stolen session alone
	// must not take the owner's way in away.
	const wrong = "not-the-password-7e1b" // gitleaks:allow
	expectError(t, g.do("DELETE", "/github/signin", tok, nil), 403, "password_required")
	expectError(t, g.do("DELETE", "/github/signin", tok, map[string]string{"password": ""}), 403, "password_required")
	expectError(t, g.do("DELETE", "/github/signin", tok, map[string]string{"password": wrong}), 403, "password_wrong")
	if u, err := g.st.GetUserByGithubID(ctx, ghUserID); err != nil || u.ID != uid {
		t.Fatalf("turned off without the password: %v", err)
	}
	off := map[string]string{"password": ghPassword}
	expectStatus(t, g.do("DELETE", "/github/signin", tok, off), http.StatusNoContent)
	expectStatus(t, g.do("DELETE", "/github/signin", tok, off), http.StatusNoContent)
	rec = g.signUp() // now an unknown GitHub user: a new account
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
	expectStatus(t, g.signUp(), 200)
	u, err := g.st.GetUserByEmail(context.Background(), "octo@octo.dev")
	if err != nil || !strings.HasPrefix(u.Password, "$2") || auth.CheckPassword(u.Password, "") {
		t.Fatalf("hash %q %v", u.Password, err)
	}
	expectError(t, g.post("/auth/login", "", map[string]string{"email": "octo@octo.dev", "password": "password1"}), 401, "invalid_credentials")
	if !slices.Contains(g.gh.called(), "GET /user/emails") {
		t.Fatal("emails not read")
	}
}

// Turning it off, or giving it to another GitHub user, ends every session but
// the caller's own.
func TestGithubSignInOffEndsOtherSessions(t *testing.T) {
	g := newGithubHarness(t)
	rec := g.post("/auth/register", "", map[string]string{"email": "a@x.co", "password": "password1"})
	expectStatus(t, rec, 200)
	own := decode[authResponse](t, rec)
	refresh := func(tok string, want int) string {
		t.Helper()
		rec := g.post("/auth/refresh", "", map[string]string{"refreshToken": tok})
		expectStatus(t, rec, want)
		if want != 200 {
			return ""
		}
		return decode[authResponse](t, rec).RefreshToken
	}
	turnOn := func() {
		t.Helper()
		b := finishBody(g.start("/github/signin/start", own.Token))
		b["refreshToken"] = own.RefreshToken
		expectStatus(t, g.post("/github/signin", own.Token, b), 200)
	}
	github := func() string {
		t.Helper()
		rec := g.signIn()
		expectStatus(t, rec, 200)
		return decode[authResponse](t, rec).RefreshToken
	}
	turnOn()
	theirs := refresh(github(), 200)
	turnOn() // the same GitHub user again ends nothing
	theirs = refresh(theirs, 200)

	g.gh.set("/user", 200, nil, `{"id":3001,"login":"second"}`)
	turnOn()
	refresh(theirs, 401)
	own.RefreshToken = refresh(own.RefreshToken, 200)

	theirs = github()
	rec = g.do("DELETE", "/github/signin", own.Token, map[string]string{"refreshToken": own.RefreshToken, "password": "password1"})
	expectStatus(t, rec, http.StatusNoContent)
	refresh(theirs, 401)
	refresh(own.RefreshToken, 200)
}

// Two tabs make the same account, and an address is used once in any case.
func TestGithubSignUpTwiceAndRegister(t *testing.T) {
	g := newGithubHarness(t)
	a, b := g.start("/auth/github/start", ""), g.start("/auth/github/start", "")
	create := func(s githubSignInStart, ticket string) string {
		t.Helper()
		rec := g.post("/auth/github/create", "", map[string]string{"ticket": ticket, "verifier": s.Verifier})
		expectStatus(t, rec, 200)
		return decode[authResponse](t, rec).User.ID
	}
	ticket := func(s githubSignInStart) string {
		t.Helper()
		return decode[newAccountBody](t, g.post("/auth/github/finish", "", finishBody(s))).NewAccount.Ticket
	}
	ta, tb := ticket(a), ticket(b)
	if one, two := create(a, ta), create(b, tb); one != two {
		t.Fatalf("two accounts: %s %s", one, two)
	}
	expectError(t, g.post("/auth/register", "", map[string]string{"email": "OCTO@octo.dev", "password": "password1"}), 409, "email_already_exists")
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

// Turning sign-in on asks an account with a password for it once, when it
// starts: the state that start issues is the proof, so the second step asks
// for none. A request without a password is answered before anything is
// taken from the login bucket; each password that is checked takes from it;
// the password is never logged.
func TestGithubSignInTurnOnNeedsThePassword(t *testing.T) {
	var buf bytes.Buffer
	g := newGithubHarness(t, func(d *Deps) {
		d.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		d.AuthBurst = 6
	})
	ctx := context.Background()
	uid, tok := g.user("a@x.co")
	const wrong = "not-the-password-51c2" // gitleaks:allow
	for _, c := range []struct {
		body any
		code string
	}{
		{map[string]any{}, "password_required"},
		{map[string]any{"password": ""}, "password_required"},
		{map[string]any{"password": wrong}, "password_wrong"},
	} {
		expectError(t, g.post("/github/signin/start", tok, c.body), 403, c.code)
	}
	expectError(t, g.post("/github/signin/start", tok, map[string]any{"password": 7}), 400, "invalid_request")

	// The second step needs the state and no password; one that an older
	// page still sends is not looked at.
	expectError(t, g.post("/github/signin", tok, map[string]any{"code": ghCode, "state": "made-up", "verifier": "v", "password": ghPassword}), 400, "github_state_invalid")
	g.noGitHubCall()
	if _, err := g.st.GetUserByGithubID(ctx, ghUserID); err == nil {
		t.Fatal("sign-in was turned on without a state")
	}
	b := finishBody(g.start("/github/signin/start", tok))
	if _, has := b["password"]; has {
		t.Fatal("the test sends a password at the second step")
	}
	expectStatus(t, g.post("/github/signin", tok, b), 200)
	if u, err := g.st.GetUserByGithubID(ctx, ghUserID); err != nil || u.ID != uid {
		t.Fatalf("not turned on: %v", err)
	}
	b = finishBody(g.start("/github/signin/start", tok))
	b["password"] = wrong
	expectStatus(t, g.post("/github/signin", tok, b), 200)

	// A request without a password takes nothing from the address's login
	// bucket; a password that is checked does, and a login shares the bucket.
	g2 := newGithubHarness(t, func(d *Deps) { d.AuthBurst = 2 })
	_, tok2 := g2.user("c@x.co")
	from := func(method, path string, tok string, body string) *httptest.ResponseRecorder {
		return g2.doFrom("203.0.113.240:1", method, path, tok, strings.NewReader(body), nil)
	}
	for range 5 {
		expectError(t, from("POST", "/github/signin/start", tok2, `{}`), 403, "password_required")
		expectError(t, from("DELETE", "/github/signin", tok2, `{}`), 403, "password_required")
	}
	expectError(t, from("POST", "/github/signin/start", tok2, `{"password":"`+wrong+`"}`), 403, "password_wrong")
	st := from("POST", "/github/signin/start", tok2, `{"password":"`+ghPassword+`"}`)
	expectStatus(t, st, 200)
	// The second step checks no password, so it takes nothing either.
	fin, err := json.Marshal(finishBody(decode[githubSignInStart](t, st)))
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, from("POST", "/github/signin", tok2, string(fin)), 200)
	rec := from("POST", "/github/signin/start", tok2, `{"password":"`+ghPassword+`"}`)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("third check: %d %s", rec.Code, rec.Body)
	}
	expectStatus(t, from("DELETE", "/github/signin", tok2, `{"password":"`+ghPassword+`"}`), 429)
	expectStatus(t, from("POST", "/auth/login", "", `{"email":"c@x.co","password":"`+ghPassword+`"}`), 429)
	expectError(t, from("POST", "/github/signin/start", tok2, `{}`), 403, "password_required") // still answered

	if logs := buf.String(); strings.Contains(logs, wrong) || strings.Contains(logs, ghPassword) {
		t.Fatalf("a password was logged:\n%s", logs)
	}
}

// An account made through GitHub has no password: GitHub is its only way in,
// so nobody holding its session may give it another GitHub user (the owner
// would be locked out for ever) or turn it off. The same GitHub user again is
// fine.
func TestGithubOnlyAccountKeepsItsGithubUser(t *testing.T) {
	g := newGithubHarness(t, func(d *Deps) { d.AuthBurst = 1 })
	ctx := context.Background()
	rec := g.signUp()
	expectStatus(t, rec, 200)
	made := decode[authResponse](t, rec)
	if s := g.do("GET", "/github/status", made.Token, nil).Body.String(); !strings.Contains(s, `"hasPassword":false`) {
		t.Fatal(s)
	}
	for range 3 { // answered before anything is taken from the login bucket
		for _, body := range []string{`{}`, `{"password":"password1"}`} {
			expectError(t, g.doFrom("203.0.113.241:1", "POST", "/github/signin/start", made.Token, strings.NewReader(body), nil), 409, "github_signin_only")
			expectError(t, g.doFrom("203.0.113.241:1", "DELETE", "/github/signin", made.Token, strings.NewReader(body), nil), 409, "github_signin_only")
		}
	}

	// A state issued while the account still had a password (none can be
	// issued now) does not replace the GitHub user either.
	g = newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	expectStatus(t, g.turnOn(tok), 200)
	same, other := g.start("/github/signin/start", tok), g.start("/github/signin/start", tok)
	if _, err := pool.Exec(ctx, `UPDATE "User" SET "hasPassword" = false WHERE "id" = $1`, uid); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, g.post("/github/signin", tok, finishBody(same)), 200) // the same GitHub user again
	g.gh.set("/user", 200, nil, `{"id":3001,"login":"second"}`)
	expectError(t, g.post("/github/signin", tok, finishBody(other)), 409, "github_signin_only")
	if u, err := g.st.GetUserByGithubID(ctx, ghUserID); err != nil || u.ID != uid {
		t.Fatalf("the GitHub user was replaced: %v", err)
	}
	if _, err := g.st.GetUserByGithubID(ctx, 3001); err == nil {
		t.Fatal("another GitHub user signs in to the account")
	}
}
