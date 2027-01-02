package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/auth"
	"infrapilot/internal/metrics"
)

func TestCORSAllowsListedOriginOnly(t *testing.T) {
	h := withCORS([]string{"http://localhost:5173"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))

	pre := httptest.NewRequest(http.MethodOptions, "/projects", nil)
	pre.Header.Set("Origin", "http://localhost:5173")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, pre)
	hd := rec.Header()
	if rec.Code != http.StatusNoContent || hd.Get("Access-Control-Allow-Origin") != "http://localhost:5173" ||
		!strings.Contains(hd.Get("Access-Control-Allow-Methods"), "DELETE") ||
		hd.Get("Access-Control-Allow-Headers") != "Authorization, Content-Type, X-Request-ID" {
		t.Fatalf("preflight code=%d headers=%v", rec.Code, hd)
	}

	// PATCH /services/:id/settings is preflighted from the UI origin (Plan 4
	// Task 12 fix round 1, PROD-1 / STAFF-1).
	patch := httptest.NewRequest(http.MethodOptions, "/services/x/settings", nil)
	patch.Header.Set("Origin", "http://localhost:5173")
	patch.Header.Set("Access-Control-Request-Method", "PATCH")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, patch)
	if rec.Code != http.StatusNoContent || !strings.Contains(rec.Header().Get("Access-Control-Allow-Methods"), "PATCH") {
		t.Fatalf("PATCH preflight code=%d headers=%v", rec.Code, rec.Header())
	}

	// A disallowed origin's preflight gets no Allow-Methods (SEC-3).
	evilPre := httptest.NewRequest(http.MethodOptions, "/services/x/settings", nil)
	evilPre.Header.Set("Origin", "https://evil.test")
	evilPre.Header.Set("Access-Control-Request-Method", "PATCH")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, evilPre)
	if rec.Header().Get("Access-Control-Allow-Methods") != "" || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unlisted origin preflight got CORS headers: %v", rec.Header())
	}

	evil := httptest.NewRequest(http.MethodGet, "/projects", nil)
	evil.Header.Set("Origin", "https://evil.test")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, evil)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unlisted origin must get no CORS headers")
	}
}

func TestRequestIDIsGeneratedOrKept(t *testing.T) {
	var seen string
	h := withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = requestID(r) }))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if len(seen) != 16 || rec.Header().Get("X-Request-ID") != seen {
		t.Fatalf("generated id %q header %q", seen, rec.Header().Get("X-Request-ID"))
	}

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-ID", "abc-123")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if seen != "abc-123" {
		t.Fatalf("kept id %q", seen)
	}

	bad := httptest.NewRequest("GET", "/", nil)
	bad.Header.Set("X-Request-ID", "evil\nInjected: 1")
	h.ServeHTTP(httptest.NewRecorder(), bad)
	if strings.Contains(seen, "\n") || len(seen) != 16 {
		t.Fatalf("unsafe id kept: %q", seen)
	}
}

