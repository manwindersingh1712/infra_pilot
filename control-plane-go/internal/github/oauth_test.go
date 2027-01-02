package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExchangeCode(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/login/oauth/access_token" || r.URL.RawQuery != "" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Accept") != "application/json" || r.Header.Get("User-Agent") != "infrapilot" || r.Header.Get("Authorization") != "" {
			t.Error("wrong headers")
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if got := r.PostForm.Encode(); got != "client_id=Iv1.fake&client_secret="+fakeSecret+"&code="+fakeCode {
			t.Error("wrong form")
		}
		writeJSON(w, 200, `{"access_token":"`+fakeUser+`","expires_in":28800,"refresh_token":"ghr_fakeRefresh","refresh_token_expires_in":15897600,"scope":"","token_type":"bearer"}`) // gitleaks:allow
	})
	tok, err := a.ExchangeCode(context.Background(), "Iv1.fake", fakeSecret, fakeCode, "")
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value() != fakeUser || !tok.ExpiresAt.Equal(testNow.Add(8*time.Hour)) {
		t.Error("wrong token or expiry")
	}
}

// GitHub reports a refused code with status 200 and an error field.
func TestExchangeCodeRefused(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":"bad_verification_code","error_description":"The code ` + fakeCode + ` is wrong"}`: "bad_verification_code",
		`{"error":"incorrect_client_credentials","error_description":"` + fakeSecret + `"}`:          "incorrect_client_credentials",
		`{"error":"` + fakeSecret + `"}`: "unknown",
	} {
		a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, body) })
		_, err := a.ExchangeCode(context.Background(), "Iv1.fake", fakeSecret, fakeCode, "")
		var oe *OAuthError
		if !errors.As(err, &oe) || oe.Code != want {
			t.Errorf("want code %s", want)
		}
		if err != nil {
			assertNone(t, fmt.Sprintf("%v %+v %#v", err, err, err), fakeSecret, fakeCode)
		}
	}
	for _, body := range []string{`{}`, `{"access_token":""}`, `{"access_token":"` + fakeUser + `","token_type":"mac"}`, `access_token=` + fakeUser} {
		a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, body) })
		_, err := a.ExchangeCode(context.Background(), "Iv1.fake", fakeSecret, fakeCode, "")
		if err == nil {
			t.Error("bad answer accepted")
			continue
		}
		assertNone(t, err.Error(), fakeUser, fakeSecret, fakeCode)
	}
	a := fakeApp(t, func(http.ResponseWriter, *http.Request) { t.Error("GitHub was called") })
	if _, err := a.ExchangeCode(context.Background(), "Iv1.fake", fakeSecret, "", ""); err == nil {
		t.Error("empty code accepted")
	}
}

// Review T2-7: a token without an expiry would stay valid at GitHub forever
// (CTO-2 never revokes it), so the App's setting is required.
func TestExchangeCodeRefusesTokenWithoutExpiry(t *testing.T) {
	for _, extra := range []string{``, `,"expires_in":0`, `,"expires_in":-1`, `,"expires_in":null`} {
		a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, `{"access_token":"`+fakeUser+`","token_type":"bearer"`+extra+`}`)
		})
		tok, err := a.ExchangeCode(context.Background(), "Iv1.fake", fakeSecret, fakeCode, "")
		if !errors.Is(err, ErrUserTokenNoExpiry) || tok.Value() != "" {
			t.Errorf("%q: %v", extra, err)
			continue
		}
		if !strings.Contains(err.Error(), "Expire user authorization tokens") {
			t.Errorf("the error does not name the setting: %v", err)
		}
		assertNone(t, err.Error(), fakeUser, fakeSecret, fakeCode)
	}
}

func TestUser(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" || r.Header.Get("Authorization") != "Bearer "+fakeUser {
			t.Errorf("request %s", r.URL.Path)
		}
		writeJSON(w, 200, `{"id":2001,"login":"octo-dev"}`)
	})
	if id, login, err := a.User(context.Background(), NewToken(fakeUser, time.Time{})); err != nil || id != 2001 || login != "octo-dev" {
		t.Fatalf("%d %q %v", id, login, err)
	}
}

// The primary verified address, else the public one; a missing permission (403)
// is not an error, an outage is.
func TestUserEmail(t *testing.T) {
	for _, c := range []struct {
		name, emails, profile, want string
		status                      int
		fails                       bool
	}{
		{name: "primary", status: 200, emails: `[{"email":"a@x.co","verified":true},{"email":"b@x.co","primary":true,"verified":true}]`, want: "b@x.co"},
		{name: "unverified primary", status: 200, emails: `[{"email":"b@x.co","primary":true,"verified":false}]`, profile: `{"email":null}`, want: ""},
		{name: "no permission", status: 403, emails: `{}`, profile: `{"email":"pub@x.co"}`, want: "pub@x.co"},
		{name: "outage", status: 500, emails: `{}`, profile: `{"email":"pub@x.co"}`, fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/user/emails" {
					writeJSON(w, c.status, c.emails)
					return
				}
				writeJSON(w, 200, c.profile)
			})
			got, err := a.UserEmail(context.Background(), NewToken(fakeUser, time.Time{}))
			if got != c.want || (err != nil) != c.fails {
				t.Fatalf("%q %v", got, err)
			}
		})
	}
}

