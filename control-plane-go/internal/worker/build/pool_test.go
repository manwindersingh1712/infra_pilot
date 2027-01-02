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
	project := BuilderScope("p1", "s1", nil)
	if project == "" || project != BuilderScope("p1", "s2", nil) || project != BuilderScope("p1", "s1", []string{}) {
		t.Fatal("services of one project without member grants share the project's scope")
	}
	if project == BuilderScope("p2", "s1", nil) {
		t.Fatal("two projects share a scope")
	}
	own := BuilderScope("p1", "s1", []string{"g2", "g1"})
	if own == project || own != BuilderScope("p1", "s1", []string{"g1", "g2", "g1"}) || own != BuilderScope("p9", "s1", []string{"g1", "g2"}) {
		t.Fatal("a service with member grants has its own scope, whatever the order of the grants")
	}
	for name, other := range map[string]string{
		"sibling":       BuilderScope("p1", "s2", []string{"g1", "g2"}),
		"grant removed": BuilderScope("p1", "s1", []string{"g1"}),
		"grant added":   BuilderScope("p1", "s1", []string{"g1", "g2", "g3"}),
		"grant swapped": BuilderScope("p1", "s1", []string{"g1", "g3"}),
		"joined ids":    BuilderScope("p1", "s1", []string{"g1\x002:g2"}),
	} {
		if other == own || other == project {
			t.Fatalf("%s: scope not its own", name)
		}
	}
	// A project id can never be read as a service scope.
	if BuilderScope("service\x00s1", "x", nil) == BuilderScope("p", "s1", nil) {
		t.Fatal("project scope collides")
	}
	if BuilderScope("", "s1", nil) != "" || BuilderScope("p1", "", []string{"g"}) != "" {
		t.Fatal("no scope without ids")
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
}

func (f *poolRunner) runner() *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		name := c.Args[len(c.Args)-1]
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

	a, relA, err := p.Acquire(ctx, "project\x00a", nil)
	if err != nil {
		t.Fatal(err)
	}
	a2, relA2, err := p.Acquire(ctx, "project\x00a", nil)
	if err != nil || a2 != a || len(f.created) != 1 {
		t.Fatalf("second build of the scope: %q %v created %q", a2, err, f.created)
	}
	relA2()
	relA2() // giving back twice counts once
	now = now.Add(time.Minute)
	b, relB, err := p.Acquire(ctx, "project\x00b", nil)
	if err != nil || b == a {
		t.Fatalf("b %q %v", b, err)
	}
	relB()
	// At the cap with a busy and b idle: c takes b's place, never a's.
	now = now.Add(time.Minute)
	c, relC, err := p.Acquire(ctx, "project\x00c", nil)
	if err != nil || !slices.Equal(f.removed, []string{b}) || !f.exists[a] || !f.exists[c] {
		t.Fatalf("c %v removed %q", err, f.removed)
	}
	// All busy: d waits, and gets a builder once c is given back.
	waited := make(chan struct{})
	got := make(chan string)
	go func() {
		d, relD, err := p.Acquire(ctx, "project\x00d", func() { close(waited) })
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
	_, relA, _ = p.Acquire(ctx, "project\x00a", nil)
	_, relD, _ := p.Acquire(ctx, "project\x00d", nil)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, _, err := p.Acquire(cctx, "project\x00e", nil); !errors.Is(err, context.DeadlineExceeded) {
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
	busy, relBusy, _ := p.Acquire(ctx, "project\x00busy", nil)
	idle, relIdle, _ := p.Acquire(ctx, "project\x00idle", nil)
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

func TestPoolSweepUnknown(t *testing.T) {
	p := newPool(nil)
	mine, known := p.Name("project\x00gone"), p.Name("project\x00live")
	other := BuilderName("cp-builder", "stother000000", p.Key, "project\x00gone")
	f := &poolRunner{exists: map[string]bool{mine: true, known: true, other: true, "cp-builder": true, "default": true}}
	p.R = f.runner()
	if _, rel, err := p.Acquire(context.Background(), "project\x00live", nil); err != nil {
		t.Fatal(err)
	} else {
		defer rel()
	}
	if err := p.SweepUnknown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.removed, []string{mine}) {
		t.Fatalf("removed %q: only this stack's unknown builders, never the old global one", f.removed)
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
	if _, rel, err := p.Acquire(context.Background(), testScope, nil); err != nil {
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
	if _, _, err := p.Acquire(context.Background(), testScope, nil); err == nil {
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
	if _, _, err := p.Acquire(context.Background(), "", nil); err == nil {
		t.Fatal("empty scope accepted")
	}
	p.Key = nil
	if _, _, err := p.Acquire(context.Background(), testScope, nil); err == nil {
		t.Fatal("no key accepted")
	}
}
