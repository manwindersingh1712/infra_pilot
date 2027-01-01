package workflows

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// sentinelPW is a referenced database's password in these tests; it must
// never reach a log, an error or the worker log of the consumer.
const sentinelPW = "sentinel-ref-pw-4f2a" // gitleaks:allow

func seedVar(t *testing.T, e env, serviceID, key, value string) {
	t.Helper()
	enc, err := e.acts.Secrets.Encrypt(value)
	mustT(t, err)
	mustT(t, upsertErr(e.st.UpsertEnvVar(context.Background(), serviceID, key, enc)))
}

func addService(t *testing.T, e env, projectID, name, typ string) store.Service {
	t.Helper()
	var repo *string
	if store.NeedsRepo(typ) {
		r := "https://github.com/example/x.git"
		repo = &r
	}
	svc, err := e.st.CreateService(context.Background(), store.NewService{ProjectID: projectID, Name: name, ServiceType: typ, RepoURL: repo, Branch: "main"})
	mustT(t, err)
	return svc
}

// refJob is an app job with a built image in a project that also has a
// postgres "db" with sentinelPW as its password.
func refJob(t *testing.T, e env) (store.Job, store.Service) {
	t.Helper()
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	db := addService(t, e, j.ProjectID, "db", store.TypePostgres)
	seedVar(t, e, db.ID, store.PostgresPasswordEnv, sentinelPW)
	return j, db
}

func appErrOf(t *testing.T, err error) *temporal.ApplicationError {
	t.Helper()
	var ae *temporal.ApplicationError
	if !errors.As(err, &ae) {
		t.Fatalf("not an application error: %v", err)
	}
	return ae
}

func mustEnc(t *testing.T, e env, v string) string {
	t.Helper()
	enc, err := e.acts.Secrets.Encrypt(v)
	mustT(t, err)
	return enc
}

// The running container gets the resolved values; the reference is
// resolved against the same project's live service by slug.
func TestRunContainerResolvesReferences(t *testing.T) {
	e := newEnv(t)
	j, _ := refJob(t, e)
	ctx := context.Background()
	_, err := e.st.SetProjectVar(ctx, j.ProjectID, "REGION", mustEnc(t, e, "eu-west"))
	mustT(t, err)
	seedVar(t, e, j.ServiceID, "DATABASE_URL", "${{db.DATABASE_URL}}")
	seedVar(t, e, j.ServiceID, "CUSTOM", "postgres://${{ db.PGUSER }}:${{db.PGPASSWORD}}@${{db.PGHOST}}/x?r=${{shared.REGION}}")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	env := e.docker.specs[0].Env
	if env["DATABASE_URL"] != "postgresql://postgres:"+sentinelPW+"@db.internal:5432/app" {
		t.Fatalf("DATABASE_URL %q", env["DATABASE_URL"])
	}
	if env["CUSTOM"] != "postgres://postgres:"+sentinelPW+"@db.internal/x?r=eu-west" {
		t.Fatalf("CUSTOM %q", env["CUSTOM"])
	}
	if strings.Contains(e.logBuf.String(), sentinelPW) {
		t.Fatalf("worker log holds the password: %s", e.logBuf.String())
	}
}

