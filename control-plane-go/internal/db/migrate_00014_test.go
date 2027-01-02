package db_test

import (
	"slices"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00014: "buildEpoch" is 0 for a service nobody was ever given member access
// to on its own and 1 for one that has such a grant when the migration runs;
// from then on the trigger raises it for every member grant of the service
// made or removed, by whatever statement (the cascade from a removed member
// or an erased service too), and for a grant given another role. A viewer
// grant made or removed, and a project's or a deployment's grant, change
// nothing. Down gives the 00013 schema.
func TestMigration00014ServiceBuildEpoch(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 13); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(want int, q string) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d, %v, want %d", q, n, err, want)
		}
	}
	epoch := func(service string, want int) {
		t.Helper()
		count(want, `SELECT "buildEpoch" FROM "Service" WHERE "id" = '`+service+`'`)
	}
	exec(`INSERT INTO "User" ("id","email","password") VALUES ('u1','a@x.co','h'), ('u2','b@x.co','h'), ('u3','c@x.co','h')`)
	exec(`INSERT INTO "Workspace" ("id","name") VALUES ('w1','Team')`)
	exec(`INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ('w1','u1','owner'), ('w1','u2','guest'), ('w1','u3','guest')`)
	exec(`INSERT INTO "Project" ("id","name","ownerUserId","workspaceId") VALUES ('p1','one','u1','w1'), ('p2','two','u1','w1')`)
	exec(`INSERT INTO "Service" ("id","projectId","name","slug","serviceType","branch") VALUES
		('shared','p1','a','a','app','main'), ('plain','p1','b','b','app','main'), ('later','p1','c','c','app','main'),
		('gone','p2','d','d','app','main'), ('viewed','p1','e','e','app','main')`)
	exec(`INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") VALUES ('d1','plain','main','queued',now())`)
	grant := `INSERT INTO "AccessGrant" ("id","workspaceId","userId","projectId","serviceId","deploymentId","role") VALUES `
	exec(grant + `('g1','w1','u2',NULL,'shared',NULL,'member'), ('g2','w1','u2','p1',NULL,NULL,'member'), ('g3','w1','u2',NULL,NULL,'d1','viewer'),
		('g0','w1','u2',NULL,'viewed',NULL,'viewer')`)

	if err := db.MigrateTo(ctx, pool, 14); err != nil {
		t.Fatal(err)
	}
	epoch("shared", 1) // someone has it alone as a member when the migration runs
	epoch("viewed", 0) // a viewer cannot change a build
	epoch("plain", 0)  // a project's and a deployment's grant do not count
	epoch("later", 0)

	// A viewer grant, made and removed, changes nothing.
	exec(grant + `('g5','w1','u3',NULL,'later',NULL,'viewer')`)
	epoch("later", 0)
	exec(`DELETE FROM "AccessGrant" WHERE "id" = 'g5'`)
	epoch("later", 0)
	// A member grant made, and a viewer raised to member.
	exec(grant + `('g4','w1','u2',NULL,'later',NULL,'member'), ('g5','w1','u3',NULL,'later',NULL,'viewer')`)
	epoch("later", 1)
	exec(`UPDATE "AccessGrant" SET "role" = 'member' WHERE "id" = 'g5'`)
	epoch("later", 2)
	exec(`UPDATE "AccessGrant" SET "role" = 'viewer' WHERE "id" = 'g4'`)
	epoch("later", 3) // lowered
	exec(`UPDATE "AccessGrant" SET "role" = 'viewer', "grantedByUserId" = 'u1' WHERE "id" = 'g4'`)
	epoch("later", 3) // the same role again is no change
	exec(`DELETE FROM "AccessGrant" WHERE "id" = 'g5'`)
	epoch("later", 4) // a member's grant removed
	exec(grant + `('g6','w1','u3','p1',NULL,NULL,'member'), ('g7','w1','u3',NULL,NULL,'d1','viewer')`)
	exec(`UPDATE "AccessGrant" SET "role" = 'viewer' WHERE "id" = 'g6'`)
	exec(`DELETE FROM "AccessGrant" WHERE "id" IN ('g6','g7')`)
	epoch("plain", 0)
	epoch("later", 4)
	epoch("shared", 1)

	// The member is removed: their grants go with them, and every service
	// they had alone as a member counts it; the ones they only viewed do not.
	exec(`DELETE FROM "WorkspaceMember" WHERE "userId" = 'u2'`)
	count(0, `SELECT count(*) FROM "AccessGrant"`)
	epoch("shared", 2)
	epoch("later", 4) // u2 was lowered to viewer there
	epoch("viewed", 0)
	epoch("plain", 0)

	// A service erased takes its grants along.
	exec(grant + `('g8','w1','u3',NULL,'gone',NULL,'member'), ('g9','w1','u3',NULL,'later',NULL,'member')`)
	exec(`DELETE FROM "Service" WHERE "id" = 'later'`)
	exec(`DELETE FROM "Service" WHERE "id" = 'gone'`)
	count(0, `SELECT count(*) FROM "AccessGrant"`)
	count(3, `SELECT count(*) FROM "Service"`)

	if err := db.MigrateDownTo(ctx, pool, 13); err != nil {
		t.Fatal(err)
	}
	after := describeAll(t, pool)
	for kind := range before {
		if !slices.Equal(after[kind], before[kind]) {
			t.Errorf("after down: %s differ:\n got %v\nwant %v", kind, after[kind], before[kind])
		}
	}
	count(0, `SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid = '"AccessGrant"'::regclass`)
	count(0, `SELECT count(*) FROM pg_proc WHERE proname = 'AccessGrant_raise_Service_buildEpoch'`)
	exec(grant + `('g10','w1','u3',NULL,'plain',NULL,'member'), ('g11','w1','u3',NULL,'viewed',NULL,'viewer')`) // grants still work without the trigger
	if err := db.MigrateTo(ctx, pool, 14); err != nil {
		t.Fatal(err)
	}
	epoch("plain", 1)
	epoch("viewed", 0)
	epoch("shared", 0) // down forgot what it had counted; nobody has a grant on it now
}
