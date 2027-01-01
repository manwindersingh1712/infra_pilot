package workflows

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"

	"infrapilot/internal/store"
)

// Plan 4 P2-4: the managed Postgres and MySQL entries.
func TestManagedPostgresMySQLEntries(t *testing.T) {
	pg, ok := Managed[store.TypePostgres]
	if !ok || pg.Image != "postgres:16" || pg.Port != 5432 || pg.PasswordEnv != store.PostgresPasswordEnv ||
		pg.DataDir != "/var/lib/postgresql/data" || pg.Env["PGDATA"] != "/var/lib/postgresql/data/pgdata" ||
		pg.Env["POSTGRES_USER"] != "postgres" || pg.Env["POSTGRES_DB"] != "app" {
		t.Fatalf("postgres = %+v", pg)
	}
	if !slices.Equal(pg.ReadyCmd, []string{"pg_isready", "-U", "postgres", "-h", "127.0.0.1"}) {
		t.Fatalf("postgres ReadyCmd = %q", pg.ReadyCmd)
	}
	my, ok := Managed[store.TypeMySQL]
	if !ok || my.Image != "mysql:8.4" || my.Port != 3306 || my.PasswordEnv != store.MySQLPasswordEnv ||
		my.DataDir != "/var/lib/mysql" || my.Env["MYSQL_DATABASE"] != "app" {
		t.Fatalf("mysql = %+v", my)
	}
	// MySQL's ReadyCmd (no password, no shell) is TestMySQLReadyCmdHasNoPassword.
	for typ, m := range Managed {
		if store.ReservedEnvKey(typ, m.PasswordEnv) != true {
			t.Errorf("%s: %s is not a reserved env key", typ, m.PasswordEnv)
		}
		if len(m.CapAdd) == 0 {
			t.Errorf("%s: no capability set", typ)
		}
	}
}

// SEC-1: a postgres/mysql password set by someone else is replaced while no
// deployment of the service has started a database on its volume, with a
// WARN that never holds the value; once one has, it is kept.
func TestEnsureCredentialsPostgresMySQLOwnerSetPassword(t *testing.T) {
	ctx := context.Background()
	const ownerValue = "owner-chosen-pw-123" // gitleaks:allow
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL} {
		key := Managed[typ].PasswordEnv

		// First deploy: generated.
		e := newEnv(t)
		j := e.job(t, typ)
		if err := e.acts.EnsureCredentials(ctx, j); err != nil {
			t.Fatal(err)
		}
		gen := decryptedEnv(t, e, j.ServiceID)[key]
		if len(gen) != 32 {
			t.Fatalf("%s: generated %q", typ, gen)
		}
		// The next deployment (this one left queued and may have run initdb
		// with it) keeps it.
		mustT(t, e.st.SetDeploymentStatus(ctx, j.DeploymentID, store.StatusDeployed))
		next, err := e.st.CreateDeployment(ctx, j.ServiceID, "latest")
		mustT(t, err)
		j2, err := e.st.GetJob(ctx, next.ID)
		mustT(t, err)
		if err := e.acts.EnsureCredentials(ctx, j2); err != nil || decryptedEnv(t, e, j.ServiceID)[key] != gen {
			t.Fatalf("%s: a generated password must be kept (err %v)", typ, err)
		}

		// Owner-set, nothing started yet: replaced, WARN without the value.
		e = newEnv(t)
		j = e.job(t, typ)
		enc, _ := e.acts.Secrets.Encrypt(ownerValue)
		mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, key, enc)))
		if err := e.acts.EnsureCredentials(ctx, j); err != nil {
			t.Fatal(err)
		}
		got := decryptedEnv(t, e, j.ServiceID)[key]
		if got == ownerValue || len(got) != 32 {
			t.Fatalf("%s: owner-set password not replaced: %q", typ, got)
		}
		logs := e.logBuf.String()
		if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, key) || strings.Contains(logs, ownerValue) {
			t.Fatalf("%s: log %q", typ, logs)
		}
		// A retry inside the same deployment may replace it again (nothing
		// has run with it), but always leaves a non-empty generated value.
		if err := e.acts.EnsureCredentials(ctx, j); err != nil {
			t.Fatal(err)
		}
		if again := decryptedEnv(t, e, j.ServiceID)[key]; len(again) != 32 {
			t.Fatalf("%s: after a retry %q", typ, again)
		}

		// Owner-set, an earlier deployment reached deployed: kept.
		for _, status := range []string{store.StatusDeployed, store.StatusFailed} {
			e = newEnv(t)
			j = e.job(t, typ)
			earlier, err := e.st.CreateDeployment(ctx, j.ServiceID, "latest")
			mustT(t, err)
			mustT(t, e.st.SetDeploymentStatus(ctx, earlier.ID, status))
			mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, key, enc)))
			if err := e.acts.EnsureCredentials(ctx, j); err != nil {
				t.Fatal(err)
			}
			if got := decryptedEnv(t, e, j.ServiceID)[key]; got != ownerValue {
				t.Fatalf("%s after a %s deployment: password replaced", typ, status)
			}
		}
	}
	// Redis and Mongo keep an owner-set non-empty password (unchanged rule).
	e := newEnv(t)
	j := e.job(t, store.TypeRedis)
	enc, _ := e.acts.Secrets.Encrypt(ownerValue)
	mustT(t, upsertErr(e.st.UpsertEnvVar(ctx, j.ServiceID, store.RedisPasswordEnv, enc)))
	mustT(t, e.acts.EnsureCredentials(ctx, j))
	if decryptedEnv(t, e, j.ServiceID)[store.RedisPasswordEnv] != ownerValue {
		t.Fatal("redis: owner-set password replaced")
	}
}

