package build

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

const (
	fakeCloneToken = "ghs_fakeCloneTokenValue000000001" // gitleaks:allow
	linkedRepoID   = int64(55)
	linkedInstID   = int64(100)
	linkedCloneURL = "https://github.com/octo/app.git"
)

func basicForm(tok string) string {
	return base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
}

// leaks are the forms that must never show up (Review Focus 4).
func leaks(tok string) []string {
	return []string{tok, basicForm(tok), strings.TrimRight(basicForm(tok), "="), "x-access-token:"}
}

func wantNoLeak(t *testing.T, where, text string) {
	t.Helper()
	for _, f := range leaks(fakeCloneToken) {
		if strings.Contains(text, f) {
			t.Fatalf("%s holds %q:\n%s", where, f, text)
		}
	}
}

// fakeTokens is a TokenSource. revoked records each revoked token and
// whether its context was still usable.
type fakeTokens struct {
	mu        sync.Mutex
	repo      github.Repo
	tok       github.Token
	err       error
	revokeErr error
	minted    [][2]int64
	revoked   []string
	revokeCtx []error
	deadline  time.Duration
	onRevoke  func()
}

func newFakeTokens() *fakeTokens {
	return &fakeTokens{tok: github.NewToken(fakeCloneToken, time.Now().Add(time.Hour)),
		repo: github.Repo{ID: linkedRepoID, FullName: "octo/app", HTMLURL: "https://github.com/octo/app", CloneURL: linkedCloneURL}}
}

func (f *fakeTokens) CloneToken(_ context.Context, inst, repo int64) (github.Token, github.Repo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.minted = append(f.minted, [2]int64{inst, repo})
	return f.tok, f.repo, f.err
}

func (f *fakeTokens) Revoke(ctx context.Context, tok github.Token) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, tok.Value())
	f.revokeCtx = append(f.revokeCtx, ctx.Err())
	if d, ok := ctx.Deadline(); ok {
		f.deadline = time.Until(d)
	}
	if f.onRevoke != nil {
		f.onRevoke()
	}
	return f.revokeErr
}

// linkedSpec is a build of a GitHub-linked service.
func linkedSpec(t *testing.T) Spec {
	s := appSpec(t, store.TypeApp)
	s.RepoURL, s.GithubInstallationID, s.GithubRepoID = linkedCloneURL, linkedInstID, linkedRepoID
	return s
}

func linkedRepoSpec(t *testing.T) RepoSpec {
	s := repoSpec(t)
	s.RepoURL, s.GithubInstallationID, s.GithubRepoID = linkedCloneURL, linkedInstID, linkedRepoID
	return s
}

func okRunner() *testutil.FakeRunner {
	return withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "rev-parse" {
			return fakeSha, nil
		}
		return "", nil
	}})
}

// forBuildAndDetect runs fn for both entry points with a linked service.
func forBuildAndDetect(t *testing.T, fn func(t *testing.T, run func(context.Context, Builder) error)) {
	t.Helper()
	t.Run("build", func(t *testing.T) {
		fn(t, func(ctx context.Context, b Builder) error { return pushErr(b, ctx, linkedSpec(t)) })
	})
	t.Run("detect", func(t *testing.T) {
		fn(t, func(ctx context.Context, b Builder) error { _, err := b.DetectRepo(ctx, linkedRepoSpec(t)); return err })
	})
}

