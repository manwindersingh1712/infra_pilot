package db_test

import (
	"reflect"
	"strings"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00013: one account per email whatever its letter case. Duplicates stop the
// migration with a message that says what to do and change nothing; without
// them the index refuses a second account, and down removes it.
func TestMigration00013UserEmailLowerUnique(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 12); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO "User" ("id","email","password") VALUES ('u1','a@x.co','h'), ('u2','A@X.co','h'), ('u3','b@x.co','h')`)
	err := db.MigrateTo(ctx, pool, 13)
	if err == nil {
		t.Fatal("migrated over duplicates")
	}
	for _, want := range []string{"migration 00013 stopped: 1 email address(es) belong to more than one account", "then migrate again"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q has no %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "a@x.co") || strings.Contains(err.Error(), "A@X.co") {
		t.Fatalf("the error names an address: %v", err)
	}
	if got := describeAll(t, pool); !reflect.DeepEqual(got, before) {
		t.Fatal("a failed migration changed the schema")
	}

	exec(`DELETE FROM "User" WHERE "id" = 'u2'`)
	if err := db.MigrateTo(ctx, pool, 13); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO "User" ("id","email","password") VALUES ('u4','B@x.CO','h')`); err == nil ||
		!strings.Contains(err.Error(), "User_email_lower_key") {
		t.Fatalf("a second account with the address: %v", err)
	}
	exec(`INSERT INTO "User" ("id","email","password") VALUES ('u5','c@x.co','h')`)
	if err := db.MigrateDownTo(ctx, pool, 12); err != nil {
		t.Fatal(err)
	}
	if got := describeAll(t, pool); !reflect.DeepEqual(got, before) {
		t.Fatal("down does not give the 00012 schema")
	}
}
