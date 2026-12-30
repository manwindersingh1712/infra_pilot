package build

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// Task 7: clone, prepare, buildx and push output reach the build log with
// their prefixes, the hints as [hint] lines, every line scrubbed of the
// variable values, the token, the cache-key, the secrets-hash and worker
// paths. buildx runs with --progress plain.
func TestBuildAndPushStreamsScrubbedBuildLog(t *testing.T) {
	const val = "s3ntinel-VALUE-9f"
	r := newDetectRunner(t, "express", "express", nil)
	h := r.Handle
	var hash string
	r.Handle = func(c testutil.Call) (string, error) {
		out, err := h(c)
		switch {
		case c.Name == "git" && gitSub(c.Args) == "clone":
			return "Cloning into '" + c.Args[len(c.Args)-1] + "'...\n", err
		case isPrepare(c):
			return "↳ Detected Node\n", err
		case c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "build":
			hash = argValue(c.Args, "secrets-hash=")
			ck := argValue(c.Args, "cache-key=")
			return "#5 [install] RUN --mount=type=cache,id=" + ck + "-npm-install npm ci\n#6 echo " + val +
				"\n#7 secrets-hash " + hash + "\n#8 -f " + argAfter(c.Args, "-f") + "\n", err
		case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "push":
			return "abc1234: digest: sha256:00 size: 1\n", err
		}
		return out, err
	}
	var logs bytes.Buffer
	sink := &recordSink{}
	s := appSpec(t, store.TypeApp)
	s.BuildEnv = map[string]string{"MY_SECRET": val}
	s.Log = sink
	b := secretsBuilder(r.FakeRunner, &logs)
	res, err := b.BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	lines := sink.all()
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"build: [clone] Cloning into '<repo>'...",
		"build: [detect] ↳ Detected Node",
		"build: [build] #5 [install] RUN --mount=type=cache,id=[redacted]-npm-install npm ci",
		"build: [build] #6 echo [redacted]",
		"build: [build] #7 secrets-hash [redacted]",
		"build: [build] #8 -f <workdir>/detect/railpack-plan.json",
		"build: [push] abc1234: digest: sha256:00 size: 1",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	for _, h := range res.Detect.Hints {
		if !slices.Contains(lines, "build: [hint] "+h) {
			t.Errorf("hint %q not in the log", h)
		}
	}
	for _, leak := range []string{val, CacheKey(testCacheSecret, "svc1"), s.WorkDir} {
		if strings.Contains(text, leak) {
			t.Fatalf("%q leaked:\n%s", leak, text)
		}
	}
	if hash == "" || strings.Contains(text, hash) {
		t.Fatalf("secrets-hash %q not set or leaked", hash)
	}
	if !slices.Contains(r.Calls()[len(r.Calls())-2].Args, "plain") {
		t.Fatal("buildx without --progress plain")
	}
	for _, c := range r.Calls() {
		if c.Name == "docker" && c.Args[0] == "buildx" && c.Args[1] == "build" && !c.Stream {
			t.Fatal("buildx did not stream")
		}
	}
}

// Without a sink (Spec.Log nil) the build still runs; nothing to show.
func TestBuildAndPushNilLog(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	if _, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), appSpec(t, store.TypeApp)); err != nil {
		t.Fatal(err)
	}
}

// git's words for a missing or private repo and for a refused redirect map
// to a non-retryable *RepoUnreachableError with fixed text, read from the
// structured stderr (STAFF-12), never git's own message.
func TestCloneRepoUnreachable(t *testing.T) {
	for stderr, want := range map[string]string{
		"remote: Repository not found.\nfatal: repository 'https://github.com/o/nope/' not found": ReasonRepoNotFound,
		"fatal: Authentication failed for 'https://gitlab.com/o/r.git/'":                          ReasonRepoNotFound,
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled":      ReasonRepoNotFound,
		"fatal: unable to access 'https://x/r/': The requested URL returned error: 301":           ReasonRepoRedirect,
		"fatal: unable to access 'https://x/r/': The requested URL returned error: 308":           ReasonRepoRedirect,
		// PROD-2: a missing branch (clone --branch) or ref.
		"warning: Could not find remote branch main to clone.\nfatal: Remote branch main not found in upstream origin": ReasonBranchNotFound,
		"fatal: couldn't find remote ref refs/heads/dev":                                                               ReasonBranchNotFound,
	} {
		r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
			if c.Name == "git" && gitSub(c.Args) == "clone" {
				return "", runtime.NewExitError(128, stderr, "git clone: exit status 128: "+stderr)
			}
			return "", nil
		}})
		sink := &recordSink{}
		s := gitSpec("main")
		s.WorkDir, s.Log = t.TempDir()+"/w", sink
		err := pushErr(newBuilder(r), context.Background(), s)
		var ru *RepoUnreachableError
		if !errors.As(err, &ru) || ru.Reason != want || !errors.Is(err, ErrRepoUnreachable) {
			t.Fatalf("%q: err = %v, want reason %q", stderr, err, want)
		}
		if err.Error() != "repo_unreachable: "+want {
			t.Fatalf("message %q", err.Error())
		}
	}
	// Other failures (a 500, a network error) stay retryable and scrubbed.
	r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "clone" {
			st := "fatal: unable to access 'https://x/r/': The requested URL returned error: 500"
			return "", runtime.NewExitError(128, st, "git clone: exit status 128: "+st)
		}
		return "", nil
	}})
	s := gitSpec("main")
	s.WorkDir = t.TempDir() + "/w"
	if err := pushErr(newBuilder(r), context.Background(), s); err == nil || errors.Is(err, ErrRepoUnreachable) {
		t.Fatalf("500: err = %v", err)
	}
}

