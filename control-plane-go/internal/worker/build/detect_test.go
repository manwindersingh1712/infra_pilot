package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
	"infrapilot/internal/testutil"
)

// exitError is what runtime.ExecRunner returns for a failed command: Detect
// reads Code and Stderr through errors.As (STAFF-12), never the message.
func exitError(code int, stderr string) error {
	return runtime.NewExitError(code, stderr, fmt.Sprintf("railpack prepare: exit status %d: %s", code, stderr))
}

// argAfter returns the argument that follows flag in args.
func argAfter(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// copyGolden copies testdata/<name> to dst when the golden file exists (a
// failed prepare writes no plan).
func copyGolden(t *testing.T, name, dst string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// copyPlan is copyGolden for the plan file, plus what railpack 0.46.2 does
// with the environment (Task 6 STAFF-1): every `--env NAME[=value]` name
// (FromEnvs' `[A-Za-z0-9_+-]*` prefix) and every railpack.json "secrets"
// entry (extra) becomes a top-level plan secret.
func copyPlan(t *testing.T, golden string, args, extra []string) {
	t.Helper()
	dst := argAfter(args, "--plan-out")
	copyGolden(t, "railpack-plan-"+golden+".json", dst)
	data, err := os.ReadFile(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var plan map[string]any
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	secrets := slices.Clone(extra)
	nameRe := regexp.MustCompile(`^[A-Za-z0-9_+\-]*`)
	for i, a := range args {
		if a == "--env" && i+1 < len(args) {
			secrets = append(secrets, nameRe.FindString(args[i+1]))
		}
	}
	if len(secrets) == 0 {
		return
	}
	slices.Sort(secrets)
	plan["secrets"] = slices.Compact(secrets)
	out, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func isPrepare(c testutil.Call) bool {
	return filepath.Base(c.Name) == "railpack" && len(c.Args) > 0 && c.Args[0] == "prepare"
}

// fakePrepare answers `railpack prepare` like the real CLI did for the golden
// fixture: it writes the captured plan/info files to --plan-out/--info-out
// and returns ret.
func fakePrepare(t *testing.T, golden string, ret error) *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if isPrepare(c) {
			copyPlan(t, golden, c.Args, nil)
			copyGolden(t, "railpack-info-"+golden+".json", argAfter(c.Args, "--info-out"))
		}
		return "", ret
	}}
}

func prepareCalls(r *testutil.FakeRunner) []string {
	var out []string
	for _, c := range r.Commands() {
		if strings.HasPrefix(c, "railpack prepare") {
			out = append(out, c)
		}
	}
	return out
}

func newDetectBuilder(r *testutil.FakeRunner) Builder {
	return inPool(Builder{R: r, Name: "cp-builder", RailpackBin: "railpack", Log: slog.New(slog.DiscardHandler), Resolver: publicResolver})
}

// copyTree copies a fixture repo into a temp dir, so tests can add files and
// symlinks without touching testdata.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// detectEnv is a fixture repo copied to <tmp>/repo plus a work dir
// <tmp>/work, the layout Task 5's BuildAndPush uses.
type detectEnv struct {
	repo, work string
}

func newDetectEnv(t *testing.T, fixture string) detectEnv {
	t.Helper()
	base := t.TempDir()
	e := detectEnv{repo: filepath.Join(base, "repo"), work: filepath.Join(base, "work")}
	if err := os.MkdirAll(e.repo, 0o750); err != nil {
		t.Fatal(err)
	}
	if fixture != "" {
		copyTree(t, filepath.Join("testdata", "repos", fixture), e.repo)
	}
	return e
}

func (e detectEnv) write(t *testing.T, name, content string) {
	t.Helper()
	p := filepath.Join(e.repo, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e detectEnv) link(t *testing.T, target, name string) {
	t.Helper()
	p := filepath.Join(e.repo, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

func (e detectEnv) input(dash store.ServiceSettings) DetectInput {
	return DetectInput{RepoDir: e.repo, WorkDir: e.work, Dashboard: dash}
}

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

func detectFailed(t *testing.T, err error) *ErrDetectFailed {
	t.Helper()
	var df *ErrDetectFailed
	if !errors.As(err, &df) {
		t.Fatalf("want ErrDetectFailed, got %v", err)
	}
	return df
}

func TestDetectBuilderChoice(t *testing.T) {
	const dockerfile = "FROM busybox:1.36\n"
	cases := []struct {
		name     string
		fixture  string
		files    map[string]string
		dash     store.ServiceSettings
		builder  string
		docker   string // DetectResult.Dockerfile
		origin   string // Effective.Origin["builder"]
		prepared bool
	}{
		{name: "auto with Dockerfile", fixture: "dockerfile", builder: "dockerfile", docker: "Dockerfile", origin: "default"},
		{name: "auto without Dockerfile", fixture: "express", builder: "railpack", origin: "default", prepared: true},
		{name: "railpack wins over a Dockerfile", fixture: "express", files: map[string]string{"Dockerfile": dockerfile},
			dash: store.ServiceSettings{Builder: sp("railpack")}, builder: "railpack", origin: "dashboard", prepared: true},
		{name: "repo railway.json DOCKERFILE overrides dashboard railpack", fixture: "express",
			files: map[string]string{"Dockerfile": dockerfile, "railway.json": `{"build":{"builder":"DOCKERFILE"}}`},
			dash:  store.ServiceSettings{Builder: sp("railpack")}, builder: "dockerfile", docker: "Dockerfile", origin: "railway.json"},
		{name: "dockerfilePath", fixture: "express", files: map[string]string{"docker/Dockerfile.prod": dockerfile},
			dash:    store.ServiceSettings{Builder: sp("dockerfile"), DockerfilePath: sp("./docker//Dockerfile.prod")},
			builder: "dockerfile", docker: "docker/Dockerfile.prod", origin: "dashboard"},
		{name: "auto with a dockerfilePath present", fixture: "express", files: map[string]string{"build/Dockerfile": dockerfile},
			dash: store.ServiceSettings{DockerfilePath: sp("build/Dockerfile")}, builder: "dockerfile", docker: "build/Dockerfile", origin: "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newDetectEnv(t, tc.fixture)
			for name, body := range tc.files {
				e.write(t, name, body)
			}
			r := fakePrepare(t, "express", nil)
			res, err := newDetectBuilder(r).Detect(context.Background(), e.input(tc.dash))
			if err != nil {
				t.Fatal(err)
			}
			if res.Builder != tc.builder || res.Dockerfile != tc.docker {
				t.Fatalf("builder %q dockerfile %q, want %q %q", res.Builder, res.Dockerfile, tc.builder, tc.docker)
			}
			if got := res.Effective.Origin["builder"]; got != tc.origin {
				t.Errorf("origin of builder = %q, want %q", got, tc.origin)
			}
			if res.ContextDir != e.repo {
				t.Errorf("ContextDir = %q, want %q", res.ContextDir, e.repo)
			}
			if got := len(prepareCalls(r)) > 0; got != tc.prepared {
				t.Errorf("prepare called = %v, want %v", got, tc.prepared)
			}
			if tc.builder == "dockerfile" && (res.PlanPath != "" || len(res.Providers) != 0) {
				t.Errorf("dockerfile builder has railpack output: %+v", res)
			}
		})
	}
}

func TestDetectDockerfileBuilderNeedsTheFile(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		dash       store.ServiceSettings
		setup      func(e detectEnv)
	}{
		{name: "missing", want: "No Dockerfile found at Dockerfile. Add one to the repository, or change Dockerfile Path or the builder in Settings.",
			dash: store.ServiceSettings{Builder: sp("dockerfile")}},
		{name: "missing path", want: "No Dockerfile found at ops/Dockerfile. Add one to the repository, or change Dockerfile Path or the builder in Settings.",
			dash: store.ServiceSettings{Builder: sp("dockerfile"), DockerfilePath: sp("ops/Dockerfile")}},
		{name: "a directory", want: "Dockerfile is not a regular file (symlinks are not followed)",
			dash:  store.ServiceSettings{Builder: sp("dockerfile")},
			setup: func(e detectEnv) { _ = os.MkdirAll(filepath.Join(e.repo, "Dockerfile"), 0o750) }},
		{name: "a symlink", want: "Dockerfile is not a regular file (symlinks are not followed)",
			dash:  store.ServiceSettings{Builder: sp("dockerfile")},
			setup: func(e detectEnv) { _ = os.Symlink("package.json", filepath.Join(e.repo, "Dockerfile")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDetectEnv(t, "express")
			if tc.setup != nil {
				tc.setup(e)
			}
			r := fakePrepare(t, "express", nil)
			_, err := newDetectBuilder(r).Detect(context.Background(), e.input(tc.dash))
			df := detectFailed(t, err)
			if !slices.Equal(df.Hints, []string{tc.want}) {
				t.Fatalf("hints = %q", df.Hints)
			}
			if len(prepareCalls(r)) != 0 {
				t.Fatal("prepare must not run")
			}
		})
	}
}

func TestDetectRootDirectory(t *testing.T) {
	for _, root := range []string{"apps/api", "./apps/api/", "apps//api"} {
		t.Run(root, func(t *testing.T) {
			e := newDetectEnv(t, "monorepo")
			r := fakePrepare(t, "monorepo", nil)
			res, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{RootDirectory: sp(root)}))
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(e.repo, "apps", "api")
			if res.ContextDir != want {
				t.Fatalf("ContextDir = %q, want %q", res.ContextDir, want)
			}
			calls := prepareCalls(r)
			if len(calls) != 1 || !strings.HasPrefix(calls[0], "railpack prepare "+want+" ") {
				t.Fatalf("prepare calls = %q", calls)
			}
			if res.Effective.Settings.RootDirectory == nil || *res.Effective.Settings.RootDirectory != "apps/api" {
				t.Fatalf("effective rootDirectory = %v", res.Effective.Settings.RootDirectory)
			}
		})
	}
}

// The repo config file is read from the root directory, as on Railway.
func TestDetectRepoConfigFromRootDirectory(t *testing.T) {
	e := newDetectEnv(t, "monorepo")
	e.write(t, "railway.json", `{"deploy":{"startCommand":"node root.js"}}`)
	e.write(t, "apps/api/railway.json", `{"deploy":{"startCommand":"node api.js"}}`)
	r := fakePrepare(t, "monorepo", nil)
	res, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{RootDirectory: sp("apps/api")}))
	if err != nil {
		t.Fatal(err)
	}
	if res.ConfigFile != "railway.json" || res.Effective.Origin["startCommand"] != "railway.json" ||
		*res.Effective.Settings.StartCommand != "node api.js" {
		t.Fatalf("config %q effective %+v", res.ConfigFile, res.Effective)
	}
}

