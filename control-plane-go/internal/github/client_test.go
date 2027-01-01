package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// calls lists every GitHub call, to check the error rules on all of them.
func calls(a *App) map[string]func(context.Context) error {
	tok, user := NewToken(fakeToken, time.Time{}), NewToken(fakeUser, time.Time{})
	return map[string]func(context.Context) error{
		"create installation token": func(ctx context.Context) error {
			_, err := a.InstallationToken(ctx, 77, []int64{42}, true)
			return err
		},
		"revoke installation token": func(ctx context.Context) error { return a.RevokeToken(ctx, tok) },
		"get installation":          func(ctx context.Context) error { _, err := a.Installation(ctx, 77); return err },
		"list repositories":         func(ctx context.Context) error { _, _, err := a.ListRepos(ctx, tok, 1); return err },
		"get repository":            func(ctx context.Context) error { _, err := a.Repo(ctx, tok, 42); return err },
		"list branches":             func(ctx context.Context) error { _, _, err := a.ListBranches(ctx, tok, "o/r", 1); return err },
		"get user":                  func(ctx context.Context) error { _, _, err := a.User(ctx, user); return err },
		"list user installations":   func(ctx context.Context) error { _, err := a.UserInstallations(ctx, user); return err },
		"exchange code": func(ctx context.Context) error {
			_, err := a.ExchangeCode(ctx, "Iv1.fake", fakeSecret, fakeCode)
			return err
		},
	}
}

func TestErrorsMapping(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		header     map[string]string
		body       string
		want       error
		retryAfter time.Duration
	}{
		{name: "401", status: 401, want: ErrAccessRevoked},
		{name: "403", status: 403, want: ErrAccessRevoked},
		{name: "403 suspended", status: 403, body: "This installation has been suspended", want: ErrAccessRevoked},
		{name: "404", status: 404, want: ErrAccessRevoked},
		{name: "500", status: 500, want: ErrUnavailable},
		{name: "503", status: 503, header: map[string]string{"Retry-After": "7"}, want: ErrUnavailable, retryAfter: 7 * time.Second},
		{name: "429 Retry-After", status: 429, header: map[string]string{"Retry-After": "30"}, want: ErrUnavailable, retryAfter: 30 * time.Second},
		{name: "429 bare", status: 429, want: ErrUnavailable, retryAfter: time.Minute},
		{name: "403 secondary limit by header", status: 403, header: map[string]string{"Retry-After": "90"}, want: ErrUnavailable, retryAfter: 90 * time.Second},
		{name: "403 secondary limit by message", status: 403, body: "You have exceeded a secondary rate limit.", want: ErrUnavailable, retryAfter: time.Minute},
		{name: "403 primary limit", status: 403, header: map[string]string{"X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset": strconv.FormatInt(testNow.Add(5*time.Minute).Unix(), 10)}, want: ErrUnavailable, retryAfter: 5 * time.Minute},
		{name: "429 absurd Retry-After", status: 429, header: map[string]string{"Retry-After": "99999999999"}, want: ErrUnavailable, retryAfter: time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sent string
			a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
				// The answer echoes everything the request carried.
				b, _ := io.ReadAll(r.Body)
				sent = r.Header.Get("Authorization")
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.Header().Set("X-Echo", sent)
				writeJSON(w, tc.status, fmt.Sprintf(`{"message":%q,"auth":%q,"body":%q}`, tc.body, sent, b))
			})
			for op, call := range calls(a) {
				err := call(context.Background())
				if tc.status == 401 && (op == "create installation token" || op == "get installation") {
					// Signed with the App JWT: the server's setup is wrong.
					if !errors.Is(err, ErrAppAuth) {
						t.Errorf("%s: %v, want ErrAppAuth", op, err)
					}
				} else if op == "exchange code" && errors.Is(tc.want, ErrAccessRevoked) {
					var oe *OAuthError
					if !errors.As(err, &oe) {
						t.Errorf("%s: %v", op, err)
					}
				} else if !errors.Is(err, tc.want) {
					t.Errorf("%s: %v, want %v", op, err, tc.want)
				}
				if err == nil {
					continue
				}
				matches := 0
				for _, s := range []error{ErrAccessRevoked, ErrUnavailable, ErrAppAuth} {
					if errors.Is(err, s) {
						matches++
					}
				}
				if matches > 1 {
					t.Errorf("%s: matches %d sentinels", op, matches)
				}
				if ue := (*UnavailableError)(nil); errors.As(err, &ue) && ue.RetryAfter != tc.retryAfter {
					t.Errorf("%s: RetryAfter = %s, want %s", op, ue.RetryAfter, tc.retryAfter)
				}
				text := fmt.Sprintf("%v %+v %#v", err, err, err)
				if !strings.Contains(text, op) || !strings.Contains(text, strconv.Itoa(tc.status)) {
					t.Errorf("error does not name the call and status: %q", err)
				}
				assertNone(t, text, fakeToken, fakeUser, fakeSecret, fakeCode, "message", "Bearer")
				if jwt := strings.TrimPrefix(sent, "Bearer "); jwt != "" {
					assertNone(t, text, jwt)
				}
			}
		})
	}
}

