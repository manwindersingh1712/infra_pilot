package build

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/testutil"
)

// fakeSha is what the fake rev-parse prints for the "abc1234" ref.
const fakeSha = "abc1234000000000000000000000000000000000\n"

// gitSub returns the git subcommand, skipping the leading "-c k=v" pairs.
func gitSub(args []string) string {
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	if i < len(args) {
		return args[i]
	}
	return ""
}

// fakeDocker simulates git clone (creates the repo dir with files), an
// existing or missing buildx builder, and captures the Dockerfile (-f) at
// build time.
func fakeDocker(files map[string]string, builderExists bool, dockerfile *string) *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		switch {
		case c.Name == "git" && gitSub(c.Args) == "clone":
			dir := c.Args[len(c.Args)-1]
			_ = os.MkdirAll(dir, 0o750)
			for name, body := range files {
				_ = os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)
			}
		case c.Name == "git" && gitSub(c.Args) == "fetch":
			return "", errors.New("shallow fetch failed") // best effort: logged and ignored
		case c.Name == "git" && gitSub(c.Args) == "rev-parse":
			return fakeSha, nil
		case c.Name == "docker" && c.Args[0] == "buildx" && c.Args[1] == "inspect" && !builderExists:
			return "", errors.New("no builder \"cp-builder\" found")
		case c.Name == "docker" && c.Args[0] == "buildx" && c.Args[1] == "build":
			b, _ := os.ReadFile(argAfter(c.Args, "-f"))
			*dockerfile = string(b)
		}
		return "", nil
	}}
}

// pushErr runs BuildAndPush for the tests that only look at its error.
func pushErr(b Builder, ctx context.Context, s Spec) error {
	_, err := b.BuildAndPush(ctx, s)
	return err
}

// withClone makes the fake clone create the repo dir with a Dockerfile, as
// a real clone of such a repo does, before r's own handler runs: the build
// then takes the Detect dockerfile path without Railpack (Task 5 STAFF-6).
func withClone(r *testutil.FakeRunner) *testutil.FakeRunner {
	h := r.Handle
	r.Handle = func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "clone" {
			dir := c.Args[len(c.Args)-1]
			_ = os.MkdirAll(dir, 0o750)
			_ = os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
		}
		if h == nil {
			return "", nil
		}
		return h(c)
	}
	return r
}

func newBuilder(r *testutil.FakeRunner) Builder {
	return inPool(Builder{R: r, Name: "cp-builder", Memory: "2g", CPUs: 2, Log: slog.New(slog.DiscardHandler), Resolver: publicResolver})
}

// No build falls back to a shared builder: without a pool or a scope it
// stops before buildx runs.
func TestBuildAndPushRefusesWithoutBuilderScope(t *testing.T) {
	spec := func(t *testing.T) Spec {
		return Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "abc1234",
			ImageTag: "localhost:5001/svc:abc1234", WorkDir: filepath.Join(t.TempDir(), "dep1"), ServiceType: "app"}
	}
	for name, change := range map[string]func(*Builder){
		"no pool":  func(b *Builder) { b.Pool = nil },
		"no scope": func(b *Builder) { b.testScope = "" },
	} {
		t.Run(name, func(t *testing.T) {
			var dockerfile string
			r := fakeDocker(map[string]string{"Dockerfile": "FROM custom\n"}, false, &dockerfile)
			b := newBuilder(r)
			change(&b)
			err := pushErr(b, context.Background(), spec(t))
			if !errors.Is(err, ErrWorkerMisconfigured) {
				t.Fatalf("err = %v", err)
			}
			for _, c := range r.Commands() {
				if strings.Contains(c, "buildx") {
					t.Fatalf("buildx ran: %s", c)
				}
			}
		})
	}
	// A scope in the Spec decides the builder.
	var dockerfile string
	r := fakeDocker(map[string]string{"Dockerfile": "FROM custom\n"}, false, &dockerfile)
	b := newBuilder(r)
	s := spec(t)
	s.BuilderScope, s.BuilderWorkspace = BuilderScope("p2", "s9", 0), "w9"
	if err := pushErr(b, context.Background(), s); err != nil {
		t.Fatal(err)
	}
	want := "docker buildx build --builder " + b.Pool.Name(s.BuilderScope) + " "
	if !slices.ContainsFunc(r.Commands(), func(c string) bool { return strings.HasPrefix(c, want) }) || want == "docker buildx build --builder "+testBuilder+" " {
		t.Fatalf("commands %q", r.Commands())
	}
}

