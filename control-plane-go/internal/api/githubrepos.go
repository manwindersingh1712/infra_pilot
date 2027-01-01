package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
	"infrapilot/internal/store"
)

const (
	githubListEvery = 2 * time.Second // 30/min per user, repos and branches together
	githubListBurst = 30
	githubLinkEvery = 6 * time.Second // 10/min per user: creates and links read from GitHub
	githubLinkBurst = 10
	githubMaxPages  = 10 // internal/github reads no more of a list
	githubRepoPage  = 100
	maxRepoQuery    = 200
	// githubCallsTimeout bounds the GitHub calls of one request; with the
	// token's revocation it stays below the server's 30 s WriteTimeout.
	githubCallsTimeout  = 20 * time.Second
	githubRevokeTimeout = 5 * time.Second
)

// positiveID parses a GitHub id in its one canonical spelling.
func positiveID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

// pageParam reads ?page=, 1 when absent. It answers 400 itself.
func pageParam(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("page")
	if raw == "" {
		return 1, true
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 || page > githubMaxPages {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return 0, false
	}
	return page, true
}

// ownedInstallation reports whether the installation is linked to the caller;
// otherwise it answers 404. Nothing is asked of GitHub before it.
func (s *Server) ownedInstallation(w http.ResponseWriter, r *http.Request, id int64) bool {
	_, err := s.Store.InstallationForUser(r.Context(), userID(r), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "github_installation_not_found")
		return false
	}
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	return true
}

func (s *Server) installationParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := positiveID(r.URL.Query().Get("installationId"))
	if !ok {
		writeError(w, http.StatusNotFound, "github_installation_not_found")
		return 0, false
	}
	return id, s.ownedInstallation(w, r, id)
}

// tokenRefused is GitHub's 401 to an installation token. A refused App is an
// AppAuthError instead.
func tokenRefused(err error) bool {
	var ae *github.AccessError
	return errors.As(err, &ae) && ae.Status == http.StatusUnauthorized
}

// refusedToUnavailable makes a token's 401 an outage: the token is at fault,
// not the user's access to the repository.
func refusedToUnavailable(err error) error {
	var ae *github.AccessError
	if errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
		return &github.UnavailableError{Op: ae.Op, Status: ae.Status}
	}
	return err
}

// withInstallationToken runs fn with the installation's cached token. GitHub
// can end a token before its expiry: a 401 drops it and runs fn once more
// with a fresh one, and a second 401 is ErrUnavailable (T2-3).
func (s *Server) withInstallationToken(ctx context.Context, installationID int64, fn func(github.Token) error) error {
	tok, err := s.githubTokens.Get(ctx, installationID)
	if err != nil {
		return err
	}
	if err = fn(tok); !tokenRefused(err) {
		return err
	}
	s.githubTokens.InvalidateToken(installationID, tok)
	if tok, err = s.githubTokens.Get(ctx, installationID); err != nil {
		return err
	}
	return refusedToUnavailable(fn(tok))
}

type githubRepo struct {
	ID            int64            `json:"id"`
	FullName      string           `json:"fullName"`
	Private       bool             `json:"private"`
	DefaultBranch string           `json:"defaultBranch"`
	PushedAt      *store.Timestamp `json:"pushedAt"`
}

// listGithubRepos is GET /github/repos?installationId=&q=&page=: the
// installation's repositories, last pushed first. GitHub can neither sort nor
// filter them, so every page of its list (at most 1,000 repositories) is read
// and this API cuts its own pages.
func (s *Server) listGithubRepos(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(q) > maxRepoQuery {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	page, ok := pageParam(w, r)
	if !ok {
		return
	}
	id, ok := s.installationParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), githubCallsTimeout)
	defer cancel()
	var all []github.Repo
	err := s.withInstallationToken(ctx, id, func(tok github.Token) error {
		all = nil // a retry starts over
		for p, more := 1, true; more; p++ {
			repos, next, err := s.GitHub.App.ListRepos(ctx, tok, p)
			if err != nil {
				return err
			}
			all, more = append(all, repos...), next
		}
		return nil
	})
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	all = slices.DeleteFunc(all, func(x github.Repo) bool { return !strings.Contains(strings.ToLower(x.FullName), q) })
	slices.SortFunc(all, func(a, b github.Repo) int {
		return cmp.Or(b.PushedAt.Compare(a.PushedAt), cmp.Compare(a.FullName, b.FullName))
	})
	from, to := min((page-1)*githubRepoPage, len(all)), min(page*githubRepoPage, len(all))
	out := struct {
		Repos   []githubRepo `json:"repos"`
		HasNext bool         `json:"hasNext"`
	}{Repos: make([]githubRepo, 0, to-from), HasNext: to < len(all)}
	for _, x := range all[from:to] {
		g := githubRepo{ID: x.ID, FullName: x.FullName, Private: x.Private, DefaultBranch: x.DefaultBranch}
		if !x.PushedAt.IsZero() {
			g.PushedAt = &store.Timestamp{Time: x.PushedAt}
		}
		out.Repos = append(out.Repos, g)
	}
	writeJSON(w, http.StatusOK, out)
}

