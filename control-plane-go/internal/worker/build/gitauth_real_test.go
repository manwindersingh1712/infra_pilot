package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"infrapilot/internal/github"
	"infrapilot/internal/runtime"
)

// fakeGitHubGit is a private "github.com": git http-backend behind local
// TLS, answering 401 without the right header, and a CONNECT proxy that leads
// there whatever host is asked for. Nothing leaves the machine.
type fakeGitHubGit struct {
	proxy string
	mu    sync.Mutex
	auths []string
	paths []string
}

func newFakeGitHubGit(t *testing.T, root, wantAuth string) *fakeGitHubGit {
	t.Helper()
	execPath, err := runtime.ExecRunner{}.Run(context.Background(), "", "git", "--exec-path")
	if err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(strings.TrimSpace(execPath), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git http-backend not installed")
	}
	f := &fakeGitHubGit{}
	h := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1",
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=uploadpack.allowAnySHA1InWant", "GIT_CONFIG_VALUE_0=true",
		"GIT_CONFIG_KEY_1=safe.directory", "GIT_CONFIG_VALUE_1=*"}, Stderr: io.Discard}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		f.mu.Lock()
		f.auths = append(f.auths, got)
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		if got != wantAuth {
			w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "github.com:443" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		up, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			http.Error(w, "no upstream", http.StatusBadGateway)
			return
		}
		defer func() { _ = up.Close() }()
		down, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = down.Close() }()
		_, _ = io.WriteString(down, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(up, buf); _ = up.Close() }()
		_, _ = io.Copy(down, up)
	}))
	t.Cleanup(proxy.Close)
	f.proxy = proxy.URL
	return f
}

// localGitRunner runs the real git as the worker does, except that the
// remote steps go through the fake's proxy and accept its certificate. Every
// other command is skipped.
type localGitRunner struct {
	proxy string
	mu    sync.Mutex
	argv  []string
}

func (l *localGitRunner) args(args []string) []string {
	out := make([]string, 0, len(args)+2)
	for _, a := range args {
		if a == "http.proxy=" {
			a += l.proxy
		}
		out = append(out, a)
	}
	l.mu.Lock()
	l.argv = append(l.argv, strings.Join(out, " "))
	l.mu.Unlock()
	return append([]string{"-c", "http.sslVerify=false"}, out...)
}

func (l *localGitRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	if name != "git" {
		return "", nil
	}
	return runtime.ExecRunner{}.Run(ctx, dir, name, l.args(args)...)
}

func (l *localGitRunner) RunStream(ctx context.Context, dir string, env map[string]string, out io.Writer, name string, args ...string) error {
	if name != "git" {
		return nil
	}
	return runtime.ExecRunner{}.RunStream(ctx, dir, env, out, name, l.args(args)...)
}

func (l *localGitRunner) RunEnv(context.Context, string, map[string]string, string, ...string) (string, error) {
	return "", nil
}

func (l *localGitRunner) RunGit(ctx context.Context, dir string, auth *runtime.GitAuth, out io.Writer, args ...string) error {
	return runtime.ExecRunner{}.RunGit(ctx, dir, auth, out, l.args(args)...)
}

// The whole contract with a real git: a private repository is cloned at an
// older commit (clone and fetch), .git/config and every other file of the
// work dir stay free of the token, the submodule is not fetched, and git's
// own tracing, switched on in the worker's environment, prints nothing.
func TestRealGitPrivateClone(t *testing.T) {
	realGit(t)
	traceFile := filepath.Join(t.TempDir(), "trace")
	for k, v := range map[string]string{"GIT_TRACE": traceFile, "GIT_TRACE_CURL": traceFile, "GIT_TRACE_PACKET": traceFile,
		"GIT_TRACE2": traceFile, "GIT_TRACE2_ENV_VARS": "GIT_CONFIG_VALUE_0", "GIT_TRACE_REDACT": "0", "GIT_CURL_VERBOSE": "1"} {
		t.Setenv(k, v)
	}
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "octo", "app.git")
	git := func(args ...string) string {
		t.Helper()
		out, err := runtime.ExecRunner{}.Run(ctx, "", "git", append([]string{"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	if err := os.MkdirAll(src, 0o750); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "main")
	for name, body := range map[string]string{"Dockerfile": "FROM scratch\n",
		".gitmodules": "[submodule \"sub\"]\n\tpath = sub\n\turl = https://github.com/octo/secret-sub.git\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,sub")
	git("commit", "-q", "-m", "one")
	first := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "two")

	wantAuth := "Basic " + basicForm(fakeCloneToken)
	for _, entry := range []string{"build", "detect"} {
		t.Run(entry, func(t *testing.T) {
			gh := newFakeGitHubGit(t, root, wantAuth)
			r := &localGitRunner{proxy: gh.proxy}
			var slogs bytes.Buffer
			sink, ts := &recordSink{}, newFakeTokens()
			b := newRailpackBuilder(nil)
			b.R, b.Tokens, b.Log = r, ts, slog.New(slog.NewTextHandler(&slogs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			b = inPool(b) // the pool on the runner set above
			var tree, workDir string
			ts.onRevoke = func() { tree = readTree(t, workDir) }

			if entry == "build" {
				s := linkedSpec(t)
				s.CommitSha, s.ImageTag, s.CommitShaEnv, s.Log, workDir = first, "img:"+first, "SHA", sink, s.WorkDir
				res, err := b.BuildAndPush(ctx, s)
				if err != nil {
					t.Fatalf("%v\n%s", err, strings.Join(sink.all(), "\n"))
				}
				if res.CommitSha != first || !strings.Contains(strings.Join(sink.all(), "\n"), "[clone] ") {
					t.Fatalf("commit %s, want %s; log %q", res.CommitSha, first, sink.all())
				}
			} else {
				s := linkedRepoSpec(t)
				workDir = s.WorkDir
				if res, err := b.DetectRepo(ctx, s); err != nil || res.Builder != BuilderDockerfile {
					t.Fatalf("%+v %v", res, err)
				}
			}
			if !strings.Contains(tree, "url = "+linkedCloneURL) {
				t.Fatal(".git/config was not read")
			}
			wantNoLeak(t, "work dir", tree)
			wantNoLeak(t, "argv", strings.Join(r.argv, "\n"))
			wantNoLeak(t, "build log", strings.Join(sink.all(), "\n"))
			wantNoLeak(t, "worker log", slogs.String())
			if _, err := os.Stat(traceFile); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("git traced: %v", err)
			}
			if len(gh.auths) == 0 {
				t.Fatal("no request reached the server")
			}
			if strings.Contains(strings.Join(gh.paths, " "), "secret-sub") {
				t.Fatalf("the submodule was fetched: %q", gh.paths)
			}
			for _, a := range gh.auths {
				if a != wantAuth {
					t.Fatalf("request without the credential: %q", a)
				}
			}
		})
	}

	// A token GitHub does not accept (yet): no prompt, and the next attempt
	// mints another (Task 5 review, STAFF-R1).
	t.Run("refused token", func(t *testing.T) {
		gh := newFakeGitHubGit(t, root, "Basic other")
		sink := &recordSink{}
		b := newRailpackBuilder(nil)
		b.R, b.Tokens = &localGitRunner{proxy: gh.proxy}, newFakeTokens()
		s := linkedSpec(t)
		s.Log = sink
		err := pushErr(b, ctx, s)
		if !errors.Is(err, github.ErrUnavailable) || errors.Is(err, github.ErrAccessRevoked) {
			t.Fatalf("err = %v", err)
		}
		wantNoLeak(t, "error and log", fmt.Sprintf("%v %q", err, sink.all()))
	})
}