// Only clone and fetch get the credential, minted once for the service's own
// installation and repository; an unlinked service mints nothing.
func TestCloneUsesTokenForGithubOnly(t *testing.T) {
	r, ts := okRunner(), newFakeTokens()
	b := newRailpackBuilder(r)
	b.Tokens = ts
	s := linkedSpec(t)
	s.Log = &recordSink{}
	s.BuildEnv, s.CommitShaEnv = map[string]string{"API_KEY": "a-value-0123456789"}, "INFRAPILOT_GIT_COMMIT_SHA"
	if err := pushErr(b, context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ts.minted, [][2]int64{{linkedInstID, linkedRepoID}}) {
		t.Fatalf("minted %v", ts.minted)
	}
	var authed []string
	for _, c := range r.Calls() {
		if c.GitAuth {
			authed = append(authed, gitSub(c.Args))
			if !strings.Contains(strings.Join(c.Args, " "), "http.followRedirects=false") || !c.Stream {
				t.Fatalf("authenticated step not pinned or not streamed: %+v", c)
			}
		}
		wantNoLeak(t, "call", fmt.Sprintf("%s %v", c, c.Env))
	}
	if !slices.Equal(authed, []string{"clone", "fetch"}) {
		t.Fatalf("authenticated steps %q, want clone and fetch", authed)
	}

	r, ts = newDetectRunner(t, "express", "express", nil).FakeRunner, newFakeTokens()
	b = newRailpackBuilder(r)
	b.Tokens = ts
	if _, err := b.DetectRepo(context.Background(), linkedRepoSpec(t)); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Calls() {
		if c.GitAuth != (c.Name == "git" && gitSub(c.Args) == "clone") {
			t.Fatalf("detect call %+v", c)
		}
	}
	if len(ts.minted) != 1 || len(ts.revoked) != 1 {
		t.Fatalf("detect minted %v revoked %v", ts.minted, ts.revoked)
	}

	r, ts = okRunner(), newFakeTokens()
	b = newBuilder(r)
	b.Tokens = ts
	s = linkedSpec(t)
	s.GithubRepoID = 0 // unlinked: a public github.com repo, the integration on
	if err := pushErr(b, context.Background(), s); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Calls() {
		if c.GitAuth {
			t.Fatalf("unlinked service authenticated: %+v", c)
		}
	}
	if len(ts.minted)+len(ts.revoked) != 0 {
		t.Fatal("unlinked service minted a token")
	}
}

// headerRunner is a runner whose RunGit checks the credential it is given.
type headerRunner struct {
	*testutil.FakeRunner
	headers *[]string
}

func (h headerRunner) RunGit(ctx context.Context, dir string, auth *runtime.GitAuth, out io.Writer, args ...string) error {
	*h.headers = append(*h.headers, auth.Header())
	return h.FakeRunner.RunGit(ctx, dir, auth, out, args...)
}

func TestCloneHeader(t *testing.T) {
	var headers []string
	b := newBuilder(okRunner())
	b.R = headerRunner{okRunner(), &headers}
	b.Tokens = newFakeTokens()
	if err := pushErr(b, context.Background(), linkedSpec(t)); err != nil {
		t.Fatal(err)
	}
	want := "Authorization: Basic " + basicForm(fakeCloneToken)
	if !slices.Equal(headers, []string{want, want}) {
		t.Fatalf("headers %q", headers)
	}
}

