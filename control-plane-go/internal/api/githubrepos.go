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

// installationParam is ?installationId= when the caller's role in its
// workspace allows the route; otherwise it answers 404 or 403. Nothing is asked
// of GitHub before it.
func (s *Server) installationParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := positiveID(r.URL.Query().Get("installationId"))
	if !ok {
		writeError(w, http.StatusNotFound, "github_installation_not_found")
		return 0, false
	}
	_, err := s.Store.InstallationFor(r.Context(), userID(r), id, requiredRole(r))
	return id, !s.refused(w, r, err, "github_installation_not_found")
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
	s.githubTokens.dropLists(installationID)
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
	Archived      bool             `json:"archived"`
	// Empty is a hint for the list; the branches answer is exact.
	Empty bool `json:"empty"`
}

// repoListing is an installation's repositories as they are cached, last
// pushed first.
type repoListing struct {
	repos     []githubRepo
	truncated bool // there are more than the 1,000 that were read
}

func (s *Server) readGithubRepos(ctx context.Context, installationID int64) (repoListing, error) {
	var all []github.Repo
	var out repoListing
	err := s.withInstallationToken(ctx, installationID, func(tok github.Token) (err error) {
		all, out.truncated, err = s.GitHub.App.AllRepos(ctx, tok)
		return err
	})
	if err != nil {
		return out, err
	}
	slices.SortFunc(all, func(a, b github.Repo) int {
		return cmp.Or(b.PushedAt.Compare(a.PushedAt), cmp.Compare(a.FullName, b.FullName))
	})
	out.repos = make([]githubRepo, 0, len(all))
	for _, x := range all {
		if x.Disabled {
			continue
		}
		g := githubRepo{ID: x.ID, FullName: x.FullName, Private: x.Private, DefaultBranch: x.DefaultBranch, Archived: x.Archived, Empty: x.Empty}
		if !x.PushedAt.IsZero() {
			g.PushedAt = &store.Timestamp{Time: x.PushedAt}
		}
		out.repos = append(out.repos, g)
	}
	return out, nil
}

// listGithubRepos is GET /github/repos?installationId=&q=&page=: the
// installation's repositories, last pushed first. GitHub can neither sort nor
// filter them, so every page of its list (at most 1,000 repositories) is read,
// kept for a minute (githubCache), and this API cuts its own pages.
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
	list, err := cachedList(r.Context(), s.githubTokens, listKey{installationID: id}, func(ctx context.Context) (repoListing, error) {
		return s.readGithubRepos(ctx, id)
	})
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	found := make([]githubRepo, 0, len(list.repos))
	for _, x := range list.repos {
		if strings.Contains(strings.ToLower(x.FullName), q) {
			found = append(found, x)
		}
	}
	from, to := min((page-1)*githubRepoPage, len(found)), min(page*githubRepoPage, len(found))
	writeJSON(w, http.StatusOK, struct {
		Repos     []githubRepo `json:"repos"`
		HasNext   bool         `json:"hasNext"`
		Truncated bool         `json:"truncated"`
	}{found[from:to], to < len(found), list.truncated})
}

type githubBranches struct {
	Branches       []string `json:"branches"`
	DefaultBranch  *string  `json:"defaultBranch"`
	HasNext        bool     `json:"hasNext"`
	HiddenBranches int      `json:"hiddenBranches"`
	Empty          bool     `json:"empty"`     // no commits, so no branch at all
	Truncated      bool     `json:"truncated"` // more than the 1,000 that can be listed
}

