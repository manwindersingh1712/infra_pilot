package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/config"
	"infrapilot/internal/github"
	"infrapilot/internal/logs"
	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/worker/build"
	"infrapilot/internal/workflows"
)

func TestCheckGitVersion(t *testing.T) {
	cases := []struct {
		out     string
		wantErr bool
	}{
		{"git version 2.39.5 (Apple Git-154)\n", false},
		{"git version 2.43.0", false},
		{"git version 2.37.0", false}, // Task 6a SEC-1: http.curloptResolve
		{"git version 2.36.9", true},
		{"git version 2.30.0", true},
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
		Store: &store.Store{}, Secrets: box, Docker: nopDocker{}, Router: nopRouter{}, Builder: nopBuilder{}, Detector: nopDetector{},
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
		"Detector": func(d *activityDeps) { d.Detector = nil },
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

type nopLogWriter struct{}

func (nopLogWriter) Write(context.Context, logs.Entry) error { return nil }

// Plan 4 Task 7 SEC-5 / ruling 2: BUILD_LOGS picks full output or summary
// mode, and newActivities passes the writer and the mode through.
func TestBuildLogModeFollowsConfig(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	if buildLogMode(config.Config{BuildLogs: false}, logger) {
		t.Fatal("off: full mode")
	}
	if !buildLogMode(config.Config{BuildLogs: true}, logger) {
		t.Fatal("on: summary mode")
	}
	if !strings.Contains(buf.String(), "build logs: summary mode") || !strings.Contains(buf.String(), "build logs: full output") {
		t.Fatalf("log:\n%s", buf.String())
	}
	d := fullDeps(t)
	w := nopLogWriter{}
	d.BuildLogs, d.BuildLogsFull = w, true
	acts, err := newActivities(d)
	if err != nil || acts.BuildLogs != w || !acts.BuildLogsFull {
		t.Fatalf("not passed: %v %v %v", acts.BuildLogs, acts.BuildLogsFull, err)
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
type nopDetector struct{ workflows.RepoDetector }
type nopLogs struct{}
type nopTemporal struct{ workflows.WorkflowController }

func (nopLogs) Start(string, string)                              {}
func (nopLogs) Tail(context.Context, string, string) (int, error) { return 0, nil }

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
	if !slices.Equal(names, []string{"DeployWorkflow", "DetectWorkflow", "TeardownWorkflow"}) {
		t.Fatalf("workflows = %v", names)
	}
	if len(r.activities) != 1 || r.activities[0] != any(acts) {
		t.Fatalf("activities = %v", r.activities)
	}
	// The registered struct really has the activities the workflows call.
	typ := reflect.TypeOf(acts)
	for _, m := range []string{"CancelServiceDeploys", "TeardownService", "LoadJob", "BuildImage", "RunContainer",
		"StartDetect", "Detect", "FinishDetect"} {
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

func TestLogGitHubApp(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logGitHubApp(logger, nil)
	if buf.Len() != 0 {
		t.Fatalf("integration off logs %q", buf.String())
	}
	logGitHubApp(logger, &config.GitHubConfig{AppID: 1001, AppSlug: "infra-pilot-test", PrivateKey: key})
	out := buf.String()
	if !strings.Contains(out, `"keyFingerprint":"`+github.KeyFingerprint(key)+`"`) {
		t.Errorf("no fingerprint in %q", out)
	}
	if strings.Contains(out, key.D.String()) {
		t.Error("key material in the log")
	}
}

// T2-2: the self-check runs once beside the startup, and neither a refused
// App nor a hanging GitHub stops the worker.
func TestGithubCheckLoop(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for name, hang := range map[string]bool{"refused": false, "hanging": true} {
		t.Run(name, func(t *testing.T) {
			called := make(chan struct{}, 8)
			answered := make(chan struct{}, 8)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called <- struct{}{}
				if hang {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
				answered <- struct{}{}
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, nil))
			sup := newSupervisor(logger, cancel)
			sup.Start(ctx, "github app check", githubCheckLoop(ctx, &github.App{ID: 1001, Key: key, BaseURL: srv.URL}, logger))
			<-called
			if !hang {
				<-answered
			}
			select {
			case <-ctx.Done():
				t.Error("the check stopped the worker")
			case <-time.After(300 * time.Millisecond):
			}
			cancel()
			sup.Wait()
			if got := strings.Contains(buf.String(), `level=ERROR msg="github app authentication failed"`); got == hang {
				t.Errorf("log:\n%s", buf.String())
			}
			if len(called) != 0 {
				t.Error("more than one call")
			}
		})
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

// fakeMise writes an executable stand-in for the baked mise binary.
func fakeMise(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/false\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLinkRailpackMiseCreatesTheLink(t *testing.T) {
	bin := fakeMise(t, "mise-2026.12.12")
	base := filepath.Join(t.TempDir(), "railpack", "mise")
	if err := linkRailpackMise(base, bin, "2026.12.12"); err != nil {
		t.Fatal(err)
	}
	got, err := os.Readlink(filepath.Join(base, "mise-2026.12.12"))
	if err != nil || got != bin {
		t.Fatalf("link = %q, %v; want %q", got, err, bin)
	}
	fi, err := os.Stat(base)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("base dir mode = %v, %v; want 0700", fi.Mode().Perm(), err)
	}
	// A second start (worker restart with /tmp kept) accepts the same link.
	if err := linkRailpackMise(base, bin, "2026.12.12"); err != nil {
		t.Fatalf("existing correct link: %v", err)
	}
}

func TestLinkRailpackMiseDisabledWhenUnset(t *testing.T) {
	base := filepath.Join(t.TempDir(), "railpack", "mise")
	if err := linkRailpackMise(base, "", "2026.12.12"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("base dir created although RAILPACK_MISE_BIN is empty: %v", err)
	}
}

func TestLinkRailpackMiseRefuses(t *testing.T) {
	good := fakeMise(t, "mise-2026.12.12")
	cases := map[string]func(t *testing.T) (base, bin string){
		"wrong basename": func(t *testing.T) (string, string) {
			return filepath.Join(t.TempDir(), "mise"), fakeMise(t, "mise-2026.1.1")
		},
		"relative path": func(t *testing.T) (string, string) {
			return filepath.Join(t.TempDir(), "mise"), "mise-2026.12.12"
		},
		"missing binary": func(t *testing.T) (string, string) {
			return filepath.Join(t.TempDir(), "mise"), filepath.Join(t.TempDir(), "mise-2026.12.12")
		},
		"binary is a directory": func(t *testing.T) (string, string) {
			d := filepath.Join(t.TempDir(), "mise-2026.12.12")
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(t.TempDir(), "mise"), d
		},
		"regular file at the link path": func(t *testing.T) (string, string) {
			base := t.TempDir()
			if err := os.WriteFile(filepath.Join(base, "mise-2026.12.12"), []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
			return base, good
		},
		"link to another target": func(t *testing.T) (string, string) {
			base := t.TempDir()
			if err := os.Symlink("/bin/sh", filepath.Join(base, "mise-2026.12.12")); err != nil {
				t.Fatal(err)
			}
			return base, good
		},
		"base dir is a symlink": func(t *testing.T) (string, string) {
			dir := t.TempDir()
			base := filepath.Join(dir, "mise")
			if err := os.Symlink(t.TempDir(), base); err != nil {
				t.Fatal(err)
			}
			return base, good
		},
		"base dir writable by others": func(t *testing.T) (string, string) {
			base := filepath.Join(t.TempDir(), "mise")
			if err := os.Mkdir(base, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(base, 0o777); err != nil { // Mkdir is subject to the umask
				t.Fatal(err)
			}
			return base, good
		},
		"parent dir writable by group": func(t *testing.T) (string, string) {
			parent := filepath.Join(t.TempDir(), "railpack")
			if err := os.Mkdir(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, 0o770); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(parent, "mise"), good
		},
		"parent dir is a symlink": func(t *testing.T) (string, string) {
			dir := t.TempDir()
			parent := filepath.Join(dir, "railpack")
			if err := os.Symlink(t.TempDir(), parent); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(parent, "mise"), good
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			base, bin := setup(t)
			err := linkRailpackMise(base, bin, "2026.12.12")
			if err == nil || !strings.Contains(err.Error(), "RAILPACK_MISE_BIN") {
				t.Fatalf("err = %v, want an error naming RAILPACK_MISE_BIN", err)
			}
		})
	}
}

// A directory another user owns is refused even when its mode is private
// (SEC-3). Changing the owner needs root, so this runs only as root.
func TestLinkRailpackMiseRefusesForeignOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown")
	}
	base := filepath.Join(t.TempDir(), "mise")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(base, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	err := linkRailpackMise(base, fakeMise(t, "mise-2026.12.12"), "2026.12.12")
	if err == nil || !strings.Contains(err.Error(), "owned by uid 65534") {
		t.Fatalf("err = %v, want a refusal naming the owner", err)
	}
}

// The owner and mode check itself, on a directory owned by someone else:
// "/" is root's on every Unix, so a non-root run sees a foreign owner.
func TestCheckPrivateDirForeignOwner(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root owns /")
	}
	if err := checkPrivateDir("/"); err == nil || !strings.Contains(err.Error(), "owned by uid 0") {
		t.Fatalf("err = %v, want a refusal naming uid 0", err)
	}
}

// dockerfileArg returns the default of `ARG <name>=<value>` in the worker
// Dockerfile, failing when it is missing or declared twice with different values.
func dockerfileArg(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*ARG\s+` + regexp.QuoteMeta(name) + `=(\S+)\s*$`)
	ms := re.FindAllStringSubmatch(string(data), -1)
	if len(ms) == 0 {
		t.Fatalf("Dockerfile has no ARG %s=<default>", name)
	}
	for _, m := range ms[1:] {
		if m[1] != ms[0][1] {
			t.Fatalf("Dockerfile ARG %s has two defaults: %q and %q", name, ms[0][1], m[1])
		}
	}
	return ms[0][1]
}

// prodWorkerService returns the worker service block of docker-compose.prod.yml
// (from "  worker:" to the next top-level service).
func prodWorkerService(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docker-compose.prod.yml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?ms)^  worker:\n(.*?)(?:^  \S|\z)`).FindStringSubmatch(string(data))
	if m == nil {
		t.Fatal("docker-compose.prod.yml has no worker service")
	}
	return m[1]
}

// The image's hash pins (mise and Railpack, per arch) must be sha256 values.
// The image's mise pin must equal build.RailpackMiseVersion (the link name
// Railpack looks for), and the compose file must point at the baked binary;
// a one-place bump would make Railpack download its own, unverified mise.
func TestDockerfileMisePinMatchesBuild(t *testing.T) {
	if got := dockerfileArg(t, "MISE_VERSION"); got != build.RailpackMiseVersion {
		t.Errorf("Dockerfile ARG MISE_VERSION = %q, build.RailpackMiseVersion %q", got, build.RailpackMiseVersion)
	}
	if want := "RAILPACK_MISE_BIN: /opt/railpack/mise-" + build.RailpackMiseVersion + "\n"; !strings.Contains(prodWorkerService(t), want) {
		t.Errorf("docker-compose.prod.yml worker env lacks %q", strings.TrimSpace(want))
	}
	for _, name := range []string{"MISE_SHA256_AMD64", "MISE_SHA256_ARM64", "RAILPACK_SHA256_AMD64", "RAILPACK_SHA256_ARM64"} {
		if got := dockerfileArg(t, name); !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got) {
			t.Errorf("Dockerfile ARG %s = %q, want 64 lowercase hex digits", name, got)
		}
	}
}

// The prod worker loads the whole env file, so the compose file must blank the
// GitHub secrets that only the API needs (Plan 5 Task 8).
func TestProdWorkerGetsNoAPIGitHubSecrets(t *testing.T) {
	svc := prodWorkerService(t)
	for _, name := range []string{"GITHUB_APP_CLIENT_SECRET", "GITHUB_WEBHOOK_SECRET"} {
		if !strings.Contains(svc, "      "+name+": \"\"\n") {
			t.Errorf("docker-compose.prod.yml worker env does not blank %s", name)
		}
	}
}

// CTO-1 relies on the worker's /tmp being noexec. Docker's tmpfs defaults
// include it today, but a rewrite to the long syntax or an option list
// without it would drop it silently (SEC-4).
func TestProdWorkerTmpIsNoexec(t *testing.T) {
	m := regexp.MustCompile(`(?m)^\s+- /tmp:(\S+)\s*$`).FindStringSubmatch(prodWorkerService(t))
	if m == nil {
		t.Fatal("docker-compose.prod.yml worker has no `- /tmp:<options>` tmpfs entry")
	}
	opts := strings.Split(m[1], ",")
	for _, want := range []string{"noexec", "nosuid", "nodev"} {
		if !slices.Contains(opts, want) {
			t.Errorf("worker /tmp options %q lack %s", m[1], want)
		}
	}
	if slices.Contains(opts, "exec") {
		t.Errorf("worker /tmp options %q contain exec", m[1])
	}
	if !slices.ContainsFunc(opts, func(o string) bool { return strings.HasPrefix(o, "size=") }) {
		t.Errorf("worker /tmp options %q have no size limit", m[1])
	}
}

// Outside development, a worker without the baked mise is on Railpack's
// unverified download path: say so (STAFF-5).
func TestLogRailpackMise(t *testing.T) {
	cases := []struct {
		name, appEnv, miseBin, want, notWant string
	}{
		{"production without mise", "production", "", "level=WARN msg=\"RAILPACK_MISE_BIN is empty", "linked"},
		{"production with mise", "production", "/opt/railpack/mise-2026.12.12", "railpack mise linked", "WARN"},
		{"development without mise", "development", "", "", "RAILPACK_MISE_BIN"},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		logRailpackMise(slog.New(slog.NewTextHandler(&buf, nil)), config.Config{AppEnv: tc.appEnv, RailpackMiseBin: tc.miseBin})
		out := buf.String()
		if tc.want != "" && !strings.Contains(out, tc.want) {
			t.Errorf("%s: log %q lacks %q", tc.name, out, tc.want)
		}
		if strings.Contains(out, tc.notWant) {
			t.Errorf("%s: log %q contains %q", tc.name, out, tc.notWant)
		}
	}
}

// Task 4 STAFF-2: the worker refuses to start with RAILPACK_VERBOSE set, even
// empty, and names the variable.
func TestCheckRailpackVerbose(t *testing.T) {
	env := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	if err := checkRailpackVerbose(env(map[string]string{"PATH": "/bin"})); err != nil {
		t.Fatalf("unset: %v", err)
	}
	for _, v := range []string{"1", "", "false"} {
		err := checkRailpackVerbose(env(map[string]string{"RAILPACK_VERBOSE": v}))
		if err == nil || !strings.Contains(err.Error(), "RAILPACK_VERBOSE is set") {
			t.Fatalf("%q: err = %v", v, err)
		}
	}
}

// STAFF-4: every Builder field comes from the config, the cache-key secret
// is HKDF(ENV_ENCRYPTION_KEY, "build-cache-key"), the secrets-hash key
// HKDF(ENV_ENCRYPTION_KEY, "build-secrets-hash") and GitHubToken is
// RAILPACK_GITHUB_TOKEN (Task 6).
func TestNewImageBuilderWiresTheConfig(t *testing.T) {
	key := bytes.Repeat([]byte{5}, 32)
	cfg := config.Config{BuilderName: "b1", BuilderMemory: "3g", BuilderCPUs: 3, BuildTimeout: 7 * time.Minute,
		MaxRepoBytes: 1 << 20, RailpackBin: "/opt/railpack", RailpackVersion: "0.46.2",
		RailpackPrepareTimeout: 90 * time.Second, BuildWorkdir: "/tmp/w", EnvEncryptionKey: key,
		RailpackGitHubToken: "ghp_wired"}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r := runtime.ExecRunner{}
	b, err := newImageBuilder(cfg, r, logger)
	if err != nil {
		t.Fatal(err)
	}
	want, err := secrets.DeriveKey(key, "build-cache-key")
	if err != nil {
		t.Fatal(err)
	}
	wantHash, err := secrets.DeriveKey(key, "build-secrets-hash")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.SecretsHashKey, wantHash) || bytes.Equal(b.SecretsHashKey, b.CacheKeySecret) || b.GitHubToken != "ghp_wired" {
		t.Fatalf("secrets-hash key or token not wired")
	}
	if b.Name != "b1" || b.Memory != "3g" || b.CPUs != 3 || b.BuildTimeout != 7*time.Minute || b.MaxRepoBytes != 1<<20 ||
		b.RailpackBin != "/opt/railpack" || b.RailpackFrontend != cfg.RailpackFrontend() || b.PrepareTimeout != 90*time.Second ||
		b.WorkRoot != "/tmp/w" || b.Log != logger || b.R != r || !bytes.Equal(b.CacheKeySecret, want) {
		t.Fatalf("builder %+v", b)
	}
	if !strings.Contains(b.RailpackFrontend, "@sha256:") {
		t.Fatalf("frontend %q is not pinned by digest", b.RailpackFrontend)
	}
	if logs.Len() != 0 {
		t.Fatalf("logged: %s", logs.String())
	}
	// Plan 5: clone tokens only with the GitHub App configured.
	if b.Tokens != nil {
		t.Fatalf("token source without GITHUB_APP_ID: %v", b.Tokens)
	}
	appKey := &rsa.PrivateKey{}
	cfg.GitHub = &config.GitHubConfig{AppID: 1001, PrivateKey: appKey}
	b, err = newImageBuilder(cfg, r, logger)
	if err != nil {
		t.Fatal(err)
	}
	if ts, ok := b.Tokens.(build.AppTokens); !ok || ts.App == nil || ts.App.ID != 1001 || ts.App.Key != appKey || ts.App.BaseURL != "" {
		t.Fatalf("token source %v", b.Tokens)
	}
	cfg.EnvEncryptionKey = nil
	if _, err := newImageBuilder(cfg, r, logger); err == nil {
		t.Fatal("a missing ENV_ENCRYPTION_KEY must refuse")
	}
}

// Plan 4 Task 10 fix round 1 (STAFF-2/SEC-3): the startup sweep calls both
// sweeps (env files with the worker's temp dir and the 10 min age) and only
// logs their failures.
func TestSweepLeftovers(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	var gotDir string
	var gotAge time.Duration
	sweepLeftovers(context.Background(), log,
		func(context.Context) (int, error) { return 2, nil }, "/tmp/x",
		func(dir string, age time.Duration) (int, error) { gotDir, gotAge = dir, age; return 1, nil })
	if gotDir != "/tmp/x" || gotAge != envFileMaxAge || !strings.Contains(buf.String(), "removed one-shot containers") ||
		!strings.Contains(buf.String(), "removed stale env files") {
		t.Fatalf("dir %q age %s log %s", gotDir, gotAge, buf.String())
	}
	buf.Reset()
	sweepLeftovers(context.Background(), log,
		func(context.Context) (int, error) { return 0, errors.New("docker down") }, "/tmp/x",
		func(string, time.Duration) (int, error) { return 0, errors.New("no dir") })
	if strings.Count(buf.String(), "level=WARN") != 2 {
		t.Fatalf("log %s", buf.String())
	}
}

// R2-2: the stack label depends on the database's host, port and name only.
func TestStackID(t *testing.T) {
	a, err := stackID("postgresql://u:pw1@127.0.0.1:5432/cp?sslmode=disable")
	if err != nil || !regexp.MustCompile(`^st[0-9a-f]{12}$`).MatchString(a) {
		t.Fatalf("%q %v", a, err)
	}
	same, _ := stackID("postgresql://other:pw2@127.0.0.1:5432/cp?sslmode=disable")
	port, _ := stackID("postgresql://u:pw1@127.0.0.1:47432/cp?sslmode=disable")
	db, _ := stackID("postgresql://u:pw1@127.0.0.1:5432/smoke?sslmode=disable")
	if same != a || port == a || db == a || port == db {
		t.Fatalf("a %s same %s port %s db %s", a, same, port, db)
	}
	if _, err := stackID("postgresql://u:secret-pw@%zz/x"); err == nil || strings.Contains(err.Error(), "secret-pw") {
		t.Fatalf("err %v", err)
	}
}

// Task 11 fix round 1 SEC-2: the startup sweep removes detect-* work dirs
// (a symlink named detect-* is removed, never followed) and nothing else.
func TestSweepDetectDirs(t *testing.T) {
	wd := t.TempDir()
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"detect-run1/repo/sub", "dep1/repo"} {
		if err := os.MkdirAll(filepath.Join(wd, d), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(wd, "detect-link")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	sweepDetectDirs(slog.New(slog.NewTextHandler(&buf, nil)), wd)
	entries, _ := os.ReadDir(wd)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"dep1"}) {
		t.Fatalf("left %v", names)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("the symlink target was touched: %v", err)
	}
	if !strings.Contains(buf.String(), "removed=2") {
		t.Fatalf("log %s", buf.String())
	}
	sweepDetectDirs(slog.New(slog.NewTextHandler(&buf, nil)), filepath.Join(wd, "missing")) // no panic, no error
}

type fakeRegistryChecker struct{ login, open error }

func (f fakeRegistryChecker) CheckRegistryLogin(context.Context) error     { return f.login }
func (f fakeRegistryChecker) CheckRegistryProtected(context.Context) error { return f.open }

// Plan 4 P2-7 fix round (SEC-1): the login check is fatal outside
// development, a WARN in development; an open registry is a WARN.
func TestCheckRegistry(t *testing.T) {
	prod := config.Config{AppEnv: "production", RegistryHost: "localhost:5001", RegistryUser: "cp", RegistryPassword: "x"}
	dev := prod
	dev.AppEnv = "development"
	noCreds := dev
	noCreds.RegistryUser, noCreds.RegistryPassword = "", ""
	for _, c := range []struct {
		name    string
		cfg     config.Config
		chk     fakeRegistryChecker
		wantErr bool
		wantLog string
	}{
		{"prod ok", prod, fakeRegistryChecker{}, false, "internal registry refuses anonymous requests"},
		{"prod login refused", prod, fakeRegistryChecker{login: runtime.ErrRegistryLogin}, true, ""},
		{"dev login refused", dev, fakeRegistryChecker{login: runtime.ErrRegistryLogin}, false, "login check failed"},
		{"dev without credentials", noCreds, fakeRegistryChecker{open: runtime.ErrRegistryOpen}, false, "image services are refused"},
		{"prod open registry", prod, fakeRegistryChecker{open: runtime.ErrRegistryOpen}, false, "serves anonymous requests"},
	} {
		var buf bytes.Buffer
		err := checkRegistry(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), c.cfg, c.chk)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err %v", c.name, err)
		}
		if c.wantLog != "" && !strings.Contains(buf.String(), c.wantLog) {
			t.Errorf("%s: log %s", c.name, buf.String())
		}
		if strings.Contains(buf.String(), "RegistryPassword") || (c.cfg.RegistryPassword != "" && strings.Contains(buf.String(), "password=")) {
			t.Errorf("%s: log mentions the password: %s", c.name, buf.String())
		}
	}
}

