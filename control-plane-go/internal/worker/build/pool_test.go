package build

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/runtime"
	"infrapilot/internal/testutil"
)

// testScope is the scope the fake-runner tests build in; testBuilder is its
// builder in newPool's pool.
const testScope = "project\x00p1"

// inPool gives b a pool on its own runner and the test scope, so a Spec
// without a BuilderScope builds on testBuilder.
func inPool(b Builder) Builder {
	b.Pool, b.testScope = newPool(b.R), testScope
	return b
}

func newPool(r runtime.Runner) *Pool {
	return &Pool{R: r, Prefix: "cp-builder", Stack: "st0123456789ab", Key: []byte("0123456789abcdef0123456789abcdef"),
		Memory: "2g", CPUs: 2, Log: slog.New(slog.DiscardHandler)}
}

var testBuilder = newPool(nil).Name(testScope)

func TestBuilderScope(t *testing.T) {
	project := BuilderScope("p1", "s1", 0)
	if project == "" || project != BuilderScope("p1", "s2", 0) {
		t.Fatal("services never shared on their own share the project's builder")
	}
	if project == BuilderScope("p2", "s1", 0) {
		t.Fatal("two projects share a builder")
	}
	own := BuilderScope("p1", "s1", 1)
	if own == "" || own == project || own != BuilderScope("p9", "s1", 1) {
		t.Fatalf("a service once shared is keyed by the service and its epoch: %q", own)
	}
	for what, other := range map[string]string{
		"sibling":          BuilderScope("p1", "s2", 1),
		"people changed":   BuilderScope("p1", "s1", 2),
		"changed again":    BuilderScope("p1", "s1", 12),
		"id with an epoch": BuilderScope("p1", "s1\x001", 2),
	} {
		if other == own || other == project || other == "" {
			t.Fatalf("%s: same scope", what)
		}
	}
	// No epoch brings a service back to its project, and no id passes for one.
	if BuilderScope("service\x00s1\x001", "x", 0) == own || BuilderScope("p", "project\x00p", 3) == BuilderScope("p", "x", 0) {
		t.Fatal("a project id passes for a service scope, or a service id for a project's")
	}
	if BuilderScope("", "s1", 0) != "" || BuilderScope("p1", "", 1) != "" || BuilderScope("p1", "s1", -1) != "" {
		t.Fatal("a scope without a project, a service or a valid epoch")
	}
}

func TestBuilderName(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	n := BuilderName("cp-builder", "stabc", key, "project\x00p1")
	rest, ok := strings.CutPrefix(n, "cp-builder-stabc-")
	if !ok || len(rest) != 16 || strings.Contains(n, "p1") {
		t.Fatalf("name %q", n)
	}
	if n != BuilderName("cp-builder", "stabc", key, "project\x00p1") {
		t.Fatal("not stable")
	}
	for what, other := range map[string]string{
		"scope": BuilderName("cp-builder", "stabc", key, "project\x00p2"),
		"stack": BuilderName("cp-builder", "stxyz", key, "project\x00p1"),
		"key":   BuilderName("cp-builder", "stabc", []byte("another key"), "project\x00p1"),
	} {
		if other == n {
			t.Fatalf("same name for another %s", what)
		}
	}
	for name, want := range map[string]bool{
		n: true, "cp-builder": false, "cp-builder-stxyz-0123456789abcdef": false,
		"cp-builder-stabc-0123456789abcde": false, "cp-builder-stabc-0123456789abcdeg": false,
		"cp-builder-stabc-0123456789ABCDEF": false, "x" + n: false,
	} {
		if ownBuilder("cp-builder", "stabc", name) != want {
			t.Fatalf("ownBuilder(%q) != %v", name, want)
		}
	}
}

func TestBuilderNames(t *testing.T) {
	ls := "NAME/NODE                 DRIVER/ENDPOINT     STATUS    BUILDKIT   PLATFORMS\n" +
		"cp-builder                docker-container\n" +
		" \\_ cp-builder0           \\_ desktop-linux   running   v0.29.0    linux/arm64\n" +
		"cp-builder-st1-aaaa*      docker-container\n" +
		"    cp-builder-st1-aaaa0  desktop-linux       inactive\n" +
		"default                   docker\n"
	if got := builderNames(ls); !slices.Equal(got, []string{"cp-builder", "cp-builder-st1-aaaa", "default"}) {
		t.Fatalf("names %q", got)
	}
}

