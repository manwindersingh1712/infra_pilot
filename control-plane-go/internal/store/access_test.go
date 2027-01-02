package store_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/lucsky/cuid"

	"infrapilot/internal/store"
)

// grantRow inserts a grant on one target ("projectId", "serviceId" or
// "deploymentId") without the store's checks.
func grantRow(t *testing.T, workspaceID, userID, column, target string, role store.Role) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO "AccessGrant" ("id","workspaceId","userId","`+column+`","role") VALUES ($1,$2,$3,$4,$5)`,
		cuid.New(), workspaceID, userID, target, role); err != nil {
		t.Fatal(err)
	}
}

type accessService struct {
	id, project string
	deps        []string
}

// accessTree is a workspace of two projects with three services each and two
// deployments of every service.
type accessTree struct {
	ws, owner string
	projects  []string
	services  []accessService
}

func newAccessTree(t *testing.T, st *store.Store) accessTree {
	t.Helper()
	ctx := context.Background()
	tr := accessTree{owner: newAccount(t, st).ID}
	tr.ws = sharedWorkspace(t, st, tr.owner)
	for range 2 {
		p := must(st.CreateProject(ctx, "proj", tr.owner, tr.ws, store.RoleOwner))
		tr.projects = append(tr.projects, p.ID)
		for i := range 3 {
			s := must(st.CreateService(ctx, store.NewService{ProjectID: p.ID, Name: fmt.Sprintf("svc%d", i), ServiceType: store.TypeApp, Branch: "main"}))
			v := accessService{id: s.ID, project: p.ID}
			for range 2 {
				v.deps = append(v.deps, must(st.CreateDeployment(ctx, s.ID, "main")).ID)
			}
			tr.services = append(tr.services, v)
		}
	}
	return tr
}

// A role on a target, as the error of asking for each role there.
func roleFrom(t *testing.T, get func(store.Role) error) store.Role {
	t.Helper()
	have := store.Role("")
	for _, r := range []store.Role{store.RoleGuest, store.RoleViewer, store.RoleMember, store.RoleAdmin, store.RoleOwner} {
		switch err := get(r); {
		case err == nil:
			have = r
		case errors.Is(err, store.ErrNotFound) && have == "", errors.Is(err, store.ErrRoleForbidden) && have != "":
		default:
			t.Fatalf("asked for %s with %q below: %v", r, have, err)
		}
	}
	return have
}

// What each kind of grant shows, and that it shows no more.
func TestGrantLevels(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	a, b := tr.services[0], tr.services[1]
	conn := must(st.CreateConnection(ctx, a.id, b.id, nil))
	for _, c := range []struct {
		column, target         string
		role                   store.Role
		project, service, dep  store.Role // on project 0, service a, its deployment 0
		sibling, siblingDep    store.Role // on service b, and a's deployment 1
		services, deps, canvas int
	}{
		{"", "", "", "", "", "", "", "", 0, 0, 0},
		{"projectId", tr.projects[0], "viewer", "viewer", "viewer", "viewer", "viewer", "viewer", 3, 6, 3},
		{"projectId", tr.projects[0], "member", "member", "member", "member", "member", "member", 3, 6, 3},
		{"serviceId", a.id, "viewer", "guest", "viewer", "viewer", "", "viewer", 1, 2, 1},
		{"serviceId", a.id, "member", "guest", "member", "member", "", "member", 1, 2, 1},
		{"deploymentId", a.deps[0], "viewer", "guest", "guest", "viewer", "", "", 0, 1, 0},
	} {
		name := c.column + " " + string(c.role)
		u := newAccount(t, st).ID
		addMember(t, tr.ws, u, store.RoleGuest)
		if c.column != "" {
			grantRow(t, tr.ws, u, c.column, c.target, c.role)
		}
		for what, got := range map[string][2]store.Role{
			"project":    {c.project, roleFrom(t, func(r store.Role) error { _, err := st.GetProjectFor(ctx, tr.projects[0], u, r); return err })},
			"other":      {"", roleFrom(t, func(r store.Role) error { _, err := st.GetProjectFor(ctx, tr.projects[1], u, r); return err })},
			"service":    {c.service, roleFrom(t, func(r store.Role) error { _, err := st.GetServiceFor(ctx, a.id, u, r); return err })},
			"sibling":    {c.sibling, roleFrom(t, func(r store.Role) error { _, err := st.GetServiceFor(ctx, b.id, u, r); return err })},
			"deployment": {c.dep, roleFrom(t, func(r store.Role) error { _, err := st.GetDeploymentFor(ctx, a.deps[0], u, r); return err })},
			"sibling deployment": {c.siblingDep, roleFrom(t, func(r store.Role) error {
				_, err := st.GetDeploymentFor(ctx, a.deps[1], u, r)
				return err
			})},
			"workspace": {"guest", roleFrom(t, func(r store.Role) error { _, err := st.WorkspaceFor(ctx, tr.ws, u, r); return err })},
		} {
			if got[0] != got[1] {
				t.Errorf("%s: role on %s is %q, want %q", name, what, got[1], got[0])
			}
		}
		if c.service != "" { // a role on the service alone is none on the project
			if _, err := st.GetServiceAt(ctx, a.id, u, store.LevelProject, store.RoleViewer); c.project == "guest" && !errors.Is(err, store.ErrRoleForbidden) || c.project != "guest" && err != nil {
				t.Errorf("%s: at the project's level: %v", name, err)
			}
			if _, err := st.GetServiceAt(ctx, a.id, tr.owner, "nonsense", store.RoleGuest); !errors.Is(err, store.ErrRoleForbidden) {
				t.Errorf("unknown level: %v", err)
			}
		}
		ps := must(st.ListProjects(ctx, u, tr.ws))
		if (len(ps) == 1) != (c.project != "") || len(ps) == 1 && (ps[0].Role != c.project || ps[0].OwnerUserID != "" || !ps[0].CreatedAt.IsZero()) {
			t.Errorf("%s: projects %+v", name, ps)
		}
		ss, ds := must(st.ListServicesFor(ctx, u, "", store.RoleViewer)), must(st.ListDeploymentsFor(ctx, u, ""))
		cs, conns := must(st.ListCanvasServices(ctx, tr.projects[0], u)), must(st.ListProjectConnections(ctx, tr.projects[0], u))
		if len(ss) != c.services || len(ds) != c.deps || len(cs) != c.canvas {
			t.Errorf("%s: %d services, %d deployments, %d on the canvas", name, len(ss), len(ds), len(cs))
		}
		if both := c.services == 3; (len(conns) == 1) != both {
			t.Errorf("%s: %d connections", name, len(conns))
		}
		wantConn := store.ErrNotFound
		if c.services == 3 {
			wantConn = nil
		}
		if _, err := st.GetConnectionFor(ctx, conn.ID, u, store.RoleViewer); !errors.Is(err, wantConn) {
			t.Errorf("%s: connection %v, want %v", name, err, wantConn)
		}
		run, _, err := st.CreateDetectRun(ctx, a.id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetDetectRunFor(ctx, u, a.id, run); (err == nil) != c.service.AtLeast(store.RoleViewer) {
			t.Errorf("%s: detect run %v", name, err)
		}
		if _, err := st.ListProjectVarsFor(ctx, tr.projects[0], u); (err == nil) != c.project.AtLeast(store.RoleViewer) {
			t.Errorf("%s: shared variables %v", name, err)
		}
	}
}

// A connection needs the role on both ends; a hidden end looks missing.
func TestConnectionNeedsBothEnds(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	a, b := tr.services[0].id, tr.services[1].id
	for _, c := range []struct {
		a, b store.Role
		want error
	}{
		{"member", "", store.ErrNotFound}, {"", "member", store.ErrNotFound}, {"viewer", "", store.ErrNotFound},
		{"member", "viewer", store.ErrRoleForbidden}, {"viewer", "member", store.ErrRoleForbidden}, {"viewer", "viewer", store.ErrRoleForbidden},
		{"member", "member", nil},
	} {
		u := newAccount(t, st).ID
		addMember(t, tr.ws, u, store.RoleGuest)
		for id, r := range map[string]store.Role{a: c.a, b: c.b} {
			if r != "" {
				grantRow(t, tr.ws, u, "serviceId", id, r)
			}
		}
		if _, err := st.CreateConnectionFor(ctx, a, b, u, store.RoleMember, nil); !errors.Is(err, c.want) {
			t.Errorf("%q and %q: %v, want %v", c.a, c.b, err, c.want)
		}
	}
}

// Grants stop with the service, and with the membership for good.
func TestGrantsEnd(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	a := tr.services[0]
	u := newAccount(t, st).ID
	addMember(t, tr.ws, u, store.RoleGuest)
	grantRow(t, tr.ws, u, "serviceId", a.id, "member")
	grantRow(t, tr.ws, u, "deploymentId", a.deps[0], "viewer")
	if err := st.SoftDeleteService(ctx, a.id); err != nil {
		t.Fatal(err)
	}
	_, e1 := st.GetServiceFor(ctx, a.id, u, store.RoleGuest)
	_, e2 := st.GetDeploymentFor(ctx, a.deps[0], u, store.RoleGuest)
	_, e3 := st.GetProjectFor(ctx, tr.projects[0], u, store.RoleGuest)
	for _, err := range []error{e1, e2, e3} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("after the delete: %v", err)
		}
	}
	if n := len(must(st.ListDeploymentsFor(ctx, u, ""))) + len(must(st.ListServicesFor(ctx, u, "", store.RoleGuest))) + len(must(st.ListProjects(ctx, u, ""))); n != 0 {
		t.Errorf("lists %d after the delete", n)
	}
	grantRow(t, tr.ws, u, "projectId", tr.projects[0], "member")
	if err := st.RemoveMember(ctx, tr.ws, tr.owner, u, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	addMember(t, tr.ws, u, store.RoleGuest)
	if n := countRows(t, `SELECT count(*) FROM "AccessGrant"`); n != 0 {
		t.Errorf("%d grants outlive the membership", n)
	}
}

// Random memberships and grants against the rule written in Go: the single
// reads and the lists must agree with it.
func TestAccessRuleAgainstAModel(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	rng := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a repeatable test
	all := []store.Role{store.RoleGuest, store.RoleViewer, store.RoleMember, store.RoleAdmin, store.RoleOwner}
	highest := func(rs ...store.Role) store.Role {
		out := store.Role("")
		for _, r := range rs {
			if r != "" && (out == "" || r.AtLeast(out)) {
				out = r
			}
		}
		return out
	}
	for range 40 {
		u := newAccount(t, st).ID
		ws := store.RoleGuest
		if rng.IntN(3) == 0 {
			ws = all[rng.IntN(len(all))]
		}
		addMember(t, tr.ws, u, ws)
		base := ws
		if ws == store.RoleGuest {
			base = ""
		}
		given := map[string]store.Role{}
		give := func(column, id string) {
			if rng.IntN(4) != 0 {
				return
			}
			r := store.RoleViewer
			if column != "deploymentId" && rng.IntN(2) == 0 {
				r = store.RoleMember
			}
			given[id] = r
			grantRow(t, tr.ws, u, column, id, r)
		}
		for _, p := range tr.projects {
			give("projectId", p)
		}
		for _, s := range tr.services {
			give("serviceId", s.id)
			for _, d := range s.deps {
				give("deploymentId", d)
			}
		}
		var projects, services, deps []string
		for _, p := range tr.projects {
			want := highest(base, given[p])
			for _, s := range tr.services {
				if s.project != p {
					continue
				}
				role, seen := highest(base, given[p], given[s.id]), store.Role("")
				for _, d := range s.deps {
					if given[d] != "" {
						seen = store.RoleGuest
					}
					dr := highest(role, given[d])
					if got := roleFrom(t, func(r store.Role) error { _, err := st.GetDeploymentFor(ctx, d, u, r); return err }); got != dr {
						t.Fatalf("%s %v: deployment role %q, want %q", ws, given, got, dr)
					}
					if dr != "" {
						deps = append(deps, d+string(dr))
					}
				}
				if role.AtLeast(store.RoleViewer) {
					services = append(services, s.id+string(role))
				}
				if given[s.id] != "" {
					want = highest(want, store.RoleGuest)
				}
				want, role = highest(want, seen), highest(role, seen)
				if got := roleFrom(t, func(r store.Role) error { _, err := st.GetServiceFor(ctx, s.id, u, r); return err }); got != role {
					t.Fatalf("%s %v: service role %q, want %q", ws, given, got, role)
				}
			}
			if got := roleFrom(t, func(r store.Role) error { _, err := st.GetProjectFor(ctx, p, u, r); return err }); got != want {
				t.Fatalf("%s %v: project role %q, want %q", ws, given, got, want)
			}
			if want != "" {
				projects = append(projects, p+string(want))
			}
		}
		var gotP, gotS, gotD []string
		for _, v := range must(st.ListProjects(ctx, u, tr.ws)) {
			gotP = append(gotP, v.ID+string(v.Role))
		}
		for _, v := range must(st.ListServicesFor(ctx, u, "", store.RoleViewer)) {
			gotS = append(gotS, v.ID+string(v.Role))
		}
		for _, v := range must(st.ListDeploymentsFor(ctx, u, "")) {
			gotD = append(gotD, v.ID+string(v.Role))
		}
		for _, l := range [][2][]string{{projects, gotP}, {services, gotS}, {deps, gotD}} {
			slices.Sort(l[0])
			slices.Sort(l[1])
			if !slices.Equal(l[0], l[1]) {
				t.Fatalf("%s %v: lists\n%s\nwant\n%s", ws, given, strings.Join(l[1], " "), strings.Join(l[0], " "))
			}
		}
	}
}