func TestPurgeDeliveries(t *testing.T) {
	for name, c := range map[string]struct {
		n    int64
		err  error
		want string
	}{"purged": {3, nil, "count=3"}, "nothing": {0, nil, ""}, "failed": {0, errors.New("db down"), "level=WARN"}} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			var age time.Duration
			purgeDeliveries(context.Background(), func(_ context.Context, d time.Duration) (int64, error) { age = d; return c.n, c.err },
				slog.New(slog.NewTextHandler(&buf, nil)))
			if age != 7*24*time.Hour || (c.want == "") != (buf.Len() == 0) || !strings.Contains(buf.String(), c.want) {
				t.Fatalf("age %s, log %q", age, buf.String())
			}
		})
	}
}

// The pool gets every builder setting, the stack id and a name key of its
// own (not the cache-key or secrets-hash key), and refuses to exist without
// a stack id: its sweeps would then match other installations' builders.
func TestNewBuilderPoolWiresTheConfig(t *testing.T) {
	key := bytes.Repeat([]byte{5}, 32)
	cfg := config.Config{BuilderName: "b1", BuilderMemory: "3g", BuilderCPUs: 3, BuilderIdle: 7 * time.Minute, BuilderMax: 6, EnvEncryptionKey: key}
	logger := slog.New(slog.DiscardHandler)
	n := -1
	p, err := newBuilderPool(cfg, runtime.ExecRunner{}, "stabc", logger, func(v int) { n = v })
	if err != nil {
		t.Fatal(err)
	}
	nameKey, _ := secrets.DeriveKey(key, "builder-name")
	cacheKey, _ := secrets.DeriveKey(key, cacheKeyLabel)
	if p.R == nil || p.Prefix != "b1" || p.Stack != "stabc" || p.Memory != "3g" || p.CPUs != 3 || p.Idle != 7*time.Minute || p.Max != 6 ||
		p.Log != logger || !bytes.Equal(p.Key, nameKey) || bytes.Equal(p.Key, cacheKey) || bytes.Equal(p.Key, key) {
		t.Fatalf("pool %+v", p)
	}
	if p.Gauge(2); n != 2 {
		t.Fatal("gauge not wired")
	}
	scope := build.BuilderScope("p1", "s1", nil)
	if got := p.Name(scope); got != build.BuilderName("b1", "stabc", nameKey, scope) || !strings.HasPrefix(got, "b1-stabc-") {
		t.Fatalf("name %q", got)
	}
	if _, err := newBuilderPool(cfg, runtime.ExecRunner{}, "", logger, nil); err == nil {
		t.Fatal("a pool without a stack id")
	}
	cfg.EnvEncryptionKey = nil
	if _, err := newBuilderPool(cfg, runtime.ExecRunner{}, "stabc", logger, nil); err == nil {
		t.Fatal("a pool without a key")
	}
}
