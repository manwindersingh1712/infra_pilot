package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func ptr[T any](v T) *T { return &v }

func TestCreateAndListDeployments(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)

	first, err := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != store.StatusQueued || first.CommitSha != "main" || first.Image != nil || first.StoppedAt != nil {
		t.Fatalf("got %+v", first)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "createdAt" = now() - interval '1 minute' WHERE "id" = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	second, _ := st.CreateDeployment(ctx, f.ServiceID, "abc1234")

	list, err := st.ListDeployments(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("want newest first, got %+v", list)
	}
	all, _ := st.ListDeployments(ctx, "")
	other, _ := st.ListDeployments(ctx, "missing")
	if len(all) != 2 || len(other) != 0 {
		t.Fatalf("all=%d other=%d", len(all), len(other))
	}
	ok, _ := st.DeploymentExists(ctx, first.ID)
	missing, _ := st.DeploymentExists(ctx, "nope")
	if !ok || missing {
		t.Fatal("DeploymentExists wrong")
	}
	b, _ := json.Marshal(first)
	var m map[string]any
	json.Unmarshal(b, &m)
	if _, has := m["builtCommitSha"]; !has || len(m) != 17 { // PROD-3 added builtCommitSha
		t.Fatalf("JSON keys: %v", m)
	}
}

func TestClaimDeploymentHasExactlyOneWinner(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")

	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won, err := st.ClaimDeployment(ctx, d.ID, store.StatusQueued, store.StatusDeploying)
			if err != nil {
				t.Error(err)
			}
			if won {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d winners, want 1", wins.Load())
	}
	got, _ := st.GetDeployment(ctx, d.ID)
	if got.Status != store.StatusDeploying {
		t.Fatalf("status = %s", got.Status)
	}
}

