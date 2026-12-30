package build

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

type Spec struct {
	RepoURL     string
	Branch      string
	CommitSha   string
	ImageTag    string // <registry>/<serviceId>:<commitSha>
	WorkDir     string // <BUILD_WORKDIR>/<deploymentId>, removed afterwards
	ServiceType string

	// ServiceID is the Railpack cache key and, with DeploymentID, goes on
	// Detect's log lines (STAFF-13).
	ServiceID    string
	DeploymentID string
	// Settings are the service's settings as stored; Detect normalizes,
	// merges the repo config file over them and validates the result.
	Settings store.ServiceSettings
	// BuildEnv are the decrypted service variables (Detect types only).
	// buildx gets them as BuildKit secrets and prepare as process env (Task
	// 6); a value never reaches an argv, a log line or the build info.
	BuildEnv map[string]string
}

// BuildResult is what a build found. Detect is the zero value for a legacy
// build (nodejs, nextjs, react), which never runs Detect.
type BuildResult struct {
	Detect DetectResult
}

// UsesDetect reports whether a build of serviceType goes through Detect
// (Dockerfile or Railpack). The legacy JS types keep the generated
// Dockerfile until Task 13 converts them; docker is app with builder
// dockerfile.
func UsesDetect(serviceType string) bool {
	switch serviceType {
	case store.TypeNodejs, store.TypeNextjs, store.TypeReact:
		return false
	}
	return true
}

// Builder builds images in an isolated buildx builder (BuildKit in its own
// container with CPU/memory limits) instead of on the host daemon.
type Builder struct {
	R      runtime.Runner
	Name   string // buildx builder name, e.g. "cp-builder"
	Memory string // BuildKit container memory limit, e.g. "2g"
	CPUs   int    // BuildKit container CPU limit
	Log    *slog.Logger

	// BuildTimeout bounds the docker buildx build step (BUILD_TIMEOUT); zero
	// means DefaultBuildTimeout. The activity heartbeat only proves the worker
	// is alive, so without this a hung build ran until StartToClose (STAFF-2).
	BuildTimeout time.Duration

	// MaxRepoBytes caps the size of the checkout, .git included
	// (MAX_REPO_BYTES); zero means DefaultMaxRepoBytes (FS-2).
	MaxRepoBytes int64

	// RailpackBin is the railpack CLI (RAILPACK_BIN); Detect runs
	// `<RailpackBin> prepare`.
	RailpackBin string
	// RailpackFrontend is the BuildKit frontend image for Railpack plans
	// (config.RailpackFrontend(): the same pin as the CLI). BuildKit pulls
	// it inside the isolated builder.
	RailpackFrontend string
	// CacheKeySecret is the 32-byte key of the Railpack cache-key HMAC
	// (secrets.DeriveKey(ENV_ENCRYPTION_KEY, "build-cache-key"); CTO ruling
	// 2026-12-30, SEC-1). Never logged.
	CacheKeySecret []byte
	// PrepareTimeout bounds `railpack prepare`
	// (RAILPACK_PREPARE_TIMEOUT_SECONDS); zero means DefaultPrepareTimeout.
	// It comes out of the BuildImage activity budget.
	PrepareTimeout time.Duration
	// WorkRoot is BUILD_WORKDIR. Detect scrubs it (and the repo and work
	// dirs) from everything it returns or logs (Task 4 step 7).
	WorkRoot string

	// SecretsHashKey is the 32-byte key of the secrets-hash HMAC
	// (secrets.DeriveKey(ENV_ENCRYPTION_KEY, "build-secrets-hash"); Task 6).
	// Needed only by a build with variables. Never logged.
	SecretsHashKey []byte

	// GitHubToken is RAILPACK_GITHUB_TOKEN. Only `railpack prepare` gets it,
	// as GITHUB_TOKEN through RunEnv (never os.Setenv, never an argv); it is
	// scrubbed from prepare's output and never logged.
	GitHubToken string

	// Resolver resolves the repo host before every clone (Task 6a SSRF
	// guard); nil means net.DefaultResolver.
	Resolver gitsrc.Resolver

	gitStepTimeout time.Duration // per git step; zero means defaultGitStepTimeout
}

