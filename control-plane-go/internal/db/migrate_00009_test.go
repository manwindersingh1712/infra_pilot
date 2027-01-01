package db_test

import (
	"slices"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00009 adds the container state columns and "WorkerRound": rows that exist before
// it read NULL, it reverses to exactly the 00008 schema, and re-applying it
// gives the identical schema (BB-4).
func TestMigration00009ContainerState(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 8); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	for _, q := range []string{
		`INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m9@x.co','h', now())`,
		`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p1','proj','u1')`,
		`INSERT INTO "Service" ("id","projectId","name","serviceType","slug") VALUES ('s1','p1','web','app','web')`,
		`INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") VALUES ('d1','s1','HEAD','deployed', now())`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	same := func(what string, got, want map[string][]string) {
		t.Helper()
		for kind := range want {
			if !slices.Equal(got[kind], want[kind]) {
				t.Errorf("%s: %s differ:\n got %v\nwant %v", what, kind, got[kind], want[kind])
			}
		}
	}
	// checkRow: the old row is intact, reads NULL, and takes a state.
	checkRow := func() {
		t.Helper()
		var status string
		var sha *string
		if err := pool.QueryRow(ctx, `SELECT "status", "containerState" FROM "Deployment" WHERE "id" = 'd1'`).Scan(&status, &sha); err != nil {
			t.Fatal(err)
		}
		if status != "deployed" || sha != nil {
			t.Fatalf("existing row: status %q containerState %v; want deployed, NULL", status, sha)
		}
		if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "containerState" = 'exited', "containerExitCode" = 1, "containerStateAt" = now() WHERE "id" = 'd1'`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "containerState" = 'sleeping' WHERE "id" = 'd1'`); err == nil {
			t.Fatal("an unknown state was accepted")
		}
		// An old binary's insert names none of the new columns.
		if _, err := pool.Exec(ctx, `INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") VALUES (gen_random_uuid()::text,'s1','HEAD','queued', now())`); err != nil {
			t.Fatal(err)
		}
	}

	if err := db.MigrateTo(ctx, pool, 9); err != nil {
		t.Fatal(err)
	}
	after := describeAll(t, pool)
	if slices.Equal(after["columns"], before["columns"]) {
		t.Fatal("00009 changed no column")
	}
	checkRow()

	if err := db.MigrateDownTo(ctx, pool, 8); err != nil {
		t.Fatal(err)
	}
	same("after down, against 00008", describeAll(t, pool), before)

	if err := db.MigrateTo(ctx, pool, 9); err != nil {
		t.Fatalf("up again: %v", err)
	}
	same("after down and up", describeAll(t, pool), after)
	checkRow()
}
