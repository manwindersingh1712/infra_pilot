package build

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

const testFrontend = "ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a"

// testCacheSecret is a 32-byte CacheKeySecret (0x01..0x20).
var testCacheSecret = func() []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = byte(i + 1)
	}
	return b
}()

// detectRunner clones the fixture repo (plus extra files), answers prepare
// from the golden files, and records the build argv and what the plan file
// held when buildx ran.
type detectRunner struct {
	*testutil.FakeRunner
	buildArgs []string
	buildDir  string
	plan      string
	// planSecrets stand for a railpack.json "secrets" list: the fake
	// prepare adds them to the plan's secrets (STAFF-1).
	planSecrets []string
	// buildErr, pushErr and ensureErr make the buildx build, docker push and
	// buildx inspect/create fail.
	buildErr, pushErr, ensureErr error
}

func newDetectRunner(t *testing.T, fixture, golden string, extra map[string]string) *detectRunner {
	d := &detectRunner{}
	d.FakeRunner = &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		switch {
		case c.Name == "git" && gitSub(c.Args) == "clone":
			dir := c.Args[len(c.Args)-1]
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return "", err
			}
			if fixture != "" {
				copyTree(t, filepath.Join("testdata", "repos", fixture), dir)
			}
			for name, body := range extra {
				p := filepath.Join(dir, name)
				_ = os.MkdirAll(filepath.Dir(p), 0o750)
				_ = os.WriteFile(p, []byte(body), 0o600)
			}
		case c.Name == "git" && gitSub(c.Args) == "rev-parse":
			return fakeSha, nil
		case isPrepare(c):
			copyPlan(t, golden, c.Args, d.planSecrets)
			copyGolden(t, "railpack-info-"+golden+".json", argAfter(c.Args, "--info-out"))
		case c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "build":
			d.buildArgs, d.buildDir = slices.Clone(c.Args), c.Dir
			if p := argAfter(c.Args, "-f"); p != "" {
				b, _ := os.ReadFile(p)
				d.plan = string(b)
			}
			return "", d.buildErr
		case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "push":
			return "", d.pushErr
		case c.Name == "docker" && len(c.Args) > 1 && (c.Args[1] == "inspect" || c.Args[1] == "create"):
			return "", d.ensureErr
		}
		return "", nil
	}}
	return d
}

func newRailpackBuilder(r *testutil.FakeRunner) Builder {
	b := newBuilder(r)
	b.RailpackBin, b.RailpackFrontend, b.CacheKeySecret = "railpack", testFrontend, testCacheSecret
	b.SecretsHashKey = testHashKey
	return b
}

func appSpec(t *testing.T, typ string) Spec {
	return Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "abc1234", ImageTag: "img:abc1234",
		WorkDir: filepath.Join(t.TempDir(), "w"), ServiceType: typ, ServiceID: "svc1", DeploymentID: "dep1"}
}

// Task 5: the Railpack argv: frontend from config, the plan as -f,
// cache-key=CacheKey(secret, serviceId) (CTO ruling 2026-12-30, SEC-1), no
// attestations, the root directory as the context.
func TestBuildAndPushRailpackArgv(t *testing.T) {
	r := newDetectRunner(t, "monorepo", "monorepo", nil)
	s := appSpec(t, store.TypeApp)
	s.Settings.RootDirectory = sp("apps/api")
	res, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	ctxDir := filepath.Join(s.WorkDir, "repo", "apps", "api")
	want := []string{"buildx", "build", "--builder", "cp-builder", "--progress", "plain", "--provenance=false", "--sbom=false",
		"--build-arg", "BUILDKIT_SYNTAX=" + testFrontend,
		"-f", filepath.Join(s.WorkDir, "detect", "railpack-plan.json"), "--build-arg", "cache-key=" + CacheKey(testCacheSecret, "svc1"),
		"--load", "-t", "img:abc1234", ctxDir}
	if !slices.Equal(r.buildArgs, want) {
		t.Fatalf("build argv:\n got %q\nwant %q", r.buildArgs, want)
	}
	if r.buildDir != "" || !strings.Contains(r.plan, `"startCommand"`) {
		t.Fatalf("dir %q, plan at build time %q", r.buildDir, r.plan)
	}
	prep := prepareCalls(r.FakeRunner)
	if len(prep) != 1 || !strings.HasPrefix(prep[0], "railpack prepare "+ctxDir+" ") {
		t.Fatalf("prepare: %q", prep)
	}
	if res.Detect.Builder != BuilderRailpack || !slices.Equal(res.Detect.Providers, []string{"node"}) {
		t.Fatalf("result %+v", res.Detect)
	}
	cmds := r.Commands()
	if cmds[len(cmds)-1] != "docker push img:abc1234" {
		t.Fatalf("last command %q", cmds[len(cmds)-1])
	}
	if _, err := os.Stat(s.WorkDir); !os.IsNotExist(err) {
		t.Fatal("work dir should be removed")
	}
}

