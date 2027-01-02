// Package build clones repositories, detects how to build them (the repo's
// Dockerfile or Railpack) and builds and pushes images.
package build

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
	// SystemEnv are the system variables (Plan 4 P2-2, INFRAPILOT_*): they go
	// to prepare and buildx like BuildEnv and override a BuildEnv key of the
	// same name, but they are not secrets (never scrubbed) and stay out of
	// the secrets-hash, so a new deployment or commit does not rerun every
	// cached step. CommitShaEnv, when set, names the variable BuildAndPush
	// sets to the commit it checked out (also BuildResult.CommitSha).
	SystemEnv    map[string]string
	CommitShaEnv string
	// ScrubValues are more secret values to mask wherever BuildEnv values
	// are masked (Plan 4 P2-6 STAFF-2 (a)): the parts references resolved to
	// (a referenced database's password, a shared variable), which no
	// BuildEnv value holds on its own. Never passed to the build.
	ScrubValues []string
	// BuilderScope is what this build may share a BuildKit builder with
	// (BuilderScope(): its project, or the service alone once someone was
	// ever given member access to it on its own). BuilderWorkspace is the workspace of the project:
	// one workspace holds only its share of the builders. Both required.
	BuilderScope     string
	BuilderWorkspace string

	// GithubRepoID links the service to a GitHub repository (Plan 5, 0: not
	// linked) and GithubInstallationID is the installation to read it
	// through, 0 when access was removed, which fails the build as
	// github.ErrAccessRevoked. Ids only: the token is minted inside
	// BuildAndPush.
	GithubInstallationID, GithubRepoID int64

	// Log receives the tenant-visible build log (Task 7): the output of
	// clone, prepare, buildx and push, scrubbed, with the prefixes [clone],
	// [detect], [build], [push], and the hints as [hint] lines. Never a
	// worker log line (Task 6a SEC-R2-3). nil discards.
	Log LogSink
}

// BuildResult is what a build found.
type BuildResult struct {
	Detect DetectResult
	// CommitSha is the checked-out commit (lower-case hex), when the spec
	// asked for it (Spec.CommitShaEnv); else "".
	CommitSha string
	// RepoURL is set when a linked repository was renamed or transferred: its
	// current URL, without credentials, to store instead of Spec.RepoURL.
	RepoURL string
}

// ErrBuilderRemoved means the service is still of a Node-era JS type
// (nodejs, nextjs, react). Their generated Dockerfiles were removed in Plan 4
// Task 13 step 5: such a service builds only once it is converted to
// auto-detect (app). Retrying cannot help, so BuildImage fails it
// non-retryable builder_removed. A legacy docker service still builds (it
// goes through Detect with the dockerfile builder).
var ErrBuilderRemoved = errors.New("builder_removed: the old Node/Next/React builder was removed; switch this service to auto-detect")

// RemovedBuildType reports whether serviceType is one of the JS types whose
// builder was removed (see ErrBuilderRemoved).
func RemovedBuildType(serviceType string) bool {
	return store.IsRemovedBuildType(serviceType)
}

