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
// of a service shared on its own, or of that service after its set of member
// grants changed. It also runs the cap and both sweeps against real builders.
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
		name, release, err := p.Acquire(ctx, scope, nil)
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

	projectA := BuilderScope("project-a", "svc-1", nil)
	projectB := BuilderScope("project-b", "svc-3", nil)
	shared := BuilderScope("project-a", "svc-1", []string{"grant-1"})
	regranted := BuilderScope("project-a", "svc-1", []string{"grant-1", "grant-2"})
	revoked := BuilderScope("project-a", "svc-1", []string{"grant-2"})

	// Control: two services of one project share the project's builder, and
	// the second build reads the first one's cache mount.
	builderA, saw := build(projectA, "a-first")
	if saw != "CACHE_EMPTY" {
		t.Fatalf("first build of project A: %s", saw)
	}
	if again, saw := build(BuilderScope("project-a", "svc-2", nil), "a-second"); again != builderA || saw != "CACHE_SEEN=a-first" {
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
	if _, saw := build(BuilderScope("project-a", "svc-2", nil), "a-third"); saw != "CACHE_SEEN=a-second" {
		t.Fatalf("the sibling service: %s", saw)
	}
	if _, saw := build(shared, "shared-second"); saw != "CACHE_SEEN=shared-first" {
		t.Fatalf("the shared service's own cache: %s", saw)
	}
	if got := own(); len(got) != 3 || gauge != 3 {
		t.Fatalf("builders %q, gauge %d", got, gauge)
	}
	// A changed set of grants starts from an empty cache, and so does the
	// set after a person was removed.
	builderRegranted, saw := build(regranted, "regranted")
	if builderRegranted == builderShared || saw != "CACHE_EMPTY" {
		t.Fatalf("a changed grant set saw the old cache mount: %s", saw)
	}
	// The fifth builder: BUILDER_MAX is 4, so the longest idle one (project
	// B's) goes, with its state.
	builderB := p.Name(projectB)
	builderRevoked, saw := build(revoked, "revoked")
	if builderRevoked == builderRegranted || builderRevoked == builderShared || saw != "CACHE_EMPTY" {
		t.Fatalf("after a removed grant: %s", saw)
	}
	if got := own(); len(got) != 4 || gauge != 4 || strings.Contains(strings.Join(got, " "), builderB) || strings.Contains(leftovers(), builderB) {
		t.Fatalf("cap: builders %q, gauge %d, leftovers:\n%s", got, gauge, leftovers())
	}
	// Project B again: a new builder, nothing left of "b-first".
	if _, saw := build(projectB, "b-second"); saw != "CACHE_EMPTY" {
		t.Fatalf("a removed builder kept its state: %s", saw)
	}

	// Idle: a held builder stays, the others go with their containers and
	// volumes.
	held, release, err := p.Acquire(ctx, projectB, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.now = func() time.Time { return time.Now().Add(DefaultBuilderIdle + time.Minute) }
	p.SweepIdle(ctx)
	if got := own(); len(got) != 1 || got[0] != held || gauge != 1 {
		t.Fatalf("idle sweep: builders %q, gauge %d", got, gauge)
	}
	release()
	// Startup of a new worker on this stack: it knows none, so the one the
	// dead worker left is removed. Another stack's is not.
	foreign := BuilderName(itestBuilderPrefix, stack+"x", key, projectA)
	if ownBuilder(itestBuilderPrefix, stack, foreign) {
		t.Fatal("another stack's builder counts as own")
	}
	if err := newTestPool().SweepUnknown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := own(); len(got) != 0 || leftovers() != "" {
		t.Fatalf("startup sweep: builders %q, leftovers:\n%s", got, leftovers())
	}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(b []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(b)))
	return len(b), nil
}