// Task 5: the Dockerfile argv: -f <ContextDir>/<Dockerfile>, an absolute path,
// and the context dir. docker is app with builder dockerfile.
func TestBuildAndPushDockerfileArgv(t *testing.T) {
	cases := []struct {
		name, typ string
		settings  store.ServiceSettings
		extra     map[string]string
		ctx, file string
	}{
		{name: "app auto picks the Dockerfile", typ: store.TypeApp,
			extra: map[string]string{"Dockerfile": "FROM busybox:1.36\n"}, ctx: "", file: "Dockerfile"},
		{name: "docker type", typ: store.TypeDocker,
			extra: map[string]string{"Dockerfile": "FROM busybox:1.36\n"}, ctx: "", file: "Dockerfile"},
		{name: "root dir and dockerfile path", typ: store.TypeApp,
			settings: store.ServiceSettings{RootDirectory: sp("apps/api"), DockerfilePath: sp("docker/Dockerfile.prod")},
			extra:    map[string]string{"apps/api/docker/Dockerfile.prod": "FROM busybox:1.36\n"}, ctx: "apps/api", file: "docker/Dockerfile.prod"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newDetectRunner(t, "monorepo", "", tc.extra)
			s := appSpec(t, tc.typ)
			s.Settings = tc.settings
			res, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), s)
			if err != nil {
				t.Fatal(err)
			}
			ctxDir := filepath.Join(s.WorkDir, "repo", filepath.FromSlash(tc.ctx))
			want := []string{"buildx", "build", "--builder", "cp-builder", "--progress", "plain", "--provenance=false", "--sbom=false",
				"-f", filepath.Join(ctxDir, filepath.FromSlash(tc.file)), "--load", "-t", "img:abc1234", ctxDir}
			if !slices.Equal(r.buildArgs, want) {
				t.Fatalf("build argv:\n got %q\nwant %q", r.buildArgs, want)
			}
			if len(prepareCalls(r.FakeRunner)) != 0 {
				t.Fatal("prepare must not run for the Dockerfile builder")
			}
			if res.Detect.Builder != BuilderDockerfile || len(res.Detect.Providers) != 0 || res.Detect.Providers == nil {
				t.Fatalf("result %+v", res.Detect)
			}
		})
	}
}

// docker without a Dockerfile is a detect failure now, before any docker command.
func TestBuildAndPushDockerTypeNeedsADockerfile(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	_, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), appSpec(t, store.TypeDocker))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{"No Dockerfile found at Dockerfile. Add one to the repository, or change Dockerfile Path or the builder in Settings."}) {
		t.Fatalf("hints %q", df.Hints)
	}
	if ranDocker(r.FakeRunner) || len(prepareCalls(r.FakeRunner)) != 0 {
		t.Fatalf("commands ran:\n%s", strings.Join(r.Commands(), "\n"))
	}
}

// The repo config file wins over the docker type's dockerfile builder.
func TestBuildAndPushRepoConfigBuilderWinsForDocker(t *testing.T) {
	r := newDetectRunner(t, "express", "express", map[string]string{
		"Dockerfile": "FROM busybox:1.36\n", "railway.json": `{"build":{"builder":"RAILPACK"}}`})
	res, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), appSpec(t, store.TypeDocker))
	if err != nil {
		t.Fatal(err)
	}
	if res.Detect.Builder != BuilderRailpack || argAfter(r.buildArgs, "--build-arg") != "BUILDKIT_SYNTAX="+testFrontend {
		t.Fatalf("builder %q argv %q", res.Detect.Builder, r.buildArgs)
	}
}