// Builder builds images in an isolated buildx builder (BuildKit in its own
// container with CPU/memory limits) instead of on the host daemon.
type Builder struct {
	R runtime.Runner
	// Name, Memory and CPUs are BUILDER_NAME, BUILDER_MEMORY and
	// BUILDER_CPUS. No build runs on a builder called Name: Pool, made from
	// the same values, names and creates the builder of each build's scope.
	Name   string
	Memory string
	CPUs   int
	Log    *slog.Logger
	// Pool holds the builders (one per Spec.BuilderScope). Without it, or
	// without a scope, a build fails closed (ErrWorkerMisconfigured) before
	// buildx runs: nothing ever falls back to a shared builder.
	Pool *Pool
	// testScope stands in for a Spec without a BuilderScope; only this
	// package's tests can set it.
	testScope string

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

	// PushEnv is the docker client env of `docker push`: the registry
	// context (runtime.Clients.RegistryEnv(), Plan 4 P2-7 fix round, SEC-1),
	// whose config holds only the internal registry's login. nil pushes with
	// the operator's env (tests, or a registry without authentication).
	PushEnv map[string]string

	// Resolver resolves the repo host before every clone (Task 6a SSRF
	// guard); nil means net.DefaultResolver.
	Resolver gitsrc.Resolver

	// Tokens mints the clone tokens of GitHub-linked services; nil when the
	// integration is off on this worker.
	Tokens TokenSource

	// access is this call's GitHub credential (on the call's own copy of the
	// Builder); nil clones anonymously.
	access *gitAccess

	gitStepTimeout time.Duration // per git step; zero means defaultGitStepTimeout

	// cloneOut, set on BuildAndPush's copy of the Builder, receives the
	// output of the remote and checkout git steps ([clone]); nil runs them
	// with Run and shows nothing.
	cloneOut *stepWriter
	// detectOut receives `railpack prepare`'s output ([detect]); nil runs
	// prepare with RunEnv and shows nothing (Task 11's detect preview).
	detectOut *stepWriter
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
	if err := b.gitRemote(ctx, "", "git clone", repoURL, args...); err != nil {
		return nil, err
	}
	return pin, nil
}

// fail wraps err for the caller with credentials scrubbed. A cancelled or
// expired ctx wins so callers can match context.Canceled.
func (b Builder) fail(ctx context.Context, op string, err error, repoURL string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %s", op, b.scrubAccess(gitsrc.Scrub(err.Error(), repoURL)))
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
	return out, b.gitFailure(ctx, sctx, op, repoURL, err)
}

// gitRemote is a git step that talks to the remote (clone, fetch): the only
// ones that get the GitHub credential of a linked service.
func (b Builder) gitRemote(ctx context.Context, dir, op, repoURL string, args ...string) error {
	if b.access.gitAuth() != nil {
		return b.gitAuthStep(ctx, dir, op, repoURL, args...)
	}
	return b.gitStep(ctx, dir, op, repoURL, args...)
}

// gitStep runs a git step whose stdout is not needed: streamed to cloneOut
// when it is set, else with Run.
func (b Builder) gitStep(ctx context.Context, dir, op, repoURL string, args ...string) error {
	if b.cloneOut != nil {
		return b.gitStream(ctx, dir, op, repoURL, b.cloneOut, args...)
	}
	_, err := b.git(ctx, dir, op, repoURL, args...)
	return err
}

// gitStream is git with its output streamed to w (the [clone] lines).
func (b Builder) gitStream(ctx context.Context, dir, op, repoURL string, w *stepWriter, args ...string) error {
	sctx, cancel := context.WithTimeout(ctx, b.stepTimeout())
	defer cancel()
	err := b.stream(sctx, dir, nil, w, "git", gitArgs(args...)...)
	if err == nil {
		return nil
	}
	return b.gitFailure(ctx, sctx, op, repoURL, err)
}

