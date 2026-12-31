package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

const sentinel = "s3ntinel-VALUE-9f"

// testHashKey is a 32-byte SecretsHashKey, distinct from testCacheSecret.
var testHashKey = bytes.Repeat([]byte{0x42}, 32)

// secretsBuilder is a Railpack builder with a secrets-hash key, a GitHub
// token and its log captured.
func secretsBuilder(r *testutil.FakeRunner, logs *bytes.Buffer) Builder {
	b := newRailpackBuilder(r)
	b.SecretsHashKey = testHashKey
	b.GitHubToken = "ghp_tok3n"
	b.Log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return b
}

func callsNamed(r *testutil.FakeRunner, match func(testutil.Call) bool) []testutil.Call {
	var out []testutil.Call
	for _, c := range r.Calls() {
		if match(c) {
			out = append(out, c)
		}
	}
	return out
}

func isBuildx(c testutil.Call) bool {
	return c.Name == "docker" && len(c.Args) > 1 && c.Args[0] == "buildx" && c.Args[1] == "build"
}

// Task 6 Step 1: values travel only in the env records; ids, names and the
// secrets-hash in the argv; DOCKER_HOST and RAILPACK_VERBOSE never reach
// prepare, so they are not plan secrets and buildx does not get them either
// (fix round 1: one --secret per plan id, STAFF-1/STAFF-3); "my.key" is valid
// for buildx but not a name Railpack can read (STAFF-2); an invalid key is
// skipped with one warning (STAFF-5); the token reaches prepare only.
func TestBuildAndPushRailpackSecrets(t *testing.T) {
	env := map[string]string{
		"B_KEY": sentinel, "A_KEY": "a-" + sentinel, "DOCKER_HOST": "tcp://" + sentinel,
		"RAILPACK_VERBOSE": "1", "RAILPACK_PACKAGES": "jq", "bad key": sentinel, "my.key": "dot-" + sentinel,
	}
	r := newDetectRunner(t, "express", "express", nil)
	var logs bytes.Buffer
	s := appSpec(t, store.TypeApp)
	s.BuildEnv = env
	res, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}

	// buildx: one --secret per plan secret (the names prepare got), sorted,
	// then secrets-hash.
	keys := []string{"A_KEY", "B_KEY", "RAILPACK_PACKAGES"}
	b := callsNamed(r.FakeRunner, isBuildx)
	if len(b) != 1 {
		t.Fatalf("buildx calls: %d", len(b))
	}
	wantTail := []string{
		"--secret", "id=A_KEY,env=CP_BUILD_SECRET_0",
		"--secret", "id=B_KEY,env=CP_BUILD_SECRET_1",
		"--secret", "id=RAILPACK_PACKAGES,env=CP_BUILD_SECRET_2",
		"--build-arg", "secrets-hash=" + SecretsHash(testHashKey, "svc1", keys, env),
		"--load", "-t", "img:abc1234",
	}
	args := b[0].Args
	if i := slices.Index(args, "--secret"); i < 0 || !slices.Equal(args[i:len(args)-1], wantTail) {
		t.Fatalf("buildx argv %q", args)
	}
	wantEnv := map[string]string{
		"CP_BUILD_SECRET_0": "a-" + sentinel, "CP_BUILD_SECRET_1": sentinel, "CP_BUILD_SECRET_2": "jq",
	}
	if !maps.Equal(b[0].Env, wantEnv) {
		t.Fatalf("buildx env %v", b[0].Env)
	}

	// prepare: bare names minus the denied ones; values and the token in env.
	p := callsNamed(r.FakeRunner, isPrepare)
	if len(p) != 1 {
		t.Fatalf("prepare calls: %d", len(p))
	}
	var envArgs []string
	for i, a := range p[0].Args {
		if a == "--env" {
			envArgs = append(envArgs, p[0].Args[i+1])
		}
	}
	if !slices.Equal(envArgs, []string{"A_KEY", "B_KEY", "RAILPACK_PACKAGES"}) {
		t.Fatalf("prepare --env names %q", envArgs)
	}
	wantPrep := map[string]string{"A_KEY": "a-" + sentinel, "B_KEY": sentinel, "RAILPACK_PACKAGES": "jq", "GITHUB_TOKEN": "ghp_tok3n"}
	if !maps.Equal(p[0].Env, wantPrep) {
		t.Fatalf("prepare env %v", p[0].Env)
	}

	// Nothing else gets an env; no argv anywhere holds a value or the token.
	for _, c := range r.Calls() {
		if !isBuildx(c) && !isPrepare(c) && c.Env != nil {
			t.Fatalf("%s got env %v", c, c.Env)
		}
		for _, a := range c.Args {
			if strings.Contains(a, sentinel) || strings.Contains(a, "ghp_tok3n") || strings.Contains(a, "GITHUB_TOKEN") {
				t.Fatalf("%s: argv holds a value or the token: %q", c.Name, a)
			}
		}
	}
	for k, v := range b[0].Env {
		if strings.Contains(k, "GITHUB_TOKEN") || v == "ghp_tok3n" {
			t.Fatalf("buildx env holds the token: %s", k)
		}
	}

	// Logs: warnings name the keys, never a value or the token.
	out := logs.String()
	for _, want := range []string{`key="bad key"`, "key=DOCKER_HOST", "key=RAILPACK_VERBOSE", "key=my.key"} {
		if n := strings.Count(out, want); n != 1 {
			t.Fatalf("log has %s %d times, want once:\n%s", want, n, out)
		}
	}
	if strings.Contains(out, sentinel) || strings.Contains(out, "ghp_tok3n") {
		t.Fatalf("log holds a value:\n%s", out)
	}
	if strings.Contains(out, "key=A_KEY") {
		t.Fatalf("an allowed key was warned about:\n%s", out)
	}
	// STAFF-3/SEC-4: a name withheld from prepare is not a plan secret, so
	// Railpack's build steps never see it; the warning must not say otherwise.
	if strings.Contains(out, "the build and the container still get it") ||
		!strings.Contains(out, "Railpack's build steps do not get it either") {
		t.Fatalf("warning wording:\n%s", out)
	}

	// Stored build info.
	info, err := json.Marshal(res.Detect)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(info), sentinel) || strings.Contains(string(info), "ghp_tok3n") {
		t.Fatalf("build info holds a value: %s", info)
	}
}