// GitHub answers 422 when a requested repository is not (or no longer) part of
// the installation: the deselected-repo case. Only the token call maps it.
func TestToken422IsAccessRevoked(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 422, `{"message":"x"}`) })
	if _, err := a.InstallationToken(context.Background(), 77, []int64{42}, true); !errors.Is(err, ErrAccessRevoked) {
		t.Errorf("token: %v", err)
	}
	_, _, err := a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), 1)
	if err == nil || errors.Is(err, ErrAccessRevoked) || errors.Is(err, ErrUnavailable) {
		t.Errorf("list: %v", err)
	}
}

func TestTimeoutAndNetworkAreUnavailable(t *testing.T) {
	release := make(chan struct{})
	a := fakeApp(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	a.HTTP = &http.Client{Timeout: 30 * time.Millisecond}
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	dead := &App{ID: 1, Key: testKey(), BaseURL: down.URL, OAuthURL: down.URL}
	for _, app := range []*App{a, dead} {
		for op, call := range calls(app) {
			err := call(context.Background())
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("%s: %v", op, err)
				continue
			}
			assertNone(t, err.Error(), fakeToken, fakeUser, fakeSecret, fakeCode, "Bearer", "http://", "/installation", "/repos", "/user")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Repo(ctx, NewToken(fakeToken, time.Time{}), 42); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnavailable) {
		t.Errorf("caller cancel: %v", err)
	}
}

func TestDefaults(t *testing.T) {
	a := &App{}
	if a.base() != "https://api.github.com" || a.oauthURL() != "https://github.com/login/oauth/access_token" {
		t.Errorf("defaults: %s %s", a.base(), a.oauthURL())
	}
	if c := a.client(); c.Timeout != 10*time.Second {
		t.Errorf("timeout = %s", c.Timeout)
	}
	a.HTTP = &http.Client{Timeout: time.Minute}
	if c := a.client(); c.Timeout != 10*time.Second || a.HTTP.CheckRedirect != nil {
		t.Errorf("timeout not capped, or the caller's client was changed")
	}
}

// A renamed repository answers 301 on the same host: followed for reads. A
// redirect to another host, or of a write, is not followed: the request
// carries credentials.
func TestRedirects(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("another host was contacted") }))
	defer evil.Close()
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/old/branches":
			http.Redirect(w, r, "/repositories/42/branches", http.StatusMovedPermanently)
		case "/repositories/42/branches":
			if r.Header.Get("Authorization") != "Bearer "+fakeToken {
				t.Error("no token after the same-host redirect")
			}
			writeJSON(w, 200, `[{"name":"main"}]`)
		default:
			http.Redirect(w, r, evil.URL+"/x", http.StatusTemporaryRedirect)
		}
	})
	got, _, err := a.ListBranches(context.Background(), NewToken(fakeToken, time.Time{}), "o/old", 1)
	if err != nil || len(got) != 1 || got[0] != "main" {
		t.Errorf("renamed repo: %v, %v", got, err)
	}
	for op, call := range calls(a) {
		if err := call(context.Background()); err == nil {
			t.Errorf("%s: followed or ignored a redirect to another host", op)
		}
	}
}

// Review T2-5: each rule of the redirect policy on its own. The first row is
// the important one: the same host over http would get the token in clear.
func TestRedirectPolicy(t *testing.T) {
	req := func(method, u string) *http.Request {
		r, err := http.NewRequest(method, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	const from = "https://api.github.com/repos/o/r/branches"
	cases := []struct {
		name, method, to string
		hops             int
		follow           bool
	}{
		{"https to http, same host", "GET", "http://api.github.com/repositories/42/branches", 1, false},
		{"same host", "GET", "https://api.github.com/repositories/42/branches", 1, true},
		{"third hop", "GET", "https://api.github.com/x", 3, true},
		{"fourth hop", "GET", "https://api.github.com/x", 4, false},
		{"other port", "GET", "https://api.github.com:8443/x", 1, false},
		{"other host", "GET", "https://github.com/x", 1, false},
		{"subdomain", "GET", "https://x.api.github.com/x", 1, false},
		{"POST, same host", "POST", "https://api.github.com/x", 1, false},
		{"DELETE, same host", "DELETE", "https://api.github.com/x", 1, false},
	}
	check := (&App{}).client().CheckRedirect
	for _, tc := range cases {
		via := make([]*http.Request, tc.hops)
		for i := range via {
			via[i] = req(tc.method, from)
		}
		// Go turns a POST into a GET on 301: the first request counts.
		err := check(req("GET", tc.to), via)
		if tc.follow && err != nil || !tc.follow && !errors.Is(err, http.ErrUseLastResponse) {
			t.Errorf("%s: %v, follow = %v", tc.name, err, tc.follow)
		}
	}
}

func repoJSON(id int) string {
	return fmt.Sprintf(`{"id":%d,"full_name":"octo-dev/r%d","html_url":"https://github.com/octo-dev/r%d","clone_url":"https://github.com/octo-dev/r%d.git","default_branch":"main","private":true,"pushed_at":"2026-12-31T10:00:00Z"}`, id, id, id, id)
}

func TestListReposPagesAndCaps(t *testing.T) {
	requests := 0
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		page := r.URL.Query().Get("page")
		if r.URL.Path != "/installation/repositories" || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("request %s", r.URL)
		}
		// GitHub always has one more page.
		w.Header().Set("Link", `<https://api.github.com/installation/repositories?page=1>; rel="prev", <https://api.github.com/installation/repositories?page=99>; rel="next"`)
		n, _ := strconv.Atoi(page)
		writeJSON(w, 200, `{"total_count":5000,"repositories":[`+repoJSON(n)+`]}`)
	})
	var ids []int64
	page, more := 1, true
	for more {
		var repos []Repo
		var err error
		repos, more, err = a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), page)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range repos {
			ids = append(ids, r.ID)
		}
		page++
	}
	if len(ids) != 10 || requests != 10 {
		t.Errorf("read %d pages in %d requests, want 10", len(ids), requests)
	}
	if repos, more, err := a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), 11); err != nil || more || len(repos) != 0 || requests != 10 {
		t.Errorf("page 11: %v %v %v", repos, more, err)
	}
	if _, _, err := a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), 0); err == nil {
		t.Error("page 0 accepted")
	}
}