func TestBuildAndPushCreatesBuilder(t *testing.T) {
	var dockerfile string
	r := fakeDocker(map[string]string{"Dockerfile": "FROM custom\n"}, false, &dockerfile)
	wd := filepath.Join(t.TempDir(), "dep1")

	err := pushErr(newBuilder(r), context.Background(), Spec{
		RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "abc1234",
		ImageTag: "localhost:5001/svc:abc1234", WorkDir: wd, ServiceType: "app",
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(wd, "repo")
	safe := "-c protocol.allow=never -c protocol.https.allow=always -c credential.helper= -c core.askPass= -c core.hooksPath=/dev/null -c submodule.recurse=false -c transfer.bundleURI=false -c promisor.acceptFromServer=None -c fetch.recurseSubmodules=false"
	// Task 6a: clone and fetch connect to the checked address, no redirects.
	pin := "-c http.curloptResolve=example.com:443:" + publicAddr + " -c http.followRedirects=false -c http.proxy="
	want := []string{
		"git " + safe + " " + pin + " clone --depth 1 --single-branch --no-tags --branch main -- https://example.com/r.git " + repo,
		"git " + safe + " " + pin + " fetch --depth 50 --no-tags --end-of-options origin abc1234",
		"git " + safe + " switch --detach --end-of-options abc1234",
		"git " + safe + " rev-parse HEAD",
		"docker buildx inspect " + testBuilder,
		"docker buildx create --name " + testBuilder + " --driver docker-container --driver-opt memory=2g --driver-opt cpu-period=100000 --driver-opt cpu-quota=200000 --bootstrap",
		"docker buildx build --builder " + testBuilder + " --progress plain --provenance=false --sbom=false -f " + filepath.Join(repo, "Dockerfile") + " --load -t localhost:5001/svc:abc1234 " + repo,
		"docker push localhost:5001/svc:abc1234",
	}
	if got := r.Commands(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", strings.Join(got, "\n"))
	}
	if dockerfile != "FROM custom\n" {
		t.Fatalf("Dockerfile at build time:\n%s", dockerfile)
	}
	if _, err := os.Stat(wd); !os.IsNotExist(err) {
		t.Fatal("work dir should be removed")
	}
}

func TestBuildAndPushReusesBuilder(t *testing.T) {
	var dockerfile string
	r := fakeDocker(map[string]string{"Dockerfile": "FROM custom"}, true, &dockerfile)
	err := pushErr(newBuilder(r), context.Background(), Spec{
		RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "main", ImageTag: "img:main", WorkDir: t.TempDir() + "/w", ServiceType: "app",
	})
	if err != nil || dockerfile != "FROM custom" {
		t.Fatalf("err=%v dockerfile=%q", err, dockerfile)
	}
	for _, c := range r.Commands() {
		if strings.HasPrefix(c, "docker buildx create") {
			t.Fatal("existing builder must be reused")
		}
	}
}

func TestBuildAndPushStopsOnBuildFailure(t *testing.T) {
	r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "rev-parse" {
			return fakeSha, nil
		}
		if c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "build" {
			return "", errors.New("build broke")
		}
		return "", nil
	}})
	err := pushErr(newBuilder(r), context.Background(), Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "abc1234", ImageTag: "i:abc1234", WorkDir: t.TempDir() + "/w", ServiceType: "app"})
	if err == nil || !strings.Contains(err.Error(), "build broke") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range r.Commands() {
		if strings.HasPrefix(c, "docker push") {
			t.Fatal("must not push after failed build")
		}
	}
}

