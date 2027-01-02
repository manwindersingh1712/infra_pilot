package build

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"infrapilot/internal/runtime"
)

// Builders apart: everything built on one BuildKit builder shares Dockerfile
// cache mounts (default ids), the layer cache (secret-using steps included)
// and custom frontends. So no build runs on one global builder: each runs on
// the builder of its scope (BuilderScope), and the worker keeps only a few of
// them alive (Pool).

const (
	// DefaultBuilderIdle (BUILDER_IDLE) is how long an unused builder is kept.
	DefaultBuilderIdle = 30 * time.Minute
	// DefaultBuilderMax (BUILDER_MAX) is how many builders are alive at once.
	DefaultBuilderMax = 4

	builderNameHex   = 16
	builderRmTimeout = 2 * time.Minute
	builderWaitPoll  = time.Second
)

// BuilderScope names what a build may share its builder with. A build runs on
// the builder of its project, except a service that someone was ever given
// member access to on its own (a member grant on the service itself): whoever
// may change only that service's build must not reach the other builds of
// the project, so it gets a builder of its own, and keeps one for good. A
// viewer cannot change a build, so a service shared read-only stays with its
// project. A deployment queued, or
// settings left, by someone whose access ended meanwhile would otherwise run
// on the project's builder. epoch is the service's build epoch
// (store.BuildScope): 0 is the project; every change of the people who may
// change the service alone raises it, so a changed set of them is a new scope
// (an empty cache) and a person removed leaves nothing behind for the next. Empty without a project
// or service id.
func BuilderScope(projectID, serviceID string, epoch int) string {
	if projectID == "" || serviceID == "" || epoch < 0 {
		return ""
	}
	if epoch == 0 {
		return "project\x00" + projectID
	}
	// The epoch is digits only, so no service id can be read as another's.
	return "service\x00" + serviceID + "\x00" + strconv.Itoa(epoch)
}

// BuilderName is the buildx builder of a scope:
// <prefix>-<stack>-<16 hex of HMAC-SHA256(key, scope)>. The stack is the
// installation's cp.stack hash, so the dev, smoke and test stacks of one
// Docker host never share or remove each other's builders.
func BuilderName(prefix, stack string, key []byte, scope string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(scope))
	return builderPrefix(prefix, stack) + hex.EncodeToString(mac.Sum(nil))[:builderNameHex]
}

func builderPrefix(prefix, stack string) string { return prefix + "-" + stack + "-" }