// Legacy types keep the generated Dockerfile and today's argv; Detect never runs.
func TestBuildAndPushLegacyReactKeepsGeneratedDockerfile(t *testing.T) {
	r := newDetectRunner(t, "vite-spa", "vite-spa", nil)
	var dockerfile string
	h := r.Handle
	r.Handle = func(c testutil.Call) (string, error) {
		if c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "build" {
			b, _ := os.ReadFile(filepath.Join(c.Dir, "Dockerfile"))
			dockerfile = string(b)
		}
		return h(c)
	}
	s := appSpec(t, store.TypeReact)
	s.Settings.StartCommand = sp("echo never used")
	res, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"buildx", "build", "--builder", "cp-builder", "--progress", "plain", "--provenance=false", "--sbom=false", "--load", "-t", "img:abc1234", "."}; !slices.Equal(r.buildArgs, want) {
		t.Fatalf("argv %q", r.buildArgs)
	}
	if r.buildDir != filepath.Join(s.WorkDir, "repo") || !strings.Contains(dockerfile, "nginx:alpine") || strings.Contains(dockerfile, "never used") {
		t.Fatalf("dir %q dockerfile:\n%s", r.buildDir, dockerfile)
	}
	if len(prepareCalls(r.FakeRunner)) != 0 || res.Detect.Builder != "" {
		t.Fatalf("legacy build ran Detect: %+v", res.Detect)
	}
	if info, err := res.Detect.BuildInfo(); err != nil || info != nil {
		t.Fatalf("legacy build info %s, %v", info, err)
	}
}

func TestBuildAndPushRailpackNeedsTheFrontend(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	b := newRailpackBuilder(r.FakeRunner)
	b.RailpackFrontend = ""
	_, err := b.BuildAndPush(context.Background(), appSpec(t, store.TypeApp))
	if !errors.Is(err, ErrWorkerMisconfigured) {
		t.Fatalf("err = %v", err)
	}
	if r.buildArgs != nil {
		t.Fatal("buildx ran")
	}
}

// hangOnBuild blocks docker buildx build until its ctx ends, like a hung
// build, whichever method runs it (STAFF-3).
func hangOnBuild(r *testutil.FakeRunner) hookRunner {
	return hookRunner{inner: r, hook: func(ctx context.Context, name string, args []string) (bool, string, error) {
		if isBuildxArgs(name, args) {
			<-ctx.Done()
			return true, "", errors.New("docker buildx: signal: killed")
		}
		return false, "", nil
	}}
}

// BUILD_TIMEOUT applies to the Detect branch too.
func TestBuildAndPushRailpackBuildTimesOut(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	b := newRailpackBuilder(r.FakeRunner)
	b.R, b.BuildTimeout = hangOnBuild(r.FakeRunner), 50*time.Millisecond
	_, err := b.BuildAndPush(context.Background(), appSpec(t, store.TypeApp))
	if !errors.Is(err, ErrBuildTimeout) || !strings.Contains(err.Error(), "docker buildx build: timed out after 50ms") {
		t.Fatalf("err = %v", err)
	}
	if len(prepareCalls(r.FakeRunner)) != 1 {
		t.Fatal("the railpack path did not run")
	}
	if slices.ContainsFunc(r.Commands(), func(c string) bool { return strings.HasPrefix(c, "docker push") }) {
		t.Fatal("push ran after a build timeout")
	}
}

// Task 5 step 1: the build info holds no BuildEnv value and no worker path,
// even when Railpack's output does; the IDs reach Detect.
func TestBuildAndPushBuildInfoIsScrubbed(t *testing.T) {
	const sentinel = "SENTINEL-value-4f2a9c"
	r := newDetectRunner(t, "express", "express", nil)
	s := appSpec(t, store.TypeApp)
	h := r.Handle
	r.Handle = func(c testutil.Call) (string, error) {
		out, err := h(c)
		if isPrepare(c) {
			info := `{"success":true,"detectedProviders":["node"],"resolvedPackages":{"node":{"resolvedVersion":"22.1.0"}},` +
				`"logs":[{"level":"warn","msg":"read ` + s.WorkDir + `/repo/.env: ` + sentinel + `"}]}`
			_ = os.WriteFile(argAfter(c.Args, "--info-out"), []byte(info), 0o600)
		}
		return out, err
	}
	s.BuildEnv = map[string]string{"API_KEY": sentinel}
	res, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	info, err := res.Detect.BuildInfo()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(info), sentinel) || strings.Contains(string(info), s.WorkDir) || strings.Contains(string(info), "/w/") {
		t.Fatalf("build info leaks: %s", info)
	}
	var got DetectResult
	if err := json.Unmarshal(info, &got); err != nil || !slices.Contains(got.Hints, "read <repo>/.env: [redacted]") {
		t.Fatalf("build info: %s (%v)", info, err)
	}
	for _, c := range r.Commands() {
		if strings.Contains(c, sentinel) {
			t.Fatalf("argv holds a variable value: %s", c)
		}
	}
}

