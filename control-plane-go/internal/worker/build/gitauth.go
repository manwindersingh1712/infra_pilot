package build

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
)

// Private clones (Plan 5 Task 5, CTO-3). A build or detect preview of a
// service linked to a GitHub repository mints one installation token, narrowed
// to that repository and contents: read, gives it to `git clone` and `git
// fetch` through their environment and revokes it. The token stays in the
// Builder's own copy for the call: never in a Spec, a result, an error, a log
// line or an argv.

// TokenSource mints and revokes clone tokens; AppTokens in the worker.
type TokenSource interface {
	// CloneToken returns a token that can only read repoID, and that
	// repository as GitHub describes it now. It can return a token together
	// with an error; the caller revokes every token it gets.
	CloneToken(ctx context.Context, installationID, repoID int64) (github.Token, github.Repo, error)
	Revoke(ctx context.Context, tok github.Token) error
}

// AppTokens is the TokenSource of a GitHub App.
type AppTokens struct{ App *github.App }

func (a AppTokens) CloneToken(ctx context.Context, installationID, repoID int64) (github.Token, github.Repo, error) {
	tok, err := a.App.InstallationToken(ctx, installationID, []int64{repoID}, true)
	if err != nil {
		return github.Token{}, github.Repo{}, err
	}
	repo, err := a.App.Repo(ctx, tok, repoID)
	var ae *github.AccessError
	if errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
		// GitHub minted this token a moment ago and can refuse it for a few
		// seconds. Access that is really gone answers 403 or 404 here, or
		// refuses the next attempt's mint.
		err = &github.UnavailableError{Op: ae.Op, Status: ae.Status}
	}
	return tok, repo, err
}

func (a AppTokens) Revoke(ctx context.Context, tok github.Token) error {
	return a.App.RevokeToken(ctx, tok)
}

// ErrGitHubMisconfigured means this server cannot use its GitHub App: GitHub
// refuses the App's own credentials, or the service is linked and the worker
// has no App. It is an ErrWorkerMisconfigured (non-retryable) with its own
// tenant sentence (T2-2, T1-7).
var ErrGitHubMisconfigured = fmt.Errorf("github access: %w", ErrWorkerMisconfigured)

// revokeTimeout bounds the revoke call, which runs on a detached context.
const revokeTimeout = 5 * time.Second

// gitAccess is one call's credential; nil for a service that is not linked.
// Builder holds it as a pointer, so printing a Builder shows an address.
type gitAccess struct {
	auth     *runtime.GitAuth
	secrets  func() []string // every form of the token to scrub; a func, so fmt never reaches them through an outer struct
	cloneURL string
	newURL   string // BuildResult.RepoURL
	revoke   func() // once; safe to call again
}

// Format and LogValue keep the credential out of every fmt verb and slog.
func (gitAccess) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[REDACTED]") }
func (gitAccess) LogValue() slog.Value       { return slog.StringValue("[REDACTED]") }

func (a *gitAccess) gitAuth() *runtime.GitAuth {
	if a == nil {
		return nil
	}
	return a.auth
}

func (a *gitAccess) scrubValues() []string {
	if a == nil || a.secrets == nil {
		return nil
	}
	return a.secrets()
}

// repoURL is the URL to clone: GitHub's current one for a linked service.
func (a *gitAccess) repoURL(stored string) string {
	if a == nil {
		return stored
	}
	return a.cloneURL
}

func (a *gitAccess) close() {
	if a != nil && a.revoke != nil {
		a.revoke()
	}
}

// openGitHub returns the credential for a linked service and nil for any
// other (repoID 0), which clones anonymously as it always did. A linked
// service never does (CTO-8): without a usable installation it fails as
// github.ErrAccessRevoked, without a token source or a runner that can
// authenticate as ErrGitHubMisconfigured, and no command has run. The caller
// calls close even after an error.
func (b Builder) openGitHub(ctx context.Context, installationID, repoID int64, storedURL string) (*gitAccess, error) {
	if repoID == 0 {
		return nil, nil
	}
	log := b.Log.With("installationId", installationID, "githubRepoId", repoID)
	if installationID == 0 {
		log.Warn("github access revoked: the service's installation is gone or suspended")
		return nil, fmt.Errorf("no usable installation: %w", github.ErrAccessRevoked)
	}
	if _, ok := b.R.(runtime.GitAuthRunner); b.Tokens == nil || !ok {
		log.Error("github access is not configured on this worker, but the service is linked to a GitHub repository")
		return nil, ErrGitHubMisconfigured
	}
	tok, repo, err := b.Tokens.CloneToken(ctx, installationID, repoID)
	a := &gitAccess{}
	if tok.Value() != "" {
		a.revoke = sync.OnceFunc(func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
			defer cancel()
			if err := b.Tokens.Revoke(rctx, tok); err != nil {
				log.Warn("github clone token not revoked; it expires within the hour") // the installation id only (CTO-3 (e))
			}
		})
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return a, ctx.Err()
	case errors.Is(err, github.ErrAppAuth):
		log.Error("github app authentication failed", "error", err.Error())
		return a, ErrGitHubMisconfigured
	default:
		log.Warn("github clone token not available", "error", err.Error())
		return a, err
	}
	if !githubCloneURL(repo.CloneURL) {
		log.Warn("github answered an unexpected clone URL")
		return a, fmt.Errorf("unexpected clone url: %w", github.ErrAccessRevoked)
	}
	// "x-access-token:" itself is masked too: it marks a credential.
	const user = "x-access-token:"
	basic := base64.StdEncoding.EncodeToString([]byte(user + tok.Value()))
	header := "Authorization: Basic " + basic
	a.auth, a.cloneURL = gitsrc.NewGitAuth(header), repo.CloneURL
	a.secrets = func() []string {
		return []string{tok.Value(), basic, strings.TrimRight(basic, "="), header, user + tok.Value(), user}
	}
	if repoPath(storedURL) != repoPath(repo.CloneURL) {
		a.newURL = repo.CloneURL
		if !strings.HasSuffix(strings.TrimRight(storedURL, "/"), ".git") { // keep the stored form
			a.newURL = strings.TrimSuffix(repo.CloneURL, ".git")
		}
	}
	return a, nil
}