// secretArgs are the `id=…,env=…` values of the --secret flags in args.
func secretArgs(args []string) []string {
	var out []string
	for i, a := range args {
		if a == "--secret" && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

// STAFF-1: Railpack makes every `--env` name a plan secret, the worker's
// RAILPACK_BUILD_CMD/RAILPACK_START_CMD included, and its frontend requires
// every plan secret. buildx gets exactly one --secret per plan id: a user
// variable's value, or the effective command for the two command names.
func TestBuildAndPushRailpackPlanSecrets(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"with a variable": {"API_KEY": sentinel},
		"no variables":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			r := newDetectRunner(t, "express", "express", nil)
			var logs bytes.Buffer
			s := appSpec(t, store.TypeApp)
			s.BuildEnv = env
			s.Settings.BuildCommand = sp("npm run build")
			s.Settings.StartCommand = sp("node index.js")
			res, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{"RAILPACK_BUILD_CMD", "RAILPACK_START_CMD"}
			supplied := map[string]string{"RAILPACK_BUILD_CMD": "npm run build", "RAILPACK_START_CMD": "node index.js"}
			if env != nil {
				ids = append([]string{"API_KEY"}, ids...)
				supplied["API_KEY"] = sentinel
			}
			if !slices.Equal(res.Detect.PlanSecrets, ids) {
				t.Fatalf("PlanSecrets %q", res.Detect.PlanSecrets)
			}
			b := callsNamed(r.FakeRunner, isBuildx)
			if len(b) != 1 {
				t.Fatalf("buildx calls: %d", len(b))
			}
			var wantSecrets []string
			wantEnv := map[string]string{}
			for n, id := range ids {
				e := "CP_BUILD_SECRET_" + strconv.Itoa(n)
				wantSecrets = append(wantSecrets, "id="+id+",env="+e)
				wantEnv[e] = supplied[id]
			}
			if got := secretArgs(b[0].Args); !slices.Equal(got, wantSecrets) {
				t.Fatalf("buildx secrets %q, want %q", got, wantSecrets)
			}
			if !maps.Equal(b[0].Env, wantEnv) {
				t.Fatalf("buildx env %v", b[0].Env)
			}
			if got := argAfter(b[0].Args[slices.Index(b[0].Args, "--secret"):], "--build-arg"); got != "secrets-hash="+SecretsHash(testHashKey, "svc1", ids, supplied) {
				t.Fatalf("secrets-hash arg %q", got)
			}
			info, err := json.Marshal(res.Detect)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(info), sentinel) || strings.Contains(string(info), "API_KEY") {
				t.Fatalf("build info holds a variable: %s", info)
			}
		})
	}
}

