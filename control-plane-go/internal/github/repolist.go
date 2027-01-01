package github

import (
	"context"
	"errors"
	"net/http"

	"golang.org/x/sync/errgroup"

	"infrapilot/internal/gitsrc"
)

// listConcurrency is how many pages of one list are read at a time.
const listConcurrency = 4

// AllRepos lists the repositories an installation token can read, in GitHub's
// order: the first page tells how many there are, and the others are read
// listConcurrency at a time. truncated is true when GitHub has more than the
// 10 pages read.
func (a *App) AllRepos(ctx context.Context, tok Token) (repos []Repo, truncated bool, err error) {
	first, err := a.reposPage(ctx, tok, 1)
	if err != nil {
		return nil, false, err
	}
	n := min((first.total+perPage-1)/perPage, maxPages)
	if first.next && n < 2 {
		n = maxPages // the total does not explain the next page; pages past the end are empty
	}
	pages := make([]reposPage, max(n, 1))
	pages[0] = first
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(listConcurrency)
	for i := 1; i < len(pages); i++ {
		g.Go(func() (err error) {
			pages[i], err = a.reposPage(gctx, tok, i+1)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, false, err
	}
	// A repository that moved to another page between two reads is kept once.
	seen := map[int64]bool{}
	for _, p := range pages {
		for _, r := range p.repos {
			if !seen[r.ID] {
				seen[r.ID] = true
				repos = append(repos, r)
			}
		}
	}
	return repos, len(pages) == maxPages && pages[maxPages-1].next || first.total > maxPages*perPage, nil
}

type reposPage struct {
	repos []Repo
	total int
	next  bool
}

func (a *App) reposPage(ctx context.Context, tok Token, page int) (reposPage, error) {
	var out struct {
		TotalCount   int            `json:"total_count"`
		Repositories []repoJSONBody `json:"repositories"`
	}
	next, err := a.listPage(ctx, "list repositories", "/installation/repositories", tok, page, maxListBytes, &out)
	p := reposPage{total: out.TotalCount, next: next, repos: make([]Repo, 0, len(out.Repositories))}
	for _, r := range out.Repositories {
		p.repos = append(p.repos, r.repo())
	}
	return p, err
}

// HasBranch reports whether owner/name has the branch. GitHub redirects the
// old name of a renamed branch to the new one, which does not count: a clone
// of the old name fails.
func (a *App) HasBranch(ctx context.Context, tok Token, fullName, branch string) (bool, error) {
	const op = "get branch"
	if !validFullName(fullName) {
		return false, errors.New(op + ": invalid repository name")
	}
	if gitsrc.ValidBranch(branch) != nil { // safe in a path as it is
		return false, errors.New(op + ": invalid branch name")
	}
	var out struct {
		Name string `json:"name"`
	}
	_, err := a.do(ctx, call{op: op, method: http.MethodGet, path: "/repos/" + fullName + "/branches/" + branch,
		want: http.StatusOK, token: tok.Value(), out: &out})
	var ae *AccessError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return false, nil
	}
	return err == nil && out.Name == branch, err
}
