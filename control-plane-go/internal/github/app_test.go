package github

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// testKey is generated once per run; no PEM is ever committed.
var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

var testNow = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

const (
	fakeToken  = "ghs_fakeInstallationTokenValue0001" // gitleaks:allow
	fakeUser   = "ghu_fakeUserTokenValue0001"         // gitleaks:allow
	fakeSecret = "fake-client-secret-value-0001"      // gitleaks:allow
	fakeCode   = "fakeoauthcode0001"                  // gitleaks:allow
)

// fakeApp is an App whose API and OAuth endpoint are the given handler.
func fakeApp(t *testing.T, h http.HandlerFunc) *App {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &App{ID: 1001, Key: testKey(), BaseURL: srv.URL, OAuthURL: srv.URL + "/login/oauth/access_token",
		HTTP: srv.Client(), Now: func() time.Time { return testNow }}
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func tokenJSON(value string, exp time.Time) string {
	return fmt.Sprintf(`{"token":%q,"expires_at":%q,"permissions":{"contents":"read","metadata":"read"}}`, value, exp.Format(time.RFC3339))
}

func TestJWTClaims(t *testing.T) {
	a := &App{ID: 1001, Key: testKey(), Now: func() time.Time { return testNow }}
	s, err := a.JWT()
	if err != nil {
		t.Fatal(err)
	}
	var claims jwt.RegisteredClaims
	tok, err := jwt.ParseWithClaims(s, &claims, func(*jwt.Token) (any, error) { return &testKey().PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithTimeFunc(func() time.Time { return testNow }))
	if err != nil || !tok.Valid {
		t.Fatalf("JWT does not verify: %v", err)
	}
	if got, want := claims.IssuedAt.Time, testNow.Add(-60*time.Second); !got.Equal(want) {
		t.Errorf("iat = %s, want %s", got, want)
	}
	if got, want := claims.ExpiresAt.Time, testNow.Add(9*time.Minute); !got.Equal(want) {
		t.Errorf("exp = %s, want %s", got, want)
	}
	if claims.Issuer != "1001" {
		t.Errorf("iss = %q", claims.Issuer)
	}
	if _, err := (&App{ID: 1001}).JWT(); err == nil {
		t.Error("JWT without a key succeeded")
	}
}

func TestInstallationTokenBodyNarrowed(t *testing.T) {
	cases := []struct {
		name     string
		ids      []int64
		readOnly bool
		want     string
	}{
		{"one repo, read only", []int64{42}, true, `{"repository_ids":[42],"permissions":{"contents":"read"}}`},
		{"whole installation, read only", nil, true, `{"permissions":{"contents":"read"}}`},
		{"one repo, app permissions", []int64{42}, false, `{"repository_ids":[42]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var a *App
			a = fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/app/installations/77/access_tokens" {
					t.Errorf("request %s %s", r.Method, r.URL.Path)
				}
				body, _ := io.ReadAll(r.Body)
				if string(body) != tc.want {
					t.Errorf("body = %s, want %s", body, tc.want)
				}
				want, err := a.JWT()
				if err != nil || r.Header.Get("Authorization") != "Bearer "+want {
					t.Errorf("Authorization is not the App JWT (%v)", err)
				}
				for k, v := range map[string]string{"User-Agent": "infrapilot", "Accept": "application/vnd.github+json",
					"X-Github-Api-Version": "2022-11-28", "Content-Type": "application/json"} {
					if got := r.Header.Get(k); got != v {
						t.Errorf("%s = %q, want %q", k, got, v)
					}
				}
				writeJSON(w, 201, tokenJSON(fakeToken, testNow.Add(time.Hour)))
			})
			tok, err := a.InstallationToken(context.Background(), 77, tc.ids, tc.readOnly)
			if err != nil {
				t.Fatal(err)
			}
			if tok.Value() != fakeToken || !tok.ExpiresAt.Equal(testNow.Add(time.Hour)) {
				t.Error("wrong token or expiry")
			}
		})
	}
}

// An empty but non-nil list means "narrowed to nothing": sending it would
// give a token for every repo of the installation.
func TestInstallationTokenRefusesBadIDs(t *testing.T) {
	a := fakeApp(t, func(http.ResponseWriter, *http.Request) { t.Error("GitHub was called") })
	for name, call := range map[string]func() (Token, error){
		"installation 0": func() (Token, error) { return a.InstallationToken(context.Background(), 0, []int64{1}, true) },
		"repo 0":         func() (Token, error) { return a.InstallationToken(context.Background(), 77, []int64{0}, true) },
		"501 repos": func() (Token, error) {
			ids := make([]int64, 501)
			for i := range ids {
				ids[i] = int64(i + 1)
			}
			return a.InstallationToken(context.Background(), 77, ids, true)
		},
		"empty list": func() (Token, error) { return a.InstallationToken(context.Background(), 77, []int64{}, true) },
	} {
		if _, err := call(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestInstallationTokenRefusesBadAnswer(t *testing.T) {
	for name, body := range map[string]string{
		"empty":      `{}`,
		"no expiry":  `{"token":"ghs_abc"}`,
		"line break": tokenJSON("ghs_a\r\nX-Evil: 1", testNow.Add(time.Hour)),
		"not json":   `ghs_notjson`,
	} {
		a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 201, body) })
		tok, err := a.InstallationToken(context.Background(), 77, []int64{42}, true)
		if err == nil || tok.Value() != "" {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "ghs_") {
			t.Errorf("%s: error holds the token: %v", name, err)
		}
	}
}

func TestRevokeToken(t *testing.T) {
	var calls int
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "DELETE" || r.URL.Path != "/installation/token" || r.Header.Get("Authorization") != "Bearer "+fakeToken {
			t.Errorf("bad revoke request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(204)
	})
	if err := a.RevokeToken(context.Background(), NewToken(fakeToken, time.Time{})); err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeToken(context.Background(), Token{}); err == nil {
		t.Error("revoking an empty token succeeded")
	}
	if calls != 1 {
		t.Errorf("calls = %d", calls)
	}
}

func TestInstallation(t *testing.T) {
	suspended := "null"
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/app/installations/77" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		writeJSON(w, 200, `{"id":77,"account":{"login":"octo-org","type":"Organization"},"suspended_at":`+suspended+`}`)
	})
	got, err := a.Installation(context.Background(), 77)
	if want := (InstallationInfo{ID: 77, AccountLogin: "octo-org", AccountType: "Organization"}); err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := a.Installation(context.Background(), 0); err == nil {
		t.Error("installation 0 accepted")
	}
	other := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, `{"id":78}`) })
	if _, err := other.Installation(context.Background(), 77); err == nil {
		t.Error("another installation's answer accepted")
	}
	suspended = `"2027-01-01T00:00:00Z"`
	if got, err = a.Installation(context.Background(), 77); err != nil || !got.Suspended {
		t.Fatalf("suspended: got %+v, %v", got, err)
	}
}

func TestTokenNeverFormats(t *testing.T) {
	tok := NewToken(fakeToken, testNow)
	type holder struct {
		T Token
		P *Token
	}
	// fmt cannot call methods on unexported fields, so Format does not help there.
	type hidden struct {
		t  Token
		p  *Token
		s  []Token
		m  map[string]Token
		in struct{ t Token }
		a  any
	}
	h := holder{tok, &tok}
	hid := hidden{t: tok, p: &tok, s: []Token{tok}, m: map[string]Token{"k": tok}, a: tok}
	hid.in.t = tok
	var buf bytes.Buffer
	for _, v := range []any{tok, &tok, h, &h, hid, &hid, []hidden{hid}, []Token{tok}, []*Token{&tok}, map[string]Token{"k": tok}, [1]any{hid}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "% x", "%X", "%d", "%t", "%p", "%T", "%c", "%U", "%e", "%z"} {
			fmt.Fprintf(&buf, verb+"\n", v)
		}
		for _, l := range []*slog.Logger{slog.New(slog.NewJSONHandler(&buf, nil)), slog.New(slog.NewTextHandler(&buf, nil))} {
			l.Info("token", "v", v)
			l.With("v", v).WithGroup("g").Info("token", slog.Group("h", "v", v), "err", fmt.Errorf("x: %v", v))
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
	}
	fmt.Fprintln(&buf, tok)
	assertNone(t, buf.String(), fakeToken)
	if !strings.Contains(buf.String(), "[REDACTED]") {
		t.Error("no [REDACTED] in the output")
	}
}

// assertNone fails when out holds a secret, plain or as %x would print it. It
// does not print out, so a failing test does not leak either.
func assertNone(t *testing.T, out string, secrets ...string) {
	t.Helper()
	for i, s := range secrets {
		x := hex.EncodeToString([]byte(s))
		if strings.Contains(out, s) || strings.Contains(strings.ToLower(strings.ReplaceAll(out, " ", "")), x) {
			t.Errorf("output holds secret %d", i)
		}
	}
}

func TestAppNeverFormatsKey(t *testing.T) {
	a := App{ID: 1001, Key: testKey()}
	c := NewTokenCache(&a)
	c.entry(77).tok = NewToken(fakeToken, time.Time{})
	var buf bytes.Buffer
	for _, v := range []any{a, &a, struct{ A App }{a}, c} {
		fmt.Fprintf(&buf, "%v %+v %#v %s %d\n", v, v, v, v, v)
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("app", "v", v)
		slog.New(slog.NewTextHandler(&buf, nil)).Info("app", "v", v)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	buf.Write(b)
	assertNone(t, buf.String(), fakeToken, testKey().D.String(), testKey().D.Text(16), testKey().Primes[0].String())
}

func pemOf(t *testing.T, typ string, k any) []byte {
	t.Helper()
	var der []byte
	switch typ {
	case "RSA PRIVATE KEY":
		der = x509.MarshalPKCS1PrivateKey(k.(*rsa.PrivateKey))
	default:
		var err error
		if der, err = x509.MarshalPKCS8PrivateKey(k); err != nil {
			t.Fatal(err)
		}
	}
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

func TestParsePrivateKey(t *testing.T) {
	for _, typ := range []string{"RSA PRIVATE KEY", "PRIVATE KEY"} {
		k, err := ParsePrivateKey(pemOf(t, typ, testKey()))
		if err != nil || !k.Equal(testKey()) {
			t.Errorf("%s: %v", typ, err)
		}
	}
	t.Setenv("GODEBUG", "rsa1024min=0")
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	good := pemOf(t, "RSA PRIVATE KEY", testKey())
	for name, in := range map[string][]byte{
		"1024 bits": pemOf(t, "RSA PRIVATE KEY", small),
		"empty":     nil,
		"not pem":   []byte("hello"),
		"truncated": good[:len(good)/2],
		"bad der":   pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("nope")}),
		"public":    pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("nope")}),
		"encrypted": pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: []byte("x")}),
	} {
		if _, err := ParsePrivateKey(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestKeyFingerprint(t *testing.T) {
	der, err := x509.MarshalPKIXPublicKey(&testKey().PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	if got, want := KeyFingerprint(testKey()), hex.EncodeToString(sum[:])[:12]; got != want {
		t.Errorf("fingerprint %q, want %q", got, want)
	}
}

func TestTokenCache(t *testing.T) {
	now := testNow
	var mints atomic.Int32
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"permissions":{"contents":"read"}}` {
			t.Errorf("body = %s", body)
		}
		n := mints.Add(1)
		writeJSON(w, 201, tokenJSON(fmt.Sprintf("%s-%d", fakeToken, n), testNow.Add(time.Hour)))
	})
	a.Now = func() time.Time { return now }
	c := NewTokenCache(a)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if tok, err := c.Get(context.Background(), 77); err != nil || tok.Value() != fakeToken+"-1" {
				t.Errorf("concurrent Get: %v", err)
			}
		})
	}
	wg.Wait()
	now = testNow.Add(49 * time.Minute)
	if tok, err := c.Get(context.Background(), 77); err != nil || tok.Value() != fakeToken+"-1" {
		t.Errorf("before the refresh point: %v", err)
	}
	now = testNow.Add(50 * time.Minute)
	if tok, err := c.Get(context.Background(), 77); err != nil || tok.Value() != fakeToken+"-2" {
		t.Errorf("10 minutes before expiry the token was not refreshed: %v", err)
	}
	if _, err := c.Get(context.Background(), 78); err != nil || mints.Load() != 3 {
		t.Errorf("another installation must mint its own: mints = %d, %v", mints.Load(), err)
	}
}