// SEC-1 / CTO-7: a Dockerfile symlink out of the checkout fails the build
// before docker runs, and nothing is written through it. (The generated
// Dockerfile that once could be written through such a link is gone since
// Task 13 step 5; nothing writes into the clone any more.)
func TestBuildAndPushRefusesEscapingDockerfileSymlink(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "victim")
	for _, typ := range []string{"app", "docker"} {
		r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
			if c.Name == "git" && gitSub(c.Args) == "rev-parse" {
				return fakeSha, nil
			}
			if c.Name == "git" && gitSub(c.Args) == "clone" {
				repo := c.Args[len(c.Args)-1]
				_ = os.MkdirAll(repo, 0o750)
				if err := os.Symlink(outside, filepath.Join(repo, "Dockerfile")); err != nil {
					t.Fatal(err)
				}
			}
			return "", nil
		}}
		err := pushErr(newBuilder(r), context.Background(), Spec{
			RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "abc1234", ImageTag: "img:abc1234", WorkDir: t.TempDir() + "/w", ServiceType: typ,
		})
		if !errors.Is(err, ErrSymlinkEscape) {
			t.Fatalf("%s: err = %v", typ, err)
		}
		if ranDocker(r) {
			t.Fatalf("%s: docker ran: %v", typ, r.Commands())
		}
		if _, err := os.Lstat(outside); !os.IsNotExist(err) {
			t.Fatalf("%s: symlink target was created: %v", typ, err)
		}
	}
}

var rejectedSources = []Spec{
	{RepoURL: "file:///etc", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "ext::sh -c id", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "ssh://git@h/x", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "git@github.com:x/y.git", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "http://h/x", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://-oProxyCommand=x/y", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://h/x y", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://h/x\u2028y", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://h/x\u00a0y", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://\uff48/x", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://h/x\u202ey", Branch: "main", CommitSha: "abc1234"},
	{RepoURL: "https://h/x", Branch: "--upload-pack=x", CommitSha: "abc1234"},
	{RepoURL: "https://h/x", Branch: "-b", CommitSha: "abc1234"},
	{RepoURL: "https://h/x", Branch: "a..b", CommitSha: "abc1234"},
	{RepoURL: "https://h/x", Branch: "a/", CommitSha: "abc1234"},
	{RepoURL: "https://h/x", Branch: "x.lock", CommitSha: "abc1234"},
	{RepoURL: "https://h/x", Branch: "main", CommitSha: "--upload-pack=touch /tmp/pwn"},
	{RepoURL: "https://h/x", Branch: "main", CommitSha: "-x12"},
	{RepoURL: "https://h/x", Branch: "main", CommitSha: "ab"},
	{RepoURL: "https://h/x", Branch: "main", CommitSha: "a..bc"},
	{RepoURL: "https://h/x", Branch: "main", CommitSha: "feature/x"},
}

func TestBuildAndPushRejectsUnsafeSource(t *testing.T) {
	for _, s := range rejectedSources {
		r := &testutil.FakeRunner{}
		s.ImageTag, s.WorkDir, s.ServiceType = "img:abc1234", t.TempDir()+"/w", "docker"
		err := pushErr(newBuilder(r), context.Background(), s)
		if !errors.Is(err, gitsrc.ErrInvalid) {
			t.Errorf("%+v: err = %v", s, err)
		}
		if cmds := r.Commands(); len(cmds) != 0 {
			t.Errorf("%+v: ran commands %v", s, cmds)
		}
		if _, err := os.Stat(s.WorkDir); !os.IsNotExist(err) {
			t.Errorf("%+v: work dir was touched", s)
		}
	}
}

func TestBuildAndPushHidesRepoCredentials(t *testing.T) {
	for _, url := range []string{"https://user:ghp_SECRET1@example.com/r.git", "https://ghp_TOKEN2@example.com/r.git"} {
		var logs bytes.Buffer
		r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
			if c.Name == "git" && gitSub(c.Args) == "clone" {
				return "", errors.New("fatal: unable to access '" + url + "/': 403")
			}
			return "", nil
		}}
		b := newBuilder(r)
		b.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		err := pushErr(b, context.Background(), Spec{RepoURL: url, Branch: "main", CommitSha: "abc1234", ImageTag: "img:abc1234", WorkDir: t.TempDir() + "/w", ServiceType: "app"})
		if err == nil || strings.Contains(err.Error(), "ghp_") || strings.Contains(logs.String(), "ghp_") {
			t.Fatalf("leak: err=%v logs=%s", err, logs.String())
		}

		// success run: logs carry the redacted form only
		logs.Reset()
		var df string
		b = newBuilder(fakeDocker(map[string]string{"Dockerfile": "FROM x\n"}, true, &df))
		b.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		if err := pushErr(b, context.Background(), Spec{RepoURL: url, Branch: "main", CommitSha: "abc1234", ImageTag: "img:abc1234", WorkDir: t.TempDir() + "/w", ServiceType: "app"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(logs.String(), "ghp_") || !strings.Contains(logs.String(), "****@example.com") {
			t.Fatalf("logs: %s", logs.String())
		}
	}
}

func TestBuildAndPushReturnsContextErrorOnCloneFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		cancel()
		return "", errors.New("signal: killed")
	}}
	err := pushErr(newBuilder(r), ctx, Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "abc1234", ImageTag: "img:abc1234", WorkDir: t.TempDir() + "/w", ServiceType: "app"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// gitSpec is an app build (with withClone, of a repo with a Dockerfile):
// these tests are about git, refs, the buildx builder, push and scrubbing,
// which every build shares. Until Task 13 step 5 they ran as a legacy nodejs
// build (Task 5 STAFF-6: they are the only coverage of buildx-create,
// buildx-build and push failure scrubbing).
func gitSpec(ref string) Spec {
	return Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: ref, ImageTag: "img:" + ref, ServiceType: "app"}
}