// poolRunner is a fake docker that knows which builders exist.
type poolRunner struct {
	mu      sync.Mutex
	exists  map[string]bool
	created []string
	removed []string
	rmErr   error
	// What `docker ps -a` and `docker volume ls` list (the fake applies no
	// filter), and what `docker rm -f` and `docker volume rm` were given.
	containers, volumes     []string
	rmContainers, rmVolumes []string
}

func (f *poolRunner) runner() *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		name := c.Args[len(c.Args)-1]
		switch c.Args[0] {
		case "ps":
			return strings.Join(f.containers, "\n") + "\n", nil
		case "rm":
			f.rmContainers = append(f.rmContainers, name)
			return "", nil
		case "volume":
			if c.Args[1] == "ls" {
				return strings.Join(f.volumes, "\n") + "\n", nil
			}
			f.rmVolumes = append(f.rmVolumes, name)
			return "", nil
		}
		switch c.Args[1] {
		case "inspect":
			if !f.exists[name] {
				return "", errors.New("no builder \"" + name + "\" found")
			}
		case "create":
			name = c.Args[3]
			if f.exists[name] {
				return "", errors.New("existing instance for \"" + name + "\" but no append mode")
			}
			f.exists[name] = true
			f.created = append(f.created, name)
		case "rm":
			if f.rmErr != nil {
				return "", f.rmErr
			}
			if !f.exists[name] {
				return "", errors.New("no builder \"" + name + "\" found")
			}
			delete(f.exists, name)
			f.removed = append(f.removed, name)
		case "ls":
			out := "NAME/NODE DRIVER/ENDPOINT\n"
			for n := range f.exists {
				out += n + " docker-container\n \\_ " + n + "0 \\_ desktop-linux\n"
			}
			return out, nil
		}
		return "", nil
	}}
}

