package workflows

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" // gitleaks:allow

func imageJob() store.Job {
	j := appJob()
	j.ServiceType, j.CommitSha = store.TypeImage, "latest"
	j.SourceImage = strp("nginx:alpine")
	j.Settings.Image = j.SourceImage
	return j
}

// Plan 4 P2-7: an image service pulls its image instead of building it:
// the pinned image reaches MarkBuilt and RunContainer, and no build runs.
func TestDeployImageServiceSkipsTheBuild(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	var pulled PullInput
	env.OnActivity(a.PullImage, mock.Anything, mock.Anything).Return(func(_ context.Context, in PullInput) (PullOutput, error) {
		tr.rec("pull", in)
		pulled = in
		return PullOutput{Image: "nginx@" + testDigest}, nil
	}).Once()
	var ran store.Job
	env.OnActivity(a.RunContainer, mock.Anything, mock.Anything).Return(func(_ context.Context, in RunInput) (RunResult, error) {
		tr.rec("run", in)
		ran = in.Job
		return RunResult{ContainerID: "c1", ContainerName: "cp-d1", ContainerPort: 8080}, nil
	}).Once()
	mockAll(env, tr, imageJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")

	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	want := []string{"claim:building", "pull", "built", "claim:deploying", "network", "run", "healthy", "route", "deployed", "retire", "logs"}
	if got := tr.get(); !slices.Equal(got, want) {
		t.Fatalf("steps:\n got %v\nwant %v", got, want)
	}
	if pulled != (PullInput{DeploymentID: "d1", ServiceID: "s1", Image: "nginx:alpine"}) {
		t.Fatalf("PullImage input %+v", pulled)
	}
	if ran.Image == nil || *ran.Image != "nginx@"+testDigest {
		t.Fatalf("RunContainer image %v", ran.Image)
	}
	for _, in := range tr.in() {
		if strings.HasPrefix(in, "built ") && !strings.Contains(in, `"Image":"nginx@`+testDigest+`"`) {
			t.Fatalf("MarkBuilt input %s", in)
		}
	}
}

// A history from before P2-7 (no "image-service" marker) keeps the build
// path, which fails for an image service as it always did.
func TestDeployImageServiceDefaultVersionBuilds(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	env.OnGetVersion("image-service", workflow.DefaultVersion, imageServiceVersion).Return(workflow.DefaultVersion)
	mockAll(env, tr, imageJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")
	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
	if !tr.has("build") || tr.has("pull") {
		t.Fatalf("steps %v", tr.get())
	}
}

// A non-retryable PullImage failure marks the deployment failed and starts
// nothing.
func TestDeployImagePullFailureMarksFailed(t *testing.T) {
	env, tr := newWorkflowEnv(), &trace{}
	var a *Activities
	env.OnActivity(a.PullImage, mock.Anything, mock.Anything).Return(PullOutput{}, nonRetryable("image not found", "ImageNotFound")).Once()
	mockAll(env, tr, imageJob())
	env.ExecuteWorkflow(DeployWorkflow, "d1")
	if !isNonRetryableType(env.GetWorkflowError(), "ImageNotFound") {
		t.Fatalf("err = %v", env.GetWorkflowError())
	}
	if tr.has("run") || tr.has("built") || !tr.has("failed") {
		t.Fatalf("steps %v", tr.get())
	}
}

func TestPullOptions(t *testing.T) {
	o := pullOptions()
	if o.StartToCloseTimeout != imagePullTimeout+time.Minute || o.HeartbeatTimeout != time.Minute || o.RetryPolicy.MaximumAttempts != pullMaxAttempts {
		t.Fatalf("pull = %+v", o)
	}
}

// fakeResolver answers LookupNetIP from a map; a missing host is a lookup
// error (an authoritative NXDOMAIN when notFound).
type fakeResolver struct {
	addrs    map[string][]netip.Addr
	notFound bool
}

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := f.addrs[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: f.notFound}
}

func registryResolver() fakeResolver {
	pub := []netip.Addr{netip.MustParseAddr("44.205.64.79")}
	return fakeResolver{addrs: map[string][]netip.Addr{"registry-1.docker.io": pub, "ghcr.io": pub,
		"evil.example": {netip.MustParseAddr("169.254.169.254")}}}
}

func imageEnv(t *testing.T) (env, store.Job, *buildLogWriter) {
	e := newEnv(t)
	e.acts.Resolver = registryResolver()
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	return e, e.job(t, store.TypeImage), w
}

func pulls(calls []string) bool {
	return slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "pull ") })
}