// gitFailure maps a failed git step: the caller's cancellation, the step
// timeout, a typed *RepoUnreachableError read from git's stderr, or the
// scrubbed error.
func (b Builder) gitFailure(ctx, sctx context.Context, op, repoURL string, err error) error {
	if ctx.Err() == nil && sctx.Err() != nil {
		return fmt.Errorf("%s: timed out after %s", op, b.stepTimeout())
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ee *runtime.ExitError
	if errors.As(err, &ee) {
		if reason := gitUnreachableReason(ee.Stderr); reason != "" {
			return &RepoUnreachableError{Reason: reason}
		}
	}
	return b.fail(ctx, op, err, repoURL)
}

// ErrRepoUnreachable means git reached the host but the repository cannot
// be cloned as given: missing, private, or moved (a refused redirect).
// Retrying the same URL gives the same result, so BuildImage fails
// non-retryable repo_unreachable (Task 7, CTO-4; Task 6a STAFF-2).
var ErrRepoUnreachable = errors.New("repo_unreachable")

// Reasons of a RepoUnreachableError: fixed text, never git's own words.
const (
	ReasonRepoNotFound = "repository not found or not public"
	ReasonRepoRedirect = "repository URL redirects; enter its current URL"
	ReasonHostNotFound = "repository host not found"
	// ReasonBranchNotFound: the branch does not exist in the repository
	// (Task 11 fix round 1, PROD-2). The branch name is never echoed.
	ReasonBranchNotFound = "branch not found in the repository"
)

// RepoUnreachableError is ErrRepoUnreachable with its fixed reason.
type RepoUnreachableError struct{ Reason string }

func (e *RepoUnreachableError) Error() string { return "repo_unreachable: " + e.Reason }
func (e *RepoUnreachableError) Unwrap() error { return ErrRepoUnreachable }

var (
	// git's words for a repository that is missing or needs credentials
	// (GitHub, GitLab, Bitbucket and plain git-http-backend answer a private
	// repo like a missing one).
	gitNotFoundRe = regexp.MustCompile(gitMissingRe.String() + `|` + gitRefusedRe.String())
	// Redirects are refused since Task 6a (http.followRedirects=false).
	gitRedirectRe = regexp.MustCompile(`The requested URL returned error: 30[1-8]\b`)
	// git's words for a branch or ref the remote does not have (clone
	// --branch; fetch of a ref).
	gitBranchRe = regexp.MustCompile(`(?i)remote branch .* not found|couldn't find remote ref`)
)

// gitUnreachableReason classifies git's stderr; "" when it is not one of
// the non-retryable cases.
func gitUnreachableReason(stderr string) string {
	switch {
	case gitBranchRe.MatchString(stderr):
		return ReasonBranchNotFound
	case gitNotFoundRe.MatchString(stderr):
		return ReasonRepoNotFound
	case gitRedirectRe.MatchString(stderr):
		return ReasonRepoRedirect
	}
	return ""
}

// BuildStepFailedError means a step of the user's own build (a RUN in the
// Dockerfile or the Railpack plan) exited non-zero: BuildKit's final error
// line says "did not complete successfully: exit code: N" (Plan 4 Task 7
// ruling 1). Retrying the same source gives the same result, so BuildImage
// fails non-retryable build_failed (exit 137, usually the builder's memory
// cap, is retried once). Error() is fixed text: no stderr, no exit code (a
// RUN step picks its exit code, so showing it to tenants would be a readback
// channel; the code goes only to the Temporal message).
type BuildStepFailedError struct{ Code int }

func (e *BuildStepFailedError) Error() string {
	return "build_failed: a build step exited with an error"
}

var (
	// buildStepExitRe is BuildKit's text for a failed step.
	buildStepExitRe = regexp.MustCompile(`did not complete successfully: exit code: (\d+)`)
)

// buildStepExitCode reads buildx's stderr: only the LAST line containing
// "failed to solve:" counts (BuildKit's final error line), and it must name a
// step that exited non-zero. Pull, daemon/rpc and other infra failures never
// carry that text, so they stay retryable.
func buildStepExitCode(stderr string) (int, bool) {
	lines := strings.Split(stderr, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], "failed to solve:") {
			continue
		}
		m := buildStepExitRe.FindStringSubmatch(lines[i])
		if m == nil {
			return 0, false
		}
		code, err := strconv.Atoi(m[1])
		if err != nil || code <= 0 || code > 255 {
			return 0, false
		}
		return code, true
	}
	return 0, false
}