// Task 5 SEC-4: a clone error can name worker paths; it is scrubbed before
// it becomes the activity's error (the [error] line).
func TestCloneErrorIsScrubbed(t *testing.T) {
	wd := filepath.Join(t.TempDir(), "w")
	r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "clone" {
			st := "fatal: could not create work tree dir '" + wd + "/repo': No space left on device"
			return "", runtime.NewExitError(128, st, "git clone: exit status 128: "+st)
		}
		return "", nil
	}})
	s := gitSpec("main")
	s.WorkDir = wd
	err := pushErr(newBuilder(r), context.Background(), s)
	if err == nil || strings.Contains(err.Error(), wd) || !strings.Contains(err.Error(), "<repo>") {
		t.Fatalf("err = %v", err)
	}
}

// Task 6a SEC-R2-3: a refused host or a failed lookup writes nothing of the
// worker's own log (address, resolver error) to the build log; the typed
// error keeps its fixed text and its type.
func TestRefusedHostWritesNoWorkerLogLines(t *testing.T) {
	for name, tc := range map[string]struct {
		res  *staticResolver
		want func(error) bool
	}{
		"forbidden": {resolverOf("10.1.2.3"), func(err error) bool { return errors.Is(err, gitsrc.ErrHostForbidden) }},
		"lookup failed": {&staticResolver{err: &net.DNSError{Err: "server misbehaving", Server: "10.9.9.9:53", IsTemporary: true}},
			func(err error) bool { var re *gitsrc.ResolveError; return errors.As(err, &re) && !re.NotFound }},
		"nxdomain": {&staticResolver{err: &net.DNSError{Err: "no such host", Server: "10.9.9.9:53", IsNotFound: true}},
			func(err error) bool { var re *gitsrc.ResolveError; return errors.As(err, &re) && re.NotFound }},
	} {
		t.Run(name, func(t *testing.T) {
			r := withClone(&testutil.FakeRunner{})
			b := newBuilder(r)
			b.Resolver = tc.res
			sink := &recordSink{}
			s := gitSpec("main")
			s.WorkDir, s.Log = t.TempDir()+"/w", sink
			err := pushErr(b, context.Background(), s)
			if !tc.want(err) {
				t.Fatalf("err = %v (%T)", err, err)
			}
			if lines := sink.all(); len(lines) != 0 {
				t.Fatalf("build log got %q", lines)
			}
			if strings.Contains(err.Error(), "10.") {
				t.Fatalf("message %q names an address", err)
			}
			if len(r.Calls()) != 0 {
				t.Fatal("git ran")
			}
		})
	}
}

// STAFF-7: a failing clone's output reaches the [clone] lines scrubbed of
// the repo URL credentials and the work dir.
func TestCloneLinesScrubbed(t *testing.T) {
	const url = "https://x-access-token:ghp_abcdefgh12345@example.com/o/r.git"
	wd := filepath.Join(t.TempDir(), "w")
	r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "clone" {
			out := "Cloning into '" + wd + "/repo'...\nremote: Repository not found.\nfatal: repository '" + url + "/' not found\n"
			return out, runtime.NewExitError(128, "remote: Repository not found.", "git clone: exit status 128")
		}
		return "", nil
	}})
	sink := &recordSink{}
	s := gitSpec("main")
	s.RepoURL, s.WorkDir, s.Log = url, wd, sink
	if err := pushErr(newBuilder(r), context.Background(), s); !errors.Is(err, ErrRepoUnreachable) {
		t.Fatalf("err = %v", err)
	}
	text := strings.Join(sink.all(), "\n")
	if !strings.Contains(text, "[clone] remote: Repository not found.") || !strings.Contains(text, "<repo>") {
		t.Fatalf("log:\n%s", text)
	}
	if strings.Contains(text, "ghp_abcdefgh12345") || strings.Contains(text, wd) {
		t.Fatalf("leak:\n%s", text)
	}
}

// STAFF-9: the work dir's symlink-resolved form (/private/... on macOS) is
// masked in clone output too.
func TestCloneLinesMaskResolvedWorkDir(t *testing.T) {
	base := t.TempDir()
	real, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	wd := filepath.Join(link, "w") // through a symlink: resolves to real/w
	r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "clone" {
			return "Cloning into '" + filepath.Join(real, "w", "repo") + "'...\n", nil
		}
		if c.Name == "git" && gitSub(c.Args) == "rev-parse" {
			return fakeSha, nil
		}
		return "", nil
	}})
	sink := &recordSink{}
	s := gitSpec("main")
	s.WorkDir, s.Log = wd, sink
	_ = pushErr(newBuilder(r), context.Background(), s)
	text := strings.Join(sink.all(), "\n")
	if strings.Contains(text, real) || !strings.Contains(text, "<workdir>/repo") {
		t.Fatalf("log:\n%s", text)
	}
}