// ownBuilder reports whether name is one BuilderName makes for this prefix
// and stack (never the old global builder, never another stack's).
func ownBuilder(prefix, stack, name string) bool {
	rest, ok := strings.CutPrefix(name, builderPrefix(prefix, stack))
	if !ok || len(rest) != builderNameHex {
		return false
	}
	for _, c := range rest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Pool owns the builders of one installation (one worker per stack): it
// creates them on first use, removes idle ones with their state and keeps at
// most Max alive, of which one workspace holds at most max(1, Max-1), so the
// builds of one workspace never keep every other workspace waiting.
type Pool struct {
	R      runtime.Runner
	Prefix string // BUILDER_NAME
	Stack  string // the cp.stack hash
	Key    []byte // secrets.DeriveKey(ENV_ENCRYPTION_KEY, "builder-name")
	Memory string // BuildKit container memory limit
	CPUs   int    // BuildKit container CPU limit
	Idle   time.Duration
	Max    int
	Log    *slog.Logger
	// Gauge receives the number of builders alive (cp_builders); nil: none.
	Gauge func(n int)

	now func() time.Time // tests

	mu       sync.Mutex
	builders map[string]*pooled
	waiters  []*waiter     // builds that need a builder made or claimed, in arrival order
	changed  chan struct{} // closed whenever a builder is released or removed, or a waiter left
}

type pooled struct {
	// workspace is the workspace whose builds use it; "" for one adopted at
	// startup that no build has asked for yet.
	workspace string
	busy      int // builds holding it
	lastUsed  time.Time
	removing  bool
	create    sync.Mutex // one inspect/create at a time
}

// waiter is a build that waits for a builder of its own to be made.
type waiter struct{ workspace, name string }

// What a build that asks for a builder can do now.
const (
	planWait   = iota // nothing yet
	planJoin          // its builder is there
	planClaim         // its builder was adopted at startup; take it for the workspace
	planCreate        // make it
	planEvict         // remove the victim first, then look again
)

func (p *Pool) idle() time.Duration {
	if p.Idle > 0 {
		return p.Idle
	}
	return DefaultBuilderIdle
}

func (p *Pool) max() int {
	if p.Max > 0 {
		return p.Max
	}
	return DefaultBuilderMax
}

// share is how many builders one workspace holds at most: one less than the
// cap, so another workspace's build always finds a builder to take or an
// idle one to replace.
func (p *Pool) share() int { return max(1, p.max()-1) }

func (p *Pool) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// signal wakes the waiters; the caller holds mu.
func (p *Pool) signal() {
	if p.changed != nil {
		close(p.changed)
	}
	p.changed = make(chan struct{})
	if p.Gauge != nil {
		p.Gauge(len(p.builders))
	}
}

// Name is the builder of scope.
func (p *Pool) Name(scope string) string { return BuilderName(p.Prefix, p.Stack, p.Key, scope) }

// Acquire returns the builder of scope, created when missing, and the
// function that gives it back. While the caller holds it the pool never
// removes it. workspace is the workspace the build belongs to. A builder that
// has to be made first takes the place of the workspace's own longest idle
// one when the workspace is at its share or the pool at its cap, else of the
// longest idle one of all; when none is idle Acquire waits (onWait is called
// once) until it can or ctx ends. Builds that wait are served in the order
// they came; one that cannot go yet (its workspace's builders are all busy)
// does not hold back those behind it.
func (p *Pool) Acquire(ctx context.Context, workspace, scope string, onWait func()) (string, func(), error) {
	if scope == "" || workspace == "" || p.Prefix == "" || p.Stack == "" || len(p.Key) == 0 {
		return "", nil, fmt.Errorf("builder pool without a scope, workspace, prefix, stack or key: %w", ErrWorkerMisconfigured)
	}
	name := p.Name(scope)
	var w *waiter
	defer func() {
		if w != nil {
			p.mu.Lock()
			p.leave(w)
			p.mu.Unlock()
		}
	}()
	waited := false
	for {
		p.mu.Lock()
		if p.builders == nil {
			p.builders = map[string]*pooled{}
		}
		if p.changed == nil {
			p.changed = make(chan struct{})
		}
		act, victim := p.plan(workspace, name)
		if act != planJoin {
			// It needs a builder of its own: those that came before go first.
			if w == nil {
				w = &waiter{workspace: workspace, name: name}
				p.waiters = append(p.waiters, w)
			}
			if p.earlierCanGo(w) {
				act = planWait
			}
		}
		switch act {
		case planJoin, planClaim, planCreate:
			e := p.builders[name]
			if e == nil {
				e = &pooled{}
				p.builders[name] = e
			}
			e.workspace = workspace
			e.busy++
			if w != nil {
				p.leave(w) // wakes those behind it and sets the gauge
				w = nil
			}
			p.mu.Unlock()
			release := sync.OnceFunc(func() { p.release(e) })
			if err := p.ensure(ctx, name, e); err != nil {
				release()
				return "", nil, err
			}
			return name, release, nil
		case planEvict:
			p.builders[victim].removing = true
			p.mu.Unlock()
			if p.remove(ctx, victim, "cap") {
				continue
			}
			p.mu.Lock()
		}
		ch := p.changed
		p.mu.Unlock()
		if !waited && onWait != nil {
			waited = true
			onWait()
		}
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-ch:
		case <-time.After(builderWaitPoll):
		}
	}
}

// plan says what a build of workspace that asks for the builder name can do
// now, and for planEvict which builder to remove; the caller holds mu.
func (p *Pool) plan(workspace, name string) (act int, victim string) {
	e := p.builders[name]
	if e != nil && e.removing {
		return planWait, ""
	}
	if e != nil && e.workspace != "" {
		return planJoin, "" // a scope belongs to one workspace: it is this one's
	}
	held := 0
	for n, b := range p.builders {
		if n != name && b.workspace == workspace {
			held++
		}
	}
	own := func(b *pooled) bool { return b.workspace == workspace }
	if held >= p.share() {
		// At its share: only in place of one of its own.
		if v := p.longestIdle(name, own); v != "" {
			return planEvict, v
		}
		return planWait, ""
	}
	if e != nil {
		return planClaim, ""
	}
	if len(p.builders) < p.max() {
		return planCreate, ""
	}
	if v := p.longestIdle(name, own); v != "" {
		return planEvict, v
	}
	if v := p.longestIdle(name, func(*pooled) bool { return true }); v != "" {
		return planEvict, v
	}
	return planWait, ""
}