// STAFF-1: a plan secret nobody can supply (railpack.json "secrets" naming a
// variable the service lacks) fails Detect non-retryably, naming the id;
// buildx never runs. One the service has is supplied from its variables,
// even a name withheld from prepare.
func TestBuildAndPushRailpackUnsuppliedPlanSecret(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	r.planSecrets = []string{"NPM_TOKEN", "SENTRY_DSN"}
	var logs bytes.Buffer
	s := appSpec(t, store.TypeApp)
	s.BuildEnv = map[string]string{"API_KEY": sentinel}
	_, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
	var df *ErrDetectFailed
	if !errors.As(err, &df) || len(df.Hints) != 2 ||
		!strings.Contains(df.Hints[0], "NPM_TOKEN") || !strings.Contains(df.Hints[1], "SENTRY_DSN") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), sentinel) || strings.Contains(logs.String(), sentinel) {
		t.Fatal("a value leaked")
	}
	if len(callsNamed(r.FakeRunner, isBuildx)) != 0 {
		t.Fatal("buildx must not run")
	}

	r = newDetectRunner(t, "express", "express", nil)
	r.planSecrets = []string{"DOCKER_HOST"}
	s.BuildEnv = map[string]string{"DOCKER_HOST": "tcp://" + sentinel}
	if _, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	b := callsNamed(r.FakeRunner, isBuildx)
	if len(b) != 1 || !slices.Equal(secretArgs(b[0].Args), []string{"id=DOCKER_HOST,env=CP_BUILD_SECRET_0"}) ||
		!maps.Equal(b[0].Env, map[string]string{"CP_BUILD_SECRET_0": "tcp://" + sentinel}) {
		t.Fatalf("buildx %v", b)
	}
}

// Dockerfile builds (docker type) get the secrets too; prepare never runs.
func TestBuildAndPushDockerfileSecrets(t *testing.T) {
	r := newDetectRunner(t, "monorepo", "", map[string]string{"Dockerfile": "FROM busybox:1.36\n"})
	var logs bytes.Buffer
	s := appSpec(t, store.TypeDocker)
	// "my.key" is a valid BuildKit secret id (STAFF-2: only Railpack cannot
	// read it); "bad key" is skipped with one warning (STAFF-5).
	s.BuildEnv = map[string]string{"NPM_TOKEN": sentinel, "my.key": "dot-" + sentinel, "bad key": sentinel}
	if _, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	b := callsNamed(r.FakeRunner, isBuildx)
	keys := []string{"NPM_TOKEN", "my.key"}
	if len(b) != 1 || !slices.Equal(secretArgs(b[0].Args), []string{"id=NPM_TOKEN,env=CP_BUILD_SECRET_0", "id=my.key,env=CP_BUILD_SECRET_1"}) ||
		!maps.Equal(b[0].Env, map[string]string{"CP_BUILD_SECRET_0": sentinel, "CP_BUILD_SECRET_1": "dot-" + sentinel}) ||
		argAfter(b[0].Args, "--build-arg") != "secrets-hash="+SecretsHash(testHashKey, "svc1", keys, s.BuildEnv) {
		t.Fatalf("buildx %q env %v", b, b[0].Env)
	}
	if len(callsNamed(r.FakeRunner, isPrepare)) != 0 {
		t.Fatal("prepare must not run")
	}
	if strings.Contains(logs.String(), sentinel) {
		t.Fatal("logged a value")
	}
	if n := strings.Count(logs.String(), `key="bad key"`); n != 1 {
		t.Fatalf("invalid-key warning %d times:\n%s", n, logs.String())
	}
}

// runOnly is a Runner without RunEnv.
type runOnly struct{ r *testutil.FakeRunner }

func (o runOnly) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	return o.r.Run(ctx, dir, name, args...)
}