func countSub(cmds []string, sub string) int {
	n := 0
	for _, c := range cmds {
		if strings.Contains(c, " "+sub+" ") || strings.HasSuffix(c, " "+sub) {
			n++
		}
	}
	return n
}

func TestBuildAndPushSwitchFailureFails(t *testing.T) {
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "switch" {
			return "", errors.New("fatal: invalid reference: abc1234 for https://u:ghp_SW@example.com/r.git")
		}
		return "", nil
	}}
	s := gitSpec("abc1234")
	s.RepoURL = "https://u:ghp_SW@example.com/r.git"
	s.WorkDir = t.TempDir() + "/w"
	err := pushErr(newBuilder(r), context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "git switch") || strings.Contains(err.Error(), "ghp_") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range r.Commands() {
		if strings.HasPrefix(c, "docker") {
			t.Fatalf("docker ran after failed switch: %s", c)
		}
	}
}

func TestBuildAndPushSwitchFailureReturnsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if gitSub(c.Args) == "switch" {
			cancel()
			return "", errors.New("signal: killed")
		}
		return "", nil
	}}
	s := gitSpec("abc1234")
	s.WorkDir = t.TempDir() + "/w"
	if err := pushErr(newBuilder(r), ctx, s); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildAndPushVerifiesSha(t *testing.T) {
	run := func(ref, revParse string) (*testutil.FakeRunner, error) {
		r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
			if gitSub(c.Args) == "rev-parse" {
				return revParse + "\n", nil
			}
			return "", nil
		}})
		s := gitSpec(ref)
		s.WorkDir = t.TempDir() + "/w"
		return r, pushErr(newBuilder(r), context.Background(), s)
	}
	if _, err := run("abc1234", "ffffffff00000000000000000000000000000000"); err == nil || !strings.Contains(err.Error(), "rev-parse") {
		t.Fatalf("mismatch must fail, err = %v", err)
	}
	if _, err := run("ABC1234", "abc1234000000000000000000000000000000000"); err != nil {
		t.Fatalf("case-insensitive match: %v", err)
	}
	if r, err := run("v1.2.3", ""); err != nil || countSub(r.Commands(), "rev-parse") != 0 || countSub(r.Commands(), "switch") != 1 {
		t.Fatalf("tag ref: err=%v cmds=%v", err, r.Commands())
	}
	for _, ref := range []string{"main", "HEAD"} {
		r, err := run(ref, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, sub := range []string{"fetch", "switch", "rev-parse"} {
			if n := countSub(r.Commands(), sub); n != 0 {
				t.Errorf("ref %s ran %s", ref, sub)
			}
		}
	}
}