func TestPullImagePinsTheDigest(t *testing.T) {
	e, j, w := imageEnv(t)
	e.docker.digests = []string{"other@" + testDigest, "nginx@" + testDigest}
	val, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"})
	if err != nil {
		t.Fatal(err)
	}
	var out PullOutput
	mustT(t, val.Get(&out))
	if out.Image != "nginx@"+testDigest {
		t.Fatalf("image %q", out.Image)
	}
	if c := e.docker.calls; !slices.Contains(c, "pull nginx:alpine") || !slices.Contains(c, "digests nginx:alpine") {
		t.Fatalf("calls %v", c)
	}
	lines := w.messages()
	if !slices.Contains(lines, "[info] Pulling image nginx:alpine.") || !slices.Contains(lines, "[info] Pulled nginx@"+testDigest+".") {
		t.Fatalf("log %v", lines)
	}
}

func TestPullImageWithoutDigestKeepsTheTag(t *testing.T) {
	e, j, _ := imageEnv(t)
	val, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "ghcr.io/o/a:1"})
	if err != nil {
		t.Fatal(err)
	}
	var out PullOutput
	mustT(t, val.Get(&out))
	if out.Image != "ghcr.io/o/a:1" {
		t.Fatalf("image %q", out.Image)
	}
}

// SEC-5: the registry host is checked (shape, then DNS) before any pull;
// every refusal is non-retryable, writes one fixed [error] line and never
// reaches docker.
func TestPullImageRefusesBeforePulling(t *testing.T) {
	for _, c := range []struct{ image, typ, code string }{
		{"", "InvalidImage", "[invalid_image]"},
		{"Nginx", "InvalidImage", "[invalid_image]"},
		{"--all-tags", "InvalidImage", "[invalid_image]"},
		{"localhost:5001/other", "ImageHostForbidden", "[image_host_forbidden]"},
		{"reg:5001/other", "ImageHostForbidden", "[image_host_forbidden]"},
		{"10.0.0.5:5000/x", "ImageHostForbidden", "[image_host_forbidden]"},
		{"169.254.169.254/x", "ImageHostForbidden", "[image_host_forbidden]"},
		{"evil.example/x", "ImageHostForbidden", "[image_host_forbidden]"},
	} {
		e, j, w := imageEnv(t)
		_, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: c.image})
		if !isNonRetryableType(err, c.typ) {
			t.Errorf("%q: err = %v, want %s", c.image, err, c.typ)
		}
		if len(e.docker.calls) != 0 {
			t.Errorf("%q: docker calls %v", c.image, e.docker.calls)
		}
		lines := w.messages()
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "[error] ") || !strings.HasSuffix(lines[0], c.code) {
			t.Errorf("%q: log %v", c.image, lines)
		}
	}
}

func TestPullImageDNSFailures(t *testing.T) {
	e, j, _ := imageEnv(t)
	e.acts.Resolver = fakeResolver{notFound: true}
	_, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nope.example/x"})
	if !isNonRetryableType(err, "ImageRegistryNotFound") || len(e.docker.calls) != 0 {
		t.Fatalf("NXDOMAIN: %v %v", err, e.docker.calls)
	}
	e, j, _ = imageEnv(t)
	e.acts.Resolver = fakeResolver{}
	_, err = e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "flaky.example/x"})
	if err == nil || isNonRetryable(err) || len(e.docker.calls) != 0 {
		t.Fatalf("SERVFAIL must be retryable without a pull: %v %v", err, e.docker.calls)
	}
}

