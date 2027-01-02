package store_test

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"infrapilot/internal/store"
)

// bigWorkspace seeds one workspace of 2,000 services in 200 projects and one
// deployment each, beside as many of another workspace, and a guest of it with
// 200 grants: on 20 projects, 140 services and 40 deployments.
func bigWorkspace(t *testing.T, st *store.Store) (owner, guest string) {
	t.Helper()
	ctx := context.Background()
	owner = newAccount(t, st).ID
	for i, ws := range []string{sharedWorkspace(t, st, owner), sharedWorkspace(t, st, newAccount(t, st).ID)} {
		n := []string{"a", "b"}[i]
		for _, q := range []string{
			`INSERT INTO "Project" ("id","name","ownerUserId","workspaceId") SELECT $2||'p'||i, 'p'||i, $3, $1 FROM generate_series(0,199) i`,
			`INSERT INTO "Service" ("id","projectId","name","slug","serviceType","branch") SELECT $2||'s'||i, $2||'p'||(i%200), 's'||i, 's'||i, 'app', 'main' FROM generate_series(0,1999) i WHERE $1 <> $3`,
			`INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") SELECT $2||'d'||i, $2||'s'||i, 'main', 'queued', now() FROM generate_series(0,1999) i WHERE $1 <> $3`,
		} {
			if _, err := pool.Exec(ctx, q, ws, n, owner); err != nil {
				t.Fatal(err)
			}
		}
		if i == 0 {
			guest = newAccount(t, st).ID
			addMember(t, ws, guest, store.RoleGuest)
			for column, ids := range map[string]string{"projectId": `'ap'||i FROM generate_series(0,19) i`, "serviceId": `'as'||i*10+5 FROM generate_series(0,139) i`, "deploymentId": `'ad'||i*10+6 FROM generate_series(0,39) i`} {
				if _, err := pool.Exec(ctx, `INSERT INTO "AccessGrant" ("id","workspaceId","userId","role","`+column+`") SELECT '`+column+`'||i, $1, $2, 'viewer', `+ids, ws, guest); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return owner, guest
}

// fastest is the best of five runs.
func fastest(f func()) time.Duration {
	best := time.Hour
	for range 5 {
		at := time.Now()
		f()
		best = min(best, time.Since(at))
	}
	return best
}

// The lists read the user's access a few times, not once for each row.
func TestListsOfABigWorkspace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	owner, guest := bigWorkspace(t, st)
	if _, err := pool.Exec(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	accessScan := regexp.MustCompile(` on "(?:AccessGrant|WorkspaceMember)" .*loops=(\d+)`)
	for _, u := range []struct {
		name, id           string
		projects, services int
	}{{"owner", owner, 200, 2000}, {"guest", guest, 56, 326}} {
		var ps, ss, ds int
		p := fastest(func() { ps = len(must(st.ListProjects(ctx, u.id, ""))) })
		s := fastest(func() { ss = len(must(st.ListServicesFor(ctx, u.id, "", store.RoleViewer))) })
		d := fastest(func() { ds = len(must(st.ListDeploymentsFor(ctx, u.id, ""))) })
		t.Logf("%s: %d projects %v, %d services %v, %d deployments %v", u.name, ps, p, ss, s, ds, d)
		if ps != u.projects || ss != u.services || ds != 50 {
			t.Errorf("%s: %d projects, %d services, %d deployments", u.name, ps, ss, ds)
		}
		rows, err := pool.Query(ctx, `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) `+store.ListServicesSQL, u.id, "")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		scans := 0
		for _, line := range plan {
			if m := accessScan.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[1])
				scans += n
			}
		}
		if scans == 0 || scans > 20 {
			t.Errorf("%s: the access is read %d times:\n%s", u.name, scans, strings.Join(plan, "\n"))
		}
	}
}