// A runner that cannot pass env, or a missing secrets-hash key, fails closed
// before any buildx build: values never fall back to the argv.
func TestBuildSecretsFailClosed(t *testing.T) {
	cases := map[string]struct {
		typ   string
		extra map[string]string
		setup func(*Builder, *testutil.FakeRunner)
	}{
		"railpack, run-only runner": {typ: store.TypeApp, setup: func(b *Builder, r *testutil.FakeRunner) { b.R = runOnly{r} }},
		"dockerfile, run-only runner": {typ: store.TypeDocker, extra: map[string]string{"Dockerfile": "FROM busybox:1.36\n"},
			setup: func(b *Builder, r *testutil.FakeRunner) { b.R = runOnly{r} }},
		"railpack, no hash key": {typ: store.TypeApp, setup: func(b *Builder, _ *testutil.FakeRunner) { b.SecretsHashKey = nil }},
		"dockerfile, short key": {typ: store.TypeDocker, extra: map[string]string{"Dockerfile": "FROM busybox:1.36\n"},
			setup: func(b *Builder, _ *testutil.FakeRunner) { b.SecretsHashKey = make([]byte, 16) }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newDetectRunner(t, "express", "express", tc.extra)
			var logs bytes.Buffer
			b := secretsBuilder(r.FakeRunner, &logs)
			tc.setup(&b, r.FakeRunner)
			s := appSpec(t, tc.typ)
			s.BuildEnv = map[string]string{"K": sentinel}
			_, err := b.BuildAndPush(context.Background(), s)
			if !errors.Is(err, ErrWorkerMisconfigured) || strings.Contains(err.Error(), sentinel) {
				t.Fatalf("err = %v", err)
			}
			// STAFF-6: the text is neutral; a Dockerfile build never says
			// "railpack prepare refused".
			if tc.typ == store.TypeDocker && strings.Contains(strings.ToLower(err.Error()), "railpack") {
				t.Fatalf("Dockerfile build error names railpack: %v", err)
			}
			if len(callsNamed(r.FakeRunner, isBuildx)) != 0 {
				t.Fatal("buildx must not run")
			}
			for _, c := range r.Calls() {
				if slices.ContainsFunc(c.Args, func(a string) bool { return strings.Contains(a, sentinel) }) {
					t.Fatalf("%s argv holds the value", c)
				}
			}
		})
	}
}

// Without variables a build needs no secrets-hash key and passes no secrets;
// prepare still gets the token when one is set.
func TestBuildWithoutVariables(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	var logs bytes.Buffer
	b := secretsBuilder(r.FakeRunner, &logs)
	b.SecretsHashKey = nil
	if _, err := b.BuildAndPush(context.Background(), appSpec(t, store.TypeApp)); err != nil {
		t.Fatal(err)
	}
	bx := callsNamed(r.FakeRunner, isBuildx)
	if len(bx) != 1 || bx[0].Env != nil || slices.Contains(bx[0].Args, "--secret") {
		t.Fatalf("buildx %v", bx)
	}
	p := callsNamed(r.FakeRunner, isPrepare)
	if len(p) != 1 || !maps.Equal(p[0].Env, map[string]string{"GITHUB_TOKEN": "ghp_tok3n"}) {
		t.Fatalf("prepare %v", p)
	}
	b.GitHubToken = ""
	r2 := newDetectRunner(t, "express", "express", nil)
	b.R = r2.FakeRunner
	if _, err := b.BuildAndPush(context.Background(), appSpec(t, store.TypeApp)); err != nil {
		t.Fatal(err)
	}
	if p := callsNamed(r2.FakeRunner, isPrepare); len(p) != 1 || len(p[0].Env) != 0 {
		t.Fatalf("prepare without a token %v", p)
	}
}

func TestSecretsHash(t *testing.T) {
	keys := []string{"A", "B"}
	base := SecretsHash(testHashKey, "svc1", keys, map[string]string{"A": "1", "B": "2"})
	if len(base) != 64 {
		t.Fatalf("hash %q", base)
	}
	// Stable across map orders (Go randomizes iteration).
	for range 50 {
		m := map[string]string{}
		m["B"], m["A"] = "2", "1"
		if SecretsHash(testHashKey, "svc1", keys, m) != base {
			t.Fatal("hash depends on map order")
		}
	}
	differs := map[string]string{
		"value changed":   SecretsHash(testHashKey, "svc1", keys, map[string]string{"A": "1", "B": "3"}),
		"other service":   SecretsHash(testHashKey, "svc2", keys, map[string]string{"A": "1", "B": "2"}),
		"other key":       SecretsHash(bytes.Repeat([]byte{1}, 32), "svc1", keys, map[string]string{"A": "1", "B": "2"}),
		"key renamed":     SecretsHash(testHashKey, "svc1", []string{"A", "C"}, map[string]string{"A": "1", "C": "2"}),
		"boundary moved":  SecretsHash(testHashKey, "svc1", []string{"A"}, map[string]string{"A": "1B2"}),
		"id/key boundary": SecretsHash(testHashKey, "svc1A", []string{"B"}, map[string]string{"B": "2"}),
	}
	for name, h := range differs {
		if h == base {
			t.Errorf("%s: same hash", name)
		}
	}
	if SecretsHash(testHashKey, "svc1", nil, nil) == base {
		t.Fatal("no variables hashes like some")
	}
}

