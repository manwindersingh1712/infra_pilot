package workflows

import (
	"context"
	"maps"
	"strings"
	"testing"

	"infrapilot/internal/published"
	"infrapilot/internal/store"
)

// Plan 4 P2-2: every system variable of a service built from a repo.
func TestSystemVarsRepoService(t *testing.T) {
	job := store.Job{
		DeploymentID: "dep1", ServiceID: "svc1", ProjectID: "proj1", ServiceType: store.TypeApp,
		ServiceName: "My API", Slug: "my-api", Branch: "release/1", CommitSha: "release/1",
		GitCommitSha: "0123456789abcdef0123456789abcdef01234567", // gitleaks:allow (test commit sha)
	}
	got := SystemVars(job, "svc1.example.com", PrivateDomain(job.Slug))
	want := map[string]string{
		"INFRAPILOT_SERVICE_ID":     "svc1",
		"INFRAPILOT_SERVICE_NAME":   "My API",
		"INFRAPILOT_PROJECT_ID":     "proj1",
		"INFRAPILOT_DEPLOYMENT_ID":  "dep1",
		"INFRAPILOT_GIT_COMMIT_SHA": "0123456789abcdef0123456789abcdef01234567", // gitleaks:allow (test commit sha)
		"INFRAPILOT_GIT_BRANCH":     "release/1",
		"INFRAPILOT_PUBLIC_DOMAIN":  "svc1.example.com",
		"INFRAPILOT_PRIVATE_DOMAIN": "my-api.internal",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	for k := range got {
		if !store.IsSystemVarKey(k) {
			t.Fatalf("%s is not a reserved system name", k)
		}
	}
}

// The commit: the build's resolved HEAD, else a requested hex commit
// (lower-cased), else absent (a branch name or HEAD is not a commit).
func TestSystemVarsCommitSha(t *testing.T) {
	for _, c := range []struct{ resolved, requested, want string }{
		{"", "ABCDEF1", "abcdef1"},
		{"", "main", ""},
		{"", "HEAD", ""},
		{"", "0123456789abcdef0123456789abcdef012345678", ""},                                               // 41 hex: not a commit; gitleaks:allow (test vector)
		{"fedcba9876543210fedcba9876543210fedcba98", "abcdef1", "fedcba9876543210fedcba9876543210fedcba98"}, // gitleaks:allow (test commit sha)
	} {
		job := store.Job{ServiceType: store.TypeApp, CommitSha: c.requested, GitCommitSha: c.resolved, Branch: "main"}
		got, ok := SystemVars(job, "", "")["INFRAPILOT_GIT_COMMIT_SHA"]
		if got != c.want || ok != (c.want != "") {
			t.Fatalf("%+v: got %q (present %v)", c, got, ok)
		}
	}
}

// A managed database has no route and no repo: no public domain and no git
// variables; an image service has no git variables. A job without a slug
// (loaded before P2-2) gets no private domain rather than ".internal".
func TestSystemVarsOmitsWhatDoesNotApply(t *testing.T) {
	redis := SystemVars(store.Job{DeploymentID: "d", ServiceID: "s", ProjectID: "p", ServiceType: store.TypeRedis,
		ServiceName: "redis", Slug: "redis", Branch: "main", CommitSha: "latest"}, "", PrivateDomain("redis"))
	if !maps.Equal(redis, map[string]string{
		"INFRAPILOT_SERVICE_ID": "s", "INFRAPILOT_SERVICE_NAME": "redis", "INFRAPILOT_PROJECT_ID": "p",
		"INFRAPILOT_DEPLOYMENT_ID": "d", "INFRAPILOT_PRIVATE_DOMAIN": "redis.internal",
	}) {
		t.Fatalf("redis %v", redis)
	}
	img := SystemVars(store.Job{ServiceType: store.TypeImage, SourceImage: strp("nginx:alpine"), Branch: "main",
		CommitSha: "abcdef1"}, "s.localhost", "")
	for _, k := range []string{"INFRAPILOT_GIT_BRANCH", "INFRAPILOT_GIT_COMMIT_SHA", "INFRAPILOT_PRIVATE_DOMAIN", "INFRAPILOT_SERVICE_NAME"} {
		if _, ok := img[k]; ok {
			t.Fatalf("image service has %s: %v", k, img)
		}
	}
	if img["INFRAPILOT_PUBLIC_DOMAIN"] != "s.localhost" {
		t.Fatalf("image %v", img)
	}
	if PrivateDomain("") != "" {
		t.Fatal("empty slug must give no private domain")
	}
}

func TestPublicDomainOf(t *testing.T) {
	for in, want := range map[string]string{
		"http://abc.localhost":         "abc.localhost",
		"http://abc.example.com:8080":  "abc.example.com",
		"https://abc.apps.example.com": "abc.apps.example.com",
		"":                             "",
		"::not a url":                  "",
	} {
		if got := publicDomainOf(in); got != want {
			t.Fatalf("publicDomainOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// seedLegacySpoof stores a Node-era INFRAPILOT_ row (the API refuses new
// ones) and an ordinary variable.
func seedLegacySpoof(t *testing.T, e env, serviceID string) {
	t.Helper()
	ctx := context.Background()
	for k, v := range map[string]string{
		"INFRAPILOT_SERVICE_ID": "spoofed-id", "INFRAPILOT_PUBLIC_DOMAIN": "evil.example",
		"INFRAPILOT_CUSTOM": "old", "infrapilot_lower": "old", "FOO": "bar",
	} {
		enc, err := e.acts.Secrets.Encrypt(v)
		mustT(t, err)
		mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, serviceID, k, enc)))
	}
}

func wantSystemVars(t *testing.T, env map[string]string, j store.Job, public string) {
	t.Helper()
	want := map[string]string{
		"INFRAPILOT_SERVICE_ID": j.ServiceID, "INFRAPILOT_SERVICE_NAME": "svc", "INFRAPILOT_PROJECT_ID": j.ProjectID,
		"INFRAPILOT_DEPLOYMENT_ID": j.DeploymentID, "INFRAPILOT_PRIVATE_DOMAIN": "svc.internal",
	}
	if public != "" {
		want["INFRAPILOT_PUBLIC_DOMAIN"] = public
	}
	for k, v := range want {
		if env[k] != v {
			t.Fatalf("%s = %q, want %q (env keys %v)", k, env[k], v, keysOf(env))
		}
	}
	if public == "" {
		if _, ok := env["INFRAPILOT_PUBLIC_DOMAIN"]; ok {
			t.Fatalf("INFRAPILOT_PUBLIC_DOMAIN set: %q", env["INFRAPILOT_PUBLIC_DOMAIN"])
		}
	}
	// A Node-era row in the namespace never gets through, whatever its case.
	for _, k := range []string{"INFRAPILOT_CUSTOM", "infrapilot_lower"} {
		if _, ok := env[k]; ok {
			t.Fatalf("Node-era %s passed through", k)
		}
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The run container gets every system variable; they override a Node-era
// row of the same name; the owner's other variables stay.
func TestRunContainerSystemVarsOverrideUserRows(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	j.GitCommitSha = "0123456789abcdef0123456789abcdef01234567" // set by the build step; gitleaks:allow (test commit sha)
	seedLegacySpoof(t, e, j.ServiceID)
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	env := e.docker.specs[0].Env
	wantSystemVars(t, env, j, j.ServiceID+".localhost")
	if env["INFRAPILOT_GIT_BRANCH"] != "main" || env["INFRAPILOT_GIT_COMMIT_SHA"] != j.GitCommitSha ||
		env["FOO"] != "bar" || env["PORT"] != "8080" {
		t.Fatalf("env %v", env)
	}
}

// A job loaded before P2-2 (an in-flight deploy across the upgrade) has no
// name or slug in its history: the activity reads them from the store.
func TestRunContainerSystemVarsForJobWithoutSlug(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	j.ServiceName, j.Slug = "", ""
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	wantSystemVars(t, e.docker.specs[0].Env, j, j.ServiceID+".localhost")
	// "main" is a branch, not a commit, and no build resolved one.
	if _, ok := e.docker.specs[0].Env["INFRAPILOT_GIT_COMMIT_SHA"]; ok {
		t.Fatalf("commit sha set from a branch name: %v", e.docker.specs[0].Env)
	}
}

// A managed database gets the identity variables and its private domain, no
// public domain and no git variables; a Node-era row is overridden too.
func TestRunContainerManagedSystemVars(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeRedis)
	e.run(t, e.acts.EnsureCredentials, j)
	seedLegacySpoof(t, e, j.ServiceID)
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "cp-vol-" + j.ServiceID}); err != nil {
		t.Fatal(err)
	}
	env := e.docker.specs[0].Env
	wantSystemVars(t, env, j, "")
	for k := range env {
		if strings.HasPrefix(k, "INFRAPILOT_GIT_") {
			t.Fatalf("managed DB got %s", k)
		}
	}
	if len(env["REDIS_PASSWORD"]) != 32 {
		t.Fatalf("env %v", keysOf(env))
	}
}

// The pre-deploy command sees the same system variables as the app; their
// values are not scrubbed from its output (they are not secrets), the
// owner's are.
func TestPreDeploySystemVars(t *testing.T) {
	const secret = "postgres://u:sentinel-secret-2@db/x"
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	j := preDeployJob(t, e, secret)
	seedLegacySpoof(t, e, j.ServiceID)
	e.docker.onceOut = "deploying " + j.DeploymentID + " with " + secret + "\n"
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	env := e.docker.onceSpecs[0].Env
	wantSystemVars(t, env, j, j.ServiceID+".localhost")
	if env["DATABASE_URL"] != secret || env["FOO"] != "bar" {
		t.Fatalf("env %v", keysOf(env))
	}
	got := strings.Join(entriesOf(w, "predeploy"), "\n")
	if !strings.Contains(got, "deploying "+j.DeploymentID+" with [redacted]") {
		t.Fatalf("pre-deploy log:\n%s", got)
	}
}

// The build gets the system variables apart from the owner's (Spec.SystemEnv,
// never scrubbed, not in the secrets-hash) and asks the builder to fill
// INFRAPILOT_GIT_COMMIT_SHA with the commit it checked out; that commit
// travels to the deploy phase in BuildOutput.
func TestBuildImageSystemVars(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	seedLegacySpoof(t, e, j.ServiceID)
	const sha = "fedcba9876543210fedcba9876543210fedcba98" // gitleaks:allow (test commit sha)
	e.builder.res.CommitSha = sha
	val, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if err != nil {
		t.Fatal(err)
	}
	var out BuildOutput
	mustT(t, val.Get(&out))
	if out.CommitSha != sha {
		t.Fatalf("out.CommitSha %q", out.CommitSha)
	}
	s := e.builder.specs[0]
	wantSystemVars(t, s.SystemEnv, j, j.ServiceID+".localhost")
	if s.SystemEnv["INFRAPILOT_GIT_BRANCH"] != "main" || s.CommitShaEnv != "INFRAPILOT_GIT_COMMIT_SHA" {
		t.Fatalf("system env %v, commit env %q", s.SystemEnv, s.CommitShaEnv)
	}
	if s.BuildEnv["FOO"] != "bar" {
		t.Fatalf("build env keys %v", keysOf(s.BuildEnv))
	}
	for k := range s.BuildEnv {
		if store.IsSystemVarKey(k) {
			t.Fatalf("Node-era %s reached the build env", k)
		}
	}
}

// STAFF-1: a Node-era service name with control characters (line breaks
// included, which the runtime refuses in an env value) keeps the variable,
// each control character turned into a space.
func TestSystemVarsServiceNameControlChars(t *testing.T) {
	for in, want := range map[string]string{
		"api\nworker":    "api worker",
		"a\r\nb\tc\x00d": "a  b c d",
		"x\u0085y\x7fz":  "x y z",
		"bad\xffutf8":    "bad\uFFFDutf8",
		"plain name":     "plain name",
	} {
		got := SystemVars(store.Job{ServiceType: store.TypeApp, ServiceName: in}, "", "")[VarServiceName]
		if got != want {
			t.Fatalf("%q: got %q, want %q", in, got, want)
		}
	}
}

// STAFF-2: INFRAPILOT_GIT_BRANCH names the branch the build used: the
// configured branch for the tip (empty ref, the branch, HEAD, the legacy
// "main" default) or a commit; the requested ref when it is another branch
// name; absent when neither is a valid branch name.
func TestSystemVarsGitBranch(t *testing.T) {
	for _, c := range []struct{ branch, ref, want string }{
		{"develop", "", "develop"},
		{"develop", "develop", "develop"},
		{"develop", "HEAD", "develop"},
		{"develop", "main", "develop"},
		{"develop", "abcdef1", "develop"},
		{"develop", "feature-x", "feature-x"},
		{"develop", "feature/y", "feature/y"},
		{"develop", "v1.2.3", "v1.2.3"},
		{"develop", "bad..ref", ""},
		{"bad\nbranch", "", ""},
	} {
		job := store.Job{ServiceType: store.TypeApp, Branch: c.branch, CommitSha: c.ref}
		got, ok := SystemVars(job, "", "")[VarGitBranch]
		if got != c.want || ok != (c.want != "") {
			t.Fatalf("%+v: got %q (present %v)", c, got, ok)
		}
	}
}

// STAFF-4: the system values win over the owner's in the container and
// pre-deploy env (appEnv) and in a managed database's env (managedEnv).
// decryptedEnv drops such rows first, so this calls the merges directly.
func TestSystemVarsWinTheMerge(t *testing.T) {
	owner := map[string]string{"INFRAPILOT_SERVICE_ID": "spoof", "FOO": "bar"}
	sys := map[string]string{"INFRAPILOT_SERVICE_ID": "real"}
	env, _, err := appEnv(store.Job{ServiceType: store.TypeApp}, owner, sys)
	if err != nil {
		t.Fatal(err)
	}
	if env["INFRAPILOT_SERVICE_ID"] != "real" || env["FOO"] != "bar" {
		t.Fatalf("appEnv %v", env)
	}
	m := Managed[store.TypeRedis]
	menv := managedEnv(m, owner, sys)
	if menv["INFRAPILOT_SERVICE_ID"] != "real" || menv["FOO"] != "bar" {
		t.Fatalf("managedEnv %v", menv)
	}
	if owner["INFRAPILOT_SERVICE_ID"] != "spoof" {
		t.Fatal("caller's map modified")
	}
}

// Plan 4 P2-5: PublishedVars are the published package's variables as a map,
// and that package agrees with the image each managed type runs (port, user,
// database), so the URL the Connect tab shows is the one the container answers.
func TestPublishedVars(t *testing.T) {
	svc := store.Service{ServiceType: store.TypePostgres, Slug: "db"}
	got := PublishedVars(svc, "p@ss") // gitleaks:allow
	if got["DATABASE_URL"] != "postgresql://postgres:p%40ss@db.internal:5432/app" || got["PGPASSWORD"] != "p@ss" || len(got) != 6 {
		t.Fatalf("postgres: %v", got)
	}
	if got := PublishedVars(store.Service{ServiceType: store.TypeApp, Slug: "api"}, "x"); len(got) != 0 {
		t.Fatalf("app: %v", got)
	}
	if got := PublishedVars(store.Service{ServiceType: store.TypeRedis, Slug: "r"}, ""); got["REDIS_URL"] != "" || got["REDISHOST"] != "r.internal" {
		t.Fatalf("no password: %v", got)
	}
	for typ, m := range Managed {
		if published.PortNumber(typ) != m.Port {
			t.Errorf("%s: published port %d, image port %d", typ, published.PortNumber(typ), m.Port)
		}
		if typ == store.TypeMongoDB && published.User(typ) != m.Env["MONGO_INITDB_ROOT_USERNAME"] {
			t.Errorf("mongo user %q", published.User(typ))
		}
		if typ == store.TypePostgres && (published.User(typ) != m.Env["POSTGRES_USER"] || published.Database(typ) != m.Env["POSTGRES_DB"]) {
			t.Errorf("postgres user/db %q %q", published.User(typ), published.Database(typ))
		}
		if typ == store.TypeMySQL && published.Database(typ) != m.Env["MYSQL_DATABASE"] {
			t.Errorf("mysql db %q", published.Database(typ))
		}
	}
	if PrivateDomain("api") != published.PrivateDomain("api") || PrivateDomain("") != "" {
		t.Error("private domains differ")
	}
}
