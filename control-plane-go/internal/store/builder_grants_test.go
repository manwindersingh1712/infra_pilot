package store_test

import (
	"context"
	"slices"
	"testing"

	"infrapilot/internal/store"
)

// Only member grants on the service itself count: they are the people who
// may change its build without reaching the rest of the project.
func TestServiceMemberGrantIDs(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	a, b := tr.services[0], tr.services[1]
	ids := func(service string) []string {
		t.Helper()
		got, err := st.ServiceMemberGrantIDs(ctx, service)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := ids(a.id); len(got) != 0 {
		t.Fatalf("no grants: %q", got)
	}
	g1, g2, viewer := newAccount(t, st).ID, newAccount(t, st).ID, newAccount(t, st).ID
	for _, u := range []string{g1, g2, viewer} {
		addMember(t, tr.ws, u, store.RoleGuest)
	}
	grantRow(t, tr.ws, g1, "serviceId", a.id, store.RoleMember)
	grantRow(t, tr.ws, g2, "serviceId", a.id, store.RoleMember)
	grantRow(t, tr.ws, viewer, "serviceId", a.id, store.RoleViewer)
	grantRow(t, tr.ws, viewer, "projectId", a.project, store.RoleMember)
	grantRow(t, tr.ws, viewer, "deploymentId", a.deps[0], store.RoleViewer)
	got := ids(a.id)
	if len(got) != 2 || !slices.IsSorted(got) {
		t.Fatalf("member grants of the service: %q", got)
	}
	if other := ids(b.id); len(other) != 0 {
		t.Fatalf("sibling: %q", other)
	}
	// A person removed is gone from the set.
	if _, err := pool.Exec(ctx, `DELETE FROM "AccessGrant" WHERE "userId" = $1 AND "serviceId" = $2`, g1, a.id); err != nil {
		t.Fatal(err)
	}
	if after := ids(a.id); len(after) != 1 || !slices.Contains(got, after[0]) {
		t.Fatalf("after removal: %q", after)
	}
}