// stream runs one step with its output going to w; w is flushed afterwards.
// A runner without RunStream (not the worker's) runs the step with Run, or
// RunEnv when there are variables, and w gets its stdout and, on failure,
// the stderr tail.
func (b Builder) stream(ctx context.Context, dir string, env map[string]string, w *stepWriter, name string, args ...string) error {
	defer func() { _ = w.Close() }()
	if sr, ok := b.R.(runtime.StreamRunner); ok {
		return sr.RunStream(ctx, dir, env, w, name, args...)
	}
	var out string
	var err error
	if len(env) > 0 {
		er, eerr := b.envRunner()
		if eerr != nil {
			return eerr
		}
		out, err = er.RunEnv(ctx, dir, env, name, args...)
	} else {
		out, err = b.R.Run(ctx, dir, name, args...)
	}
	_, _ = io.WriteString(w, out+"\n")
	var ee *runtime.ExitError
	if errors.As(err, &ee) {
		_, _ = io.WriteString(w, ee.Stderr+"\n")
	}
	return err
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
	if err := b.gitRemote(ctx, repo, "git fetch", s.RepoURL, fetch...); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.Log.Warn("git fetch failed, continuing", "error", err.Error())
	}
	if err := b.gitStep(ctx, repo, "git switch", s.RepoURL, "switch", "--detach", "--end-of-options", ref); err != nil {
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

// commitRe is `git rev-parse HEAD`'s output: a SHA-1 or SHA-256 object name.
var commitRe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// headCommit is the checked-out commit (Plan 4 P2-2, INFRAPILOT_GIT_COMMIT_SHA).
func (b Builder) headCommit(ctx context.Context, repo, repoURL string) (string, error) {
	out, err := b.git(ctx, repo, "git rev-parse", repoURL, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.ToLower(strings.TrimSpace(out))
	if !commitRe.MatchString(sha) {
		return "", errors.New("git rev-parse: HEAD is not a commit")
	}
	return sha, nil
}

// BuildAndPush clones the repo and builds it in the isolated builder, then
// pushes the image. Every build goes through Detect, which picks the repo's
// Dockerfile or Railpack (root directory applied) and also runs the size cap
// and the symlink guard. Nothing writes into the clone after that walk. A
// service of a removed JS type fails with ErrBuilderRemoved before anything
// runs.
func (b Builder) BuildAndPush(ctx context.Context, s Spec) (_ BuildResult, retErr error) {
	if RemovedBuildType(s.ServiceType) {
		return BuildResult{}, ErrBuilderRemoved
	}
	if err := gitsrc.Validate(s.RepoURL, s.Branch, s.CommitSha); err != nil {
		return BuildResult{}, err
	}
	if err := gitsrc.ValidImageTag(s.ImageTag, s.CommitSha); err != nil {
		return BuildResult{}, err
	}
	// Staff nit (Task 5): BuildAndPush's own worker log lines carry the IDs.
	// b is a copy, so this and the writers below stay with this build.
	if s.DeploymentID != "" {
		b.Log = b.Log.With("deploymentId", s.DeploymentID)
	}
	if s.ServiceID != "" {
		b.Log = b.Log.With("serviceId", s.ServiceID)
	}
	repo := filepath.Join(s.WorkDir, "repo")
	// Every error leaving BuildAndPush is typed (fixed text, mapped by
	// BuildImage) or scrubbed: it becomes the tenant-visible [error] line
	// (Task 7, Task 5 SEC-4). sc below is the build's scrubber.
	var sc scrubber
	defer func() {
		if retErr != nil {
			retErr = sc.untyped(retErr)
		}
	}()

	// Plan 5: a linked service's clone token, minted before anything runs.
	access, err := b.openGitHub(ctx, s.GithubInstallationID, s.GithubRepoID, s.RepoURL)
	defer access.close()
	if err != nil {
		return BuildResult{}, err
	}
	b.access = access // detectScrubber masks it from here on

	// SEC-1: a build step can print a secret it mounted, and the stderr tail
	// is in the runner's error. One scrubber per build (variable values in
	// every form, the token, repo URL credentials, the cache-key, worker
	// paths; the secrets-hash is added once it is known) serves every
	// streamed line and every error from here on. Values under minSecretLen
	// (8) bytes are not masked. sc.err drops the error chain (SEC-R2-3):
	// test every typed error (ctx errors, ErrBuildTimeout,
	// ErrWorkerMisconfigured, any new one that buildError maps) BEFORE
	// scrubbing, or its non-retryable mapping is lost.
	sc = b.detectScrubber(b.detectInput(s, repo), repo, s.WorkDir, b.cacheKeyFor(s.ServiceID))
	if err := os.RemoveAll(s.WorkDir); err != nil {
		return BuildResult{}, err
	}
	if err := os.MkdirAll(s.WorkDir, 0o750); err != nil {
		return BuildResult{}, err
	}
	defer func() { _ = os.RemoveAll(s.WorkDir) }()
	// STAFF-9: again now that the work dir exists, so its EvalSymlinks form
	// (/private/... on macOS) is masked too.
	sc = b.detectScrubber(b.detectInput(s, repo), repo, s.WorkDir, b.cacheKeyFor(s.ServiceID))
	sink := s.Log
	if sink == nil {
		sink = NopSink{}
	}
	b.cloneOut = newStepWriter(sink, "[clone]", &sc)
	b.detectOut = newStepWriter(sink, "[detect]", &sc)

	pin, err := b.clone(ctx, access.repoURL(s.RepoURL), s.Branch, repo)
	if err != nil {
		return BuildResult{}, err
	}
	if err := b.checkoutRef(ctx, repo, s, pin); err != nil {
		return BuildResult{}, err
	}
	access.close() // no later step needs the token

	var res BuildResult
	if access != nil {
		res.RepoURL = access.newURL
	}
	if s.CommitShaEnv != "" {
		sha, err := b.headCommit(ctx, repo, s.RepoURL)
		if err != nil {
			return BuildResult{}, err
		}
		res.CommitSha = sha
		s.SystemEnv = maps.Clone(s.SystemEnv) // the caller's map stays as it was
		if s.SystemEnv == nil {
			s.SystemEnv = map[string]string{}
		}
		s.SystemEnv[s.CommitShaEnv] = sha
	}
	det, err := b.Detect(ctx, b.detectInput(s, repo))
	if err != nil {
		return BuildResult{}, err
	}
	res.Detect = det
	for _, h := range det.TaggedHints() { // scrubbed one-liners; raw ones only in full mode
		sink.Notice(SourceBuild, "[hint] "+h.Text, h.Raw)
	}
	// The builder of this build's scope, held until the build ended so the
	// pool never removes it meanwhile. b is a copy: Name is this build's.
	if s.BuilderScope == "" && b.testScope != "" {
		s.BuilderScope, s.BuilderWorkspace = b.testScope, "test"
	}
	if b.Pool == nil || s.BuilderScope == "" || s.BuilderWorkspace == "" {
		b.Log.Error("build refused: no builder pool, builder scope or workspace", "deploymentId", s.DeploymentID)
		return BuildResult{}, fmt.Errorf("builder scope: %w", ErrWorkerMisconfigured)
	}
	name, release, err := b.Pool.Acquire(ctx, s.BuilderWorkspace, s.BuilderScope, func() {
		sink.Notice(SourceBuild, "[info] Waiting for a free builder.", false)
	})
	if err != nil {
		return BuildResult{}, b.fail(ctx, "docker buildx create", sc.err(err), s.RepoURL)
	}
	defer release()
	b.Name = name
	// buildEnv holds the secret values; nil runs buildx with Run.
	args, buildEnv, err := b.buildArgs(s, det)
	if err != nil {
		return BuildResult{}, err
	}
	if len(buildEnv) > 0 {
		if _, err := b.envRunner(); err != nil {
			return BuildResult{}, err
		}
	}
	// Task 5 R2-6 / CTO SEC-1 item 4: the build log shows BuildKit's own
	// output only, never the secrets-hash build arg.
	sc = b.detectScrubber(b.detectInput(s, repo), repo, s.WorkDir, b.cacheKeyFor(s.ServiceID), argValue(args, "secrets-hash="))

	b.Log.Info("building image", "image", s.ImageTag, "builder", res.Detect.Builder)
	bctx, bcancel := context.WithTimeout(ctx, b.buildTimeout())
	defer bcancel()
	if err := b.stream(bctx, "", buildEnv, newStepWriter(sink, "[build]", &sc), "docker", args...); err != nil {
		if ctx.Err() == nil && bctx.Err() != nil {
			return BuildResult{}, fmt.Errorf("docker buildx build: %w after %s", ErrBuildTimeout, b.buildTimeout())
		}
		if errors.Is(err, ErrWorkerMisconfigured) {
			return BuildResult{}, err
		}
		if ctx.Err() == nil {
			var ee *runtime.ExitError
			if errors.As(err, &ee) {
				if code, ok := buildStepExitCode(ee.Stderr); ok {
					// Task 7 ruling 1: a step of the user's build failed.
					// The stderr is never echoed; the code goes to Temporal only.
					return BuildResult{}, &BuildStepFailedError{Code: code}
				}
			}
		}
		return BuildResult{}, b.fail(ctx, "docker buildx build", sc.err(err), s.RepoURL)
	}
	b.Log.Info("pushing image", "image", s.ImageTag)
	pctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	if err := b.stream(pctx, "", b.PushEnv, newStepWriter(sink, "[push]", &sc), "docker", "push", s.ImageTag); err != nil {
		if ctx.Err() == nil && pctx.Err() != nil {
			return BuildResult{}, fmt.Errorf("docker push: timed out after %s", pushTimeout)
		}
		return BuildResult{}, b.fail(ctx, "docker push", sc.err(err), s.RepoURL)
	}
	return res, nil
}

// cacheKeyFor is the service's Railpack cache-key, or "" when the worker
// has no key secret or there is no service ID; a scrub value only here.
func (b Builder) cacheKeyFor(serviceID string) string {
	if len(b.CacheKeySecret) != 32 || serviceID == "" {
		return ""
	}
	return CacheKey(b.CacheKeySecret, serviceID)
}

// argValue is the value of the first "<prefix><value>" argument, or "".
func argValue(args []string, prefix string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, prefix); ok {
			return v
		}
	}
	return ""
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
		BuildEnv: s.BuildEnv, SystemEnv: s.SystemEnv, ScrubValues: s.ScrubValues, RepoURL: s.RepoURL, ServiceID: s.ServiceID, DeploymentID: s.DeploymentID,
		BuilderForced: s.ServiceType == store.TypeDocker,
	}
}

