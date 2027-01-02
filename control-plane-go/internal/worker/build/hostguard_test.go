package build

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
	"infrapilot/internal/testutil"
)

// publicAddr is what publicResolver answers for every host.
const publicAddr = "93.184.215.14"

type staticResolver struct {
	addrs []netip.Addr
	err   error
	mu    sync.Mutex
	hosts []string
}

func (s *staticResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	s.mu.Lock()
	s.hosts = append(s.hosts, host)
	s.mu.Unlock()
	return s.addrs, s.err
}

func resolverOf(ss ...string) *staticResolver {
	r := &staticResolver{}
	for _, s := range ss {
		r.addrs = append(r.addrs, netip.MustParseAddr(s))
	}
	return r
}

// publicResolver keeps the fake-runner tests off the real DNS.
var publicResolver = resolverOf(publicAddr)

func gitCalls(r *testutil.FakeRunner) []string {
	var out []string
	for _, c := range r.Commands() {
		if strings.HasPrefix(c, "git ") {
			out = append(out, c)
		}
	}
	return out
}

func TestBuildRefusesForbiddenRepoHostBeforeGit(t *testing.T) {
	for name, res := range map[string]*staticResolver{
		"private":             resolverOf("10.0.0.5"),
		"public plus private": resolverOf("140.82.112.3", "10.0.0.5"),
		"metadata mapped":     resolverOf("::ffff:169.254.169.254"),
		"no address":          resolverOf(),
	} {
		t.Run(name, func(t *testing.T) {
			r := fakeDocker(map[string]string{"Dockerfile": "FROM x"}, true, new(string))
			b := newBuilder(r)
			b.Resolver = res
			var logBuf bytes.Buffer
			b.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
			err := pushErr(b, context.Background(), Spec{
				RepoURL: "https://tok@evil.example/r.git", Branch: "main", CommitSha: "main",
				ImageTag: "localhost:5001/svc:main", WorkDir: filepath.Join(t.TempDir(), "d"), ServiceType: "docker",
			})
			if !errors.Is(err, gitsrc.ErrHostForbidden) {
				t.Fatalf("err = %v, want ErrHostForbidden", err)
			}
			if calls := r.Commands(); len(calls) != 0 {
				t.Fatalf("commands ran: %v", calls)
			}
			for _, a := range res.addrs {
				if strings.Contains(err.Error(), a.String()) || strings.Contains(err.Error(), a.Unmap().String()) {
					t.Fatalf("error %q names the address", err)
				}
			}
			// STAFF-7: the worker log (never the error) names the refused
			// address (the last answer in each case); the URL is redacted.
			logs := logBuf.String()
			if !strings.Contains(logs, "repo host refused") || strings.Contains(logs, "tok@") {
				t.Fatalf("worker log: %s", logs)
			}
			if n := len(res.addrs); n > 0 && !strings.Contains(logs, res.addrs[n-1].String()) {
				t.Fatalf("worker log does not name %s: %s", res.addrs[n-1], logs)
			}
		})
	}
}

func TestBuildLookupFailureIsRetryableAndRunsNoGit(t *testing.T) {
	r := fakeDocker(map[string]string{"Dockerfile": "FROM x"}, true, new(string))
	b := newBuilder(r)
	b.Resolver = &staticResolver{err: errors.New("lookup evil.example on 10.9.8.7:53: server misbehaving")}
	err := pushErr(b, context.Background(), Spec{
		RepoURL: "https://evil.example/r.git", Branch: "main", CommitSha: "main",
		ImageTag: "localhost:5001/svc:main", WorkDir: filepath.Join(t.TempDir(), "d"), ServiceType: "docker",
	})
	var re *gitsrc.ResolveError
	if !errors.As(err, &re) || errors.Is(err, gitsrc.ErrHostForbidden) || errors.Is(err, gitsrc.ErrInvalid) {
		t.Fatalf("err = %v, want a ResolveError only", err)
	}
	if strings.Contains(err.Error(), "10.9.8.7") {
		t.Fatalf("error %q names the DNS server", err)
	}
	if calls := r.Commands(); len(calls) != 0 {
		t.Fatalf("commands ran: %v", calls)
	}
}

func TestBuildPinsIPv6InBrackets(t *testing.T) {
	r := fakeDocker(map[string]string{"Dockerfile": "FROM x"}, true, new(string))
	b := newBuilder(r)
	b.Resolver = resolverOf("2606:50c0:8000::153")
	if err := pushErr(b, context.Background(), Spec{
		RepoURL: "https://git.example.com:8443/r.git", Branch: "main", CommitSha: "main",
		ImageTag: "localhost:5001/svc:main", WorkDir: filepath.Join(t.TempDir(), "d"), ServiceType: "docker",
	}); err != nil {
		t.Fatal(err)
	}
	git := gitCalls(r)
	if len(git) != 1 || !strings.Contains(git[0], " -c http.curloptResolve=git.example.com:8443:[2606:50c0:8000::153] -c http.followRedirects=false -c http.proxy= clone ") {
		t.Fatalf("git calls: %v", git)
	}
}

// --- real git ---