// An unknown service (typo, another project's slug, a deleted service) or an
// unknown variable fails non-retryable before the image pull, naming keys
// only; a database never deployed has its own error.
func TestRunContainerReferenceErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, e env, j store.Job) string // the value to set
		typ   string
		msg   string
	}{
		{"unknown service", func(*testing.T, env, store.Job) string { return "${{nope.X}}" }, "UnknownReference", "unknown_reference: REF -> nope.X"},
		{"unknown variable", func(*testing.T, env, store.Job) string { return "${{db.NOPE}}" }, "UnknownReference", "unknown_reference: REF -> db.NOPE"},
		{"another project's slug", func(t *testing.T, e env, _ store.Job) string {
			other := testutil.Seed(t, e.st, store.TypeRedis)
			addService(t, e, other.ProjectID, "cache", store.TypeRedis)
			return "${{cache.REDISHOST}}"
		}, "UnknownReference", "unknown_reference: REF -> cache.REDISHOST"},
		{"deleted service", func(t *testing.T, e env, j store.Job) string {
			gone := addService(t, e, j.ProjectID, "gone", store.TypeRedis)
			mustT(t, e.st.SoftDeleteService(context.Background(), gone.ID))
			return "${{gone.REDISHOST}}"
		}, "UnknownReference", "unknown_reference: REF -> gone.REDISHOST"},
		{"not deployed yet", func(t *testing.T, e env, j store.Job) string {
			addService(t, e, j.ProjectID, "fresh", store.TypeMySQL)
			return "${{fresh.MYSQL_URL}}"
		}, "UnresolvedReference", "unresolved_reference: REF -> fresh.MYSQL_URL (fresh has not been deployed yet; deploy it first)"},
		{"shared unknown", func(*testing.T, env, store.Job) string { return "${{shared.NOPE}}" }, "UnknownReference", "unknown_reference: REF -> shared.NOPE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			w := &buildLogWriter{}
			e.acts.BuildLogs = w
			j, _ := refJob(t, e)
			seedVar(t, e, j.ServiceID, "REF", c.setup(t, e, j))
			seedVar(t, e, j.ServiceID, "OK", "${{db.PGPASSWORD}}")
			_, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
			ae := appErrOf(t, err)
			if !ae.NonRetryable() || ae.Type() != c.typ || !strings.Contains(err.Error(), c.msg) {
				t.Fatalf("err %v (type %s)", err, ae.Type())
			}
			if strings.Contains(err.Error(), sentinelPW) {
				t.Fatalf("error holds the password: %v", err)
			}
			if len(e.docker.calls) != 0 {
				t.Fatalf("docker called before the reference failed: %v", e.docker.calls)
			}
			lines := entriesOf(w, sourceSystem)
			if len(lines) != 1 || !strings.HasPrefix(lines[0], "[error] Variable REF references ") ||
				!strings.Contains(lines[0], "["+strings.SplitN(c.msg, ":", 2)[0]+"]") || strings.Contains(lines[0], sentinelPW) {
				t.Fatalf("system lines %q", lines)
			}
		})
	}
}

// The resolver reads ${{shared.VAR}} as a project variable even if a row
// somehow holds the slug "shared" (P2-1 ruling 2, defence in depth).
func TestSharedNamespaceNeverAService(t *testing.T) {
	e := newEnv(t)
	j, _ := refJob(t, e)
	ctx := context.Background()
	impostor := addService(t, e, j.ProjectID, "impostor", store.TypeApp)
	_, err := pool.Exec(ctx, `UPDATE "Service" SET "slug" = 'shared' WHERE "id" = $1`, impostor.ID)
	mustT(t, err)
	seedVar(t, e, impostor.ID, "KEY", "from-the-service")
	_, err = e.st.SetProjectVar(ctx, j.ProjectID, "KEY", mustEnc(t, e, "from-the-project"))
	mustT(t, err)
	seedVar(t, e, j.ServiceID, "K", "${{shared.KEY}}")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if got := e.docker.specs[0].Env["K"]; got != "from-the-project" {
		t.Fatalf("K = %q", got)
	}
}

// A nested reference is used as written and adds a deployment warning.
func TestNestedReferenceWarning(t *testing.T) {
	e := newEnv(t)
	j, db := refJob(t, e)
	seedVar(t, e, db.ID, "NESTED", "${{other.X}}")
	seedVar(t, e, j.ServiceID, "N", "${{db.NESTED}}")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if got := e.docker.specs[0].Env["N"]; got != "${{other.X}}" {
		t.Fatalf("N = %q", got)
	}
	d, err := e.st.GetDeployment(context.Background(), j.DeploymentID)
	mustT(t, err)
	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], "db.NESTED") {
		t.Fatalf("warnings %q", d.Warnings)
	}
}

// STAFF-2 (a): the build gets the resolved env, and the referenced
// password is scrubbed from the build log though no variable holds it alone.
func TestBuildImageResolvesAndScrubsReferences(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	e.acts.BuildLogsFull = true
	j, _ := refJob(t, e)
	seedVar(t, e, j.ServiceID, "DATABASE_URL", "${{db.DATABASE_URL}}")
	seedVar(t, e, j.ServiceID, "PGPASS", "${{db.PGPASSWORD}}x") // the password alone is in no value
	e.builder.lines = []string{"[build] connecting with " + sentinelPW}
	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
		t.Fatal(err)
	}
	s := e.builder.specs[0]
	if s.BuildEnv["DATABASE_URL"] != "postgresql://postgres:"+sentinelPW+"@db.internal:5432/app" || !slices.Contains(s.ScrubValues, sentinelPW) {
		t.Fatalf("build env %q scrub %d values", s.BuildEnv["DATABASE_URL"], len(s.ScrubValues))
	}
	msgs := w.messages()
	if len(msgs) == 0 {
		t.Fatal("no build log")
	}
	for _, m := range msgs {
		if strings.Contains(m, sentinelPW) {
			t.Fatalf("build log holds the password: %q", m)
		}
	}
}