const (
	defaultGitStepTimeout = 5 * time.Minute
	pushTimeout           = 10 * time.Minute
	// DefaultBuildTimeout leaves room for the git steps inside the 30 minute
	// BuildImage StartToClose.
	DefaultBuildTimeout = 20 * time.Minute
	// DefaultMaxRepoBytes is the checkout size cap when MaxRepoBytes is zero.
	DefaultMaxRepoBytes int64 = 500 << 20
)

// RepoTooLargeError means the checkout exceeded MaxRepoBytes. Retrying the
// same source gives the same result, so the activity treats it as non-retryable.
type RepoTooLargeError struct{ Limit int64 }

func (e *RepoTooLargeError) Error() string {
	if e.Limit%(1<<20) == 0 {
		return fmt.Sprintf("repository checkout is larger than %d MiB", e.Limit>>20)
	}
	return fmt.Sprintf("repository checkout is larger than %d bytes", e.Limit)
}

func (b Builder) maxRepoBytes() int64 {
	if b.MaxRepoBytes > 0 {
		return b.MaxRepoBytes
	}
	return DefaultMaxRepoBytes
}

// ErrSymlinkEscape means a symlink in the checkout points outside it
// (absolute target, or a relative one that leaves the repo root). Railpack
// reads repo files with a plain os.ReadFile on the worker host and would
// follow such a link to the worker's files or another tenant's clone (CTO-7).
// It wraps gitsrc.ErrInvalid, so BuildImage fails non-retryable
// invalid_build_source; the message names no path.
var ErrSymlinkEscape = fmt.Errorf("%w: symlink points outside the repository", gitsrc.ErrInvalid)

// checkRepoTree walks the checkout once on an os.Root (fs.WalkDir never
// follows symlinks, and the entry info is an lstat). It:
//   - sums the sizes of the regular files and fails once the total passes
//     limit (FS-2; a link to a large file or directory counts as nothing);
//   - refuses any symlink whose target is absolute or lexically leaves the
//     repo root, or that does not resolve inside the repo through os.Root
//     (ErrSymlinkEscape, CTO-7 plus SEC-1: a link whose path climbs through
//     another link, such as s -> . and x -> s/s/../../y, is lexically
//     inside but really outside). A dangling link inside the repo is fine,
//     unless its target has a ".." element (SEC-R2-1).
func checkRepoTree(repo string, limit int64) error {
	root, err := os.OpenRoot(repo)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // no checkout, no bytes; the build step fails on its own
	}
	if err != nil {
		return fmt.Errorf("measure repository: %w", err)
	}
	defer func() { _ = root.Close() }()
	var total int64
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := root.Readlink(p)
			if err != nil {
				return err
			}
			if escapesRepo(p, target) {
				return ErrSymlinkEscape
			}
			// SEC-1/VER-1: the lexical check alone is not enough. A component
			// of the target may itself be a link that resolves shallower
			// than it looks (s -> ., then x -> s/s/../../y), so resolve the
			// link the way the kernel and Railpack's os.ReadFile do, inside
			// the root: os.Root refuses any resolution that leaves it
			// ("path escapes from parent"), and a loop (ELOOP). A dangling
			// link that stays inside is allowed: nothing can be read through
			// it, and nothing writes to the clone after this walk.
			_, err = root.Stat(p)
			switch {
			case err == nil:
				return nil
			case !errors.Is(err, fs.ErrNotExist):
				return ErrSymlinkEscape
			case hasDotDot(target):
				// SEC-R2-1: a dangling link through a missing directory
				// (x -> missing/../..) is inside only while that directory
				// is missing; one created later (a build step, another link)
				// would turn it into an escape. Refuse it outright.
				return ErrSymlinkEscape
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		if total > limit {
			return &RepoTooLargeError{Limit: limit}
		}
		return nil
	})
	var tooLarge *RepoTooLargeError
	if err != nil && !errors.As(err, &tooLarge) && !errors.Is(err, ErrSymlinkEscape) {
		return fmt.Errorf("measure repository: %w", err)
	}
	return err
}

