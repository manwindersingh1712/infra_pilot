package workflows

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/github"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
	"infrapilot/internal/worker/build"
)

const ghFakeToken = "ghs_fakeWorkflowToken00000000001" // gitleaks:allow

var ghTestKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

// fakeGitHub is GitHub's API for one repository (id 55, installation 100).
type fakeGitHub struct {
	mu         sync.Mutex
	mintStatus int  // 0 = 201
	repoStatus int  // 0 = 200
	repoFails  int  // repoStatus applies to this many calls; 0 = all
	live       bool // the token is minted and not revoked
	cloneURL   string
	calls      []string
	mintBody   string
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, r.Method+" "+r.URL.Path)
	switch {
	case r.URL.Path == "/app/installations/100/access_tokens":
		body, _ := io.ReadAll(r.Body)
		g.mintBody = string(body)
		if g.mintStatus != 0 {
			w.WriteHeader(g.mintStatus)
			return
		}
		g.live = true
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"token":%q,"expires_at":%q}`, ghFakeToken, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case !g.live || r.Header.Get("Authorization") != "Bearer "+ghFakeToken:
		w.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/repositories/55":
		if g.repoStatus != 0 {
			w.WriteHeader(g.repoStatus)
			if g.repoFails--; g.repoFails == 0 {
				g.repoStatus = 0
			}
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":55,"full_name":"example/app","html_url":"https://github.com/example/app","clone_url":%q,"private":true}`, g.cloneURL)
	case r.Method == http.MethodDelete && r.URL.Path == "/installation/token":
		g.live = false
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *fakeGitHub) revoked() int { return g.count("DELETE /installation/token") }
func (g *fakeGitHub) minted() int  { return g.count("POST /app/installations/100/access_tokens") }

func (g *fakeGitHub) count(call string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if c == call {
			n++
		}
	}
	return n
}

// githubEnv is newEnv with the real builder on a fake runner and a fake
// GitHub.
func githubEnv(t *testing.T, gitOut string, gitErr error) (env, *fakeGitHub, *testutil.FakeRunner, *buildLogWriter) {
	t.Helper()
	e := newEnv(t)
	gh := &fakeGitHub{cloneURL: "https://github.com/example/app.git"}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		switch {
		case c.Name == "git" && slices.Contains(c.Args, "clone"):
			if gitErr != nil {
				return gitOut, gitErr
			}
			dir := c.Args[len(c.Args)-1]
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return "", err
			}
			return gitOut, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
		case c.Name == "git" && slices.Contains(c.Args, "rev-parse"):
			return strings.Repeat("a", 40) + "\n", nil
		}
		return "", nil
	}}
	b := build.Builder{R: r, Pool: testBuilderPool(r), Name: "test-builder", Memory: "1g", CPUs: 1, Log: e.acts.Log, Resolver: publicResolver{},
		CacheKeySecret: bytes.Repeat([]byte{2}, 32), SecretsHashKey: bytes.Repeat([]byte{3}, 32),
		Tokens: build.AppTokens{App: &github.App{ID: 1001, Key: ghTestKey(), BaseURL: srv.URL, HTTP: srv.Client()}}}
	e.acts.Builder, e.acts.Detector = b, b
	e.acts.Cfg.BuildWorkdir = t.TempDir()
	w := &buildLogWriter{}
	e.acts.BuildLogs, e.acts.BuildLogsFull = w, true
	return e, gh, r, w
}

// linkRepo links the service to repository 55 through installation 100 of
// its owner.
func (e env) linkRepo(t *testing.T, serviceID string) {
	t.Helper()
	ctx := context.Background()
	var userID string
	if err := pool.QueryRow(ctx, `SELECT p."ownerUserId" FROM "Service" s JOIN "Project" p ON p."id" = s."projectId" WHERE s."id" = $1`, serviceID).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkInstallation(ctx, userID, store.PersonalWorkspaceID(userID), store.GithubInstallation{InstallationID: 100, AccountLogin: "example", AccountType: "User"}); err != nil {
		t.Fatal(err)
	}
	repo, inst := int64(55), int64(100)
	if err := e.st.SetServiceGithub(ctx, serviceID, &repo, &inst, nil, false); err != nil {
		t.Fatal(err)
	}
}

func (e env) disconnect(t *testing.T) {
	t.Helper()
	if err := e.st.MarkInstallation(context.Background(), 100, store.InstallationRemoved); err != nil {
		t.Fatal(err)
	}
}