func TestBuildInfoCap(t *testing.T) {
	base := DetectResult{Builder: BuilderRailpack, Providers: []string{"node"}, Versions: map[string]string{"node": "22"},
		Hints: []string{"h"}, Ignored: []string{}, Warnings: []string{}}
	decode := func(t *testing.T, b []byte) DetectResult {
		t.Helper()
		if len(b) > MaxBuildInfoBytes {
			t.Fatalf("%d bytes", len(b))
		}
		var d DetectResult
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	t.Run("small is kept whole", func(t *testing.T) {
		b, err := base.BuildInfo()
		if err != nil {
			t.Fatal(err)
		}
		if d := decode(t, b); !slices.Equal(d.Hints, []string{"h"}) || d.Versions["node"] != "22" {
			t.Fatalf("%s", b)
		}
	})
	t.Run("hints dropped first", func(t *testing.T) {
		d := base
		d.Hints = []string{strings.Repeat("x", 70<<10)}
		b, _ := d.BuildInfo()
		got := decode(t, b)
		if !slices.Equal(got.Hints, []string{hintInfoHintsDropped}) || got.Versions["node"] != "22" || got.Builder != BuilderRailpack {
			t.Fatalf("%s", b)
		}
	})
	t.Run("then versions", func(t *testing.T) {
		d := base
		d.Hints = []string{strings.Repeat("x", 70<<10)}
		d.Versions = map[string]string{"node": strings.Repeat("9", 70<<10)}
		b, _ := d.BuildInfo()
		got := decode(t, b)
		if !slices.Equal(got.Hints, []string{hintInfoVersionsDropped}) || len(got.Versions) != 0 || !slices.Equal(got.Providers, []string{"node"}) {
			t.Fatalf("%.300s", b)
		}
	})
	t.Run("last resort keeps builder and providers", func(t *testing.T) {
		d := base
		d.StartCmd = strings.Repeat("y", 70<<10)
		b, _ := d.BuildInfo()
		got := decode(t, b)
		if !slices.Equal(got.Hints, []string{hintInfoTrimmed}) || got.StartCmd != "" || !slices.Equal(got.Providers, []string{"node"}) {
			t.Fatalf("%.300s", b)
		}
	})
}

// CTO ruling 2026-12-30 (SEC-1): the cache key is the first 128 bits of
// HMAC-SHA256(secret, serviceID) in hex, pinned by a known-answer value.
func TestCacheKey(t *testing.T) {
	const want = "94bd047a71a0ddbee664ef8555131e24" // cross-checked with Python hmac
	if got := CacheKey(testCacheSecret, "cmy97kadg000d0l3nl1mu5hx3"); got != want {
		t.Fatalf("CacheKey = %s, want %s", got, want)
	}
	re := regexp.MustCompile(`^[0-9a-f]{32}$`)
	a, b := CacheKey(testCacheSecret, "svc-a"), CacheKey(testCacheSecret, "svc-b")
	other := bytes.Repeat([]byte{9}, 32)
	if !re.MatchString(a) || !re.MatchString(b) || a == b {
		t.Fatalf("a %s b %s", a, b)
	}
	if CacheKey(testCacheSecret, "svc-a") != a {
		t.Fatal("same service and secret must give the same key")
	}
	if CacheKey(other, "svc-a") == a {
		t.Fatal("a different secret must give a different key")
	}
}

// The plain service ID appears in no argv element but the image tag.
func TestBuildAndPushRailpackArgvHidesTheServiceID(t *testing.T) {
	const id = "cmy97kadg000d0l3nl1mu5hx3"
	keys := map[string]bool{}
	for _, svc := range []string{id, "cmy97kadg000d0l3nl1mu5zzz"} {
		r := newDetectRunner(t, "express", "express", nil)
		s := appSpec(t, store.TypeApp)
		s.ServiceID, s.ImageTag = svc, "reg/"+svc+":abc1234"
		if _, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		var key string
		for i, a := range r.buildArgs {
			if strings.HasPrefix(a, "cache-key=") {
				key = strings.TrimPrefix(a, "cache-key=")
			}
			if strings.Contains(a, svc) && a != s.ImageTag {
				t.Fatalf("argv[%d] %q holds the service ID", i, a)
			}
		}
		if key != CacheKey(testCacheSecret, svc) {
			t.Fatalf("cache-key %q", key)
		}
		keys[key] = true
	}
	if len(keys) != 2 {
		t.Fatal("two services must get two keys")
	}
}

// Fail closed: without a 32-byte secret or a service ID the Railpack path
// refuses before buildx (an empty ID would give every build one prefix).
func TestBuildAndPushRailpackCacheKeyFailsClosed(t *testing.T) {
	cases := map[string]func(*Builder, *Spec){
		"nil secret":       func(b *Builder, _ *Spec) { b.CacheKeySecret = nil },
		"short secret":     func(b *Builder, _ *Spec) { b.CacheKeySecret = make([]byte, 16) },
		"long secret":      func(b *Builder, _ *Spec) { b.CacheKeySecret = make([]byte, 33) },
		"empty service ID": func(_ *Builder, s *Spec) { s.ServiceID = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := newDetectRunner(t, "express", "express", nil)
			b := newRailpackBuilder(r.FakeRunner)
			s := appSpec(t, store.TypeApp)
			mutate(&b, &s)
			_, err := b.BuildAndPush(context.Background(), s)
			if !errors.Is(err, ErrWorkerMisconfigured) {
				t.Fatalf("err = %v", err)
			}
			if slices.ContainsFunc(r.Commands(), func(c string) bool { return strings.HasPrefix(c, "docker buildx build") }) {
				t.Fatal("buildx ran")
			}
		})
	}
}