// earlierCanGo reports whether a build that came before w could take or make
// room for its builder now; w then lets it go first. The caller holds mu.
func (p *Pool) earlierCanGo(w *waiter) bool {
	for _, q := range p.waiters {
		if q == w {
			return false
		}
		if act, _ := p.plan(q.workspace, q.name); act == planClaim || act == planCreate || act == planEvict {
			return true
		}
	}
	return false
}

// leave takes w out of the line and wakes those behind it; the caller holds
// mu.
func (p *Pool) leave(w *waiter) {
	for i, q := range p.waiters {
		if q == w {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			break
		}
	}
	p.signal()
}

// longestIdle is the builder, other than except, without a build that was
// used longest ago among those match accepts; the caller holds mu.
func (p *Pool) longestIdle(except string, match func(*pooled) bool) string {
	victim := ""
	for n, e := range p.builders {
		if n == except || e.busy > 0 || e.removing || !match(e) {
			continue
		}
		if victim == "" || e.lastUsed.Before(p.builders[victim].lastUsed) {
			victim = n
		}
	}
	return victim
}

func (p *Pool) release(e *pooled) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e.busy--
	e.lastUsed = p.clock()
	p.signal()
}

// ensure creates the builder when buildx does not know it. Two builds of one
// worker take turns; when another process won the race, or the builder's
// container is left from a lost buildx config, the failed create is followed
// by one more inspect.
func (p *Pool) ensure(ctx context.Context, name string, e *pooled) error {
	e.create.Lock()
	defer e.create.Unlock()
	if _, err := p.R.Run(ctx, "", "docker", "buildx", "inspect", name); err == nil {
		return nil
	}
	p.Log.Info("creating buildx builder", "name", name)
	_, err := p.R.Run(ctx, "", "docker", createBuilderArgs(name, p.Memory, p.CPUs)...)
	if err == nil {
		return nil
	}
	if _, ierr := p.R.Run(ctx, "", "docker", "buildx", "inspect", "--bootstrap", name); ierr == nil {
		return nil
	}
	return err
}

func createBuilderArgs(name, memory string, cpus int) []string {
	return []string{"buildx", "create", "--name", name, "--driver", "docker-container",
		"--driver-opt", "memory=" + memory,
		"--driver-opt", "cpu-period=100000",
		"--driver-opt", "cpu-quota=" + strconv.Itoa(cpus*100000),
		"--bootstrap"}
}

// remove deletes a builder the caller marked removing, with its state (the
// cache volume): disk is scarce, and a cold build after idle is accepted. It
// runs detached from the caller's cancel, so a cancelled build never leaves
// a half-removed builder. On failure the builder stays known and is tried
// again later.
func (p *Pool) remove(ctx context.Context, name, why string) bool {
	err := p.rm(ctx, name)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.Log.Warn("removing buildx builder failed", "name", name, "err", err)
		if e := p.builders[name]; e != nil {
			e.removing = false
			e.lastUsed = p.clock()
		}
		p.signal()
		return false
	}
	p.Log.Info("removed buildx builder", "name", name, "reason", why)
	delete(p.builders, name)
	p.signal()
	return true
}

func (p *Pool) rm(ctx context.Context, name string) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), builderRmTimeout)
	defer cancel()
	_, err := p.R.Run(rctx, "", "docker", "buildx", "rm", "-f", name)
	if err != nil && noSuchBuilder(err) {
		return nil
	}
	return err
}

func noSuchBuilder(err error) bool {
	text := err.Error()
	var ee *runtime.ExitError
	if errors.As(err, &ee) {
		text += " " + ee.Stderr
	}
	return strings.Contains(text, "no builder")
}