// Task 6 CTO-2 deny-list, one row per pattern.
func TestPrepareDenied(t *testing.T) {
	rows := map[string]bool{
		"PATH": true, "path": true, "HOME": true, "TMPDIR": true, "GITHUB_TOKEN": true,
		"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "DYLD_INSERT_LIBRARIES": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
		"HTTP_PROXY": true, "http_proxy": true, "HTTPS_PROXY": true, "https_proxy": true,
		"NO_PROXY": true, "no_proxy": true, "ALL_PROXY": true, "all_proxy": true,
		"DOCKER_HOST": true, "DOCKER_CONFIG": true, "BUILDKIT_PROGRESS": true, "BUILDX_CONFIG": true,
		"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true,
		"GODEBUG": true, "GOMAXPROCS": true, "GOMEMLIMIT": true, "GOTRACEBACK": true,
		"MISE_DATA_DIR": true, "MISE_GITHUB_TOKEN": true,
		"RAILPACK_CONFIG_FILE": true, "RAILPACK_BUILD_CMD": true, "RAILPACK_START_CMD": true,
		"RAILPACK_VERBOSE": true, "RAILPACK_STATIC_FILE_ROOT": true, "RAILPACK_SPA_OUTPUT_DIR": true,
		"RAILPACK_PHP_ROOT_DIR": true, "RAILPACK_ANYTHING": true,
		// Ruling 6: still denied (paths, commands, unreviewed names, no PHP version at 0.46.2).
		"RAILPACK_NX_APP": true, "RAILPACK_NODE_INSTALL_PATTERNS": true, "RAILPACK_NODE_NPM_INSTALL": true,
		"RAILPACK_NODE_PRUNE_CMD": true, "RAILPACK_SHELL_SCRIPT": true, "RAILPACK_GO_BIN": true,
		"RAILPACK_GO_WORKSPACE_MODULE": true, "RAILPACK_RUST_BIN": true, "RAILPACK_CARGO_WORKSPACE": true,
		"RAILPACK_DJANGO_APP_NAME": true, "RAILPACK_PHP_EXTENSIONS": true, "RAILPACK_PHP_VERSION": true,
		"railpack_node_version": true,
		// Ruling 6: tier 1 (versions) and tier 2 pass the name check.
		"RAILPACK_NODE_VERSION": false, "RAILPACK_BUN_VERSION": false, "RAILPACK_DENO_VERSION": false,
		"RAILPACK_PYTHON_VERSION": false, "RAILPACK_GO_VERSION": false, "RAILPACK_RUBY_VERSION": false,
		"RAILPACK_RUST_VERSION": false, "RAILPACK_ELIXIR_VERSION": false, "RAILPACK_ERLANG_VERSION": false,
		"RAILPACK_JDK_VERSION": false, "RAILPACK_GRADLE_VERSION": false, "RAILPACK_DOTNET_VERSION": false,
		"RAILPACK_NO_SPA": false, "RAILPACK_PRUNE_DEPS": false, "RAILPACK_NODE_PLAYWRIGHT_INSTALL": false,
		"RAILPACK_PYTHON_PLAYWRIGHT_INSTALL": false, "RAILPACK_GLEAM_INCLUDE_SOURCE": false,
		"RAILPACK_ANGULAR_PROJECT": false,
		"railpack_verbose":         true, "railpack_packages": true,
		// SEC-3: GOGC=off lifts prepare's memory bound. STAFF-4: what git or
		// a shell that mise may spawn would read.
		"GOGC": true, "gogc": true,
		"GIT_SSH_COMMAND": true, "GIT_CONFIG_COUNT": true, "GIT_CONFIG_KEY_0": true, "git_dir": true,
		"BASH_ENV": true, "ENV": true, "SHELLOPTS": true, "BASHOPTS": true, "PS4": true,
		"PROMPT_COMMAND": true, "IFS": true,
		// Documented build-config names and ordinary app variables pass.
		"RAILPACK_INSTALL_CMD": false, "RAILPACK_PACKAGES": false, "RAILPACK_BUILD_APT_PACKAGES": false,
		"RAILPACK_DEPLOY_APT_PACKAGES": false, "RAILPACK_DISABLE_CACHES": false,
		"NODE_ENV": false, "DATABASE_URL": false, "NPM_TOKEN": false, "PATHS": false, "HOMEPAGE_URL": false,
		"GOPROXY": false, "NEXT_PUBLIC_API": false,
		"GOOGLE_API_KEY": false, "GITHUB_REPO": false, "ENVIRONMENT": false, "APP_ENV": false, "GIT": false,
	}
	for k, want := range rows {
		if got := prepareDenied(k); got != want {
			t.Errorf("prepareDenied(%q) = %v, want %v", k, got, want)
		}
	}
}

