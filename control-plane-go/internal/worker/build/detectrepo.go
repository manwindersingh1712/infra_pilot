package build

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/store"
)

// Bounds of a detect preview (Plan 4 Task 11): the clone gets its own step
// timeout and prepare at most DetectPrepareTimeout (or the shorter
// PrepareTimeout), so DetectBudget holds the whole run and the workflow's
// timeouts can sit inside store.DetectRunStale (5 min), after which the API
// answers the run as detect_timeout.
const (
	DetectCloneTimeout   = 60 * time.Second
	DetectPrepareTimeout = 2 * time.Minute
	// DetectBudget is the longest DetectRepo runs: the host lookup (bounded
	// at 5 s by gitsrc), the clone (with the GitHub calls of a linked
	// service, spendGitBudget), prepare, and slack for the tree walk, the
	// file reads and the token's revoke.
	DetectBudget = 5*time.Second + DetectCloneTimeout + DetectPrepareTimeout + 15*time.Second
)

// RepoSpec is a detect preview's source: a service's repo at the tip of its
// branch, its settings as stored and its decrypted variables (names reach
// prepare, values only its env; every value is scrubbed from the result).
type RepoSpec struct {
	RepoURL     string
	Branch      string
	ServiceType string
	ServiceID   string
	// WorkDir is <BUILD_WORKDIR>/detect-<runId>; DetectRepo empties it first
	// and removes it on return.
	WorkDir  string
	Settings store.ServiceSettings
	BuildEnv map[string]string
	// GithubInstallationID and GithubRepoID are as in Spec.
	GithubInstallationID, GithubRepoID int64
}

// DetectRepo is the detect preview: it clones the branch tip through the one
// clone path (the Task 6a SSRF guard: resolve, refuse, pin) into
// <WorkDir>/repo and runs Detect on it, exactly as a build would. The clone
// is the only network git step and it runs before prepare, so nothing a tool
// writes into the clone (a .git/config proxy, SEC-R2-2) can steer a later
// fetch. Errors are typed (mapped by the caller) or scrubbed.
func (b Builder) DetectRepo(ctx context.Context, s RepoSpec) (_ DetectResult, retErr error) {
	if err := gitsrc.Validate(s.RepoURL, s.Branch, "HEAD"); err != nil {
		return DetectResult{}, err
	}
	if s.ServiceID != "" {
		b.Log = b.Log.With("serviceId", s.ServiceID)
	}
	b = b.forDetect()

	// Plan 5: a linked service's clone token, as in BuildAndPush.
	start := time.Now()
	access, err := b.openGitHub(ctx, s.GithubInstallationID, s.GithubRepoID, s.RepoURL)
	defer access.close()
	if err != nil {
		return DetectResult{}, scrubber{}.untyped(err)
	}
	if access != nil {
		b.access = access
		b.spendGitBudget(time.Since(start))
	}

	repo := filepath.Join(s.WorkDir, "repo")
	spec := Spec{RepoURL: s.RepoURL, Branch: s.Branch, CommitSha: "HEAD", WorkDir: s.WorkDir,
		ServiceType: s.ServiceType, ServiceID: s.ServiceID, Settings: s.Settings, BuildEnv: s.BuildEnv}
	sc := b.detectScrubber(b.detectInput(spec, repo), repo, s.WorkDir)
	defer func() {
		if retErr != nil {
			retErr = sc.untyped(retErr)
		}
	}()
	if err := os.RemoveAll(s.WorkDir); err != nil {
		return DetectResult{}, err
	}
	if err := os.MkdirAll(s.WorkDir, 0o750); err != nil {
		return DetectResult{}, err
	}
	defer func() { _ = os.RemoveAll(s.WorkDir) }()
	// Again now that the work dir exists (its EvalSymlinks form, STAFF-9).
	sc = b.detectScrubber(b.detectInput(spec, repo), repo, s.WorkDir)

	if _, err := b.clone(ctx, access.repoURL(s.RepoURL), s.Branch, repo); err != nil {
		return DetectResult{}, err
	}
	access.close()
	return b.Detect(ctx, b.detectInput(spec, repo))
}

// forDetect is b with the preview's caps: the clone step at most
// DetectCloneTimeout, prepare at most DetectPrepareTimeout, and no build log
// (clone and prepare output go nowhere).
func (b Builder) forDetect() Builder {
	if b.gitStepTimeout <= 0 || b.gitStepTimeout > DetectCloneTimeout {
		b.gitStepTimeout = DetectCloneTimeout
	}
	b.PrepareTimeout = min(b.prepareTimeout(), DetectPrepareTimeout)
	b.cloneOut, b.detectOut = nil, nil
	return b
}