func TestDetectInvalidRootDirectory(t *testing.T) {
	cases := []struct {
		name  string
		root  string
		setup func(e detectEnv)
	}{
		{name: "parent", root: "../x"},
		{name: "absolute", root: "/etc"},
		{name: "symlink out of the repo", root: "apps/evil", setup: func(e detectEnv) { _ = os.Symlink("/", filepath.Join(e.repo, "apps", "evil")) }},
		{name: "missing", root: "apps/nope"},
		{name: "a file", root: "apps/api/package.json"},
		{name: "dot-dot inside the repo", root: "apps/../apps/api"},
		{name: "300 bytes", root: strings.Repeat("a", 300)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newDetectEnv(t, "monorepo")
			if tc.setup != nil {
				tc.setup(e)
			}
			r := fakePrepare(t, "monorepo", nil)
			_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{RootDirectory: sp(tc.root)}))
			if !errors.Is(err, ErrInvalidRoot) || !errors.Is(err, gitsrc.ErrInvalid) {
				t.Fatalf("want ErrInvalidRoot, got %v", err)
			}
			// STAFF-5: typed, with a reason and never the path.
			var ire *InvalidRootError
			if !errors.As(err, &ire) || ire.Reason == "" || strings.Contains(ire.Reason, tc.root) {
				t.Fatalf("want an *InvalidRootError with a reason, got %#v", err)
			}
			if strings.Contains(err.Error(), tc.root) || strings.Contains(err.Error(), e.repo) {
				t.Fatalf("error echoes the path: %v", err)
			}
			if len(prepareCalls(r)) != 0 {
				t.Fatal("prepare must not run")
			}
		})
	}
}