// A failing reference fails the build before anything is built.
func TestBuildImageUnknownReference(t *testing.T) {
	e := newEnv(t)
	j, _ := refJob(t, e)
	seedVar(t, e, j.ServiceID, "X", "${{nope.Y}}")
	_, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID})
	if ae := appErrOf(t, err); !ae.NonRetryable() || ae.Type() != "UnknownReference" {
		t.Fatalf("err %v", err)
	}
	if len(e.builder.specs) != 0 {
		t.Fatal("built anyway")
	}
}

// STAFF-2 (a): the pre-deploy log masks the referenced password.
func TestPreDeployScrubsReferencedPassword(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	j, _ := refJob(t, e)
	j.Settings.PreDeployCommand = strp("migrate")
	seedVar(t, e, j.ServiceID, "DATABASE_URL", "${{db.DATABASE_URL}}")
	e.docker.onceOut = "password is " + sentinelPW + "\n"
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if got := e.docker.onceSpecs[0].Env["DATABASE_URL"]; !strings.Contains(got, sentinelPW) {
		t.Fatalf("pre-deploy env %q", got)
	}
	got := strings.Join(entriesOf(w, "predeploy"), "\n")
	if strings.Contains(got, sentinelPW) || !strings.Contains(got, "password is [redacted]") {
		t.Fatalf("pre-deploy log:\n%s", got)
	}
}

// Plan 4 P2-6 SEC-1: a value that resolves past 32 KiB fails the deploy
// non-retryable (ReferenceTooLarge), before any docker call, with one
// system [error] line naming the key only.
func TestRunContainerReferenceTooLarge(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	j, _ := refJob(t, e)
	ctx := context.Background()
	_, err := e.st.SetProjectVar(ctx, j.ProjectID, "BIG", mustEnc(t, e, strings.Repeat("s", 20<<10)))
	mustT(t, err)
	seedVar(t, e, j.ServiceID, "HUGE", "${{shared.BIG}}${{shared.BIG}}")
	_, err = e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"})
	ae := appErrOf(t, err)
	if !ae.NonRetryable() || ae.Type() != "ReferenceTooLarge" || !strings.Contains(err.Error(), "reference_too_large: HUGE") {
		t.Fatalf("err %v (type %s)", err, ae.Type())
	}
	if len(e.docker.calls) != 0 {
		t.Fatalf("docker called: %v", e.docker.calls)
	}
	lines := entriesOf(w, sourceSystem)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "[error] Variable HUGE is longer than 32 KiB") || strings.Contains(lines[0], "sss") {
		t.Fatalf("system lines %q", lines)
	}
}

// GATE-SEC-1: a deploy decrypts only the variables its references name (and
// a referenced database's password), never every shared variable of the
// project or every variable of a referenced service. A row that cannot be
// decrypted and is not referenced therefore does not fail the deploy.
func TestRunContainerDecryptsOnlyReferencedKeys(t *testing.T) {
	e := newEnv(t)
	j, db := refJob(t, e)
	ctx := context.Background()
	const broken = "enc:v1:not-a-ciphertext"
	api := addService(t, e, j.ProjectID, "api", store.TypeApp)
	seedVar(t, e, api.ID, "TOKEN_NAME", "api-token-name")
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, api.ID, "OTHER", broken)))
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, db.ID, "UNRELATED", broken)))
	_, err := e.st.SetProjectVar(ctx, j.ProjectID, "REGION", mustEnc(t, e, "eu-west"))
	mustT(t, err)
	_, err = e.st.SetProjectVar(ctx, j.ProjectID, "UNUSED", broken)
	mustT(t, err)
	seedVar(t, e, j.ServiceID, "DATABASE_URL", "${{db.DATABASE_URL}}")
	seedVar(t, e, j.ServiceID, "T", "${{api.TOKEN_NAME}}/${{shared.REGION}}")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	env := e.docker.specs[0].Env
	if env["DATABASE_URL"] != "postgresql://postgres:"+sentinelPW+"@db.internal:5432/app" || env["T"] != "api-token-name/eu-west" {
		t.Fatalf("env %q %q", env["DATABASE_URL"], env["T"])
	}

	// A referenced row that cannot be decrypted still fails (key named).
	seedVar(t, e, j.ServiceID, "U", "${{shared.UNUSED}}")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); err == nil || !strings.Contains(err.Error(), "UNUSED") {
		t.Fatalf("err %v", err)
	}
}