// listGithubBranches is GET /github/repos/{repoId}/branches?installationId=&page=.
// Names a build would refuse (gitsrc.ValidBranch) are left out and counted,
// and a default branch among them is null (T2-4).
func (s *Server) listGithubBranches(w http.ResponseWriter, r *http.Request) {
	repoID, ok := positiveID(r.PathValue("repoId"))
	if !ok {
		// The installation is still checked first: one answer for a foreign one.
		if _, owned := s.installationParam(w, r); owned {
			writeError(w, http.StatusNotFound, "github_repo_not_found")
		}
		return
	}
	page, ok := pageParam(w, r)
	if !ok {
		return
	}
	id, ok := s.installationParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), githubCallsTimeout)
	defer cancel()
	out := struct {
		Branches       []string `json:"branches"`
		DefaultBranch  *string  `json:"defaultBranch"`
		HasNext        bool     `json:"hasNext"`
		HiddenBranches int      `json:"hiddenBranches"`
	}{}
	err := s.withInstallationToken(ctx, id, func(tok github.Token) error {
		repo, err := s.GitHub.App.Repo(ctx, tok, repoID)
		if err != nil {
			return err
		}
		if gitsrc.ValidBranch(repo.DefaultBranch) == nil {
			out.DefaultBranch = &repo.DefaultBranch
		}
		out.Branches, out.HasNext, err = s.GitHub.App.ListBranches(ctx, tok, repo.FullName, page)
		return err
	})
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	read := len(out.Branches)
	out.Branches = slices.DeleteFunc(out.Branches, func(b string) bool { return gitsrc.ValidBranch(b) != nil })
	out.HiddenBranches = read - len(out.Branches)
	writeJSON(w, http.StatusOK, out)
}

// githubSource names a repository of one of the caller's installations.
type githubSource struct {
	InstallationID int64  `json:"installationId"`
	RepoID         int64  `json:"repoId"`
	Branch         string `json:"branch"`
}

var errBranchNotFound = errors.New("no such branch")

// readGithubSource reads the repository a service is about to be linked to
// and checks that src.Branch, when set, exists. Otherwise it answers: 404,
// 409 or 503 like the lists, and a missing branch through badBranch.
func (s *Server) readGithubSource(w http.ResponseWriter, r *http.Request, src githubSource, badBranch func()) (github.Repo, bool) {
	if s.GitHub == nil {
		writeError(w, http.StatusNotFound, "github_not_configured")
		return github.Repo{}, false
	}
	if ok, wait := s.githubLinkLimit.take(userID(r)); !ok {
		writeRetryAfter(w, wait)
		return github.Repo{}, false
	}
	if !s.ownedInstallation(w, r, src.InstallationID) {
		return github.Repo{}, false
	}
	repo, err := s.fetchGithubSource(r.Context(), src)
	switch {
	case errors.Is(err, errBranchNotFound):
		badBranch()
		return repo, false
	case err != nil:
		s.githubError(w, r, refusedToUnavailable(err))
		return repo, false
	}
	return repo, true
}

// fetchGithubSource mints a token for this one repository, as the worker
// does for a clone: GitHub refuses it when the installation does not include
// the repository. The cached installation token would not do, since it also
// reads every public repository, and such a link could never deploy.
func (s *Server) fetchGithubSource(ctx context.Context, src githubSource) (github.Repo, error) {
	app := s.GitHub.App
	revokeCtx := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(ctx, githubCallsTimeout)
	defer cancel()
	tok, err := app.InstallationToken(ctx, src.InstallationID, []int64{src.RepoID}, true)
	if err != nil {
		return github.Repo{}, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(revokeCtx, githubRevokeTimeout)
		defer cancel()
		if err := app.RevokeToken(ctx, tok); err != nil {
			s.Log.Warn("github token not revoked", "installationId", src.InstallationID, "err", err)
		}
	}()
	repo, err := app.Repo(ctx, tok, src.RepoID)
	if err != nil {
		return repo, err
	}
	if name, ok := githubRepoName(repo.HTMLURL); !ok || name != repo.FullName || gitsrc.ValidRepoURL(repo.HTMLURL) != nil {
		return repo, errors.New("get repository: unexpected html_url")
	}
	if src.Branch == "" {
		return repo, nil
	}
	for p, more := 1, true; more; p++ {
		var names []string
		if names, more, err = app.ListBranches(ctx, tok, repo.FullName, p); err != nil {
			return repo, err
		}
		// Only the first 1,000 branches are listed; the default one exists.
		if slices.Contains(names, src.Branch) || p == githubMaxPages && src.Branch == repo.DefaultBranch {
			return repo, nil
		}
	}
	return repo, errBranchNotFound
}

