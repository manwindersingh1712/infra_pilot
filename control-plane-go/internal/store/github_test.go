package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/lucsky/cuid"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func installation(id int64, login string) store.GithubInstallation {
	return store.GithubInstallation{InstallationID: id, AccountLogin: login, AccountType: "User",
		LinkedByGithubUserID: 7, LinkedByLogin: login}
}

func mustLink(t *testing.T, st *store.Store, userID string, id int64) {
	t.Helper()
	if err := st.LinkInstallation(context.Background(), userID, store.PersonalWorkspaceID(userID), installation(id, "octo")); err != nil {
		t.Fatalf("link installation %d: %v", id, err)
	}
}

func mustSetGithub(t *testing.T, st *store.Store, serviceID string, repoID, instID int64, auto bool) {
	t.Helper()
	if err := st.SetServiceGithub(context.Background(), serviceID, &repoID, &instID, nil, auto); err != nil {
		t.Fatalf("set github on %s: %v", serviceID, err)
	}
}

func getService(t *testing.T, st *store.Store, id string) store.Service {
	t.Helper()
	svc, err := st.GetService(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func deliveryOutcome(t *testing.T, id string) string {
	t.Helper()
	var out string
	if err := pool.QueryRow(context.Background(), `SELECT "outcome" FROM "GithubDelivery" WHERE "deliveryId" = $1`, id).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// CTO-4: the first user to link an installation keeps it until it is removed.
func TestLinkInstallationOtherUserConflict(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a := testutil.Seed(t, st, store.TypeApp)
	b := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, a.UserID, 100)
	if err := st.LinkInstallation(ctx, b.UserID, store.PersonalWorkspaceID(b.UserID), installation(100, "thief")); !errors.Is(err, store.ErrInstallationLinked) {
		t.Fatalf("second user's link err = %v, want ErrInstallationLinked", err)
	}
	got, err := st.InstallationFor(ctx, a.UserID, 100, store.RoleViewer)
	if err != nil || got.UserID != a.UserID || got.AccountLogin != "octo" || got.AccountType != "User" ||
		got.LinkedByGithubUserID != 7 || got.LinkedByLogin != "octo" || got.ID == "" || got.SuspendedAt != nil || got.RemovedAt != nil {
		t.Fatalf("installation after the refused link: %+v, %v", got, err)
	}
	if _, err := st.InstallationFor(ctx, b.UserID, 100, store.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign installation err = %v, want ErrNotFound", err)
	}
	if l, err := st.ListInstallations(ctx, store.PersonalWorkspaceID(b.UserID)); err != nil || l == nil || len(l) != 0 {
		t.Fatalf("other user's list = %v, %v, want []", l, err)
	}

	// The same user relinks: logins updated, suspension and removal cleared.
	for _, state := range []string{store.InstallationSuspended, store.InstallationRemoved} {
		if err := st.MarkInstallation(ctx, 100, state); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.LinkInstallation(ctx, a.UserID, store.PersonalWorkspaceID(a.UserID), installation(100, "renamed")); err != nil {
		t.Fatal(err)
	}
	again, err := st.InstallationFor(ctx, a.UserID, 100, store.RoleViewer)
	if err != nil || again.ID != got.ID || again.AccountLogin != "renamed" || again.LinkedByLogin != "renamed" ||
		again.SuspendedAt != nil || again.RemovedAt != nil {
		t.Fatalf("relinked installation: %+v, %v", again, err)
	}

	// Nobody holds a removed installation, so another user may link it.
	if err := st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(a.UserID), 100); err != nil {
		t.Fatal(err)
	}
	mustLink(t, st, b.UserID, 100)
	if _, err := st.InstallationFor(ctx, a.UserID, 100, store.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("previous owner err = %v, want ErrNotFound", err)
	}
	if err := st.LinkInstallation(ctx, "no-such-user", store.PersonalWorkspaceID("no-such-user"), installation(101, "x")); !errors.Is(err, store.ErrNoSuchUser) {
		t.Fatalf("unknown user err = %v, want ErrNoSuchUser", err)
	}
}

func TestMarkInstallation(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, f.UserID, 100)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)

	if err := st.MarkInstallation(ctx, 100, store.InstallationSuspended); err != nil {
		t.Fatal(err)
	}
	got, err := st.InstallationFor(ctx, f.UserID, 100, store.RoleViewer)
	if err != nil || got.SuspendedAt == nil || got.RemovedAt != nil {
		t.Fatalf("suspended: %+v, %v", got, err)
	}
	if svc := getService(t, st, f.ServiceID); svc.GithubInstallationID == nil {
		t.Fatal("a suspension unlinked the service")
	}
	if err := st.MarkInstallation(ctx, 100, store.InstallationUnsuspended); err != nil {
		t.Fatal(err)
	}
	if got, err = st.InstallationFor(ctx, f.UserID, 100, store.RoleViewer); err != nil || got.SuspendedAt != nil {
		t.Fatalf("unsuspended: %+v, %v", got, err)
	}
	// CTO-8: an uninstall nulls only the installation id.
	if err := st.MarkInstallation(ctx, 100, store.InstallationRemoved); err != nil {
		t.Fatal(err)
	}
	if l, _ := st.ListInstallations(ctx, store.PersonalWorkspaceID(f.UserID)); len(l) != 0 {
		t.Fatalf("a removed installation is listed: %v", l)
	}
	svc := getService(t, st, f.ServiceID)
	if svc.GithubInstallationID != nil || svc.GithubRepoID == nil || *svc.GithubRepoID != 55 || svc.RepoURL == nil {
		t.Fatalf("service after uninstall: %+v", svc)
	}
	// Webhooks for installations nobody linked are normal.
	if err := st.MarkInstallation(ctx, 999, store.InstallationRemoved); err != nil {
		t.Fatalf("unknown installation: %v", err)
	}
	if err := st.MarkInstallation(ctx, 100, "bogus"); err == nil {
		t.Fatal("an unknown state was accepted")
	}
}