// STAFF-1/STAFF-3: a rootDirectory that Validate refuses is refused before the
// repo is opened. The repo dir does not exist here, so reaching OpenRoot
// would give an open error instead of ErrInvalidRoot.
func TestDetectValidatesRootDirectoryBeforeOpeningTheRepo(t *testing.T) {
	for _, root := range []string{"a/../b", strings.Repeat("a", 300), "../x", "/etc"} {
		base := t.TempDir()
		in := DetectInput{RepoDir: filepath.Join(base, "missing"), WorkDir: filepath.Join(base, "work"),
			Dashboard: store.ServiceSettings{RootDirectory: sp(root)}}
		_, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), in)
		if !errors.Is(err, ErrInvalidRoot) {
			t.Fatalf("%q: want ErrInvalidRoot, got %v", root, err)
		}
	}
	// A valid root on a missing repo is an open error, not ErrInvalidRoot.
	base := t.TempDir()
	in := DetectInput{RepoDir: filepath.Join(base, "missing"), WorkDir: filepath.Join(base, "work")}
	_, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), in)
	if err == nil || errors.Is(err, ErrInvalidRoot) {
		t.Fatalf("missing repo: %v", err)
	}
}

func TestDetectInvalidDashboardField(t *testing.T) {
	e := newDetectEnv(t, "express")
	r := fakePrepare(t, "express", nil)
	_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{HealthcheckPath: sp("health")}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{"healthcheckPath: must start with / (set in Settings)"}) {
		t.Fatalf("hints = %q", df.Hints)
	}
	if len(prepareCalls(r)) != 0 {
		t.Fatal("prepare must not run")
	}
}

// Task 2 Security note: the merged settings are validated before use. Merge
// of valid inputs is valid today, so the mapping is pinned on the helper.
func TestValidateEffective(t *testing.T) {
	eff := svcconfig.Effective{Settings: store.ServiceSettings{HealthcheckTimeout: ip(900)}}
	df := detectFailed(t, validateEffective(eff))
	if !slices.Equal(df.Hints, []string{"healthcheckTimeout: must be between 1 and 600 seconds (set in Settings)"}) {
		t.Fatalf("hints = %q", df.Hints)
	}
	if err := validateEffective(svcconfig.Merge(store.ServiceSettings{}, svcconfig.RepoConfig{})); err != nil {
		t.Fatal(err)
	}
}

