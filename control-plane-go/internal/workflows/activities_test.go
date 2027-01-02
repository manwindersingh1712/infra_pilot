package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lucsky/cuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/logs"
	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
	"infrapilot/internal/testutil"
	"infrapilot/internal/worker/build"
)

var pool *pgxpool.Pool

func TestMain(m *testing.M) { testutil.RunWithPostgres(m, &pool) }

type fakeDocker struct {
	mu        sync.Mutex
	calls     []string
	specs     []runtime.RunSpec
	volumes   map[string]bool
	probeFail int // failing probes before success; -1 = always fail
	// open, when set, decides Probe by port instead of probeFail (Task 9).
	open      map[int]bool
	openAfter map[int]int // port -> failing probes before it opens (with open)
	listening []int       // ListeningPorts result (reachable ports)
	loopback  []netip.AddrPort
	listenErr error
	stopped   bool                     // State reports exists, not running
	states    []runtime.ContainerState // State results in turn (the last repeats); overrides stopped
	stateN    int
	port      int
	exposed   []int // ExposedPorts result; nil means [port]
	portErr   error
	used      map[int]bool
	usedErr   error
	runErr    error
	removeErr map[string]int // name -> number of Remove calls that fail before one succeeds
	// Task 10: httpStatus answers HTTPProbe with that status on the port
	// (2xx is success); without an entry HTTPProbe decides like Probe.
	httpStatus map[int]int
	// RunOnce: onceSpecs/onceCmds record the calls; onceOut is written to
	// out, then onceCode and onceErr are returned.
	pullFail     int  // failing pulls before one succeeds; -1 = always fail
	pullWait     bool // Pull blocks until its context ends (Task 13 STAFF-3)
	onceTimeouts []time.Duration
	onceSpecs    []runtime.RunSpec
	onceCmds     [][]string
	onceOut      string
	onceCode     int
	onceErr      error
	releaseErr   error    // ReleaseAlias result (Plan 4 P2-3)
	execFail     int      // failing Exec calls before one succeeds; -1 = always fail (Plan 4 P2-4)
	pullErr      error    // every Pull returns it (Plan 4 P2-7)
	digests      []string // RepoDigests result (Plan 4 P2-7)
	// P2-7 fix round: digestsErr is RepoDigests' error; registryErr is
	// CheckRegistryProtected's answer; tenantPulls records PullTenant's images.
	digestsErr  error
	registryErr error
	tenantPulls []string
	// registryHang makes CheckRegistryProtected wait for its context (RR-7).
	registryHang bool
}

func (f *fakeDocker) RepoDigests(_ context.Context, image string) ([]string, error) {
	f.rec("digests " + image)
	return slices.Clone(f.digests), f.digestsErr
}

// PullTenant records "pull <image>" like Pull (the same failure knobs) and
// the image in tenantPulls.
func (f *fakeDocker) PullTenant(ctx context.Context, image string) error {
	f.mu.Lock()
	f.tenantPulls = append(f.tenantPulls, image)
	f.mu.Unlock()
	return f.Pull(ctx, image)
}

func (f *fakeDocker) CheckRegistryProtected(ctx context.Context) error {
	f.rec("registry-check")
	f.mu.Lock()
	hang, err := f.registryHang, f.registryErr
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return fmt.Errorf("internal registry check failed: %w", ctx.Err())
	}
	return err
}

func (f *fakeDocker) RemoveWithVolumes(_ context.Context, name string) error {
	f.rec("remove-v " + name)
	return nil
}

func (f *fakeDocker) RemoveServiceContainersWithVolumes(_ context.Context, serviceID string) error {
	f.rec("rmservice-v " + serviceID)
	return nil
}

func (f *fakeDocker) Exec(_ context.Context, container string, cmd []string) error {
	f.rec("exec " + container + " " + strings.Join(cmd, " "))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.execFail < 0 {
		return errors.New("exit status 1")
	}
	if f.execFail > 0 {
		f.execFail--
		return errors.New("exit status 1")
	}
	return nil
}

func (f *fakeDocker) ReleaseAlias(_ context.Context, network, alias, keepServiceID string) ([]string, error) {
	f.rec("release " + network + " " + alias + " keep " + keepServiceID)
	return nil, f.releaseErr
}

func (f *fakeDocker) HTTPProbe(ctx context.Context, network, host string, port int, path string) error {
	f.mu.Lock()
	code, ok := f.httpStatus[port]
	f.mu.Unlock()
	if !ok {
		err := f.Probe(ctx, network, host, port)
		f.rec(fmt.Sprintf("http %s:%d%s", host, port, path))
		return err
	}
	f.rec(fmt.Sprintf("http %s:%d%s", host, port, path))
	if code >= 200 && code < 300 {
		return nil
	}
	return fmt.Errorf("port %d: %w", port, &runtime.HTTPStatusError{Code: code})
}

func (f *fakeDocker) RunOnce(_ context.Context, s runtime.RunSpec, cmd []string, timeout time.Duration, out io.Writer) (int, error) {
	if err := s.Validate(); err != nil {
		return -1, err
	}
	f.mu.Lock()
	f.onceSpecs = append(f.onceSpecs, s)
	f.onceCmds = append(f.onceCmds, slices.Clone(cmd))
	f.onceTimeouts = append(f.onceTimeouts, timeout)
	o, code, err := f.onceOut, f.onceCode, f.onceErr
	f.mu.Unlock()
	f.rec("once " + s.Name)
	_, _ = io.WriteString(out, o)
	return code, err
}

func (f *fakeDocker) rec(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeDocker) Pull(ctx context.Context, image string) error {
	f.rec("pull " + image)
	if f.pullWait {
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pullErr != nil {
		return f.pullErr
	}
	if f.pullFail != 0 {
		if f.pullFail > 0 {
			f.pullFail--
		}
		return errors.New("docker pull: registry unavailable")
	}
	return nil
}
func (f *fakeDocker) DetectContainerPort(context.Context, string) (int, error) {
	f.rec("detect")
	return f.port, f.portErr
}

// ExposedPorts returns exposed when set, else the single detect port.
func (f *fakeDocker) ExposedPorts(context.Context, string) ([]int, error) {
	f.rec("exposed")
	if f.portErr != nil {
		return nil, f.portErr
	}
	if f.exposed != nil {
		return f.exposed, nil
	}
	return []int{f.port}, nil
}
func (f *fakeDocker) Run(_ context.Context, s runtime.RunSpec) (string, error) {
	if err := s.Validate(); err != nil { // the real Docker.Run validates first
		return "", err
	}
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.mu.Unlock()
	f.rec("run " + s.Name)
	if f.runErr != nil {
		return "", f.runErr
	}
	return "ctr-" + s.Name, nil
}
func (f *fakeDocker) Remove(_ context.Context, name string) error {
	f.rec("remove " + name)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr[name] > 0 {
		f.removeErr[name]--
		return errors.New("docker rm failed")
	}
	return nil
}
func (f *fakeDocker) EnsureNetwork(_ context.Context, name string) error {
	f.rec("network " + name)
	return nil
}
func (f *fakeDocker) VolumeExists(_ context.Context, name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.volumes[name]
}
func (f *fakeDocker) CreateVolume(_ context.Context, name string) error {
	f.mu.Lock()
	f.volumes[name] = true
	f.mu.Unlock()
	f.rec("create " + name)
	return nil
}
func (f *fakeDocker) CopyIntoVolume(_ context.Context, dir, volume string) error {
	f.rec("copy " + volume)
	return nil
}
func (f *fakeDocker) Probe(_ context.Context, _, host string, port int) error {
	f.mu.Lock()
	open := f.open
	f.mu.Unlock()
	if open != nil {
		f.rec(fmt.Sprintf("probe %s:%d", host, port))
		f.mu.Lock()
		if n, ok := f.openAfter[port]; ok {
			if n == 0 {
				open[port] = true
			} else {
				f.openAfter[port] = n - 1
			}
		}
		isOpen := open[port]
		f.mu.Unlock()
		if isOpen {
			return nil
		}
		return fmt.Errorf("port %d: %w", port, runtime.ErrNoAnswer)
	}
	f.rec("probe " + host)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.probeFail == -1 {
		return errors.New("connection refused")
	}
	if f.probeFail > 0 {
		f.probeFail--
		return errors.New("connection refused")
	}
	return nil
}
func (f *fakeDocker) ListeningPorts(_ context.Context, name string) (runtime.Listening, error) {
	f.rec("listening " + name)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listenErr != nil {
		return runtime.Listening{}, f.listenErr
	}
	return runtime.Listening{Ports: slices.Clone(f.listening), Loopback: slices.Clone(f.loopback)}, nil
}

func (f *fakeDocker) State(_ context.Context, name string) (runtime.ContainerState, error) {
	f.rec("state " + name)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.states) > 0 {
		st := f.states[min(f.stateN, len(f.states)-1)]
		f.stateN++
		return st, nil
	}
	return runtime.ContainerState{Exists: true, Running: !f.stopped}, nil
}

func (f *fakeDocker) UsedPorts(context.Context) (map[int]bool, error) {
	out := map[int]bool{}
	for p := range f.used {
		out[p] = true
	}
	return out, f.usedErr
}

func (f *fakeDocker) RemoveVolume(_ context.Context, name string) error {
	f.rec("rmvolume " + name)
	return nil
}

func (f *fakeDocker) RemoveServiceContainers(_ context.Context, serviceID string) error {
	f.rec("rmservice " + serviceID)
	return nil
}

type fakeRouter struct {
	routes  []string
	removed []string
	err     error // returned by UpsertRoute and RemoveRoute
}

func (f *fakeRouter) UpsertRoute(_ context.Context, serviceID, name string, port int) error {
	f.routes = append(f.routes, serviceID+"->"+name)
	return f.err
}
func (f *fakeRouter) RemoveRoute(_ context.Context, serviceID string) error {
	f.removed = append(f.removed, serviceID)
	return f.err
}
func (f *fakeRouter) RuntimeURL(serviceID string) string { return "http://" + serviceID + ".localhost" }

type fakeBuilder struct {
	specs  []build.Spec
	res    build.BuildResult
	err    error
	lines  []string // written to Spec.Log (Task 7)
	cancel bool     // return context.Canceled (STAFF-7)
	// notices are written to Spec.Log as Notice lines (fix round, ruling 2).
	notices []struct {
		msg string
		raw bool
	}
}

func (f *fakeBuilder) BuildAndPush(ctx context.Context, s build.Spec) (build.BuildResult, error) {
	f.specs = append(f.specs, s)
	if f.cancel {
		// What BuildAndPush returns when teardown cancels the workflow.
		return build.BuildResult{}, context.Canceled
	}
	for _, l := range f.lines {
		s.Log.Line(build.SourceBuild, l)
	}
	for _, n := range f.notices {
		s.Log.Notice(build.SourceBuild, n.msg, n.raw)
	}
	return f.res, f.err
}

type fakeLogs struct {
	started []string
	tailed  []string
	silent  bool // Tail finds no output
	tailErr error
}

func (f *fakeLogs) Tail(_ context.Context, deploymentID, containerID string) (int, error) {
	f.tailed = append(f.tailed, deploymentID+"/"+containerID)
	if f.silent || f.tailErr != nil {
		return 0, f.tailErr
	}
	return 1, nil
}

func (f *fakeLogs) Start(deploymentID, containerID string) {
	f.started = append(f.started, deploymentID+"/"+containerID)
}

type env struct {
	st      *store.Store
	logBuf  *bytes.Buffer
	metrics *metrics.Worker
	acts    *Activities
	docker  *fakeDocker
	router  *fakeRouter
	builder *fakeBuilder
	logs    *fakeLogs
}

func newEnv(t *testing.T) env {
	st := store.New(testutil.NeedDB(t, pool))
	box, err := secrets.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	logBuf := &bytes.Buffer{}
	mw := metrics.NewWorker()
	e := env{st: st, logBuf: logBuf, metrics: mw, docker: &fakeDocker{port: 8080, volumes: map[string]bool{}, used: map[int]bool{}},
		router: &fakeRouter{}, builder: &fakeBuilder{}, logs: &fakeLogs{}}
	e.acts = &Activities{
		Store: st, Secrets: box, Docker: e.docker, Router: e.router, Builder: e.builder, Logs: e.logs,
		Metrics: mw,
		Log:     slog.New(slog.NewTextHandler(logBuf, nil)),
		Cfg: ActivityConfig{
			RegistryHost: "reg:5001", BuildWorkdir: "/tmp/cp-builds", DefaultContainerPort: 3080,
			PortStart: 20000, PortEnd: 20010, LegacyVolumeRoot: t.TempDir(),
			HealthTimeout: 50 * time.Millisecond, HealthInterval: time.Millisecond,
		},
	}
	return e
}

func (e env) run(t *testing.T, fn any, args ...any) (converter.EncodedValue, error) {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	ae := s.NewTestActivityEnvironment()
	ae.RegisterActivity(e.acts)
	return ae.ExecuteActivity(fn, args...)
}

func (e env) job(t *testing.T, serviceType string) store.Job {
	t.Helper()
	ctx := context.Background()
	f := testutil.Seed(t, e.st, serviceType)
	d, err := e.st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	j, err := e.st.GetJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func isNonRetryable(err error) bool {
	var appErr *temporal.ApplicationError
	return errors.As(err, &appErr) && appErr.NonRetryable()
}

func isNonRetryableType(err error, typ string) bool {
	var appErr *temporal.ApplicationError
	return errors.As(err, &appErr) && appErr.NonRetryable() && appErr.Type() == typ
}

// scrape returns the worker metrics in Prometheus text format.
func scrape(t *testing.T, m *metrics.Worker) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	return rec.Body.String()
}