// escapesRepo reports whether the symlink at link (slash-separated, relative
// to the repo root) with the given target points outside the repo: an
// absolute target (also a Windows-style one), or a relative target that,
// joined to the link's directory and cleaned, starts with "..". Purely
// lexical: it never looks at what the target is.
func escapesRepo(link, target string) bool {
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, `\`) || filepath.IsAbs(target) {
		return true
	}
	p := path.Clean(path.Join(path.Dir(link), strings.ReplaceAll(target, `\`, "/")))
	return p == ".." || strings.HasPrefix(p, "../")
}

// hasDotDot reports whether a link target has a ".." element ("/" or "\"
// separated); "..foo" is not one.
func hasDotDot(target string) bool {
	for _, e := range strings.FieldsFunc(target, func(r rune) bool { return r == '/' || r == '\\' }) {
		if e == ".." {
			return true
		}
	}
	return false
}

// ErrBuildTimeout means the build step ran past BuildTimeout. Retrying a hung
// build rarely helps, so the activity treats it as non-retryable.
var ErrBuildTimeout = errors.New("timed out")

func (b Builder) buildTimeout() time.Duration {
	if b.BuildTimeout > 0 {
		return b.BuildTimeout
	}
	return DefaultBuildTimeout
}

func (b Builder) stepTimeout() time.Duration {
	if b.gitStepTimeout > 0 {
		return b.gitStepTimeout
	}
	return defaultGitStepTimeout
}

// gitSafe restricts git to https and disables credential helpers and askpass
// programs (PROD-F2; runtime.ExecRunner also gives git a clean environment).
// The last three keep a clone or fetch from contacting a second,
// server-chosen URL the address pin does not cover: bundle URIs, promisor
// remotes the server advertises (git 2.49+; older git ignores the key) and
// submodule fetches. All are off by default today (Task 6a SEC-4).
var gitSafe = []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "credential.helper=",
	"-c", "core.askPass=", "-c", "core.hooksPath=/dev/null", "-c", "submodule.recurse=false",
	"-c", "transfer.bundleURI=false", "-c", "promisor.acceptFromServer=None", "-c", "fetch.recurseSubmodules=false"}

func gitArgs(a ...string) []string { return append(slices.Clone(gitSafe), a...) }

func (b Builder) resolver() gitsrc.Resolver {
	if b.Resolver != nil {
		return b.Resolver
	}
	return net.DefaultResolver
}

// pinArgs makes git connect to the address the guard checked (no second DNS
// lookup, so no rebinding window), refuse HTTP redirects, which could point
// the clone at another host (they also stop dumb-HTTP http-alternates), and
// connect directly: an empty http.proxy disables every proxy variable, since
// a proxy would resolve the host itself and skip the pin (SEC-2). Every git step that talks to the remote
// (clone, fetch) carries them.
func pinArgs(host string, port int, ip netip.Addr) []string {
	return []string{"-c", "http.curloptResolve=" + gitsrc.CurlResolve(host, port, ip), "-c", "http.followRedirects=false", "-c", "http.proxy="}
}

// clone is the one clone path (build and detect share it): it resolves the
// repo host, refuses a host that is or resolves to a non-public address
// (gitsrc.ErrHostForbidden, before git runs), and clones with the checked
// address pinned. It returns the pin for later network steps (fetch).
func (b Builder) clone(ctx context.Context, repoURL, branch, dst string) ([]string, error) {
	host, port, ip, err := gitsrc.ResolveRepoHost(ctx, b.resolver(), repoURL)
	if err != nil {
		var re *gitsrc.ResolveError
		var fe *gitsrc.HostForbiddenError
		switch {
		case errors.As(err, &re):
			// The cause can name the worker's DNS server: worker log only.
			b.Log.Warn("repo host lookup failed", "repo", gitsrc.RedactURL(repoURL), "error", re.Err.Error())
		case errors.As(err, &fe):
			// STAFF-7: the address is for operators (split-horizon DNS, ...),
			// never in the tenant-visible error.
			addr := "none (empty DNS answer)"
			if fe.Addr.IsValid() {
				addr = fe.Addr.String()
			}
			b.Log.Warn("repo host refused", "repo", gitsrc.RedactURL(repoURL), "addr", addr)
		case errors.Is(err, gitsrc.ErrHostForbidden):
			b.Log.Warn("repo host refused", "repo", gitsrc.RedactURL(repoURL), "reason", "host is not a public DNS name")
		}
		return nil, err
	}
	pin := pinArgs(host, port, ip)
	b.Log.Info("cloning", "repo", gitsrc.RedactURL(repoURL), "branch", branch)
	args := append(slices.Clone(pin), "clone", "--depth", "1", "--single-branch", "--no-tags", "--branch", branch, "--", repoURL, dst)
	if _, err := b.git(ctx, "", "git clone", repoURL, args...); err != nil {
		return nil, err
	}
	return pin, nil
}

// EnsureBuilder creates the builder on first use.
func (b Builder) EnsureBuilder(ctx context.Context) error {
	if _, err := b.R.Run(ctx, "", "docker", "buildx", "inspect", b.Name); err == nil {
		return nil
	}
	b.Log.Info("creating buildx builder", "name", b.Name)
	_, err := b.R.Run(ctx, "", "docker", "buildx", "create", "--name", b.Name, "--driver", "docker-container",
		"--driver-opt", "memory="+b.Memory,
		"--driver-opt", "cpu-period=100000",
		"--driver-opt", "cpu-quota="+strconv.Itoa(b.CPUs*100000),
		"--bootstrap")
	return err
}

// writeDockerfile creates a generated Dockerfile inside the clone. Any
// existing entry (including a dangling symlink) means the repo ships its own,
// so nothing is written. Only Lstat and O_EXCL are used: neither follows a
// symlink nor blocks on a FIFO.
func (b Builder) writeDockerfile(repo, content, serviceType string) error {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return fmt.Errorf("open repo: %w", err)
	}
	defer root.Close()
	if _, err := root.Lstat("Dockerfile"); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return fmt.Errorf("check Dockerfile: %w", err)
		}
		return nil
	}
	b.Log.Info("generating Dockerfile", "serviceType", serviceType)
	f, err := root.OpenFile("Dockerfile", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G302 G304 G306 -- BuildKit must read it; generated, not secret; path is a constant inside an os.Root
	if err != nil {
		return fmt.Errorf("write Dockerfile: %w", err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return fmt.Errorf("write Dockerfile: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write Dockerfile: %w", err)
	}
	return nil
}

// fail wraps err for the caller with credentials scrubbed. A cancelled or
// expired ctx wins so callers can match context.Canceled.
func (b Builder) fail(ctx context.Context, op string, err error, repoURL string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %s", op, gitsrc.Scrub(err.Error(), repoURL))
}

// git runs one git step under its own timeout. A caller cancellation returns
// the caller's ctx error; a step timeout returns an error naming the step.
func (b Builder) git(ctx context.Context, dir, op, repoURL string, args ...string) (string, error) {
	sctx, cancel := context.WithTimeout(ctx, b.stepTimeout())
	defer cancel()
	out, err := b.R.Run(sctx, dir, "git", gitArgs(args...)...)
	if err == nil {
		return out, nil
	}
	if ctx.Err() == nil && sctx.Err() != nil {
		return out, fmt.Errorf("%s: timed out after %s", op, b.stepTimeout())
	}
	return out, b.fail(ctx, op, err, repoURL)
}

// legacyDefaultRef is the Node API placeholder (control-plane/apps/api
// serviceController.ts defaults commitSha to main); remove after the Plan 2 API
// cutover (backlog).
const legacyDefaultRef = "main"

var hexRefRe = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

// checkoutRef moves the clone to s.CommitSha. The branch tip and HEAD need no
// work, and neither does the legacy default ref. Any other ref is fetched (best effort, the object may already be
// present) and then switched to; a failing switch fails the build, because the
// image is pushed under that ref's tag. pin is the clone's address pin
// (pinArgs): the fetch talks to the same checked address.
func (b Builder) checkoutRef(ctx context.Context, repo string, s Spec, pin []string) error {
	ref := s.CommitSha
	if ref == s.Branch || ref == "HEAD" {
		return nil
	}
	if ref == legacyDefaultRef {
		b.Log.Warn("legacy default ref \"main\" treated as tip of branch", "branch", s.Branch, "ref", ref)
		return nil
	}
	fetch := append(slices.Clone(pin), "fetch", "--depth", "50", "--no-tags", "--end-of-options", "origin", ref)
	if _, err := b.git(ctx, repo, "git fetch", s.RepoURL, fetch...); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.Log.Warn("git fetch failed, continuing", "error", err.Error())
	}
	if _, err := b.git(ctx, repo, "git switch", s.RepoURL, "switch", "--detach", "--end-of-options", ref); err != nil {
		return err
	}
	if !hexRefRe.MatchString(ref) {
		return nil
	}
	out, err := b.git(ctx, repo, "git rev-parse", s.RepoURL, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(out)), strings.ToLower(ref)) {
		return errors.New("git rev-parse: checked-out commit does not match the requested commit")
	}
	return nil
}

// BuildAndPush clones the repo and builds it in the isolated builder, then
// pushes the image. Legacy JS types get a generated Dockerfile when the repo
// has none; every other type goes through Detect, which picks the repo's
// Dockerfile or Railpack (root directory applied) and also runs the size cap
// and the symlink guard. Nothing writes into the clone after that walk.
func (b Builder) BuildAndPush(ctx context.Context, s Spec) (BuildResult, error) {
	if err := gitsrc.Validate(s.RepoURL, s.Branch, s.CommitSha); err != nil {
		return BuildResult{}, err
	}
	if err := gitsrc.ValidImageTag(s.ImageTag, s.CommitSha); err != nil {
		return BuildResult{}, err
	}
	if err := os.RemoveAll(s.WorkDir); err != nil {
		return BuildResult{}, err
	}
	if err := os.MkdirAll(s.WorkDir, 0o750); err != nil {
		return BuildResult{}, err
	}
	defer func() { _ = os.RemoveAll(s.WorkDir) }()
	repo := filepath.Join(s.WorkDir, "repo")

	pin, err := b.clone(ctx, s.RepoURL, s.Branch, repo)
	if err != nil {
		return BuildResult{}, err
	}
	if err := b.checkoutRef(ctx, repo, s, pin); err != nil {
		return BuildResult{}, err
	}

	var res BuildResult
	var dir string // the build's working dir
	var args []string
	var buildEnv map[string]string // the secret values; nil runs buildx with Run
	if UsesDetect(s.ServiceType) {
		det, err := b.Detect(ctx, b.detectInput(s, repo))
		if err != nil {
			return BuildResult{}, err
		}
		res.Detect = det
		if args, buildEnv, err = b.buildArgs(s, det); err != nil {
			return BuildResult{}, err
		}
		if len(buildEnv) > 0 {
			if _, err := b.envRunner(); err != nil {
				return BuildResult{}, err
			}
		}
	} else {
		// FS-2: bound the bytes a tenant repo can put on the build volume
		// (the work dir is removed on return); CTO-7: refuse symlinks out of
		// it. The Detect branch gets the same walk inside Detect (STAFF-7).
		if err := checkRepoTree(repo, b.maxRepoBytes()); err != nil {
			return BuildResult{}, err
		}
		if content := GenerateDockerfile(s.ServiceType, repo); content != "" {
			if err := b.writeDockerfile(repo, content, s.ServiceType); err != nil {
				return BuildResult{}, err
			}
		}
		dir = repo
		args = append(b.buildPrefix(), "--load", "-t", s.ImageTag, ".")
	}

	// SEC-1: a build step can print a secret it mounted, and the stderr tail
	// is in the runner's error. Every error from here on goes through the
	// build's scrubber (variable values in every form, the token, repo URL
	// credentials, worker paths) before it becomes the activity failure or
	// a log line. Values under minSecretLen (8) bytes are not masked.
	// sc.err drops the error chain (SEC-R2-3): test every typed error
	// (ctx errors, ErrBuildTimeout, ErrWorkerMisconfigured, any new one that
	// buildError maps) BEFORE scrubbing, or its non-retryable mapping is lost.
	sc := b.detectScrubber(b.detectInput(s, repo), repo, s.WorkDir)
	if err := b.EnsureBuilder(ctx); err != nil {
		return BuildResult{}, b.fail(ctx, "docker buildx create", sc.err(err), s.RepoURL)
	}
	b.Log.Info("building image", "image", s.ImageTag, "builder", res.Detect.Builder)
	bctx, bcancel := context.WithTimeout(ctx, b.buildTimeout())
	defer bcancel()
	if _, err := b.runBuild(bctx, dir, buildEnv, args); err != nil {
		if ctx.Err() == nil && bctx.Err() != nil {
			return BuildResult{}, fmt.Errorf("docker buildx build: %w after %s", ErrBuildTimeout, b.buildTimeout())
		}
		if errors.Is(err, ErrWorkerMisconfigured) {
			return BuildResult{}, err
		}
		return BuildResult{}, b.fail(ctx, "docker buildx build", sc.err(err), s.RepoURL)
	}
	b.Log.Info("pushing image", "image", s.ImageTag)
	pctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	if _, err := b.R.Run(pctx, "", "docker", "push", s.ImageTag); err != nil {
		if ctx.Err() == nil && pctx.Err() != nil {
			return BuildResult{}, fmt.Errorf("docker push: timed out after %s", pushTimeout)
		}
		return BuildResult{}, b.fail(ctx, "docker push", sc.err(err), s.RepoURL)
	}
	return res, nil
}

// runBuild runs `docker <args>`; with secret values, through RunEnv so they
// travel only in the process env (a runner without RunEnv is a misconfigured
// worker, never a fallback to Run).
func (b Builder) runBuild(ctx context.Context, dir string, env map[string]string, args []string) (string, error) {
	if len(env) == 0 {
		return b.R.Run(ctx, dir, "docker", args...)
	}
	er, err := b.envRunner()
	if err != nil {
		return "", err
	}
	return er.RunEnv(ctx, dir, env, "docker", args...)
}

// detectInput is Detect's input for a build: Railpack's files go to
// <WorkDir>/detect, next to the clone and outside it. A docker service is an
// app whose dashboard builder is dockerfile (the repo config file still wins).
func (b Builder) detectInput(s Spec, repo string) DetectInput {
	dash := s.Settings
	if s.ServiceType == store.TypeDocker {
		v := BuilderDockerfile
		dash.Builder = &v
	}
	return DetectInput{
		RepoDir: repo, WorkDir: filepath.Join(s.WorkDir, "detect"), Dashboard: dash,
		BuildEnv: s.BuildEnv, RepoURL: s.RepoURL, ServiceID: s.ServiceID, DeploymentID: s.DeploymentID,
	}
}

// noAttestations keeps BuildKit from attaching provenance or SBOM
// attestations, which would carry the build args (the cache-key; Task 6's
// secrets-hash) to the registry (CTO ruling 2026-12-30).
var noAttestations = []string{"--provenance=false", "--sbom=false"}

func (b Builder) buildPrefix() []string {
	return append([]string{"buildx", "build", "--builder", b.Name}, noAttestations...)
}

// CacheKey is the Railpack cache-key of a service: the first 32 hex
// characters (128 bits) of HMAC-SHA256(secret, serviceID). Railpack prefixes
// every cache mount ID with it, and BuildKit keys a cache mount by its ID
// alone, so the key must not be computable by another tenant: the service ID
// is public (it is the hostname), the secret is not (SEC-1).
func CacheKey(secret []byte, serviceID string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(serviceID))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// buildArgs is the docker argv for a Detect result. Every path is absolute,
// so a Dockerfile path can never read as an option (Task 2 Security note):
//
//	dockerfile: buildx build --builder <b> --provenance=false --sbom=false
//	            -f <ContextDir>/<Dockerfile> --load -t <image> <ContextDir>
//	railpack:   buildx build --builder <b> --provenance=false --sbom=false
//	            --build-arg BUILDKIT_SYNTAX=<frontend tag@digest> -f <PlanPath>
//	            --build-arg cache-key=<CacheKey(secret, serviceId)> --load -t <image> <ContextDir>
//
// With service variables, both get --secret id=<K>,env=CP_BUILD_SECRET_<n> per
// valid key and --build-arg secrets-hash=<SecretsHash> before --load; procEnv
// then holds the values (nil without variables).
//
// The Railpack path fails closed (ErrWorkerMisconfigured, before buildx) with
// no frontend, a secret that is not 32 bytes, or no service ID: an empty ID
// would give every such build the same cache prefix.
func (b Builder) buildArgs(s Spec, d DetectResult) (args []string, procEnv map[string]string, err error) {
	args = b.buildPrefix()
	switch d.Builder {
	case BuilderDockerfile:
		// The Dockerfile frontend ignores cache-key: none is passed.
		args = append(args, "-f", filepath.Join(d.ContextDir, filepath.FromSlash(d.Dockerfile)))
	case BuilderRailpack:
		switch {
		case b.RailpackFrontend == "":
			return nil, nil, fmt.Errorf("railpack frontend is not set: %w", ErrWorkerMisconfigured)
		case len(b.CacheKeySecret) != 32:
			return nil, nil, fmt.Errorf("railpack cache-key secret is not set: %w", ErrWorkerMisconfigured)
		case s.ServiceID == "":
			return nil, nil, fmt.Errorf("railpack cache-key needs the service ID: %w", ErrWorkerMisconfigured)
		}
		args = append(args, "--build-arg", "BUILDKIT_SYNTAX="+b.RailpackFrontend, "-f", d.PlanPath,
			"--build-arg", "cache-key="+CacheKey(b.CacheKeySecret, s.ServiceID))
	default:
		return nil, nil, fmt.Errorf("detect: unknown builder %q", d.Builder)
	}
	// Build secrets (Task 6, CTO-2): ids in the argv, values only in
	// procEnv. A Dockerfile build gets every valid variable (it reads one
	// with RUN --mount=type=secret,id=K); a Railpack build gets exactly the
	// plan's secrets, which its frontend requires (STAFF-1).
	ids, supplied, err := b.secretValues(s, d)
	if err != nil {
		return nil, nil, err
	}
	if len(ids) > 0 {
		if len(b.SecretsHashKey) != 32 {
			return nil, nil, fmt.Errorf("secrets-hash key is not set: %w", ErrWorkerMisconfigured)
		}
		var secretArgs []string
		secretArgs, procEnv = buildSecrets(ids, supplied)
		args = append(args, secretArgs...)
		args = append(args, "--build-arg", "secrets-hash="+SecretsHash(b.SecretsHashKey, s.ServiceID, ids, supplied))
	}
	return append(args, "--load", "-t", s.ImageTag, d.ContextDir), procEnv, nil
}

// secretValues are the build secrets: the sorted ids and their values. The
// Dockerfile builder gets every valid variable. The Railpack builder gets one
// per plan secret (d.PlanSecrets): the user's variable, or for
// RAILPACK_BUILD_CMD/RAILPACK_START_CMD the effective command prepare got.
// The secrets-hash covers exactly these values, commands included: a changed
// command already changes the plan, so it reruns nothing extra. Detect has
// refused a plan id nobody can supply; one here is a non-retryable detect
// failure all the same, naming the id only.
func (b Builder) secretValues(s Spec, d DetectResult) (ids []string, supplied map[string]string, err error) {
	keys := secretKeys(s.BuildEnv, nil) // Detect already warned (STAFF-5)
	if d.Builder != BuilderRailpack {
		return keys, s.BuildEnv, nil
	}
	supplied = make(map[string]string, len(d.PlanSecrets))
	for _, id := range d.PlanSecrets {
		v, ok := planSecretValue(id, d.Effective.Settings, keys, s.BuildEnv)
		if !ok {
			// SEC-R2-2: the id comes from the repo; scrub it like Detect does.
			sc := newScrubber(slices.Collect(maps.Values(s.BuildEnv)), nil)
			return nil, nil, failDetect(sc.hint(fmt.Sprintf("the build needs the secret %q, but the service has no variable of that name", id)))
		}
		supplied[id] = v
	}
	ids = slices.Sorted(maps.Keys(supplied))
	return ids, supplied, nil
}