func TestPoolCreatesOnceAndCapsAtMax(t *testing.T) {
	f := &poolRunner{exists: map[string]bool{}}
	p := newPool(f.runner())
	p.Max = 2
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	var gauge []int
	p.Gauge = func(n int) { gauge = append(gauge, n) }
	ctx := context.Background()

	a, relA, err := p.Acquire(ctx, "ws-a", "project\x00a", nil)
	if err != nil {
		t.Fatal(err)
	}
	a2, relA2, err := p.Acquire(ctx, "ws-a", "project\x00a", nil)
	if err != nil || a2 != a || len(f.created) != 1 {
		t.Fatalf("second build of the scope: %q %v created %q", a2, err, f.created)
	}
	relA2()
	relA2() // giving back twice counts once
	now = now.Add(time.Minute)
	b, relB, err := p.Acquire(ctx, "ws-b", "project\x00b", nil)
	if err != nil || b == a {
		t.Fatalf("b %q %v", b, err)
	}
	relB()
	// At the cap with a busy and b idle: c takes b's place, never a's.
	now = now.Add(time.Minute)
	c, relC, err := p.Acquire(ctx, "ws-c", "project\x00c", nil)
	if err != nil || !slices.Equal(f.removed, []string{b}) || !f.exists[a] || !f.exists[c] {
		t.Fatalf("c %v removed %q", err, f.removed)
	}
	// All busy: d waits, and gets a builder once c is given back.
	waited := make(chan struct{})
	got := make(chan string)
	go func() {
		d, relD, err := p.Acquire(ctx, "ws-d", "project\x00d", func() { close(waited) })
		if err != nil {
			got <- err.Error()
			return
		}
		relD()
		got <- d
	}()
	<-waited
	select {
	case d := <-got:
		t.Fatalf("did not wait: %q", d)
	case <-time.After(50 * time.Millisecond):
	}
	relC()
	if d := <-got; !f.exists[d] || f.exists[c] || !f.exists[a] {
		t.Fatalf("d %q exists %v", d, f.exists)
	}
	relA()
	if last := gauge[len(gauge)-1]; last != 2 || slices.Max(gauge) != 2 {
		t.Fatalf("gauge %v", gauge)
	}
	// A cancelled wait ends with the context's error.
	_, relA, _ = p.Acquire(ctx, "ws-a", "project\x00a", nil)
	_, relD, _ := p.Acquire(ctx, "ws-d", "project\x00d", nil)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, _, err := p.Acquire(cctx, "ws-e", "project\x00e", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	relA()
	relD()
}

func TestPoolSweepIdle(t *testing.T) {
	f := &poolRunner{exists: map[string]bool{}}
	p := newPool(f.runner())
	p.Idle = 30 * time.Minute
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	ctx := context.Background()
	busy, relBusy, _ := p.Acquire(ctx, "ws-busy", "project\x00busy", nil)
	idle, relIdle, _ := p.Acquire(ctx, "ws-idle", "project\x00idle", nil)
	relIdle()
	now = now.Add(29 * time.Minute)
	p.SweepIdle(ctx)
	if len(f.removed) != 0 {
		t.Fatalf("removed early: %q", f.removed)
	}
	now = now.Add(2 * time.Hour)
	p.SweepIdle(ctx)
	if !slices.Equal(f.removed, []string{idle}) || !f.exists[busy] {
		t.Fatalf("removed %q (a builder with a build running is never removed)", f.removed)
	}
	// A failed removal keeps the builder known; it is tried again later.
	relBusy()
	f.rmErr = errors.New("docker is busy")
	now = now.Add(time.Hour)
	p.SweepIdle(ctx)
	f.rmErr = nil
	p.SweepIdle(ctx)
	if len(f.removed) != 1 {
		t.Fatalf("retried at once: %q", f.removed)
	}
	now = now.Add(time.Hour)
	p.SweepIdle(ctx)
	if !slices.Equal(f.removed, []string{idle, busy}) || len(f.exists) != 0 {
		t.Fatalf("removed %q", f.removed)
	}
}

// A restart keeps the caches: the builders of this stack that buildx lists
// are adopted (used "now", so they idle out and make room as usual), and only
// BuildKit containers and volumes of this stack that no listed builder owns
// are removed. The old global builder and other stacks are never touched.
func TestPoolAdopt(t *testing.T) {
	p := newPool(nil)
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	var gauge int
	p.Gauge = func(n int) { gauge = n }
	mine, orphan := p.Name("project\x00kept"), p.Name("project\x00lost")
	other := BuilderName("cp-builder", "stother000000", p.Key, "project\x00kept")
	f := &poolRunner{exists: map[string]bool{mine: true, other: true, "cp-builder": true, "default": true}}
	f.containers = []string{nodePrefix + mine + "0", nodePrefix + orphan + "0", nodePrefix + orphan + "12", nodePrefix + "cp-builder0",
		nodePrefix + other + "0", nodePrefix + orphan + "0x", nodePrefix + orphan, "x" + nodePrefix + orphan + "0", "cp-" + orphan}
	f.volumes = []string{nodePrefix + mine + "0_state", nodePrefix + orphan + "0_state", nodePrefix + "cp-builder0_state",
		nodePrefix + other + "0_state", nodePrefix + orphan + "0", nodePrefix + orphan + "0_statex", "cp-vol-" + orphan}
	p.R = f.runner()
	ctx := context.Background()
	if err := p.Adopt(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.removed) != 0 || len(f.created) != 0 {
		t.Fatalf("adoption removed %q, created %q", f.removed, f.created)
	}
	if want := []string{nodePrefix + orphan + "0", nodePrefix + orphan + "12"}; !slices.Equal(f.rmContainers, want) {
		t.Fatalf("containers removed %q, want %q", f.rmContainers, want)
	}
	if want := []string{nodePrefix + orphan + "0_state"}; !slices.Equal(f.rmVolumes, want) {
		t.Fatalf("volumes removed %q, want %q", f.rmVolumes, want)
	}
	if gauge != 1 {
		t.Fatalf("gauge %d: the adopted builder counts", gauge)
	}
	// A build of its scope takes it as it is.
	name, rel, err := p.Acquire(ctx, "ws-kept", "project\x00kept", nil)
	if err != nil || name != mine || len(f.created) != 0 {
		t.Fatalf("acquire adopted: %q, %v, created %q", name, err, f.created)
	}
	rel()
	// It idles out like any other.
	now = now.Add(DefaultBuilderIdle - time.Second)
	if p.SweepIdle(ctx); len(f.removed) != 0 {
		t.Fatalf("removed before idle: %q", f.removed)
	}
	now = now.Add(time.Second)
	if p.SweepIdle(ctx); !slices.Equal(f.removed, []string{mine}) {
		t.Fatalf("idle sweep removed %q", f.removed)
	}

	// One nobody asks for again idles out too, and makes room at the cap.
	q := newPool(nil)
	q.now, q.Max = func() time.Time { return now }, 1
	g := &poolRunner{exists: map[string]bool{mine: true}}
	q.R = g.runner()
	if err := q.Adopt(ctx); err != nil {
		t.Fatal(err)
	}
	if _, rel, err := q.Acquire(ctx, "ws-new", "project\x00new", nil); err != nil || !slices.Equal(g.removed, []string{mine}) {
		t.Fatalf("at the cap: %v, removed %q", err, g.removed)
	} else {
		rel()
	}
	fresh := newPool(nil)
	fresh.now = func() time.Time { return now }
	h := &poolRunner{exists: map[string]bool{mine: true}}
	fresh.R = h.runner()
	if err := fresh.Adopt(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(DefaultBuilderIdle)
	if fresh.SweepIdle(ctx); !slices.Equal(h.removed, []string{mine}) {
		t.Fatalf("an adopted builder nobody used: removed %q", h.removed)
	}
}

// acquiring starts an Acquire and returns channels for "it waits" and "it
// has the builder" (the release function).
func acquiring(t *testing.T, p *Pool, workspace, scope string) (waits <-chan struct{}, got <-chan func()) {
	t.Helper()
	w, g := make(chan struct{}), make(chan func(), 1)
	go func() {
		_, rel, err := p.Acquire(context.Background(), workspace, scope, func() { close(w) })
		if err != nil {
			t.Errorf("acquire %q: %v", scope, err)
			rel = func() {}
		}
		g <- rel
	}()
	return w, g
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out: %s", what)
		panic("unreachable")
	}
}

func still[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s", what)
	case <-time.After(100 * time.Millisecond):
	}
}

