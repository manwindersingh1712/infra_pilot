package runtime

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"infrapilot/internal/gitsrc"
)

const fakeHeader = "Authorization: Basic eC1hY2Nlc3MtdG9rZW46Z2hzX2Zha2UwMDAx" // gitleaks:allow

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// hostileGitEnv sets every variable CTO-3 names in this process.
func hostileGitEnv(t *testing.T) []string {
	t.Helper()
	vars := map[string]string{
		"GIT_TRACE": "1", "GIT_TRACE_CURL": "1", "GIT_TRACE_CURL_NO_DATA": "1", "GIT_TRACE_PACKET": "1", "GIT_TRACE_SETUP": "1",
		"GIT_TRACE2": "1", "GIT_TRACE2_EVENT": "1", "GIT_TRACE_REDACT": "0", "GIT_CURL_VERBOSE": "1", "GIT_REDACT_COOKIES": "none",
		"GIT_CONFIG_COUNT": "5", "GIT_CONFIG_KEY_0": "core.sshCommand", "GIT_CONFIG_VALUE_0": "/evil/ssh",
		"GIT_CONFIG_KEY_4": "http.proxy", "GIT_CONFIG_VALUE_4": "http://evil", "GIT_CONFIG_PARAMETERS": "'http.proxy=http://evil'",
	}
	names := make([]string, 0, len(vars))
	for k, v := range vars {
		t.Setenv(k, v)
		names = append(names, k)
	}
	return names
}

// gitSeen runs an alias that prints the environment git runs with.
func gitSeen(t *testing.T, auth *GitAuth) []string {
	t.Helper()
	var out bytes.Buffer
	if err := (ExecRunner{}).RunGit(context.Background(), "", auth, &out, "-c", "alias.showenv=!env", "showenv"); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

// CTO-3: git gets the credential through exactly three variables, whatever
// this process has in its own environment, and none without a credential.
func TestRunGitAuthEnvOnly(t *testing.T) {
	needGit(t)
	hostile := hostileGitEnv(t)

	want := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader", "GIT_CONFIG_VALUE_0=" + fakeHeader}
	for _, auth := range []*GitAuth{nil, gitsrc.NewGitAuth(fakeHeader)} {
		var got []string
		for _, kv := range gitSeen(t, auth) {
			k, _, _ := strings.Cut(kv, "=")
			switch {
			case k == "GIT_CONFIG_PARAMETERS": // git's own, from this test's -c alias
				if strings.Contains(kv, "evil") {
					t.Fatalf("inherited %s", kv)
				}
			case k == "GIT_CONFIG_NOSYSTEM", k == "GIT_CONFIG_GLOBAL":
			case strings.HasPrefix(k, "GIT_CONFIG_"):
				got = append(got, kv)
			case slices.Contains(hostile, k), strings.HasPrefix(k, "GIT_TRACE"):
				t.Fatalf("git saw %s", kv)
			}
		}
		slices.Sort(got)
		if auth == nil && len(got) != 0 {
			t.Fatalf("without a credential git saw %q", got)
		}
		if auth != nil && !slices.Equal(got, want) {
			t.Fatalf("git saw %q, want %q", got, want)
		}
	}
}

// The header applies to https://github.com/ only, and git's own config
// lookup agrees.
func TestRunGitAuthScope(t *testing.T) {
	needGit(t)
	for url, want := range map[string]bool{
		"https://github.com/o/r.git": true, "https://github.com:443/o/r": true,
		"http://github.com/o/r.git": false, "https://github.com:8443/o/r": false, "https://api.github.com/x": false,
		"https://github.com.evil.example/o/r": false, "https://gitlab.com/o/r": false, "https://raw.githubusercontent.com/o/r": false,
	} {
		var out bytes.Buffer
		_ = (ExecRunner{}).RunGit(context.Background(), "", gitsrc.NewGitAuth(fakeHeader), &out, "config", "--get-urlmatch", "http.extraheader", url)
		if got := strings.TrimSpace(out.String()) == fakeHeader; got != want {
			t.Errorf("%s: header applies = %v, want %v (%q)", url, got, want, out.String())
		}
	}
}

// A real git talking to another host never sends the header.
func TestRunGitAuthNotSentToOtherHosts(t *testing.T) {
	needGit(t)
	var mu sync.Mutex
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		auths = append(auths, r.Header.Get("Authorization"))
		http.NotFound(w, r)
	}))
	defer srv.Close()
	err := (ExecRunner{}).RunGit(context.Background(), "", gitsrc.NewGitAuth(fakeHeader), nil, "ls-remote", srv.URL+"/o/r.git")
	if err == nil {
		t.Fatal("ls-remote succeeded")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auths) == 0 || strings.Join(auths, "") != "" {
		t.Fatalf("Authorization headers %q, want requests without one", auths)
	}
}

// Both modes return an *ExitError with the stderr tail, streamed or not; the
// error holds no part of the header.
func TestRunGitExitError(t *testing.T) {
	needGit(t)
	var out bytes.Buffer
	for _, w := range []*bytes.Buffer{nil, &out} {
		var err error
		if w == nil {
			err = ExecRunner{}.RunGit(context.Background(), "", gitsrc.NewGitAuth(fakeHeader), nil, "no-such-subcommand")
		} else {
			err = ExecRunner{}.RunGit(context.Background(), "", gitsrc.NewGitAuth(fakeHeader), w, "no-such-subcommand")
		}
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Code != 1 || !strings.Contains(ee.Stderr, "no-such-subcommand") || strings.Contains(err.Error(), "Basic") {
			t.Fatalf("err = %v", err)
		}
	}
	if !strings.Contains(out.String(), "no-such-subcommand") {
		t.Fatalf("stderr not streamed: %q", out.String())
	}
	for _, h := range []string{"", "a\nb", "a\rb", "a\x00b"} {
		if err := (ExecRunner{}).RunGit(context.Background(), "", gitsrc.NewGitAuth(h), nil, "version"); !errors.Is(err, errGitAuthHeader) {
			t.Fatalf("header %q: err = %v", h, err)
		}
	}
}

func TestExecRunnerImplementsGitAuthRunner(t *testing.T) {
	var r Runner = ExecRunner{}
	if _, ok := r.(GitAuthRunner); !ok {
		t.Fatal("ExecRunner does not implement GitAuthRunner")
	}
}
