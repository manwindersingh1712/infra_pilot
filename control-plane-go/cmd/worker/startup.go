package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/workflows"
)

// healthInterval is how often WaitHealthy probes (the activity default).
const healthInterval = 2 * time.Second

const (
	minGitMajor = 2
	minGitMinor = 30 // spec section 14: git switch --detach --end-of-options
)

var gitVersionRE = regexp.MustCompile(`git version (\d+)\.(\d+)\.(\d+)`)

// checkGitVersion parses `git --version` output and returns the version as
// "major.minor.patch", or an error when it is unreadable or below 2.30.
func checkGitVersion(out string) (string, error) {
	m := gitVersionRE.FindStringSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("cannot parse git version from %q", out)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	v := m[1] + "." + m[2] + "." + m[3]
	if major < minGitMajor || (major == minGitMajor && minor < minGitMinor) {
		return v, fmt.Errorf("git %s is too old: the worker needs git %d.%d or newer", v, minGitMajor, minGitMinor)
	}
	return v, nil
}

// prepareEnv sets process environment the build steps inherit. A private repo
// without credentials must fail fast instead of waiting for a prompt until the
// build timeout (FWD-A2).
func prepareEnv() error { return os.Setenv("GIT_TERMINAL_PROMPT", "0") }

// checkLegacyVolumeRoot refuses a LEGACY_VOLUME_ROOT that is itself a symlink:
// purge deletes <root>/<serviceId> through os.Root, which confines the child but
// trusts the root, so a link there would aim the deletion elsewhere (SEC-5). A
// missing directory is fine (nothing to purge); an empty path disables the feature.
func checkLegacyVolumeRoot(root string) error {
	if root == "" {
		return nil
	}
	fi, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("LEGACY_VOLUME_ROOT %q: %w", root, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("LEGACY_VOLUME_ROOT %q is a symlink; point it at the real directory", root)
	}
	return nil
}

// registry is the part of worker.Worker that registration uses.
type registry interface {
	RegisterWorkflow(w any)
	RegisterActivity(a any)
}

// registerWorkflowsAndActivities registers everything the task queue serves.
// A workflow or activity missing here only shows up at run time, so a test
// pins the set.
func registerWorkflowsAndActivities(r registry, acts *workflows.Activities) {
	r.RegisterWorkflow(workflows.DeployWorkflow)
	r.RegisterWorkflow(workflows.TeardownWorkflow)
	r.RegisterActivity(acts)
}

// activityDeps are the collaborators of workflows.Activities.
type activityDeps struct {
	Store   *store.Store
	Secrets *secrets.Box
	Docker  workflows.ContainerRuntime
	Router  workflows.Router
	Builder workflows.ImageBuilder
	Logs    workflows.LogStarter
	// Temporal cancels in-flight deploy workflows during teardown.
	Temporal workflows.WorkflowController
	Metrics  *metrics.Worker
	Log      *slog.Logger
	Cfg      workflows.ActivityConfig
}

// newActivities builds Activities and refuses a nil collaborator or a zero
// health timeout, so a wiring mistake fails at startup, not mid-deployment.
func newActivities(d activityDeps) (*workflows.Activities, error) {
	var missing []string
	for name, nilField := range map[string]bool{
		"Store": d.Store == nil, "Secrets": d.Secrets == nil, "Docker": d.Docker == nil,
		"Router": d.Router == nil, "Builder": d.Builder == nil, "Logs": d.Logs == nil,
		"Metrics": d.Metrics == nil, "Temporal": d.Temporal == nil, "Log": d.Log == nil,
	} {
		if nilField {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("activities: nil dependencies: %v", missing)
	}
	if d.Cfg.HealthTimeout <= 0 {
		return nil, errors.New("activities: HealthTimeout must be positive")
	}
	d.Cfg.HealthInterval = healthInterval
	return &workflows.Activities{
		Store: d.Store, Secrets: d.Secrets, Docker: d.Docker, Router: d.Router, Builder: d.Builder,
		Logs: d.Logs, Temporal: d.Temporal, Metrics: d.Metrics, Log: d.Log, Cfg: d.Cfg,
	}, nil
}

// supervisor runs the worker's background loops. Any loop that ends while the
// process is still running cancels the root context, so a supervisor restarts
// the whole process instead of leaving it half alive.
type supervisor struct {
	log    *slog.Logger
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newSupervisor(log *slog.Logger, cancel context.CancelFunc) *supervisor {
	return &supervisor{log: log, cancel: cancel}
}

// Start runs fn in a goroutine and logs how it ended.
func (s *supervisor) Start(ctx context.Context, name string, fn func() error) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		switch err := fn(); {
		case err != nil:
			s.log.Error(name+" stopped", "err", err)
			s.cancel()
		case ctx.Err() != nil:
			s.log.Info(name + " stopped")
		default:
			s.log.Error(name + " exited unexpectedly")
			s.cancel()
		}
	}()
}