// Task 7 ruling 6: the tier-1/2 values. Version values refuse every form
// mise reads as a path, ref, prefix or backend.
func TestPrepareValueOK(t *testing.T) {
	long := strings.Repeat("1", 65)
	for _, tc := range []struct {
		k, v string
		ok   bool
	}{
		{"RAILPACK_NODE_VERSION", "22", true}, {"RAILPACK_NODE_VERSION", "22.11.0", true},
		{"RAILPACK_PYTHON_VERSION", "3.12", true}, {"RAILPACK_NODE_VERSION", "^20", true},
		{"RAILPACK_NODE_VERSION", ">=18 <21", true}, {"RAILPACK_NODE_VERSION", "lts", true},
		{"RAILPACK_RUBY_VERSION", strings.Repeat("1", 64), true},
		{"RAILPACK_NODE_VERSION", "path:/etc", false}, {"RAILPACK_NODE_VERSION", "ref:main", false},
		{"RAILPACK_NODE_VERSION", "prefix:1", false}, {"RAILPACK_NODE_VERSION", "sub-1:lts", false},
		{"RAILPACK_NODE_VERSION", "22/x", false}, {"RAILPACK_NODE_VERSION", "-v", false},
		{"RAILPACK_NODE_VERSION", " 22", false}, {"RAILPACK_NODE_VERSION", long, false},
		{"RAILPACK_NODE_VERSION", "", false}, {"RAILPACK_NODE_VERSION", "22@x", false},
		{"RAILPACK_NODE_VERSION", "$HOME", false}, {"RAILPACK_NODE_VERSION", `a\b`, false},
		{"RAILPACK_NO_SPA", "1", true}, {"RAILPACK_NO_SPA", "TRUE", true}, {"RAILPACK_PRUNE_DEPS", "false", true},
		{"RAILPACK_NO_SPA", "yes", false}, {"RAILPACK_NO_SPA", "1 ", false},
		{"RAILPACK_ANGULAR_PROJECT", "my-app.web_1", true}, {"RAILPACK_ANGULAR_PROJECT", "../x", false},
		{"RAILPACK_ANGULAR_PROJECT", "-x", false},
		{"NODE_ENV", "path:/anything", true}, {"RAILPACK_PACKAGES", "node@22 python@3", true},
	} {
		if got := prepareValueOK(tc.k, tc.v); got != tc.ok {
			t.Errorf("prepareValueOK(%s, %q) = %v, want %v", tc.k, tc.v, got, tc.ok)
		}
	}
}

// STAFF-R2-2: the advice fits the kind of name.
func TestHintUnsupportedValueEndings(t *testing.T) {
	for k, want := range map[string]string{
		"RAILPACK_NODE_VERSION":    "`RAILPACK_NODE_VERSION` has an unsupported value; set a plain version such as 22 or 3.12.",
		"RAILPACK_NO_SPA":          "`RAILPACK_NO_SPA` has an unsupported value; use true or false (or 1 or 0).",
		"RAILPACK_ANGULAR_PROJECT": "`RAILPACK_ANGULAR_PROJECT` has an unsupported value; use the project name from angular.json.",
	} {
		if got := hintUnsupportedValue(k); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
}

// A refused value or a denied RAILPACK_* name is not passed to prepare and
// gives a key-only hint (Infra Pilot's own text); the value is nowhere.
func TestPrepareEnvValueHints(t *testing.T) {
	b := newDetectBuilder(&testutil.FakeRunner{})
	env := map[string]string{"RAILPACK_NODE_VERSION": "path:/etc/s3ntinel", "RAILPACK_NO_SPA": "1",
		"RAILPACK_VERBOSE": "1", "RAILPACK_PYTHON_VERSION": "3.12"}
	args, procEnv, hints := b.prepareEnv(slices.Sorted(maps.Keys(env)), env)
	if strings.Contains(strings.Join(args, " "), "RAILPACK_NODE_VERSION") || procEnv["RAILPACK_NODE_VERSION"] != "" {
		t.Fatalf("refused value passed: %q %v", args, procEnv)
	}
	if procEnv["RAILPACK_NO_SPA"] != "1" || procEnv["RAILPACK_PYTHON_VERSION"] != "3.12" {
		t.Fatalf("allowed values dropped: %v", procEnv)
	}
	want := []string{hintUnsupportedValue("RAILPACK_NODE_VERSION"), hintReservedRailpack("RAILPACK_VERBOSE")}
	if !slices.Equal(hints, want) {
		t.Fatalf("hints %q", hints)
	}
	for _, h := range hints {
		if strings.Contains(h, "s3ntinel") {
			t.Fatalf("value in hint %q", h)
		}
	}
}

// STAFF-R2-1: the effective command wins over a user variable of the same
// name; the user's value is in no env record.
func TestRailpackCommandSecretWinsOverUserVariable(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	var logs bytes.Buffer
	s := appSpec(t, store.TypeApp)
	s.BuildEnv = map[string]string{"RAILPACK_START_CMD": "user-" + sentinel, "RAILPACK_BUILD_CMD": "user-b-" + sentinel}
	s.Settings.BuildCommand = sp("npm run build")
	s.Settings.StartCommand = sp("node index.js")
	if _, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	b := callsNamed(r.FakeRunner, isBuildx)
	want := map[string]string{"CP_BUILD_SECRET_0": "npm run build", "CP_BUILD_SECRET_1": "node index.js"}
	if len(b) != 1 || !maps.Equal(b[0].Env, want) ||
		!slices.Equal(secretArgs(b[0].Args), []string{"id=RAILPACK_BUILD_CMD,env=CP_BUILD_SECRET_0", "id=RAILPACK_START_CMD,env=CP_BUILD_SECRET_1"}) {
		t.Fatalf("buildx %v", b)
	}
	for _, c := range r.Calls() {
		for _, v := range c.Env {
			if strings.Contains(v, sentinel) {
				t.Fatalf("%s got the user's value", c)
			}
		}
	}
}

// STAFF-R2-2, SEC-R2-2(b): buildArgs' own check refuses a plan secret nobody
// can supply (Detect normally refuses first), with a scrubbed hint and no
// secret args.
func TestBuildArgsRefusesUnsuppliedPlanSecret(t *testing.T) {
	b := newRailpackBuilder(&testutil.FakeRunner{})
	s := appSpec(t, store.TypeApp)
	s.BuildEnv = map[string]string{"K": sentinel}
	for id, want := range map[string]string{"NOPE": "NOPE", sentinel: "[redacted]"} {
		d := DetectResult{Builder: BuilderRailpack, ContextDir: "/w/repo", PlanPath: "/w/detect/railpack-plan.json",
			PlanSecrets: []string{"K", id}}
		args, env, err := b.buildArgs(s, d)
		var df *ErrDetectFailed
		if !errors.As(err, &df) || args != nil || env != nil {
			t.Fatalf("args %q env %v err %v", args, env, err)
		}
		if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), sentinel) {
			t.Fatalf("err = %v", err)
		}
	}
}

