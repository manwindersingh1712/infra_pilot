package build

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/runtime"
)

// itestBuilderPrefix names the throwaway builders of this test; never
// BUILDER_NAME's default, so the dev stack's builder is out of reach.
const itestBuilderPrefix = "cp-itest-builder"

// cacheProbeDockerfile has the cache mount most Dockerfiles have: no id, a
// common target. The step says what the mount held and leaves its own mark.
const cacheProbeDockerfile = `FROM busybox:1.36
ARG RUN_ID
RUN --mount=type=cache,target=/root/.npm sh -c 'if [ -f /root/.npm/mark ]; then echo "CACHE_SEEN=$(cat /root/.npm/mark)"; else echo CACHE_EMPTY; fi; echo "$RUN_ID" > /root/.npm/mark'
`

// cacheSeen matches the step's output line ("#6 0.070 CACHE_EMPTY"), never
// the echoed command.
var cacheSeen = regexp.MustCompile(`(?m)^#\d+ [\d.]+ (CACHE_(?:EMPTY|SEEN=[a-z0-9-]+))$`)

// TestBuildersApartRealBuildx is the proof with real buildx and BuildKit:
// what one build leaves in a Dockerfile cache mount is visible to the next
// build of the same scope (the control) and to no build of another project,
// of a service shared on its own, or of that service after the people it is
// shared with changed. A service that was shared and no longer is keeps a
// builder of its own: it does not see the project's cache mount, and the
// project does not see its. It also runs the cap, the idle sweep and a
// restart (adoption, and the removal of what no builder owns) against real
// builders.
func TestBuildersApartRealBuildx(t *testing.T) {
	if testing.Short() {
		t.Skip("needs docker buildx")
	}
	r := runtime.ExecRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	if _, err := r.Run(ctx, "", "docker", "buildx", "version"); err != nil {
		t.Skipf("docker buildx not available: %v", err)
	}
	// The builders' buildx records live in a directory of this test, so the
	// operator's own builder list is never written.
	t.Setenv("BUILDX_CONFIG", t.TempDir())
	rnd := make([]byte, 6)
	if _, err := rand.Read(rnd); err != nil {
		t.Fatal(err)
	}
	stack := "st" + hex.EncodeToString(rnd)
	key := bytes.Repeat([]byte{7}, 32)
	newTestPool := func() *Pool {
		return &Pool{R: r, Prefix: itestBuilderPrefix, Stack: stack, Key: key, Memory: "1g", CPUs: 1, Max: 4,
			Log: slog.New(slog.NewTextHandler(testWriter{t}, nil))}
	}
	p := newTestPool()
	var gauge int
	p.Gauge = func(n int) { gauge = n }
	own := func() []string { // this stack's builders that buildx knows
		t.Helper()
		out, err := r.Run(context.WithoutCancel(ctx), "", "docker", "buildx", "ls")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, n := range builderNames(out) {
			if ownBuilder(itestBuilderPrefix, stack, n) {
				names = append(names, n)
			}
		}
		return names
	}
	leftovers := func() string { // containers and state volumes of this stack
		t.Helper()
		c, err := r.Run(context.WithoutCancel(ctx), "", "docker", "ps", "-a", "--format", "{{.Names}}", "--filter", "name=buildx_buildkit_"+builderPrefix(itestBuilderPrefix, stack))
		if err != nil {
			t.Fatal(err)
		}
		v, err := r.Run(context.WithoutCancel(ctx), "", "docker", "volume", "ls", "-q", "--filter", "name=buildx_buildkit_"+builderPrefix(itestBuilderPrefix, stack))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(c + v)
	}
	t.Cleanup(func() {
		for _, n := range own() {
			if err := p.rm(context.Background(), n); err != nil {
				t.Errorf("cleanup of %s: %v", n, err)
			}
		}
		if left := leftovers(); left != "" {
			t.Errorf("left behind:\n%s", left)
		}
	})

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(cacheProbeDockerfile), 0o600); err != nil {
		t.Fatal(err)
	}
	// build runs one build the way BuildAndPush does (the pool's builder of
	// the scope, held for the build, the builder's own argv prefix) and
	// returns what the cache mount held.
	build := func(scope, runID string) (builder, saw string) {
		t.Helper()
		name, release, err := p.Acquire(ctx, workspaceOf(scope), scope, nil)
		if err != nil {
			t.Fatalf("%s: %v", runID, err)
		}
		defer release()
		b := Builder{Name: name}
		var out bytes.Buffer
		args := append(b.buildPrefix(), "--build-arg", "RUN_ID="+runID, "-f", filepath.Join(dir, "Dockerfile"), dir)
		if err := r.RunStream(ctx, "", nil, &out, "docker", args...); err != nil {
			t.Fatalf("%s: %v\n%s", runID, err, out.String())
		}
		m := cacheSeen.FindStringSubmatch(out.String())
		if m == nil {
			t.Fatalf("%s: the probe step printed nothing:\n%s", runID, out.String())
		}
		t.Logf("build %-16s on %s: %s", runID, name, m[1])
		return name, m[1]
	}

	projectA := BuilderScope("project-a", "svc-1", 0)
	projectB := BuilderScope("project-b", "svc-3", 0)
	sibling := BuilderScope("project-a", "svc-2", 0)
	shared := BuilderScope("project-a", "svc-1", 1)    // svc-1 after its first grant
	regranted := BuilderScope("project-a", "svc-1", 2) // a second person
	unshared := BuilderScope("project-a", "svc-1", 4)  // both removed: nobody has a grant on it now

	// Control: two services of one project share the project's builder, and
	// the second build reads the first one's cache mount.
	builderA, saw := build(projectA, "a-first")
	if saw != "CACHE_EMPTY" {
		t.Fatalf("first build of project A: %s", saw)
	}
	if again, saw := build(sibling, "a-second"); again != builderA || saw != "CACHE_SEEN=a-first" {
		t.Fatalf("control failed: the probe cannot see a shared cache mount (%s on %s)", saw, again)
	}
	// Another project.
	if other, saw := build(projectB, "b-first"); other == builderA || saw != "CACHE_EMPTY" {
		t.Fatalf("project B saw project A's cache mount: %s on %s", saw, other)
	}
	// A service of project A with a member grant of its own.
	builderShared, saw := build(shared, "shared-first")
	if builderShared == builderA || saw != "CACHE_EMPTY" {
		t.Fatalf("the shared service saw its project's cache mount: %s", saw)
	}
	// Its sibling (the project's builder) sees the project's cache, never
	// what the shared service's build left.
	if _, saw := build(sibling, "a-third"); saw != "CACHE_SEEN=a-second" {
		t.Fatalf("the sibling service: %s", saw)
	}
	if _, saw := build(shared, "shared-second"); saw != "CACHE_SEEN=shared-first" {
		t.Fatalf("the shared service's own cache: %s", saw)
	}
	if got := own(); len(got) != 3 || gauge != 3 {
		t.Fatalf("builders %q, gauge %d", got, gauge)
	}
	// A changed set of people starts from an empty cache.
	builderRegranted, saw := build(regranted, "regranted")
	if builderRegranted == builderShared || saw != "CACHE_EMPTY" {
		t.Fatalf("a changed set of people saw the old cache mount: %s", saw)
	}
	// Everyone's access to the service ended. Its next build (a deployment
	// one of them queued, or the settings they left) still runs on a builder
	// of its own: it sees neither the project's cache mount nor what the
	// service's earlier builds left. It is the fifth builder: BUILDER_MAX is
	// 4, so the longest idle one (project B's) goes, with its state.
	builderB := p.Name(projectB)
	builderUnshared, saw := build(unshared, "unshared-first")
	if builderUnshared == builderA || builderUnshared == builderRegranted || builderUnshared == builderShared || saw != "CACHE_EMPTY" {
		t.Fatalf("the service that is no longer shared: %s on %s (the project's builder is %s)", saw, builderUnshared, builderA)
	}
	if got := own(); len(got) != 4 || gauge != 4 || strings.Contains(strings.Join(got, " "), builderB) || strings.Contains(leftovers(), builderB) {
		t.Fatalf("cap: builders %q, gauge %d, leftovers:\n%s", got, gauge, leftovers())
	}
	// And the project does not see what that build left in the cache mount.
	if again, saw := build(sibling, "a-fourth"); again != builderA || saw != "CACHE_SEEN=a-third" {
		t.Fatalf("the project after the unshared service's build: %s on %s", saw, again)
	}
	if again, saw := build(unshared, "unshared-second"); again != builderUnshared || saw != "CACHE_SEEN=unshared-first" {
		t.Fatalf("the unshared service's own cache: %s on %s", saw, again)
	}
	// Project B again: a new builder, nothing left of "b-first".
	if _, saw := build(projectB, "b-second"); saw != "CACHE_EMPTY" {
		t.Fatalf("a removed builder kept its state: %s", saw)
	}

	// Idle: a held builder stays, the others go with their containers and
	// volumes.
	held, release, err := p.Acquire(ctx, workspaceOf(projectB), projectB, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.now = func() time.Time { return time.Now().Add(DefaultBuilderIdle + time.Minute) }
	p.SweepIdle(ctx)
	if got := own(); len(got) != 1 || got[0] != held || gauge != 1 {
		t.Fatalf("idle sweep: builders %q, gauge %d", got, gauge)
	}
	release()
	// A worker restarts on this stack: it adopts the builder the old one
	// left, with its cache. Another stack's is not its own.
	foreign := BuilderName(itestBuilderPrefix, stack+"x", key, projectA)
	if ownBuilder(itestBuilderPrefix, stack, foreign) {
		t.Fatal("another stack's builder counts as own")
	}
	p = newTestPool()
	p.Gauge = func(n int) { gauge = n }
	if err := p.Adopt(ctx); err != nil {
		t.Fatal(err)
	}
	if got := own(); len(got) != 1 || got[0] != held || gauge != 1 {
		t.Fatalf("adoption: builders %q, gauge %d", got, gauge)
	}
	if again, saw := build(projectB, "b-third"); again != held || saw != "CACHE_SEEN=b-second" {
		t.Fatalf("the adopted builder lost its cache: %s on %s", saw, again)
	}
	// It idles out like any other.
	p.now = func() time.Time { return time.Now().Add(DefaultBuilderIdle + time.Minute) }
	p.SweepIdle(ctx)
	if got := own(); len(got) != 0 || gauge != 0 || leftovers() != "" {
		t.Fatalf("idle sweep of the adopted builder: builders %q, leftovers:\n%s", got, leftovers())
	}
	// A builder buildx forgot (its record is gone, its BuildKit container
	// and state volume are not) is nobody's: the next start removes both,
	// and leaves a listed builder's alone.
	p.now = nil
	kept, _ := build(projectA, "kept")
	lost, _ := build(projectB, "lost")
	if _, err := r.Run(ctx, "", "docker", "buildx", "rm", "--keep-daemon", "--keep-state", lost); err != nil {
		t.Fatal(err)
	}
	if left := leftovers(); !strings.Contains(left, nodePrefix+lost+"0") || !strings.Contains(left, nodePrefix+lost+"0_state") {
		t.Fatalf("the test did not leave a container and a volume behind:\n%s", left)
	}
	p = newTestPool()
	if err := p.Adopt(ctx); err != nil {
		t.Fatal(err)
	}
	if left := leftovers(); strings.Contains(left, lost) || !strings.Contains(left, nodePrefix+kept+"0") || !strings.Contains(left, nodePrefix+kept+"0_state") {
		t.Fatalf("after the restart:\n%s", left)
	}
	if got := own(); len(got) != 1 || got[0] != kept {
		t.Fatalf("after the restart: builders %q", got)
	}
}

// workspaceOf gives each scope of the test a workspace of its own: the share
// of one workspace is not what this test is about.
func workspaceOf(scope string) string { return "ws-" + scope }

type testWriter struct{ t *testing.T }

func (w testWriter) Write(b []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(b)))
	return len(b), nil
}