// Health of a managed Postgres/MySQL: the TCP probe, then the image's ready
// command through docker exec until it succeeds.
func TestWaitHealthyManagedReadyCmd(t *testing.T) {
	e := newEnv(t)
	e.docker.execFail = 2
	in := WaitInput{Network: "n", Host: "cp-d1", Port: 5432, ServiceType: store.TypePostgres}
	if _, err := e.run(t, e.acts.WaitHealthy, in); err != nil {
		t.Fatal(err)
	}
	var execs int
	for _, c := range e.docker.calls {
		if strings.HasPrefix(c, "exec ") {
			execs++
			if c != "exec cp-d1 pg_isready -U postgres -h 127.0.0.1" {
				t.Fatalf("exec call %q", c)
			}
		}
	}
	if execs != 3 {
		t.Fatalf("calls = %v", e.docker.calls)
	}

	// STAFF-5: the ready command never runs while the TCP probe fails.
	e = newEnv(t)
	e.docker.probeFail = 2
	if _, err := e.run(t, e.acts.WaitHealthy, in); err != nil {
		t.Fatal(err)
	}
	firstExec := slices.IndexFunc(e.docker.calls, func(c string) bool { return strings.HasPrefix(c, "exec ") })
	probes := 0
	for _, c := range e.docker.calls[:max(firstExec, 0)] {
		if strings.HasPrefix(c, "probe") {
			probes++
		}
	}
	if firstExec < 0 || probes != 3 {
		t.Fatalf("want 3 probes (2 failed, 1 ok) before the first exec; calls = %v", e.docker.calls)
	}

	// Never ready: a fixed sentence, no command output, and the same sentence
	// in the tenant's system log.
	e = newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	e.docker.execFail = -1
	in.ServiceType, in.Port, in.DeploymentID = store.TypeMySQL, 3306, "d1"
	_, err := e.run(t, e.acts.WaitHealthy, in)
	if err == nil || !strings.Contains(err.Error(), "health check failed: the database accepts connections on port 3306 but did not report ready within") {
		t.Fatalf("err = %v", err)
	}
	got := entriesOf(w, "system")
	if len(got) != 1 || !strings.HasPrefix(got[0], "[error] Health check failed: the database accepts connections on port 3306 but did not report ready within") || !strings.HasSuffix(got[0], tagHealthFailed) {
		t.Fatalf("system log %q", got)
	}

	// Redis, Mongo and apps: no ready command.
	for _, typ := range []string{store.TypeRedis, store.TypeMongoDB, store.TypeApp, ""} {
		e = newEnv(t)
		e.docker.execFail = -1
		if _, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 6379, ServiceType: typ}); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if slices.ContainsFunc(e.docker.calls, func(c string) bool { return strings.HasPrefix(c, "exec ") }) {
			t.Fatalf("%s: calls = %v", typ, e.docker.calls)
		}
	}
}

// A postgres/mysql deploy takes the managed path (no build, credentials and
// volume first) and WaitHealthy gets the service type for the ready command.
func TestDeployPostgresMySQLManagedPath(t *testing.T) {
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL} {
		env, tr := newWorkflowEnv(), &trace{}
		var a *Activities
		var wait WaitInput
		env.OnActivity(a.WaitHealthy, mock.Anything, mock.Anything).Return(func(_ context.Context, in WaitInput) (WaitResult, error) {
			tr.rec("healthy", in)
			wait = in
			return WaitResult{Port: in.Port}, nil
		}).Once()
		job := managedJob()
		job.ServiceType = typ
		mockAll(env, tr, job)
		env.ExecuteWorkflow(DeployWorkflow, "d1")
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		want := []string{"claim:deploying", "network", "credentials", "volume", "retire", "run", "healthy", "deployed", "logs"}
		if got := tr.get(); !slices.Equal(got, want) {
			t.Fatalf("%s steps:\n got %v\nwant %v", typ, got, want)
		}
		if wait.ServiceType != typ || wait.Discover || wait.Path != "" {
			t.Fatalf("%s: WaitHealthy input %+v", typ, wait)
		}
	}
}

