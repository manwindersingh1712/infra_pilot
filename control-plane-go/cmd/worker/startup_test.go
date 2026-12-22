package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/config"
	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/workflows"
)

func TestCheckGitVersion(t *testing.T) {
	cases := []struct {
		out     string
		wantErr bool
	}{
		{"git version 2.39.5 (Apple Git-154)\n", false},
		{"git version 2.43.0", false},
		{"git version 2.30.0", false},
		{"git version 3.0.1", false},
		{"git version 2.29.9", true},
		{"git version 1.9.5", true},
		{"", true},
		{"not git at all", true},
	}
	for _, c := range cases {
		v, err := checkGitVersion(c.out)
		if (err != nil) != c.wantErr {
			t.Errorf("checkGitVersion(%q) = %q, %v; wantErr %v", c.out, v, err, c.wantErr)
		}
	}
	if v, _ := checkGitVersion("git version 2.39.5 (Apple Git-154)"); v != "2.39.5" {
		t.Errorf("version = %q", v)
	}
}

func TestPrepareEnvDisablesGitPrompts(t *testing.T) {
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	if err := prepareEnv(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("GIT_TERMINAL_PROMPT"); got != "0" {
		t.Fatalf("GIT_TERMINAL_PROMPT = %q, want 0", got)
	}
}

func fullDeps(t *testing.T) activityDeps {
	t.Helper()
	box, err := secrets.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return activityDeps{
		Store: &store.Store{}, Secrets: box, Docker: nopDocker{}, Router: nopRouter{}, Builder: nopBuilder{},
		Logs: nopLogs{}, Temporal: nopTemporal{}, Metrics: metrics.NewWorker(), Log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		Cfg: workflows.ActivityConfig{HealthTimeout: time.Minute},
	}
}

func TestNewActivitiesRejectsNilFields(t *testing.T) {
	acts, err := newActivities(fullDeps(t))
	if err != nil {
		t.Fatal(err)
	}
	if acts.Logs == nil || acts.Metrics == nil || acts.Log == nil {
		t.Fatal("Logs, Metrics and Log must be set")
	}
	if acts.Cfg.HealthInterval != healthInterval || acts.Cfg.HealthTimeout != time.Minute {
		t.Fatalf("health config = %+v", acts.Cfg)
	}
	for name, mut := range map[string]func(*activityDeps){
		"Store":    func(d *activityDeps) { d.Store = nil },
		"Secrets":  func(d *activityDeps) { d.Secrets = nil },
		"Docker":   func(d *activityDeps) { d.Docker = nil },
		"Router":   func(d *activityDeps) { d.Router = nil },
		"Builder":  func(d *activityDeps) { d.Builder = nil },
		"Logs":     func(d *activityDeps) { d.Logs = nil },
		"Temporal": func(d *activityDeps) { d.Temporal = nil },
		"Metrics":  func(d *activityDeps) { d.Metrics = nil },
		"Log":      func(d *activityDeps) { d.Log = nil },
	} {
		d := fullDeps(t)
		mut(&d)
		if _, err := newActivities(d); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("nil %s: err = %v", name, err)
		}
	}
	d := fullDeps(t)
	d.Cfg.HealthTimeout = 0
	if _, err := newActivities(d); err == nil {
		t.Error("zero HealthTimeout must be rejected")
	}
}