// noAttestations keeps BuildKit from attaching provenance or SBOM
// attestations, which would carry the build args (the cache-key; Task 6's
// secrets-hash) to the registry (CTO ruling 2026-12-30).
var noAttestations = []string{"--provenance=false", "--sbom=false"}

func (b Builder) buildPrefix() []string {
	// --progress plain: line-oriented output for the build log (Task 7).
	return append([]string{"buildx", "build", "--builder", b.Name, "--progress", "plain"}, noAttestations...)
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
		// The system variables stay out of the hash (P2-2): their values
		// change with every deployment and commit.
		hashIDs := slices.DeleteFunc(slices.Clone(ids), func(k string) bool { _, sys := s.SystemEnv[k]; return sys })
		args = append(args, "--build-arg", "secrets-hash="+SecretsHash(b.SecretsHashKey, s.ServiceID, hashIDs, supplied))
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
	env := buildVars(s.BuildEnv, s.SystemEnv)
	keys := secretKeys(env, nil) // Detect already warned (STAFF-5)
	if d.Builder != BuilderRailpack {
		return keys, env, nil
	}
	supplied = make(map[string]string, len(d.PlanSecrets))
	for _, id := range d.PlanSecrets {
		v, ok := planSecretValue(id, d.Effective.Settings, keys, env)
		if !ok {
			// SEC-R2-2: the id comes from the repo; scrub it like Detect does.
			sc := newScrubber(append(slices.Collect(maps.Values(s.BuildEnv)), s.ScrubValues...), nil)
			return nil, nil, failDetect(sc.hint(fmt.Sprintf("the build needs the secret %q, but the service has no variable of that name", id)))
		}
		supplied[id] = v
	}
	ids = slices.Sorted(maps.Keys(supplied))
	return ids, supplied, nil
}