// tlsGitServer is an HTTPS server that answers the smart-HTTP discovery of
// /x.git with a redirect to /y.git and records the paths it saw.
func tlsGitServer(t *testing.T) (srv *httptest.Server, caFile string, paths func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/x.git/") {
			http.Redirect(w, r, "/y.git/info/refs?service=git-upload-pack", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	caFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, caFile, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// The installed git honours the pin: example.com (a real public name, which
// the httptest certificate covers) reaches the local server only through
// http.curloptResolve, and http.followRedirects=false stops the redirect
// that git's default ("initial") would follow.
func TestRealGitHonoursPinAndRefusesRedirects(t *testing.T) {
	realGit(t)
	srv, caFile, paths := tlsGitServer(t)
	port, err := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	loop := netip.MustParseAddr("127.0.0.1")

	run := func(host string, pin []string) error {
		dst := filepath.Join(t.TempDir(), "dst")
		u := "https://" + host + ":" + strconv.Itoa(port) + "/x.git"
		args := append([]string{"-c", "http.sslCAInfo=" + caFile}, pin...)
		args = append(args, "clone", "--depth", "1", "--", u, dst)
		// Bounded: an ignored pin would send git to the real example.com.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := runtime.ExecRunner{}.Run(ctx, "", "git", gitArgs(args...)...)
		return err
	}

	// Pinned, no redirects: the server sees the discovery request (the pin
	// worked: DNS would have sent git to the real example.com) and nothing
	// on /y.git (the redirect was refused).
	if err := run("example.com", pinArgs("example.com", port, loop)); err == nil {
		t.Fatal("clone must fail on the refused redirect")
	} else if !strings.Contains(strings.ToLower(err.Error()), "redirect") {
		t.Logf("git error: %v", err)
	}
	got := paths()
	if !slices.Contains(got, "/x.git/info/refs") {
		t.Fatalf("server saw %v: the pin was not honoured", got)
	}
	for _, p := range got {
		if strings.HasPrefix(p, "/y.git") {
			t.Fatalf("server saw %v: the redirect was followed", got)
		}
	}

	// The host as written (mixed case) is what the pin names; it matches.
	before := len(paths())
	_ = run("Example.COM", pinArgs("Example.COM", port, loop))
	if len(paths()) == before {
		t.Fatal("a mixed-case host pinned as written must reach the pinned address")
	}

	// Control: without followRedirects=false git follows the redirect, so
	// the flag is what stops it.
	before = len(paths())
	pinOnly := []string{"-c", "http.curloptResolve=" + gitsrc.CurlResolve("example.com", port, loop)}
	_ = run("example.com", pinOnly)
	followed := false
	for _, p := range paths()[before:] {
		followed = followed || strings.HasPrefix(p, "/y.git")
	}
	if !followed {
		t.Fatalf("control: git without followRedirects=false did not follow the redirect (%v)", paths()[before:])
	}
}

// fixtureRepo is the public fixture Plan 4 deploys (Task 4 real run).
const fixtureRepo = "https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi"

// needNet skips when the host does not resolve (offline machine).
func needNet(t *testing.T, host string) {
	t.Helper()
	if _, err := net.DefaultResolver.LookupNetIP(context.Background(), "ip", host); err != nil {
		t.Skipf("no DNS for %s: %v", host, err)
	}
}

// A real clone of the public fixture goes through the guard with the real
// resolver and the pin.
func TestRealGitClonePublicFixtureThroughPin(t *testing.T) {
	realGit(t)
	u, _ := url.Parse(fixtureRepo)
	needNet(t, u.Hostname())
	rec := &recordingRunner{}
	b := inPool(Builder{R: rec.runner(), Log: slog.New(slog.DiscardHandler)}) // nil Resolver: net.DefaultResolver
	dst := filepath.Join(t.TempDir(), "repo")
	pin, err := b.clone(context.Background(), fixtureRepo, "main", dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(pin) != 6 || !strings.HasPrefix(pin[1], "http.curloptResolve=github.com:443:") || pin[3] != "http.followRedirects=false" || pin[5] != "http.proxy=" {
		t.Fatalf("pin = %v", pin)
	}
	if len(rec.args) != 1 || !slices.Contains(rec.args[0], pin[1]) {
		t.Fatalf("git argv %v does not carry the pin", rec.args)
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := root.Stat(".git"); err != nil {
		t.Fatalf("clone has no .git: %v", err)
	}
}

// localtest.me is public DNS that answers 127.0.0.1 for itself: the real
// resolver path refuses it and git never runs.
func TestRealResolverRefusesHostResolvingToLoopback(t *testing.T) {
	if testing.Short() {
		t.Skip("real DNS skipped with -short")
	}
	needNet(t, "localtest.me")
	rec := &recordingRunner{}
	b := inPool(Builder{R: rec.runner(), Log: slog.New(slog.DiscardHandler)})
	_, err := b.clone(context.Background(), "https://localtest.me/x.git", "main", filepath.Join(t.TempDir(), "repo"))
	if !errors.Is(err, gitsrc.ErrHostForbidden) {
		t.Fatalf("err = %v, want ErrHostForbidden", err)
	}
	if strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("error %q names the address", err)
	}
	if len(rec.args) != 0 {
		t.Fatalf("git ran: %v", rec.args)
	}
}

// recordingRunner runs the real command and records git's argv, through
// every method (STAFF-3).
type recordingRunner struct {
	args [][]string
}

func (r *recordingRunner) runner() hookRunner {
	return hookRunner{inner: runtime.ExecRunner{}, hook: func(_ context.Context, name string, args []string) (bool, string, error) {
		if name == "git" {
			r.args = append(r.args, slices.Clone(args))
		}
		return false, "", nil
	}}
}
