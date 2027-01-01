package github

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCheckApp(t *testing.T) {
	const authFailed, checkFailed = "github app authentication failed", "github app check failed"
	cases := map[string]struct {
		status    int
		body      string
		err       error // nil with wantLog means any other error
		level     string
		wantLog   string
		unwantLog string
	}{
		"ok":             {200, `{"id":1001,"slug":"infra-pilot-test"}`, nil, "INFO", "github app authenticated", "ERROR"},
		"wrong key":      {401, `{"message":"A JSON web token could not be decoded"}`, ErrAppAuth, "ERROR", authFailed, checkFailed},
		"unknown app":    {404, `{"message":"Integration not found"}`, ErrAccessRevoked, "ERROR", authFailed, checkFailed},
		"GitHub is down": {503, `{"message":"body-must-not-appear"}`, ErrUnavailable, "ERROR", checkFailed, authFailed},
		"another App":    {200, `{"id":1002}`, nil, "ERROR", checkFailed, authFailed},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.URL.Path != "/app" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
					t.Errorf("request %s %s", r.Method, r.URL.Path)
				}
				writeJSON(w, tc.status, tc.body)
			})
			err := a.Check(context.Background())
			if (err == nil) != (tc.level == "INFO") || tc.err != nil && !errors.Is(err, tc.err) {
				t.Errorf("Check = %v", err)
			}
			calls = 0
			var buf bytes.Buffer
			a.LogCheck(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)))
			out := buf.String()
			if calls != 1 {
				t.Errorf("%d calls, want 1", calls)
			}
			if strings.Count(out, "\n") != 1 || !strings.Contains(out, "level="+tc.level) || !strings.Contains(out, tc.wantLog) || strings.Contains(out, tc.unwantLog) {
				t.Errorf("log %q", out)
			}
			jwt, _ := a.JWT()
			assertNone(t, out, jwt, "could not be decoded", "body-must-not-appear")
		})
	}
}

// A stopping process is not a failed check.
func TestLogCheckSilentWhenCancelled(t *testing.T) {
	arrived := make(chan struct{})
	a := fakeApp(t, func(_ http.ResponseWriter, r *http.Request) { close(arrived); <-r.Context().Done() })
	ctx, cancel := context.WithCancel(context.Background())
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() { a.LogCheck(ctx, slog.New(slog.NewTextHandler(&buf, nil))); close(done) }()
	<-arrived
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("LogCheck ignores its context")
	}
	if buf.Len() != 0 {
		t.Errorf("log %q", buf.String())
	}
}
