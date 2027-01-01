package db_test

import (
	"slices"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00007 adds the nullable Deployment."builtCommitSha": rows that exist before
// it read NULL, it reverses to exactly the 00006 schema, and re-applying it
// gives the identical schema (BB-4).
func TestMigration00007BuiltCommit(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 6); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	for _, q := range []string{
		`INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m7@x.co','h', now())`,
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
	// checkRow: the old row is intact, reads NULL, and takes a commit.
	checkRow := func() {
		t.Helper()
		var status string
		var sha *string
		if err := pool.QueryRow(ctx, `SELECT "status", "builtCommitSha" FROM "Deployment" WHERE "id" = 'd1'`).Scan(&status, &sha); err != nil {
			t.Fatal(err)
		}
		if status != "deployed" || sha != nil {
			t.Fatalf("existing row: status %q builtCommitSha %v; want deployed, NULL", status, sha)
		}
		if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "builtCommitSha" = repeat('a', 40) WHERE "id" = 'd1'`); err != nil {
			t.Fatal(err)
		}
	}

	if err := db.MigrateTo(ctx, pool, 7); err != nil {
		t.Fatal(err)
	}
	after := describeAll(t, pool)
	if slices.Equal(after["columns"], before["columns"]) {
		t.Fatal("00007 changed no column")
	}
	checkRow()

	if err := db.MigrateDownTo(ctx, pool, 6); err != nil {
		t.Fatal(err)
	}
	same("after down, against 00006", describeAll(t, pool), before)

	if err := db.MigrateTo(ctx, pool, 7); err != nil {
		t.Fatalf("up again: %v", err)
	}
	same("after down and up", describeAll(t, pool), after)
	checkRow()
}