// blockingRunner blocks every git call until its ctx is done, like a hung clone.
type blockingRunner struct {
	gitStep string // subcommand that blocks
	calls   []string
}

func (r *blockingRunner) Run(ctx context.Context, _ string, name string, args ...string) (string, error) {
	r.calls = append(r.calls, name)
	if name == "git" && gitSub(args) == r.gitStep {
		<-ctx.Done()
		return "", errors.New("signal: killed")
	}
	if name == "git" && gitSub(args) == "rev-parse" {
		return fakeSha, nil
	}
	return "", nil
}

func TestBuildAndPushGitStepTimesOut(t *testing.T) {
	for _, step := range []string{"clone", "switch"} {
		r := &blockingRunner{gitStep: step}
		b := inPool(Builder{R: r, Name: "cp-builder", Memory: "2g", CPUs: 2, Log: slog.New(slog.DiscardHandler), Resolver: publicResolver, gitStepTimeout: 50 * time.Millisecond})
		s := gitSpec("abc1234")
		s.WorkDir = t.TempDir() + "/w"
		done := make(chan error, 1)
		go func() { done <- pushErr(b, context.Background(), s) }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "git "+step) || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("%s: err = %v", step, err)
			}
			if errors.Is(err, context.Canceled) {
				t.Fatalf("%s: step timeout must not look like caller cancellation", step)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: step did not time out", step)
		}
		for _, c := range r.calls {
			if c == "docker" {
				t.Fatalf("%s: docker ran after timeout", step)
			}
		}
	}
}

func TestStepTimeoutDefaults(t *testing.T) {
	if (Builder{}).stepTimeout() != 5*time.Minute || pushTimeout != 10*time.Minute {
		t.Fatal("default git step timeout is 5 min, push 10 min")
	}
}

// SEC-6: every error BuildAndPush returns is scrubbed, not just clone.
func TestBuildAndPushScrubsEveryReturnedError(t *testing.T) {
	url := "https://user:ghp_SECRET1@example.com/r.git?token=ghp_QTOK"
	for _, failing := range []string{"fetch-ignored", "buildx-inspect-create", "build", "push"} {
		r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
			leak := errors.New("boom " + url + " ghp_SECRET1 ghp_QTOK")
			switch {
			case c.Name == "git" && gitSub(c.Args) == "rev-parse":
				return fakeSha, nil
			case failing == "buildx-inspect-create" && c.Name == "docker" && c.Args[1] == "inspect":
				return "", errors.New("no builder")
			case failing == "buildx-inspect-create" && c.Name == "docker" && c.Args[1] == "create":
				return "", leak
			case failing == "build" && c.Name == "docker" && c.Args[1] == "build":
				return "", leak
			case failing == "push" && c.Name == "docker" && c.Args[0] == "push":
				return "", leak
			}
			return "", nil
		}})
		s := gitSpec("abc1234")
		s.RepoURL, s.WorkDir = url, t.TempDir()+"/w"
		err := pushErr(newBuilder(r), context.Background(), s)
		if failing == "fetch-ignored" {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || strings.Contains(err.Error(), "ghp_") || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("%s: err = %v", failing, err)
		}
	}
}