func TestDetectSymlinkGuard(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		links [][2]string // target, name
	}{
		{name: "absolute target", links: [][2]string{{"/etc/hostname", ".nvmrc"}}},
		{name: "relative escape", links: [][2]string{{"../../x", "a"}}},
		{name: "chain", links: [][2]string{{"b", "a"}, {"../..", "b"}}},
		{name: "nested escape", links: [][2]string{{"../../y", "sub/x"}}},
		{name: "just outside", links: [][2]string{{"..", "up"}}},
		{name: "absolute into the repo", links: [][2]string{{"/", "root"}}},
		// SEC-1/VER-1: every link below is lexically inside the repo on its
		// own; resolving a link component first takes the path outside.
		{name: "self link climbs out", links: [][2]string{{".", "s"}, {"s/s/../../victim/.nvmrc", ".nvmrc"}}},
		{name: "shallow link climbs out", links: [][2]string{{"../../..", "a/b/c/s"}, {"a/b/c/s/../outside", "Procfile"}}},
		{name: "deep self link to /etc", links: [][2]string{{".", "s"},
			{"s/s/s/s/s/s/s/s/s/s/s/s/s/s/s/s/s/s/s/s/../../../../../../../../../../../../../../../../../../../../etc/hostname", "x"}}},
		{name: "through a dir link", files: []string{"sub/deep/.keep"}, links: [][2]string{{"sub/deep", "d"}, {"d/../../../y", "x"}}},
		{name: "dangling but outside", links: [][2]string{{".", "s"}, {"s/s/../../no-such-file-anywhere", "x"}}},
		{name: "loop", links: [][2]string{{"l2", "l1"}, {"l1", "l2"}}},
		// Task 4 round 2 SEC-R2-1: a dangling link with a ".." element would
		// escape once a directory appears in the clone (no-such-dir/../..
		// stays inside only while no-such-dir is missing).
		{name: "dangling nested with dotdot elements", links: [][2]string{{"../no-such-dir/../missing", "sub/x"}}},
		{name: "dangling with a dotdot element inside", links: [][2]string{{"no-such-dir/../missing", "x"}}},
	}
	for _, builder := range []string{"railpack", "dockerfile"} {
		for _, tc := range cases {
			t.Run(builder+"/"+tc.name, func(t *testing.T) {
				e := newDetectEnv(t, "express")
				e.write(t, "Dockerfile", "FROM busybox:1.36\n")
				// Targets the escaping links reach, next to the repo.
				parent := filepath.Dir(e.repo)
				_ = os.MkdirAll(filepath.Join(parent, "victim"), 0o750)
				_ = os.WriteFile(filepath.Join(parent, "victim", ".nvmrc"), []byte("22.99.0-SECRET\n"), 0o600)
				_ = os.WriteFile(filepath.Join(parent, "outside"), []byte("web: node SECRET\n"), 0o600)
				for _, f := range tc.files {
					e.write(t, f, "")
				}
				for _, l := range tc.links {
					e.link(t, l[0], l[1])
				}
				r := fakePrepare(t, "express", nil)
				_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{Builder: sp(builder)}))
				if !errors.Is(err, ErrSymlinkEscape) || !errors.Is(err, gitsrc.ErrInvalid) || errors.Is(err, ErrInvalidRoot) {
					t.Fatalf("want ErrSymlinkEscape, got %v", err)
				}
				if err.Error() != "invalid build source: symlink points outside the repository" {
					t.Fatalf("message = %q", err.Error())
				}
				if len(prepareCalls(r)) != 0 {
					t.Fatal("prepare must not run")
				}
			})
		}
	}
}

func TestDetectInRepoSymlinksAreFine(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "README.md", "hi\n")
	e.link(t, "./README.md", "docs")
	e.link(t, "../README.md", "sub/readme")
	e.link(t, "sub", "alias")
	e.link(t, "missing-but-inside", "dangling")
	e.link(t, "sub/missing-but-inside", "dangling-in-sub")
	e.link(t, "..foo/missing", "dangling-dotdot-prefix") // "..foo" is not a ".." element
	e.link(t, ".", "self")
	e.link(t, "self/self/README.md", "readme-via-self")
	e.link(t, "sub/../README.md", "readme-via-dotdot")
	r := fakePrepare(t, "express", nil)
	if _, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{})); err != nil {
		t.Fatal(err)
	}
	if len(prepareCalls(r)) != 1 {
		t.Fatal("prepare should run")
	}
}

func TestDetectRailpackJSON(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "railpack.json", `{"deploy":{"startCommand":"node x.js"}}`)
	res, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), e.input(store.ServiceSettings{}))
	if err != nil {
		t.Fatal(err)
	}
	if res.RailpackConfig != "railpack.json" || !slices.Contains(res.Hints, hintRailpackConfig) {
		t.Fatalf("railpackConfig %q hints %q", res.RailpackConfig, res.Hints)
	}

	e = newDetectEnv(t, "express")
	e.write(t, "other.json", `{}`)
	e.link(t, "other.json", "railpack.json")
	r := fakePrepare(t, "express", nil)
	_, err = newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{"railpack.json must be a regular file"}) {
		t.Fatalf("hints = %q", df.Hints)
	}
	if len(prepareCalls(r)) != 0 {
		t.Fatal("prepare must not run")
	}
}