// SweepIdle removes the builders no build has used for Idle. Never one with
// a build running.
func (p *Pool) SweepIdle(ctx context.Context) {
	p.mu.Lock()
	var idle []string
	cut := p.clock().Add(-p.idle())
	for n, e := range p.builders {
		if e.busy == 0 && !e.removing && !e.lastUsed.After(cut) {
			e.removing = true
			idle = append(idle, n)
		}
	}
	p.mu.Unlock()
	for _, n := range idle {
		p.remove(ctx, n, "idle")
	}
}

// Adopt takes over, at startup, the builders of this stack that buildx knows:
// they keep their caches, count as used now and idle out or make room like
// any other (a restart must not throw every cache away, and a build that a
// dead worker left running on one is not cut off). What buildx no longer
// knows is removed: the BuildKit containers and state volumes named after a
// builder of this stack that is not listed (a lost buildx config, a removal
// that was interrupted), which no BUILDER_IDLE or BUILDER_MAX would ever
// reach. Builders, containers and volumes of other stacks and of the old
// global builder are never touched.
func (p *Pool) Adopt(ctx context.Context) error {
	out, err := p.R.Run(ctx, "", "docker", "buildx", "ls")
	if err != nil {
		return err
	}
	listed := map[string]bool{}
	p.mu.Lock()
	if p.builders == nil {
		p.builders = map[string]*pooled{}
	}
	for _, name := range builderNames(out) {
		if !ownBuilder(p.Prefix, p.Stack, name) {
			continue
		}
		listed[name] = true
		if p.builders[name] == nil {
			p.builders[name] = &pooled{lastUsed: p.clock()}
			p.Log.Info("adopted buildx builder", "name", name)
		}
	}
	p.signal()
	p.mu.Unlock()

	filter := "name=" + nodePrefix + builderPrefix(p.Prefix, p.Stack)
	var errs []error
	for _, kind := range []struct {
		what   string
		volume bool
		list   []string
		rm     []string
	}{
		{"container", false, []string{"ps", "-a", "--filter", filter, "--format", "{{.Names}}"}, []string{"rm", "-f"}},
		{"volume", true, []string{"volume", "ls", "--filter", filter, "--format", "{{.Name}}"}, []string{"volume", "rm"}},
	} {
		out, err := p.R.Run(ctx, "", "docker", kind.list...)
		if err != nil {
			errs = append(errs, fmt.Errorf("listing leftover builder %ss: %w", kind.what, err))
			continue
		}
		for _, name := range strings.Fields(out) {
			owner, ok := nodeOwner(p.Prefix, p.Stack, name, kind.volume)
			if !ok || listed[owner] {
				continue
			}
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), builderRmTimeout)
			_, err := p.R.Run(rctx, "", "docker", append(slices.Clone(kind.rm), name)...)
			cancel()
			if err != nil {
				p.Log.Warn("removing leftover builder "+kind.what+" failed", "name", name, "err", err)
				continue
			}
			p.Log.Info("removed leftover builder "+kind.what, "name", name)
		}
	}
	return errors.Join(errs...)
}

// nodePrefix starts the names buildx gives a docker-container builder's
// BuildKit container (<nodePrefix><builder><node index>) and its state
// volume (the same plus "_state").
const nodePrefix = "buildx_buildkit_"

// nodeOwner returns the builder of this prefix and stack that a BuildKit
// container or state volume name belongs to; false for any other name.
func nodeOwner(prefix, stack, name string, volume bool) (string, bool) {
	rest, ok := strings.CutPrefix(name, nodePrefix)
	if ok && volume {
		rest, ok = strings.CutSuffix(rest, "_state")
	}
	n := len(builderPrefix(prefix, stack)) + builderNameHex
	if !ok || len(rest) <= n || !ownBuilder(prefix, stack, rest[:n]) {
		return "", false
	}
	for _, c := range rest[n:] {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	return rest[:n], true
}

// builderNames reads the builder names from `docker buildx ls`: the first
// field of each line that is not indented (nodes are), without the "*" of
// the current one.
func builderNames(ls string) []string {
	var names []string
	for line := range strings.SplitSeq(ls, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "NAME/NODE") {
			continue
		}
		if f := strings.Fields(line); len(f) > 0 {
			names = append(names, strings.TrimSuffix(f[0], "*"))
		}
	}
	return names
}
