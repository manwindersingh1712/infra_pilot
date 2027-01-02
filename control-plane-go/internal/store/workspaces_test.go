package store_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lucsky/cuid"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func newAccount(t *testing.T, st *store.Store) store.User {
	t.Helper()
	u, err := st.CreateUser(context.Background(), cuid.New()+"@test.local", "h", nil)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func sharedWorkspace(t *testing.T, st *store.Store, ownerID string) string {
	t.Helper()
	w, err := st.CreateWorkspace(context.Background(), ownerID, "Team")
	if err != nil {
		t.Fatal(err)
	}
	return w.ID
}

func addMember(t *testing.T, workspaceID, userID string, role store.Role) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,$3)`, workspaceID, userID, role); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func owners(t *testing.T, workspaceID string) int {
	t.Helper()
	return countRows(t, `SELECT count(*) FROM "WorkspaceMember" WHERE "workspaceId" = $1 AND "role" = 'owner'`, workspaceID)
}

// race runs the functions at the same moment and returns their errors.
func race(fns ...func() error) []error {
	errs, start := make([]error, len(fns)), make(chan struct{})
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Go(func() { <-start; errs[i] = fn() })
	}
	close(start)
	wg.Wait()
	return errs
}

func TestRoleOrder(t *testing.T) {
	order := []store.Role{store.RoleGuest, store.RoleViewer, store.RoleMember, store.RoleAdmin, store.RoleOwner}
	for i, a := range order {
		for j, b := range order {
			if a.AtLeast(b) != (i >= j) {
				t.Errorf("%s at least %s: %v", a, b, a.AtLeast(b))
			}
		}
		for _, bad := range []store.Role{"", "root", "Owner"} {
			if a.AtLeast(bad) || bad.AtLeast(a) || bad.AtLeast(bad) {
				t.Errorf("unknown role %q passes against %s", bad, a)
			}
		}
	}
}

// Every way to make a user makes their personal workspace with them, or
// neither.
func TestUsersGetAPersonalWorkspace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a, err := st.CreateUser(ctx, "a@x.co", "h", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateGithubUser(ctx, "b@x.co", "h", 5, "octo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, "a@x.co", "h", nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := st.CreateGithubUser(ctx, "c@x.co", "h", 5, "octo"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate GitHub user: %v", err)
	}
	for _, err := range race(
		func() error { _, err := st.UpsertDevUser(ctx); return err },
		func() error { _, err := st.UpsertDevUser(ctx); return err },
		func() error { _, err := st.UpsertDevUser(ctx); return err }) {
		if err != nil {
			t.Fatal(err)
		}
	}
	dev, _ := st.UpsertDevUser(ctx)
	for _, u := range []store.User{a, b, dev} {
		l, err := st.ListWorkspaces(ctx, u.ID)
		if err != nil || len(l) != 1 || l[0].ID != store.PersonalWorkspaceID(u.ID) || !l[0].Personal || l[0].Role != store.RoleOwner || l[0].MemberCount != 1 || l[0].Name != "Personal" {
			t.Fatalf("%s: %+v %v", u.Email, l, err)
		}
	}
	if n := countRows(t, `SELECT count(*) FROM "Workspace"`); n != 3 {
		t.Fatalf("%d workspaces for 3 users", n)
	}
	// A rolled back sign-up leaves nothing.
	_ = st.InTx(ctx, func(tx *store.Store) error {
		if _, err := tx.CreateUser(ctx, "z@x.co", "h", nil); err != nil {
			t.Fatal(err)
		}
		return errors.New("rollback")
	})
	if n := countRows(t, `SELECT count(*) FROM "Workspace"`); n != 3 {
		t.Fatalf("%d workspaces after a rollback", n)
	}
}

// The access rule, per role, on every For call; a stranger learns nothing.
func TestAccessRule(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	ws := store.PersonalWorkspaceID(f.UserID)
	dep, err := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	db, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "db", ServiceType: "redis", Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := st.CreateConnection(ctx, f.ServiceID, db.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustLink(t, st, f.UserID, 100)
	users := map[store.Role]string{store.RoleOwner: f.UserID, "": newAccount(t, st).ID}
	for _, r := range []store.Role{store.RoleAdmin, store.RoleMember, store.RoleViewer} {
		users[r] = newAccount(t, st).ID
		addMember(t, ws, users[r], r)
	}
	for have, uid := range users {
		for _, minRole := range []store.Role{store.RoleViewer, store.RoleMember, store.RoleAdmin, store.RoleOwner, ""} {
			want := error(nil)
			if have == "" {
				want = store.ErrNotFound
			} else if !have.AtLeast(minRole) {
				want = store.ErrRoleForbidden
			}
			calls := map[string]func() error{
				"workspace":    func() error { _, err := st.WorkspaceFor(ctx, ws, uid, minRole); return err },
				"project":      func() error { _, err := st.GetProjectFor(ctx, f.ProjectID, uid, minRole); return err },
				"service":      func() error { _, err := st.GetServiceFor(ctx, f.ServiceID, uid, minRole); return err },
				"deployment":   func() error { _, err := st.GetDeploymentFor(ctx, dep.ID, uid, minRole); return err },
				"connection":   func() error { _, err := st.GetConnectionFor(ctx, conn.ID, uid, minRole); return err },
				"installation": func() error { _, err := st.InstallationFor(ctx, uid, 100, minRole); return err },
				"new connection": func() error {
					_, err := st.CreateConnectionFor(ctx, db.ID, f.ServiceID, uid, minRole, nil)
					if errors.Is(err, store.ErrConflict) {
						return nil
					}
					return err
				},
			}
			for name, call := range calls {
				if err := call(); !errors.Is(err, want) || want == nil && err != nil {
					t.Errorf("%s as %q, needs %q: %v, want %v", name, have, minRole, err, want)
				}
			}
		}
		n := 0
		if have != "" {
			n = 1
		}
		ps, _ := st.ListProjects(ctx, uid, "")
		one, _ := st.ListProjects(ctx, uid, ws)
		ss, _ := st.ListServicesFor(ctx, uid, "", store.RoleViewer)
		ds, _ := st.ListDeploymentsFor(ctx, uid, "")
		if len(ps) != n || len(one) != n || len(ss) != 2*n || len(ds) != n {
			t.Errorf("%q lists %d %d projects, %d services, %d deployments", have, len(ps), len(one), len(ss), len(ds))
		}
		if n == 1 && (ps[0].Role != have || ps[0].WorkspaceID != ws) {
			t.Errorf("%q: project %+v", have, ps[0])
		}
	}
}

// A legacy connection between two workspaces needs the role in both.
func TestConnectionAcrossWorkspacesNeedsBothRoles(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a, b := testutil.Seed(t, st, store.TypeApp), testutil.Seed(t, st, store.TypeApp)
	c, err := st.CreateConnection(ctx, a.ServiceID, b.ServiceID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetConnectionFor(ctx, c.ID, a.UserID, store.RoleMember); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("one end only: %v", err)
	}
	addMember(t, store.PersonalWorkspaceID(b.UserID), a.UserID, store.RoleViewer)
	if _, err := st.GetConnectionFor(ctx, c.ID, a.UserID, store.RoleMember); !errors.Is(err, store.ErrRoleForbidden) {
		t.Fatalf("viewer of the other end: %v", err)
	}
	// Nor can one be made between two of the caller's own workspaces.
	if _, err := st.CreateConnectionFor(ctx, b.ServiceID, a.ServiceID, a.UserID, store.RoleViewer, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("across workspaces: %v", err)
	}
}

func TestMemberRules(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	owner, owner2, admin, admin2, member := newAccount(t, st).ID, newAccount(t, st).ID, newAccount(t, st).ID, newAccount(t, st).ID, newAccount(t, st).ID
	ws := sharedWorkspace(t, st, owner)
	addMember(t, ws, owner2, store.RoleOwner)
	addMember(t, ws, admin, store.RoleAdmin)
	addMember(t, ws, admin2, store.RoleAdmin)
	addMember(t, ws, member, store.RoleMember)
	set := func(actor, target string, role store.Role) error {
		_, _, err := st.SetMemberRole(ctx, ws, actor, target, role, store.RoleAdmin)
		return err
	}
	remove := func(actor, target string, minRole store.Role) error {
		return st.RemoveMember(ctx, ws, actor, target, minRole)
	}
	for _, c := range []struct {
		name string
		err  error
		want error
	}{
		{"admin makes an owner", set(admin, member, store.RoleOwner), store.ErrRoleForbidden},
		{"admin makes himself owner", set(admin, admin, store.RoleOwner), store.ErrRoleForbidden},
		{"admin demotes an owner", set(admin, owner, store.RoleViewer), store.ErrRoleForbidden},
		{"admin removes an owner", remove(admin, owner, store.RoleAdmin), store.ErrRoleForbidden},
		{"member changes a role", set(member, admin, store.RoleViewer), store.ErrRoleForbidden},
		{"member removes someone", remove(member, admin, store.RoleAdmin), store.ErrRoleForbidden},
		{"stranger", set(newAccount(t, st).ID, member, store.RoleViewer), store.ErrNotFound},
		{"no such member", set(owner, newAccount(t, st).ID, store.RoleViewer), store.ErrMemberNotFound},
		{"admin changes an admin", set(admin, admin2, store.RoleMember), nil},
		{"owner demotes an owner", set(owner, owner2, store.RoleAdmin), nil},
		{"last owner steps down", set(owner, owner, store.RoleAdmin), store.ErrLastOwner},
		{"last owner leaves", remove(owner, owner, store.RoleViewer), store.ErrLastOwner},
		{"last owner stays owner", set(owner, owner, store.RoleOwner), nil},
		{"member leaves", remove(member, member, store.RoleViewer), nil},
	} {
		if !errors.Is(c.err, c.want) || c.want == nil && c.err != nil {
			t.Errorf("%s: %v, want %v", c.name, c.err, c.want)
		}
	}
	if owners(t, ws) != 1 {
		t.Fatalf("%d owners", owners(t, ws))
	}
	if _, _, err := st.SetMemberRole(ctx, ws, owner, admin, "root", store.RoleAdmin); err == nil {
		t.Error("an unknown role was accepted")
	}
}

// Nobody, another owner included, takes a user's personal workspace from them.
func TestPersonalWorkspaceStaysItsUsers(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a, b := newAccount(t, st).ID, newAccount(t, st).ID
	ws := store.PersonalWorkspaceID(a)
	addMember(t, ws, b, store.RoleOwner)
	for name, err := range map[string]error{
		"delete": st.DeleteWorkspace(ctx, ws, a, store.RoleOwner),
		"leave":  st.RemoveMember(ctx, ws, a, a, store.RoleViewer),
		"remove": st.RemoveMember(ctx, ws, b, a, store.RoleAdmin),
		"demote": func() error {
			_, _, err := st.SetMemberRole(ctx, ws, b, a, store.RoleViewer, store.RoleAdmin)
			return err
		}(),
	} {
		if !errors.Is(err, store.ErrPersonalWorkspace) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := st.RemoveMember(ctx, ws, a, b, store.RoleAdmin); err != nil {
		t.Errorf("remove the guest: %v", err)
	}
}

// Two owners who leave, demote each other or do both at once never leave the
// workspace without one.
func TestLastOwnerRace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	for round := range 20 {
		a, b := newAccount(t, st).ID, newAccount(t, st).ID
		ws := sharedWorkspace(t, st, a)
		addMember(t, ws, b, store.RoleOwner)
		demote := func(actor, target string) func() error {
			return func() error {
				_, _, err := st.SetMemberRole(ctx, ws, actor, target, store.RoleMember, store.RoleAdmin)
				return err
			}
		}
		leave := func(u string) func() error {
			return func() error { return st.RemoveMember(ctx, ws, u, u, store.RoleViewer) }
		}
		sets := [][]func() error{{leave(a), leave(b)}, {demote(a, b), demote(b, a)}, {demote(a, a), leave(b)}}
		errs := race(sets[round%3]...)
		if n := owners(t, ws); n != 1 {
			t.Fatalf("round %d: %d owners, errors %v", round, n, errs)
		}
		ok := 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, store.ErrLastOwner) && !errors.Is(err, store.ErrRoleForbidden):
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if ok != 1 {
			t.Fatalf("round %d: %d changes went through: %v", round, ok, errs)
		}
	}
}

// Somebody who is being removed cannot change anything after it.
func TestRemovedAdminCannotAct(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	for range 20 {
		owner, admin, other := newAccount(t, st).ID, newAccount(t, st).ID, cuid.New()+"@x.co"
		ws := sharedWorkspace(t, st, owner)
		addMember(t, ws, admin, store.RoleAdmin)
		race(
			func() error { return st.RemoveMember(ctx, ws, owner, admin, store.RoleAdmin) },
			func() error {
				_, err := st.CreateInvite(ctx, ws, admin, other, store.RoleAdmin, cuid.New(), store.RoleAdmin)
				return err
			})
		if l, _ := st.ListInvites(ctx, ws); len(l) != 0 {
			t.Fatalf("an invite outlived its maker: %+v", l)
		}
	}
}

func TestInviteLifecycle(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	owner := newAccount(t, st)
	guest, err := st.CreateUser(ctx, "Guest@X.co", "h", nil)
	if err != nil {
		t.Fatal(err)
	}
	other := newAccount(t, st)
	ws := sharedWorkspace(t, st, owner.ID)
	inv := func(email, hash string) store.WorkspaceInvite {
		t.Helper()
		v, err := st.CreateInvite(ctx, ws, owner.ID, email, store.RoleMember, hash, store.RoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := inv("gUEST@x.CO", "h1")
	if v.Email != "guest@x.co" || v.Role != store.RoleMember || v.InvitedByEmail != owner.Email {
		t.Fatalf("invite %+v", v)
	}
	if d := v.ExpiresAt.Sub(v.CreatedAt.Time); d < store.InviteTTL-time.Second || d > store.InviteTTL+time.Second {
		t.Fatalf("valid for %v", d)
	}
	inv("guest@x.co", "h2") // replaces h1
	if l, err := st.ListInvites(ctx, ws); err != nil || len(l) != 1 {
		t.Fatalf("list %+v %v", l, err)
	}
	if _, _, err := st.AcceptInvite(ctx, guest.ID, "h1"); !errors.Is(err, store.ErrInviteNotFound) {
		t.Fatalf("replaced invite: %v", err)
	}
	if _, _, err := st.AcceptInvite(ctx, other.ID, "h2"); !errors.Is(err, store.ErrInviteOtherEmail) {
		t.Fatalf("other email: %v", err)
	}
	if p, err := st.PreviewInvite(ctx, other.ID, "h2"); !errors.Is(err, store.ErrInviteOtherEmail) || p.WorkspaceName != "" {
		t.Fatalf("preview for another email: %+v %v", p, err)
	}
	if p, err := st.PreviewInvite(ctx, guest.ID, "h2"); err != nil || p.WorkspaceName != "Team" || p.InvitedByEmail != owner.Email {
		t.Fatalf("preview %+v %v", p, err)
	}
	w, _, err := st.AcceptInvite(ctx, guest.ID, "h2")
	if err != nil || w.ID != ws || w.Role != store.RoleMember || w.MemberCount != 2 {
		t.Fatalf("accept %+v %v", w, err)
	}
	if _, _, err := st.AcceptInvite(ctx, guest.ID, "h2"); !errors.Is(err, store.ErrInviteNotFound) {
		t.Fatalf("used twice: %v", err)
	}
	if _, err := st.CreateInvite(ctx, ws, owner.ID, "GUEST@x.co", store.RoleAdmin, "h3", store.RoleAdmin); !errors.Is(err, store.ErrAlreadyMember) {
		t.Fatalf("invite a member: %v", err)
	}
	// Once removed, the old invite does not bring them back.
	if err := st.RemoveMember(ctx, ws, owner.ID, guest.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AcceptInvite(ctx, guest.ID, "h2"); !errors.Is(err, store.ErrInviteNotFound) {
		t.Fatalf("used invite after removal: %v", err)
	}
	// Expired.
	v = inv("guest@x.co", "h4")
	if _, err := pool.Exec(ctx, `UPDATE "WorkspaceInvite" SET "expiresAt" = now() - interval '1 second' WHERE "id" = $1`, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AcceptInvite(ctx, guest.ID, "h4"); !errors.Is(err, store.ErrInviteNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if l, _ := st.ListInvites(ctx, ws); len(l) != 0 {
		t.Fatalf("an expired invite is listed: %+v", l)
	}
	// Revoked, and only through its own workspace.
	v = inv("guest@x.co", "h5")
	elsewhere := sharedWorkspace(t, st, owner.ID)
	if err := st.RevokeInvite(ctx, elsewhere, owner.ID, v.ID, store.RoleAdmin); !errors.Is(err, store.ErrInviteNotFound) {
		t.Fatalf("revoked through another workspace: %v", err)
	}
	if err := st.RevokeInvite(ctx, ws, owner.ID, v.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AcceptInvite(ctx, guest.ID, "h5"); !errors.Is(err, store.ErrInviteNotFound) {
		t.Fatalf("revoked: %v", err)
	}
	if _, err := st.CreateInvite(ctx, ws, owner.ID, "x@x.co", store.RoleOwner, "h6", store.RoleAdmin); err == nil {
		t.Fatal("an owner was invited")
	}
}

// The Kelvin sign is not k: only ASCII letters are folded.
func TestInviteEmailFoldsASCIIOnly(t *testing.T) {
	if store.InviteEmail("KeN@X.co") != "ken@x.co" || store.InviteEmail("\u212Aen@x.co") == "ken@x.co" {
		t.Fatal("wrong folding")
	}
}

func TestInviteLimits(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a, b := newAccount(t, st).ID, newAccount(t, st).ID
	ws, ws2 := sharedWorkspace(t, st, a), sharedWorkspace(t, st, a)
	addMember(t, ws, b, store.RoleAdmin)
	create := func(ws, actor string, i int) error {
		_, err := st.CreateInvite(ctx, ws, actor, fmt.Sprintf("u%d@x.co", i), store.RoleViewer, cuid.New(), store.RoleAdmin)
		return err
	}
	// The hour counts over all workspaces, and holds against a race.
	var fns []func() error
	for i := range store.MaxInvitesPerHour + 6 {
		fns = append(fns, func() error { return create([]string{ws, ws2}[i%2], a, i) })
	}
	made := 0
	for _, err := range race(fns...) {
		var rate *store.InviteRateError
		switch {
		case err == nil:
			made++
		case !errors.As(err, &rate):
			t.Fatal(err)
		case rate.RetryAfter < 59*time.Minute || rate.RetryAfter > 61*time.Minute:
			t.Errorf("retry after %v", rate.RetryAfter)
		}
	}
	if made != store.MaxInvitesPerHour {
		t.Fatalf("%d invites within the hour", made)
	}
	// At most 20 open ones in a workspace, whoever made them.
	if _, err := pool.Exec(ctx, `UPDATE "WorkspaceInvite" SET "createdAt" = now() - interval '2 hours', "workspaceId" = $1`, ws); err != nil {
		t.Fatal(err)
	}
	if err := create(ws, b, 1000); !errors.Is(err, store.ErrInviteLimit) {
		t.Fatalf("21st open invite: %v", err)
	}
	var email string
	if err := pool.QueryRow(ctx, `SELECT "email" FROM "WorkspaceInvite" LIMIT 1`).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInvite(ctx, ws, b, email, store.RoleViewer, cuid.New(), store.RoleAdmin); err != nil {
		t.Fatalf("replacing one of 20: %v", err)
	}
}

// One token, many requests: one membership, and a revocation at the same
// moment wins or loses as a whole.
func TestAcceptInviteRace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	for range 20 {
		owner, guest := newAccount(t, st), newAccount(t, st)
		ws := sharedWorkspace(t, st, owner.ID)
		hash := cuid.New()
		v, err := st.CreateInvite(ctx, ws, owner.ID, guest.Email, store.RoleMember, hash, store.RoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		accept := func() error { _, _, err := st.AcceptInvite(ctx, guest.ID, hash); return err }
		errs := race(accept, accept, accept, func() error { return st.RevokeInvite(ctx, ws, owner.ID, v.ID, store.RoleAdmin) })
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
			} else if !errors.Is(err, store.ErrInviteNotFound) && !errors.Is(err, store.ErrAlreadyMember) {
				t.Fatal(err)
			}
		}
		if won != 1 {
			t.Fatalf("%d winners: %v", won, errs)
		}
		members := countRows(t, `SELECT count(*) FROM "WorkspaceMember" WHERE "workspaceId" = $1`, ws)
		if (errs[3] == nil) != (members == 1) {
			t.Fatalf("revoked: %v, members %d", errs[3] == nil, members)
		}
	}
}

// Deleting a workspace against a project, an invite and a link that arrive at
// the same moment leaves no half.
func TestDeleteWorkspaceRace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	kept := 0
	for range 30 {
		owner, guest := newAccount(t, st), newAccount(t, st)
		ws := sharedWorkspace(t, st, owner.ID)
		hash := cuid.New()
		if _, err := st.CreateInvite(ctx, ws, owner.ID, guest.Email, store.RoleMember, hash, store.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		errs := race(
			func() error { return st.DeleteWorkspace(ctx, ws, owner.ID, store.RoleOwner) },
			func() error {
				_, err := st.CreateProject(ctx, "p", owner.ID, ws, store.RoleMember)
				return err
			},
			func() error { _, _, err := st.AcceptInvite(ctx, guest.ID, hash); return err })
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("delete %v, project %v", errs[0], errs[1])
		}
		if errs[0] != nil {
			kept++
			if !errors.Is(errs[0], store.ErrWorkspaceNotEmpty) {
				t.Fatal(errs[0])
			}
		} else if !errors.Is(errs[1], store.ErrNotFound) {
			t.Fatal(errs[1])
		}
		if errs[2] != nil && !errors.Is(errs[2], store.ErrInviteNotFound) {
			t.Fatal(errs[2])
		}
	}
	t.Logf("the project won %d of 30", kept)
}

func TestDeleteWorkspaceTakesMembersInvitesAndLinks(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a := newAccount(t, st).ID
	ws := sharedWorkspace(t, st, a)
	if err := st.LinkInstallation(ctx, a, ws, installation(100, "octo")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInvite(ctx, ws, a, "x@x.co", store.RoleViewer, "h", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteWorkspace(ctx, ws, a, store.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, `SELECT (SELECT count(*) FROM "WorkspaceInvite") + (SELECT count(*) FROM "GithubInstallation")
		+ (SELECT count(*) FROM "WorkspaceMember" WHERE "workspaceId" = $1)`, ws); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

// An installation serves the services of its own workspace only, also when one
// user is in both.
// Who leaves takes their personal GitHub account along, and only that.
func TestLeavingDisconnectsThePersonalAccount(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	ws := sharedWorkspace(t, st, f.UserID)
	u := newAccount(t, st)
	addMember(t, ws, u.ID, store.RoleAdmin)
	org := installation(102, "acme")
	org.AccountType = "Organization"
	link := func(user, workspace string, in store.GithubInstallation) {
		t.Helper()
		if err := st.LinkInstallation(ctx, user, workspace, in); err != nil {
			t.Fatal(err)
		}
	}
	link(u.ID, ws, installation(101, "octo"))
	link(u.ID, ws, org)
	link(f.UserID, ws, installation(103, "other"))
	link(u.ID, store.PersonalWorkspaceID(u.ID), installation(104, "second"))
	p := must(st.CreateProject(ctx, "shared", f.UserID, ws, store.RoleMember))
	repo, inst := int64(55), int64(101)
	svc := must(st.CreateService(ctx, store.NewService{ProjectID: p.ID, Name: "x", ServiceType: store.TypeApp, Branch: "main", GithubRepoID: &repo, GithubInstallationID: &inst}))
	if svc.GithubInstallationID == nil {
		t.Fatal("not linked")
	}
	if err := st.RemoveMember(ctx, ws, u.ID, u.ID, store.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if got := must(st.RemovedInstallationIDs(ctx, ws)); !slices.Equal(got, []int64{101}) {
		t.Fatalf("removed %v", got)
	}
	if n := countRows(t, `SELECT count(*)::int FROM "Service" WHERE "id" = $1 AND "githubInstallationId" IS NULL AND "githubRepoId" = 55`, svc.ID); n != 1 {
		t.Error("the service keeps the installation")
	}
	link(u.ID, store.PersonalWorkspaceID(u.ID), installation(101, "octo")) // theirs again
}

// A guest could not disconnect their own GitHub account any more.
func TestBecomingAGuestDisconnectsThePersonalAccount(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	ws, u := sharedWorkspace(t, st, f.UserID), newAccount(t, st)
	addMember(t, ws, u.ID, store.RoleAdmin)
	org := installation(102, "acme")
	org.AccountType = "Organization"
	for _, in := range []store.GithubInstallation{installation(101, "octo"), org} {
		if err := st.LinkInstallation(ctx, u.ID, ws, in); err != nil {
			t.Fatal(err)
		}
	}
	p := must(st.CreateProject(ctx, "shared", f.UserID, ws, store.RoleMember))
	repo, inst := int64(55), int64(101)
	svc := must(st.CreateService(ctx, store.NewService{ProjectID: p.ID, Name: "x", ServiceType: store.TypeApp, Branch: "main", GithubRepoID: &repo, GithubInstallationID: &inst}))
	for _, c := range []struct {
		role    store.Role
		removed []int64
	}{{store.RoleMember, nil}, {store.RoleViewer, nil}, {store.RoleGuest, []int64{101}}} {
		if _, _, err := st.SetMemberRole(ctx, ws, f.UserID, u.ID, c.role, store.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		if got := must(st.RemovedInstallationIDs(ctx, ws)); !slices.Equal(got, c.removed) {
			t.Fatalf("as %s: removed %v", c.role, got)
		}
		linked := 1 - len(c.removed)
		if n := countRows(t, `SELECT count(*)::int FROM "Service" WHERE "id" = $1 AND "githubInstallationId" IS NOT NULL AND "githubRepoId" = 55`, svc.ID); n != linked {
			t.Errorf("as %s: the service's link: %d", c.role, n)
		}
	}
}

// A user of an older API gets the missing workspace, once.
func TestEnsurePersonalWorkspace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	u := newAccount(t, st)
	ws := store.PersonalWorkspaceID(u.ID)
	if _, err := pool.Exec(ctx, `DELETE FROM "Workspace" WHERE "id" = $1`, ws); err != nil {
		t.Fatal(err)
	}
	ensure := func() error { return st.EnsurePersonalWorkspace(ctx, u.ID) }
	for _, err := range race(ensure, ensure, ensure) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if w, err := st.WorkspaceFor(ctx, ws, u.ID, store.RoleOwner); err != nil || !w.Personal {
		t.Fatalf("%+v %v", w, err)
	}
	if err := st.EnsurePersonalWorkspace(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
}

func TestInstallationStaysInItsWorkspace(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	ws := sharedWorkspace(t, st, f.UserID)
	if err := st.LinkInstallation(ctx, f.UserID, ws, installation(100, "octo")); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkInstallation(ctx, f.UserID, store.PersonalWorkspaceID(f.UserID), installation(100, "octo")); !errors.Is(err, store.ErrInstallationLinked) {
		t.Fatalf("the same user took it to another workspace: %v", err)
	}
	repo, inst := int64(55), int64(100)
	if err := st.SetServiceGithub(ctx, f.ServiceID, &repo, &inst, nil, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("linked across workspaces: %v", err)
	}
	if _, err := st.InstallationForProject(ctx, f.ProjectID, 100); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("for the project: %v", err)
	}
	svc, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "x", ServiceType: store.TypeApp, Branch: "main", GithubRepoID: &repo, GithubInstallationID: &inst})
	if err != nil || svc.GithubInstallationID != nil {
		t.Fatalf("created %+v %v", svc.GithubInstallationID, err)
	}
	// A row that names it anyway gives the worker, the webhook and the API nothing.
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "githubRepoId" = 55, "githubInstallationId" = 100 WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	d, err := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	wantAccess(t, st, f.ServiceID, d.ID, 55, 0)
	if m, err := st.ServiceInstallations(ctx, []string{f.ServiceID}); err != nil || len(m) != 0 {
		t.Fatalf("service installations %v %v", m, err)
	}
	for _, p := range must(st.PushTargets(ctx, 55, "main")) {
		if p.SameWorkspace {
			t.Fatalf("push target %+v", p)
		}
	}
	// A project another member made in the installation's workspace has it.
	other := newAccount(t, st).ID
	addMember(t, ws, other, store.RoleMember)
	p, err := st.CreateProject(ctx, "theirs", other, ws, store.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	svc, err = st.CreateService(ctx, store.NewService{ProjectID: p.ID, Name: "y", ServiceType: store.TypeApp, Branch: "main", GithubRepoID: &repo, GithubInstallationID: &inst})
	if err != nil || svc.GithubInstallationID == nil {
		t.Fatalf("in the workspace: %+v %v", svc, err)
	}
	if d, err = st.CreateDeployment(ctx, svc.ID, "main"); err != nil {
		t.Fatal(err)
	}
	wantAccess(t, st, svc.ID, d.ID, 55, 100)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