func TestDetectParsesRailpackOutput(t *testing.T) {
	e := newDetectEnv(t, "express")
	res, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), e.input(store.ServiceSettings{}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Builder != "railpack" || !slices.Equal(res.Providers, []string{"node"}) || res.Versions["node"] != "26.15.0" {
		t.Fatalf("result %+v", res)
	}
	if res.StartCmd != "npm run start" || res.InstallCmd != "mkdir -p /app/node_modules/.cache && npm install" || res.BuildCmd != "" {
		t.Fatalf("commands install %q build %q start %q", res.InstallCmd, res.BuildCmd, res.StartCmd)
	}
	if res.PlanPath != filepath.Join(e.work, "railpack-plan.json") {
		t.Fatalf("PlanPath = %q", res.PlanPath)
	}
	if _, err := os.Stat(res.PlanPath); err != nil {
		t.Fatalf("plan file: %v", err)
	}
	if len(res.Hints) != 0 {
		t.Fatalf("hints = %q", res.Hints)
	}
}

func TestDetectNoStartCommand(t *testing.T) {
	e := newDetectEnv(t, "no-start")
	_, err := newDetectBuilder(fakePrepare(t, "no-start", nil)).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{hintNoStart}) {
		t.Fatalf("hints = %q", df.Hints)
	}
}

func TestDetectNothingDetected(t *testing.T) {
	e := newDetectEnv(t, "empty")
	_, err := newDetectBuilder(fakePrepare(t, "empty", exitError(1, ""))).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{hintNoDetect}) {
		t.Fatalf("hints = %q", df.Hints)
	}
}

func TestDetectExitOneReadsTheInfoFile(t *testing.T) {
	e := newDetectEnv(t, "bad-version")
	_, err := newDetectBuilder(fakePrepare(t, "bad-version", exitError(1, "boom"))).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{"Requested node 99.1.0 is not available; set a supported version."}) {
		t.Fatalf("hints = %q", df.Hints)
	}
}

func TestDetectExitOneWithoutInfoFile(t *testing.T) {
	e := newDetectEnv(t, "express")
	r := &testutil.FakeRunner{Handle: func(testutil.Call) (string, error) {
		return "", exitError(1, "FATA error creating app: something broke\nin "+e.repo+"/package.json")
	}}
	_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if len(df.Hints) != 1 || !strings.Contains(df.Hints[0], "<repo>/package.json") || strings.Contains(df.Hints[0], e.repo) {
		t.Fatalf("hints = %q", df.Hints)
	}
	// Task 7 ruling 2: prepare's stderr is raw (never shown in summary mode).
	if h := df.Tagged(); !h[0].Raw {
		t.Fatalf("stderr tail not raw: %+v", h)
	}
}

