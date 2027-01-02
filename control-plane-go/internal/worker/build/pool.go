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
// the builder of its project, except a service with at least one
// service-level member grant: someone who may change only that service's
// build must not reach the other builds of the project, so it gets a builder
// of its own, keyed by the service and the ids of those grants. A changed set
// of people is a new scope (an empty cache), and a person removed leaves
// nothing behind for the next. Empty without a project or service id.
func BuilderScope(projectID, serviceID string, memberGrantIDs []string) string {
	if projectID == "" || serviceID == "" {
		return ""
	}
	if len(memberGrantIDs) == 0 {
		return "project\x00" + projectID
	}
	ids := slices.Clone(memberGrantIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	// Length-prefixed, so no id can be read as two others.
	var sb strings.Builder
	sb.WriteString("service\x00" + serviceID)
	for _, id := range ids {
		sb.WriteString("\x00" + strconv.Itoa(len(id)) + ":" + id)
	}
	return sb.String()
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
// most Max alive.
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
	changed  chan struct{} // closed whenever a builder is released or removed
}

type pooled struct {
	busy     int // builds holding it
	lastUsed time.Time
	removing bool
	create   sync.Mutex // one inspect/create at a time
}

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
// removes it. At the cap a new builder takes the place of the longest idle
// one; when every builder has a build running Acquire waits (onWait is called
// once) until one is free or ctx ends.
func (p *Pool) Acquire(ctx context.Context, scope string, onWait func()) (string, func(), error) {
	if scope == "" || p.Prefix == "" || p.Stack == "" || len(p.Key) == 0 {
		return "", nil, fmt.Errorf("builder pool without a scope, prefix, stack or key: %w", ErrWorkerMisconfigured)
	}
	name := p.Name(scope)
	waited := false
	for {
		p.mu.Lock()
		if p.builders == nil {
			p.builders = map[string]*pooled{}
			p.changed = make(chan struct{})
		}
		e := p.builders[name]
		if e == nil && len(p.builders) < p.max() {
			e = &pooled{}
			p.builders[name] = e
			p.signal()
		}
		if e != nil && !e.removing {
			e.busy++
			p.mu.Unlock()
			release := sync.OnceFunc(func() { p.release(e) })
			if err := p.ensure(ctx, name, e); err != nil {
				release()
				return "", nil, err
			}
			return name, release, nil
		}
		removed := false
		if e == nil {
			if victim := p.longestIdle(); victim != "" {
				p.builders[victim].removing = true
				p.mu.Unlock()
				removed = p.remove(ctx, victim, "cap")
				p.mu.Lock()
			}
		}
		ch := p.changed
		p.mu.Unlock()
		if removed {
			continue
		}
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

// longestIdle is the builder without a build that was used longest ago; the
// caller holds mu.
func (p *Pool) longestIdle() string {
	victim := ""
	for n, e := range p.builders {
		if e.busy > 0 || e.removing {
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

// SweepUnknown removes, with their state, the builders of this stack that the
// pool does not know: at startup, all of them (a worker that died left them;
// their caches would otherwise outlive BUILDER_IDLE and the cap). Builders of
// other stacks and the old global builder are never touched.
func (p *Pool) SweepUnknown(ctx context.Context) error {
	out, err := p.R.Run(ctx, "", "docker", "buildx", "ls")
	if err != nil {
		return err
	}
	for _, name := range builderNames(out) {
		if !ownBuilder(p.Prefix, p.Stack, name) {
			continue
		}
		p.mu.Lock()
		_, known := p.builders[name]
		p.mu.Unlock()
		if known {
			continue
		}
		if err := p.rm(ctx, name); err != nil {
			p.Log.Warn("removing leftover buildx builder failed", "name", name, "err", err)
			continue
		}
		p.Log.Info("removed buildx builder", "name", name, "reason", "leftover")
	}
	return nil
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
