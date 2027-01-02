package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"infrapilot/internal/config"
	"infrapilot/internal/github"
	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/worker/build"
	"infrapilot/internal/workflows"
)

// healthInterval is how often WaitHealthy probes (the activity default).
const healthInterval = 2 * time.Second

const (
	minGitMajor = 2
	// 2.37: http.curloptResolve, the Task 6a SSRF pin (git ignores an unknown
	// config key, so an older git would clone with its own DNS lookup: SEC-1).
	// Also covers spec section 14 (2.30: git switch --detach --end-of-options).
	minGitMinor = 37
)

var gitVersionRE = regexp.MustCompile(`git version (\d+)\.(\d+)\.(\d+)`)

// checkGitVersion parses `git --version` output and returns the version as
// "major.minor.patch", or an error when it is unreadable or below the minimum (2.37).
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

// checkRailpackVerbose refuses to start with RAILPACK_VERBOSE in the
// environment: Railpack's debug log prints the mise env, GITHUB_TOKEN
// included (Plan 4 Task 3 SEC-R2-1, Task 4 STAFF-2). Any value counts, even
// an empty one. Detect refuses it per build as well.
func checkRailpackVerbose(lookup func(string) (string, bool)) error {
	if _, set := lookup(build.RailpackVerboseEnv); set {
		return fmt.Errorf("%s is set: unset it, Railpack's debug log prints GITHUB_TOKEN", build.RailpackVerboseEnv)
	}
	return nil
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

// railpackMiseDir is where Railpack v0.46.2 looks for mise
// (core/mise/mise.go InstallDir); it uses an existing mise-<version> there
// (os.Stat, so a symlink counts) and downloads only when it is missing.
const railpackMiseDir = "/tmp/railpack/mise"

// linkRailpackMise points Railpack at the mise binary baked into the worker
// image (CTO-1): it creates baseDir (0700) and the symlink
// baseDir/mise-<version> → miseBin. The binary is executed from the image's
// root fs, so /tmp stays a noexec tmpfs. An empty miseBin (dev host) disables
// it and Railpack keeps its own download. An existing correct link is fine;
// anything else at the link path, a symlinked baseDir or parent, or a binary
// whose name is not mise-<version> is an error.
func linkRailpackMise(baseDir, miseBin, version string) error {
	if miseBin == "" {
		return nil
	}
	want := "mise-" + version
	if !filepath.IsAbs(miseBin) || filepath.Base(miseBin) != want {
		return fmt.Errorf("RAILPACK_MISE_BIN %q must be an absolute path ending in %s (the mise version the pinned Railpack uses)", miseBin, want)
	}
	fi, err := os.Stat(miseBin)
	if err != nil {
		return fmt.Errorf("RAILPACK_MISE_BIN %q: %w", miseBin, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("RAILPACK_MISE_BIN %q is not a regular file", miseBin)
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return fmt.Errorf("RAILPACK_MISE_BIN: create %s: %w", baseDir, err)
	}
	// MkdirAll follows symlinks and leaves existing directories as they are.
	// Refuse a planted link, or a directory another user owns or can write
	// (a shared /tmp), on either level, so nobody else can swap the link
	// Railpack executes (SEC-3).
	for _, dir := range []string{filepath.Dir(baseDir), baseDir} {
		if err := checkPrivateDir(dir); err != nil {
			return err
		}
	}
	link := filepath.Join(baseDir, want)
	li, err := os.Lstat(link)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Symlink(miseBin, link); err != nil {
			return fmt.Errorf("RAILPACK_MISE_BIN: link %s: %w", link, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("RAILPACK_MISE_BIN: %s: %w", link, err)
	case li.Mode()&os.ModeSymlink == 0:
		return fmt.Errorf("RAILPACK_MISE_BIN: %s exists and is not a symlink; remove it", link)
	}
	target, err := os.Readlink(link)
	if err != nil {
		return fmt.Errorf("RAILPACK_MISE_BIN: %s: %w", link, err)
	}
	if target != miseBin {
		return fmt.Errorf("RAILPACK_MISE_BIN: %s points to %q, want %q; remove it", link, target, miseBin)
	}
	return nil
}

// logRailpackMise reports which mise Railpack will use. Outside development
// an empty RAILPACK_MISE_BIN is a WARN, not a refusal: Railpack then downloads
// mise unverified at the first prepare, which CTO-1 accepts only on the dev
// machine (STAFF-5).
func logRailpackMise(logger *slog.Logger, cfg config.Config) {
	switch {
	case cfg.RailpackMiseBin != "":
		logger.Info("railpack mise linked", "bin", cfg.RailpackMiseBin, "dir", railpackMiseDir)
	case !cfg.IsDevelopment():
		logger.Warn("RAILPACK_MISE_BIN is empty: railpack will download mise unverified at the first prepare; run the worker image, which bakes a verified mise")
	}
}

// checkPrivateDir requires dir (not followed if it is a symlink) to be a
// directory owned by the worker's effective uid with no group or other write.
func checkPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("RAILPACK_MISE_BIN: %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("RAILPACK_MISE_BIN: %s is not a directory (a symlink?)", dir)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("RAILPACK_MISE_BIN: %s: cannot read the owner", dir)
	}
	if uid := os.Geteuid(); uid < 0 || st.Uid != uint32(uid) { // #nosec G115 -- uid checked non-negative
		return fmt.Errorf("RAILPACK_MISE_BIN: %s is owned by uid %d, not the worker (uid %d); remove it", dir, st.Uid, uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("RAILPACK_MISE_BIN: %s is writable by group or others (mode %#o); remove it or chmod go-w", dir, fi.Mode().Perm())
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
	r.RegisterWorkflow(workflows.DetectWorkflow)
	r.RegisterActivity(acts)
}

// cacheKeyLabel is the DeriveKey label of the Railpack cache-key HMAC key
// (CTO ruling 2026-12-30, SEC-1).
const cacheKeyLabel = "build-cache-key"

// secretsHashLabel is the DeriveKey label of the secrets-hash HMAC key
// (Plan 4 Task 6).
const secretsHashLabel = "build-secrets-hash"

// newImageBuilder wires build.Builder from the config (STAFF-4: a field
// dropped here would only fail at the first Railpack build). It derives the
// cache-key secret and the secrets-hash key from ENV_ENCRYPTION_KEY and sets
// the Railpack GitHub token; none of them is ever logged.
func newImageBuilder(cfg config.Config, r runtime.Runner, logger *slog.Logger) (build.Builder, error) {
	secret, err := secrets.DeriveKey(cfg.EnvEncryptionKey, cacheKeyLabel)
	if err != nil {
		return build.Builder{}, fmt.Errorf("build cache key: %w", err)
	}
	hashKey, err := secrets.DeriveKey(cfg.EnvEncryptionKey, secretsHashLabel)
	if err != nil {
		return build.Builder{}, fmt.Errorf("build secrets-hash key: %w", err)
	}
	b := build.Builder{R: r, Name: cfg.BuilderName, Memory: cfg.BuilderMemory, CPUs: cfg.BuilderCPUs,
		BuildTimeout: cfg.BuildTimeout, MaxRepoBytes: cfg.MaxRepoBytes, Log: logger,
		RailpackBin: cfg.RailpackBin, RailpackFrontend: cfg.RailpackFrontend(), PrepareTimeout: cfg.RailpackPrepareTimeout,
		WorkRoot: cfg.BuildWorkdir, CacheKeySecret: secret, SecretsHashKey: hashKey,
		GitHubToken: cfg.RailpackGitHubToken}
	if g := cfg.GitHub; g != nil { // clone tokens of linked services (Plan 5)
		b.Tokens = build.AppTokens{App: &github.App{ID: g.AppID, Key: g.PrivateKey}}
	}
	return b, nil
}

// builderNameLabel is the DeriveKey label of the builder-name HMAC key.
const builderNameLabel = "builder-name"

// builderSweepInterval is how often idle builders are looked for.
const builderSweepInterval = time.Minute

// builderSweepTimeout bounds the startup adoption of this stack's builders
// and the removal of BuildKit containers and volumes no builder owns.
const builderSweepTimeout = 3 * time.Minute

// newBuilderPool makes the pool that names, creates and removes the BuildKit
// builders of this installation (stack: the cp.stack hash): one per project,
// or per service someone was ever a member of on its own, at most BUILDER_MAX (one
// workspace at most BUILDER_MAX-1), each removed with its cache after
// BUILDER_IDLE. gauge receives the number alive.
func newBuilderPool(cfg config.Config, r runtime.Runner, stack string, logger *slog.Logger, gauge func(int)) (*build.Pool, error) {
	if stack == "" {
		return nil, errors.New("builder pool: no stack id")
	}
	key, err := secrets.DeriveKey(cfg.EnvEncryptionKey, builderNameLabel)
	if err != nil {
		return nil, fmt.Errorf("builder name key: %w", err)
	}
	return &build.Pool{R: r, Prefix: cfg.BuilderName, Stack: stack, Key: key, Memory: cfg.BuilderMemory, CPUs: cfg.BuilderCPUs,
		Idle: cfg.BuilderIdle, Max: cfg.BuilderMax, Log: logger, Gauge: gauge}, nil
}

// activityDeps are the collaborators of workflows.Activities.
type activityDeps struct {
	Store   *store.Store
	Secrets *secrets.Box
	Docker  workflows.ContainerRuntime
	Router  workflows.Router
	Builder workflows.ImageBuilder
	// Detector runs the detect preview (Plan 4 Task 11); the same build.Builder.
	Detector workflows.RepoDetector
	Logs     workflows.LogStarter
	// Temporal cancels in-flight deploy workflows during teardown.
	Temporal workflows.WorkflowController
	Metrics  *metrics.Worker
	Log      *slog.Logger
	Cfg      workflows.ActivityConfig
	// BuildLogs is the build log writer (*logs.Redis); nil writes none.
	// BuildLogsFull is BUILD_LOGS: full output, else summary mode (Plan 4
	// Task 7 SEC-5, ruling 2).
	BuildLogs     runtime.LogSink
	BuildLogsFull bool
}

// newActivities builds Activities and refuses a nil collaborator or a zero
// health timeout, so a wiring mistake fails at startup, not mid-deployment.
func newActivities(d activityDeps) (*workflows.Activities, error) {
	var missing []string
	for name, nilField := range map[string]bool{
		"Store": d.Store == nil, "Secrets": d.Secrets == nil, "Docker": d.Docker == nil,
		"Router": d.Router == nil, "Builder": d.Builder == nil, "Detector": d.Detector == nil, "Logs": d.Logs == nil,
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
		Detector: d.Detector, Logs: d.Logs, Temporal: d.Temporal, Metrics: d.Metrics, Log: d.Log, Cfg: d.Cfg,
		BuildLogs: d.BuildLogs, BuildLogsFull: d.BuildLogsFull,
	}, nil
}

// buildLogMode logs once at startup whether the build log is full
// (BUILD_LOGS, development only: Task 7 SEC-5) or in summary mode (only
// Infra Pilot's own [info]/[hint]/[error] lines; ruling 2), and returns
// BuildLogsFull. The Redis writer is always wired.
func buildLogMode(cfg config.Config, logger *slog.Logger) bool {
	if !cfg.BuildLogs {
		logger.Info("build logs: summary mode", "reason", "BUILD_LOGS is false (full output only in development until the host egress firewall exists, backlog FS-6)")
		return false
	}
	logger.Info("build logs: full output", "source", "build")
	return true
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

// logGitHubApp logs which GitHub App the worker uses and its key's
// fingerprint (CTO-7), never the key. Silent when the integration is off.
func logGitHubApp(logger *slog.Logger, g *config.GitHubConfig) {
	if g != nil {
		logger.Info("github app configured", "githubApp", g)
	}
}

// githubCheckLoop is the GitHub App self-check as a supervised loop: it runs
// beside the startup, never stops the worker, and waits for ctx afterwards.
func githubCheckLoop(ctx context.Context, app *github.App, logger *slog.Logger) func() error {
	return func() error {
		app.LogCheck(ctx, logger)
		<-ctx.Done()
		return nil
	}
}

// sweepTimeout bounds the startup sweep; envFileMaxAge is the age from which
// an env file is a leftover (they are read by docker within seconds of being
// written, and deleted right after).
const (
	sweepTimeout  = 30 * time.Second
	envFileMaxAge = 10 * time.Minute
)

// sweepLeftovers removes, before the worker takes tasks, the one-shot
// containers (pre-deploy, HTTP probes; label cp.oneshot) and the env files
// (plaintext variable values) that a killed worker could not remove (Plan 4
// Task 10 fix round 1, STAFF-2/SEC-3). One worker runs per Docker host, so
// none of them belongs to a live task. Failures are logged, never fatal.
func sweepLeftovers(ctx context.Context, log *slog.Logger, containers func(context.Context) (int, error),
	tmpDir string, envFiles func(string, time.Duration) (int, error)) {
	if n, err := containers(ctx); err != nil {
		log.Warn("startup sweep: removing one-shot containers failed", "removed", n, "err", err)
	} else if n > 0 {
		log.Info("startup sweep: removed one-shot containers", "removed", n)
	}
	if n, err := envFiles(tmpDir, envFileMaxAge); err != nil {
		log.Warn("startup sweep: removing stale env files failed", "removed", n, "err", err)
	} else if n > 0 {
		log.Info("startup sweep: removed stale env files", "removed", n)
	}
}

// sweepDetectDirs removes the detect previews' work dirs
// (<BUILD_WORKDIR>/detect-<runId>) that a killed worker left (Plan 4 Task 11
// fix round 1, SEC-2). It runs before the worker takes tasks, and one worker
// runs per BUILD_WORKDIR, so none belongs to a live detect. Only direct
// entries named detect-* are removed; os.RemoveAll removes a symlink itself,
// never what it points to. A missing BUILD_WORKDIR is not an error.
func sweepDetectDirs(log *slog.Logger, workdir string) {
	entries, err := os.ReadDir(workdir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		log.Warn("startup sweep: cannot list the build work dir", "err", err)
		return
	}
	n := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "detect-") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(workdir, e.Name())); err != nil {
			log.Warn("startup sweep: removing a detect work dir failed", "dir", e.Name(), "err", err)
			continue
		}
		n++
	}
	if n > 0 {
		log.Info("startup sweep: removed detect work dirs", "removed", n)
	}
}

// maxHeartbeatThrottle caps the SDK's heartbeat batching (R2-3).
const maxHeartbeatThrottle = 5 * time.Second

// stackID labels this installation's one-shot containers (cp.stack): a hash
// of the database's host, port and name, which differ between the dev,
// smoke and throwaway stacks sharing one Docker host. Neither the password
// nor the encryption key goes in (throwaway stacks may copy the dev key).
func stackID(databaseURL string) (string, error) {
	c, err := pgconn.ParseConfig(databaseURL)
	if err != nil {
		return "", errors.New("cannot parse DATABASE_URL") // the URL holds the password: never echo it
	}
	sum := sha256.Sum256([]byte(c.Host + ":" + strconv.Itoa(int(c.Port)) + "/" + c.Database))
	return "st" + hex.EncodeToString(sum[:6]), nil
}

// registryCheckTimeout bounds each startup registry check (a local pull of a
// missing manifest).
const registryCheckTimeout = 30 * time.Second

// registryChecker is the part of runtime.Docker checkRegistry uses.
type registryChecker interface {
	CheckRegistryLogin(ctx context.Context) error
	CheckRegistryProtected(ctx context.Context) error
}

// checkRegistry is the worker's startup check of the internal registry
// (Plan 4 P2-7 fix round, SEC-1, CTO ruling 1): with credentials, an
// authenticated request must be served ("manifest unknown", not 401): a
// failure is fatal outside development and a WARN in development. Without
// credentials (development only; config refuses it elsewhere) it WARNs that
// image services are refused. Whether the registry refuses anonymous
// requests is logged (WARN when it does not): image services check it again
// before every pull.
func checkRegistry(ctx context.Context, logger *slog.Logger, cfg config.Config, d registryChecker) error {
	if cfg.RegistryUser == "" {
		logger.Warn("internal registry: no REGISTRY_USER/REGISTRY_PASSWORD; built images are pushed without a login and image services are refused until the registry requires authentication (runbook prod-compose.md, dev rollout)",
			"registryHost", cfg.RegistryHost)
	} else {
		lctx, cancel := context.WithTimeout(ctx, registryCheckTimeout)
		err := d.CheckRegistryLogin(lctx)
		cancel()
		if err != nil {
			if !cfg.IsDevelopment() {
				return fmt.Errorf("internal registry login check failed (REGISTRY_USER/REGISTRY_PASSWORD, the registry's htpasswd file): %w", err)
			}
			logger.Warn("internal registry login check failed; builds cannot push until it works", "registryHost", cfg.RegistryHost, "err", err)
		} else {
			logger.Info("internal registry login ok", "registryHost", cfg.RegistryHost)
		}
	}
	pctx, cancel := context.WithTimeout(ctx, registryCheckTimeout)
	err := d.CheckRegistryProtected(pctx)
	cancel()
	switch {
	case err == nil:
		logger.Info("internal registry refuses anonymous requests", "registryHost", cfg.RegistryHost)
	case errors.Is(err, runtime.ErrRegistryOpen):
		logger.Warn("internal registry serves anonymous requests: image services are refused until it requires authentication", "registryHost", cfg.RegistryHost)
	default:
		logger.Warn("internal registry anonymous-access check failed", "registryHost", cfg.RegistryHost, "err", err)
	}
	return nil
}