func noGithubLeak(t *testing.T, where, text string) {
	t.Helper()
	for _, f := range []string{ghFakeToken, strings.TrimRight(base64.StdEncoding.EncodeToString([]byte("x-access-token:"+ghFakeToken)), "="), "x-access-token:"} {
		if strings.Contains(text, f) {
			t.Fatalf("%s holds the credential:\n%s", where, text)
		}
	}
}

// githubBuild runs BuildImage and returns its output and error after checking
// that neither, nor any log, holds the credential.
func (e env) githubBuild(t *testing.T, j store.Job, w *buildLogWriter) (BuildOutput, error) {
	t.Helper()
	val, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	var out BuildOutput
	if err == nil {
		if gerr := val.Get(&out); gerr != nil {
			t.Fatal(gerr)
		}
		p, perr := converter.GetDefaultDataConverter().ToPayload(out)
		if perr != nil {
			t.Fatal(perr)
		}
		noGithubLeak(t, "activity result", string(p.Data))
	} else {
		// What Temporal writes to the history for a failed activity.
		f := temporal.GetDefaultFailureConverter().ErrorToFailure(err)
		noGithubLeak(t, "activity failure", f.String()+err.Error())
	}
	noGithubLeak(t, "build log", strings.Join(w.messages(), "\n"))
	noGithubLeak(t, "worker log", e.logBuf.String())
	return out, err
}

func (e env) githubDetect(t *testing.T, runID string) (DetectOutput, error) {
	t.Helper()
	val, err := e.run(t, e.acts.Detect, runID)
	var out DetectOutput
	if err == nil {
		if gerr := val.Get(&out); gerr != nil {
			t.Fatal(gerr)
		}
	} else {
		noGithubLeak(t, "activity failure", temporal.GetDefaultFailureConverter().ErrorToFailure(err).String())
	}
	noGithubLeak(t, "detect result", string(out.Result))
	noGithubLeak(t, "worker log", e.logBuf.String())
	return out, err
}