func TestUnlinkKeepsRepoURL(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, f.UserID, 100)
	mustLink(t, st, other.UserID, 200)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)
	mustSetGithub(t, st, other.ServiceID, 55, 200, true)
	before := getService(t, st, f.ServiceID)

	if err := st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(other.UserID), 100); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign unlink err = %v, want ErrNotFound", err)
	}
	if err := st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(f.UserID), 100); err != nil {
		t.Fatal(err)
	}
	svc := getService(t, st, f.ServiceID)
	if svc.RepoURL == nil || *svc.RepoURL != *before.RepoURL || svc.Branch != before.Branch ||
		svc.GithubRepoID == nil || *svc.GithubRepoID != 55 || svc.GithubInstallationID != nil {
		t.Fatalf("service after unlink: %+v", svc)
	}
	if o := getService(t, st, other.ServiceID); o.GithubInstallationID == nil || *o.GithubInstallationID != 200 {
		t.Fatalf("another installation's service changed: %+v", o)
	}
	if err := st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(f.UserID), 100); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second unlink err = %v, want ErrNotFound", err)
	}
}

func TestSetServiceGithub(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	svc := getService(t, st, f.ServiceID)
	if svc.GithubRepoID != nil || svc.GithubInstallationID != nil || svc.AutoDeploy || svc.LastPush != nil {
		t.Fatalf("new service has github fields: %+v", svc)
	}
	url := *svc.RepoURL
	mustLink(t, st, f.UserID, 100)
	// Larger than 32 bits: GitHub ids are BIGINT.
	repo, inst := int64(5_000_000_000), int64(100)
	newURL := "https://github.com/o/r"
	if err := st.SetServiceGithub(ctx, f.ServiceID, &repo, &inst, &newURL, true); err != nil {
		t.Fatal(err)
	}
	svc = getService(t, st, f.ServiceID)
	if svc.GithubRepoID == nil || *svc.GithubRepoID != repo || svc.GithubInstallationID == nil || *svc.GithubInstallationID != inst ||
		!svc.AutoDeploy || *svc.RepoURL != newURL || *svc.RepoURL == url {
		t.Fatalf("linked service: %+v", svc)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "lastPush" = '{"sha":"abc","outcome":"queued"}' WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(getService(t, st, f.ServiceID))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if lp, _ := m["lastPush"].(map[string]any); lp["sha"] != "abc" || m["autoDeploy"] != true {
		t.Fatalf("service JSON: %s", body)
	}
	for _, k := range []string{"githubRepoId", "githubInstallationId"} { // only the API's github object has them (T1-3)
		if _, has := m[k]; has {
			t.Errorf("%s is in the service JSON", k)
		}
	}

	// Unlink (CTO-8): a nil URL keeps the stored one.
	if err := st.SetServiceGithub(ctx, f.ServiceID, nil, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	svc = getService(t, st, f.ServiceID)
	if svc.GithubRepoID != nil || svc.GithubInstallationID != nil || svc.AutoDeploy || *svc.RepoURL != newURL {
		t.Fatalf("unlinked service: %+v", svc)
	}
	unknown := int64(999)
	if err := st.SetServiceGithub(ctx, f.ServiceID, &repo, &unknown, nil, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown installation err = %v, want ErrNotFound", err)
	}
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetServiceGithub(ctx, f.ServiceID, &repo, &inst, nil, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted service err = %v, want ErrNotFound", err)
	}
}

func TestRemoveReposFromInstallation(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	kept, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "kept", ServiceType: store.TypeApp, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	mustLink(t, st, f.UserID, 100)
	mustLink(t, st, other.UserID, 200)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)
	mustSetGithub(t, st, kept.ID, 56, 100, true)
	mustSetGithub(t, st, other.ServiceID, 55, 200, true)

	if n, err := st.RemoveReposFromInstallation(ctx, 100, nil); err != nil || n != 0 {
		t.Fatalf("no repos: %d, %v", n, err)
	}
	if n, err := st.RemoveReposFromInstallation(ctx, 100, []int64{55, 77}); err != nil || n != 1 {
		t.Fatalf("removed %d, %v, want 1", n, err)
	}
	if svc := getService(t, st, f.ServiceID); svc.GithubInstallationID != nil || svc.GithubRepoID == nil || svc.RepoURL == nil {
		t.Fatalf("deselected repo's service: %+v", svc)
	}
	for _, id := range []string{kept.ID, other.ServiceID} {
		if svc := getService(t, st, id); svc.GithubInstallationID == nil {
			t.Fatalf("service %s lost its installation", id)
		}
	}
}

func TestRecordDeliveryOnce(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	id, inst := "72d3162e-cc78-11e3-81ab-4c9367dc0958", int64(100)
	if ok, err := st.RecordDelivery(ctx, id, "push", &inst, "received"); err != nil || !ok {
		t.Fatalf("first = %v, %v, want inserted", ok, err)
	}
	if ok, err := st.RecordDelivery(ctx, id, "push", nil, "other"); err != nil || ok {
		t.Fatalf("second = %v, %v, want not inserted", ok, err)
	}
	if got := deliveryOutcome(t, id); got != "received" {
		t.Fatalf("outcome = %q: the duplicate overwrote it", got)
	}
	if err := st.SetDeliveryOutcome(ctx, id, "deployed:1"); err != nil {
		t.Fatal(err)
	}
	if got := deliveryOutcome(t, id); got != "deployed:1" {
		t.Fatalf("outcome = %q", got)
	}
	if err := st.SetDeliveryOutcome(ctx, "missing", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing delivery err = %v, want ErrNotFound", err)
	}
	if ok, err := st.RecordDelivery(ctx, "ping-1", "ping", nil, "pong"); err != nil || !ok {
		t.Fatalf("ping = %v, %v", ok, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE "GithubDelivery" SET "receivedAt" = now() - interval '8 days' WHERE "deliveryId" = $1`, id); err != nil {
		t.Fatal(err)
	}
	if n, err := st.PurgeDeliveries(ctx, 7*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("purged %d, %v, want 1", n, err)
	}
	if got := deliveryOutcome(t, "ping-1"); got != "pong" {
		t.Fatalf("the recent delivery: %q", got)
	}
}

func TestPushTargetsIgnoresDeletedAndOtherBranch(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, f.UserID, 100)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)
	add := func(name, branch string, repo int64) string {
		t.Helper()
		svc, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: name, ServiceType: store.TypeApp, Branch: branch})
		if err != nil {
			t.Fatal(err)
		}
		mustSetGithub(t, st, svc.ID, repo, 100, true)
		return svc.ID
	}
	add("dev", "develop", 55)
	add("other-repo", "main", 56)
	gone := add("gone", "main", 55)
	if err := st.SoftDeleteService(ctx, gone); err != nil {
		t.Fatal(err)
	}
	// Same repo, no installation (revoked): still listed, the caller decides.
	repo := int64(55)
	if err := st.SetServiceGithub(ctx, other.ServiceID, &repo, nil, nil, false); err != nil {
		t.Fatal(err)
	}

	got, err := st.PushTargets(ctx, 55, "main")
	if err != nil || len(got) != 2 {
		t.Fatalf("targets = %+v, %v, want 2", got, err)
	}
	byID := map[string]store.PushTarget{}
	for _, p := range got {
		byID[p.ServiceID] = p
	}
	linked, revoked := byID[f.ServiceID], byID[other.ServiceID]
	if linked.InstallationID == nil || *linked.InstallationID != 100 ||
		!linked.SameWorkspace || !linked.AutoDeploy || linked.ServiceType != store.TypeApp {
		t.Fatalf("linked target: %+v", linked)
	}
	if revoked.InstallationID != nil || revoked.SameWorkspace || revoked.AutoDeploy {
		t.Fatalf("revoked target: %+v", revoked)
	}
	if none, err := st.PushTargets(ctx, 99, "main"); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("unknown repo = %v, %v, want []", none, err)
	}
}

// PushTargets serialises two deliveries for one service but does not block a
// manual deploy's insert (Task 0 refresh item 6).
func TestPushTargetsLock(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, f.UserID, 100)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)
	err := st.InTx(ctx, func(tx *store.Store) error {
		if _, err := tx.PushTargets(ctx, 55, "main"); err != nil {
			return err
		}
		insCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := st.CreateDeployment(insCtx, f.ServiceID, "main"); err != nil {
			t.Errorf("a deployment insert was blocked by PushTargets: %v", err)
		}
		lockCtx, cancel2 := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel2()
		if _, err := st.PushTargets(lockCtx, 55, "main"); err == nil {
			t.Error("a second PushTargets did not wait for the first transaction")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func queuePush(t *testing.T, st *store.Store, serviceID, sha string) store.Deployment {
	t.Helper()
	var d store.Deployment
	err := st.InTx(context.Background(), func(tx *store.Store) error {
		var err error
		d, err = tx.QueueDeployment(context.Background(), store.QueueInput{ServiceID: serviceID, Ref: sha,
			Event: store.EventBuildRequested, Trigger: store.TriggerPush})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPushSeenAndRecentPushCount(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, f.UserID, 100)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)
	const sha = "a1b2c3d4e5f60718293a4b5c6d7e8f9001122334"
	if _, err := st.CreateDeployment(ctx, f.ServiceID, sha); err != nil {
		t.Fatal(err)
	}
	if seen, err := st.PushSeen(ctx, f.ServiceID, sha); err != nil || seen {
		t.Fatalf("a manual deployment counted as a push: %v, %v", seen, err)
	}
	d := queuePush(t, st, f.ServiceID, sha)
	queuePush(t, st, other.ServiceID, sha) // no installation
	if _, err := st.MarkFailed(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if seen, err := st.PushSeen(ctx, f.ServiceID, sha); err != nil || !seen {
		t.Fatalf("pushed sha not seen (any status counts): %v, %v", seen, err)
	}
	if seen, _ := st.PushSeen(ctx, f.ServiceID, "b"+sha[1:]); seen {
		t.Fatal("another sha is seen")
	}
	if n, err := st.RecentPushCount(ctx, 100, 10*time.Minute); err != nil || n != 1 {
		t.Fatalf("recent pushes = %d, %v, want 1", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "createdAt" = now() - interval '11 minutes' WHERE "id" = $1`, d.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.RecentPushCount(ctx, 100, 10*time.Minute); err != nil || n != 0 {
		t.Fatalf("recent pushes after the window = %d, %v, want 0", n, err)
	}
}

// Deleting a user removes their installations; services of other users that
// (through an old link) point at one keep everything but the installation id.
func TestInstallationCascadesOnUserDelete(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	u, err := st.CreateUser(ctx, cuid.New()+"@test.local", "hash", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustLink(t, st, u.ID, 100)
	// SetServiceGithub refuses another user's installation; an old row may hold one.
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "githubRepoId" = 55, "githubInstallationId" = 100 WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM "User" WHERE "id" = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if svc := getService(t, st, f.ServiceID); svc.GithubInstallationID != nil || svc.GithubRepoID == nil {
		t.Fatalf("service after its installation's user was deleted: %+v", svc)
	}
}

// wantAccess checks the usable installation as GetJob (builds) and
// ServiceGithubAccess (the detect preview) return it. The repo id stays set
// when the installation is unusable: that is github_access_revoked, never an
// anonymous clone (CTO-8).
func wantAccess(t *testing.T, st *store.Store, serviceID, deploymentID string, repoID, instID int64) {
	t.Helper()
	j, err := st.GetJob(context.Background(), deploymentID)
	if err != nil || j.GithubRepoID != repoID || j.GithubInstallationID != instID {
		t.Fatalf("GetJob repo %d installation %d, %v; want %d %d", j.GithubRepoID, j.GithubInstallationID, err, repoID, instID)
	}
	r, i, err := st.ServiceGithubAccess(context.Background(), serviceID)
	if err != nil || r != repoID || i != instID {
		t.Fatalf("ServiceGithubAccess = %d, %d, %v; want %d %d", r, i, err, repoID, instID)
	}
}

// Review T1-2: only a live installation of the project's owner is usable.
func TestGithubAccessNeedsLiveOwnedInstallation(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	d, err := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	set := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	wantAccess(t, st, f.ServiceID, d.ID, 0, 0)
	mustLink(t, st, f.UserID, 100)
	mustLink(t, st, other.UserID, 200)
	mustSetGithub(t, st, f.ServiceID, 55, 100, true)
	wantAccess(t, st, f.ServiceID, d.ID, 55, 100)

	if err := st.MarkInstallation(ctx, 100, store.InstallationSuspended); err != nil {
		t.Fatal(err)
	}
	wantAccess(t, st, f.ServiceID, d.ID, 55, 0)
	// The owner can still change auto-deploy while it is suspended.
	mustSetGithub(t, st, f.ServiceID, 55, 100, false)
	if err := st.MarkInstallation(ctx, 100, store.InstallationUnsuspended); err != nil {
		t.Fatal(err)
	}
	wantAccess(t, st, f.ServiceID, d.ID, 55, 100)

	set(`UPDATE "GithubInstallation" SET "removedAt" = now() WHERE "installationId" = 100`)
	wantAccess(t, st, f.ServiceID, d.ID, 55, 0)
	set(`UPDATE "Service" SET "githubInstallationId" = 200 WHERE "id" = $1`, f.ServiceID)
	wantAccess(t, st, f.ServiceID, d.ID, 55, 0)
	set(`UPDATE "Service" SET "githubInstallationId" = NULL WHERE "id" = $1`, f.ServiceID)
	wantAccess(t, st, f.ServiceID, d.ID, 55, 0)

	// SetServiceGithub refuses both, and changes nothing.
	repo := int64(66)
	for _, inst := range []int64{100, 200} { // removed, another user's
		if err := st.SetServiceGithub(ctx, f.ServiceID, &repo, &inst, nil, true); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("set installation %d err = %v, want ErrNotFound", inst, err)
		}
	}
	if svc := getService(t, st, f.ServiceID); *svc.GithubRepoID != 55 || svc.GithubInstallationID != nil || svc.AutoDeploy {
		t.Fatalf("a refused link changed the service: %+v", svc)
	}
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ServiceGithubAccess(ctx, f.ServiceID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted service err = %v, want ErrNotFound", err)
	}
}

// Review T1-2: a link committed after a concurrent disconnect keeps the
// stored id, because the disconnect's snapshot misses it. The id must be
// unusable then, and stay so when another user links the installation.
func TestLinkRacingDisconnectGivesNoAccess(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a := testutil.Seed(t, st, store.TypeApp)
	b := testutil.Seed(t, st, store.TypeApp)
	d, err := st.CreateDeployment(ctx, a.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	mustLink(t, st, a.UserID, 100)
	repo, inst := int64(55), int64(100)
	err = st.InTx(ctx, func(tx *store.Store) error {
		if err := tx.SetServiceGithub(ctx, a.ServiceID, &repo, &inst, nil, true); err != nil {
			return err
		}
		return st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(a.UserID), 100) // another connection
	})
	if err != nil {
		t.Fatal(err)
	}
	if svc := getService(t, st, a.ServiceID); svc.GithubInstallationID == nil {
		t.Fatal("setup: the disconnect saw the uncommitted link")
	}
	wantAccess(t, st, a.ServiceID, d.ID, 55, 0)
	mustLink(t, st, b.UserID, 100)
	wantAccess(t, st, a.ServiceID, d.ID, 55, 0)
	targets, err := st.PushTargets(ctx, 55, "main")
	if err != nil || len(targets) != 1 || targets[0].InstallationID == nil || targets[0].SameWorkspace {
		t.Fatalf("targets %+v, %v: A must not own B's installation", targets, err)
	}
}

// Review T1-5: targets come in id order (the lock order), and a removed
// installation that a service still names has no owner.
func TestPushTargetsOrderAndRemovedInstallation(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	mustLink(t, st, f.UserID, 100)
	// Neither inserted nor slugged in id order, so no scan yields it by chance.
	for i, id := range []string{"s-c", "s-a", "s-b"} {
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","slug","serviceType","branch","githubRepoId","githubInstallationId")
			VALUES ($1,$2,$1,$3,'app','main',55,100)`, id, f.ProjectID, fmt.Sprintf("slug-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE "GithubInstallation" SET "removedAt" = now()`); err != nil {
		t.Fatal(err)
	}
	got, err := st.PushTargets(ctx, 55, "main")
	if err != nil || len(got) != 3 || got[0].ServiceID != "s-a" || got[1].ServiceID != "s-b" || got[2].ServiceID != "s-c" {
		t.Fatalf("targets %+v, %v, want s-a, s-b, s-c", got, err)
	}
	for _, p := range got {
		if p.SameWorkspace {
			t.Fatalf("removed installation has an owner: %+v", p)
		}
	}
}

// T3-2: the user's own removed installations, whoever removed them.
func TestRemovedInstallationIDs(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a := testutil.Seed(t, st, store.TypeApp)
	b := testutil.Seed(t, st, store.TypeApp)
	ids := func(userID string) []int64 {
		t.Helper()
		got, err := st.RemovedInstallationIDs(ctx, store.PersonalWorkspaceID(userID))
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		return got
	}
	for _, id := range []int64{100, 101, 102, 103} {
		mustLink(t, st, a.UserID, id)
	}
	if got := ids(a.UserID); len(got) != 0 {
		t.Fatalf("nothing removed yet: %v", got)
	}
	if err := st.UnlinkInstallation(ctx, store.PersonalWorkspaceID(a.UserID), 101); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[int64]string{102: store.InstallationRemoved, 103: store.InstallationSuspended} {
		if err := st.MarkInstallation(ctx, id, state); err != nil {
			t.Fatal(err)
		}
	}
	if got := ids(a.UserID); !slices.Equal(got, []int64{101, 102}) {
		t.Errorf("removed = %v, want [101 102]", got)
	}
	if got := ids(b.UserID); len(got) != 0 {
		t.Errorf("another user's: %v", got)
	}
	mustLink(t, st, a.UserID, 101) // restored
	mustLink(t, st, b.UserID, 102) // now B's
	if got := ids(a.UserID); len(got) != 0 {
		t.Errorf("after relinking: %v", got)
	}
}

func TestSetLastPush(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	const sha = "a1b2c3d4e5f60718293a4b5c6d7e8f9001122334"
	at := time.Date(2027, 1, 1, 12, 0, 0, 123e6, time.FixedZone("x", 3600))
	set := func(lp store.LastPush, want string) {
		t.Helper()
		if err := st.SetLastPush(ctx, f.ServiceID, lp); err != nil {
			t.Fatal(err)
		}
		var got, exp any
		if err := json.Unmarshal(getService(t, st, f.ServiceID).LastPush, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want), &exp); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, exp) {
			t.Fatalf("lastPush %v, want %v", got, exp)
		}
	}
	queued := `{"sha":"` + sha + `","outcome":"queued","deploymentId":"d1","at":"2027-01-01T11:00:00.123Z"}`
	set(store.LastPush{Sha: sha, Outcome: store.PushQueued, DeploymentID: ptr("d1"), At: at}, queued)
	// A push that arrived earlier but took the lock later changes nothing.
	set(store.LastPush{Sha: sha, Outcome: store.PushSkippedCI, At: at.Add(-time.Millisecond)}, queued)
	set(store.LastPush{Sha: sha, Outcome: store.PushRateLimited, At: at.Add(time.Second)},
		`{"sha":"`+sha+`","outcome":"rate_limited","deploymentId":null,"at":"2027-01-01T11:00:01.123Z"}`)

	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "deletedAt" = now() WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.ServiceID, "missing"} {
		if err := st.SetLastPush(ctx, id, store.LastPush{Sha: sha, Outcome: store.PushQueued, At: at}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", id, err)
		}
	}
}