func TestListReposDecodes(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{"repositories":[`+repoJSON(42)+`,{"id":43,"full_name":"octo-dev/empty","pushed_at":null}]}`)
	})
	repos, more, err := a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), 1)
	if err != nil || more || len(repos) != 2 {
		t.Fatalf("%v %v %v", repos, more, err)
	}
	want := Repo{ID: 42, FullName: "octo-dev/r42", HTMLURL: "https://github.com/octo-dev/r42", CloneURL: "https://github.com/octo-dev/r42.git",
		DefaultBranch: "main", Private: true, PushedAt: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}
	if repos[0] != want {
		t.Errorf("got %+v", repos[0])
	}
	if !repos[1].PushedAt.IsZero() {
		t.Errorf("null pushed_at = %s", repos[1].PushedAt)
	}
}

func TestBodyOverOneMiB(t *testing.T) {
	size := 0
	a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) {
		const head, tail = `{"repositories":[],"pad":"`, `"}`
		_, _ = io.WriteString(w, head+strings.Repeat("a", size-len(head)-len(tail))+tail)
	})
	size = 1 << 20
	if _, _, err := a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), 1); err != nil {
		t.Errorf("exactly 1 MiB: %v", err)
	}
	size++
	if _, _, err := a.ListRepos(context.Background(), NewToken(fakeToken, time.Time{}), 1); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("over 1 MiB: %v", err)
	}
}

func TestRepo(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/repositories/42" || r.Header.Get("Authorization") != "Bearer "+fakeToken {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		writeJSON(w, 200, repoJSON(42))
	})
	r, err := a.Repo(context.Background(), NewToken(fakeToken, time.Time{}), 42)
	if err != nil || r.ID != 42 || r.FullName != "octo-dev/r42" {
		t.Fatalf("%+v, %v", r, err)
	}
	other := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, repoJSON(43)) })
	if _, err := other.Repo(context.Background(), NewToken(fakeToken, time.Time{}), 42); err == nil {
		t.Error("another repository's answer accepted")
	}
	if _, err := a.Repo(context.Background(), NewToken(fakeToken, time.Time{}), 0); err == nil {
		t.Error("repo 0 accepted")
	}
}

func TestListBranches(t *testing.T) {
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/octo-dev/hello.world/branches" || r.URL.RawQuery != "page=2&per_page=100" {
			t.Errorf("request %s", r.URL)
		}
		w.Header().Set("Link", `<https://api.github.com/x?page=3>; rel="next"`)
		writeJSON(w, 200, `[{"name":"main"},{"name":"feat/x"}]`)
	})
	got, more, err := a.ListBranches(context.Background(), NewToken(fakeToken, time.Time{}), "octo-dev/hello.world", 2)
	if err != nil || !more || strings.Join(got, ",") != "main,feat/x" {
		t.Fatalf("%v %v %v", got, more, err)
	}
	b := fakeApp(t, func(http.ResponseWriter, *http.Request) { t.Error("GitHub was called") })
	for _, name := range []string{"", "o", "o/", "/r", "o/r/x", "o/..", "../r", "o/.", "o/r?x=1", "o/r#", "o/%2e%2e", "o/r\n"} {
		if _, _, err := b.ListBranches(context.Background(), NewToken(fakeToken, time.Time{}), name, 1); err == nil {
			t.Errorf("full name %q accepted", name)
		}
	}
}