// Review Focus 4: a git that fails (or warns) with the credential in its
// output leaks it into no log, error, result or .git/config. The failing
// fetch is logged by the worker, the failing clone is returned.
func TestCloneTokenNeverLeaks(t *testing.T) {
	forms := "fatal: header Authorization: Basic " + basicForm(fakeCloneToken) + " token " + fakeCloneToken +
		"\nremote: x-access-token:" + fakeCloneToken + "@github.com " + basicForm(fakeCloneToken) + "\n"
	for _, failing := range []string{"clone", "fetch", "switch", ""} {
		for _, entry := range []string{"build", "detect"} {
			t.Run(entry+" failing "+failing, func(t *testing.T) {
				var gitConfig string
				r := withClone(&testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
					if c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "build" {
						return forms, nil // a build step that somehow prints it
					}
					if c.Name != "git" {
						return "", nil
					}
					switch gitSub(c.Args) {
					case failing:
						return forms, runtime.NewExitError(128, forms, "git "+failing+": exit status 128: "+forms)
					case "rev-parse":
						return fakeSha, nil
					}
					return forms, nil
				}})
				sink := &recordSink{}
				var slogs bytes.Buffer
				b := newBuilder(r)
				b.Log = slog.New(slog.NewJSONHandler(&slogs, &slog.HandlerOptions{Level: slog.LevelDebug}))
				ts := newFakeTokens()
				ts.revokeErr = errors.New("revoke installation token: 500 " + fakeCloneToken)
				wd := ""
				ts.onRevoke = func() { gitConfig = readTree(t, wd) }
				b.Tokens = ts

				var res any
				var err error
				if entry == "build" {
					s := linkedSpec(t)
					s.Log, wd = sink, s.WorkDir
					res, err = b.BuildAndPush(context.Background(), s)
				} else {
					s := linkedRepoSpec(t)
					wd = s.WorkDir
					res, err = b.DetectRepo(context.Background(), s)
				}
				wantFail := failing == "clone" || failing == "switch" && entry == "build"
				if (err != nil) != wantFail {
					t.Fatalf("err = %v", err)
				}
				if err != nil {
					wantNoLeak(t, "error", fmt.Sprintf("%v %+v %#v", err, err, err))
					for e := err; e != nil; e = errors.Unwrap(e) {
						wantNoLeak(t, "error chain", e.Error())
					}
				}
				lines := strings.Join(sink.all(), "\n")
				if entry == "build" && !strings.Contains(lines, "[clone] ") {
					t.Fatalf("git's output is not in the build log: %q", lines)
				}
				wantNoLeak(t, "build log", lines)
				wantNoLeak(t, "worker log", slogs.String())
				if failing == "fetch" && entry == "build" && !strings.Contains(slogs.String(), "git fetch failed") {
					t.Fatalf("worker log: %s", slogs.String())
				}
				if !strings.Contains(slogs.String(), `"installationId":100`) {
					t.Fatalf("a failed revoke is not logged: %s", slogs.String())
				}
				wantNoLeak(t, "work dir", gitConfig)
				j, _ := json.Marshal(res)
				wantNoLeak(t, "result", fmt.Sprintf("%+v %s", res, j))
			})
		}
	}
}

// readTree is the content of every file under dir.
func readTree(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				t.Error(rerr)
			}
			out.WriteString(p + "\n")
			out.Write(b)
		}
		return nil
	})
	return out.String()
}

// The token is revoked once however the call ends, on a context that
// outlives the caller's and is bounded; a build revokes it before any tenant
// code runs.
func TestRevokeOnEveryExit(t *testing.T) {
	check := func(t *testing.T, ts *fakeTokens) {
		t.Helper()
		if !slices.Equal(ts.revoked, []string{fakeCloneToken}) || ts.revokeCtx[0] != nil ||
			ts.deadline <= 0 || ts.deadline > revokeTimeout {
			t.Fatalf("revoked %d times, ctx %v, deadline %s", len(ts.revoked), ts.revokeCtx, ts.deadline)
		}
	}
	forBuildAndDetect(t, func(t *testing.T, run func(context.Context, Builder) error) {
		t.Run("success", func(t *testing.T) {
			r, ts := okRunner(), newFakeTokens()
			var later bool
			ts.onRevoke = func() {
				for _, c := range r.Calls() {
					later = later || c.Name != "git"
				}
			}
			b := newBuilder(r)
			b.Tokens = ts
			if err := run(context.Background(), b); err != nil {
				t.Fatal(err)
			}
			check(t, ts)
			if later {
				t.Fatal("the token outlived the git steps")
			}
		})
		t.Run("clone fails", func(t *testing.T) {
			ts := newFakeTokens()
			b := newBuilder(&testutil.FakeRunner{Handle: func(testutil.Call) (string, error) { return "", errors.New("boom") }})
			b.Tokens = ts
			if err := run(context.Background(), b); err == nil {
				t.Fatal("want an error")
			}
			check(t, ts)
		})
		t.Run("cancelled", func(t *testing.T) {
			ts := newFakeTokens()
			ctx, cancel := context.WithCancel(context.Background())
			b := newBuilder(&testutil.FakeRunner{Handle: func(testutil.Call) (string, error) { cancel(); return "", ctx.Err() }})
			b.Tokens = ts
			if err := run(ctx, b); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v", err)
			}
			check(t, ts)
		})
		t.Run("repository lookup fails after the mint", func(t *testing.T) {
			ts := newFakeTokens()
			ts.err = &github.AccessError{Op: "get repository", Status: 404}
			r := okRunner()
			b := newBuilder(r)
			b.Tokens = ts
			if err := run(context.Background(), b); !errors.Is(err, github.ErrAccessRevoked) || len(r.Calls()) != 0 {
				t.Fatalf("err = %v, calls %v", err, r.Commands())
			}
			check(t, ts)
		})
		t.Run("mint fails", func(t *testing.T) {
			ts := newFakeTokens()
			ts.tok, ts.err = github.Token{}, &github.UnavailableError{Op: "create installation token", Status: 502}
			r := okRunner()
			b := newBuilder(r)
			b.Tokens = ts
			if err := run(context.Background(), b); !errors.Is(err, github.ErrUnavailable) || len(r.Calls())+len(ts.revoked) != 0 {
				t.Fatalf("err = %v, calls %v, revoked %d", err, r.Commands(), len(ts.revoked))
			}
		})
	})
}