func TestDetectExit75IsRetryable(t *testing.T) {
	e := newDetectEnv(t, "express")
	_, err := newDetectBuilder(fakePrepare(t, "express", exitError(75, "mise download failed"))).Detect(context.Background(), e.input(store.ServiceSettings{}))
	var df *ErrDetectFailed
	if err == nil || errors.As(err, &df) || errors.Is(err, gitsrc.ErrInvalid) {
		t.Fatalf("want a plain retryable error, got %v", err)
	}
	if !strings.Contains(err.Error(), "transient") {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestDetectOtherExitCodeIsRetryable(t *testing.T) {
	e := newDetectEnv(t, "express")
	_, err := newDetectBuilder(fakePrepare(t, "express", exitError(2, "panic"))).Detect(context.Background(), e.input(store.ServiceSettings{}))
	var df *ErrDetectFailed
	if err == nil || errors.As(err, &df) {
		t.Fatalf("want a plain error, got %v", err)
	}
}

func TestDetectPrepareTimeout(t *testing.T) {
	e := newDetectEnv(t, "express")
	r := &testutil.FakeRunner{Handle: func(testutil.Call) (string, error) {
		time.Sleep(20 * time.Millisecond)
		return "", errors.New("signal: killed")
	}}
	b := newDetectBuilder(r)
	b.PrepareTimeout = time.Millisecond
	_, err := b.Detect(context.Background(), e.input(store.ServiceSettings{}))
	var df *ErrDetectFailed
	if err == nil || errors.As(err, &df) || err.Error() != "railpack prepare: timed out after 1ms" {
		t.Fatalf("err = %v", err)
	}
	if (Builder{}).prepareTimeout() != DefaultPrepareTimeout || DefaultPrepareTimeout != 2*time.Minute {
		t.Fatal("default prepare timeout is 2 minutes")
	}
}

func TestDetectCancelled(t *testing.T) {
	e := newDetectEnv(t, "express")
	ctx, cancel := context.WithCancel(context.Background())
	r := &testutil.FakeRunner{Handle: func(testutil.Call) (string, error) {
		cancel()
		return "", errors.New("signal: killed")
	}}
	_, err := newDetectBuilder(r).Detect(ctx, e.input(store.ServiceSettings{}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestDetectPrepareArgs(t *testing.T) {
	const sentinel = "SENTINEL-user-var-value-0123456789"
	cases := []struct {
		name string
		dash store.ServiceSettings
		env  []string
	}{
		{name: "no commands"},
		{name: "empty start command", dash: store.ServiceSettings{StartCommand: sp(""), BuildCommand: sp("   ")}},
		{name: "start command", dash: store.ServiceSettings{StartCommand: sp("node server.js")},
			env: []string{"RAILPACK_START_CMD=node server.js"}},
		{name: "both", dash: store.ServiceSettings{BuildCommand: sp("npm run build:prod"), StartCommand: sp("-x --verbose")},
			env: []string{"RAILPACK_BUILD_CMD=npm run build:prod", "RAILPACK_START_CMD=-x --verbose"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newDetectEnv(t, "express")
			var got testutil.Call
			r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
				got = c
				return fakePrepare(t, "express", nil).Handle(c)
			}}
			b := newDetectBuilder(r)
			b.RailpackBin = "/opt/bin/railpack"
			in := e.input(tc.dash)
			// Task 6: user variables pass as bare names after the commands,
			// values only in the env record.
			in.BuildEnv = map[string]string{"API_KEY": sentinel, "OTHER": "x"}
			if _, err := b.Detect(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			want := []string{"prepare", e.repo, "--hide-pretty-plan",
				"--plan-out", filepath.Join(e.work, "railpack-plan.json"),
				"--info-out", filepath.Join(e.work, "railpack-info.json")}
			for _, kv := range tc.env {
				want = append(want, "--env", kv)
			}
			want = append(want, "--env", "API_KEY", "--env", "OTHER")
			if got.Name != "/opt/bin/railpack" || !slices.Equal(got.Args, want) {
				t.Fatalf("argv = %s %q\nwant %q", got.Name, got.Args, want)
			}
			if !maps.Equal(got.Env, map[string]string{"API_KEY": sentinel, "OTHER": "x"}) {
				t.Fatalf("prepare env %v", got.Env)
			}
			for i, a := range got.Args {
				if strings.Contains(a, sentinel) {
					t.Fatalf("a user variable reached the argv: %q", a)
				}
				// SEC-1 (Task 3): never a debug or log-level flag. The
				// value after --env is a command, not a flag.
				if i > 0 && got.Args[i-1] == "--env" {
					continue
				}
				if a == "--verbose" || a == "-v" || strings.HasPrefix(a, "--log") || strings.HasPrefix(a, "--debug") || strings.HasPrefix(a, "--verbose") {
					t.Fatalf("debug flag in argv: %q", got.Args)
				}
			}
		})
	}
}

func TestDetectOutputFileCaps(t *testing.T) {
	for _, which := range []string{"--info-out", "--plan-out"} {
		t.Run(which, func(t *testing.T) {
			e := newDetectEnv(t, "express")
			r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
				_, _ = fakePrepare(t, "express", nil).Handle(c)
				// Valid JSON just over 4 MiB.
				big := `{"x":"` + strings.Repeat("a", maxRailpackFileBytes) + `"}`
				_ = os.WriteFile(argAfter(c.Args, which), []byte(big), 0o600)
				return "", nil
			}}
			_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
			df := detectFailed(t, err)
			if len(df.Hints) != 1 || !strings.Contains(df.Hints[0], "larger than 4 MiB") {
				t.Fatalf("hints = %q", df.Hints)
			}
		})
	}
}

func TestDetectRepoConfigErrors(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "railway.json", `{"deploy":{"healthcheckTimeout":900}}`)
	r := fakePrepare(t, "express", nil)
	_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{"railway.json: deploy.healthcheckTimeout must be between 1 and 600 seconds"}) {
		t.Fatalf("hints = %q", df.Hints)
	}
	if len(prepareCalls(r)) != 0 {
		t.Fatal("prepare must not run")
	}
}