// SEC-R2-2(a): Detect caps the missing-secret hints before building them.
func TestDetectCapsMissingSecretHints(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	for i := range maxHints + 5 {
		r.planSecrets = append(r.planSecrets, "MISSING_"+strconv.Itoa(100+i))
	}
	var logs bytes.Buffer
	_, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), appSpec(t, store.TypeApp))
	var df *ErrDetectFailed
	if !errors.As(err, &df) || len(df.Hints) != maxHints {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(df.Hints[0], "MISSING_100") || !strings.Contains(df.Hints[maxHints-1], "and 6 more") {
		t.Fatalf("hints %q", df.Hints)
	}
}

// systemSpec is appSpec with the system variables a BuildImage passes (Plan
// 4 P2-2) and a Node-era user row of a system name.
func systemSpec(t *testing.T, typ string) Spec {
	s := appSpec(t, typ)
	s.BuildEnv = map[string]string{"API_KEY": sentinel, "INFRAPILOT_SERVICE_ID": "spoofed-" + sentinel}
	s.SystemEnv = map[string]string{
		"INFRAPILOT_SERVICE_ID": "svc1", "INFRAPILOT_DEPLOYMENT_ID": "dep1-long-deployment-id",
		"INFRAPILOT_PRIVATE_DOMAIN": "api.internal", "INFRAPILOT_GIT_BRANCH": "main",
	}
	s.CommitShaEnv = "INFRAPILOT_GIT_COMMIT_SHA"
	return s
}

