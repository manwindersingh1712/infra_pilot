package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"infrapilot/internal/store"
)

// A service's build epoch is 0 until someone gets a member grant on the
// service itself, and is raised by every change of the people who may change
// it alone, through every path the API has: a member grant made, lowered or
// removed, a viewer raised to member, a member who leaves and one an admin
// removes. A viewer cannot change a build: their grant, made or removed,
// raises nothing. The epoch never goes back, so a deployment queued or
// settings left by someone whose access ended never build beside the project
// again.
func TestBuildScope(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	a, b := tr.services[0], tr.services[1]
	last := map[string]int{}
	raised := func(service, what string, by int) {
		t.Helper()
		ws, epoch, err := st.BuildScope(ctx, service)
		if err != nil || ws != tr.ws {
			t.Fatalf("%s: workspace %q, %v", what, ws, err)
		}
		if epoch != last[service]+by {
			t.Fatalf("%s: epoch %d, want %d", what, epoch, last[service]+by)
		}
		last[service] = epoch
	}
	raised(a.id, "never shared", 0)
	guest := func() string {
		t.Helper()
		u := newAccount(t, st).ID
		addMember(t, tr.ws, u, store.RoleGuest)
		return u
	}
	grant := func(user string, typ store.Level, id string, role store.Role) store.Grant {
		t.Helper()
		g, _, err := st.SetGrant(ctx, tr.ws, tr.owner, user, store.NewGrant{Type: typ, ID: id, Role: role}, store.RoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	u1, u2, u3 := guest(), guest(), guest()

	// Only the service's own grants count.
	grant(u1, store.LevelProject, a.project, store.RoleMember)
	grant(u1, store.LevelDeployment, a.deps[0], store.RoleViewer)
	raised(a.id, "a project's and a deployment's grant", 0)

	// A viewer of the service alone: nothing, made or removed.
	viewer := guest()
	gv := grant(viewer, store.LevelService, a.id, store.RoleViewer)
	raised(a.id, "viewer grant made", 0)
	if err := st.RemoveGrant(ctx, tr.ws, tr.owner, viewer, gv.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	raised(a.id, "viewer grant removed", 0)
	grant(viewer, store.LevelService, a.id, store.RoleViewer)
	raised(a.id, "viewer grant again", 0)
	grant(viewer, store.LevelService, a.id, store.RoleMember)
	raised(a.id, "viewer raised to member", 1)
	if err := st.RemoveMember(ctx, tr.ws, tr.owner, viewer, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	raised(a.id, "that member removed", 1)

	g1 := grant(u1, store.LevelService, a.id, store.RoleMember)
	raised(a.id, "grant made", 1)
	grant(u1, store.LevelService, a.id, store.RoleMember)
	raised(a.id, "the same grant again", 0)
	grant(u1, store.LevelService, a.id, store.RoleViewer)
	raised(a.id, "member lowered to viewer", 1)
	if err := st.RemoveGrant(ctx, tr.ws, tr.owner, u1, g1.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	raised(a.id, "the viewer grant that is left removed", 0)
	g1 = grant(u1, store.LevelService, a.id, store.RoleMember)
	raised(a.id, "member grant made again", 1)
	if err := st.RemoveGrant(ctx, tr.ws, tr.owner, u1, g1.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	raised(a.id, "member grant removed", 1)

	grant(u2, store.LevelService, a.id, store.RoleMember)
	raised(a.id, "second person", 1)
	if err := st.RemoveMember(ctx, tr.ws, u2, u2, store.RoleGuest); err != nil {
		t.Fatal(err)
	}
	raised(a.id, "the member left", 1)

	grant(u3, store.LevelService, a.id, store.RoleMember)
	raised(a.id, "third person", 1)
	if err := st.RemoveMember(ctx, tr.ws, tr.owner, u3, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	raised(a.id, "an admin removed the member", 1)

	raised(b.id, "sibling", 0)
	if _, _, err := st.BuildScope(ctx, "nope"); err == nil {
		t.Fatal("a service that does not exist has a scope")
	}
}

// The trigger takes the service's row lock inside every grant write, after
// the workspace's. Grant writes of several members on one service, the
// removal of members, and the transactions that lock the service row on
// their own (a settings write, a rename, a deploy claim) run at the same
// time: none fails, and the epoch counts every change that counts exactly
// once.
func TestBuildEpochUnderConcurrentWrites(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	svc := tr.services[0]
	const members, rounds = 4, 12
	var wg sync.WaitGroup
	errs := make(chan error, 256)
	fail := func(what string, err error) {
		if err != nil {
			errs <- fmt.Errorf("%s: %w", what, err)
		}
	}
	for range members {
		u := newAccount(t, st).ID
		addMember(t, tr.ws, u, store.RoleGuest)
		wg.Go(func() {
			for range rounds { // two that count a round: made, lowered; the viewer grant's removal does not
				g, _, err := st.SetGrant(ctx, tr.ws, tr.owner, u, store.NewGrant{Type: store.LevelService, ID: svc.id, Role: store.RoleMember}, store.RoleAdmin)
				fail("grant", err)
				_, _, err = st.SetGrant(ctx, tr.ws, tr.owner, u, store.NewGrant{Type: store.LevelService, ID: svc.id, Role: store.RoleViewer}, store.RoleAdmin)
				fail("lower", err)
				fail("remove", st.RemoveGrant(ctx, tr.ws, tr.owner, u, g.ID, store.RoleAdmin))
			}
			// One grant left, which goes with the member.
			_, _, err := st.SetGrant(ctx, tr.ws, tr.owner, u, store.NewGrant{Type: store.LevelService, ID: svc.id, Role: store.RoleMember}, store.RoleAdmin)
			fail("last grant", err)
			fail("remove member", st.RemoveMember(ctx, tr.ws, tr.owner, u, store.RoleAdmin))
		})
	}
	wg.Go(func() { // a settings write: the row locked, read, written
		for range rounds * 2 {
			fail("settings", st.InTx(ctx, func(tx *store.Store) error {
				if _, err := tx.GetServiceForUpdate(ctx, svc.id); err != nil {
					return err
				}
				// Held across another round trip, on the transaction's own
				// connection: one from the pool would wait for ever once the
				// other writers hold them all while they wait for this row.
				_, err := tx.GetServiceForUpdate(ctx, svc.id)
				return err
			}))
		}
	})
	wg.Go(func() {
		for i := range rounds {
			_, err := st.RenameService(ctx, svc.id, fmt.Sprintf("renamed-%d", i))
			fail("rename", err)
		}
	})
	wg.Go(func() {
		for range rounds * 2 {
			_, err := st.ClaimDeploy(ctx, svc.deps[0])
			fail("claim", err)
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	_, epoch, err := st.BuildScope(ctx, svc.id)
	if want := members * (rounds*2 + 2); err != nil || epoch != want {
		t.Fatalf("epoch %d, %v, want %d", epoch, err, want)
	}
}