var (
	githubNameRe = regexp.MustCompile(`\A[A-Za-z0-9_-]+/[A-Za-z0-9._-]+\z`)
	commitShaRe  = regexp.MustCompile(`\A[0-9a-fA-F]{40}\z`)
)

// githubRepoName is the owner/name of an https://github.com repository URL,
// without an optional .git or trailing slash.
func githubRepoName(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") {
		return "", false
	}
	name := strings.TrimRight(strings.TrimPrefix(u.Path, "/"), "/")
	if n := len(name) - len(".git"); n > 0 && strings.EqualFold(name[n:], ".git") {
		name = name[:n]
	}
	return name, githubNameRe.MatchString(name) && !strings.HasSuffix(name, "/.") && !strings.HasSuffix(name, "/..")
}

// sameGithubRepo reports whether two URLs name one repository on github.com.
// Letter case, credentials, .git and trailing slashes do not count, as in the
// worker's repoPath (internal/worker/build).
func sameGithubRepo(a, b string) bool {
	x, ok := githubRepoName(a)
	y, ok2 := githubRepoName(b)
	return ok && ok2 && strings.EqualFold(x, y)
}

// commitURL is the deployment's commit on GitHub, nil unless the repo URL is
// a plain github.com one and a full SHA-1 is known.
func commitURL(repoURL *string, d store.Deployment) *string {
	sha := d.CommitSha
	if d.BuiltCommitSha != nil {
		sha = *d.BuiltCommitSha
	}
	if repoURL == nil || !commitShaRe.MatchString(sha) {
		return nil
	}
	u, err := url.Parse(*repoURL)
	if err != nil || u.User != nil || u.RawQuery != "" {
		return nil
	}
	name, ok := githubRepoName(*repoURL)
	if !ok {
		return nil
	}
	out := "https://github.com/" + name + "/commit/" + strings.ToLower(sha)
	return &out
}

// serviceGithub is a service's GitHub link (T1-3). connected is false when
// the repository can no longer be read: the installation is suspended, or was
// removed (installationId is then null).
type serviceGithub struct {
	InstallationID *int64  `json:"installationId"`
	RepoID         int64   `json:"repoId"`
	FullName       string  `json:"fullName"`
	AccountLogin   *string `json:"accountLogin"`
	Connected      bool    `json:"connected"`
}

// serviceAnswer is the only way a service leaves the API: publicService plus
// its github object, null when it is not linked.
type serviceAnswer struct {
	store.Service
	Github *serviceGithub `json:"github"`
}

// serviceAnswers prepares services the caller owns. It reads the caller's
// installations once, and only when one of the services is linked.
func (s *Server) serviceAnswers(r *http.Request, svcs ...store.Service) ([]serviceAnswer, error) {
	byID := map[int64]store.GithubInstallation{}
	if slices.ContainsFunc(svcs, func(v store.Service) bool { return v.GithubRepoID != nil }) {
		list, err := s.Store.ListInstallationsForUser(r.Context(), userID(r))
		if err != nil {
			return nil, err
		}
		for _, i := range list {
			byID[i.InstallationID] = i
		}
	}
	out := make([]serviceAnswer, 0, len(svcs))
	for _, v := range svcs {
		a := serviceAnswer{Service: publicService(v)}
		if v.GithubRepoID != nil {
			a.Github = &serviceGithub{RepoID: *v.GithubRepoID}
			if v.RepoURL != nil {
				a.Github.FullName, _ = githubRepoName(*v.RepoURL)
			}
			if v.GithubInstallationID != nil {
				if i, ok := byID[*v.GithubInstallationID]; ok {
					a.Github.InstallationID, a.Github.AccountLogin = &i.InstallationID, &i.AccountLogin
					a.Github.Connected = i.SuspendedAt == nil
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// writeService answers one service; wrap may put it into a larger body.
func (s *Server) writeService(w http.ResponseWriter, r *http.Request, svc store.Service, wrap func(serviceAnswer) any) {
	out, err := s.serviceAnswers(r, svc)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if wrap != nil {
		writeJSON(w, http.StatusOK, wrap(out[0]))
		return
	}
	writeJSON(w, http.StatusOK, out[0])
}