// Only this App's installations count, over every page, each with the account
// as the list describes it.
func TestUserInstallations(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/installations" || r.Header.Get("Authorization") != "Bearer "+fakeUser {
			t.Errorf("request %s", r.URL)
		}
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("Link", `<https://api.github.com/user/installations?page=2>; rel="next"`)
			writeJSON(w, 200, `{"total_count":5,"installations":[
				{"id":77,"app_id":1001,"account":{"id":2001,"login":"octo-dev","type":"User"},"suspended_at":null},
				{"id":5,"app_id":9,"account":{"id":2001,"login":"octo-dev","type":"User"}}]}`)
			return
		}
		writeJSON(w, 200, `{"total_count":5,"installations":[
			{"id":78,"app_id":1001,"account":{"id":3001,"login":"octo-org","type":"Organization"},"suspended_at":"2027-01-01T00:00:00Z"},
			{"id":79,"app_id":1001,"account":{"id":4001,"slug":"big-corp","name":"Big Corp"}},
			{"id":80,"app_id":1001,"account":null}]}`)
	})
	got, err := a.UserInstallations(context.Background(), NewToken(fakeUser, time.Time{}))
	want := []UserInstallation{
		{ID: 77, AccountID: 2001, AccountLogin: "octo-dev", AccountType: "User"},
		{ID: 78, AccountID: 3001, AccountLogin: "octo-org", AccountType: "Organization", Suspended: true},
		{ID: 79, AccountID: 4001, AccountLogin: "big-corp"}, // an enterprise: a slug and no type
		{ID: 80},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
}

// Only an active administrator of this very organisation counts.
func TestOrgAdmin(t *testing.T) {
	body := func(state, role string, id int) string {
		return fmt.Sprintf(`{"state":%q,"role":%q,"organization":{"id":%d,"login":"octo-org"}}`, state, role, id)
	}
	for name, c := range map[string]struct {
		status int
		header string
		body   string
		want   bool
		err    error
	}{
		"admin":                 {200, "", body("active", "admin", 3001), true, nil},
		"member":                {200, "", body("active", "member", 3001), false, nil},
		"billing manager":       {200, "", body("active", "billing_manager", 3001), false, nil},
		"invited admin":         {200, "", body("pending", "admin", 3001), false, nil},
		"login changed hands":   {200, "", body("active", "admin", 3002), false, nil},
		"empty answer":          {200, "", `{}`, false, nil},
		"not affiliated":        {404, "", `{"message":"Not Found"}`, false, nil},
		"permission is missing": {403, "", `{"message":"Resource not accessible by integration"}`, false, ErrOrgUnreadable},
		"rate limited":          {403, "0", `{"message":"API rate limit exceeded"}`, false, ErrUnavailable},
		"outage":                {502, "", ``, false, ErrUnavailable},
	} {
		a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/user/memberships/orgs/octo-org" || r.Header.Get("Authorization") != "Bearer "+fakeUser {
				t.Errorf("%s: request %s %s", name, r.Method, r.URL)
			}
			if c.header != "" {
				w.Header().Set("X-RateLimit-Remaining", c.header)
			}
			writeJSON(w, c.status, c.body)
		})
		got, err := a.OrgAdmin(context.Background(), NewToken(fakeUser, time.Time{}), "octo-org", 3001)
		if got != c.want || !errors.Is(err, c.err) || c.err == nil && err != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	a := fakeApp(t, func(http.ResponseWriter, *http.Request) { t.Error("GitHub was called") })
	for _, login := range []string{"", "..", "a/b", "a?b", "a%2fb", "a\n"} {
		if got, err := a.OrgAdmin(context.Background(), NewToken(fakeUser, time.Time{}), login, 3001); got || err != nil {
			t.Errorf("login %q: %v %v", login, got, err)
		}
	}
}

func TestStateRoundTripExpiryTamper(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	const user, nonce = "cmabc123user", "N0nce_value-43chars"
	s := NewState(key, user, nonce, testNow)
	u, n, err := ParseState(key, s, testNow.Add(10*time.Minute-time.Second))
	if err != nil || u != user || n != nonce {
		t.Fatalf("round trip: %q %q %v", u, n, err)
	}
	if strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.") != "" {
		t.Errorf("state needs URL escaping: %q", s)
	}
	if _, _, err := ParseState(key, s, testNow.Add(10*time.Minute)); !errors.Is(err, ErrStateInvalid) {
		t.Errorf("expired: %v", err)
	}
	for i := range s {
		b := []byte(s)
		b[i] ^= 1
		if _, _, err := ParseState(key, string(b), testNow); !errors.Is(err, ErrStateInvalid) {
			t.Errorf("byte %d changed: %v", i, err)
		}
	}
	p := strings.Split(s, ".")
	for name, bad := range map[string]string{
		"empty": "", "no mac": strings.Join(p[:4], "."), "empty mac": strings.Join(p[:4], ".") + ".",
		"extra part": s + ".x", "newline": s + "\n",
		"dot in user":  NewState(key, "a.b", nonce, testNow),
		"empty user":   NewState(key, "", nonce, testNow),
		"empty nonce":  NewState(key, user, "", testNow),
		"wrong key":    NewState(bytes.Repeat([]byte{8}, 32), user, nonce, testNow),
		"moved border": "v1." + user + "." + nonce + p[3] + "..",
	} {
		if _, _, err := ParseState(key, bad, testNow); !errors.Is(err, ErrStateInvalid) {
			t.Errorf("%s: %v", name, err)
		} else if bad != "" && strings.Contains(err.Error(), nonce) {
			t.Errorf("%s: the error holds the state", name)
		}
	}
	for _, short := range [][]byte{nil, {}, key[:31]} {
		if _, _, err := ParseState(short, NewState(short, user, nonce, testNow), testNow); !errors.Is(err, ErrStateInvalid) {
			t.Errorf("a %d-byte key was accepted", len(short))
		}
	}
}