func TestGetJobJoinsServiceAndProject(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "abc1234")

	j, err := st.GetJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j.DeploymentID != d.ID || j.ServiceID != f.ServiceID || j.ProjectID != f.ProjectID ||
		j.ServiceType != "nodejs" || j.Branch != "main" || j.CommitSha != "abc1234" ||
		j.RepoURL == nil || j.Image != nil || j.Status != store.StatusQueued {
		t.Fatalf("got %+v", j)
	}
	// Plan 4 P2-2: the system variables need the service's name and slug;
	// GitCommitSha is set by the build step only.
	if j.ServiceName != "svc" || j.Slug != "svc" || j.GitCommitSha != "" {
		t.Fatalf("name %q slug %q gitCommitSha %q", j.ServiceName, j.Slug, j.GitCommitSha)
	}
	if _, err := st.GetJob(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildAndDeployLifecycle(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	old, _ := st.CreateDeployment(ctx, f.ServiceID, "v1")
	cur, _ := st.CreateDeployment(ctx, f.ServiceID, "v2")

	if err := st.MarkBuilt(ctx, cur.ID, "reg/svc:v2", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []store.Deployment{old, cur} {
		err := st.MarkDeployed(ctx, d.ID, store.DeployedInfo{
			ContainerID: "ctr-" + d.ID, ContainerPort: 3000, RuntimeURL: ptr("http://x.localhost"),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, _ := st.GetDeployment(ctx, cur.ID)
	if got.Status != store.StatusDeployed || *got.Image != "reg/svc:v2" || got.HostPort != nil ||
		*got.ContainerPort != 3000 || *got.RuntimeURL != "http://x.localhost" {
		t.Fatalf("got %+v", got)
	}

	live, _ := st.ListLiveDeployments(ctx, f.ServiceID, cur.ID)
	if len(live) != 1 || live[0].ID != old.ID {
		t.Fatalf("live = %+v", live)
	}
	running, _ := st.ListRunningDeployments(ctx)
	if len(running) != 2 {
		t.Fatalf("running = %+v", running)
	}

	if err := st.MarkStopped(ctx, []string{old.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkStopped(ctx, nil); err != nil {
		t.Fatal(err)
	}
	stopped, _ := st.GetDeployment(ctx, old.ID)
	if stopped.StoppedAt == nil {
		t.Fatal("stoppedAt not set")
	}
	live, _ = st.ListLiveDeployments(ctx, f.ServiceID, cur.ID)
	running, _ = st.ListRunningDeployments(ctx)
	if len(live) != 0 || len(running) != 1 || running[0].ID != cur.ID {
		t.Fatalf("after stop: live=%d running=%+v", len(live), running)
	}
}

func TestManagedDeploymentKeepsHostPortAndVolume(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeRedis)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "latest")
	err := st.MarkDeployed(ctx, d.ID, store.DeployedInfo{
		ContainerID: "c", HostPort: ptr(20001), ContainerPort: 6379, VolumePath: ptr("cp-vol-x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetDeployment(ctx, d.ID)
	if *got.HostPort != 20001 || *got.VolumePath != "cp-vol-x" || got.RuntimeURL != nil {
		t.Fatalf("got %+v", got)
	}
	ports, _ := st.UsedHostPorts(ctx)
	if !slices.Equal(ports, []int{20001}) {
		t.Fatalf("ports = %v", ports)
	}
	if err := st.SetDeploymentStatus(ctx, "missing", store.StatusFailed); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestMarkFailedNeverOverwritesDeployed(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	live, _ := st.CreateDeployment(ctx, f.ServiceID, "v1")
	building, _ := st.CreateDeployment(ctx, f.ServiceID, "v2")
	if err := st.MarkDeployed(ctx, live.ID, store.DeployedInfo{ContainerID: "c", ContainerPort: 1}); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ClaimDeployment(ctx, building.ID, store.StatusQueued, store.StatusDeploying); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}

	changed, err := st.MarkFailed(ctx, live.ID)
	if err != nil || changed {
		t.Fatalf("deployed row: changed=%v err=%v", changed, err)
	}
	if d, _ := st.GetDeployment(ctx, live.ID); d.Status != store.StatusDeployed {
		t.Fatalf("deployed row became %s", d.Status)
	}
	changed, err = st.MarkFailed(ctx, building.ID)
	if err != nil || !changed {
		t.Fatalf("deploying row: changed=%v err=%v", changed, err)
	}
	if d, _ := st.GetDeployment(ctx, building.ID); d.Status != store.StatusFailed {
		t.Fatalf("deploying row is %s", d.Status)
	}
	// SEC-3 (T23r1): failing an already-failed row changes nothing.
	if changed, err := st.MarkFailed(ctx, building.ID); err != nil || changed {
		t.Fatalf("already-failed row: changed=%v err=%v", changed, err)
	}
	if changed, err := st.MarkFailed(ctx, "unknown"); err != nil || changed {
		t.Fatalf("unknown id: changed=%v err=%v", changed, err)
	}
}

func TestMarkBuiltAndMarkDeployedReportMissingRows(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	if err := st.MarkBuilt(ctx, "missing", "img", "", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("MarkBuilt err = %v", err)
	}
	err := st.MarkDeployed(ctx, "missing", store.DeployedInfo{ContainerID: "c", ContainerPort: 1})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("MarkDeployed err = %v", err)
	}
}

// STAFF-1 (T8): branches that had no assertion.
func TestDeploymentQueryFiltersAndNotFound(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)

	if _, err := st.GetDeployment(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetDeployment err = %v", err)
	}
	a, _ := st.CreateDeployment(ctx, f.ServiceID, "v1")
	if err := st.SetDeploymentStatus(ctx, a.ID, store.StatusBuilding); err != nil {
		t.Fatal(err)
	}
	if d, _ := st.GetDeployment(ctx, a.ID); d.Status != store.StatusBuilding {
		t.Fatalf("status = %s", d.Status)
	}

	// no containerId: not live, not running
	if live, _ := st.ListLiveDeployments(ctx, f.ServiceID, "none"); len(live) != 0 {
		t.Fatalf("live = %+v", live)
	}
	// a container that is not deployed is live but not running
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "containerId" = 'c', "hostPort" = 20005 WHERE "id" = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	live, _ := st.ListLiveDeployments(ctx, f.ServiceID, "none")
	running, _ := st.ListRunningDeployments(ctx)
	if len(live) != 1 || len(running) != 0 {
		t.Fatalf("live=%d running=%d", len(live), len(running))
	}

	// MarkStopped keeps the first stoppedAt, and a stopped row frees its host port
	if err := st.MarkStopped(ctx, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	first, _ := st.GetDeployment(ctx, a.ID)
	if err := st.MarkStopped(ctx, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	second, _ := st.GetDeployment(ctx, a.ID)
	if first.StoppedAt == nil || !first.StoppedAt.Equal(second.StoppedAt.Time) {
		t.Fatalf("stoppedAt changed: %v -> %v", first.StoppedAt, second.StoppedAt)
	}
	if ports, _ := st.UsedHostPorts(ctx); len(ports) != 0 {
		t.Fatalf("ports = %v", ports)
	}
}

func TestClaimDeployOneWinnerPerServiceThenBusyUntilItLeavesDeploying(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	var ids []string
	for range 6 {
		d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
		ids = append(ids, d.ID)
	}
	var mu sync.Mutex
	results := map[store.ClaimResult]int{}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := st.ClaimDeploy(ctx, id)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			results[r]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if results[store.ClaimWon] != 1 || results[store.ClaimBusy] != 5 {
		t.Fatalf("results = %v, want 1 won and 5 busy", results)
	}
	var winner string
	if err := pool.QueryRow(ctx, `SELECT "id" FROM "Deployment" WHERE "serviceId" = $1 AND "status" = 'deploying'`, f.ServiceID).Scan(&winner); err != nil {
		t.Fatal(err)
	}
	// Busy rows stay queued and win once the first leaves deploying.
	if _, err := st.MarkFailed(ctx, winner); err != nil {
		t.Fatal(err)
	}
	won := 0
	for _, id := range ids {
		if id == winner {
			continue
		}
		r, err := st.ClaimDeploy(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r == store.ClaimWon {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("%d winners after the first left deploying, want 1", won)
	}
}

func TestClaimDeployDifferentServicesDoNotBlockEachOther(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	a := testutil.Seed(t, st, store.TypeNodejs)
	b := testutil.Seed(t, st, store.TypeNodejs)
	da, _ := st.CreateDeployment(ctx, a.ServiceID, "main")
	db, _ := st.CreateDeployment(ctx, b.ServiceID, "main")
	for _, id := range []string{da.ID, db.ID} {
		if r, err := st.ClaimDeploy(ctx, id); err != nil || r != store.ClaimWon {
			t.Fatalf("claim %s = %v, %v", id, r, err)
		}
	}
}

func TestClaimDeployStaleDeployingRowDoesNotBlock(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	stale, _ := st.CreateDeployment(ctx, f.ServiceID, "v1")
	next, _ := st.CreateDeployment(ctx, f.ServiceID, "v2")
	if r, _ := st.ClaimDeploy(ctx, stale.ID); r != store.ClaimWon {
		t.Fatal("first claim should win")
	}
	if r, _ := st.ClaimDeploy(ctx, next.ID); r != store.ClaimBusy {
		t.Fatalf("fresh deploying row must block, got %v", r)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "updatedAt" = now() - $2::bigint * interval '1 second' WHERE "id" = $1`,
		stale.ID, int64((store.DeployingStaleAfter-time.Minute)/time.Second)); err != nil {
		t.Fatal(err)
	}
	if r, _ := st.ClaimDeploy(ctx, next.ID); r != store.ClaimBusy {
		t.Fatalf("a row just inside the window must still block, got %v", r)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "updatedAt" = now() - $2::bigint * interval '1 second' WHERE "id" = $1`,
		stale.ID, int64((store.DeployingStaleAfter+time.Minute)/time.Second)); err != nil {
		t.Fatal(err)
	}
	if r, err := st.ClaimDeploy(ctx, next.ID); err != nil || r != store.ClaimWon {
		t.Fatalf("a row older than %s must not block: %v, %v", store.DeployingStaleAfter, r, err)
	}
}

func TestClaimDeployOwnDeployingRowWinsAgain(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	for i := range 2 {
		if r, err := st.ClaimDeploy(ctx, d.ID); err != nil || r != store.ClaimWon {
			t.Fatalf("claim %d = %v, %v", i, r, err)
		}
	}
}

func TestClaimDeployNonQueuedRowIsLost(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	if _, err := st.MarkFailed(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := st.ClaimDeploy(ctx, d.ID); err != nil || r != store.ClaimLost {
		t.Fatalf("failed row = %v, %v", r, err)
	}
	if r, err := st.ClaimDeploy(ctx, "missing"); err != nil || r != store.ClaimLost {
		t.Fatalf("missing row = %v, %v", r, err)
	}
}

func TestCreateDeploymentRejectsSoftDeletedService(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDeployment(ctx, f.ServiceID, "main"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted service err = %v, want ErrNotFound", err)
	}
	if _, err := st.CreateDeployment(ctx, "missing", "main"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing service err = %v, want ErrNotFound", err)
	}
	all, _ := st.ListDeployments(ctx, f.ServiceID)
	if len(all) != 0 {
		t.Fatalf("%d deployments were inserted", len(all))
	}
}

func TestClaimDeployAndGetJobIgnoreSoftDeletedService(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeNodejs)
	queued, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	running, _ := st.CreateDeployment(ctx, f.ServiceID, "abc1234")
	if r, err := st.ClaimDeploy(ctx, running.ID); err != nil || r != store.ClaimWon {
		t.Fatalf("claim before delete = %v, %v", r, err)
	}
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{queued.ID, running.ID} {
		if r, err := st.ClaimDeploy(ctx, id); err != nil || r != store.ClaimLost {
			t.Fatalf("ClaimDeploy(%s) after delete = %v, %v, want ClaimLost", id, r, err)
		}
		if _, err := st.GetJob(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("GetJob(%s) after delete err = %v, want ErrNotFound", id, err)
		}
	}
	if d, _ := st.GetDeployment(ctx, queued.ID); d.Status != store.StatusQueued {
		t.Fatalf("queued row moved to %s", d.Status)
	}
}

// STAFF-1: the startup reconcile reattaches nginx to the network of every
// project with a running deployment of a live (not soft-deleted) service.
func TestListRunningProjectIDs(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	running := testutil.Seed(t, st, store.TypeNodejs)
	queued := testutil.Seed(t, st, store.TypeNodejs)
	stopped := testutil.Seed(t, st, store.TypeNodejs)
	deleted := testutil.Seed(t, st, store.TypeNodejs)

	deploy := func(serviceID string) store.Deployment {
		d, err := st.CreateDeployment(ctx, serviceID, "v1")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.MarkDeployed(ctx, d.ID, store.DeployedInfo{ContainerID: "ctr-" + d.ID, ContainerPort: 3000}); err != nil {
			t.Fatal(err)
		}
		return d
	}
	deploy(running.ServiceID)
	deploy(running.ServiceID) // two running deployments, one project ID
	if _, err := st.CreateDeployment(ctx, queued.ServiceID, "v1"); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkStopped(ctx, []string{deploy(stopped.ServiceID).ID}); err != nil {
		t.Fatal(err)
	}
	deploy(deleted.ServiceID)
	if err := st.SoftDeleteService(ctx, deleted.ServiceID); err != nil {
		t.Fatal(err)
	}

	ids, err := st.ListRunningProjectIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []string{running.ProjectID}) {
		t.Fatalf("ids = %v, want [%s]", ids, running.ProjectID)
	}
}

func TestNewDeploymentHasEmptyBuildFields(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	d, err := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if d.Builder != nil || d.BuildInfo != nil || d.Warnings == nil || len(d.Warnings) != 0 {
		t.Fatalf("new deployment: builder=%v buildInfo=%s warnings=%#v", d.Builder, d.BuildInfo, d.Warnings)
	}
	b, _ := json.Marshal(d)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	if string(m["warnings"]) != "[]" || string(m["buildInfo"]) != "null" || string(m["builder"]) != "null" {
		t.Fatalf("JSON: %s", b)
	}
}

func TestMarkBuiltStoresBuildInfo(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	if !mustClaim(t, st, d.ID, store.StatusQueued, store.StatusBuilding) {
		t.Fatal("claim lost")
	}
	info := json.RawMessage(`{"providers":["node"],"versions":{"node":"22.11.0"},"startCommand":"npm start","hints":[]}`)
	if err := st.MarkBuilt(ctx, d.ID, "reg/app:main", "railpack", info); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetDeployment(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusQueued || got.Image == nil || *got.Image != "reg/app:main" ||
		got.Builder == nil || *got.Builder != "railpack" {
		t.Fatalf("got %+v", got)
	}
	var want, have any
	_ = json.Unmarshal(info, &want)
	if err := json.Unmarshal(got.BuildInfo, &have); err != nil {
		t.Fatalf("buildInfo %s: %v", got.BuildInfo, err)
	}
	wb, _ := json.Marshal(want)
	hb, _ := json.Marshal(have)
	if string(wb) != string(hb) {
		t.Fatalf("buildInfo:\n got %s\nwant %s", hb, wb)
	}
	j, err := st.GetJob(ctx, d.ID)
	if err != nil || !slices.Equal(j.Providers, []string{"node"}) {
		t.Fatalf("job providers %v, err %v", j.Providers, err)
	}

	// Legacy callers (no builder, no info) store NULLs.
	d2, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err := st.MarkBuilt(ctx, d2.ID, "reg/app:v2", "", nil); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetDeployment(ctx, d2.ID)
	if got.Builder != nil || got.BuildInfo != nil {
		t.Fatalf("legacy MarkBuilt: builder=%v info=%s", got.Builder, got.BuildInfo)
	}
	j, err = st.GetJob(ctx, d2.ID)
	if err != nil || j.Providers == nil || len(j.Providers) != 0 {
		t.Fatalf("job providers without build info: %#v, err %v", j.Providers, err)
	}
	if err := st.MarkBuilt(ctx, d2.ID, "reg/app:v2", "railpack", json.RawMessage(`not json`)); err == nil {
		t.Fatal("MarkBuilt accepted invalid JSON")
	}
}

func mustClaim(t *testing.T, st *store.Store, id, from, to string) bool {
	t.Helper()
	won, err := st.ClaimDeployment(context.Background(), id, from, to)
	if err != nil {
		t.Fatal(err)
	}
	return won
}

// Providers that are not a string array (a malformed or future buildInfo)
// read as none instead of failing the job.
func TestGetJobProvidersToleratesOddBuildInfo(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	for _, info := range []string{`{}`, `{"providers":null}`, `{"providers":"node"}`, `[]`, `{"providers":{"a":1}}`} {
		d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
		if err := st.MarkBuilt(ctx, d.ID, "img", "railpack", json.RawMessage(info)); err != nil {
			t.Fatalf("%s: %v", info, err)
		}
		j, err := st.GetJob(ctx, d.ID)
		if err != nil || j.Providers == nil || len(j.Providers) != 0 {
			t.Fatalf("%s: providers %#v err %v", info, j.Providers, err)
		}
	}
	// STAFF-5: only string elements count; null, numbers and objects are skipped.
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err := st.MarkBuilt(ctx, d.ID, "img", "railpack", json.RawMessage(`{"providers":[null,1,{"a":1},"node",["x"],true]}`)); err != nil {
		t.Fatal(err)
	}
	j, err := st.GetJob(ctx, d.ID)
	if err != nil || !slices.Equal(j.Providers, []string{"node"}) {
		t.Fatalf("mixed array: providers %#v err %v", j.Providers, err)
	}
}

func TestGetJobReadsSettingsAndSourceImage(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeImage)
	settings := store.ServiceSettings{
		StartCommand: ptr("serve"), TargetPort: ptr(9000), RestartPolicy: "never", Image: ptr("nginx:1.27"),
	}
	if err := st.UpdateServiceSettings(ctx, f.ServiceID, settings); err != nil {
		t.Fatal(err)
	}
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "latest")
	j, err := st.GetJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j.SourceImage == nil || *j.SourceImage != "nginx:1.27" || j.Image != nil ||
		j.Settings.StartCommand == nil || *j.Settings.StartCommand != "serve" ||
		j.Settings.TargetPort == nil || *j.Settings.TargetPort != 9000 || j.Settings.RestartPolicy != "never" ||
		j.Settings.Image == nil || *j.Settings.Image != "nginx:1.27" ||
		j.Settings.Builder == nil || *j.Settings.Builder != "auto" || *j.Settings.RestartMaxRetries != 10 {
		t.Fatalf("job %+v settings %+v", j, j.Settings)
	}
}

func TestAddDeploymentWarning(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	for _, w := range []string{"a", "b"} {
		if err := st.AddDeploymentWarning(ctx, d.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := st.GetDeployment(ctx, d.ID)
	if !slices.Equal(got.Warnings, []string{"a", "b"}) {
		t.Fatalf("warnings %#v", got.Warnings)
	}
	b, _ := json.Marshal(got)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	if string(m["warnings"]) != `["a","b"]` {
		t.Fatalf("JSON warnings %s", m["warnings"])
	}
	// A value with quotes or a backslash is stored as a JSON string, not spliced.
	odd := `port "80" \ said`
	if err := st.AddDeploymentWarning(ctx, d.ID, odd); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetDeployment(ctx, d.ID)
	if len(got.Warnings) != 3 || got.Warnings[2] != odd {
		t.Fatalf("warnings %#v", got.Warnings)
	}
	if err := st.AddDeploymentWarning(ctx, "missing", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

// Plan 4 Task 8 (Task 1 review SEC-4): at most 20 warnings per deployment
// (later ones are dropped, not an error), each cut to 500 characters, and a
// warning already present is not added again (an activity retry repeats it).
func TestAddDeploymentWarningCapTruncateDedupe(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")

	long := strings.Repeat("é", 600) // 600 characters, 1200 bytes
	for _, w := range []string{long, long, "w1", "w1"} {
		if err := st.AddDeploymentWarning(ctx, d.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := st.GetDeployment(ctx, d.ID)
	if len(got.Warnings) != 2 || got.Warnings[0] != strings.Repeat("é", 500) || got.Warnings[1] != "w1" {
		t.Fatalf("warnings %d %q", len(got.Warnings), got.Warnings)
	}
	for i := range 30 {
		if err := st.AddDeploymentWarning(ctx, d.ID, fmt.Sprintf("n%d", i)); err != nil {
			t.Fatalf("warning %d: %v", i, err)
		}
	}
	got, _ = st.GetDeployment(ctx, d.ID)
	if len(got.Warnings) != store.MaxDeploymentWarnings || got.Warnings[19] != "n17" {
		t.Fatalf("warnings %d %q", len(got.Warnings), got.Warnings)
	}
	if err := st.AddDeploymentWarning(ctx, "missing", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

// Plan 4 P2-4 (SEC-1): a deployment other than the given one that left
// queued may have started the database on its volume.
func TestHasOtherStartedDeployment(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypePostgres)
	first, err := st.CreateDeployment(ctx, f.ServiceID, "latest")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.HasOtherStartedDeployment(ctx, f.ServiceID, first.ID); err != nil || got {
		t.Fatalf("only deployment: got %v err %v", got, err)
	}
	second, err := st.CreateDeployment(ctx, f.ServiceID, "latest")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.HasOtherStartedDeployment(ctx, f.ServiceID, first.ID); err != nil || got {
		t.Fatalf("other deployment still queued: got %v err %v", got, err)
	}
	for _, status := range []string{store.StatusBuilding, store.StatusDeploying, store.StatusDeployed, store.StatusFailed} {
		if err := st.SetDeploymentStatus(ctx, second.ID, status); err != nil {
			t.Fatal(err)
		}
		if got, err := st.HasOtherStartedDeployment(ctx, f.ServiceID, first.ID); err != nil || !got {
			t.Fatalf("other deployment %s: got %v err %v", status, got, err)
		}
		if got, err := st.HasOtherStartedDeployment(ctx, f.ServiceID, second.ID); err != nil || got {
			t.Fatalf("the deployment itself (%s) must not count: got %v err %v", status, got, err)
		}
	}
	g := testutil.Seed(t, st, store.TypePostgres)
	if got, err := st.HasOtherStartedDeployment(ctx, g.ServiceID, ""); err != nil || got {
		t.Fatalf("another service's deployments must not count: got %v err %v", got, err)
	}
}

// Part 2 gate PROD-5: one warning removed by its exact text; others stay.
func TestRemoveDeploymentWarning(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "main")
	for _, w := range []string{"a", "b", "c"} {
		if err := st.AddDeploymentWarning(ctx, d.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range []string{"b", "missing"} { // a missing text is a no-op
		if err := st.RemoveDeploymentWarning(ctx, d.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := st.GetDeployment(ctx, d.ID)
	if !slices.Equal(got.Warnings, []string{"a", "c"}) {
		t.Fatalf("warnings %#v", got.Warnings)
	}
	if err := st.RemoveDeploymentWarning(ctx, "00000000-0000-0000-0000-000000000000", "a"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing row: %v", err)
	}
}

// PROD-3 (migration 00007): the commit a build checked out is stored on the
// deployment and read back; an empty or non-hex value stores nothing.
func TestSetBuiltCommitSha(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	d, _ := st.CreateDeployment(ctx, f.ServiceID, "HEAD")
	if d.BuiltCommitSha != nil {
		t.Fatalf("new deployment builtCommitSha = %v, want nil", *d.BuiltCommitSha)
	}
	sha := "0123456789abcdef0123456789abcdef01234567"
	if err := st.SetBuiltCommitSha(ctx, d.ID, strings.ToUpper(sha)); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetDeployment(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BuiltCommitSha == nil || *got.BuiltCommitSha != sha {
		t.Fatalf("builtCommitSha = %v, want %s", got.BuiltCommitSha, sha)
	}
	for _, bad := range []string{"", "main", "xyz0123", "0123456789abcdef0123456789abcdef0123456789"} {
		if err := st.SetBuiltCommitSha(ctx, d.ID, bad); err == nil {
			t.Fatalf("SetBuiltCommitSha(%q) err = nil", bad)
		}
	}
	if err := st.SetBuiltCommitSha(ctx, "missing", sha); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing err = %v", err)
	}
	list, err := st.ListDeployments(ctx, f.ServiceID)
	if err != nil || len(list) != 1 || list[0].BuiltCommitSha == nil || *list[0].BuiltCommitSha != sha {
		t.Fatalf("list = %+v, %v", list, err)
	}
}
