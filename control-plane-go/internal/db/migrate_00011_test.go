package db_test

import (
	"slices"
	"testing"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
)

// 00011: every existing user owns a personal workspace that holds their
// projects and installations, and down gives the 00010 schema and data.
func TestMigration00011Workspaces(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 10); err != nil {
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
	exec(`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p1','one','u1'), ('p2','two','u1')`)
	exec(`INSERT INTO "GithubInstallation" ("id","userId","installationId","accountLogin","accountType","linkedByGithubUserId","linkedByLogin","removedAt","updatedAt")
		VALUES ('i1','u2',7,'acme','Organization',1,'o',NULL,now()), ('i2','u1',8,'x','User',1,'o',now(),now())`)
	for range 2 {
		if err := db.MigrateTo(ctx, pool, 11); err != nil {
			t.Fatal(err)
		}
		count(2, `SELECT count(*) FROM "Workspace" w JOIN "WorkspaceMember" m ON m."workspaceId" = w."id"
			WHERE w."personal" AND w."name" = 'Personal' AND m."role" = 'owner' AND w."id" = 'ws_' || m."userId"`)
		count(2, `SELECT count(*) FROM "Project" WHERE "workspaceId" = 'ws_u1' AND "ownerUserId" = 'u1'`)
		count(2, `SELECT count(*) FROM "GithubInstallation" WHERE "workspaceId" = 'ws_' || "userId"`)
		refused(`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p3','old api','u1')`)
		refused(`INSERT INTO "Project" ("id","name","ownerUserId","workspaceId") VALUES ('p3','x','u1','nope')`)
		refused(`UPDATE "WorkspaceMember" SET "role" = 'root'`)
		refused(`DELETE FROM "Workspace" WHERE "id" = 'ws_u1'`) // it holds projects
		invite := `INSERT INTO "WorkspaceInvite" ("id","workspaceId","email","role","tokenHash","invitedByUserId","expiresAt") VALUES `
		exec(invite + `('v1','ws_u1','c@x.co','member','h1','u1',now())`)
		refused(invite + `('v2','ws_u1','c@x.co','member','h2','u1',now())`) // one open invite per address
		refused(invite + `('v3','ws_u2','c@x.co','member','h1','u1',now())`) // one invite per token
		refused(invite + `('v4','ws_u1','d@x.co','owner','h4','u1',now())`)

		if err := db.MigrateDownTo(ctx, pool, 10); err != nil {
			t.Fatal(err)
		}
		after := describeAll(t, pool)
		for kind := range before {
			if !slices.Equal(after[kind], before[kind]) {
				t.Errorf("after down: %s differ:\n got %v\nwant %v", kind, after[kind], before[kind])
			}
		}
		count(2, `SELECT count(*) FROM "Project"`)
	}
}