// Plan 4 P2-2: a Railpack build passes the system variables to prepare (so
// they become plan secrets) and to buildx, with the commit rev-parse found;
// a system value overrides a user row of the same name; the secrets-hash
// covers the owner's variables only (a deployment ID or commit in it would
// rerun every cached step on every deploy); system values are not scrubbed.
func TestBuildAndPushRailpackSystemVars(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	var logs bytes.Buffer
	s := systemSpec(t, store.TypeApp)
	res, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	const sha = "abc1234000000000000000000000000000000000"
	if res.CommitSha != sha {
		t.Fatalf("CommitSha %q", res.CommitSha)
	}
	if s.SystemEnv["INFRAPILOT_GIT_COMMIT_SHA"] != "" {
		t.Fatal("BuildAndPush modified the caller's SystemEnv")
	}
	merged := map[string]string{
		"API_KEY": sentinel, "INFRAPILOT_SERVICE_ID": "svc1", "INFRAPILOT_DEPLOYMENT_ID": "dep1-long-deployment-id",
		"INFRAPILOT_PRIVATE_DOMAIN": "api.internal", "INFRAPILOT_GIT_BRANCH": "main", "INFRAPILOT_GIT_COMMIT_SHA": sha,
	}
	ids := slices.Sorted(maps.Keys(merged))

	p := callsNamed(r.FakeRunner, isPrepare)
	if len(p) != 1 {
		t.Fatalf("prepare calls: %d", len(p))
	}
	var envArgs []string
	for i, a := range p[0].Args {
		if a == "--env" {
			envArgs = append(envArgs, p[0].Args[i+1])
		}
	}
	if !slices.Equal(envArgs, ids) {
		t.Fatalf("prepare --env names %q", envArgs)
	}
	wantPrep := maps.Clone(merged)
	wantPrep["GITHUB_TOKEN"] = "ghp_tok3n"
	if !maps.Equal(p[0].Env, wantPrep) {
		t.Fatalf("prepare env %v", p[0].Env)
	}

	b := callsNamed(r.FakeRunner, isBuildx)
	if len(b) != 1 {
		t.Fatalf("buildx calls: %d", len(b))
	}
	var wantSecrets []string
	wantEnv := map[string]string{}
	for n, k := range ids {
		wantSecrets = append(wantSecrets, "id="+k+",env=CP_BUILD_SECRET_"+strconv.Itoa(n))
		wantEnv["CP_BUILD_SECRET_"+strconv.Itoa(n)] = merged[k]
	}
	if !slices.Equal(secretArgs(b[0].Args), wantSecrets) || !maps.Equal(b[0].Env, wantEnv) {
		t.Fatalf("buildx secrets %q env %v", secretArgs(b[0].Args), b[0].Env)
	}
	userOnly := SecretsHash(testHashKey, "svc1", []string{"API_KEY"}, merged)
	if got := argValue(b[0].Args, "secrets-hash="); got != userOnly {
		t.Fatalf("secrets-hash %q, want the owner's variables only %q", got, userOnly)
	}

	// The same build for another deployment and commit keeps the hash.
	r2 := newDetectRunner(t, "express", "express", nil)
	s2 := systemSpec(t, store.TypeApp)
	s2.SystemEnv["INFRAPILOT_DEPLOYMENT_ID"] = "dep2-long-deployment-id"
	if _, err := secretsBuilder(r2.FakeRunner, &logs).BuildAndPush(context.Background(), s2); err != nil {
		t.Fatal(err)
	}
	if got := argValue(callsNamed(r2.FakeRunner, isBuildx)[0].Args, "secrets-hash="); got != userOnly {
		t.Fatalf("secrets-hash changed with the deployment: %q", got)
	}
	if strings.Contains(logs.String(), sentinel) {
		t.Fatal("logged a value")
	}
}

// A Dockerfile build gets every system variable as a secret too; prepare
// never runs.
func TestBuildAndPushDockerfileSystemVars(t *testing.T) {
	r := newDetectRunner(t, "monorepo", "", map[string]string{"Dockerfile": "FROM busybox:1.36\n"})
	var logs bytes.Buffer
	s := systemSpec(t, store.TypeApp)
	if _, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	b := callsNamed(r.FakeRunner, isBuildx)
	if len(b) != 1 {
		t.Fatalf("buildx calls %d", len(b))
	}
	got := map[string]string{}
	for _, a := range secretArgs(b[0].Args) {
		id, env, _ := strings.Cut(strings.TrimPrefix(a, "id="), ",env=")
		got[id] = b[0].Env[env]
	}
	if got["INFRAPILOT_SERVICE_ID"] != "svc1" || got["INFRAPILOT_GIT_COMMIT_SHA"] != "abc1234000000000000000000000000000000000" ||
		got["INFRAPILOT_PRIVATE_DOMAIN"] != "api.internal" || got["API_KEY"] != sentinel || len(got) != 6 {
		t.Fatalf("buildx secrets %v", got)
	}
}

// A rev-parse that does not print a commit fails the build (fixed text).
func TestBuildAndPushCommitShaMustBeACommit(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	h := r.Handle
	r.Handle = func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "rev-parse" {
			return "not-a-sha\n", nil
		}
		return h(c)
	}
	var logs bytes.Buffer
	s := systemSpec(t, store.TypeApp)
	s.CommitSha, s.ImageTag = "main", "img:main" // the branch tip: checkoutRef runs no rev-parse
	_, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "rev-parse") {
		t.Fatalf("err %v", err)
	}
	if len(callsNamed(r.FakeRunner, isBuildx)) != 0 {
		t.Fatal("built without a commit")
	}
}