func TestRequireAuth(t *testing.T) {
	signer, err := auth.NewSigner("k")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Deps: Deps{Signer: signer, Log: slog.New(slog.DiscardHandler)}}
	tok, err := s.Signer.Sign("u1")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	next := func(w http.ResponseWriter, r *http.Request) { got = userID(r) }

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	req.Pattern = "GET /projects" // as the mux sets it
	s.private(next).ServeHTTP(rec, req)
	if rec.Code != 200 || got != "u1" {
		t.Fatalf("bearer: code=%d user=%q", rec.Code, got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/x?token="+tok, nil)
	req.Pattern = "GET /projects"
	s.private(next).ServeHTTP(rec, req)
	expectStatus(t, rec, 401)
	expectBody(t, rec, `{"error":"unauthorized"}`)
}

func TestRecoverTurnsPanicInto500(t *testing.T) {
	s := &Server{Deps: Deps{Log: slog.New(slog.DiscardHandler)}}
	h := s.withRecover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	expectStatus(t, rec, 500)
	expectBody(t, rec, `{"error":"internal_error"}`)
}

func TestRateLimitPerIP(t *testing.T) {
	l := newIPLimiter(5, strictEvery)
	h := l.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	call := func(ip string) int {
		req := httptest.NewRequest("POST", "/auth/login", nil)
		req.RemoteAddr = ip + ":5555"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range 5 {
		if c := call("10.0.0.1"); c != 200 {
			t.Fatalf("request %d: %d", i, c)
		}
	}
	if c := call("10.0.0.1"); c != http.StatusTooManyRequests {
		t.Fatalf("6th request: %d", c)
	}
	if c := call("10.0.0.2"); c != 200 {
		t.Fatal("other IPs must not be limited")
	}
}

func TestHealthReadyAndMetrics(t *testing.T) {
	hs := newHarness(t)
	rec := hs.do("GET", "/healthz", "", nil)
	expectStatus(t, rec, 200)
	expectBody(t, rec, `{"ok":true}`)
	expectStatus(t, hs.do("GET", "/readyz", "", nil), 200)

	hs.redis.err = errors.New("down")
	rec = hs.do("GET", "/readyz", "", nil)
	expectStatus(t, rec, 503)
	expectBody(t, rec, `{"ok":false}`)

	mrec := httptest.NewRecorder()
	hs.metrics.Handler().ServeHTTP(mrec, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(mrec.Body.String(), `cp_http_requests_total{method="GET",route="GET /healthz",status="200"} 1`) {
		t.Fatalf("metrics:\n%s", mrec.Body.String())
	}
}

func TestRequireAuthFixedBodyForEveryFailure(t *testing.T) {
	signer, err := auth.NewSigner("k")
	if err != nil {
		t.Fatal(err)
	}
	other, err := auth.NewSigner("different")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := other.Sign("u1")
	if err != nil {
		t.Fatal(err)
	}
	valid, err := signer.Sign("u1")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Deps: Deps{Signer: signer, Log: slog.New(slog.DiscardHandler)}}
	called := false
	next := func(http.ResponseWriter, *http.Request) { called = true }
	for name, header := range map[string]string{
		"missing":        "",
		"not bearer":     "Basic abc",
		"garbage":        "Bearer not-a-jwt",
		"wrong key":      "Bearer " + foreign,
		"alg none":       "Bearer eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.e30.",
		"empty bearer":   "Bearer ",
		"lowercase type": "bearer " + valid,
		"bare token":     valid,
		"Token scheme":   "Token " + valid,
		"double space":   "Bearer  " + valid,
	} {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		req.Pattern = "GET /projects" // as the mux sets it
		s.private(next).ServeHTTP(rec, req)
		if rec.Code != 401 || rec.Body.String() != `{"error":"unauthorized"}`+"\n" {
			t.Errorf("%s: code=%d body=%q", name, rec.Code, rec.Body.String())
		}
	}
	if called {
		t.Fatal("handler ran for an unauthenticated request")
	}
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
}

func TestCORSRejectsNearMissOrigins(t *testing.T) {
	h := withCORS([]string{"http://localhost:5173"}, okHandler())
	for _, origin := range []string{
		"http://localhost:5173.evil.test", "http://localhost:51730", "http://localhost", "https://localhost:5173",
		"http://localhost:5173/", "HTTP://LOCALHOST:5173", "null", "http://evil.test/http://localhost:5173",
	} {
		for _, preflight := range []bool{false, true} {
			method := http.MethodGet
			if preflight {
				method = http.MethodOptions
			}
			req := httptest.NewRequest(method, "/projects", nil)
			req.Header.Set("Origin", origin)
			if preflight {
				req.Header.Set("Access-Control-Request-Method", "POST")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			for k := range rec.Header() {
				if strings.HasPrefix(k, "Access-Control-") {
					t.Errorf("origin %q preflight=%v got %s=%q", origin, preflight, k, rec.Header().Get(k))
				}
			}
			if preflight && rec.Code != http.StatusNoContent {
				t.Errorf("origin %q preflight code %d", origin, rec.Code)
			}
		}
	}
}

func TestCORSExposesRetryAfterOnlyToListedOrigins(t *testing.T) {
	h := withCORS([]string{"http://localhost:5173"}, okHandler())
	for origin, want := range map[string]string{"http://localhost:5173": "X-Request-ID, Retry-After", "https://evil.test": "", "": ""} {
		req := httptest.NewRequest(http.MethodGet, "/projects", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != want {
			t.Errorf("origin %q: Expose-Headers %q, want %q", origin, got, want)
		}
	}
}

func TestCORSHeadersOnListedOrigin(t *testing.T) {
	h := withCORS([]string{"http://localhost:5173"}, okHandler())
	req := httptest.NewRequest(http.MethodGet, "/projects", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	hd := rec.Header()
	if hd.Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("ACAO %q", hd.Get("Access-Control-Allow-Origin"))
	}
	// Retry-After must be readable by the cross-origin UI (log stream tickets
	// answer 429 with it); nothing sensitive is exposed.
	if hd.Get("Access-Control-Expose-Headers") != "X-Request-ID, Retry-After" {
		t.Fatalf("Expose-Headers %q", hd.Get("Access-Control-Expose-Headers"))
	}
	if hd.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("credentials must not be allowed")
	}
	if !strings.Contains(strings.Join(hd.Values("Vary"), ","), "Origin") {
		t.Fatalf("Vary %v", hd.Values("Vary"))
	}
	// Vary: Origin is also set for unlisted and absent origins (cache safety).
	for _, origin := range []string{"", "https://evil.test"} {
		req := httptest.NewRequest(http.MethodGet, "/projects", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Origin") {
			t.Errorf("origin %q: Vary %v", origin, rec.Header().Values("Vary"))
		}
	}
}

func TestUnmatchedRoutesUseFixedMetricsLabel(t *testing.T) {
	m := metrics.NewAPI()
	h := NewHandler(Deps{Metrics: m, Log: slog.New(slog.DiscardHandler), CORSOrigins: []string{"http://localhost:5173"}})
	for _, tc := range []struct{ method, path string }{
		{"GET", "/nope/123"}, {"GET", "/nope/456"}, {"POST", "/healthz"}, {"PROPFIND", "/healthz"},
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, nil))
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `cp_http_requests_total{method="GET",route="unmatched",status="404"} 2`) {
		t.Errorf("404s not aggregated under unmatched:\n%s", body)
	}
	if !strings.Contains(body, `route="unmatched",status="405"`) {
		t.Errorf("405 not under unmatched:\n%s", body)
	}
	for _, leaked := range []string{"/nope", "PROPFIND"} {
		if strings.Contains(body, leaked) {
			t.Errorf("raw %q leaked into metrics", leaked)
		}
	}
}

func TestRateLimitIgnoresForwardedFor(t *testing.T) {
	h := newIPLimiter(2, strictEvery).wrap(okHandler())
	call := func(peer, xff string) int {
		req := httptest.NewRequest("POST", "/auth/login", nil)
		req.RemoteAddr = peer + ":5555"
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
			req.Header.Set("X-Real-IP", xff)
			req.Header.Set("Forwarded", "for="+xff)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	call("10.0.0.1", "")
	call("10.0.0.1", "")
	// Same peer with a fresh spoofed address in every header must still be limited.
	if c := call("10.0.0.1", "203.0.113.9"); c != http.StatusTooManyRequests {
		t.Fatalf("spoofed X-Forwarded-For got %d, want 429", c)
	}
	// A different peer claiming the limited address is not limited by it.
	if c := call("10.0.0.2", "10.0.0.1"); c != 200 {
		t.Fatalf("other peer claiming the limited IP got %d, want 200", c)
	}
}

func TestRateLimitedResponseBodyAndRetryAfter(t *testing.T) {
	h := newIPLimiter(1, strictEvery).wrap(okHandler())
	for range 2 {
		req := httptest.NewRequest("POST", "/auth/login", nil)
		req.RemoteAddr = "10.0.0.1:1"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == 200 {
			continue
		}
		expectStatus(t, rec, http.StatusTooManyRequests)
		expectBody(t, rec, `{"error":"too_many_requests"}`)
		// A fresh bucket with burst 1 refills one token per strictEvery (6 s).
		if rec.Header().Get("Retry-After") != "6" {
			t.Fatalf("Retry-After %q, want 6", rec.Header().Get("Retry-After"))
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("Content-Type %q", rec.Header().Get("Content-Type"))
		}
		return
	}
	t.Fatal("never rate limited")
}

func TestRecoverRepanicsErrAbortHandler(t *testing.T) {
	s := &Server{Deps: Deps{Log: slog.New(slog.DiscardHandler)}}
	h := s.withRecover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	rec := httptest.NewRecorder()
	var got any
	func() {
		defer func() { got = recover() }()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	if got != http.ErrAbortHandler {
		t.Fatalf("recovered %v, want http.ErrAbortHandler re-panicked", got)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("no body may be written for an aborted handler, got %q", rec.Body.String())
	}
}

func TestHarnessSendsHeadersThroughFullHandler(t *testing.T) {
	hs := newHarnessWith(t, func(d *Deps) { d.AuthBurst = 2 })
	rec := hs.doRaw("GET", "/healthz", "", nil, map[string]string{
		"Origin": "http://localhost:5173", "X-Request-ID": "trace-42",
	})
	expectStatus(t, rec, 200)
	if rec.Header().Get("X-Request-ID") != "trace-42" ||
		rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("headers %v", rec.Header())
	}
	rec = hs.doFrom("198.51.100.7:9", "GET", "/healthz", "", strings.NewReader("{not json"), map[string]string{"Origin": "https://evil.test"})
	expectStatus(t, rec, 200)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unlisted origin got ACAO")
	}
}

// The refill interval is a parameter: the refresh limiter refills once per second.
func TestRateLimitRefillInterval(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newIPLimiter(2, refreshEvery)
	l.now = func() time.Time { return now }
	l.allow("10.0.0.1")
	l.allow("10.0.0.1")
	if l.allow("10.0.0.1") {
		t.Fatal("burst of 2 exhausted")
	}
	now = now.Add(time.Second)
	if !l.allow("10.0.0.1") {
		t.Fatal("one token after 1s with a 1s interval")
	}
	if l.allow("10.0.0.1") {
		t.Fatal("only one token refilled")
	}
}

func TestRateLimitRefillsAfterSixSeconds(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newIPLimiter(2, strictEvery)
	l.now = func() time.Time { return now }
	for i := range 2 {
		if !l.allow("10.0.0.1") {
			t.Fatalf("request %d of the burst of 2 must pass", i+1)
		}
	}
	if l.allow("10.0.0.1") {
		t.Fatal("third request inside the burst window must be limited")
	}
	now = now.Add(5 * time.Second)
	if l.allow("10.0.0.1") {
		t.Fatal("no token after 5s")
	}
	now = now.Add(1 * time.Second)
	if !l.allow("10.0.0.1") {
		t.Fatal("one token after 6s")
	}
	if l.allow("10.0.0.1") {
		t.Fatal("only one token refilled")
	}
}

func TestRateLimitKeysIPv6ByPrefix64(t *testing.T) {
	h := newIPLimiter(2, strictEvery).wrap(okHandler())
	call := func(addr string) int {
		req := httptest.NewRequest("POST", "/auth/login", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	call("[2001:db8:1:2::1]:1")
	call("[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:2")
	if c := call("[2001:db8:1:2:1234::9]:3"); c != http.StatusTooManyRequests {
		t.Fatalf("same /64, new host part: %d, want 429", c)
	}
	if c := call("[2001:db8:1:3::1]:4"); c != 200 {
		t.Fatalf("different /64 must have its own bucket, got %d", c)
	}
	// IPv4 and its IPv4-mapped IPv6 form are the same client.
	call("10.1.1.1:1")
	call("10.1.1.1:1")
	if c := call("[::ffff:10.1.1.1]:2"); c != http.StatusTooManyRequests {
		t.Fatalf("v4-mapped form must share the v4 bucket, got %d", c)
	}
}

func TestRateLimiterMapIsCappedAndEvictsOldest(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newIPLimiter(1, strictEvery)
	l.now = func() time.Time { return now }
	l.max = 3
	for _, ip := range []string{"a", "b", "c", "d", "e"} {
		l.allow(ip)
		now = now.Add(time.Second)
	}
	if n := l.size(); n != 3 {
		t.Fatalf("size %d, want capped at 3", n)
	}
	// "c","d","e" survive: they are still limited (their single token is spent).
	for _, ip := range []string{"c", "d", "e"} {
		if l.allow(ip) {
			t.Errorf("%s should still be tracked and limited", ip)
		}
	}
	// "a" was evicted, so it starts with a fresh bucket.
	if !l.allow("a") {
		t.Error("evicted client should get a fresh bucket")
	}
	if n := l.size(); n != 3 {
		t.Fatalf("size %d after re-adding, want 3", n)
	}
}

func TestRateLimiterDropsIdleClients(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newIPLimiter(1, strictEvery)
	l.now = func() time.Time { return now }
	l.allow("a")
	l.allow("b")
	now = now.Add(11 * time.Minute)
	l.allow("c")
	if n := l.size(); n != 1 {
		t.Fatalf("size %d, want only the active client", n)
	}
}

func decodeBody(t *testing.T, body string) (map[string]string, *httptest.ResponseRecorder, error) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
	rec := httptest.NewRecorder()
	var dst map[string]string
	err := decodeJSON(rec, req, &dst)
	return dst, rec, err
}

func TestDecodeJSON(t *testing.T) {
	dst, _, err := decodeBody(t, `{"a":"b"}`)
	if err != nil || dst["a"] != "b" {
		t.Fatalf("valid body: %v %v", dst, err)
	}
	if _, _, err := decodeBody(t, ``); err != nil {
		t.Fatalf("empty body must be accepted: %v", err)
	}
	if _, _, err := decodeBody(t, `{"a":`); err == nil {
		t.Fatal("truncated JSON must fail")
	}
	for _, trailing := range []string{`{"a":"b"}{"c":"d"}`, `{"a":"b"} x`, `{"a":"b"} []`} {
		if _, _, err := decodeBody(t, trailing); err == nil {
			t.Errorf("trailing data %q must be rejected", trailing)
		}
	}
	if _, _, err := decodeBody(t, "{\"a\":\"b\"}\n  \n"); err != nil {
		t.Fatalf("trailing whitespace is fine: %v", err)
	}
}

func TestDecodeJSONOversizeIs413WithJSONBody(t *testing.T) {
	big := `{"a":"` + strings.Repeat("x", 1<<20) + `"}`
	_, rec, err := decodeBody(t, big)
	if err == nil {
		t.Fatal("oversize body must fail")
	}
	writeDecodeError(rec, err, "invalid_request")
	expectStatus(t, rec, http.StatusRequestEntityTooLarge)
	expectBody(t, rec, `{"error":"request_too_large"}`)

	_, rec, err = decodeBody(t, `{"a":`)
	writeDecodeError(rec, err, "invalid_request")
	expectStatus(t, rec, http.StatusBadRequest)
	expectBody(t, rec, `{"error":"invalid_request"}`)
}

func newBareHandler() http.Handler {
	return NewHandler(Deps{Metrics: metrics.NewAPI(), Log: slog.New(slog.DiscardHandler), CORSOrigins: []string{"http://localhost:5173"}})
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	h := newBareHandler()
	preflight := httptest.NewRequest(http.MethodOptions, "/healthz", nil)
	preflight.Header.Set("Origin", "http://localhost:5173")
	preflight.Header.Set("Access-Control-Request-Method", "GET")
	for name, req := range map[string]*http.Request{
		"200":       httptest.NewRequest("GET", "/healthz", nil),
		"404":       httptest.NewRequest("GET", "/nope", nil),
		"405":       httptest.NewRequest("POST", "/healthz", nil),
		"preflight": preflight,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", name, rec.Header())
		}
	}
}

func TestMuxNotFoundAndMethodNotAllowedAreJSON(t *testing.T) {
	h := newBareHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/nope", nil))
	expectStatus(t, rec, 404)
	expectBody(t, rec, `{"error":"not_found"}`)
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("404 Content-Type %q", rec.Header().Get("Content-Type"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/healthz", nil))
	expectStatus(t, rec, 405)
	expectBody(t, rec, `{"error":"method_not_allowed"}`)
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") {
		t.Fatalf("405 must keep Allow, got %q", allow)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("405 Content-Type %q", rec.Header().Get("Content-Type"))
	}

	// Matched routes are untouched.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	expectStatus(t, rec, 200)
	expectBody(t, rec, `{"ok":true}`)
}

// A client that is still sending requests must outlive an idle one, both when
// the map is full and when idle entries are swept (STAFF-7).
func TestRateLimitLRUKeepsActiveClients(t *testing.T) {
	has := func(l *ipLimiter, key string) bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		_, ok := l.clients[key]
		return ok
	}

	t.Run("eviction at the cap drops the least recently seen", func(t *testing.T) {
		now := time.Unix(1_000_000, 0)
		l := newIPLimiter(5, strictEvery)
		l.max = 2
		l.now = func() time.Time { return now }
		l.allow("a")
		l.allow("b")
		l.allow("a") // a is now the most recently seen
		l.allow("c") // full: must evict b, not a
		if !has(l, "a") || has(l, "b") || !has(l, "c") {
			t.Fatalf("clients a=%v b=%v c=%v, want a and c kept, b evicted", has(l, "a"), has(l, "b"), has(l, "c"))
		}
	})

	t.Run("idle sweep drops only the idle client", func(t *testing.T) {
		now := time.Unix(1_000_000, 0)
		l := newIPLimiter(5, strictEvery)
		l.now = func() time.Time { return now }
		l.allow("a")
		l.allow("b")
		now = now.Add(limiterIdleTTL - time.Minute)
		l.allow("a") // a stays active; b is idle
		now = now.Add(2 * time.Minute)
		l.allow("c") // triggers the sweep: b is past the TTL, a is not
		if !has(l, "a") || has(l, "b") {
			t.Fatalf("a=%v b=%v, want the active client kept and the idle one swept", has(l, "a"), has(l, "b"))
		}
	})
}

// Retry-After is the whole seconds (rounded up, at least 1) until the next token.
func TestRateLimitRetryAfterIsTimeToNextToken(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newIPLimiter(1, strictEvery)
	l.now = func() time.Time { return now }
	call := func() (int, string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/auth/login", nil)
		req.RemoteAddr = "10.0.0.1:1"
		l.wrap(okHandler()).ServeHTTP(rec, req)
		return rec.Code, rec.Header().Get("Retry-After")
	}
	if c, _ := call(); c != 200 {
		t.Fatalf("first call %d", c)
	}
	for _, step := range []struct {
		advance time.Duration
		want    string
	}{
		{0, "6"},
		{2 * time.Second, "4"},
		{500 * time.Millisecond, "4"}, // 3.5 s left rounds up
		{3*time.Second + 100*time.Millisecond, "1"}, // 0.4 s left is still at least 1
	} {
		now = now.Add(step.advance)
		c, ra := call()
		if c != http.StatusTooManyRequests || ra != step.want {
			t.Fatalf("after +%v: %d Retry-After %q, want 429 %q", step.advance, c, ra, step.want)
		}
	}
	// A denied request must not consume a token or delay the refill.
	now = now.Add(time.Second)
	if c, _ := call(); c != 200 {
		t.Fatalf("token should have refilled, got %d", c)
	}
}

// SEC-R2-3: every CORS answer (simple, preflight, listed or not) carries
// Vary: Origin and never Access-Control-Allow-Credentials.
func TestCORSVaryOriginAndNoCredentialsEverywhere(t *testing.T) {
	h := withCORS([]string{"http://localhost:5173"}, okHandler())
	for _, origin := range []string{"http://localhost:5173", "https://evil.test", ""} {
		for _, preflight := range []bool{false, true} {
			method := http.MethodGet
			if preflight {
				method = http.MethodOptions
			}
			req := httptest.NewRequest(method, "/projects", nil)
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			if preflight {
				req.Header.Set("Access-Control-Request-Method", "POST")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			hd := rec.Header()
			if _, present := hd["Access-Control-Allow-Credentials"]; present {
				t.Errorf("origin %q preflight=%v: Allow-Credentials present", origin, preflight)
			}
			varyOrigin := false
			for _, v := range hd.Values("Vary") {
				for _, f := range strings.Split(v, ",") {
					if strings.EqualFold(strings.TrimSpace(f), "Origin") {
						varyOrigin = true
					}
				}
			}
			if !varyOrigin {
				t.Errorf("origin %q preflight=%v: Vary %v lacks Origin", origin, preflight, hd.Values("Vary"))
			}
		}
	}
}
