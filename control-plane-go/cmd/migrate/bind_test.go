package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestBindReferences(t *testing.T) {
	st := store.New(testutil.NeedDB(t, pool))
	ctx := context.Background()
	box := newBox(t, 9)
	app := testutil.Seed(t, st, store.TypeApp)
	db, err := st.CreateService(ctx, store.NewService{ProjectID: app.ProjectID, Name: "db", ServiceType: store.TypePostgres})
	if err != nil {
		t.Fatal(err)
	}
	gone := testutil.Seed(t, st, store.TypeApp)
	set := func(serviceID, key, value string, targets map[string]string) {
		t.Helper()
		enc, err := box.Encrypt(value)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertBoundEnvVar(ctx, serviceID, key, enc, targets); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "a-secret-value-7f3a" // gitleaks:allow
	set(app.ServiceID, "URL", "${{db.DATABASE_URL}} ${{ db.PGHOST }} ${{later.X}} ${{shared.Y}}", nil)
	set(app.ServiceID, "PLAIN", secret, nil)
	set(app.ServiceID, "KEPT", "${{db.PGPORT}}", map[string]string{"db": ""})
	set(gone.ServiceID, "URL", "${{db.X}}", nil)
	if _, err := st.UpsertEnvVar(ctx, app.ServiceID, "BROKEN", "enc:v1:not-a-ciphertext"); err != nil {
		t.Fatal(err)
	}
	if err := st.SoftDeleteService(ctx, gone.ServiceID); err != nil {
		t.Fatal(err)
	}
	targets := func(key string) map[string]string {
		t.Helper()
		v, err := st.GetEnvVar(ctx, app.ServiceID, key)
		if err != nil {
			t.Fatal(err)
		}
		return v.RefTargets
	}
	run := func(dryRun bool) string {
		t.Helper()
		var out bytes.Buffer
		if err := bindReferences(ctx, st, box, dryRun, &out); err != nil {
			t.Fatal(err)
		}
		for _, no := range []string{secret, "DATABASE_URL", "PLAIN", "later", "not-a-ciphertext"} {
			if strings.Contains(out.String(), no) {
				t.Fatalf("the output has %q:\n%s", no, out.String())
			}
		}
		return out.String()
	}
	counts := "variables without targets: 3\n  with references to services: 1\n  references bound to a service: 1\n" +
		"  references left to the name (no service has it): 1\n  unreadable, skipped (wrong key?): 1\n"
	if got := run(true); got != counts+"dry run: nothing was written\n" || targets("URL") != nil {
		t.Fatalf("dry run:\n%s%v", got, targets("URL"))
	}
	if got := run(false); got != counts+"variables written: 2\n" {
		t.Fatalf("run:\n%s", got)
	}
	if got := targets("URL"); len(got) != 1 || got["db"] != db.ID {
		t.Fatalf("URL %v", got)
	}
	if got := targets("PLAIN"); got == nil || len(got) != 0 {
		t.Fatalf("PLAIN %v", got)
	}
	if got := targets("KEPT"); len(got) != 1 || got["db"] != "" {
		t.Fatalf("KEPT %v", got)
	}
	if targets("BROKEN") != nil {
		t.Fatal("an unreadable variable was bound")
	}
	var deleted *string
	if err := pool.QueryRow(ctx, `SELECT "refTargets"::text FROM "EnvVar" WHERE "serviceId" = $1`, gone.ServiceID).Scan(&deleted); err != nil || deleted != nil {
		t.Fatalf("a deleted service's variable was bound: %v %v", deleted, err)
	}
	// Again: only the unreadable one is left.
	if got := run(false); !strings.HasPrefix(got, "variables without targets: 1\n  with references to services: 0\n") || !strings.HasSuffix(got, "variables written: 0\n") {
		t.Fatalf("second run:\n%s", got)
	}
}

func TestRunBindReferencesChecksFirst(t *testing.T) {
	called := false
	connect := func(context.Context, string) (*pgxpool.Pool, func(), error) {
		called = true
		return pool, func() {}, nil
	}
	env := map[string]string{"DATABASE_URL": "postgres://u:hunter2@localhost:1/none"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	err := runBindReferences(context.Background(), nil, getenv, connect, &out)
	if err == nil || called || !strings.Contains(err.Error(), "ENV_ENCRYPTION_KEY") || strings.Contains(out.String()+err.Error(), "hunter2") {
		t.Fatalf("missing key: %v called=%v %q", err, called, out.String())
	}
	if err := runBindReferences(context.Background(), []string{"--apply"}, getenv, connect, &out); err == nil || called {
		t.Fatalf("bad flags: %v", err)
	}
}