// A linked service builds and previews with a token narrowed to its
// repository and reading contents, which is revoked. Git echoing the
// credential reaches nothing Temporal, the tenant or the operator sees.
func TestGithubLinkedBuildAndDetect(t *testing.T) {
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + ghFakeToken))
	echo := "warning: Authorization: Basic " + basic + " " + ghFakeToken + " x-access-token:" + ghFakeToken + "\n"
	e, gh, r, w := githubEnv(t, echo, nil)
	j := e.job(t, store.TypeApp)
	e.linkRepo(t, j.ServiceID)
	if _, err := e.githubBuild(t, j, w); err != nil {
		t.Fatal(err)
	}
	if gh.revoked() != 1 || !r.Calls()[0].GitAuth {
		t.Fatalf("GitHub calls %q, first command %+v", gh.calls, r.Calls()[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(gh.mintBody), &body); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(body); got != "map[permissions:map[contents:read] repository_ids:[55]]" {
		t.Fatalf("token request %s", got)
	}
	if !strings.Contains(strings.Join(w.messages(), "\n"), "[clone] warning") {
		t.Fatalf("build log %q", w.messages())
	}

	runID, _, err := e.st.CreateDetectRun(context.Background(), j.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := e.githubDetect(t, runID); err != nil || out.Status != store.DetectDone {
		t.Fatalf("detect %+v %v", out, err)
	}
	if gh.revoked() != 2 {
		t.Fatalf("GitHub calls %q", gh.calls)
	}
}

// Review Focus 3: every way to lose access ends the build non-retryable with
// the reconnect sentence; GetJob's and ServiceGithubAccess's installation
// check is honoured before any command (T1-7).
func TestAccessRevokedNonRetryable(t *testing.T) {
	notFound := runtime.NewExitError(128, "remote: Repository not found.", "git clone: exit status 128: remote: Repository not found.")
	for name, tc := range map[string]struct {
		setup  func(*testing.T, env, *fakeGitHub, string)
		gitErr error
		ran    bool
	}{
		"installation removed": {setup: func(t *testing.T, e env, _ *fakeGitHub, _ string) { e.disconnect(t) }},
		"installation moved to another user": {setup: func(t *testing.T, e env, _ *fakeGitHub, serviceID string) {
			other := testutil.Seed(t, e.st, store.TypeApp)
			if _, err := pool.Exec(context.Background(), `UPDATE "GithubInstallation" SET "workspaceId" = $1`, store.PersonalWorkspaceID(other.UserID)); err != nil {
				t.Fatal(err)
			}
			if svc, err := e.st.GetService(context.Background(), serviceID); err != nil || svc.GithubInstallationID == nil {
				t.Fatalf("the stored id should still be there: %+v %v", svc, err)
			}
		}},
		"uninstalled":             {setup: func(_ *testing.T, _ env, g *fakeGitHub, _ string) { g.mintStatus = 404 }},
		"repository deselected":   {setup: func(_ *testing.T, _ env, g *fakeGitHub, _ string) { g.mintStatus = 422 }},
		"repository inaccessible": {setup: func(_ *testing.T, _ env, g *fakeGitHub, _ string) { g.repoStatus = 404 }},
		"repository forbidden":    {setup: func(_ *testing.T, _ env, g *fakeGitHub, _ string) { g.repoStatus = 403 }},
		"clone refused":           {setup: func(*testing.T, env, *fakeGitHub, string) {}, gitErr: notFound, ran: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, gh, r, w := githubEnv(t, "", tc.gitErr)
			j := e.job(t, store.TypeApp)
			e.linkRepo(t, j.ServiceID)
			runID, _, err := e.st.CreateDetectRun(context.Background(), j.ServiceID)
			if err != nil {
				t.Fatal(err)
			}
			tc.setup(t, e, gh, j.ServiceID)
			_, err = e.githubBuild(t, j, w)
			if !isNonRetryableType(err, "GithubAccessRevoked") || !strings.Contains(err.Error(), "github_access_revoked") {
				t.Fatalf("err = %v", err)
			}
			const line = "[error] Infra Pilot can no longer read this repository on GitHub. Reconnect it in Settings > Source. [github_access_revoked]"
			if m := w.messages(); m[len(m)-1] != line {
				t.Fatalf("build log %q", m)
			}
			out, err := e.githubDetect(t, runID)
			if err != nil || out.Status != store.DetectFailed {
				t.Fatalf("detect %+v %v", out, err)
			}
			if f := failure(t, out.Result); f.Code != "github_access_revoked" ||
				!slices.Equal(f.Hints, []string{"Infra Pilot can no longer read this repository on GitHub. Reconnect it in Settings > Source."}) {
				t.Fatalf("detect failure %+v", f)
			}
			if ran := len(r.Calls()) > 0; ran != tc.ran {
				t.Fatalf("commands %q", r.Commands())
			}
		})
	}
}

// T2-2, T1-7: GitHub refusing the App, or a worker without one, is the
// server's fault, with its own sentence, and nothing is cloned.
func TestGithubMisconfigured(t *testing.T) {
	for name, setup := range map[string]func(*env, *fakeGitHub){
		"app refused": func(_ *env, g *fakeGitHub) { g.mintStatus = 401 },
		"integration off": func(e *env, _ *fakeGitHub) {
			b := e.acts.Builder.(build.Builder)
			b.Tokens = nil
			e.acts.Builder, e.acts.Detector = b, b
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, gh, r, w := githubEnv(t, "", nil)
			j := e.job(t, store.TypeApp)
			e.linkRepo(t, j.ServiceID)
			runID, _, err := e.st.CreateDetectRun(context.Background(), j.ServiceID)
			if err != nil {
				t.Fatal(err)
			}
			setup(&e, gh)
			if _, err := e.githubBuild(t, j, w); !isNonRetryableType(err, "WorkerMisconfigured") {
				t.Fatalf("err = %v", err)
			}
			const sentence = "GitHub access on this server is misconfigured; this is not a problem with your repository."
			if m := w.messages(); m[len(m)-1] != "[error] "+sentence+" [worker_misconfigured]" {
				t.Fatalf("build log %q", m)
			}
			out, err := e.githubDetect(t, runID)
			if err != nil {
				t.Fatal(err)
			}
			if f := failure(t, out.Result); f.Code != "worker_misconfigured" || !slices.Equal(f.Hints, []string{sentence}) {
				t.Fatalf("detect failure %+v", f)
			}
			if len(r.Calls()) != 0 || !strings.Contains(e.logBuf.String(), "level=ERROR") {
				t.Fatalf("commands %q, log %s", r.Commands(), e.logBuf.String())
			}
		})
	}
}