// SEC-1 (review round 1): MySQL's ready command carries no password and
// runs without a shell.
func TestMySQLReadyCmdHasNoPassword(t *testing.T) {
	want := []string{"mysqladmin", "ping", "-h", "127.0.0.1", "--silent"}
	if got := Managed[store.TypeMySQL].ReadyCmd; !slices.Equal(got, want) {
		t.Fatalf("ReadyCmd = %q, want %q", got, want)
	}
}

// SEC-2 (review round 1): owner variables that would turn a managed
// database's authentication off never reach the container.
func TestManagedEnvDropsAuthDisablingVars(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	owner := map[string]string{
		"POSTGRES_HOST_AUTH_METHOD":  "trust",
		"MYSQL_ALLOW_EMPTY_PASSWORD": "yes",
		"MYSQL_RANDOM_ROOT_PASSWORD": "yes-secret-value",
		"FOO":                        "bar",
	}
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL} {
		buf.Reset()
		env := managedEnvFor(log, store.Job{ServiceType: typ, ServiceID: "svc1", DeploymentID: "dep1"}, Managed[typ], owner, nil)
		for k := range owner {
			if store.AuthDisablingEnvKey(typ, k) == (env[k] != "") {
				t.Fatalf("%s: %s kept=%v, want dropped only when auth-disabling for the type", typ, k, env[k] != "")
			}
		}
		if env["FOO"] != "bar" || owner["POSTGRES_HOST_AUTH_METHOD"] != "trust" {
			t.Fatalf("%s: env %v (owner map changed: %v)", typ, env, owner)
		}
		if strings.Contains(buf.String(), "trust") || strings.Contains(buf.String(), "yes-secret-value") {
			t.Fatalf("%s: a value was logged: %s", typ, buf.String())
		}
	}
	if !strings.Contains(buf.String(), "MYSQL_ALLOW_EMPTY_PASSWORD") {
		t.Fatalf("no WARN naming the key: %s", buf.String())
	}
	// P2-4 re-review RR-2: the WARN names the service and the deployment.
	if !strings.Contains(buf.String(), "serviceId=svc1") || !strings.Contains(buf.String(), "deploymentId=dep1") {
		t.Fatalf("WARN without ids: %s", buf.String())
	}
}

// P2-5 STAFF-1: owner variables that would change what the published
// variables describe (user, database, port, data dir) never reach the
// container; the image's own value stays. A WARN names the key, the type and
// the ids, never the value.
func TestManagedEnvDropsSetupVars(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	owner := map[string]string{
		"POSTGRES_USER": "owner-user-value", "POSTGRES_DB": "owner-db-value", "PGDATA": "/tmp/owner-pgdata", "PGPORT": "6543",
		"MYSQL_DATABASE": "owner-db-value", "MYSQL_TCP_PORT": "3307", "MYSQL_USER": "appuser",
		"MYSQL_PASSWORD": "owner-pw-value", "MYSQL_ROOT_HOST": "owner-host-value", "POSTGRES_INITDB_ARGS": "owner-args-value",
		"MONGO_INITDB_ROOT_USERNAME": "owner-user-value", "FOO": "bar",
	}
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL, store.TypeMongoDB, store.TypeRedis} {
		buf.Reset()
		m := Managed[typ]
		env := managedEnvFor(log, store.Job{ServiceType: typ, ServiceID: "svc1", DeploymentID: "dep1"}, m, owner, nil)
		for k, v := range owner {
			reserved := store.ManagedSetupEnvKey(typ, k)
			switch {
			case reserved && env[k] != m.Env[k]:
				t.Fatalf("%s: %s = %q, want the image's %q", typ, k, env[k], m.Env[k])
			case reserved && !strings.Contains(buf.String(), "key="+k):
				t.Fatalf("%s: no WARN naming %s: %s", typ, k, buf.String())
			case !reserved && env[k] != v:
				t.Fatalf("%s: %s = %q, want the owner's %q", typ, k, env[k], v)
			}
		}
		if strings.Contains(buf.String(), "owner-") || strings.Contains(buf.String(), "6543") || strings.Contains(buf.String(), "3307") {
			t.Fatalf("%s: a value was logged: %s", typ, buf.String())
		}
		if typ != store.TypeRedis && (!strings.Contains(buf.String(), "serviceId=svc1") ||
			!strings.Contains(buf.String(), "deploymentId=dep1") || !strings.Contains(buf.String(), "serviceType="+typ)) {
			t.Fatalf("%s: WARN without ids: %s", typ, buf.String())
		}
	}
	if owner["POSTGRES_USER"] != "owner-user-value" {
		t.Fatalf("owner map changed: %v", owner)
	}
}