func TestPullImageClassifiesPullErrors(t *testing.T) {
	for msg, typ := range map[string]string{
		"docker pull: exit status 1: Error response from daemon: manifest for nginx:nope not found: manifest unknown": "ImageNotFound",
		"docker pull: exit status 1: Error response from daemon: pull access denied for x, repository does not exist": "ImageNotFound",
		"docker pull: exit status 1: no matching manifest for linux/arm64 in the manifest list entries":               "ImagePlatform",
		"docker pull: exit status 1: net/http: TLS handshake timeout":                                                 "",
	} {
		e, j, w := imageEnv(t)
		e.docker.pullErr = errors.New(msg)
		_, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:nope"})
		if typ == "" {
			if err == nil || isNonRetryable(err) {
				t.Errorf("%q: want retryable, got %v", msg, err)
			}
		} else if !isNonRetryableType(err, typ) {
			t.Errorf("%q: err = %v, want %s", msg, err, typ)
		}
		for _, l := range w.messages() {
			if strings.Contains(l, "daemon") || strings.Contains(l, "exit status") {
				t.Errorf("docker's text reached the log: %q", l)
			}
		}
	}
}

// RunContainer and PreDeploy pull an image service's (pinned) image again:
// the same registry guard runs first.
func TestImageServiceRunContainerGuardsThePull(t *testing.T) {
	e, j, _ := imageEnv(t)
	j.Image = strp("localhost:5001/other@" + testDigest)
	_, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
	if !isNonRetryableType(err, "ImageHostForbidden") || pulls(e.docker.calls) {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
	e, j, _ = imageEnv(t)
	j.Image = strp("nginx@" + testDigest)
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	s := e.docker.specs[0]
	if s.Image != "nginx@"+testDigest || s.ContainerPort != DefaultAppPort || s.Env["PORT"] != "8080" || s.Env["NODE_ENV"] != "" ||
		s.Env["INFRAPILOT_GIT_BRANCH"] != "" || s.Env["INFRAPILOT_PUBLIC_DOMAIN"] == "" || !slices.Equal(s.CapAdd, TenantCaps) {
		t.Fatalf("spec %+v", s)
	}
}

func TestImageServicePreDeployGuardsThePull(t *testing.T) {
	e, j, _ := imageEnv(t)
	j.Image = strp("evil.example/x@" + testDigest)
	j.Settings.PreDeployCommand = strp("true")
	_, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"})
	if !isNonRetryableType(err, "ImageHostForbidden") || len(e.docker.onceSpecs) != 0 || pulls(e.docker.calls) {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
}

// --- Plan 4 P2-7 fix round ---------------------------------------------

// STAFF-4: the real daemon messages (Docker 29.8, no credentials) of a
// private or missing image on ghcr.io and quay.io, a missing tag with the
// containerd store, and a 401 from the internal registry are ImageNotFound;
// a rate limit and network errors stay retryable.
func TestClassifyPullErrorRealMessages(t *testing.T) {
	for msg, typ := range map[string]string{
		// ghcr.io, private or missing repository:
		"docker pull: exit status 1: Error response from daemon: error from registry: denied\ndenied": "ImageNotFound",
		// quay.io, missing repository:
		`docker pull: exit status 1: Error response from daemon: unknown: failed to resolve reference "quay.io/x/none:none": unexpected status from HEAD request to https://quay.io/v2/x/none/manifests/none: 401 Unauthorized`: "ImageNotFound",
		// containerd image store, missing tag (quay.io, Docker Hub):
		`docker pull: exit status 1: Error response from daemon: failed to resolve reference "quay.io/prometheus/busybox:nope": quay.io/prometheus/busybox:nope: not found`: "ImageNotFound",
		`docker pull: exit status 1: Error response from daemon: failed to resolve reference "docker.io/library/nginx:nope": docker.io/library/nginx:nope: not found`:       "ImageNotFound",
		// a redirect to the authenticated internal registry (SEC-1):
		"docker pull: exit status 1: Error response from daemon: Head \"http://127.0.0.1:5001/v2/victim/manifests/main\": no basic auth credentials": "ImageNotFound",
		"docker pull: exit status 1: Error response from daemon: unauthorized: authentication required":                                              "ImageNotFound",
		// the older Hub wording:
		"docker pull: exit status 1: Error response from daemon: manifest for nginx:nope not found: manifest unknown": "ImageNotFound",
		"docker pull: exit status 1: no matching manifest for linux/arm64 in the manifest list entries":               "ImagePlatform",
		// retryable:
		"docker pull: exit status 1: Error response from daemon: toomanyrequests: You have reached your unauthenticated pull rate limit": "",
		"docker pull: exit status 1: net/http: TLS handshake timeout":                                                                    "",
		"docker pull: exit status 1: Error response from daemon: Get \"https://ghcr.io/v2/\": dial tcp: lookup ghcr.io: no such host":    "",
	} {
		got, _ := classifyPullError(msg)
		if got != typ {
			t.Errorf("%q: got %q, want %q", msg, got, typ)
		}
	}
}

// SEC-1/SEC-2: PullImage checks the internal registry, then pulls in the
// tenant client context; an open registry refuses the deploy with one fixed
// line and never pulls.
func TestPullImageUsesTheTenantContextAfterTheRegistryCheck(t *testing.T) {
	e, j, _ := imageEnv(t)
	e.docker.digests = []string{"nginx@" + testDigest}
	if _, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"}); err != nil {
		t.Fatal(err)
	}
	if c := e.docker.calls; len(c) < 2 || c[0] != "registry-check" || c[1] != "pull nginx:alpine" {
		t.Fatalf("calls %v", c)
	}
	if !slices.Equal(e.docker.tenantPulls, []string{"nginx:alpine"}) {
		t.Fatalf("tenant pulls %v", e.docker.tenantPulls)
	}
}

func TestPullImageRefusesAnOpenRegistry(t *testing.T) {
	e, j, w := imageEnv(t)
	e.docker.registryErr = runtime.ErrRegistryOpen
	_, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"})
	if !isNonRetryableType(err, "ImageServicesUnavailable") || pulls(e.docker.calls) {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
	want := "[error] Image services are turned off on this server until its internal registry requires authentication. [image_services_unavailable]"
	if lines := w.messages(); !slices.Equal(lines, []string{want}) {
		t.Fatalf("log %v", lines)
	}
	if !strings.Contains(e.logBuf.String(), "level=ERROR") {
		t.Fatalf("no ERROR for the operator: %s", e.logBuf.String())
	}

	// An unknown answer (registry down) is retryable and pulls nothing.
	e, j, _ = imageEnv(t)
	e.docker.registryErr = errors.New("internal registry check failed: connection refused")
	_, err = e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"})
	if err == nil || isNonRetryable(err) || pulls(e.docker.calls) {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
}

// RR-7: the in-activity open-registry check has its own cap (30 s, as at
// startup): a hung registry fails the attempt as retryable, pulls nothing,
// and does not wait for the heartbeat or StartToClose limit.
func TestRegistryCheckHasItsOwnTimeout(t *testing.T) {
	if registryProtectedTimeout != 30*time.Second {
		t.Fatalf("registryProtectedTimeout = %v, want 30s", registryProtectedTimeout)
	}
	old := registryProtectedTimeout
	registryProtectedTimeout = 50 * time.Millisecond
	t.Cleanup(func() { registryProtectedTimeout = old })

	e, j, _ := imageEnv(t)
	e.docker.registryHang = true
	start := time.Now()
	_, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"})
	if err == nil || isNonRetryable(err) || pulls(e.docker.calls) {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("the check took %v", d)
	}
	if !strings.Contains(e.logBuf.String(), "internal registry check failed") {
		t.Fatalf("no WARN: %s", e.logBuf.String())
	}

	// RunContainer's guarded pull uses the same check.
	e, _, _ = imageEnv(t)
	e.docker.registryHang = true
	if err := e.acts.pullGuarded(context.Background(), "svc-1", "nginx:alpine"); err == nil || isNonRetryable(err) || pulls(e.docker.calls) {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
}

// STAFF-2: a failed digest read is retryable (never a silent fallback to
// the tag); an empty or unmatched list keeps the tag with its own WARN.
func TestPullImageDigestReadFailureIsRetryable(t *testing.T) {
	e, j, w := imageEnv(t)
	e.docker.digestsErr = errors.New("docker image inspect: daemon busy")
	_, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"})
	if err == nil || isNonRetryable(err) {
		t.Fatalf("err %v", err)
	}
	for _, l := range w.messages() {
		if strings.HasPrefix(l, "[info] Pulled") {
			t.Fatalf("pulled line after a failed digest read: %v", w.messages())
		}
	}
	if !strings.Contains(e.logBuf.String(), "reading the pulled image's digests failed") {
		t.Fatalf("log %s", e.logBuf.String())
	}

	e, j, _ = imageEnv(t)
	e.docker.digests = []string{"other@" + testDigest}
	val, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: "nginx:alpine"})
	if err != nil {
		t.Fatal(err)
	}
	var out PullOutput
	mustT(t, val.Get(&out))
	if out.Image != "nginx:alpine" || !strings.Contains(e.logBuf.String(), "has no digest of its repository") {
		t.Fatalf("image %q log %s", out.Image, e.logBuf.String())
	}
}

// RunContainer: an image service's pull and docker run use the tenant
// context; a built image's do not.
func TestRunContainerTenantContext(t *testing.T) {
	e, j, _ := imageEnv(t)
	j.Image = strp("nginx@" + testDigest)
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if !e.docker.specs[0].Tenant || !slices.Equal(e.docker.tenantPulls, []string{"nginx@" + testDigest}) || !slices.Contains(e.docker.calls, "registry-check") {
		t.Fatalf("tenant %v pulls %v calls %v", e.docker.specs[0].Tenant, e.docker.tenantPulls, e.docker.calls)
	}

	e, j, _ = imageEnv(t)
	j.Image = strp("nginx@" + testDigest)
	e.docker.registryErr = runtime.ErrRegistryOpen
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); !isNonRetryableType(err, "ImageServicesUnavailable") || len(e.docker.specs) != 0 {
		t.Fatalf("open registry: err %v specs %v", err, e.docker.specs)
	}

	e = newEnv(t)
	a := e.job(t, store.TypeApp)
	a.Image = strp("localhost:5001/" + a.ServiceID + ":main")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: a, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if e.docker.specs[0].Tenant || len(e.docker.tenantPulls) != 0 || slices.Contains(e.docker.calls, "registry-check") {
		t.Fatalf("built image: tenant %v pulls %v calls %v", e.docker.specs[0].Tenant, e.docker.tenantPulls, e.docker.calls)
	}
}

// flakyResolver fails its first lookup (SERVFAIL), then answers.
type flakyResolver struct {
	fakeResolver
	mu    *sync.Mutex
	calls *int
}

func (f flakyResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	*f.calls++
	n := *f.calls
	f.mu.Unlock()
	if n == 1 {
		return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	}
	return f.fakeResolver.LookupNetIP(ctx, network, host)
}

// STAFF-1: PreDeploy guards per pull attempt, so a DNS blip is retried like
// the pull; a refusal returns at once. The pull and the one-shot container
// use the tenant context.
func TestImageServicePreDeployRetriesTheGuard(t *testing.T) {
	e, j, _ := imageEnv(t)
	n := 0
	e.acts.Resolver = flakyResolver{fakeResolver: registryResolver(), mu: &sync.Mutex{}, calls: &n}
	e.acts.Cfg.PreDeployPullBackoff = time.Millisecond
	j.Image = strp("nginx@" + testDigest)
	j.Settings.PreDeployCommand = strp("true")
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if n != 2 || !slices.Equal(e.docker.tenantPulls, []string{"nginx@" + testDigest}) || len(e.docker.onceSpecs) != 1 || !e.docker.onceSpecs[0].Tenant {
		t.Fatalf("lookups %d pulls %v once %+v", n, e.docker.tenantPulls, e.docker.onceSpecs)
	}

	e, j, _ = imageEnv(t)
	e.acts.Cfg.PreDeployPullBackoff = time.Millisecond
	e.docker.registryErr = runtime.ErrRegistryOpen
	j.Image = strp("nginx@" + testDigest)
	j.Settings.PreDeployCommand = strp("true")
	_, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"})
	if !isNonRetryableType(err, "ImageServicesUnavailable") || strings.Count(strings.Join(e.docker.calls, ","), "registry-check") != 1 || len(e.docker.onceSpecs) != 0 {
		t.Fatalf("err %v calls %v", err, e.docker.calls)
	}
}

// SEC-3: an image service's retired and torn-down containers go with their
// anonymous volumes; an app's keep them.
func TestImageServiceContainersRemovedWithVolumes(t *testing.T) {
	ctx := context.Background()
	for typ, want := range map[string]string{store.TypeImage: "remove-v ", store.TypeApp: "remove "} {
		e := newEnv(t)
		f := testutil.Seed(t, e.st, typ)
		old, _ := e.st.CreateDeployment(ctx, f.ServiceID, "latest")
		e.st.MarkDeployed(ctx, old.ID, store.DeployedInfo{ContainerID: "c", ContainerPort: 80})
		cur, _ := e.st.CreateDeployment(ctx, f.ServiceID, "latest")
		e.st.MarkDeployed(ctx, cur.ID, store.DeployedInfo{ContainerID: "c2", ContainerPort: 80})
		if _, err := e.run(t, e.acts.RetirePrevious, RetireInput{ServiceID: f.ServiceID, KeepDeploymentID: cur.ID}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(e.docker.calls, []string{want + "cp-" + old.ID}) {
			t.Fatalf("%s retire: %v", typ, e.docker.calls)
		}
		if err := e.st.SoftDeleteService(ctx, f.ServiceID); err != nil {
			t.Fatal(err)
		}
		e.docker.calls = nil
		if _, err := e.run(t, e.acts.TeardownService, TeardownInput{ServiceID: f.ServiceID}); err != nil {
			t.Fatal(err)
		}
		all := "rmservice " + f.ServiceID
		if typ == store.TypeImage {
			all = "rmservice-v " + f.ServiceID
		}
		if !slices.Equal(e.docker.calls, []string{want + "cp-" + cur.ID, all}) {
			t.Fatalf("%s teardown: %v", typ, e.docker.calls)
		}
	}
}

// GATE-STAFF-2: the deploy's failure cleanup removes a leftover pre-deploy
// container (cp-pre-<id>, created from the tenant image) with its anonymous
// volumes; the new app container keeps the per-type rule of RetirePrevious.
func TestRemoveContainerPreDeployWithVolumes(t *testing.T) {
	for name, want := range map[string]string{
		PreDeployContainerName("d1"): "remove-v cp-pre-d1",
		ContainerName("d1"):          "remove cp-d1",
	} {
		fd := &fakeDocker{}
		a := &Activities{Docker: fd}
		if err := a.RemoveContainer(context.Background(), name); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(fd.calls, []string{want}) {
			t.Fatalf("%s: %v", name, fd.calls)
		}
	}
}
