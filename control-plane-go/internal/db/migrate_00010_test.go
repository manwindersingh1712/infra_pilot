package db_test

import (
	"slices"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00010: existing users keep their password sign-in and have no GitHub one,
// one GitHub user belongs to one account, and down gives the 00009 schema.
func TestMigration00010GithubSignIn(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 9); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	insert := func(id string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO "User" ("id","email","password") VALUES ($1, $1 || '@x.co', 'h')`, id); err != nil {
			t.Fatal(err)
		}
	}
	insert("u1")
	if err := db.MigrateTo(ctx, pool, 10); err != nil {
		t.Fatal(err)
	}
	insert("u2") // an old binary's insert
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "User" WHERE "hasPassword" AND "githubUserId" IS NULL AND "githubLogin" IS NULL`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "User" SET "githubUserId" = 5 WHERE "id" = 'u1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "User" SET "githubUserId" = 5 WHERE "id" = 'u2'`); err == nil {
		t.Fatal("one GitHub user was given two accounts")
	}
	if err := db.MigrateDownTo(ctx, pool, 9); err != nil {
		t.Fatal(err)
	}
	after := describeAll(t, pool)
	for kind := range before {
		if !slices.Equal(after[kind], before[kind]) {
			t.Errorf("after down: %s differ:\n got %v\nwant %v", kind, after[kind], before[kind])
		}
	}
}