// T1-7, CTO-8: a linked service without a usable installation, or on a
// worker without the integration, fails before any command and never clones
// anonymously.
func TestUnlinkedServiceFailsBeforeClone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inst   int64
		tokens bool
		want   error
	}{
		{"no installation", 0, true, github.ErrAccessRevoked},
		{"no installation, integration off", 0, false, github.ErrAccessRevoked},
		{"integration off", linkedInstID, false, ErrGitHubMisconfigured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, ts := okRunner(), newFakeTokens()
			b := newBuilder(r)
			if tc.tokens {
				b.Tokens = ts
			}
			s, d := linkedSpec(t), linkedRepoSpec(t)
			s.GithubInstallationID, d.GithubInstallationID = tc.inst, tc.inst
			if err := pushErr(b, context.Background(), s); !errors.Is(err, tc.want) {
				t.Fatalf("build err = %v", err)
			}
			if _, err := b.DetectRepo(context.Background(), d); !errors.Is(err, tc.want) {
				t.Fatalf("detect err = %v", err)
			}
			if len(r.Calls())+len(ts.minted) != 0 {
				t.Fatalf("ran %v, minted %v", r.Commands(), ts.minted)
			}
		})
	}
	if !errors.Is(ErrGitHubMisconfigured, ErrWorkerMisconfigured) {
		t.Fatal("ErrGitHubMisconfigured must be a worker misconfiguration")
	}

	// A runner that cannot authenticate is refused too, not used without.
	b := newBuilder(okRunner())
	b.R, b.Tokens = plainRunner{okRunner()}, newFakeTokens()
	if err := pushErr(b, context.Background(), linkedSpec(t)); !errors.Is(err, ErrGitHubMisconfigured) {
		t.Fatalf("runner without RunGit: err = %v", err)
	}
}

// plainRunner has Run only.
type plainRunner struct{ r *testutil.FakeRunner }

func (p plainRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	return p.r.Run(ctx, dir, name, args...)
}

// T2-2: GitHub refusing the App itself is this server's fault, and an ERROR.
func TestAppAuthIsMisconfigured(t *testing.T) {
	forBuildAndDetect(t, func(t *testing.T, run func(context.Context, Builder) error) {
		var logs bytes.Buffer
		ts := newFakeTokens()
		ts.tok, ts.err = github.Token{}, &github.AppAuthError{Op: "create installation token"}
		b := newBuilder(okRunner())
		b.Tokens, b.Log = ts, slog.New(slog.NewTextHandler(&logs, nil))
		if err := run(context.Background(), b); !errors.Is(err, ErrGitHubMisconfigured) {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), "create installation token: 401") {
			t.Fatalf("log: %s", logs.String())
		}
	})
}

