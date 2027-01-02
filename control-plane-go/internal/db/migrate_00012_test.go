package db_test

import (
	"slices"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00012: what was there stays valid, the constraints hold, and down gives the
// 00011 schema without guests.
func TestMigration00012AccessGrants(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 11); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	refused := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Fatalf("accepted: %s", q)
		}
	}
	count := func(want int, q string) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d, %v, want %d", q, n, err, want)
		}
	}
	exec(`INSERT INTO "User" ("id","email","password") VALUES ('u1','a@x.co','h'), ('u2','b@x.co','h')`)
	exec(`INSERT INTO "Workspace" ("id","name") VALUES ('w1','Team')`)
	exec(`INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ('w1','u1','owner')`)
	exec(`INSERT INTO "Project" ("id","name","ownerUserId","workspaceId") VALUES ('p1','one','u1','w1')`)
	exec(`INSERT INTO "Service" ("id","projectId","name","slug","serviceType","branch") VALUES ('s1','p1','one','one','app','main')`)
	exec(`INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") VALUES ('d1','s1','main','queued',now())`)
	exec(`INSERT INTO "EnvVar" ("id","serviceId","key","value") VALUES ('e1','s1','K','v')`)
	exec(`INSERT INTO "WorkspaceInvite" ("id","workspaceId","email","role","tokenHash","invitedByUserId","expiresAt") VALUES ('v1','w1','c@x.co','member','h1','u1',now())`)
	for range 2 {
		if err := db.MigrateTo(ctx, pool, 12); err != nil {
			t.Fatal(err)
		}
		count(1, `SELECT count(*) FROM "WorkspaceInvite" WHERE "grants" = '[]'`)
		refused(`UPDATE "WorkspaceInvite" SET "grants" = '{}'`)
		count(1, `SELECT count(*) FROM "EnvVar" WHERE "refTargets" IS NULL`) // as before
		refused(`UPDATE "EnvVar" SET "refTargets" = '[]'`)
		exec(`UPDATE "EnvVar" SET "refTargets" = '{"db":""}'`)
		refused(`UPDATE "WorkspaceMember" SET "role" = 'root'`)
		grant := `INSERT INTO "AccessGrant" ("id","workspaceId","userId","projectId","serviceId","deploymentId","role","grantedByUserId") VALUES `
		refused(grant + `('g0','w1','u2','p1',NULL,NULL,'viewer','u1')`) // no member
		exec(`INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ('w1','u2','guest')`)
		exec(`INSERT INTO "WorkspaceInvite" ("id","workspaceId","email","role","tokenHash","invitedByUserId","expiresAt") VALUES ('v2','w1','d@x.co','guest','h2','u1',now())`)
		exec(grant + `('g1','w1','u2','p1',NULL,NULL,'member','u1'), ('g2','w1','u2',NULL,'s1',NULL,'member','u1'), ('g3','w1','u2',NULL,NULL,'d1','viewer','u1')`)
		refused(grant + `('g4','w1','u2','p1',NULL,NULL,'viewer','u1')`) // one per user and target
		refused(grant + `('g4','w1','u1',NULL,NULL,NULL,'viewer','u1')`)
		refused(grant + `('g4','w1','u1','p1','s1',NULL,'viewer','u1')`)
		refused(grant + `('g4','w1','u1','p1',NULL,NULL,'admin','u1')`)
		refused(grant + `('g4','w1','u1',NULL,NULL,'d1','member','u1')`)
		exec(`DELETE FROM "WorkspaceMember" WHERE "userId" = 'u2'`)
		count(0, `SELECT count(*) FROM "AccessGrant"`)
		exec(`INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ('w1','u2','guest')`)

		if err := db.MigrateDownTo(ctx, pool, 11); err != nil {
			t.Fatal(err)
		}
		after := describeAll(t, pool)
		for kind := range before {
			if !slices.Equal(after[kind], before[kind]) {
				t.Errorf("after down: %s differ:\n got %v\nwant %v", kind, after[kind], before[kind])
			}
		}
		count(1, `SELECT count(*) FROM "WorkspaceMember"`)
		count(1, `SELECT count(*) FROM "WorkspaceInvite"`)
	}
}