// githubCloneURL accepts only https://github.com/<owner>/<name>: the host is
// exactly the one the credential is scoped to.
func githubCloneURL(raw string) bool {
	if gitsrc.ValidRepoURL(raw) != nil {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "github.com" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		strings.Count(strings.Trim(u.Path, "/"), "/") == 1
}

// repoPath is a repository URL's host and path in the form GitHub compares
// them: no case, credentials, ".git" or trailing slash.
func repoPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host + strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git"))
}

// git's words, split from gitNotFoundRe: an unlinked service has no
// credential, so there both mean the repository is missing or private.
var (
	gitMissingRe   = regexp.MustCompile(`(?i)repository not found|repository '[^']*' not found`)
	gitRefusedRe   = regexp.MustCompile(`(?i)authentication failed|could not read username`)
	gitForbiddenRe = regexp.MustCompile(`The requested URL returned error: 403\b`)
	// GitHub's words in a 403 that is about access.
	gitNoAccessRe = regexp.MustCompile(`(?i)access to repository not granted|permission to \S+ denied`)
)

// linkedGitError classifies git's stderr for a clone with a token minted a
// moment ago; nil when it is not about access. A repository git cannot find,
// or a 403 that says so, is lost access. A refused credential can be a token
// GitHub does not accept yet, and any other 403 can be a rate limit (git shows
// the status only): both are retried, and the next attempt asks GitHub about
// access again before it clones (Plan 5 Task 5 review, R1 and R4).
func linkedGitError(op, stderr string) error {
	switch {
	case gitUnreachableReason(stderr) == ReasonBranchNotFound:
		return nil
	case gitMissingRe.MatchString(stderr), gitForbiddenRe.MatchString(stderr) && gitNoAccessRe.MatchString(stderr):
		return fmt.Errorf("%s: repository not accessible: %w", op, github.ErrAccessRevoked)
	case gitRefusedRe.MatchString(stderr):
		return &github.UnavailableError{Op: op, Status: http.StatusUnauthorized}
	case gitForbiddenRe.MatchString(stderr):
		return &github.UnavailableError{Op: op, Status: http.StatusForbidden}
	}
	return nil
}

// gitAuthStep is a git step with the call's credential, streamed to cloneOut
// when it is set.
func (b Builder) gitAuthStep(ctx context.Context, dir, op, repoURL string, args ...string) error {
	r, ok := b.R.(runtime.GitAuthRunner)
	if !ok {
		return ErrGitHubMisconfigured // openGitHub checked it
	}
	sctx, cancel := context.WithTimeout(ctx, b.stepTimeout())
	defer cancel()
	var err error
	if b.cloneOut != nil {
		err = r.RunGit(sctx, dir, b.access.gitAuth(), b.cloneOut, gitArgs(args...)...)
		_ = b.cloneOut.Close()
	} else {
		err = r.RunGit(sctx, dir, b.access.gitAuth(), nil, gitArgs(args...)...)
	}
	if err == nil {
		return nil
	}
	var ee *runtime.ExitError
	if sctx.Err() == nil && errors.As(err, &ee) {
		if lerr := linkedGitError(op, ee.Stderr); lerr != nil {
			b.Log.Warn("github refused the clone", "error", lerr.Error())
			return lerr
		}
	}
	return b.gitFailure(ctx, sctx, op, repoURL, err)
}

// minGitStepTimeout is what spendGitBudget leaves at least.
const minGitStepTimeout = 10 * time.Second

// spendGitBudget takes d out of the git step timeout: a detect preview's
// GitHub calls come out of its clone's time, so DetectBudget still holds.
func (b *Builder) spendGitBudget(d time.Duration) {
	b.gitStepTimeout = max(b.stepTimeout()-d, minGitStepTimeout)
}

// scrubAccess masks the call's credential in text that is logged or returned
// before the build's own scrubber sees it; without one it changes nothing.
func (b Builder) scrubAccess(s string) string {
	secrets := b.access.scrubValues()
	if len(secrets) == 0 {
		return s
	}
	return newScrubber(slices.Clone(secrets), nil).text(s)
}