// GitHub being down is retried, and says so; the last attempt does not
// promise another.
func TestUnavailableRetryable(t *testing.T) {
	e, gh, r, w := githubEnv(t, "", nil)
	gh.mintStatus = 502
	j := e.job(t, store.TypeApp)
	e.linkRepo(t, j.ServiceID)
	_, err := e.githubBuild(t, j, w)
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.NonRetryable() || appErr.Type() != "GithubUnavailable" || len(r.Calls()) != 0 {
		t.Fatalf("err = %v, commands %q", err, r.Commands())
	}
	if m := w.messages(); m[len(m)-1] != "[error] GitHub did not answer; retrying. [github_unavailable]" {
		t.Fatalf("build log %q", m)
	}
	if got := failureLines(github.ErrUnavailable, err, true, true); len(got) != 1 || strings.Contains(strings.ToLower(got[0].Text), "retrying") ||
		!strings.HasSuffix(got[0].Text, "[github_unavailable]") {
		t.Fatalf("last attempt's line %+v", got)
	}
	runID, _, err := e.st.CreateDetectRun(context.Background(), j.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.githubDetect(t, runID); err == nil || isNonRetryable(err) {
		t.Fatalf("detect err = %v, want retryable", err)
	}
}

// retryPolicyInfo puts the build's retry policy in activity.GetInfo, as the
// server does and the SDK's test environment does not.
type retryPolicyInfo struct {
	interceptor.WorkerInterceptorBase
}

type retryPolicyInbound struct {
	interceptor.ActivityInboundInterceptorBase
}

type retryPolicyOutbound struct {
	interceptor.ActivityOutboundInterceptorBase
}

func (*retryPolicyInfo) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	i := &retryPolicyInbound{}
	i.Next = next
	return i
}

func (i *retryPolicyInbound) Init(out interceptor.ActivityOutboundInterceptor) error {
	o := &retryPolicyOutbound{}
	o.Next = out
	return i.Next.Init(o)
}

func (o *retryPolicyOutbound) GetInfo(ctx context.Context) activity.Info {
	info := o.Next.GetInfo(ctx)
	info.RetryPolicy = buildOptions().RetryPolicy
	return info
}

// runBuildWithRetries runs BuildImage under its real activity options.
func (e env) runBuildWithRetries(t *testing.T, j store.Job) error {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	wf := s.NewTestWorkflowEnvironment()
	wf.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{&retryPolicyInfo{}}})
	wf.RegisterActivity(e.acts)
	wf.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, buildOptions())
		return workflow.ExecuteActivity(ctx, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}).Get(ctx, nil)
	})
	return wf.GetWorkflowError()
}

// Task 5 review, STAFF-R1 and STAFF-R4: GitHub can refuse a token it minted a
// moment ago, and git's bare 403 can be a rate limit. Neither is lost access:
// the build is retried, each attempt with its own token, and only the last
// one stops promising another.
func TestFreshTokenRefusedIsRetried(t *testing.T) {
	git401 := "fatal: could not read Username for 'https://github.com': terminal prompts disabled"
	git403 := "fatal: unable to access 'https://github.com/example/app.git/': The requested URL returned error: 403"
	for name, tc := range map[string]struct {
		repoStatus int
		gitErr     error
	}{
		"api 401": {repoStatus: 401},
		"git 401": {gitErr: runtime.NewExitError(128, git401, "git clone: exit status 128: "+git401)},
		"git 403": {gitErr: runtime.NewExitError(128, git403, "git clone: exit status 128: "+git403)},
	} {
		t.Run(name, func(t *testing.T) {
			e, gh, _, w := githubEnv(t, "", tc.gitErr)
			gh.repoStatus = tc.repoStatus
			j := e.job(t, store.TypeApp)
			e.linkRepo(t, j.ServiceID)
			_, err := e.githubBuild(t, j, w)
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) || appErr.NonRetryable() || appErr.Type() != "GithubUnavailable" {
				t.Fatalf("err = %v", err)
			}
			if m := w.messages(); m[len(m)-1] != "[error] GitHub did not answer; retrying. [github_unavailable]" {
				t.Fatalf("build log %q", m)
			}
			runID, _, err := e.st.CreateDetectRun(context.Background(), j.ServiceID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.githubDetect(t, runID); err == nil || isNonRetryable(err) {
				t.Fatalf("detect err = %v, want retryable", err)
			}

			before := gh.minted()
			if err := e.runBuildWithRetries(t, j); err == nil {
				t.Fatal("no error after the last attempt")
			}
			attempts := int(buildOptions().RetryPolicy.MaximumAttempts)
			if n := gh.minted() - before; n != attempts || gh.revoked() != gh.minted() {
				t.Fatalf("%d tokens for %d attempts, GitHub calls %q", n, attempts, gh.calls)
			}
			if m := w.messages(); m[len(m)-1] != "[error] GitHub did not answer. Try deploying again in a few minutes. [github_unavailable]" {
				t.Fatalf("build log %q", m)
			}
		})
	}

	t.Run("accepted on the second attempt", func(t *testing.T) {
		e, gh, _, _ := githubEnv(t, "", nil)
		gh.repoStatus, gh.repoFails = 401, 1
		j := e.job(t, store.TypeApp)
		e.linkRepo(t, j.ServiceID)
		if err := e.runBuildWithRetries(t, j); err != nil {
			t.Fatal(err)
		}
		if gh.minted() != 2 || gh.revoked() != 2 {
			t.Fatalf("GitHub calls %q", gh.calls)
		}
	})
}