// A clone URL that is not exactly https://github.com/... never gets the
// header, whatever GitHub's answer says; nothing is cloned.
func TestNonGithubHostNeverGetsToken(t *testing.T) {
	forBuildAndDetect(t, func(t *testing.T, run func(context.Context, Builder) error) {
		for _, u := range []string{
			"https://gitlab.com/octo/app.git", "https://github.com.evil.example/octo/app.git", "https://www.github.com/octo/app.git",
			"https://github.com:8443/octo/app.git", "https://user@github.com/octo/app.git", "http://github.com/octo/app.git",
			"https://github.com/octo/app.git?x=1", "git://github.com/octo/app.git", "--upload-pack=x", "",
		} {
			r, ts := okRunner(), newFakeTokens()
			ts.repo.CloneURL = u
			b := newBuilder(r)
			b.Tokens = ts
			if err := run(context.Background(), b); !errors.Is(err, github.ErrAccessRevoked) {
				t.Fatalf("%q: err = %v", u, err)
			}
			if len(r.Calls()) != 0 || len(ts.revoked) != 1 {
				t.Fatalf("%q: ran %v, revoked %d", u, r.Commands(), len(ts.revoked))
			}
		}
	})
}

// A linked repository that git cannot find is lost access, not "private
// repositories are not supported"; a missing branch stays what it is. A
// refused credential is retried: GitHub can refuse a token it minted a moment
// ago (Task 5 review, STAFF-R1). So is a 403 that does not say access is
// refused, since GitHub also answers 403 to rate limits (STAFF-R4).
func TestLinkedCloneFailures(t *testing.T) {
	forBuildAndDetect(t, func(t *testing.T, run func(context.Context, Builder) error) {
		for stderr, want := range map[string]error{
			"remote: Repository not found.":                                  github.ErrAccessRevoked,
			"fatal: repository 'https://github.com/octo/app.git/' not found": github.ErrAccessRevoked,
			// Both: the not-found answer is the specific one.
			"remote: Repository not found.\nfatal: Authentication failed for 'https://github.com/octo/app.git/'": github.ErrAccessRevoked,
			"fatal: could not read Username for 'https://github.com'":                                            github.ErrUnavailable,
			"fatal: Authentication failed for 'https://github.com/octo/app.git/'":                                github.ErrUnavailable,
			"remote: Write access to repository not granted.\n" + git403:                                         github.ErrAccessRevoked,
			"remote: Permission to octo/app.git denied to x[bot].\n" + git403:                                    github.ErrAccessRevoked,
			git403: github.ErrUnavailable,
			"remote: You have exceeded a secondary rate limit.\n" + git403: github.ErrUnavailable,
			"fatal: Remote branch nope not found in upstream origin":       ErrRepoUnreachable,
			"The requested URL returned error: 301":                        ErrRepoUnreachable,
			"fatal: unable to access: The requested URL returned error: 5": nil,
		} {
			b := newBuilder(&testutil.FakeRunner{Handle: func(testutil.Call) (string, error) {
				return "", runtime.NewExitError(128, stderr, "git clone: exit status 128: "+stderr)
			}})
			b.Tokens = newFakeTokens()
			err := run(context.Background(), b)
			wantNoLeak(t, "error", fmt.Sprint(err))
			if err == nil || want != nil && !errors.Is(err, want) ||
				want == github.ErrUnavailable && errors.Is(err, github.ErrAccessRevoked) ||
				want == nil && (errors.Is(err, github.ErrAccessRevoked) || errors.Is(err, ErrRepoUnreachable)) {
				t.Fatalf("%q: err = %v, want %v", stderr, err, want)
			}
		}
	})
}

const git403 = "fatal: unable to access 'https://github.com/octo/app.git/': The requested URL returned error: 403"

// The same words from a repository that is not linked keep their meaning.
func TestUnlinkedCloneFailuresUnchanged(t *testing.T) {
	for stderr, unreachable := range map[string]bool{
		"fatal: could not read Username for 'https://github.com'":             true,
		"fatal: Authentication failed for 'https://github.com/octo/app.git/'": true,
		"remote: Write access to repository not granted.\n" + git403:          false,
		git403: false,
	} {
		b := newBuilder(&testutil.FakeRunner{Handle: func(testutil.Call) (string, error) {
			return "", runtime.NewExitError(128, stderr, "git clone: exit status 128: "+stderr)
		}})
		b.Tokens = newFakeTokens()
		s := linkedSpec(t)
		s.GithubInstallationID, s.GithubRepoID = 0, 0
		err := pushErr(b, context.Background(), s)
		if err == nil || errors.Is(err, ErrRepoUnreachable) != unreachable ||
			errors.Is(err, github.ErrAccessRevoked) || errors.Is(err, github.ErrUnavailable) {
			t.Fatalf("%q: err = %v", stderr, err)
		}
	}
}