// One workspace holds at most max(1, BUILDER_MAX-1) builders: its long builds
// never take the last one, so another workspace's build gets a builder at
// once while the first workspace's further build waits for one of its own.
func TestPoolWorkspaceShare(t *testing.T) {
	f := &poolRunner{exists: map[string]bool{}}
	p := newPool(f.runner())
	p.Max = 4
	ctx := context.Background()
	var held []func()
	for _, scope := range []string{"project\x00a1", "project\x00a2", "project\x00a3"} {
		_, rel, err := p.Acquire(ctx, "ws-a", scope, nil)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, rel)
	}
	// A fourth build of the same workspace, of another scope: it waits,
	// though one builder of the four is free.
	aWaits, aGot := acquiring(t, p, "ws-a", "project\x00a4")
	recv(t, aWaits, "the workspace's fourth build does not wait")
	if len(f.created) != 3 {
		t.Fatalf("created %q", f.created)
	}
	// Another workspace, arriving later, is not held back by it.
	bName, bRel, err := p.Acquire(ctx, "ws-b", "project\x00b1", func() { t.Error("the other workspace's build waits") })
	if err != nil || !slices.Contains(f.created, bName) {
		t.Fatalf("other workspace: %q, %v", bName, err)
	}
	still(t, aGot, "the workspace took more than its share")
	// A build of a scope the workspace already has joins it without a new
	// builder.
	if n, rel, err := p.Acquire(ctx, "ws-a", "project\x00a1", func() { t.Error("joining waits") }); err != nil || n != p.Name("project\x00a1") {
		t.Fatalf("join: %q, %v", n, err)
	} else {
		rel()
	}
	// The other workspace's idle builder is not taken for it either.
	bRel()
	still(t, aGot, "the workspace took the other workspace's idle builder while at its share")
	// One of its own goes idle: the new builder takes its place.
	held[1]()
	recv(t, aGot, "the fourth build never got a builder")()
	if !slices.Equal(f.removed, []string{p.Name("project\x00a2")}) {
		t.Fatalf("removed %q, want the workspace's own idle builder", f.removed)
	}
	held[0]()
	held[2]()

	// With BUILDER_MAX=1 there is one builder for everyone, as before.
	one := newPool((&poolRunner{exists: map[string]bool{}}).runner())
	one.Max = 1
	if _, rel, err := one.Acquire(ctx, "ws-a", "project\x00a1", nil); err != nil {
		t.Fatal(err)
	} else {
		rel()
	}
	if _, rel, err := one.Acquire(ctx, "ws-a", "project\x00a2", func() { t.Error("waits for an idle builder") }); err != nil {
		t.Fatal(err)
	} else {
		rel()
	}
}