func TestBuildAndPushScrubsFetchWarning(t *testing.T) {
	var logs bytes.Buffer
	url := "https://user:ghp_SECRET1@example.com/r.git"
	r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		switch gitSub(c.Args) {
		case "fetch":
			return "", errors.New("fatal: unable to access '" + url + "/': 403")
		case "rev-parse":
			return fakeSha, nil
		}
		return "", nil
	}})
	b := newBuilder(r)
	b.Log = slog.New(slog.NewJSONHandler(&logs, nil))
	s := gitSpec("abc1234")
	s.RepoURL, s.WorkDir = url, t.TempDir()+"/w"
	if err := pushErr(b, context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "ghp_") || !strings.Contains(logs.String(), "git fetch failed") {
		t.Fatalf("logs: %s", logs.String())
	}
}

func TestBuildAndPushRejectsBadImageTag(t *testing.T) {
	for _, tag := range []string{
		"-oops/svc:abc1234",        // option-like registry value
		"localhost:5001/svc:other", // does not end in the ref
		"localhost:5001/svc",       // no tag at all
		"UPPER/svc:abc1234",        // docker refs start lower-case alnum
		"reg/svc:abc1234 --push",   // whitespace
		"reg/\u00e9/svc:abc1234",   // non-ASCII
		strings.Repeat("a", 260) + ":abc1234",
		"",
	} {
		r := &testutil.FakeRunner{}
		s := gitSpec("abc1234")
		s.ImageTag, s.WorkDir = tag, t.TempDir()+"/w"
		err := pushErr(newBuilder(r), context.Background(), s)
		if !errors.Is(err, gitsrc.ErrInvalid) {
			t.Errorf("tag %q: err = %v", tag, err)
		} else if tag != "" && strings.Contains(err.Error(), tag) {
			t.Errorf("tag %q echoed: %v", tag, err)
		}
		if cmds := r.Commands(); len(cmds) != 0 {
			t.Errorf("tag %q ran %v", tag, cmds)
		}
	}
}

// The Node API sends commitSha "main" whatever the Branch; that placeholder
// means the tip of the cloned branch, never a ref to fetch.
func TestBuildAndPushLegacyDefaultRef(t *testing.T) {
	cases := []struct {
		name, branch, ref string
		wantWarn          bool
		fetch, sw, rev    int
		wantErr           bool
	}{
		{name: "master branch, legacy main", branch: "master", ref: "main", wantWarn: true},
		{name: "main branch, main", branch: "main", ref: "main"},
		{name: "HEAD", branch: "master", ref: "HEAD"},
		{name: "hex ref", branch: "master", ref: "abc1234", fetch: 1, sw: 1, rev: 1},
		{name: "tag on master branch fails", branch: "master", ref: "v1.2", fetch: 1, sw: 1, wantErr: true},
		{name: "feature branch ref", branch: "master", ref: "feature-x", fetch: 1, sw: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
				switch {
				case c.Name == "git" && gitSub(c.Args) == "clone":
					dir := c.Args[len(c.Args)-1]
					_ = os.MkdirAll(dir, 0o750)
					_ = os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
				case c.Name == "git" && gitSub(c.Args) == "fetch":
					return "", errors.New("shallow fetch failed")
				case c.Name == "git" && gitSub(c.Args) == "switch" && tc.wantErr:
					return "", errors.New("fatal: invalid reference")
				case c.Name == "git" && gitSub(c.Args) == "rev-parse":
					return fakeSha, nil
				}
				return "", nil
			}}
			var logs bytes.Buffer
			b := newBuilder(r)
			b.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			s := gitSpec(tc.ref)
			s.Branch = tc.branch
			s.WorkDir = t.TempDir() + "/w"
			err := pushErr(b, context.Background(), s)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			cmds := r.Commands()
			if !slices.ContainsFunc(cmds, func(c string) bool { return strings.Contains(c, "--branch "+tc.branch+" ") }) {
				t.Errorf("clone did not use --branch %s: %v", tc.branch, cmds)
			}
			for sub, want := range map[string]int{"fetch": tc.fetch, "switch": tc.sw, "rev-parse": tc.rev} {
				if n := countSub(cmds, sub); n != want {
					t.Errorf("%s ran %d times, want %d: %v", sub, n, want, cmds)
				}
			}
			built := slices.ContainsFunc(cmds, func(c string) bool {
				return strings.Contains(c, "buildx build") && strings.Contains(c, " -t img:"+tc.ref+" ")
			})
			if built == tc.wantErr {
				t.Errorf("build ran = %v, wantErr %v: %v", built, tc.wantErr, cmds)
			}
			if got := strings.Contains(logs.String(), "legacy default ref"); got != tc.wantWarn {
				t.Errorf("legacy warn logged = %v, want %v (%s)", got, tc.wantWarn, logs.String())
			}
		})
	}
}