func TestSupervisorLogsExitAndCancels(t *testing.T) {
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sup := newSupervisor(slog.New(slog.NewTextHandler(&buf, nil)), cancel)
	sup.Start(ctx, "failing loop", func() error { return errors.New("boom") })
	sup.Wait()
	if ctx.Err() == nil {
		t.Fatal("a failing loop must cancel the root context")
	}
	if out := buf.String(); !strings.Contains(out, "failing loop stopped") || !strings.Contains(out, "boom") {
		t.Fatalf("log = %s", out)
	}

	// A loop that returns nil while the process is still running is a bug:
	// log it and stop the process.
	buf.Reset()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	sup2 := newSupervisor(slog.New(slog.NewTextHandler(&buf, nil)), cancel2)
	sup2.Start(ctx2, "early", func() error { return nil })
	sup2.Wait()
	if ctx2.Err() == nil || !strings.Contains(buf.String(), "early exited unexpectedly") {
		t.Fatalf("ctx err = %v, log = %s", ctx2.Err(), buf.String())
	}

	// A loop that ends because the context ended is a normal shutdown: logged, no error level.
	buf.Reset()
	ctx3, cancel3 := context.WithCancel(context.Background())
	sup3 := newSupervisor(slog.New(slog.NewTextHandler(&buf, nil)), cancel3)
	sup3.Start(ctx3, "outbox starter", func() error { <-ctx3.Done(); return nil })
	cancel3()
	sup3.Wait()
	if out := buf.String(); !strings.Contains(out, "outbox starter stopped") || strings.Contains(out, "level=ERROR") {
		t.Fatalf("log = %s", out)
	}
}

// composePorts returns the published port entries of every service in the
// base compose file, keyed by service name. A missing file fails the test: it
// lives in this module, so a skip would silently disable the guards (STAFF-7).
func composePorts(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatalf("read compose file: %v", err)
	}
	ports := map[string][]string{}
	inServices, service, inPorts := false, "", false
	for _, l := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " "))
		switch {
		case indent == 0:
			inServices, service, inPorts = trimmed == "services:", "", false
		case inServices && indent == 2 && strings.HasSuffix(trimmed, ":"):
			service, inPorts = strings.TrimSuffix(trimmed, ":"), false
			ports[service] = nil
		case service != "" && indent == 4:
			inPorts = trimmed == "ports:"
		case service != "" && inPorts && strings.HasPrefix(trimmed, "- "):
			ports[service] = append(ports[service], strings.TrimPrefix(trimmed, "- "))
		}
	}
	if len(ports) == 0 {
		t.Fatal("no services found in the compose file")
	}
	return ports
}

func TestComposeTemporalIsLoopbackOnly(t *testing.T) {
	temporal := composePorts(t)["temporal"]
	if len(temporal) == 0 {
		t.Fatal("no temporal port mappings found")
	}
	for _, p := range temporal {
		if !strings.HasPrefix(p, `"127.0.0.1:`) {
			t.Errorf("temporal port is not bound to loopback: %s", p)
		}
	}
}

// SEC-1: every published port of the base compose binds loopback. Postgres,
// ClickHouse and the registry have no or a default password, nginx fronts
// tenant apps; none of them may be reachable from the LAN. Only the short,
// quoted "127.0.0.1:host:container" form passes (the long form could hide a
// host_ip-less entry from this line parser).
func TestComposePublishedPortsAreLoopbackOnly(t *testing.T) {
	seen := 0
	for service, list := range composePorts(t) {
		for _, p := range list {
			seen++
			if !strings.HasPrefix(p, `"127.0.0.1:`) {
				t.Errorf("%s publishes %s on every interface; use \"127.0.0.1:host:container\"", service, p)
			}
		}
	}
	if seen < 5 {
		t.Fatalf("found only %d published ports; the parser no longer matches the compose layout", seen)
	}
}

type nopDocker struct{ workflows.ContainerRuntime }
type nopRouter struct{ workflows.Router }
type nopBuilder struct{ workflows.ImageBuilder }
type nopLogs struct{}
type nopTemporal struct{ workflows.WorkflowController }

func (nopLogs) Start(string, string) {}

func TestResumeLoopDoesNotBlockOthersOrCancel(t *testing.T) {
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// One logger for both: a handler serialises writes with its own mutex, so
	// two handlers over one bytes.Buffer would race (T26).
	log := slog.New(slog.NewTextHandler(&buf, nil))
	sup := newSupervisor(log, cancel)

	release := make(chan struct{})
	sup.Start(ctx, "resume", resumeLoop(ctx, log, func() int {
		<-release // a hung Docker daemon
		return 3
	}))
	other := make(chan struct{})
	sup.Start(ctx, "other", func() error { close(other); <-ctx.Done(); return nil })
	select {
	case <-other:
	case <-time.After(2 * time.Second):
		t.Fatal("a slow resume delayed the other loops")
	}
	close(release)
	time.Sleep(100 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("a finished resume must not cancel the root context")
	}
	cancel()
	sup.Wait()
	out := buf.String()
	if !strings.Contains(out, "count=3") || strings.Contains(out, "exited unexpectedly") {
		t.Fatalf("log = %s", out)
	}
}

