package api

import (
	"context"
	"errors"
	"sync"
	"time"

	"infrapilot/internal/github"
)

const (
	githubListTTL  = time.Minute
	maxGithubLists = 200 // a repository list is at most 1,000 short rows
)

// githubCache holds, per installation, GitHub's token and for a minute the
// repository and branch lists read with it (T4-1). Lists are metadata only.
// Whoever reads a list has checked before that the installation is the
// caller's, so a cached one never outlives access.
type githubCache struct {
	*github.TokenCache
	mu    sync.Mutex
	lists map[listKey]*cachedRead
	now   func() time.Time
}

// listKey names a list: the installation's repositories (repoID 0), or one
// page of a repository's branches.
type listKey struct {
	installationID, repoID int64
	page                   int
}

// cachedRead is one read of a list; value and err are set before done closes.
type cachedRead struct {
	done    chan struct{}
	started time.Time
	expires time.Time // zero while the read runs
	value   any
	err     error
}

func newGithubCache(app *github.App) *githubCache {
	return &githubCache{TokenCache: github.NewTokenCache(app), lists: map[listKey]*cachedRead{}, now: time.Now}
}

// Invalidate drops the installation's token and lists, when its access may
// have changed (a webhook event, a connect or a disconnect). A read that is
// running serves the callers that already wait for it and is not kept.
func (c *githubCache) Invalidate(installationID int64) {
	c.TokenCache.Invalidate(installationID)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.lists {
		if k.installationID == installationID {
			delete(c.lists, k)
		}
	}
}

// dropLists drops the installation's finished lists, after GitHub refused its
// token. The read that found out goes on with a new one.
func (c *githubCache) dropLists(installationID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.lists {
		if k.installationID == installationID && !e.expires.IsZero() {
			delete(c.lists, k)
		}
	}
}

// makeRoom drops the expired lists and, at the limit, the oldest. c.mu is held.
func (c *githubCache) makeRoom() {
	var oldest listKey
	var at time.Time
	for k, e := range c.lists {
		if !e.expires.IsZero() && !c.now().Before(e.expires) {
			delete(c.lists, k)
		} else if at.IsZero() || e.started.Before(at) {
			oldest, at = k, e.started
		}
	}
	if len(c.lists) >= maxGithubLists {
		delete(c.lists, oldest)
	}
}

var errListRead = errors.New("github list: the read did not finish")

// cachedList returns the list, reading it with read when there is none.
// Callers that arrive during a read wait for it and share its result; it does
// not end with the client that started it. An error is not kept. Nobody may
// change the returned value.
func cachedList[T any](ctx context.Context, c *githubCache, key listKey, read func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	e := c.lists[key]
	if e == nil || !e.expires.IsZero() && !c.now().Before(e.expires) {
		c.makeRoom()
		e = &cachedRead{done: make(chan struct{}), started: c.now(), err: errListRead}
		c.lists[key] = e
		c.mu.Unlock()
		c.fill(key, e, func() (any, error) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), githubCallsTimeout)
			defer cancel()
			return read(ctx)
		})
	} else {
		c.mu.Unlock()
	}
	var zero T
	select {
	case <-e.done:
	case <-ctx.Done():
		return zero, ctx.Err()
	}
	if e.err != nil {
		return zero, e.err
	}
	return e.value.(T), nil
}

// fill runs the read and releases its callers, also when it panics.
func (c *githubCache) fill(key listKey, e *cachedRead, read func() (any, error)) {
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		e.expires = c.now().Add(githubListTTL)
		if e.err != nil && c.lists[key] == e {
			delete(c.lists, key)
		}
		close(e.done)
	}()
	e.value, e.err = read()
}