// STAFF-2: a hung buildx must not run until the activity's StartToClose.
// The build step has its own deadline and reports ErrBuildTimeout.
// hangingBuild hangs buildx until its ctx ends and answers rev-parse; the
// rest goes to the FakeRunner (STAFF-3: no embedding).
func hangingBuild(f *testutil.FakeRunner) hookRunner {
	return hookRunner{inner: f, hook: func(ctx context.Context, name string, args []string) (bool, string, error) {
		switch {
		case isBuildxArgs(name, args):
			<-ctx.Done()
			return true, "", errors.New("docker buildx: signal: killed")
		case name == "git" && gitSub(args) == "rev-parse":
			return true, fakeSha, nil
		}
		return false, "", nil
	}}
}

func TestBuildAndPushBuildTimesOut(t *testing.T) {
	f := withClone(&testutil.FakeRunner{})
	b := newBuilder(f)
	b.R = hangingBuild(f)
	b.BuildTimeout = 50 * time.Millisecond
	s := gitSpec("main")
	s.WorkDir = t.TempDir() + "/w"
	done := make(chan error, 1)
	go func() { done <- pushErr(b, context.Background(), s) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrBuildTimeout) || !strings.Contains(err.Error(), "docker buildx build: timed out after 50ms") {
			t.Fatalf("err = %v", err)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("a build timeout must not look like the caller's context ending")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("build did not time out")
	}
	if slices.ContainsFunc(f.Commands(), func(c string) bool { return strings.HasPrefix(c, "docker push") }) {
		t.Fatal("push ran after a build timeout")
	}
}

func TestBuildTimeoutDefault(t *testing.T) {
	if (Builder{}).buildTimeout() != 20*time.Minute || DefaultBuildTimeout != 20*time.Minute {
		t.Fatal("default build timeout is 20 min")
	}
}

// Plan 4 P2-7 fix round (SEC-1): docker push runs with PushEnv (the registry
// client context); buildx keeps the operator's env.
func TestBuildAndPushUsesThePushEnv(t *testing.T) {
	var dockerfile string
	r := fakeDocker(map[string]string{"Dockerfile": "FROM custom"}, true, &dockerfile)
	b := newBuilder(r)
	b.PushEnv = map[string]string{"DOCKER_CONFIG": "/tmp/cp-docker-x/registry"}
	if err := pushErr(b, context.Background(), Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "main",
		ImageTag: "localhost:5001/svc:main", WorkDir: t.TempDir() + "/w", ServiceType: "app"}); err != nil {
		t.Fatal(err)
	}
	pushed := false
	for _, c := range r.Calls() {
		switch {
		case strings.HasPrefix(c.String(), "docker push"):
			pushed = true
			if c.Env["DOCKER_CONFIG"] != "/tmp/cp-docker-x/registry" {
				t.Fatalf("push env %v", c.Env)
			}
		case strings.HasPrefix(c.String(), "docker buildx") && c.Env["DOCKER_CONFIG"] != "":
			t.Fatalf("buildx got the registry config: %v", c.Env)
		}
	}
	if !pushed {
		t.Fatalf("no push in %v", r.Commands())
	}
}