// Wait blocks until every started loop has returned.
func (s *supervisor) Wait() { s.wg.Wait() }

// resumeList converts running deployments to log-stream resume entries,
// skipping rows without a container.
func resumeList(running []store.Deployment) []runtime.Running {
	out := make([]runtime.Running, 0, len(running))
	for _, d := range running {
		if d.ContainerID != nil {
			out = append(out, runtime.Running{DeploymentID: d.ID, ContainerID: *d.ContainerID})
		}
	}
	return out
}

// resumeLoop adapts a log-stream resume to a supervised loop. resume may be
// slow (one docker inspect per container), so it runs under the supervisor and
// does not delay the other loops. A normal finish is not "unexpected": the
// loop then waits for ctx so the supervisor does not cancel the process (T26 STAFF-1).
func resumeLoop(ctx context.Context, log *slog.Logger, resume func() int) func() error {
	return func() error {
		log.Info("resumed log streams", "count", resume())
		<-ctx.Done()
		return nil
	}
}

// reconcileNginxNetworks reattaches nginx to the network of every project with
// a running deployment. nginx joins a project network only during a deploy, so
// a recreated cp_nginx (compose up after a config change) is on cp_net alone
// and every running app answers 502 until its next deploy (STAFF-1). Network
// names come only from workflows.NetworkName, so nginx is never attached to a
// shared network. Each attach gets perCall and the whole pass gets budget;
// a missing network is skipped (INFO), other failures are logged as
// warnings, and nothing stops the worker. It returns how many networks were
// attached.
func reconcileNginxNetworks(ctx context.Context, log *slog.Logger, projectIDs []string,
	attach func(context.Context, string) error, perCall, budget time.Duration) int {
	if len(projectIDs) == 0 {
		log.Info("reconciled nginx project networks", "attached", 0, "skipped", 0, "failed", 0, "projects", 0)
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	attached, skipped, failed := 0, 0, 0
	for i, id := range projectIDs {
		if ctx.Err() != nil {
			log.Warn("nginx network reconcile stopped early", "err", ctx.Err(), "remaining", len(projectIDs)-i)
			break
		}
		network := workflows.NetworkName(id)
		callCtx, callCancel := context.WithTimeout(ctx, perCall)
		err := attach(callCtx, network)
		callCancel()
		switch {
		case err == nil:
			attached++
		case errors.Is(err, runtime.ErrNoSuchNetwork):
			// A deployment row still says deployed but its project network
			// is gone, so no container can be serving on it.
			skipped++
			log.Info("nginx network reconcile: network does not exist, skipped", "network", network)
		default:
			failed++
			log.Warn("nginx network reconcile: attach failed", "network", network, "err", err)
		}
	}
	log.Info("reconciled nginx project networks", "attached", attached, "skipped", skipped, "failed", failed, "projects", len(projectIDs))
	return attached
}

// resolveRoutesDir returns NGINX_ROUTES_DIR as an absolute path. A relative
// value depends on the working directory: when the resolved directory does not
// exist the worker was most likely started from the wrong directory and would
// create a routes dir nginx never reads, so that case warns (STAFF-3/SEC-4).
// An existing directory is logged at INFO with the path it resolved to.
func resolveRoutesDir(dir string, log *slog.Logger) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	abs, err := filepath.Abs(dir)
	if err != nil { // only fails if the working directory is unreadable
		log.Warn("NGINX_ROUTES_DIR is relative and cannot be resolved; set an absolute path", "value", dir, "err", err)
		return dir
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		log.Warn("NGINX_ROUTES_DIR is relative and the resolved directory does not exist; start the worker from control-plane-go or set an absolute path",
			"value", dir, "resolved", abs)
		return abs
	}
	log.Info("NGINX_ROUTES_DIR resolved", "value", dir, "resolved", abs)
	return abs
}

// logEncryptionKey logs the key's fingerprint, never the key, so an operator
// can tell a wrong ENV_ENCRYPTION_KEY from a right one.
func logEncryptionKey(logger *slog.Logger, key []byte) {
	logger.Info("encryption key loaded", "envKeyFingerprint", secrets.Fingerprint(key))
}