// A new builder takes the place of the requester's own longest idle builder
// first, and of the longest idle one of all only when it has none.
func TestPoolEvictsOwnIdleFirst(t *testing.T) {
	f := &poolRunner{exists: map[string]bool{}}
	p := newPool(f.runner())
	p.Max = 3
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	ctx := context.Background()
	use := func(workspace, scope string) {
		t.Helper()
		_, rel, err := p.Acquire(ctx, workspace, scope, func() { t.Errorf("%s waits", scope) })
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
		rel()
	}
	use("ws-b", "project\x00b1") // the longest idle of all
	use("ws-b", "project\x00b2")
	use("ws-a", "project\x00a1")
	use("ws-a", "project\x00a2")
	if !slices.Equal(f.removed, []string{p.Name("project\x00a1")}) {
		t.Fatalf("removed %q, want the requester's own idle builder, not the oldest of all", f.removed)
	}
	use("ws-c", "project\x00c1")
	if !slices.Equal(f.removed, []string{p.Name("project\x00a1"), p.Name("project\x00b1")}) {
		t.Fatalf("removed %q, want then the longest idle of all", f.removed)
	}
}

// Builds that wait for a builder get one in the order they came.
func TestPoolArrivalOrder(t *testing.T) {
	for round := range 25 {
		f := &poolRunner{exists: map[string]bool{}}
		p := newPool(f.runner())
		p.Max = 2
		ctx := context.Background()
		_, relA, err := p.Acquire(ctx, "ws-a", "project\x00a", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, relB, err := p.Acquire(ctx, "ws-b", "project\x00b", nil)
		if err != nil {
			t.Fatal(err)
		}
		// Three wait, each of its own workspace, in this order.
		var got []<-chan func()
		for _, ws := range []string{"c", "d", "e"} {
			waits, g := acquiring(t, p, "ws-"+ws, "project\x00"+ws)
			recv(t, waits, ws+" does not wait")
			got = append(got, g)
		}
		relB()
		relC := recv(t, got[0], "the first in line got no builder")
		still(t, got[1], "the second in line was served before its turn")
		still(t, got[2], "the third in line was served before its turn")
		relA()
		relD := recv(t, got[1], "the second in line got no builder")
		still(t, got[2], "the third in line was served before its turn")
		relC()
		recv(t, got[2], "the third in line got no builder")()
		relD()
		if t.Failed() {
			t.Fatalf("round %d", round)
		}
	}
}

// Two processes race to create one builder: the loser's create fails, and the
// inspect that follows finds the winner's.
func TestPoolCreateRace(t *testing.T) {
	var calls []string
	exists := false
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		calls = append(calls, c.Args[1])
		switch c.Args[1] {
		case "inspect":
			if !exists {
				return "", errors.New("no builder found")
			}
		case "create":
			exists = true // the other process created it meanwhile
			return "", errors.New("existing instance but no append mode")
		}
		return "", nil
	}}
	p := newPool(r)
	if _, rel, err := p.Acquire(context.Background(), "w", testScope, nil); err != nil {
		t.Fatal(err)
	} else {
		rel()
	}
	if !slices.Equal(calls, []string{"inspect", "create", "inspect"}) {
		t.Fatalf("calls %q", calls)
	}
	// A create that fails for good is the build's error, and the slot is
	// given back.
	exists = false
	r.Handle = func(c testutil.Call) (string, error) { return "", errors.New("docker: no such daemon") }
	if _, _, err := p.Acquire(context.Background(), "w", testScope, nil); err == nil {
		t.Fatal("no error")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.builders[testBuilder]; e == nil || e.busy != 0 {
		t.Fatalf("entry %+v", e)
	}
}

func TestPoolRefusesWithoutScope(t *testing.T) {
	p := newPool(&testutil.FakeRunner{})
	if _, _, err := p.Acquire(context.Background(), "w", "", nil); err == nil {
		t.Fatal("empty scope accepted")
	}
	p.Key = nil
	if _, _, err := p.Acquire(context.Background(), "w", testScope, nil); err == nil {
		t.Fatal("no key accepted")
	}
}