// Task 5 review, SEC-R2: a build of a repository the service is no longer
// linked to does not write that repository's URL over the service.
func TestRenamedURLNotStoredAfterRelink(t *testing.T) {
	other, inst := int64(77), int64(100)
	for name, link := range map[string][2]*int64{"relinked": {&other, &inst}, "unlinked": {nil, nil}} {
		t.Run(name, func(t *testing.T) {
			e, _, _, _ := githubEnv(t, "", nil)
			j := e.job(t, store.TypeApp)
			e.linkRepo(t, j.ServiceID)
			ctx := context.Background()
			before, err := e.st.GetService(ctx, j.ServiceID)
			if err != nil {
				t.Fatal(err)
			}
			fb := &fakeBuilder{res: build.BuildResult{RepoURL: "https://github.com/neworg/renamed.git"}}
			e.acts.Builder = changingBuilder{fb, func() {
				if err := e.st.SetServiceGithub(ctx, j.ServiceID, link[0], link[1], nil, false); err != nil {
					t.Fatal(err)
				}
			}}
			if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
				t.Fatal(err)
			}
			after, err := e.st.GetService(ctx, j.ServiceID)
			if err != nil || *after.RepoURL != *before.RepoURL {
				t.Fatalf("repo url %s -> %s, %v", *before.RepoURL, *after.RepoURL, err)
			}
		})
	}
}

// Review Focus 5: the service gets the repository's current URL, unless its
// owner changed it while the build ran.
func TestRenamedRepoUpdatesURL(t *testing.T) {
	e, gh, _, w := githubEnv(t, "", nil)
	j := e.job(t, store.TypeApp)
	e.linkRepo(t, j.ServiceID)
	url := func() string {
		t.Helper()
		svc, err := e.st.GetService(context.Background(), j.ServiceID)
		if err != nil {
			t.Fatal(err)
		}
		return *svc.RepoURL
	}
	gh.cloneURL = "https://github.com/neworg/renamed.git"
	if _, err := e.githubBuild(t, j, w); err != nil {
		t.Fatal(err)
	}
	if url() != gh.cloneURL || !strings.Contains(e.logBuf.String(), "URL updated") {
		t.Fatalf("repo url %s, log %s", url(), e.logBuf.String())
	}

	changed := "https://github.com/neworg/other"
	fb := &fakeBuilder{res: build.BuildResult{RepoURL: "https://github.com/neworg/again.git"}}
	e.acts.Builder = changingBuilder{fb, func() { e.setRepoURL(t, j.ServiceID, &changed) }}
	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
		t.Fatal(err)
	}
	if url() != changed {
		t.Fatalf("the owner's change was overwritten: %s", url())
	}
}

// changingBuilder runs during before it builds.
type changingBuilder struct {
	*fakeBuilder
	during func()
}

func (c changingBuilder) BuildAndPush(ctx context.Context, s build.Spec) (build.BuildResult, error) {
	c.during()
	return c.fakeBuilder.BuildAndPush(ctx, s)
}

// A public repository that is not linked builds anonymously, integration on:
// no GitHub call, no credential.
func TestUnlinkedRepoUnchanged(t *testing.T) {
	e, gh, r, w := githubEnv(t, "", nil)
	j := e.job(t, store.TypeApp)
	if _, err := e.githubBuild(t, j, w); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 0 {
		t.Fatalf("GitHub calls %q", gh.calls)
	}
	for _, c := range r.Calls() {
		if c.GitAuth {
			t.Fatalf("credential on %s", c)
		}
	}
}
