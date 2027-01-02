package store_test

import (
	"context"
	"errors"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestConnections(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	db, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "db", ServiceType: "redis", Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}

	label := "uses"
	c, err := st.CreateConnection(ctx, f.ServiceID, db.ID, &label)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateConnection(ctx, f.ServiceID, db.ID, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate err = %v", err)
	}

	list, _ := st.ListProjectConnections(ctx, f.ProjectID, f.UserID)
	if len(list) != 1 || list[0].ID != c.ID || *list[0].Label != "uses" {
		t.Fatalf("list = %+v", list)
	}
	edges, _ := st.ListSourceEdges(ctx, f.ProjectID)
	if len(edges) != 1 || edges[0] != [2]string{f.ServiceID, db.ID} {
		t.Fatalf("edges = %v", edges)
	}

	if _, err := st.GetConnectionFor(ctx, c.ID, "intruder", store.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := st.GetConnectionFor(ctx, c.ID, f.UserID, store.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteConnection(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = st.ListProjectConnections(ctx, f.ProjectID, f.UserID)
	if len(list) != 0 {
		t.Fatalf("after delete: %+v", list)
	}
}

// connFixture: owner A has project P1 (svc, db) and project P2 (other);
// tenant B has one service.
type connFixture struct {
	f         testutil.Fixture
	db, other store.Service
	p2        store.Project
	foreign   testutil.Fixture
}

func newConnFixture(t *testing.T, st *store.Store) connFixture {
	t.Helper()
	ctx := context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	mk := func(project, name string) store.Service {
		s, err := st.CreateService(ctx, store.NewService{ProjectID: project, Name: name, ServiceType: "redis", Branch: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	p2, err := st.CreateProject(ctx, "p2", f.UserID, store.PersonalWorkspaceID(f.UserID), store.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	g := testutil.Seed(t, st, store.TypeNodejs)
	return connFixture{f: f, db: mk(f.ProjectID, "db"), other: mk(p2.ID, "other"), p2: p2, foreign: g}
}

func TestConnectionListsRespectProjectAndDirection(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	c := newConnFixture(t, st)
	mustConn := func(src, dst string) store.ServiceConnection {
		t.Helper()
		conn, err := st.CreateConnection(ctx, src, dst, nil)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	mustConn(c.other.ID, c.f.ServiceID)           // from P2 into P1: spans projects, listed nowhere
	mustConn(c.f.ServiceID, c.other.ID)           // from P1 out to P2: spans projects, listed nowhere
	inside := mustConn(c.f.ServiceID, c.db.ID)    // within P1
	elsewhere := mustConn(c.other.ID, c.other.ID) // P2 only (self, raw store allows it)

	p1, err := st.ListProjectConnections(ctx, c.f.ProjectID, c.f.UserID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, x := range p1 {
		got[x.ID] = true
	}
	if len(p1) != 1 || !got[inside.ID] { // both ends must be in the project (was: either end)
		t.Fatalf("P1 list = %+v", p1)
	}
	p2, err := st.ListProjectConnections(ctx, c.p2.ID, c.f.UserID)
	if err != nil || len(p2) != 1 || p2[0].ID != elsewhere.ID { // only the P2 self edge has both ends in P2
		t.Fatalf("P2 list = %+v err %v", p2, err)
	}
	// A project with no services lists nothing, and a connection between two
	// OTHER projects' services is not in it.
	empty, _ := st.CreateProject(ctx, "empty", c.f.UserID, store.PersonalWorkspaceID(c.f.UserID), store.RoleOwner)
	if l, err := st.ListProjectConnections(ctx, empty.ID, c.f.UserID); err != nil || len(l) != 0 {
		t.Fatalf("empty = %+v %v", l, err)
	}
	foreignDB, _ := st.CreateService(ctx, store.NewService{ProjectID: c.foreign.ProjectID, Name: "d", ServiceType: "redis", Branch: "main"})
	mustConn(c.foreign.ServiceID, foreignDB.ID)
	if l, _ := st.ListProjectConnections(ctx, c.f.ProjectID, c.f.UserID); len(l) != 1 {
		t.Fatalf("another tenant's edge leaked: %+v", l)
	}

	// Source edges: only edges with both ends in the project.
	edges, err := st.ListSourceEdges(ctx, c.f.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0] != [2]string{c.f.ServiceID, c.db.ID} {
		t.Fatalf("edges = %v (edges to or from P2 must be excluded)", edges)
	}

	// A soft-deleted end removes the connection from both lists.
	if err := st.SoftDeleteService(ctx, c.db.ID); err != nil {
		t.Fatal(err)
	}
	p1, _ = st.ListProjectConnections(ctx, c.f.ProjectID, c.f.UserID)
	edges, _ = st.ListSourceEdges(ctx, c.f.ProjectID)
	if len(p1) != 0 || len(edges) != 0 {
		t.Fatalf("after soft delete: %+v %v", p1, edges)
	}
}

func TestCreateConnectionForOwner(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	c := newConnFixture(t, st)
	label := "x"
	conn, err := st.CreateConnectionFor(ctx, c.f.ServiceID, c.db.ID, c.f.UserID, store.RoleMember, &label)
	if err != nil || conn.SourceID != c.f.ServiceID || conn.TargetID != c.db.ID || *conn.Label != "x" {
		t.Fatalf("%+v %v", conn, err)
	}
	if _, err := st.CreateConnectionFor(ctx, c.f.ServiceID, c.db.ID, c.f.UserID, store.RoleMember, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate = %v", err)
	}
	if _, err := st.CreateConnectionFor(ctx, c.db.ID, c.f.ServiceID, c.f.UserID, store.RoleMember, nil); err != nil {
		t.Fatalf("reverse direction is a different pair: %v", err)
	}
	if err := st.SoftDeleteService(ctx, c.other.ID); err != nil {
		t.Fatal(err)
	}
	notFound := map[string][3]string{
		"foreign target": {c.f.ServiceID, c.foreign.ServiceID, c.f.UserID},
		"foreign source": {c.foreign.ServiceID, c.f.ServiceID, c.f.UserID},
		"foreign caller": {c.f.ServiceID, c.db.ID, c.foreign.UserID},
		"self":           {c.f.ServiceID, c.f.ServiceID, c.f.UserID},
		"deleted target": {c.f.ServiceID, c.other.ID, c.f.UserID},
		"missing":        {c.f.ServiceID, "nope", c.f.UserID},
		"unknown user":   {c.f.ServiceID, c.db.ID, "nope"},
	}
	for name, a := range notFound {
		if _, err := st.CreateConnectionFor(ctx, a[0], a[1], a[2], store.RoleMember, nil); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	// Same owner, different projects: refused.
	p3, _ := st.CreateService(ctx, store.NewService{ProjectID: c.p2.ID, Name: "p3", ServiceType: "redis", Branch: "main"})
	if _, err := st.CreateConnectionFor(ctx, c.f.ServiceID, p3.ID, c.f.UserID, store.RoleMember, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-project err = %v", err)
	}
}

func TestGetConnectionForOwnerChecksBothEnds(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	c := newConnFixture(t, st)
	// Raw rows the API would never create: owner's source -> foreign target.
	mixed, _ := st.CreateConnection(ctx, c.f.ServiceID, c.foreign.ServiceID, nil)
	if _, err := st.GetConnectionFor(ctx, mixed.ID, c.f.UserID, store.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("source-only owner err = %v", err)
	}
	if _, err := st.GetConnectionFor(ctx, mixed.ID, c.foreign.UserID, store.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("target-only owner err = %v", err)
	}
	own, _ := st.CreateConnection(ctx, c.f.ServiceID, c.db.ID, nil)
	if _, err := st.GetConnectionFor(ctx, own.ID, c.f.UserID, store.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if err := st.SoftDeleteService(ctx, c.db.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetConnectionFor(ctx, own.ID, c.f.UserID, store.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted end err = %v", err)
	}
}

// Legacy rows (written by Node, or by the unchecked CreateConnection) can link
// services of different tenants or projects. A project's lists must never
// return them, whichever end is in the project.
func TestLegacyConnectionRowsNeverCrossProjectsOrTenants(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	c := newConnFixture(t, st)
	gone, err := st.CreateService(ctx, store.NewService{ProjectID: c.f.ProjectID, Name: "gone", ServiceType: "redis", Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	inside, _ := st.CreateConnection(ctx, c.f.ServiceID, c.db.ID, nil)
	for _, pair := range [][2]string{
		{c.f.ServiceID, c.foreign.ServiceID}, {c.foreign.ServiceID, c.f.ServiceID}, // other tenant, both directions
		{c.f.ServiceID, c.other.ID}, {c.other.ID, c.f.ServiceID}, // same user, other project
		{c.f.ServiceID, gone.ID}, {gone.ID, c.f.ServiceID}, // soft-deleted end
	} {
		if _, err := st.CreateConnection(ctx, pair[0], pair[1], nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SoftDeleteService(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	for name, project := range map[string]string{"A": c.f.ProjectID, "B": c.foreign.ProjectID, "A2": c.p2.ID} {
		user := c.f.UserID
		if name == "B" {
			user = c.foreign.UserID
		}
		list, err := st.ListProjectConnections(ctx, project, user)
		if err != nil {
			t.Fatal(err)
		}
		edges, err := st.ListSourceEdges(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		wantList, wantEdges := 0, 0
		if name == "A" {
			wantList, wantEdges = 1, 1
		}
		if len(list) != wantList || len(edges) != wantEdges {
			t.Fatalf("project %s: list %+v edges %v", name, list, edges)
		}
		if name == "A" && (list[0].ID != inside.ID || edges[0] != [2]string{c.f.ServiceID, c.db.ID}) {
			t.Fatalf("project A kept the wrong row: %+v %v", list, edges)
		}
	}
}