func (s *Server) readGithubBranches(ctx context.Context, key listKey) (githubBranches, error) {
	var out githubBranches
	err := s.withInstallationToken(ctx, key.installationID, func(tok github.Token) error {
		out = githubBranches{}
		repo, err := s.GitHub.App.Repo(ctx, tok, key.repoID)
		if err != nil {
			return err
		}
		names, next, truncated, err := s.GitHub.App.ListBranches(ctx, tok, repo.FullName, key.page)
		if err != nil {
			return err
		}
		out.HasNext, out.Truncated, out.Empty = next, truncated, key.page == 1 && len(names) == 0
		if gitsrc.ValidBranch(repo.DefaultBranch) == nil && !out.Empty {
			out.DefaultBranch = &repo.DefaultBranch
		}
		read := len(names)
		out.Branches = slices.DeleteFunc(names, func(b string) bool { return gitsrc.ValidBranch(b) != nil })
		out.HiddenBranches = read - len(out.Branches)
		return nil
	})
	return out, err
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
	key := listKey{installationID: id, repoID: repoID, page: page}
	out, err := cachedList(r.Context(), s.githubTokens, key, func(ctx context.Context) (githubBranches, error) {
		return s.readGithubBranches(ctx, key)
	})
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// githubSource names a repository of one of the workspace's installations.
type githubSource struct {
	InstallationID int64  `json:"installationId"`
	RepoID         int64  `json:"repoId"`
	Branch         string `json:"branch"`
	// checkDefault: Branch is empty and the default branch will be used.
	checkDefault bool
}

var errBranchNotFound = errors.New("no such branch")

// readGithubSource reads the repository a service is about to be linked to
// and checks that src.Branch, or the default branch when that will be used,
// exists. Otherwise it answers: 404,
// 409 or 503 like the lists, and a missing branch through badBranch. The caller
// has checked access to the project. The GitHub account belongs to the
// workspace, so a member's role is needed there, not on the project alone. The
// installation must be of the project's workspace: one the user holds elsewhere would bring that workspace's
// repositories to people who have no access to them.
func (s *Server) readGithubSource(w http.ResponseWriter, r *http.Request, projectID string, src githubSource, badBranch func()) (github.Repo, bool) {
	if s.GitHub == nil {
		writeError(w, http.StatusNotFound, "github_not_configured")
		return github.Repo{}, false
	}
	project, err := s.Store.GetProjectFor(r.Context(), projectID, userID(r), store.RoleGuest)
	if err == nil && !project.WorkspaceRole.AtLeast(store.RoleMember) {
		err = store.ErrRoleForbidden
	}
	if s.refused(w, r, err, "github_installation_not_found") {
		return github.Repo{}, false
	}
	if ok, wait := s.githubLinkLimit.take(userID(r)); !ok {
		writeRetryAfter(w, wait)
		return github.Repo{}, false
	}
	if _, err := s.Store.InstallationForProject(r.Context(), projectID, src.InstallationID); s.refused(w, r, err, "github_installation_not_found") {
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
	branch := src.Branch
	if src.checkDefault {
		branch = repo.DefaultBranch
	}
	if gitsrc.ValidBranch(branch) != nil { // none to check; applySource refuses such a default
		return repo, nil
	}
	ok, err := app.HasBranch(ctx, tok, repo.FullName, branch)
	if err == nil && !ok {
		err = errBranchNotFound
	}
	return repo, err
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

// commitURL is the deployment's commit on GitHub, in the repository it was
// queued for (T4-5); nil without one or without a full SHA-1.
func commitURL(d store.Deployment) *string {
	sha := d.CommitSha
	if d.BuiltCommitSha != nil {
		sha = *d.BuiltCommitSha
	}
	if d.SourceRepo == nil || !commitShaRe.MatchString(sha) {
		return nil
	}
	name, ok := githubRepoName("https://github.com/" + *d.SourceRepo)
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

// serviceAnswers prepares services the caller may see. It reads their
// installations once, and only when one of the services is linked.
func (s *Server) serviceAnswers(r *http.Request, svcs ...store.Service) ([]serviceAnswer, error) {
	var linked []string
	for _, v := range svcs {
		if v.GithubInstallationID != nil {
			linked = append(linked, v.ID)
		}
	}
	var installations map[string]store.GithubInstallation
	if len(linked) > 0 {
		var err error
		if installations, err = s.Store.ServiceInstallations(r.Context(), linked); err != nil {
			return nil, err
		}
	}
	var unread []string // services read without naming the caller
	for _, v := range svcs {
		if v.Role == "" {
			unread = append(unread, v.ID)
		}
	}
	var roles map[string]store.Role
	if len(unread) > 0 {
		var err error
		if roles, err = s.Store.ServiceRoles(r.Context(), userID(r), unread); err != nil {
			return nil, err
		}
	}
	out := make([]serviceAnswer, 0, len(svcs))
	for _, v := range svcs {
		if v.Role == "" {
			v.Role = roles[v.ID]
		}
		a := serviceAnswer{Service: publicService(v)}
		if v.GithubRepoID != nil {
			a.Github = &serviceGithub{RepoID: *v.GithubRepoID}
			if v.RepoURL != nil {
				a.Github.FullName, _ = githubRepoName(*v.RepoURL)
			}
			if i, ok := installations[v.ID]; ok {
				a.Github.InstallationID, a.Github.AccountLogin = &i.InstallationID, &i.AccountLogin
				a.Github.Connected = i.SuspendedAt == nil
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