func TestTokenCacheDoesNotCacheErrors(t *testing.T) {
	var n atomic.Int32
	a := fakeApp(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(500)
			return
		}
		writeJSON(w, 201, tokenJSON(fakeToken, testNow.Add(time.Hour)))
	})
	c := NewTokenCache(a)
	if _, err := c.Get(context.Background(), 77); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if tok, err := c.Get(context.Background(), 77); err != nil || tok.Value() != fakeToken {
		t.Fatalf("after a failure: %v", err)
	}
}

// perInstallation is a fake GitHub whose tokens name the installation in the
// request path and the mint's number.
func perInstallation(t *testing.T, mints *atomic.Int32, before func(n int32)) *App {
	return fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		n := mints.Add(1)
		if before != nil {
			before(n)
		}
		id := strings.Split(r.URL.Path, "/")[3]
		writeJSON(w, 201, tokenJSON(fmt.Sprintf("ghs_i%s-m%d", id, n), testNow.Add(time.Hour)))
	})
}

func mustGet(t *testing.T, c *TokenCache, id int64, want string) Token {
	t.Helper()
	tok, err := c.Get(context.Background(), id)
	if err != nil || tok.Value() != want {
		t.Errorf("Get(%d) = %q, %v; want %q", id, tok.Value(), err, want)
	}
	return tok
}