// The Dockerfile path passes no cache-key and needs no secret.
func TestBuildAndPushDockerfileNeedsNoCacheSecret(t *testing.T) {
	r := newDetectRunner(t, "express", "", map[string]string{"Dockerfile": "FROM busybox:1.36\n"})
	b := newRailpackBuilder(r.FakeRunner)
	b.CacheKeySecret = nil
	if _, err := b.BuildAndPush(context.Background(), appSpec(t, store.TypeApp)); err != nil {
		t.Fatal(err)
	}
	for _, a := range r.buildArgs {
		if strings.Contains(a, "cache-key") {
			t.Fatalf("argv %q", r.buildArgs)
		}
	}
}

// The worker log of a Railpack build holds neither the secret nor the key.
func TestBuildAndPushLogsNoCacheKey(t *testing.T) {
	var logs bytes.Buffer
	r := newDetectRunner(t, "express", "express", nil)
	b := newRailpackBuilder(r.FakeRunner)
	b.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := appSpec(t, store.TypeApp)
	if _, err := b.BuildAndPush(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	key := CacheKey(testCacheSecret, s.ServiceID)
	if logs.Len() == 0 || strings.Contains(logs.String(), key) || strings.Contains(logs.String(), hex.EncodeToString(testCacheSecret)) {
		t.Fatalf("logs: %s", logs.String())
	}
}

// SEC-3: buildInfo's `effective` holds the owner's own commands raw (owner
// only; commands are not secrets, Task 2 STAFF-7), while the fields Detect
// takes from Railpack's output (startCommand, hints, ...) are scrubbed. A
// variable value the owner pasted into a dashboard command therefore shows
// in effective.settings and as [redacted] in startCommand.
func TestBuildInfoEffectiveIsRawOtherFieldsScrubbed(t *testing.T) {
	const sentinel = "SENTINEL-cmd-value-71c0"
	cmd := "node index.js --token " + sentinel
	r := newDetectRunner(t, "express", "express", nil)
	h := r.Handle
	r.Handle = func(c testutil.Call) (string, error) {
		out, err := h(c)
		if isPrepare(c) {
			// Like the real CLI: the plan's start command is RAILPACK_START_CMD.
			plan := `{"deploy":{"startCommand":"` + strings.TrimPrefix(argAfter(c.Args, "--env"), "RAILPACK_START_CMD=") + `"}}`
			_ = os.WriteFile(argAfter(c.Args, "--plan-out"), []byte(plan), 0o600)
		}
		return out, err
	}
	s := appSpec(t, store.TypeApp)
	s.Settings.StartCommand = sp(cmd)
	s.BuildEnv = map[string]string{"TOKEN": sentinel}
	res, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	info, err := res.Detect.BuildInfo()
	if err != nil {
		t.Fatal(err)
	}
	var got DetectResult
	if err := json.Unmarshal(info, &got); err != nil {
		t.Fatal(err)
	}
	if got.Effective.Settings.StartCommand == nil || *got.Effective.Settings.StartCommand != cmd {
		t.Fatalf("effective startCommand %v, want the raw command", got.Effective.Settings.StartCommand)
	}
	if got.StartCmd != "node index.js --token [redacted]" {
		t.Fatalf("startCommand %q, want it scrubbed", got.StartCmd)
	}
	for _, h := range got.Hints {
		if strings.Contains(h, sentinel) {
			t.Fatalf("hint %q", h)
		}
	}
}