// Task 5 review, SEC-R3: no verb and no slog form prints the credential,
// wherever the access is held.
func TestGitAccessNeverPrintsToken(t *testing.T) {
	b := newBuilder(okRunner())
	b.Tokens = newFakeTokens()
	a, err := b.openGitHub(context.Background(), linkedInstID, linkedRepoID, linkedCloneURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.scrubValues()) == 0 {
		t.Fatal("no scrub values")
	}
	b.access = a
	type byValue struct{ access gitAccess }
	type byPointer struct{ access *gitAccess }
	for _, v := range []any{a, *a, byValue{*a}, &byValue{*a}, byPointer{a}, &byPointer{a}, []*gitAccess{a}, []gitAccess{*a}, b, &b} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			text := fmt.Sprintf(verb, v)
			wantNoLeak(t, fmt.Sprintf("%s of %T", verb, v), text)
			if strings.Contains(text, fmt.Sprintf("%x", fakeCloneToken)) {
				t.Fatalf("%s of %T holds the token in hex: %s", verb, v, text)
			}
		}
		var buf bytes.Buffer
		slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "access", v)
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "access", v)
		wantNoLeak(t, fmt.Sprintf("slog of %T", v), buf.String())
	}
	for _, v := range []any{a, *a} {
		if got := fmt.Sprintf("%+v %s", v, v); got != "[REDACTED] [REDACTED]" {
			t.Fatalf("%T prints %q", v, got)
		}
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "access", v)
		if !strings.Contains(buf.String(), `"access":"[REDACTED]"`) {
			t.Fatalf("%T logs %s", v, buf.String())
		}
	}
}

// Review Focus 5: the current clone URL is used, and returned for the
// service only when it names another repository path, in the stored form.
func TestRenamedRepoURL(t *testing.T) {
	for _, tc := range []struct{ stored, clone, want string }{
		{"https://github.com/octo/app.git", "https://github.com/octo/app.git", ""},
		{"https://github.com/octo/app", "https://github.com/octo/app.git", ""},
		{"https://github.com/Octo/App/", "https://github.com/octo/app.git", ""},
		{"https://github.com/octo/old", "https://github.com/octo/app.git", "https://github.com/octo/app"},
		{"https://github.com/octo/old.git", "https://github.com/neworg/app.git", "https://github.com/neworg/app.git"},
		{"https://tok-value-1234@github.com/octo/old.git", "https://github.com/octo/app.git", "https://github.com/octo/app.git"},
	} {
		r, ts := okRunner(), newFakeTokens()
		ts.repo.CloneURL = tc.clone
		b := newBuilder(r)
		b.Tokens = ts
		s := linkedSpec(t)
		s.RepoURL = tc.stored
		res, err := b.BuildAndPush(context.Background(), s)
		if err != nil || res.RepoURL != tc.want {
			t.Fatalf("%s -> %s: RepoURL %q, err %v, want %q", tc.stored, tc.clone, res.RepoURL, err, tc.want)
		}
		if c := r.Calls()[0]; !slices.Contains(c.Args, tc.clone) || slices.Contains(c.Args, tc.stored) && tc.stored != tc.clone {
			t.Fatalf("cloned %v, want %s", c.Args, tc.clone)
		}
	}
}

// The GitHub calls of a preview come out of the clone's minute, so the run
// still fits DetectBudget.
func TestDetectGithubCallsShareTheCloneBudget(t *testing.T) {
	b := Builder{gitStepTimeout: DetectCloneTimeout}
	b.spendGitBudget(12 * time.Second)
	if b.stepTimeout() != DetectCloneTimeout-12*time.Second {
		t.Fatalf("step timeout %s", b.stepTimeout())
	}
	b.spendGitBudget(time.Hour)
	if b.stepTimeout() != minGitStepTimeout {
		t.Fatalf("step timeout %s, want the minimum", b.stepTimeout())
	}
}