// Review T2-1: installations never share a token.
func TestTokenCacheKeepsInstallationsApart(t *testing.T) {
	var mints atomic.Int32
	c := NewTokenCache(perInstallation(t, &mints, nil))
	mustGet(t, c, 77, "ghs_i77-m1")
	mustGet(t, c, 78, "ghs_i78-m2")
	mustGet(t, c, 77, "ghs_i77-m1")
	mustGet(t, c, 78, "ghs_i78-m2")
	if mints.Load() != 2 {
		t.Errorf("mints = %d, want 2", mints.Load())
	}
}

// Review T2-2: a rejected token is dropped once; a late caller holding the
// old one does not drop its replacement.
func TestTokenCacheInvalidateToken(t *testing.T) {
	var mints atomic.Int32
	c := NewTokenCache(perInstallation(t, &mints, nil))
	dead := mustGet(t, c, 77, "ghs_i77-m1")
	mustGet(t, c, 78, "ghs_i78-m2")
	c.InvalidateToken(78, dead) // another installation's token: no effect
	mustGet(t, c, 78, "ghs_i78-m2")
	c.InvalidateToken(77, dead)
	mustGet(t, c, 77, "ghs_i77-m3")
	c.InvalidateToken(77, dead)
	mustGet(t, c, 77, "ghs_i77-m3")
	mustGet(t, c, 78, "ghs_i78-m2")
	c.InvalidateToken(99, dead) // unknown installation
}

