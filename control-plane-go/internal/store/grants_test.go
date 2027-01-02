package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lucsky/cuid"

	"infrapilot/internal/store"
)

func grantOn(typ store.Level, id string, role store.Role) store.NewGrant {
	return store.NewGrant{Type: typ, ID: id, Role: role}
}

func TestGrantRules(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr, foreign := newAccessTree(t, st), newAccessTree(t, st)
	admin, guest, member := newAccount(t, st).ID, newAccount(t, st).ID, newAccount(t, st).ID
	addMember(t, tr.ws, admin, store.RoleAdmin)
	addMember(t, tr.ws, guest, store.RoleGuest)
	addMember(t, tr.ws, member, store.RoleMember)
	a := tr.services[0]
	on := grantOn(store.LevelService, a.id, store.RoleViewer)
	set := func(actor, who string, in store.NewGrant) (store.Grant, store.Role, error) {
		return st.SetGrant(ctx, tr.ws, actor, who, in, store.RoleAdmin)
	}
	for _, c := range []struct {
		name, actor, who string
		in               store.NewGrant
		want             error
	}{
		{"by a member", member, guest, on, store.ErrRoleForbidden},
		{"by the guest", guest, guest, on, store.ErrRoleForbidden},
		{"by a stranger", foreign.owner, guest, on, store.ErrNotFound},
		{"to a stranger", admin, foreign.owner, on, store.ErrMemberNotFound},
		{"to an owner, by an admin", admin, tr.owner, on, store.ErrRoleForbidden},
		{"another workspace's project", admin, guest, grantOn(store.LevelProject, foreign.projects[0], "viewer"), store.ErrTargetNotFound},
		{"another workspace's service", admin, guest, grantOn(store.LevelService, foreign.services[0].id, "viewer"), store.ErrTargetNotFound},
		{"another workspace's deployment", admin, guest, grantOn(store.LevelDeployment, foreign.services[0].deps[0], "viewer"), store.ErrTargetNotFound},
		{"a wrong type", admin, guest, grantOn(store.LevelProject, a.id, "viewer"), store.ErrTargetNotFound},
	} {
		if _, _, err := set(c.actor, c.who, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	for _, bad := range []store.NewGrant{grantOn(store.LevelService, a.id, "admin"), grantOn(store.LevelService, a.id, "guest"), grantOn(store.LevelDeployment, a.deps[0], "member"), grantOn(store.LevelWorkspace, tr.ws, "viewer"), {}} {
		if _, _, err := set(admin, guest, bad); err == nil || bad.Valid() {
			t.Errorf("%+v accepted", bad)
		}
	}
	if n := countRows(t, `SELECT count(*) FROM "AccessGrant"`); n != 0 {
		t.Fatalf("%d grants after refusals", n)
	}
	g, was, err := set(admin, guest, on)
	if err != nil || was != "" || g.Target.Name != "svc0" || g.Target.ProjectID != tr.projects[0] || *g.Target.ServiceID != a.id {
		t.Fatalf("new: %+v %q %v", g, was, err)
	}
	again, was, err := set(admin, guest, grantOn(store.LevelService, a.id, "member"))
	if err != nil || was != "viewer" || again.ID != g.ID || again.Role != "member" {
		t.Fatalf("changed: %+v %q %v", again, was, err)
	}
	dep, _, err := set(tr.owner, guest, grantOn(store.LevelDeployment, a.deps[0], "viewer"))
	if err != nil || dep.Target.Name != "main" {
		t.Fatalf("deployment: %+v %v", dep, err)
	}
	own, _, err := set(tr.owner, tr.owner, on) // an owner may touch an owner
	if err != nil {
		t.Fatal(err)
	}

	list := must(st.ListTargetAccess(ctx, tr.projects[0], a.id, a.deps[0]))
	got := ""
	for _, v := range list {
		got += string(v.Role)
		for _, via := range v.Via {
			got += fmt.Sprintf(" %s/%s/%v", via.From, via.Role, via.GrantID != nil)
		}
		got += "; "
	}
	if want := "owner workspace/owner/false service/viewer/true; admin workspace/admin/false; "; got[:len(want)] != want || len(list) != 4 {
		t.Errorf("access list %s", got)
	}
	if l := must(st.ListTargetAccess(ctx, tr.projects[0], "", "")); len(l) != 3 { // the guest has nothing on the project
		t.Errorf("who reaches the project: %+v", l)
	}

	// The wrong member, workspace or actor removes nothing.
	for _, c := range []struct {
		actor, who, id string
		want           error
	}{{admin, member, g.ID, store.ErrGrantNotFound}, {admin, guest, "nope", store.ErrGrantNotFound}, {admin, tr.owner, own.ID, store.ErrRoleForbidden}, {member, guest, g.ID, store.ErrRoleForbidden}} {
		if err := st.RemoveGrant(ctx, tr.ws, c.actor, c.who, c.id, store.RoleAdmin); !errors.Is(err, c.want) {
			t.Errorf("remove %+v: %v", c, err)
		}
	}
	if err := st.RemoveGrant(ctx, foreign.ws, foreign.owner, guest, g.ID, store.RoleAdmin); !errors.Is(err, store.ErrMemberNotFound) {
		t.Errorf("through another workspace: %v", err)
	}
	if err := st.RemoveGrant(ctx, tr.ws, admin, guest, g.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetServiceFor(ctx, a.id, guest, store.RoleViewer); !errors.Is(err, store.ErrRoleForbidden) { // the deployment is left
		t.Errorf("after the removal: %v", err)
	}
	// Grants of deleted services are not shown and not counted.
	if err := st.SoftDeleteService(ctx, a.id); err != nil {
		t.Fatal(err)
	}
	for _, m := range must(st.ListWorkspaceAccess(ctx, tr.ws)) {
		if len(m.Grants) != 0 {
			t.Errorf("%s still has %+v", m.UserID, m.Grants)
		}
	}
	if _, _, err := set(admin, guest, on); !errors.Is(err, store.ErrTargetNotFound) {
		t.Errorf("on a deleted service: %v", err)
	}
}

// The limit holds for concurrent grants, and an existing one can still change.
func TestGrantLimit(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	u := newAccount(t, st).ID
	addMember(t, tr.ws, u, store.RoleGuest)
	if _, err := pool.Exec(ctx, `INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") SELECT 'lim'||i, $1, 'main', 'queued', now() FROM generate_series(1,$2::int) i`, tr.services[0].id, store.MaxGrants-1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO "AccessGrant" ("id","workspaceId","userId","deploymentId","role") SELECT 'g'||"id", $1, $2, "id", 'viewer' FROM "Deployment" WHERE "id" LIKE 'lim%'`, tr.ws, u); err != nil {
		t.Fatal(err)
	}
	var fns []func() error
	for _, s := range tr.services {
		fns = append(fns, func() error {
			_, _, err := st.SetGrant(ctx, tr.ws, tr.owner, u, grantOn(store.LevelService, s.id, "viewer"), store.RoleAdmin)
			return err
		})
	}
	made := 0
	for _, err := range race(fns...) {
		switch {
		case err == nil:
			made++
		case !errors.Is(err, store.ErrGrantLimit):
			t.Error(err)
		}
	}
	if n := countRows(t, `SELECT count(*) FROM "AccessGrant"`); made != 1 || n != store.MaxGrants {
		t.Errorf("%d made, %d in all", made, n)
	}
	if _, _, err := st.SetGrant(ctx, tr.ws, tr.owner, u, grantOn(store.LevelDeployment, "lim1", "viewer"), store.RoleAdmin); err != nil {
		t.Errorf("an existing one: %v", err)
	}
}

// A grant made while its member, its maker or its service goes never stays
// behind usable.
func TestGrantRaces(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr := newAccessTree(t, st)
	for i := range 20 {
		u, admin := newAccount(t, st).ID, newAccount(t, st).ID
		addMember(t, tr.ws, u, store.RoleGuest)
		addMember(t, tr.ws, admin, store.RoleAdmin)
		target := tr.services[i%len(tr.services)].id
		give := func() error {
			_, _, err := st.SetGrant(ctx, tr.ws, admin, u, grantOn(store.LevelService, target, "member"), store.RoleAdmin)
			return err
		}
		errs := race(give, give,
			func() error { return st.RemoveMember(ctx, tr.ws, tr.owner, u, store.RoleAdmin) },
			func() error {
				_, _, err := st.SetMemberRole(ctx, tr.ws, tr.owner, admin, store.RoleViewer, store.RoleAdmin)
				return err
			})
		for j, err := range errs {
			if err != nil && (j > 1 || !errors.Is(err, store.ErrMemberNotFound) && !errors.Is(err, store.ErrRoleForbidden)) {
				t.Fatal(j, err)
			}
		}
		if n := countRows(t, `SELECT count(*) FROM "AccessGrant" WHERE "userId" = $1`, u); n != 0 {
			t.Fatalf("%d grants outlive their member", n)
		}
		if err := give(); !errors.Is(err, store.ErrRoleForbidden) {
			t.Fatalf("by somebody who was an admin: %v", err)
		}
	}
	// Against the service's delete: whoever wins, nobody reaches it.
	for range 10 {
		u := newAccount(t, st).ID
		addMember(t, tr.ws, u, store.RoleGuest)
		s := must(st.CreateService(ctx, store.NewService{ProjectID: tr.projects[0], Name: "x" + cuid.New(), ServiceType: store.TypeApp, Branch: "main"}))
		errs := race(func() error { return st.SoftDeleteService(ctx, s.ID) }, func() error {
			_, _, err := st.SetGrant(ctx, tr.ws, tr.owner, u, grantOn(store.LevelService, s.ID, "member"), store.RoleAdmin)
			return err
		})
		if errs[0] != nil || errs[1] != nil && !errors.Is(errs[1], store.ErrTargetNotFound) {
			t.Fatal(errs)
		}
		if _, err := st.GetServiceFor(ctx, s.ID, u, store.RoleGuest); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("a deleted service: %v", err)
		}
	}
}

// An invite's grants are checked when it is made and again when it is used.
func TestInviteWithGrants(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	tr, foreign := newAccessTree(t, st), newAccessTree(t, st)
	admin := newAccount(t, st)
	addMember(t, tr.ws, admin.ID, store.RoleAdmin)
	a, b := tr.services[0], tr.services[1]
	invite := func(email, hash string, grants ...store.NewGrant) (store.WorkspaceInvite, error) {
		return st.CreateInvite(ctx, tr.ws, admin.ID, email, store.RoleGuest, hash, store.RoleAdmin, grants...)
	}
	u := newAccount(t, st)
	onA, onB := grantOn(store.LevelService, a.id, "member"), grantOn(store.LevelService, b.id, "viewer")
	if _, err := invite(u.Email, "x", onA, grantOn(store.LevelProject, foreign.projects[0], "viewer")); !errors.Is(err, store.ErrTargetNotFound) {
		t.Fatalf("another workspace's project: %v", err)
	}
	if _, err := invite(u.Email, "x", onA, onA); err == nil {
		t.Fatal("the same target twice")
	}
	v, err := invite(u.Email, "h", onA, onB, grantOn(store.LevelDeployment, tr.services[2].deps[0], "viewer"))
	if err != nil || len(v.Grants) != 3 || v.Grants[0].Target.ID != a.id || v.Grants[0].Role != "member" {
		t.Fatalf("%+v %v", v, err)
	}
	if err := st.SoftDeleteService(ctx, b.id); err != nil {
		t.Fatal(err)
	}
	if p := must(st.PreviewInvite(ctx, u.ID, "h")); len(p.Grants) != 2 || p.Role != store.RoleGuest {
		t.Errorf("preview %+v", p)
	}
	if l := must(st.ListInvites(ctx, tr.ws)); len(l) != 1 || len(l[0].Grants) != 2 {
		t.Errorf("list %+v", l)
	}
	w, made, err := st.AcceptInvite(ctx, u.ID, "h")
	if err != nil || w.Role != store.RoleGuest || len(made) != 2 {
		t.Fatalf("%+v %+v %v", w, made, err)
	}
	if _, err := st.GetServiceFor(ctx, a.id, u.ID, store.RoleMember); err != nil {
		t.Error(err)
	}
	if n := countRows(t, `SELECT count(*) FROM "AccessGrant" WHERE "userId" = $1 AND "workspaceId" = $2 AND "grantedByUserId" = $3`, u.ID, tr.ws, admin.ID); n != 2 {
		t.Errorf("%d grants", n)
	}

	// Who made it lost the right: used at the same moment, either the invite
	// comes first or it gives nothing.
	for i := range 20 {
		boss, guest := newAccount(t, st), newAccount(t, st)
		addMember(t, tr.ws, boss.ID, store.RoleAdmin)
		hash := fmt.Sprint("r", i)
		if _, err := st.CreateInvite(ctx, tr.ws, boss.ID, guest.Email, store.RoleGuest, hash, store.RoleAdmin, onA); err != nil {
			t.Fatal(err)
		}
		accept := func() error { _, _, err := st.AcceptInvite(ctx, guest.ID, hash); return err }
		errs := race(accept, accept, func() error { return st.RemoveMember(ctx, tr.ws, tr.owner, boss.ID, store.RoleAdmin) })
		if errs[2] != nil {
			t.Fatal(errs[2])
		}
		used := 0
		for _, err := range errs[:2] {
			if err == nil {
				used++
			} else if !errors.Is(err, store.ErrInviteNotFound) && !errors.Is(err, store.ErrAlreadyMember) {
				t.Fatal(err)
			}
		}
		if n := countRows(t, `SELECT count(*) FROM "AccessGrant" WHERE "userId" = $1`, guest.ID); used > 1 || n != used {
			t.Fatalf("used %d times, %d grants", used, n)
		}
	}
}