func TestDetectIgnoredAndWarningsJSON(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "railway.json", `{"build":{"builder":"NIXPACKS"},"deploy":{"numReplicas":2}}`)
	res, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), e.input(store.ServiceSettings{}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Ignored, []string{"deploy.numReplicas"}) || !slices.Equal(res.Warnings, []string{"NIXPACKS is treated as RAILPACK"}) {
		t.Fatalf("ignored %q warnings %q", res.Ignored, res.Warnings)
	}

	for _, fixture := range []string{"express", "dockerfile"} {
		e := newDetectEnv(t, fixture)
		res, err := newDetectBuilder(fakePrepare(t, fixture, nil)).Detect(context.Background(), e.input(store.ServiceSettings{}))
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"ignored":[]`, `"warnings":[]`, `"hints":[]`, `"providers":`, `"versions":{`, `"effective":{"settings":{`, `"origin":{`} {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s: %s missing from %s", fixture, want, data)
			}
		}
		for _, absent := range []string{e.repo, e.work, `"providers":null`, `"versions":null`, `"hints":null`, `"ignored":null`, `"warnings":null`} {
			if strings.Contains(string(data), absent) {
				t.Errorf("%s: %q in %s", fixture, absent, data)
			}
		}
	}
}

func TestDetectWorkDirMustBeOutsideTheRepo(t *testing.T) {
	e := newDetectEnv(t, "express")
	in := e.input(store.ServiceSettings{})
	in.WorkDir = filepath.Join(e.repo, "out")
	r := fakePrepare(t, "express", nil)
	if _, err := newDetectBuilder(r).Detect(context.Background(), in); err == nil {
		t.Fatal("a work dir inside the repo must be refused")
	}
	if len(prepareCalls(r)) != 0 {
		t.Fatal("prepare must not run")
	}
}

// Task 3 carry-forward (SEC-1, SEC-R2-1) and Task 4 step 7: whatever prepare
// prints or writes, the token, a user variable value, the repo URL
// credentials and the worker's paths reach no DetectResult field, hint, error
// or log line.
func TestDetectScrubsPrepareOutput(t *testing.T) {
	const (
		token    = "ghp_TOKENSENTINEL0123456789abcdef"
		userVal  = "user-secret-value-42"
		short    = "prod" // under 8 characters: not scrubbed (Review Focus 4)
		repoPass = "repo-pass-123456"
	)
	for _, mode := range []string{"success", "exit1-info", "exit1-stderr"} {
		t.Run(mode, func(t *testing.T) {
			e := newDetectEnv(t, "express")
			workRoot := filepath.Dir(e.work)
			leak := fmt.Sprintf("leak %s %s %s %s/package.json %s/x https://u:%s@git.example.com/r.git /tmp/railpack/mise/mise-x \x1b[31mred",
				token, userVal, short, e.repo, e.work, repoPass)
			r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
				info := map[string]any{"success": mode == "success", "detectedProviders": []string{"node", leak},
					"resolvedPackages": map[string]any{"node": map[string]any{"resolvedVersion": leak}},
					"logs":             []map[string]string{{"Level": "warn", "Msg": leak}, {"Level": "error", "Msg": "second " + leak}}}
				plan := map[string]any{"deploy": map[string]any{"startCommand": "node " + leak},
					"steps": []map[string]any{{"name": "install", "commands": []map[string]string{{"cmd": "npm i " + leak}}},
						{"name": "build", "commands": []map[string]string{{"cmd": "npm run build " + leak}}}}}
				if mode != "exit1-stderr" {
					data, _ := json.Marshal(info)
					_ = os.WriteFile(argAfter(c.Args, "--info-out"), data, 0o600)
				}
				if mode == "success" {
					data, _ := json.Marshal(plan)
					_ = os.WriteFile(argAfter(c.Args, "--plan-out"), data, 0o600)
					return leak, nil
				}
				return leak, exitError(1, leak)
			}}
			var logs bytes.Buffer
			b := newDetectBuilder(r)
			b.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			b.WorkRoot = workRoot
			b.GitHubToken = token
			in := e.input(store.ServiceSettings{})
			in.BuildEnv = map[string]string{"API_KEY": userVal, "ENV": short}
			in.RepoURL = "https://u:" + repoPass + "@git.example.com/r.git"
			res, err := b.Detect(context.Background(), in)

			var outputs []string
			if err != nil {
				outputs = append(outputs, err.Error())
				var df *ErrDetectFailed
				if errors.As(err, &df) {
					outputs = append(outputs, df.Hints...)
				}
			}
			data, _ := json.Marshal(res)
			outputs = append(outputs, string(data), logs.String())
			if mode == "success" && err != nil {
				t.Fatal(err)
			}
			if mode != "success" && err == nil {
				t.Fatal("want an error")
			}
			all := strings.Join(outputs, "\n")
			for _, secret := range []string{token, userVal, repoPass, e.repo, e.work, workRoot, "\x1b", "/tmp/railpack"} {
				if strings.Contains(all, secret) {
					t.Errorf("%q leaked:\n%s", secret, all)
				}
			}
			if !strings.Contains(all, "<repo>/package.json") || !strings.Contains(all, " "+short+" ") {
				t.Errorf("scrubbing should keep the text readable:\n%s", all)
			}
		})
	}
}

func TestDetectResultCaps(t *testing.T) {
	e := newDetectEnv(t, "express")
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		var logs []map[string]string
		for i := range 30 {
			logs = append(logs, map[string]string{"Level": "warn", "Msg": fmt.Sprintf("warning %d %s", i, strings.Repeat("é", 400))})
		}
		pkgs := map[string]any{}
		for i := range 40 {
			pkgs[fmt.Sprintf("pkg%d", i)] = map[string]any{"resolvedVersion": strings.Repeat("9", 500)}
		}
		info, _ := json.Marshal(map[string]any{"success": true, "detectedProviders": []string{"node"}, "logs": logs, "resolvedPackages": pkgs})
		plan, _ := json.Marshal(map[string]any{"deploy": map[string]any{"startCommand": strings.Repeat("x", 5000)}})
		_ = os.WriteFile(argAfter(c.Args, "--info-out"), info, 0o600)
		_ = os.WriteFile(argAfter(c.Args, "--plan-out"), plan, 0o600)
		return "", nil
	}}
	res, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hints) != maxHints {
		t.Fatalf("%d hints", len(res.Hints))
	}
	for _, h := range res.Hints {
		if len([]rune(h)) > maxHintRunes {
			t.Fatalf("hint of %d runes", len([]rune(h)))
		}
	}
	if len(res.StartCmd) > maxCommandBytes {
		t.Fatalf("start command of %d bytes", len(res.StartCmd))
	}
	if len(res.Versions) > maxVersions {
		t.Fatalf("%d versions", len(res.Versions))
	}
	for k, v := range res.Versions {
		if len(k) > maxVersionBytes || len(v) > maxVersionBytes {
			t.Fatalf("version %q=%q too long", k, v)
		}
	}
}

// VER-2 (Task 2 STAFF-2): a repo config file that cannot be read is an OS
// error: retryable, the user text names no cause, prepare never runs, and the
// cause goes to the worker log only.
func TestDetectRepoConfigOSError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 file")
	}
	e := newDetectEnv(t, "express")
	e.write(t, "railway.json", `{}`)
	if err := os.Chmod(filepath.Join(e.repo, "railway.json"), 0); err != nil {
		t.Fatal(err)
	}
	r := fakePrepare(t, "express", nil)
	var logs bytes.Buffer
	b := newDetectBuilder(r)
	b.Log = slog.New(slog.NewTextHandler(&logs, nil))
	_, err := b.Detect(context.Background(), e.input(store.ServiceSettings{}))
	var df *ErrDetectFailed
	if err == nil || errors.As(err, &df) || errors.Is(err, gitsrc.ErrInvalid) {
		t.Fatalf("want a plain retryable error, got %v", err)
	}
	if err.Error() != "detect: cannot read the repo config file" {
		t.Fatalf("message = %q", err.Error())
	}
	if len(prepareCalls(r)) != 0 {
		t.Fatal("prepare must not run")
	}
	if !strings.Contains(logs.String(), "permission denied") || strings.Contains(logs.String(), e.repo) {
		t.Fatalf("worker log: %s", logs.String())
	}
}

// STAFF-14: auto does not follow a symlinked Dockerfile, and says so.
func TestDetectAutoSkipsASymlinkedDockerfile(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "docker/Dockerfile.prod", "FROM busybox:1.36\n")
	e.link(t, "docker/Dockerfile.prod", "Dockerfile")
	res, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), e.input(store.ServiceSettings{}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Builder != "railpack" || !slices.Equal(res.Hints, []string{"Dockerfile is not a regular file (symlinks are not followed); building with Railpack"}) {
		t.Fatalf("builder %q hints %q", res.Builder, res.Hints)
	}
}

// Task 4 round 2 R2-1: when Railpack then fails, the hints Detect collected
// before prepare stay in front of Railpack's own.
func TestDetectKeepsEarlierHintsOnRailpackFailure(t *testing.T) {
	cases := []struct {
		name, golden string
		ret          error
		want         []string
	}{
		{"no start command", "no-start", nil, []string{hintNoStart}},
		{"exit 1 with info", "empty", exitError(1, ""), []string{hintNoDetect}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newDetectEnv(t, tc.golden)
			e.write(t, "docker/Dockerfile.prod", "FROM busybox:1.36\n")
			e.link(t, "docker/Dockerfile.prod", "Dockerfile")
			_, err := newDetectBuilder(fakePrepare(t, tc.golden, tc.ret)).Detect(context.Background(), e.input(store.ServiceSettings{}))
			df := detectFailed(t, err)
			want := append([]string{"Dockerfile is not a regular file (symlinks are not followed); building with Railpack"}, tc.want...)
			if !slices.Equal(df.Hints, want) {
				t.Fatalf("hints = %q, want %q", df.Hints, want)
			}
		})
	}
}

// STAFF-8: Detect validates the merged settings before using them, not just
// the inputs. Merge of valid inputs is valid today, so the test makes the
// merge return an invalid value.
func TestDetectValidatesTheMergedSettings(t *testing.T) {
	orig := mergeSettings
	t.Cleanup(func() { mergeSettings = orig })
	mergeSettings = func(dash store.ServiceSettings, repo svcconfig.RepoConfig) svcconfig.Effective {
		eff := orig(dash, repo)
		eff.Settings.HealthcheckTimeout = ip(900)
		return eff
	}
	e := newDetectEnv(t, "express")
	r := fakePrepare(t, "express", nil)
	_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	if !slices.Equal(df.Hints, []string{"healthcheckTimeout: must be between 1 and 600 seconds (set in Settings)"}) {
		t.Fatalf("hints = %q", df.Hints)
	}
	if len(prepareCalls(r)) != 0 {
		t.Fatal("prepare must not run")
	}
}

// STAFF-13: the service and deployment IDs reach Detect's log lines.
func TestDetectLogsCarryIDs(t *testing.T) {
	e := newDetectEnv(t, "express")
	var logs bytes.Buffer
	b := newDetectBuilder(fakePrepare(t, "express", exitError(75, "x")))
	b.Log = slog.New(slog.NewTextHandler(&logs, nil))
	in := e.input(store.ServiceSettings{})
	in.ServiceID, in.DeploymentID = "svc-1", "dep-1"
	if _, err := b.Detect(context.Background(), in); err == nil {
		t.Fatal("want the exit 75 error")
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("logs: %s", logs.String())
	}
	for _, l := range lines {
		if !strings.Contains(l, "serviceId=svc-1") || !strings.Contains(l, "deploymentId=dep-1") {
			t.Fatalf("line without IDs: %s", l)
		}
	}
}