func TestLoadJob(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	val, err := e.run(t, e.acts.LoadJob, j.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	var got store.Job
	val.Get(&got)
	if got.ProjectID != j.ProjectID || got.ServiceType != "nodejs" {
		t.Fatalf("got %+v", got)
	}
	if _, err := e.run(t, e.acts.LoadJob, "missing"); !isNonRetryable(err) {
		t.Fatalf("missing deployment must be non-retryable, got %v", err)
	}
}

func (e env) setRepoURL(t *testing.T, serviceID string, url *string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE "Service" SET "repoUrl" = $2 WHERE "id" = $1`, serviceID, url); err != nil {
		t.Fatal(err)
	}
}

func TestLoadJobOmitsRepoURL(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	secretURL := "https://ghp_SECRET9@example.com/x.git"
	e.setRepoURL(t, j.ServiceID, &secretURL)

	val, err := e.run(t, e.acts.LoadJob, j.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	var got store.Job
	val.Get(&got)
	if got.RepoURL != nil {
		t.Fatalf("RepoURL = %q, must be nil", *got.RepoURL)
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload.Data), "ghp_") {
		t.Fatalf("payload leaks the token: %s", payload.Data)
	}
}

// testBuilderPool is the pool of a test's real build.Builder.
func testBuilderPool(r runtime.Runner) *build.Pool {
	return &build.Pool{R: r, Prefix: "cp-builder", Stack: "sttest", Key: bytes.Repeat([]byte{4}, 32), Memory: "1g", CPUs: 1, Log: slog.New(slog.DiscardHandler)}
}

// The builder scope is decided inside BuildImage from the store. A service
// nobody ever had a member grant on builds on its project's builder (a viewer
// of the service alone changes nothing). Once someone has a member grant on
// the service itself it builds on a builder of its own, and
// never on the project's again: not the next attempt of a deployment queued
// by someone whose access ended meanwhile (they chose the commit, so their
// Dockerfile would run beside the project's builds), and not a later build
// of the settings they left. Every change of the people is another scope (an
// empty cache). Each way access ends is walked with the store's own calls.
func TestBuildImageOnceSharedNeverOnProjectBuilder(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	st := e.acts.Store
	user := func() string {
		t.Helper()
		u, err := st.CreateUser(ctx, cuid.New()+"@test.local", "h", nil)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	owner := user()
	ws, err := st.CreateWorkspace(ctx, owner, "Team")
	if err != nil {
		t.Fatal(err)
	}
	project, err := st.CreateProject(ctx, "proj", owner, ws.ID, store.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	repo := "https://example.com/x.git"
	service := func(name string) string {
		t.Helper()
		svc, err := st.CreateService(ctx, store.NewService{ProjectID: project.ID, Name: name, ServiceType: store.TypeApp, RepoURL: &repo, Branch: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return svc.ID
	}
	deployment := func(serviceID string) string {
		t.Helper()
		d, err := st.CreateDeployment(ctx, serviceID, "main")
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	buildOf := func(deploymentID string) build.Spec {
		t.Helper()
		e.builder.specs = nil
		if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: deploymentID}); err != nil {
			t.Fatal(err)
		}
		return e.builder.specs[0]
	}
	plain := service("plain")
	spec := buildOf(deployment(plain))
	projectScope := spec.BuilderScope
	if projectScope == "" || projectScope != build.BuilderScope(project.ID, plain, 0) {
		t.Fatalf("project scope %q", projectScope)
	}
	if spec.BuilderWorkspace != ws.ID {
		t.Fatalf("the build's workspace %q, want %q", spec.BuilderWorkspace, ws.ID)
	}
	if got := buildOf(deployment(service("sibling"))).BuilderScope; got != projectScope {
		t.Fatalf("services nobody was given alone share the project's builder: %q, %q", got, projectScope)
	}

	// A viewer of a service alone cannot change its build: the service stays
	// on the project's builder, whether the grant is made or removed. Raised
	// to member it moves to a builder of its own, and lowered again it stays
	// apart, on another one.
	viewed, reader := service("viewed"), user()
	if _, err := pool.Exec(ctx, `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,'guest')`, ws.ID, reader); err != nil {
		t.Fatal(err)
	}
	share := func(role store.Role) store.Grant {
		t.Helper()
		g, _, err := st.SetGrant(ctx, ws.ID, owner, reader, store.NewGrant{Type: store.LevelService, ID: viewed, Role: role}, store.RoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	gv := share(store.RoleViewer)
	if got := buildOf(deployment(viewed)).BuilderScope; got != projectScope {
		t.Fatalf("a service with a viewer of its own left the project's builder: %q", got)
	}
	if err := st.RemoveGrant(ctx, ws.ID, owner, reader, gv.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if got := buildOf(deployment(viewed)).BuilderScope; got != projectScope {
		t.Fatalf("a removed viewer grant moved the service: %q", got)
	}
	share(store.RoleViewer)
	share(store.RoleMember)
	asMember := buildOf(deployment(viewed)).BuilderScope
	if asMember == "" || asMember == projectScope {
		t.Fatalf("a viewer raised to member builds beside the project: %q", asMember)
	}
	share(store.RoleViewer)
	if got := buildOf(deployment(viewed)).BuilderScope; got == "" || got == projectScope || got == asMember {
		t.Fatalf("after the member was lowered again: %q (as member %q)", got, asMember)
	}

	paths := map[string]func(t *testing.T, member string, g store.Grant){
		"the grant is removed": func(t *testing.T, member string, g store.Grant) {
			if err := st.RemoveGrant(ctx, ws.ID, owner, member, g.ID, store.RoleAdmin); err != nil {
				t.Fatal(err)
			}
		},
		"the member is lowered to viewer": func(t *testing.T, member string, g store.Grant) {
			if _, _, err := st.SetGrant(ctx, ws.ID, owner, member, store.NewGrant{Type: store.LevelService, ID: g.Target.ID, Role: store.RoleViewer}, store.RoleAdmin); err != nil {
				t.Fatal(err)
			}
		},
		"the member leaves the workspace": func(t *testing.T, member string, _ store.Grant) {
			if err := st.RemoveMember(ctx, ws.ID, member, member, store.RoleGuest); err != nil {
				t.Fatal(err)
			}
		},
		"an admin removes the member": func(t *testing.T, member string, _ store.Grant) {
			if err := st.RemoveMember(ctx, ws.ID, owner, member, store.RoleAdmin); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, end := range paths {
		t.Run(name, func(t *testing.T) {
			svc, member := service(cuid.New()), user()
			if _, err := pool.Exec(ctx, `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,'guest')`, ws.ID, member); err != nil {
				t.Fatal(err)
			}
			g, _, err := st.SetGrant(ctx, ws.ID, owner, member, store.NewGrant{Type: store.LevelService, ID: svc, Role: store.RoleMember}, store.RoleAdmin)
			if err != nil {
				t.Fatal(err)
			}
			// The member queues a deployment of a commit they control; its
			// first attempt builds on the service's own builder.
			queued := deployment(svc)
			first := buildOf(queued).BuilderScope
			if first == "" || first == projectScope {
				t.Fatalf("a shared service builds beside the project: %q", first)
			}
			end(t, member, g)
			// The next attempt of that deployment, after their access ended.
			second := buildOf(queued).BuilderScope
			if second == "" || second == projectScope {
				t.Fatalf("attempt after the access ended builds on the project's builder: %q", second)
			}
			if second == first {
				t.Fatal("a changed set of people kept the cache")
			}
			// A later build of what they left in the settings.
			dockerfile := "evil.Dockerfile"
			if _, err := pool.Exec(ctx, `UPDATE "Service" SET "dockerfilePath" = $2 WHERE "id" = $1`, svc, dockerfile); err != nil {
				t.Fatal(err)
			}
			later := buildOf(deployment(svc))
			if later.BuilderScope != second || later.BuilderWorkspace != ws.ID {
				t.Fatalf("a later build: %q in %q, want the service's own %q", later.BuilderScope, later.BuilderWorkspace, second)
			}
			if got := buildOf(deployment(plain)).BuilderScope; got != projectScope {
				t.Fatalf("the project's other services moved: %q", got)
			}
		})
	}
}

func TestBuildImage(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	stored := "https://tok@example.com/x.git"
	e.setRepoURL(t, j.ServiceID, &stored)

	val, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if err != nil {
		t.Fatal(err)
	}
	var out BuildOutput
	if err := val.Get(&out); err != nil {
		t.Fatal(err)
	}
	image := out.Image
	if image != "reg:5001/"+j.ServiceID+":main" {
		t.Fatalf("image = %s", image)
	}
	// A zero build result (the fake's): no builder, no info, no providers,
	// the job's settings. A removed JS type (nodejs) gets no variables
	// (BuildEnv nil below); the real builder then refuses it with
	// build.ErrBuilderRemoved (Task 13 step 5, TestBuildImageDetectErrors).
	if out.Builder != "" || out.Info != nil || out.Providers == nil || len(out.Providers) != 0 ||
		out.Settings.RestartPolicy != "on_failure" || out.Settings.StartCommand != nil {
		t.Fatalf("out %+v", out)
	}
	s := e.builder.specs[0]
	if s.WorkDir != filepath.Join("/tmp/cp-builds", j.DeploymentID) || s.ImageTag != image || s.ServiceType != "nodejs" ||
		s.RepoURL != stored || s.Branch != "main" || s.CommitSha != "main" ||
		s.ServiceID != j.ServiceID || s.DeploymentID != j.DeploymentID || s.BuildEnv != nil {
		t.Fatalf("spec %+v", s)
	}
	if !strings.Contains(scrape(t, e.metrics), "cp_build_duration_seconds_count 1") {
		t.Fatal("build duration not observed")
	}

	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: "missing"}); !isNonRetryableType(err, "NotFound") {
		t.Fatalf("unknown deployment must be non-retryable NotFound, got %v", err)
	}

	e.setRepoURL(t, j.ServiceID, nil)
	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); !isNonRetryableType(err, "MissingRepo") {
		t.Fatalf("missing repo must be non-retryable, got %v", err)
	}
}

func TestBuildImageInvalidSourceIsNonRetryableWithoutCause(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	e.builder.err = fmt.Errorf("x: %w", gitsrc.ErrInvalid)

	_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Type() != "InvalidSource" || appErr.Unwrap() != nil {
		t.Fatalf("err = %v", err)
	}
}

// Task 5 (+ Task 4 carry-forwards): Detect's errors are non-retryable, carry
// no cause, and the symlink and root-directory errors are matched before the
// generic gitsrc.ErrInvalid branch.
func TestBuildImageDetectErrors(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		typ, msg string
	}{
		{"symlink escape", build.ErrSymlinkEscape, "InvalidSource", "invalid_build_source: symlink points outside the repository"},
		// Task 13 step 5: a leftover nodejs/nextjs/react row.
		{"builder removed", build.ErrBuilderRemoved, "BuilderRemoved", "builder_removed: the old Node/Next/React builder was removed; switch this service to auto-detect"},
		{"invalid root", &build.InvalidRootError{Reason: "does not exist, is not a directory or is outside the repository"},
			"InvalidRootDirectory", "invalid_root_directory: does not exist, is not a directory or is outside the repository"},
		// STAFF-5: the reason is read through errors.As, so another wrap
		// layer keeps it.
		{"invalid root, wrapped", fmt.Errorf("build: %w", &build.InvalidRootError{Reason: "must be relative"}),
			"InvalidRootDirectory", "invalid_root_directory: must be relative"},
		{"invalid root, bare", build.ErrInvalidRoot, "InvalidRootDirectory", "invalid_root_directory"},
		{"detect failed", &build.ErrDetectFailed{Hints: []string{"No start command found.", "No lockfile found."}},
			"DetectFailed", "No start command found.\nNo lockfile found."},
		{"detect failed, no hints", &build.ErrDetectFailed{}, "DetectFailed", "detect_failed"},
		{"railpack verbose", build.ErrWorkerMisconfigured, "WorkerMisconfigured", "worker_misconfigured"},
		{"no frontend", fmt.Errorf("railpack frontend is not set: %w", build.ErrWorkerMisconfigured), "WorkerMisconfigured", "worker_misconfigured"},
		// Task 6a: a forbidden repo host, never the address.
		{"repo host forbidden", gitsrc.ErrHostForbidden, "RepoHostForbidden", "repo_host_forbidden: repository host is not allowed"},
		{"repo host forbidden, wrapped", fmt.Errorf("clone 10.0.0.5: %w", gitsrc.ErrHostForbidden), "RepoHostForbidden", "repo_host_forbidden: repository host is not allowed"},
		// Task 7: a missing, private or moved repo, and an NXDOMAIN host.
		{"repo not found", &build.RepoUnreachableError{Reason: build.ReasonRepoNotFound}, "RepoUnreachable", "repo_unreachable: repository not found or not public"},
		{"repo redirects", &build.RepoUnreachableError{Reason: build.ReasonRepoRedirect}, "RepoUnreachable", "repo_unreachable: repository URL redirects; enter its current URL"},
		{"host nxdomain", &gitsrc.ResolveError{Err: errors.New("lookup h on 10.9.8.7:53: no such host"), NotFound: true}, "RepoUnreachable", "repo_unreachable: repository host not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			j := e.job(t, store.TypeApp)
			e.builder.err = tc.err
			_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Type() != tc.typ || appErr.Unwrap() != nil {
				t.Fatalf("err = %v", err)
			}
			if appErr.Message() != tc.msg {
				t.Fatalf("message = %q, want %q", appErr.Message(), tc.msg)
			}
		})
	}
}

// Task 6a: a DNS failure on the repo host is retryable, and its message does
// not name the worker's DNS server.
func TestBuildImageRepoHostLookupFailureIsRetryable(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	e.builder.err = &gitsrc.ResolveError{Err: errors.New("lookup h on 10.9.8.7:53: server misbehaving")}
	_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if err == nil {
		t.Fatal("want an error")
	}
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) && appErr.NonRetryable() {
		t.Fatalf("err = %v, want retryable", err)
	}
	if strings.Contains(err.Error(), "10.9.8.7") {
		t.Fatalf("err %q names the DNS server", err)
	}
}

// Task 5: a Detect build returns the builder, the public build info, the
// providers and the effective settings; MarkBuilt stores builder and info,
// and GetJob reads the providers back.
func TestBuildImageReturnsBuildOutputAndMarkBuiltStoresIt(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	if _, err := e.st.UpsertEnvVar(context.Background(), j.ServiceID, "API_KEY", mustEncrypt(t, e, "plain-value-123")); err != nil {
		t.Fatal(err)
	}
	e.builder.res = build.BuildResult{Detect: build.DetectResult{
		Builder: build.BuilderRailpack, Providers: []string{"node"}, Versions: map[string]string{"node": "22.1.0"},
		Hints: []string{}, Ignored: []string{}, Warnings: []string{},
		ContextDir: "/tmp/cp-builds/x/repo", PlanPath: "/tmp/cp-builds/x/detect/railpack-plan.json",
		Effective: svcconfig.Effective{Settings: store.ServiceSettings{HealthcheckPath: strp("/health"), RestartPolicy: "on_failure"}},
	}}
	val, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if err != nil {
		t.Fatal(err)
	}
	var out BuildOutput
	if err := val.Get(&out); err != nil {
		t.Fatal(err)
	}
	if out.Builder != "railpack" || !slices.Equal(out.Providers, []string{"node"}) ||
		out.Settings.HealthcheckPath == nil || *out.Settings.HealthcheckPath != "/health" {
		t.Fatalf("out %+v", out)
	}
	if strings.Contains(string(out.Info), "/tmp/cp-builds") || !strings.Contains(string(out.Info), `"builder":"railpack"`) {
		t.Fatalf("info %s", out.Info)
	}
	if s := e.builder.specs[0]; s.BuildEnv["API_KEY"] != "plain-value-123" || s.Settings.RestartPolicy != "on_failure" {
		t.Fatalf("spec env %v settings %+v", s.BuildEnv, s.Settings)
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(out)
	if err != nil || strings.Contains(string(payload.Data), "plain-value-123") {
		t.Fatalf("result leaks a variable value: %s (%v)", payload.Data, err)
	}

	if _, err := e.run(t, e.acts.MarkBuilt, MarkBuiltInput{DeploymentID: j.DeploymentID, Image: out.Image, Builder: out.Builder, Info: out.Info}); err != nil {
		t.Fatal(err)
	}
	d, err := e.st.GetDeployment(context.Background(), j.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Builder == nil || *d.Builder != "railpack" || !strings.Contains(string(d.BuildInfo), `"providers": ["node"]`) {
		t.Fatalf("stored builder %v info %s", d.Builder, d.BuildInfo)
	}
	got, err := e.st.GetJob(context.Background(), j.DeploymentID)
	if err != nil || !slices.Equal(got.Providers, []string{"node"}) {
		t.Fatalf("job providers %v (%v)", got.Providers, err)
	}
}

// A legacy build's nil Info decodes from history as JSON null: MarkBuilt
// stores SQL NULL, and builder "" stores NULL.
func TestMarkBuiltLegacyStoresNull(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	if _, err := e.run(t, e.acts.MarkBuilt, MarkBuiltInput{DeploymentID: j.DeploymentID, Image: "img", Info: json.RawMessage("null")}); err != nil {
		t.Fatal(err)
	}
	d, err := e.st.GetDeployment(context.Background(), j.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Builder != nil || d.BuildInfo != nil || d.Image == nil || *d.Image != "img" {
		t.Fatalf("builder %v info %q image %v", d.Builder, d.BuildInfo, d.Image)
	}
}

// PROD-3: MarkBuilt stores the commit the build checked out; a value that is
// not a full hex commit id is dropped (logged), never failing the deploy.
func TestMarkBuiltStoresBuiltCommit(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	sha := "0123456789abcdef0123456789abcdef01234567"
	if _, err := e.run(t, e.acts.MarkBuilt, MarkBuiltInput{DeploymentID: j.DeploymentID, Image: "img", BuiltCommitSha: sha}); err != nil {
		t.Fatal(err)
	}
	d, err := e.st.GetDeployment(context.Background(), j.DeploymentID)
	if err != nil || d.BuiltCommitSha == nil || *d.BuiltCommitSha != sha {
		t.Fatalf("builtCommitSha %v, err %v", d.BuiltCommitSha, err)
	}
	j2 := e.job(t, store.TypeApp)
	if _, err := e.run(t, e.acts.MarkBuilt, MarkBuiltInput{DeploymentID: j2.DeploymentID, Image: "img", BuiltCommitSha: "not-a-sha"}); err != nil {
		t.Fatalf("bad sha failed MarkBuilt: %v", err)
	}
	if d2, _ := e.st.GetDeployment(context.Background(), j2.DeploymentID); d2.BuiltCommitSha != nil || d2.Image == nil {
		t.Fatalf("bad sha stored %v", d2.BuiltCommitSha)
	}
}

func mustEncrypt(t *testing.T, e env, v string) string {
	t.Helper()
	enc, err := e.acts.Secrets.Encrypt(v)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

// realBuildRunner clones build's express fixture plus extra files and answers
// railpack prepare from build's golden files (Plan 4 Task 4).
func realBuildRunner(t *testing.T, extra map[string]string) *testutil.FakeRunner {
	const buildTestdata = "../worker/build/testdata"
	copyFile := func(src, dst string) {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Error(err)
			return
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o750)
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			t.Error(err)
		}
	}
	argAfter := func(args []string, flag string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		switch {
		case c.Name == "git" && slices.Contains(c.Args, "clone"):
			dir := c.Args[len(c.Args)-1]
			for _, f := range []string{"index.js", "package.json", "package-lock.json"} {
				copyFile(filepath.Join(buildTestdata, "repos", "express", f), filepath.Join(dir, f))
			}
			for name, body := range extra {
				_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750)
				_ = os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)
			}
		case c.Name == "git" && slices.Contains(c.Args, "rev-parse"):
			// Plan 4 P2-2: the commit BuildAndPush reads for INFRAPILOT_GIT_COMMIT_SHA.
			return "0123456789abcdef0123456789abcdef01234567\n", nil
		case c.Name == "railpack":
			copyFile(filepath.Join(buildTestdata, "railpack-plan-express.json"), argAfter(c.Args, "--plan-out"))
			copyFile(filepath.Join(buildTestdata, "railpack-info-express.json"), argAfter(c.Args, "--info-out"))
			// Like railpack 0.46.2: every --env name is a plan secret (Task 6
			// STAFF-1), and buildx must supply each.
			var names []string
			for i, a := range c.Args {
				if a == "--env" && i+1 < len(c.Args) {
					name, _, _ := strings.Cut(c.Args[i+1], "=")
					names = append(names, name)
				}
			}
			if len(names) > 0 {
				p := argAfter(c.Args, "--plan-out")
				var plan map[string]any
				data, _ := os.ReadFile(p)
				if err := json.Unmarshal(data, &plan); err != nil {
					t.Error(err)
				}
				plan["secrets"] = names
				data, _ = json.Marshal(plan)
				_ = os.WriteFile(p, data, 0o600)
			}
		}
		return "", nil
	}}
}

// decisions 2026-12-29 (STAFF-R2-1): repo-file deploy keys reach the build
// output (and so the deploy phase) through the real Detect; the build info
// holds no variable value and no worker path.
func TestBuildImageWithRealBuilderCarriesRepoFileSettings(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	const sentinel = "SENTINEL-value-9b7e3d"
	if _, err := e.st.UpsertEnvVar(context.Background(), j.ServiceID, "API_KEY", mustEncrypt(t, e, sentinel)); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	e.acts.Cfg.BuildWorkdir = work
	r := realBuildRunner(t, map[string]string{"railway.json": `{"deploy":{"healthcheckPath":"/health"}}`})
	e.acts.Builder = build.Builder{R: r, Pool: testBuilderPool(r), Name: "cp-builder", Log: slog.New(slog.DiscardHandler), RailpackBin: "railpack",
		RailpackFrontend: "ghcr.io/railwayapp/railpack-frontend:v0.46.2", WorkRoot: work, CacheKeySecret: bytes.Repeat([]byte{3}, 32),
		SecretsHashKey: bytes.Repeat([]byte{4}, 32), Resolver: publicResolver{}}
	val, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if err != nil {
		t.Fatal(err)
	}
	var out BuildOutput
	if err := val.Get(&out); err != nil {
		t.Fatal(err)
	}
	if out.Settings.HealthcheckPath == nil || *out.Settings.HealthcheckPath != "/health" || out.Builder != "railpack" ||
		!slices.Equal(out.Providers, []string{"node"}) || out.CommitSha != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("out %+v", out)
	}
	if strings.Contains(string(out.Info), sentinel) || strings.Contains(string(out.Info), work) {
		t.Fatalf("info leaks: %s", out.Info)
	}
	var info build.DetectResult
	if err := json.Unmarshal(out.Info, &info); err != nil || info.ConfigFile != "railway.json" {
		t.Fatalf("info %s (%v)", out.Info, err)
	}
	if !slices.ContainsFunc(r.Commands(), func(c string) bool {
		return strings.HasPrefix(c, "docker buildx build --builder "+testBuilderPool(nil).Name(build.BuilderScope(j.ProjectID, j.ServiceID, 0))+" --progress plain --provenance=false --sbom=false --build-arg BUILDKIT_SYNTAX=ghcr.io/railwayapp/railpack-frontend:v0.46.2 ") &&
			strings.Contains(c, " --build-arg cache-key="+build.CacheKey(bytes.Repeat([]byte{3}, 32), j.ServiceID)+" ")
	}) {
		t.Fatalf("commands:\n%s", strings.Join(r.Commands(), "\n"))
	}
	// Task 6: the decrypted variable reaches buildx as a BuildKit secret
	// (value only in the env record) and prepare by name.
	for _, c := range r.Calls() {
		switch {
		case c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "build":
			if !slices.Contains(c.Args, "id=API_KEY,env=CP_BUILD_SECRET_0") || c.Env["CP_BUILD_SECRET_0"] != sentinel {
				t.Fatalf("buildx %q env keys %d", c.Args, len(c.Env))
			}
		case c.Name == "railpack":
			if !slices.Contains(c.Args, "API_KEY") || c.Env["API_KEY"] != sentinel {
				t.Fatalf("prepare %q", c.Args)
			}
			// Plan 4 P2-2: the system variables too, the resolved commit included.
			if c.Env["INFRAPILOT_SERVICE_ID"] != j.ServiceID ||
				c.Env["INFRAPILOT_GIT_COMMIT_SHA"] != "0123456789abcdef0123456789abcdef01234567" {
				t.Fatalf("prepare env keys %d", len(c.Env))
			}
		}
		if slices.ContainsFunc(c.Args, func(a string) bool { return strings.Contains(a, sentinel) }) {
			t.Fatalf("%s: a value reached the argv", c)
		}
	}
}

// decisions 2026-12-29: LoadJob normalizes the settings for every job, so a
// run without a build (managed, image) never sees a blank command.
func TestLoadJobNormalizesSettings(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeRedis)
	if _, err := pool.Exec(context.Background(), `UPDATE "Service" SET "startCommand" = '  ', "healthcheckPath" = '' WHERE "id" = $1`, j.ServiceID); err != nil {
		t.Fatal(err)
	}
	val, err := e.run(t, e.acts.LoadJob, j.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	var got store.Job
	if err := val.Get(&got); err != nil {
		t.Fatal(err)
	}
	if got.Settings.StartCommand != nil || got.Settings.HealthcheckPath != nil {
		t.Fatalf("settings %+v", got.Settings)
	}
}

// STAFF-2: a build that ran past BUILD_TIMEOUT fails the deployment at once
// with a clear message instead of being retried until ScheduleToClose.
func TestBuildImageTimeoutIsNonRetryable(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	e.builder.err = fmt.Errorf("docker buildx build: %w after 20m0s", build.ErrBuildTimeout)

	_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Type() != "BuildTimeout" ||
		!strings.Contains(appErr.Error(), "docker buildx build: timed out after 20m0s") {
		t.Fatalf("err = %v", err)
	}
}

// FS-2: an oversized checkout fails the deployment at once; the same source
// would be just as large on every retry.
func TestBuildImageRepoTooLargeIsNonRetryable(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	e.builder.err = &build.RepoTooLargeError{Limit: 500 << 20}

	_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Type() != "RepoTooLarge" ||
		!strings.Contains(appErr.Error(), "repository checkout is larger than 500 MiB") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildImagePassesOtherBuilderErrorsThrough(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	e.builder.err = errors.New("docker build: exit 1")

	_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if err == nil || isNonRetryable(err) || !strings.Contains(err.Error(), "docker build: exit 1") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(scrape(t, e.metrics), "cp_build_duration_seconds_count 1") {
		t.Fatal("a failed build must not be observed as a build duration")
	}
}

func TestLegacyDir(t *testing.T) {
	e := newEnv(t)
	root := e.acts.Cfg.LegacyVolumeRoot
	def := filepath.Join(root, "svc1")
	for name, vp := range map[string]*string{
		"nil":            nil,
		"outside root":   ptr("/etc"),
		"dotdot escape":  ptr(root + "/../x"),
		"root itself":    ptr(root),
		"relative":       ptr("cp-vol-x"),
		"root with dots": ptr(root + "/s1/.."),
	} {
		if got := e.acts.legacyDir(store.Job{DeploymentID: "d1", ServiceID: "svc1", VolumePath: vp}); got != def {
			t.Errorf("%s: legacyDir = %q, want %q", name, got, def)
		}
	}
	used := filepath.Join(root, "s1")
	mustT(t, os.MkdirAll(used, 0o755))
	usedResolved, err := filepath.EvalSymlinks(used)
	mustT(t, err)
	if got := e.acts.legacyDir(store.Job{ServiceID: "svc1", VolumePath: &used}); got != usedResolved {
		t.Errorf("inside root: legacyDir = %q, want %q", got, usedResolved)
	}
	if log := e.logBuf.String(); !strings.Contains(log, "d1") || strings.Contains(log, "/etc") {
		t.Errorf("warning must name the deployment and not the path: %s", log)
	}
}

// SEC-2 (T23r1): a symlink inside the root that points outside must not be
// followed, whether it is the stored path or the default <root>/<serviceId>.
func TestLegacyDirRejectsSymlinkEscape(t *testing.T) {
	e := newEnv(t)
	root := e.acts.Cfg.LegacyVolumeRoot
	outside := t.TempDir()
	link := filepath.Join(root, "evil")
	mustT(t, os.Symlink(outside, link))
	def := filepath.Join(root, "svc1")
	if got := e.acts.legacyDir(store.Job{DeploymentID: "d1", ServiceID: "svc1", VolumePath: &link}); got != def {
		t.Errorf("stored symlink escape: legacyDir = %q, want %q", got, def)
	}
	mustT(t, os.Symlink(outside, filepath.Join(root, "svc2")))
	if got := e.acts.legacyDir(store.Job{DeploymentID: "d2", ServiceID: "svc2"}); dirExists(got) {
		t.Errorf("default symlink escape: legacyDir = %q must not resolve to a directory", got)
	}
	// A symlink that stays inside the root is fine.
	inner := filepath.Join(root, "real")
	mustT(t, os.MkdirAll(inner, 0o755))
	ok := filepath.Join(root, "alias")
	mustT(t, os.Symlink(inner, ok))
	innerResolved, err := filepath.EvalSymlinks(inner)
	mustT(t, err)
	// SEC-7 (T23r2): the resolved path is returned, so a later swap of the
	// symlink cannot redirect the bind mount.
	if got := e.acts.legacyDir(store.Job{ServiceID: "svc1", VolumePath: &ok}); got != innerResolved {
		t.Errorf("inside symlink: legacyDir = %q, want resolved %q", got, innerResolved)
	}
	// A path that does not exist counts as absent: the default is returned.
	missing := filepath.Join(root, "nope")
	if got := e.acts.legacyDir(store.Job{ServiceID: "svc1", VolumePath: &missing}); got != def {
		t.Errorf("missing: legacyDir = %q, want %q", got, def)
	}
}

func upsertErr(_ store.EnvVar, err error) error { return err }

func mustT(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func decryptedEnv(t *testing.T, e env, serviceID string) map[string]string {
	t.Helper()
	raw, _ := e.st.EnvMap(context.Background(), serviceID)
	out := map[string]string{}
	for k, v := range raw {
		if !secrets.IsEncrypted(v) {
			t.Fatalf("%s stored unencrypted", k)
		}
		out[k], _ = e.acts.Secrets.Decrypt(v)
	}
	return out
}

func TestEnsureCredentialsGeneratesEncryptedPasswordOnce(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeRedis)
	if _, err := e.run(t, e.acts.EnsureCredentials, j); err != nil {
		t.Fatal(err)
	}
	first := decryptedEnv(t, e, j.ServiceID)["REDIS_PASSWORD"]
	if len(first) != 32 {
		t.Fatalf("password %q", first)
	}
	e.run(t, e.acts.EnsureCredentials, j)
	if again := decryptedEnv(t, e, j.ServiceID)["REDIS_PASSWORD"]; again != first {
		t.Fatal("existing password must not be replaced")
	}
}

// STAFF-2 (T23r1): concurrent first deploys must agree on one stored password.
func TestEnsureCredentialsConcurrentCallsStoreOneValue(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeRedis)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	seen := make(chan string, 20) // the value each caller observes right after its call
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := e.acts.EnsureCredentials(context.Background(), j)
			m, _ := e.st.EnvMap(context.Background(), j.ServiceID)
			errs <- err
			seen <- m["REDIS_PASSWORD"]
		}()
	}
	wg.Wait()
	close(errs)
	close(seen)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := e.st.EnvMap(context.Background(), j.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	vars, err := e.st.ListEnvVars(context.Background(), j.ServiceID)
	if err != nil || len(vars) != 1 || vars[0].Value != raw["REDIS_PASSWORD"] {
		t.Fatalf("vars=%v err=%v", vars, err)
	}
	for v := range seen {
		if v != raw["REDIS_PASSWORD"] {
			t.Fatal("a caller observed a password that was later replaced")
		}
	}
}

// SEC-6 (T23r2): an empty stored password (raw or encrypted) is replaced; a
// non-empty one never is.
func TestEnsureCredentialsReplacesEmptyPassword(t *testing.T) {
	ctx := context.Background()
	for _, typ := range []string{store.TypeRedis, store.TypeMongoDB} {
		key := Managed[typ].PasswordEnv
		for name, stored := range map[string]func(e env) string{
			"raw empty":       func(e env) string { return "" },
			"encrypted empty": func(e env) string { v, _ := e.acts.Secrets.Encrypt(""); return v },
		} {
			e := newEnv(t)
			j := e.job(t, typ)
			mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, key, stored(e))))
			if err := e.acts.EnsureCredentials(ctx, j); err != nil {
				t.Fatal(err)
			}
			if got := decryptedEnv(t, e, j.ServiceID)[key]; len(got) != 32 {
				t.Fatalf("%s/%s: stored password %q, want a generated one", typ, name, got)
			}
		}
	}
}

func TestEnsureCredentialsKeepsUserPassword(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeRedis)
	enc, _ := e.acts.Secrets.Encrypt("mine")
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "REDIS_PASSWORD", enc)))
	mustT(t, e.acts.EnsureCredentials(ctx, j))
	if got := decryptedEnv(t, e, j.ServiceID)["REDIS_PASSWORD"]; got != "mine" {
		t.Fatalf("got %q", got)
	}
}

func TestEnsureCredentialsConcurrentOverEmptyStoresOneValue(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeRedis)
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "REDIS_PASSWORD", "")))
	var wg sync.WaitGroup
	seen := make(chan string, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.acts.EnsureCredentials(ctx, j); err != nil {
				t.Error(err)
			}
			m, _ := e.st.EnvMap(ctx, j.ServiceID)
			seen <- m["REDIS_PASSWORD"]
		}()
	}
	wg.Wait()
	close(seen)
	final := decryptedEnv(t, e, j.ServiceID)["REDIS_PASSWORD"]
	raw, _ := e.st.EnvMap(ctx, j.ServiceID)
	if len(final) != 32 {
		t.Fatalf("final %q", final)
	}
	for v := range seen {
		if v != raw["REDIS_PASSWORD"] {
			t.Fatal("a caller observed a password that was later replaced")
		}
	}
}

// Defence in depth: never start a managed DB without a password.
func TestRunContainerRefusesEmptyManagedPassword(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeRedis)
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "REDIS_PASSWORD", "")))
	_, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "v"})
	if err == nil || !isNonRetryable(err) || len(e.docker.specs) != 0 {
		t.Fatalf("err=%v specs=%d", err, len(e.docker.specs))
	}
}

func TestEnsureCredentialsMongoIgnoresLegacyDir(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeMongoDB)
	os.MkdirAll(filepath.Join(e.acts.Cfg.LegacyVolumeRoot, j.ServiceID), 0o755)
	if _, err := e.run(t, e.acts.EnsureCredentials, j); err != nil {
		t.Fatal(err)
	}
	pw := decryptedEnv(t, e, j.ServiceID)["MONGO_INITDB_ROOT_PASSWORD"]
	if pw == "admin123" || len(pw) < 20 {
		t.Fatalf("Mongo must always get a random password, got %q", pw)
	}
}

func TestEnsureCredentialsSkipsBuiltApps(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	if _, err := e.run(t, e.acts.EnsureCredentials, j); err != nil {
		t.Fatal(err)
	}
	if got := decryptedEnv(t, e, j.ServiceID); len(got) != 0 {
		t.Fatalf("env = %v", got)
	}
}

func TestEnsureVolumeSkipsLegacyCopyForMongo(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeMongoDB)
	os.MkdirAll(filepath.Join(e.acts.Cfg.LegacyVolumeRoot, j.ServiceID), 0o755)

	if _, err := e.run(t, e.acts.EnsureVolume, j); err != nil {
		t.Fatal(err)
	}
	if want := []string{"create cp-vol-" + j.ServiceID}; !slices.Equal(e.docker.calls, want) {
		t.Fatalf("calls = %v, want %v", e.docker.calls, want)
	}
}

func TestEnsureVolumeMigratesLegacyDataIdempotently(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeRedis)
	os.MkdirAll(filepath.Join(e.acts.Cfg.LegacyVolumeRoot, j.ServiceID), 0o755)

	val, err := e.run(t, e.acts.EnsureVolume, j)
	if err != nil {
		t.Fatal(err)
	}
	var vol string
	val.Get(&vol)
	e.run(t, e.acts.EnsureVolume, j)
	vname := "cp-vol-" + j.ServiceID
	want := []string{"create " + vname, "copy " + vname, "copy " + vname}
	if vol != vname || !slices.Equal(e.docker.calls, want) {
		t.Fatalf("vol=%s calls=%v", vol, e.docker.calls)
	}
}

func TestRunContainerForBuiltApp(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeNodejs)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	enc, err := e.acts.Secrets.Encrypt("bar")
	mustT(t, err)
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "FOO", enc)))
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "PLAIN", "legacy")))

	val, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "cp-proj-" + j.ProjectID})
	if err != nil {
		t.Fatal(err)
	}
	var res RunResult
	val.Get(&res)
	s := e.docker.specs[0]
	if s.Name != "cp-"+j.DeploymentID || s.Network != "cp-proj-"+j.ProjectID || s.Aliases[0] != "svc-"+j.ServiceID ||
		s.Labels["cp.projectId"] != j.ProjectID || s.Env["NODE_ENV"] != "production" || s.Env["FOO"] != "bar" ||
		s.Env["PLAIN"] != "legacy" || s.ContainerPort != 8080 || s.PublishPort != 0 || s.Volume != "" ||
		s.VolumeTarget != "" || len(s.Tmpfs) != 0 || !slices.Equal(s.CapAdd, TenantCaps) {
		t.Fatalf("spec %+v", s)
	}
	if res.HostPort != nil || res.ContainerName != s.Name || res.ContainerPort != 8080 {
		t.Fatalf("result %+v", res)
	}
}

// CTO 2026-10-11: every non-managed (built-app) service gets the three tenant
// caps (Node parity for stock nginx, su-exec and gosu entrypoints); managed
// types keep their own sets, and every set passes the RunSpec allow-list.
func TestRunContainerTenantCapsForAllNonManaged(t *testing.T) {
	for typ, want := range map[string][]string{
		store.TypeReact: TenantCaps, store.TypeNodejs: TenantCaps, store.TypeNextjs: TenantCaps, store.TypeDocker: TenantCaps,
		store.TypeMongoDB: {"CHOWN", "SETUID", "SETGID", "DAC_READ_SEARCH"}, store.TypeRedis: {"DAC_OVERRIDE"},
	} {
		e := newEnv(t)
		j := e.job(t, typ)
		var in RunInput
		if _, managed := Managed[typ]; managed {
			e.run(t, e.acts.EnsureCredentials, j)
			in = RunInput{Job: j, Network: "n", Volume: "cp-vol-" + j.ServiceID}
		} else {
			image := "reg:5001/" + j.ServiceID + ":main"
			j.Image = &image
			in = RunInput{Job: j, Network: "n"}
		}
		if _, err := e.run(t, e.acts.RunContainer, in); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		got := e.docker.specs[0].CapAdd
		if !slices.Equal(got, want) {
			t.Fatalf("%s: CapAdd %v, want %v", typ, got, want)
		}
		if err := (runtime.RunSpec{Image: "i", Name: "n", CapAdd: got}).Validate(); err != nil && strings.Contains(err.Error(), "capability") {
			t.Fatalf("%s: %v", typ, err)
		}
	}
	if !slices.Equal(TenantCaps, []string{"CHOWN", "SETUID", "SETGID"}) {
		t.Fatalf("TenantCaps %v", TenantCaps)
	}
}

// STAFF-3 (T23r1): a second RunContainer for the same deployment (activity
// retry) replaces the first container instead of failing.
func TestRunContainerTwiceForOneDeployment(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	for i := range 2 {
		if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	if len(e.docker.specs) != 2 || e.docker.specs[0].Name != e.docker.specs[1].Name {
		t.Fatalf("specs %+v", e.docker.specs)
	}
}

// Plan 4 Task 8: app (and image) services get PORT and the container port
// from the target port, else the owner's PORT, else DefaultAppPort; NODE_ENV
// only for a node build. Legacy types keep EXPOSE, then DEFAULT_CONTAINER_PORT.
func TestRunContainerPort(t *testing.T) {
	type row struct {
		name      string
		typ       string
		target    *int
		userPort  *string
		providers []string
		exposed   []int // nil: the image exposes nothing
		wantPort  int
		wantEnv   string // PORT in the container env; "" = not set
		wantNode  bool
		wantWarn  []string
	}
	p := func(n int) *int { return &n }
	s := func(v string) *string { return &v }
	rows := []row{
		{name: "app default", typ: store.TypeApp, providers: []string{}, wantPort: 8080, wantEnv: "8080"},
		{name: "app target port", typ: store.TypeApp, target: p(3000), providers: []string{}, wantPort: 3000, wantEnv: "3000"},
		{name: "app user PORT", typ: store.TypeApp, userPort: s("5000"), providers: []string{}, wantPort: 5000, wantEnv: "5000"},
		{name: "target beats user PORT", typ: store.TypeApp, target: p(3000), userPort: s("5000"), providers: []string{}, wantPort: 3000, wantEnv: "5000"},
		{name: "node build", typ: store.TypeApp, providers: []string{"node"}, wantPort: 8080, wantEnv: "8080", wantNode: true},
		{name: "python build", typ: store.TypeApp, providers: []string{"python"}, wantPort: 8080, wantEnv: "8080"},
		{name: "image exposes another port", typ: store.TypeApp, providers: []string{}, exposed: []int{80}, wantPort: 8080, wantEnv: "8080",
			wantWarn: []string{"Image declares port 80 (EXPOSE); the app was given PORT=8080. This is fine if the app reads PORT. If it does not answer, set Target port to 80 in Settings."}},
		{name: "exposed port with user PORT", typ: store.TypeApp, userPort: s("5000"), providers: []string{}, exposed: []int{80}, wantPort: 5000, wantEnv: "5000",
			wantWarn: []string{"Image declares port 80 (EXPOSE); the app was given PORT=5000. This is fine if the app reads PORT. If it does not answer, set Target port to 80 in Settings."}},
		{name: "exposes the same port", typ: store.TypeApp, providers: []string{}, exposed: []int{8080}, wantPort: 8080, wantEnv: "8080"},
		{name: "exposes several ports", typ: store.TypeApp, providers: []string{}, exposed: []int{80, 443}, wantPort: 8080, wantEnv: "8080"},
		{name: "target port silences the warning", typ: store.TypeApp, target: p(3000), providers: []string{}, exposed: []int{80}, wantPort: 3000, wantEnv: "3000"},
		{name: "legacy react EXPOSE 80", typ: store.TypeReact, target: p(3000), providers: []string{}, exposed: []int{80}, wantPort: 80, wantNode: true},
		{name: "legacy nodejs no EXPOSE", typ: store.TypeNodejs, providers: []string{}, wantPort: 3080, wantNode: true},
		{name: "legacy docker keeps NODE_ENV", typ: store.TypeDocker, providers: []string{}, exposed: []int{5000}, wantPort: 5000, wantNode: true},
		{name: "legacy keeps user PORT as is", typ: store.TypeNodejs, userPort: s("abc"), providers: []string{}, exposed: []int{3000}, wantPort: 3000, wantEnv: "abc", wantNode: true},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			if r.exposed == nil {
				e.docker.portErr = errors.New("no exposed ports")
			} else {
				e.docker.port, e.docker.exposed = r.exposed[0], r.exposed
			}
			j := e.job(t, r.typ)
			image := "reg:5001/" + j.ServiceID + ":main"
			j.Image = &image
			j.Settings.TargetPort = r.target
			j.Providers = r.providers
			if r.userPort != nil {
				enc, err := e.acts.Secrets.Encrypt(*r.userPort)
				mustT(t, err)
				mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "PORT", enc)))
			}
			val, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
			if err != nil {
				t.Fatal(err)
			}
			var res RunResult
			mustT(t, val.Get(&res))
			spec := e.docker.specs[0]
			gotEnv, hasPort := spec.Env["PORT"]
			if spec.ContainerPort != r.wantPort || res.ContainerPort != r.wantPort || gotEnv != r.wantEnv || hasPort != (r.wantEnv != "") {
				t.Fatalf("port %d/%d env PORT %q (set %v), want %d %q", spec.ContainerPort, res.ContainerPort, gotEnv, hasPort, r.wantPort, r.wantEnv)
			}
			if node, ok := spec.Env["NODE_ENV"]; ok != r.wantNode || (ok && node != "production") {
				t.Fatalf("NODE_ENV %q set=%v, want set=%v", node, ok, r.wantNode)
			}
			// STAFF-3: the warning's inspect runs only for app/image without a
			// target port; legacy types use DetectContainerPort only.
			legacy := store.IsLegacyBuildType(r.typ)
			if got := slices.Contains(e.docker.calls, "exposed"); got != (!legacy && r.target == nil) {
				t.Fatalf("ExposedPorts called=%v, calls %v", got, e.docker.calls)
			}
			if got := slices.Contains(e.docker.calls, "detect"); got != legacy {
				t.Fatalf("DetectContainerPort called=%v, calls %v", got, e.docker.calls)
			}
			d, err := e.st.GetDeployment(ctx, j.DeploymentID)
			mustT(t, err)
			if !slices.Equal(d.Warnings, r.wantWarn) && (len(d.Warnings) != 0 || len(r.wantWarn) != 0) {
				t.Fatalf("warnings %q, want %q", d.Warnings, r.wantWarn)
			}
		})
	}
}

// A retried RunContainer records its warning once.
func TestRunContainerPortWarningOnceOnRetry(t *testing.T) {
	e := newEnv(t)
	e.docker.port, e.docker.exposed = 80, []int{80}
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	for range 2 {
		if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := e.st.GetDeployment(context.Background(), j.DeploymentID)
	mustT(t, err)
	if !slices.Equal(d.Warnings, []string{"Image declares port 80 (EXPOSE); the app was given PORT=8080. This is fine if the app reads PORT. If it does not answer, set Target port to 80 in Settings."}) {
		t.Fatalf("warnings %q", d.Warnings)
	}
}

// An owner PORT that is not a port fails the deploy, non-retryable, before
// the pull, and the error does not echo the value.
func TestRunContainerInvalidPortVariable(t *testing.T) {
	for _, bad := range []string{"abc", "0", "65536", "", " 80", "+80", "80.0", "-1", "99999999999999999999"} {
		e := newEnv(t)
		ctx := context.Background()
		j := e.job(t, store.TypeApp)
		image := "reg:5001/" + j.ServiceID + ":main"
		j.Image = &image
		enc, err := e.acts.Secrets.Encrypt(bad)
		mustT(t, err)
		mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "PORT", enc)))
		_, err = e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
		if !isNonRetryableType(err, "InvalidPortVariable") || !strings.Contains(err.Error(), "invalid_port_variable") {
			t.Fatalf("PORT=%q: err %v", bad, err)
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) || (bad != "" && strings.Contains(appErr.Message(), bad)) {
			t.Fatalf("PORT=%q: error echoes the value: %v", bad, err)
		}
		if len(e.docker.calls) != 0 {
			t.Fatalf("PORT=%q: docker called: %v", bad, e.docker.calls)
		}
	}
}

// SEC-2 (Plan 4 Task 8): the target port is range-checked where it is used,
// not only by the DB CHECK and svcconfig.Validate.
func TestRunContainerInvalidTargetPort(t *testing.T) {
	for _, bad := range []int{0, -1, 65536, 70000} {
		e := newEnv(t)
		j := e.job(t, store.TypeApp)
		image := "reg:5001/" + j.ServiceID + ":main"
		j.Image = &image
		j.Settings.TargetPort = &bad
		_, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
		if !isNonRetryableType(err, "InvalidTargetPort") || !strings.Contains(err.Error(), "invalid_target_port") {
			t.Fatalf("target %d: err %v", bad, err)
		}
		if len(e.docker.calls) != 0 {
			t.Fatalf("target %d: docker called: %v", bad, e.docker.calls)
		}
	}
}

// FWD-2 (T23r1): pulling and starting can be slow, so RunContainer heartbeats.
func TestRunContainerHeartbeats(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	var s testsuite.WorkflowTestSuite
	ae := s.NewTestActivityEnvironment()
	ae.RegisterActivity(e.acts)
	beats := 0
	ae.SetOnActivityHeartbeatListener(func(*activity.Info, converter.EncodedValues) { beats++ })
	if _, err := ae.ExecuteActivity(e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if beats == 0 {
		t.Fatal("RunContainer never heartbeated")
	}
}

func TestRunContainerForManagedRedis(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.ExposeManagedPorts = true
	e.docker.used = map[int]bool{20000: true}
	j := e.job(t, store.TypeRedis)
	e.run(t, e.acts.EnsureCredentials, j)

	val, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "cp-vol-" + j.ServiceID})
	if err != nil {
		t.Fatal(err)
	}
	var res RunResult
	val.Get(&res)
	s := e.docker.specs[0]
	if s.Image != "redis:7-alpine" || s.ContainerPort != 6379 || s.Volume != "cp-vol-"+j.ServiceID ||
		s.VolumeTarget != "/data" || len(s.Tmpfs) != 0 || !slices.Equal(s.CapAdd, []string{"DAC_OVERRIDE"}) ||
		!strings.Contains(strings.Join(s.Cmd, " "), `--requirepass "$REDIS_PASSWORD"`) || len(s.Env["REDIS_PASSWORD"]) != 32 {
		t.Fatalf("spec %+v", s)
	}
	if strings.Contains(strings.Join(s.Cmd, " "), "appendonly") {
		t.Fatalf("redis must run with RDB defaults (Node parity), cmd %v", s.Cmd)
	}
	if res.HostPort == nil || *res.HostPort != 20001 || s.PublishPort != 20001 {
		t.Fatalf("result %+v", res)
	}
}

func TestRunContainerForManagedMongo(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeMongoDB)
	e.run(t, e.acts.EnsureCredentials, j)

	val, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "cp-vol-" + j.ServiceID})
	if err != nil {
		t.Fatal(err)
	}
	var res RunResult
	val.Get(&res)
	s := e.docker.specs[0]
	if s.Image != "mongo:7" || s.ContainerPort != 27017 || s.VolumeTarget != "/data/db" ||
		!slices.Equal(s.Tmpfs, []string{"/data/configdb"}) || !slices.Equal(s.CapAdd, []string{"CHOWN", "SETUID", "SETGID", "DAC_READ_SEARCH"}) ||
		s.Env["MONGO_INITDB_ROOT_USERNAME"] != "admin" || len(s.Env["MONGO_INITDB_ROOT_PASSWORD"]) != 32 {
		t.Fatalf("spec %+v", s)
	}
	if res.HostPort != nil {
		t.Fatalf("ports are not exposed by default: %+v", res)
	}
	// the shared Managed map must not be mutated by a run
	if len(Managed[store.TypeMongoDB].Env) != 1 {
		t.Fatalf("Managed mongo env mutated: %v", Managed[store.TypeMongoDB].Env)
	}
}

func TestRunContainerWithoutImageIsNonRetryable(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); !isNonRetryableType(err, "ImageMissing") {
		t.Fatalf("err = %v", err)
	}
}

// Plan 4 P2-4: postgres/mysql run their Managed spec (no build): image,
// volume at DataDir, verified caps, the image env plus the password, and
// unless-stopped. Without a password nothing starts (managed_password_empty).
func TestRunContainerPostgresMySQLManagedSpec(t *testing.T) {
	ctx := context.Background()
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL} {
		m := Managed[typ]
		e := newEnv(t)
		j := e.job(t, typ)
		if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "v"}); !isNonRetryableType(err, "PasswordMissing") {
			t.Fatalf("%s without a password: err = %v", typ, err)
		}
		if len(e.docker.specs) != 0 {
			t.Fatalf("%s: container started without a password", typ)
		}
		mustT(t, e.acts.EnsureCredentials(ctx, j))
		if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "v"}); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		spec := e.docker.specs[len(e.docker.specs)-1]
		if spec.Image != m.Image || spec.ContainerPort != m.Port || spec.Volume != "v" || spec.VolumeTarget != m.DataDir ||
			!slices.Equal(spec.CapAdd, m.CapAdd) || spec.Restart != "unless-stopped" || len(spec.Env[m.PasswordEnv]) != 32 {
			t.Fatalf("%s: spec %+v", typ, spec)
		}
		for k, v := range m.Env {
			if spec.Env[k] != v {
				t.Fatalf("%s: env %s = %q", typ, k, spec.Env[k])
			}
		}
	}
}

func TestRunContainerInvalidSpecIsNonRetryableAndHidesValues(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeNodejs)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	enc, err := e.acts.Secrets.Encrypt("SECRETBODY") // valid, so the early check passes and Run's own error is mapped
	mustT(t, err)
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, "PEM", enc)))
	e.docker.runErr = fmt.Errorf("%w: env var %q: value must be valid UTF-8 without line breaks", runtime.ErrInvalidSpec, "PEM")

	_, err = e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Type() != "InvalidSpec" || appErr.Unwrap() != nil {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "SECRETBODY") || !strings.Contains(err.Error(), "PEM") {
		t.Fatalf("err = %v", err)
	}

	e.docker.runErr = errors.New("docker run: daemon unavailable")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err == nil || isNonRetryable(err) {
		t.Fatalf("other run errors stay retryable, got %v", err)
	}
}

func TestAllocatePortWarnsWhenDockerScanFails(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.ExposeManagedPorts = true
	e.docker.usedErr = errors.New("docker down")
	j := e.job(t, store.TypeRedis)
	e.run(t, e.acts.EnsureCredentials, j)

	val, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "v"})
	if err != nil {
		t.Fatal(err)
	}
	var res RunResult
	val.Get(&res)
	if res.HostPort == nil || *res.HostPort != 20000 {
		t.Fatalf("a failed scan falls back to the database view: %+v", res)
	}
	if log := e.logBuf.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "docker down") {
		t.Fatalf("expected a warning, log: %s", log)
	}
}

func TestWaitHealthy(t *testing.T) {
	e := newEnv(t)
	e.docker.probeFail = 2
	val, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 3000})
	if err != nil {
		t.Fatal(err)
	}
	var res WaitResult
	mustT(t, val.Get(&res))
	if res != (WaitResult{Port: 3000}) {
		t.Fatalf("result = %+v", res)
	}
	if len(e.docker.calls) != 3 {
		t.Fatalf("probes = %v", e.docker.calls)
	}

	// A probe failure that is not "nothing answered" keeps its cause.
	e.docker.probeFail = -1
	_, err = e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 3000})
	if err == nil || !strings.Contains(err.Error(), "the probe of port 3000 did not succeed") || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("err = %v", err)
	}
}

// stoppedErr is WaitHealthy's early stop (Task 9 fix rounds 1 and 2).
const stoppedErr = "health check failed: the app's container stopped or keeps restarting before anything answered on port 8080. " +
	"The app may have crashed or exited; check the deploy logs."

// Plan 4 Task 9: listening-port discovery in WaitHealthy (fake runtime), with
// the fix round 1 rules (STAFF-1, STAFF-3, STAFF-4, PROD-2, PROD-3).
func TestWaitHealthyDiscovery(t *testing.T) {
	lb := func(s ...string) []netip.AddrPort {
		out := make([]netip.AddrPort, len(s))
		for i, v := range s {
			out[i] = netip.MustParseAddrPort(v)
		}
		return out
	}
	const head = "health check failed: nothing answered on port 8080 within 50ms"
	for _, c := range []struct {
		name      string
		discover  bool
		open      []int
		openAfter map[int]int
		listening []int
		loopback  []netip.AddrPort
		listenErr error
		stopped   bool
		wantPort  int    // 0: an error is expected
		wantErr   string // exact error
		listCalls bool   // ListeningPorts runs at all
	}{
		{name: "expected answers", discover: true, open: []int{8080}, listening: []int{3000}, wantPort: 8080},
		{name: "one other port answers", discover: true, open: []int{3000}, listening: []int{3000}, wantPort: 3000, listCalls: true},
		// STAFF-1: PORT is listed, so it is bound and about to answer: never discover.
		{name: "expected listed and closed, one other open", discover: true, open: []int{3000}, listening: []int{3000, 8080}, listCalls: true,
			wantErr: head + "; listening ports: 3000, 8080 (set Target port in Settings to choose one)"},
		{name: "expected listed, opens on a later probe", discover: true, open: []int{3000}, openAfter: map[int]int{8080: 4},
			listening: []int{3000, 8080}, wantPort: 8080, listCalls: true},
		{name: "two other ports", discover: true, open: []int{3000, 4000}, listening: []int{3000, 4000}, listCalls: true,
			wantErr: head + "; listening ports: 3000, 4000 (set Target port in Settings to choose one)"},
		{name: "nothing listening", discover: true, listening: []int{}, listCalls: true,
			wantErr: head + "; nothing is listening. The app may have exited or still be starting; check the deploy logs. " +
				"It must listen on 0.0.0.0, port 8080 from the PORT variable."},
		// PROD-2: loopback sockets explain the failure and are never routed to.
		{name: "loopback only", discover: true, open: []int{8000}, listening: []int{}, loopback: lb("127.0.0.1:8000", "[::1]:8000"), listCalls: true,
			wantErr: head + "; the app listens only on 127.0.0.1:8000, [::1]:8000, which cannot be reached from outside the container. " +
				"Listen on 0.0.0.0, port 8080 from the PORT variable."},
		{name: "many loopback sockets", discover: true, listening: []int{},
			loopback: lb("127.0.0.1:1", "127.0.0.1:2", "127.0.0.1:3", "127.0.0.1:4", "127.0.0.1:5"), listCalls: true,
			wantErr: head + "; the app listens only on 127.0.0.1:1, 127.0.0.1:2, 127.0.0.1:3 and 2 more, which cannot be reached from outside the container. " +
				"Listen on 0.0.0.0, port 8080 from the PORT variable."},
		{name: "reachable and loopback", discover: true, listening: []int{3000}, loopback: lb("127.0.0.1:9229"), listCalls: true,
			wantErr: head + "; listening ports: 3000; port 3000 is open but did not answer"},
		// R2-1: PORT bound on localhost plus one public side listener: no reroute,
		// and the error names the loopback address of PORT.
		{name: "PORT on loopback, one public port", discover: true, open: []int{9100}, listening: []int{9100},
			loopback: lb("127.0.0.1:8080", "127.0.0.1:9229"), listCalls: true,
			wantErr: head + "; the app listens on 127.0.0.1:8080, which cannot be reached from outside the container. " +
				"Listen on 0.0.0.0, port 8080 from the PORT variable."},
		{name: "other port listed but silent", discover: true, listening: []int{3000}, listCalls: true,
			wantErr: head + "; listening ports: 3000; port 3000 is open but did not answer"},
		{name: "listing fails, container running", discover: true, open: []int{3000}, listenErr: errors.New("docker down"), listCalls: true,
			wantErr: head + "; could not read the app's ports (the container may have stopped; check the deploy logs)"},
		// STAFF-3: a stopped container ends the wait early with its own sentence.
		{name: "listing fails, container stopped", discover: true, listenErr: errors.New("cannot join network namespace"), stopped: true, listCalls: true,
			wantErr: stoppedErr},
		{name: "no discovery (target port, legacy, managed)", open: []int{3000}, listening: []int{3000}, wantErr: head},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.acts.Cfg.DiscoverAfter = time.Millisecond
			e.docker.open = map[int]bool{}
			for _, p := range c.open {
				e.docker.open[p] = true
			}
			e.docker.openAfter = c.openAfter
			e.docker.listening, e.docker.loopback, e.docker.listenErr, e.docker.stopped = c.listening, c.loopback, c.listenErr, c.stopped
			job := e.job(t, store.TypeApp)
			in := WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: c.discover, DeploymentID: job.DeploymentID, ServiceID: job.ServiceID}
			val, err := e.run(t, e.acts.WaitHealthy, in)

			lists := 0
			for _, s := range e.docker.calls {
				if strings.HasPrefix(s, "listening ") {
					lists++
				}
			}
			if (lists > 0) != c.listCalls {
				t.Errorf("ListeningPorts calls = %d, want any: %v (%v)", lists, c.listCalls, e.docker.calls)
			}
			for _, s := range e.docker.calls { // loopback sockets are never probed as candidates
				if s == "probe cp-d1:8000" && len(c.loopback) > 0 {
					t.Errorf("a loopback port was probed: %v", e.docker.calls)
				}
			}
			d, gerr := e.st.GetDeployment(context.Background(), job.DeploymentID)
			mustT(t, gerr)
			if c.wantPort == 0 {
				if err == nil || !strings.HasSuffix(err.Error(), c.wantErr) {
					t.Fatalf("err = %v\nwant %q", err, c.wantErr)
				}
				if len(d.Warnings) != 0 {
					t.Fatalf("warnings on failure: %v", d.Warnings)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var res WaitResult
			mustT(t, val.Get(&res))
			if res.Port != c.wantPort {
				t.Fatalf("port = %d, want %d", res.Port, c.wantPort)
			}
			if c.wantPort == in.Port {
				if res.Warning != "" || len(d.Warnings) != 0 {
					t.Fatalf("no warning expected: %+v %v", res, d.Warnings)
				}
				return
			}
			// STAFF-4: the same single candidate in two consecutive listings.
			if lists < 2 {
				t.Fatalf("routed after %d listing(s)", lists)
			}
			want := fmt.Sprintf("App listens on port %d, not on PORT=8080; traffic was routed to %d. Set Target port to %d in Settings to make this permanent.",
				c.wantPort, c.wantPort, c.wantPort)
			if res.Warning != want || !slices.Equal(d.Warnings, []string{want}) {
				t.Fatalf("warning %q, stored %v, want %q", res.Warning, d.Warnings, want)
			}
		})
	}
}

// STAFF-4: a candidate seen in one listing only is not routed to; the
// listing in between showed nothing (or PORT), so the count starts again.
func TestWaitHealthyDiscoveryNeedsTwoAgreeingListings(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.DiscoverAfter = time.Millisecond
	e.docker.open = map[int]bool{3000: true}
	seq := &flipDocker{fakeDocker: e.docker, lists: [][]int{{3000}, {}, {3000}, {4000}, {3000}, {3000}}}
	e.acts.Docker = seq
	val, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true})
	if err != nil {
		t.Fatal(err)
	}
	var res WaitResult
	mustT(t, val.Get(&res))
	if res.Port != 3000 || seq.n != 6 {
		t.Fatalf("port %d after %d listings, want 3000 after 6", res.Port, seq.n)
	}
}

// R2-3 (and R2-2): the early stop needs the container down in two
// consecutive rounds; an up round in between resets the count. Down includes
// a growing restart count while Docker still says Running (crash loop).
func TestWaitHealthyStopsOnlyAfterTwoDownRounds(t *testing.T) {
	up := runtime.ContainerState{Exists: true, Running: true}
	down := runtime.ContainerState{Exists: true}
	for _, c := range []struct {
		name      string
		states    []runtime.ContainerState
		wantStop  bool
		stateRuns int // State calls when it stops
	}{
		{"down, down", []runtime.ContainerState{down, down}, true, 2},
		{"up, down, down", []runtime.ContainerState{up, down, down}, true, 3},
		{"gone", []runtime.ContainerState{{}, {}}, true, 2},
		{"restarting", []runtime.ContainerState{{Exists: true, Running: true, Restarting: true}, {Exists: true, Running: true, Restarting: true}}, true, 2},
		{"crash loop: restart count grows while running", []runtime.ContainerState{
			{Exists: true, Running: true, RestartCount: 1}, {Exists: true, Running: true, RestartCount: 2}}, true, 2},
		{"alternating never stops", []runtime.ContainerState{down, up, down, up, down, up, down, up, down, up, down, up, down, up, down, up, down, up, down, up, down, up}, false, 0},
		{"one restart, then stable", []runtime.ContainerState{{Exists: true, Running: true, RestartCount: 1}, {Exists: true, Running: true, RestartCount: 1}}, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.acts.Cfg.DiscoverAfter = time.Millisecond
			e.acts.Cfg.HealthInterval = 2 * time.Millisecond
			e.docker.open = map[int]bool{}
			e.docker.listenErr = errors.New("cannot join network namespace")
			e.docker.states = c.states
			_, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true})
			runs := strings.Count(strings.Join(e.docker.calls, "\n"), "state ")
			if c.wantStop {
				if err == nil || !strings.HasSuffix(err.Error(), stoppedErr) || runs != c.stateRuns {
					t.Fatalf("err %v after %d State calls, want the stop after %d", err, runs, c.stateRuns)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "keeps restarting") || runs < 3 {
				t.Fatalf("err %v after %d State calls, want the timeout", err, runs)
			}
		})
	}
}

// R2-4: "open but did not answer" only for a port that was probed; a port
// seen in the last listing only was never probed.
func TestWaitHealthyErrorNamesOnlyProbedPortsAsSilent(t *testing.T) {
	e := newEnv(t)
	// The state after a last listing that first showed 4000 (never probed).
	w := waitState{in: WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true},
		last: runtime.Listening{Ports: []int{4000}}, listed: true, candidate: 4000}
	e.acts.Cfg.HealthTimeout = 50 * time.Millisecond
	noAnswer := fmt.Errorf("port 8080: %w", runtime.ErrNoAnswer)
	if _, herr := e.acts.healthError(w.in, time.Second, noAnswer, w); !strings.HasSuffix(herr.Error(), "; listening ports: 4000") {
		got := herr.Error()
		t.Fatalf("unprobed: %s", got)
	}
	w.probed = map[int]bool{4000: true}
	if _, herr := e.acts.healthError(w.in, time.Second, noAnswer, w); !strings.HasSuffix(herr.Error(), "; listening ports: 4000; port 4000 is open but did not answer") {
		got := herr.Error()
		t.Fatalf("probed: %s", got)
	}
}

// flipDocker returns lists[i] on the i-th ListeningPorts call (then the last).
type flipDocker struct {
	*fakeDocker
	lists [][]int
	n     int
}

func (f *flipDocker) ListeningPorts(context.Context, string) (runtime.Listening, error) {
	l := f.lists[min(f.n, len(f.lists)-1)]
	f.n++
	return runtime.Listening{Ports: l}, nil
}

// Discovery starts only after DiscoverAfter of failures (capped at half of
// HEALTH_TIMEOUT); a ListeningPorts error is logged with IDs and never fails
// the wait early.
func TestWaitHealthyDiscoveryTiming(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.HealthTimeout = time.Hour
	e.acts.Cfg.DiscoverAfter = 40 * time.Millisecond
	e.acts.Cfg.HealthInterval = 5 * time.Millisecond
	e.docker.open = map[int]bool{3000: true}
	e.docker.listening = []int{3000}
	start := time.Now()
	val, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true})
	if err != nil {
		t.Fatal(err)
	}
	var res WaitResult
	mustT(t, val.Get(&res))
	if res.Port != 3000 || time.Since(start) < 40*time.Millisecond {
		t.Fatalf("port %d after %s", res.Port, time.Since(start))
	}
	if first := slices.IndexFunc(e.docker.calls, func(s string) bool { return strings.HasPrefix(s, "listening ") }); first < 2 {
		t.Fatalf("ListeningPorts ran before DiscoverAfter: %v", e.docker.calls)
	}

	// Half of a 50 ms timeout is under the 10 s default: discovery still runs.
	e = newEnv(t)
	e.docker.open = map[int]bool{3000: true}
	e.docker.listening = []int{3000}
	val, err = e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true})
	if err != nil {
		t.Fatal(err)
	}
	mustT(t, val.Get(&res))
	if res.Port != 3000 {
		t.Fatalf("short timeout: port %d", res.Port)
	}

	e = newEnv(t)
	e.acts.Cfg.DiscoverAfter = time.Millisecond
	e.docker.open = map[int]bool{}
	e.docker.listenErr = errors.New("docker down")
	_, err = e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true, DeploymentID: "dep1", ServiceID: "svc1"})
	if err == nil {
		t.Fatal("want the timeout error")
	}
	if log := e.logBuf.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "deploymentId=dep1") || !strings.Contains(log, "serviceId=svc1") {
		t.Fatalf("log: %s", log)
	}
	// STAFF-3: one WARN per WaitHealthy, however many rounds fail.
	if n := strings.Count(e.logBuf.String(), "level=WARN"); n != 1 || strings.Count(strings.Join(e.docker.calls, "\n"), "listening ") < 3 {
		t.Fatalf("%d WARN lines over %v", n, e.docker.calls)
	}
}

func TestRetirePreviousRemovesOlderContainers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := testutil.Seed(t, e.st, store.TypeNodejs)
	old, err := e.st.CreateDeployment(ctx, f.ServiceID, "v1")
	mustT(t, err)
	cur, err := e.st.CreateDeployment(ctx, f.ServiceID, "v2")
	mustT(t, err)
	for _, d := range []store.Deployment{old, cur} {
		mustT(t, e.st.MarkDeployed(ctx, d.ID, store.DeployedInfo{ContainerID: "c", ContainerPort: 1}))
	}

	if _, err := e.run(t, e.acts.RetirePrevious, RetireInput{ServiceID: f.ServiceID, KeepDeploymentID: cur.ID}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.docker.calls, []string{"remove cp-" + old.ID}) {
		t.Fatalf("calls %v", e.docker.calls)
	}
	o, err := e.st.GetDeployment(ctx, old.ID)
	mustT(t, err)
	c, err := e.st.GetDeployment(ctx, cur.ID)
	mustT(t, err)
	if o.StoppedAt == nil || c.StoppedAt != nil {
		t.Fatalf("old stopped=%v cur stopped=%v", o.StoppedAt, c.StoppedAt)
	}
}

// STAFF-3 (T23r1): a Remove that fails midway leaves the work retryable, and
// the retry ends with every older row stopped.
func TestRetirePreviousRetriesAfterRemoveFailure(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := testutil.Seed(t, e.st, store.TypeNodejs)
	var olds []store.Deployment
	for _, sha := range []string{"v1", "v2"} {
		d, err := e.st.CreateDeployment(ctx, f.ServiceID, sha)
		mustT(t, err)
		mustT(t, e.st.MarkDeployed(ctx, d.ID, store.DeployedInfo{ContainerID: "c", ContainerPort: 1}))
		olds = append(olds, d)
	}
	cur, err := e.st.CreateDeployment(ctx, f.ServiceID, "v3")
	mustT(t, err)
	mustT(t, e.st.MarkDeployed(ctx, cur.ID, store.DeployedInfo{ContainerID: "c", ContainerPort: 1}))
	e.docker.removeErr = map[string]int{ContainerName(olds[1].ID): 1}

	in := RetireInput{ServiceID: f.ServiceID, KeepDeploymentID: cur.ID}
	if _, err := e.run(t, e.acts.RetirePrevious, in); err == nil {
		t.Fatal("first attempt should surface the Remove failure")
	}
	if _, err := e.run(t, e.acts.RetirePrevious, in); err != nil {
		t.Fatalf("retry: %v", err)
	}
	for _, d := range olds {
		got, err := e.st.GetDeployment(ctx, d.ID)
		mustT(t, err)
		if got.StoppedAt == nil {
			t.Fatalf("deployment %s not stopped after retry", d.ID)
		}
	}
	if c, err := e.st.GetDeployment(ctx, cur.ID); err != nil || c.StoppedAt != nil {
		t.Fatalf("current row must stay live: %+v %v", c, err)
	}
}

// FWD-1 (T23r1): the workflow ID is unique per deployment, so a claim that
// finds the row already in the target status is a retry of its own lost result.
func TestClaimIsIdempotentForOwnRetryOnly(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	claim := func(from, to string) bool {
		t.Helper()
		val, err := e.run(t, e.acts.Claim, ClaimInput{DeploymentID: j.DeploymentID, From: from, To: to})
		if err != nil {
			t.Fatal(err)
		}
		var won bool
		val.Get(&won)
		return won
	}
	if !claim(store.StatusQueued, store.StatusBuilding) {
		t.Fatal("first claim should win")
	}
	if !claim(store.StatusQueued, store.StatusBuilding) {
		t.Fatal("retry after a lost result must return true")
	}
	if claim(store.StatusQueued, store.StatusDeploying) {
		t.Fatal("a row in another status must not be claimed")
	}
}

// STAFF-2 (T24r1): the deploying claim is service-scoped. A second deployment
// of the service gets a retryable ServiceBusy until the first leaves deploying.
func TestClaimDeployActivity(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeNodejs)
	other, err := e.st.CreateDeployment(ctx, j.ServiceID, "v2")
	mustT(t, err)
	claim := func(id string) (bool, error) {
		t.Helper()
		val, err := e.run(t, e.acts.ClaimDeploy, id)
		if err != nil {
			return false, err
		}
		var won bool
		mustT(t, val.Get(&won))
		return won, nil
	}
	if won, err := claim(j.DeploymentID); err != nil || !won {
		t.Fatalf("first = %v, %v", won, err)
	}
	if won, err := claim(j.DeploymentID); err != nil || !won {
		t.Fatalf("own retry = %v, %v", won, err)
	}
	_, err = claim(other.ID)
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != "ServiceBusy" || appErr.NonRetryable() {
		t.Fatalf("busy must be a retryable ServiceBusy, got %v", err)
	}
	_, err = e.st.MarkFailed(ctx, j.DeploymentID)
	mustT(t, err)
	if won, err := claim(other.ID); err != nil || !won {
		t.Fatalf("after the first left deploying = %v, %v", won, err)
	}
	if won, err := claim(j.DeploymentID); err != nil || won {
		t.Fatalf("a failed row must lose: %v, %v", won, err)
	}
	if won, err := claim("missing"); err != nil || won {
		t.Fatalf("a missing row must lose: %v, %v", won, err)
	}
}

// T24r1 SEC-1: RevertRoute repoints to the newest other live deployment, or
// removes the route when there is none. It is idempotent.
func TestRevertRouteRepointsToNewestOtherDeployedOrRemoves(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := testutil.Seed(t, e.st, store.TypeNodejs)
	mk := func(sha string) store.Deployment {
		d, err := e.st.CreateDeployment(ctx, f.ServiceID, sha)
		mustT(t, err)
		return d
	}
	deploy := func(d store.Deployment, port int) {
		mustT(t, e.st.MarkDeployed(ctx, d.ID, store.DeployedInfo{ContainerID: "c-" + d.ID, ContainerPort: port}))
	}
	revert := func(cur store.Deployment) error {
		_, err := e.run(t, e.acts.RevertRoute, RevertInput{ServiceID: f.ServiceID, DeploymentID: cur.ID})
		return err
	}
	cur := mk("new")

	// No other live deployment: the route is removed.
	if err := revert(cur); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.router.removed, []string{f.ServiceID}) || len(e.router.routes) != 0 {
		t.Fatalf("removed=%v routes=%v", e.router.removed, e.router.routes)
	}

	// Older deployed, a newer one stopped, a failed one with a container, and the current one:
	// only the newest deployed and not stopped row counts.
	older, newer, stopped, failed := mk("v1"), mk("v2"), mk("v3"), mk("v4")
	deploy(older, 3001)
	deploy(newer, 3002)
	deploy(stopped, 3003)
	mustT(t, e.st.MarkStopped(ctx, []string{stopped.ID}))
	_, err := pool.Exec(ctx, `UPDATE "Deployment" SET "containerId" = 'c', "containerPort" = 3004, "status" = 'failed' WHERE "id" = $1`, failed.ID)
	mustT(t, err)
	_, err = pool.Exec(ctx, `UPDATE "Deployment" SET "createdAt" = now() + (CASE "id" WHEN $1 THEN 1 WHEN $2 THEN 2 WHEN $3 THEN 3 ELSE 4 END) * interval '1 second'
	                         WHERE "id" IN ($1, $2, $3, $4)`, older.ID, newer.ID, stopped.ID, failed.ID)
	mustT(t, err)
	e.router.removed = nil
	for range 2 {
		if err := revert(cur); err != nil {
			t.Fatal(err)
		}
	}
	want := f.ServiceID + "->cp-" + newer.ID
	if !slices.Equal(e.router.routes, []string{want, want}) || len(e.router.removed) != 0 {
		t.Fatalf("routes=%v removed=%v", e.router.routes, e.router.removed)
	}
}

func TestRevertRoutePropagatesRouterErrors(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeNodejs)
	e.router.err = errors.New("reload failed")
	_, err := e.run(t, e.acts.RevertRoute, RevertInput{ServiceID: j.ServiceID, DeploymentID: j.DeploymentID})
	if err == nil || !strings.Contains(err.Error(), "reload failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestStatusActivities(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeNodejs)

	val, _ := e.run(t, e.acts.Claim, ClaimInput{DeploymentID: j.DeploymentID, From: store.StatusQueued, To: store.StatusBuilding})
	var won bool
	val.Get(&won)
	if !won {
		t.Fatal("claim should win")
	}
	if _, err := e.run(t, e.acts.MarkBuilt, MarkBuiltInput{DeploymentID: j.DeploymentID, Image: "img"}); err != nil {
		t.Fatal(err)
	}
	url := "http://x.localhost"
	if _, err := e.run(t, e.acts.MarkDeployed, DeployedInput{DeploymentID: j.DeploymentID, ContainerID: "c1", ContainerPort: 3000, RuntimeURL: &url}); err != nil {
		t.Fatal(err)
	}
	d, _ := e.st.GetDeployment(ctx, j.DeploymentID)
	if d.Status != store.StatusDeployed || *d.Image != "img" || *d.RuntimeURL != url {
		t.Fatalf("deployed %+v", d)
	}
	if !strings.Contains(scrape(t, e.metrics), `cp_deployments_total{outcome="deployed"} 1`) {
		t.Fatal("deployed outcome not counted")
	}

	val, _ = e.run(t, e.acts.SwitchRoute, RouteInput{ServiceID: "s1", ContainerName: "cp-d1", Port: 3000})
	var got string
	val.Get(&got)
	if got != "http://s1.localhost" || e.router.routes[0] != "s1->cp-d1" {
		t.Fatalf("url=%s routes=%v", got, e.router.routes)
	}
	e.run(t, e.acts.StartLogStream, StreamInput{DeploymentID: "d1", ContainerID: "c1"})
	if e.logs.started[0] != "d1/c1" {
		t.Fatalf("logs %v", e.logs.started)
	}
}
func TestMarkFailedLeavesDeployedRowAndCounter(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeNodejs)
	mustT(t, e.st.MarkDeployed(ctx, j.DeploymentID, store.DeployedInfo{ContainerID: "c", ContainerPort: 1}))

	if _, err := e.run(t, e.acts.MarkFailed, j.DeploymentID); err != nil {
		t.Fatal(err)
	}
	if d, _ := e.st.GetDeployment(ctx, j.DeploymentID); d.Status != store.StatusDeployed {
		t.Fatalf("status %s", d.Status)
	}
	if strings.Contains(scrape(t, e.metrics), `cp_deployments_total{outcome="failed"} 1`) {
		t.Fatal("a deployed row must not count as failed")
	}
	if _, err := e.run(t, e.acts.MarkFailed, "unknown"); err != nil {
		t.Fatalf("unknown id is not an error: %v", err)
	}
	if strings.Contains(scrape(t, e.metrics), `outcome="failed"} 1`) {
		t.Fatal("an unknown id must not count as failed")
	}

	other := e.job(t, store.TypeNodejs)
	if ok, _ := e.st.ClaimDeployment(ctx, other.DeploymentID, store.StatusQueued, store.StatusDeploying); !ok {
		t.Fatal("claim")
	}
	if _, err := e.run(t, e.acts.MarkFailed, other.DeploymentID); err != nil {
		t.Fatal(err)
	}
	if d, _ := e.st.GetDeployment(ctx, other.DeploymentID); d.Status != store.StatusFailed {
		t.Fatalf("status %s", d.Status)
	}
	if !strings.Contains(scrape(t, e.metrics), `cp_deployments_total{outcome="failed"} 1`) {
		t.Fatal("a changed row counts once")
	}
}

func TestMarkBuiltAndMarkDeployedMissingRowAreNonRetryable(t *testing.T) {
	e := newEnv(t)
	if _, err := e.run(t, e.acts.MarkBuilt, MarkBuiltInput{DeploymentID: "missing", Image: "i"}); !isNonRetryableType(err, "NotFound") {
		t.Fatalf("MarkBuilt: %v", err)
	}
	_, err := e.run(t, e.acts.MarkDeployed, DeployedInput{DeploymentID: "missing", ContainerID: "c", ContainerPort: 1})
	if !isNonRetryableType(err, "NotFound") {
		t.Fatalf("MarkDeployed: %v", err)
	}
}

// Node-era EnvVar rows were never validated. A key or value the runtime would
// refuse must fail the deployment fast (non-retryable), name the key, never
// echo the value, and make no docker call at all (not even a pull).
func TestRunContainerNodeEraInvalidEnvFailsFastNamingKey(t *testing.T) {
	cases := []struct{ name, key, val, secret string }{
		{"space key", "A B", "hunter2-secret", "hunter2-secret"},
		{"equals key", "A=B", "eq-secret", "eq-secret"},
		{"hash key", "#X", "dot-secret", "dot-secret"},
		{"newline value", "PEM", "-----BEGIN-----\nSECRETBODY", "SECRETBODY"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			j := e.job(t, store.TypeNodejs)
			image := "reg:5001/" + j.ServiceID + ":main"
			j.Image = &image
			enc, err := e.acts.Secrets.Encrypt(tc.val)
			mustT(t, err)
			mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, tc.key, enc)))

			_, err = e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
			if !isNonRetryableType(err, "InvalidSpec") {
				t.Fatalf("want non-retryable InvalidSpec, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.key) || strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("message must name the key and hide the value: %v", err)
			}
			if len(e.docker.calls) != 0 || len(e.docker.specs) != 0 {
				t.Fatalf("no docker call may happen: calls=%v", e.docker.calls)
			}
		})
	}
}

func TestRunContainerAcceptsLowerCaseAndDigitKeys(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeNodejs)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	for _, k := range []string{"api_key2", "_x9", "Mixed_Case_1", "BAD-KEY", "my.key", "1ST"} {
		enc, err := e.acts.Secrets.Encrypt("v")
		mustT(t, err)
		mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, k, enc)))
	}
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
}

// STAFF-6 (Plan 3 Task 3): an empty LegacyVolumeRoot disables the legacy copy.
// Before, legacyDir joined "" with the service ID, i.e. a path relative to the
// worker's working directory.
func TestLegacyDirDisabledWhenRootEmpty(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.LegacyVolumeRoot = ""
	cwd := t.TempDir()
	t.Chdir(cwd)
	j := e.job(t, store.TypeRedis)
	mustT(t, os.MkdirAll(j.ServiceID, 0o755)) // <cwd>/<serviceId> must not be used
	abs := filepath.Join(cwd, j.ServiceID)
	for name, vp := range map[string]*string{"nil": nil, "absolute": &abs, "relative": ptr(j.ServiceID)} {
		if got := e.acts.legacyDir(store.Job{DeploymentID: "d1", ServiceID: j.ServiceID, VolumePath: vp}); got != "" {
			t.Errorf("%s: legacyDir = %q, want \"\"", name, got)
		}
	}
	if _, err := e.run(t, e.acts.EnsureVolume, j); err != nil {
		t.Fatal(err)
	}
	if want := []string{"create cp-vol-" + j.ServiceID}; !slices.Equal(e.docker.calls, want) {
		t.Fatalf("calls = %v, want %v", e.docker.calls, want)
	}
}

// publicResolver answers a public address for every host, keeping the real
// builder off the real DNS (Task 6a guard).
type publicResolver struct{}

func (publicResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.215.14")}, nil
}

// buildLogWriter is a runtime.LogSink that records the build log entries.
type buildLogWriter struct {
	mu      sync.Mutex
	entries []logs.Entry
	err     error
}

func (w *buildLogWriter) Write(_ context.Context, e logs.Entry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, e)
	return w.err
}

func (w *buildLogWriter) messages() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.entries {
		out = append(out, e.Message)
	}
	return out
}

// Task 7 (+ fix round rulings 1, 2, 4, 5): the builder's lines reach the
// build log (source build, this deployment), scrubbed of the variable values
// and the repo token; a failed build ends with short fixed [error] lines,
// " Retrying." while a retry follows; summary mode (BuildLogsFull false)
// starts with the [info] line and drops tool output and raw hints.
func TestBuildImageWritesBuildLog(t *testing.T) {
	const tok = "[build] #1 ghp_tokenvalue123"
	raw := &build.ErrDetectFailed{Hints: []string{"warn: http://169.254.169.254 says SECRET", "No lockfile found."}, Raw: []bool{true, false}}
	cases := []struct {
		name string
		full bool
		err  error
		want []string
	}{
		{"detect failed full", true, raw, []string{"[build] #1 [redacted]",
			"[error] warn: http://169.254.169.254 says SECRET", "[error] No lockfile found. [detect_failed]"}},
		{"detect failed summary", false, raw, []string{"[info] " + msgSummaryMode, "[error] No lockfile found. [detect_failed]"}},
		{"detect failed summary, only raw", false, &build.ErrDetectFailed{Hints: []string{"stderr tail"}, Raw: []bool{true}},
			[]string{"[info] " + msgSummaryMode, "[error] Railpack could not create a build plan for this app. [detect_failed]"}},
		{"worker misconfigured", false, fmt.Errorf("x: %w", build.ErrWorkerMisconfigured),
			[]string{"[info] " + msgSummaryMode, "[error] " + msgWorkerMisconfig}},
		{"invalid root", false, &build.InvalidRootError{Reason: "must be relative"},
			[]string{"[info] " + msgSummaryMode, "[error] Root Directory must be relative. Fix it in Settings. [invalid_root_directory]"}},
		{"symlink", false, build.ErrSymlinkEscape, []string{"[info] " + msgSummaryMode, "[error] " + msgSymlink}},
		{"builder removed", true, build.ErrBuilderRemoved, []string{"[build] #1 [redacted]",
			"[error] This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again. [builder_removed]"}},
		{"repo not found", false, &build.RepoUnreachableError{Reason: build.ReasonRepoNotFound}, []string{"[info] " + msgSummaryMode, "[error] " + msgRepoNotFound}},
		{"repo redirects", false, &build.RepoUnreachableError{Reason: build.ReasonRepoRedirect}, []string{"[info] " + msgSummaryMode, "[error] " + msgRepoRedirect}},
		{"branch not found", false, &build.RepoUnreachableError{Reason: build.ReasonBranchNotFound},
			[]string{"[info] " + msgSummaryMode, "[error] Branch not found in the repository. Check the branch name in Settings. [repo_unreachable]"}},
		{"host forbidden", false, gitsrc.ErrHostForbidden, []string{"[info] " + msgSummaryMode, "[error] " + msgRepoHost}},
		{"host nxdomain", false, &gitsrc.ResolveError{Err: errors.New("lookup h on 10.9.8.7:53: no such host"), NotFound: true},
			[]string{"[info] " + msgSummaryMode, "[error] " + msgRepoHost}},
		{"timeout", false, fmt.Errorf("docker buildx build: %w after 20m0s", build.ErrBuildTimeout), []string{"[info] " + msgSummaryMode, "[error] " + msgBuildTimeout}},
		{"too large", false, &build.RepoTooLargeError{Limit: 500 << 20},
			[]string{"[info] " + msgSummaryMode, "[error] The repository checkout is larger than 500 MiB. Remove large files from the repository or set a Root Directory. [repo_too_large]"}},
		{"build step full", true, &build.BuildStepFailedError{Code: 3}, []string{"[build] #1 [redacted]", "[error] " + msgBuildStepFailedLog}},
		{"build step summary", false, &build.BuildStepFailedError{Code: 3}, []string{"[info] " + msgSummaryMode, "[error] " + msgBuildStepFailed}},
		{"killed, attempt 1 retries", false, &build.BuildStepFailedError{Code: 137}, []string{"[info] " + msgSummaryMode, "[error] " + msgBuildKilled + " Retrying."}},
		{"push retryable", false, errors.New("docker push: exit status 1: denied s3cret-tail"), []string{"[info] " + msgSummaryMode, "[error] " + msgPushFailed + " Retrying."}},
		{"clone retryable", true, errors.New("git clone: exit status 128: fatal: unable to access: 500"), []string{"[build] #1 [redacted]", "[error] " + msgCloneFailed + " Retrying."}},
		{"lookup retryable", false, &gitsrc.ResolveError{Err: errors.New("servfail")}, []string{"[info] " + msgSummaryMode, "[error] " + msgCloneFailed + " Retrying."}},
		{"buildx retryable", true, errors.New("docker buildx build: rpc error: 2000 bytes of stderr"), []string{"[build] #1 [redacted]", "[error] " + msgBuildServer + " Retrying."}},
		{"ok full", true, nil, []string{"[build] #1 [redacted]"}},
		{"ok summary", false, nil, []string{"[info] " + msgSummaryMode}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			w := &buildLogWriter{}
			e.acts.BuildLogs, e.acts.BuildLogsFull = w, tc.full
			j := e.job(t, store.TypeApp)
			stored := "https://x-access-token:ghp_tokenvalue123@example.com/x.git"
			e.setRepoURL(t, j.ServiceID, &stored)
			e.builder.lines = []string{tok}
			e.builder.err = tc.err
			_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
			if (err == nil) != (tc.err == nil) {
				t.Fatalf("err = %v", err)
			}
			got := w.messages()
			if !slices.Equal(got, tc.want) {
				t.Fatalf("log = %q\nwant  %q", got, tc.want)
			}
			for _, m := range got {
				if strings.Contains(m, "exit code") || strings.Contains(m, "s3cret-tail") || strings.Contains(m, "10.9.8.7") {
					t.Fatalf("tenant text %q", m)
				}
			}
			w.mu.Lock()
			for _, en := range w.entries {
				if en.Source != "build" || en.DeploymentID != j.DeploymentID {
					t.Fatalf("entry %+v", en)
				}
			}
			w.mu.Unlock()
		})
	}
}

// Raw [hint] lines from the builder reach a full sink only.
func TestBuildImageRawHintsOnlyInFullMode(t *testing.T) {
	for _, full := range []bool{true, false} {
		e := newEnv(t)
		w := &buildLogWriter{}
		e.acts.BuildLogs, e.acts.BuildLogsFull = w, full
		j := e.job(t, store.TypeApp)
		e.builder.notices = append(e.builder.notices,
			struct {
				msg string
				raw bool
			}{"[hint] warn: http://169.254.169.254 says SECRET", true},
			struct {
				msg string
				raw bool
			}{"[hint] No lockfile found.", false})
		if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
			t.Fatal(err)
		}
		has := slices.Contains(w.messages(), "[hint] warn: http://169.254.169.254 says SECRET")
		if has != full || !slices.Contains(w.messages(), "[hint] No lockfile found.") {
			t.Fatalf("full=%v: %q", full, w.messages())
		}
	}
}

// STAFF-7: a cancelled build (teardown) writes no [error] line.
func TestBuildImageCancelledWritesNoError(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs, e.acts.BuildLogsFull = w, true
	j := e.job(t, store.TypeApp)
	e.builder.cancel = true
	_, _ = e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	for _, m := range w.messages() {
		if strings.HasPrefix(m, "[error]") {
			t.Fatalf("cancelled build wrote %q", m)
		}
	}
}

// Ruling 5: attempts > 1 are marked; the last attempt has no " Retrying.".
func TestAttemptLineAndLastAttempt(t *testing.T) {
	if attemptLine(1, 6) != "" || attemptLine(2, 6) != "[info] Attempt 2 of 6" || attemptLine(3, 0) != "[info] Attempt 3" {
		t.Fatal("attemptLine")
	}
	err := errors.New("docker push: denied")
	if got := failureLines(err, err, true, true); len(got) != 1 || got[0].Text != msgPushFailed {
		t.Fatalf("last attempt: %+v", got)
	}
}

// A Redis failure never changes the build result; with BuildLogs nil (build
// logs off, SEC-5) the builder still gets a sink.
func TestBuildImageBuildLogFailureIsIgnored(t *testing.T) {
	e := newEnv(t)
	e.acts.BuildLogs = &buildLogWriter{err: errors.New("redis down")}
	j := e.job(t, store.TypeApp)
	e.builder.lines = []string{"[build] x"}
	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
		t.Fatal(err)
	}
	e2 := newEnv(t)
	j2 := e2.job(t, store.TypeApp)
	e2.builder.lines = []string{"[build] x"}
	if _, err := e2.run(t, e2.acts.BuildImage, BuildInput{DeploymentID: j2.DeploymentID}); err != nil {
		t.Fatal(err)
	}
	if e2.builder.specs[0].Log == nil {
		t.Fatal("nil sink")
	}
}

// Task 7 ruling 1: a failed build step is non-retryable build_failed; exit
// 137 is retried on attempt 1 only; infra failures stay retryable.
func TestBuildErrorBuildStepFailed(t *testing.T) {
	for name, tc := range map[string]struct {
		err          error
		attempt      int32
		nonRetryable bool
		typ          string
	}{
		"exit 1":         {&build.BuildStepFailedError{Code: 1}, 1, true, "BuildFailed"},
		"exit 1 wrapped": {fmt.Errorf("x: %w", &build.BuildStepFailedError{Code: 1}), 3, true, "BuildFailed"},
		"137 attempt 1":  {&build.BuildStepFailedError{Code: 137}, 1, false, "BuildKilled"},
		"137 attempt 2":  {&build.BuildStepFailedError{Code: 137}, 2, true, "BuildFailed"},
		"pull failure":   {errors.New("docker buildx build: failed to resolve source metadata"), 1, false, ""},
		"rpc error":      {errors.New("docker buildx build: rpc error: code = Unavailable"), 1, false, ""},
		"push failure":   {errors.New("docker push: exit status 1: denied"), 1, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := buildError(tc.err, tc.attempt)
			if isNonRetryable(got) != tc.nonRetryable {
				t.Fatalf("err = %v, nonRetryable want %v", got, tc.nonRetryable)
			}
			var appErr *temporal.ApplicationError
			if tc.typ != "" && (!errors.As(got, &appErr) || appErr.Type() != tc.typ || appErr.Unwrap() != nil) {
				t.Fatalf("err = %v, want type %s", got, tc.typ)
			}
		})
	}
}

// drainGoroutines counts live build.RedisSink drain goroutines.
func drainGoroutines() int {
	buf := make([]byte, 1<<22)
	n := goruntime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "(*RedisSink).drain")
}

// Task 7 STAFF-R2-1: a BuildImage attempt leaves no sink goroutine behind,
// in summary mode as in full mode.
func TestBuildImageLeavesNoSinkGoroutine(t *testing.T) {
	for _, full := range []bool{false, true} {
		e := newEnv(t)
		e.acts.BuildLogs, e.acts.BuildLogsFull = &buildLogWriter{}, full
		j := e.job(t, store.TypeApp)
		before := drainGoroutines()
		for range 5 {
			if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
				t.Fatal(err)
			}
		}
		deadline := time.Now().Add(2 * time.Second)
		for drainGoroutines() > before && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := drainGoroutines(); got > before {
			t.Fatalf("full=%v: %d drain goroutines left (before %d)", full, got, before)
		}
	}
}

// P2-7 PROD-2 / Part 2 gate PROD-5: when discovery routes to the port the
// image EXPOSEs, the EXPOSE warning is dropped (the routed one says the
// same, with the port it used); other warnings stay.
func TestWaitHealthyDiscoveryDropsTheExposeWarning(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.DiscoverAfter = time.Millisecond
	e.docker.open = map[int]bool{3000: true}
	e.docker.listening = []int{3000}
	job := e.job(t, store.TypeApp)
	ctx := context.Background()
	other := exposedPortWarning(4000, 8080) // a different port: kept
	mustT(t, e.st.AddDeploymentWarning(ctx, job.DeploymentID, "unrelated warning"))
	mustT(t, e.st.AddDeploymentWarning(ctx, job.DeploymentID, exposedPortWarning(3000, 8080)))
	mustT(t, e.st.AddDeploymentWarning(ctx, job.DeploymentID, other))
	in := WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Discover: true, DeploymentID: job.DeploymentID, ServiceID: job.ServiceID}
	val, err := e.run(t, e.acts.WaitHealthy, in)
	mustT(t, err)
	var res WaitResult
	mustT(t, val.Get(&res))
	if res.Port != 3000 {
		t.Fatalf("port = %d", res.Port)
	}
	d, err := e.st.GetDeployment(ctx, job.DeploymentID)
	mustT(t, err)
	if want := []string{"unrelated warning", other, res.Warning}; !slices.Equal(d.Warnings, want) {
		t.Fatalf("warnings = %q\nwant %q", d.Warnings, want)
	}
}