// STAFF-3/SEC-4: a relative NGINX_ROUTES_DIR warns only when the resolved
// directory does not exist (the worker was started from the wrong directory and
// would create a stray routes dir nginx never reads). An existing one logs INFO.
func TestResolveRoutesDirWarnsOnlyWhenRelativeDirIsMissing(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	t.Chdir(t.TempDir())

	got := resolveRoutesDir("infra/nginx/conf.d/routes", log)
	if !filepath.IsAbs(got) || !strings.HasSuffix(got, filepath.FromSlash("infra/nginx/conf.d/routes")) {
		t.Fatalf("relative dir must resolve to an absolute path, got %q", got)
	}
	if out := buf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "does not exist") {
		t.Fatalf("a missing relative dir must warn, got %q", out)
	}

	if err := os.MkdirAll(filepath.FromSlash("infra/nginx/conf.d/routes"), 0o755); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	got2 := resolveRoutesDir("infra/nginx/conf.d/routes", log)
	if got2 != got {
		t.Fatalf("got %q, want %q", got2, got)
	}
	if out := buf.String(); strings.Contains(out, "level=WARN") || !strings.Contains(out, "level=INFO") || !strings.Contains(out, got) {
		t.Fatalf("an existing relative dir must log INFO with the resolved path, got %q", out)
	}

	buf.Reset()
	abs := t.TempDir()
	if got := resolveRoutesDir(abs, log); got != abs || buf.Len() != 0 {
		t.Fatalf("absolute dir must pass through silently, got %q log=%q", got, buf.String())
	}
}

// Ruling 5 (SEC-5): the legacy volume root must not be a symlink.
func TestCheckLegacyVolumeRoot(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{"", real, filepath.Join(dir, "missing")} {
		if err := checkLegacyVolumeRoot(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{link, dangling} {
		err := checkLegacyVolumeRoot(bad)
		if err == nil || !strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), "LEGACY_VOLUME_ROOT") {
			t.Errorf("%q: err = %v, want a fatal error naming the path", bad, err)
		}
	}
	// A symlink in a parent directory is not the root itself.
	if err := checkLegacyVolumeRoot(filepath.Join(link, "child")); err != nil {
		t.Errorf("missing child below a linked parent: %v", err)
	}
}

// run refuses to start on a symlinked legacy root before it touches anything else.
func TestRunRefusesSymlinkedLegacyVolumeRoot(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "cp-volumes")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{EnvEncryptionKey: bytes.Repeat([]byte{1}, 32), LegacyVolumeRoot: link, DatabaseURL: "postgres://127.0.0.1:1/none"}
	err := run(cfg, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "LEGACY_VOLUME_ROOT") {
		t.Fatalf("err = %v", err)
	}
}

type recordingRegistry struct {
	workflows  []any
	activities []any
}

func (r *recordingRegistry) RegisterWorkflow(w any) { r.workflows = append(r.workflows, w) }
func (r *recordingRegistry) RegisterActivity(a any) { r.activities = append(r.activities, a) }