func TestTokenCacheInvalidate(t *testing.T) {
	var mints atomic.Int32
	c := NewTokenCache(perInstallation(t, &mints, nil))
	mustGet(t, c, 77, "ghs_i77-m1")
	mustGet(t, c, 78, "ghs_i78-m2")
	c.Invalidate(77)
	c.Invalidate(99)
	mustGet(t, c, 77, "ghs_i77-m3")
	mustGet(t, c, 78, "ghs_i78-m2")
}

// A mint in flight when Invalidate runs may predate the change on GitHub: it
// is not cached, callers waiting for it mint again, and Invalidate (called by
// a webhook) does not wait for it.
func TestTokenCacheInvalidateDuringMint(t *testing.T) {
	var mints atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	c := NewTokenCache(perInstallation(t, &mints, func(n int32) {
		if n == 1 {
			close(started)
			<-release
		}
	}))
	first := make(chan string, 1)
	go func() {
		tok, err := c.Get(context.Background(), 77)
		if err != nil {
			t.Error(err)
		}
		first <- tok.Value()
	}()
	<-started
	old := c.entry(77)
	waiter := make(chan string, 1)
	waiting := make(chan struct{})
	go func() {
		close(waiting)
		tok, err := c.Get(context.Background(), 77)
		if err != nil {
			t.Error(err)
		}
		waiter <- tok.Value()
	}()
	<-waiting
	time.Sleep(20 * time.Millisecond) // let the waiter block on the first mint
	done := make(chan struct{})
	go func() { c.Invalidate(77); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("Invalidate waits for the mint")
	}
	if c.entry(77) == old {
		t.Error("the entry of the running mint is still current")
	}
	close(release)
	if got := <-first; got != "ghs_i77-m1" {
		t.Errorf("the minting caller got %q", got)
	}
	if got := <-waiter; got != "ghs_i77-m2" {
		t.Errorf("the waiting caller got %q, want a new mint", got)
	}
	mustGet(t, c, 77, "ghs_i77-m2")
}

// InvalidateToken of the previous token does not discard a running mint.
func TestTokenCacheInvalidateTokenDuringMint(t *testing.T) {
	var mints atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	c := NewTokenCache(perInstallation(t, &mints, func(n int32) {
		if n == 2 {
			close(started)
			<-release
		}
	}))
	dead := mustGet(t, c, 77, "ghs_i77-m1")
	c.InvalidateToken(77, dead)
	done := make(chan struct{})
	go func() { mustGet(t, c, 77, "ghs_i77-m2"); close(done) }()
	<-started
	c.InvalidateToken(77, dead)
	close(release)
	<-done
	mustGet(t, c, 77, "ghs_i77-m2")
}

func TestTokenCacheConcurrentInvalidate(t *testing.T) {
	var mints atomic.Int32
	c := NewTokenCache(perInstallation(t, &mints, nil))
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			tok, err := c.Get(context.Background(), 77)
			if err != nil || !strings.HasPrefix(tok.Value(), "ghs_i77-") {
				t.Errorf("Get: %v", err)
			}
			if i%2 == 0 {
				c.InvalidateToken(77, tok)
			} else {
				c.Invalidate(77)
			}
		})
	}
	wg.Wait()
}