// Ruling 6 (STAFF-4c): DeployWorkflow, TeardownWorkflow and the activities are registered.
func TestRegisterWorkflowsAndActivities(t *testing.T) {
	acts := &workflows.Activities{}
	r := &recordingRegistry{}
	registerWorkflowsAndActivities(r, acts)
	names := make([]string, 0, len(r.workflows))
	for _, w := range r.workflows {
		names = append(names, runtimeFuncName(w))
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"DeployWorkflow", "TeardownWorkflow"}) {
		t.Fatalf("workflows = %v", names)
	}
	if len(r.activities) != 1 || r.activities[0] != any(acts) {
		t.Fatalf("activities = %v", r.activities)
	}
	// The registered struct really has the activities the workflows call.
	typ := reflect.TypeOf(acts)
	for _, m := range []string{"CancelServiceDeploys", "TeardownService", "LoadJob", "BuildImage", "RunContainer"} {
		if _, ok := typ.MethodByName(m); !ok {
			t.Errorf("Activities has no %s", m)
		}
	}
}

func runtimeFuncName(f any) string {
	n := goruntime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
	return n[strings.LastIndex(n, ".")+1:]
}

func TestLogEncryptionKeyFingerprint(t *testing.T) {
	key := bytes.Repeat([]byte{0x5a}, 32)
	var buf bytes.Buffer
	logEncryptionKey(slog.New(slog.NewTextHandler(&buf, nil)), key)
	out := buf.String()
	if !strings.Contains(out, "envKeyFingerprint="+secrets.Fingerprint(key)) {
		t.Fatalf("no fingerprint in %q", out)
	}
	if strings.Contains(out, string(key)) || strings.Contains(out, base64.StdEncoding.EncodeToString(key)) {
		t.Fatalf("key material in %q", out)
	}
}

// STAFF-1: after cp_nginx is recreated it is only on cp_net; the startup
// reconcile reattaches it to the network of every project with a running
// deployment. Failures and hangs are logged, never fatal, and bounded.
func TestReconcileNginxNetworks(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	var got []string
	attach := func(ctx context.Context, network string) error {
		got = append(got, network)
		switch network {
		case "cp-proj-bad":
			return errors.New("permission denied")
		case "cp-proj-gone": // a stale deployment row: nothing to route to
			return fmt.Errorf("attach: %w", runtime.ErrNoSuchNetwork)
		case "cp-proj-hang":
			<-ctx.Done() // a hung Docker daemon
			return ctx.Err()
		}
		return nil
	}
	start := time.Now()
	n := reconcileNginxNetworks(context.Background(), log, []string{"p1", "bad", "gone", "hang", "p2"}, attach, 50*time.Millisecond, time.Minute)
	if n != 2 {
		t.Fatalf("attached = %d, want 2", n)
	}
	if want := []string{"cp-proj-p1", "cp-proj-bad", "cp-proj-gone", "cp-proj-hang", "cp-proj-p2"}; !slices.Equal(got, want) {
		t.Fatalf("networks = %v, want %v (never a shared network)", got, want)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("a hung attach was not bounded by the per-call timeout")
	}
	out := buf.String()
	if strings.Contains(out, "level=ERROR") || !strings.Contains(out, "cp-proj-bad") ||
		!strings.Contains(out, "reconciled nginx project networks") || !strings.Contains(out, "attached=2") || !strings.Contains(out, "failed=2") || !strings.Contains(out, "skipped=1") ||
		strings.Contains(out, "level=WARN msg=\"nginx network reconcile: attach failed\" network=cp-proj-gone") {
		t.Fatalf("log = %s", out)
	}

	// The overall budget stops the loop: nothing after it is attempted.
	got, buf = nil, bytes.Buffer{}
	log = slog.New(slog.NewTextHandler(&buf, nil))
	if n := reconcileNginxNetworks(context.Background(), log, []string{"hang", "p3"}, attach, time.Minute, 50*time.Millisecond); n != 0 {
		t.Fatalf("attached = %d after the budget ran out", n)
	}
	if !slices.Equal(got, []string{"cp-proj-hang"}) || !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("networks = %v, log = %s", got, buf.String())
	}

	// No running projects: no docker call, no warning.
	got, buf = nil, bytes.Buffer{}
	log = slog.New(slog.NewTextHandler(&buf, nil))
	if n := reconcileNginxNetworks(context.Background(), log, nil, attach, time.Second, time.Second); n != 0 || got != nil || strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("n = %d, networks = %v, log = %s", n, got, buf.String())
	}
}
