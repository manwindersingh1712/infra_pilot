package store_test

import (
	"context"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestContainerStateWritesOnlyLiveRowsOnChange(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	dep, err := st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	set := func(want bool, container, state string, code *int) {
		t.Helper()
		if ok, err := st.SetContainerState(ctx, dep.ID, container, state, code); err != nil || ok != want {
			t.Fatalf("set %s %s: %v %v, want %v", container, state, ok, err, want)
		}
	}
	live := func(want int) []store.LiveContainer {
		t.Helper()
		l, err := st.ListLiveContainers(ctx)
		if err != nil || len(l) != want {
			t.Fatalf("live %v %v, want %d", l, err, want)
		}
		return l
	}
	live(0)
	set(false, "c1", store.ContainerRunning, nil) // queued
	if err := st.MarkDeployed(ctx, dep.ID, store.DeployedInfo{ContainerID: "c1", ContainerPort: 8080}); err != nil {
		t.Fatal(err)
	}
	if l := live(1)[0]; l.DeploymentID != dep.ID || l.ServiceID != f.ServiceID || l.ContainerID != "c1" || l.State != nil || l.ExitCode != nil {
		t.Fatalf("live %+v", l)
	}
	before, _ := st.GetDeployment(ctx, dep.ID)
	set(true, "c1", store.ContainerRunning, nil)
	set(false, "c1", store.ContainerRunning, nil) // no change
	set(false, "c2", store.ContainerMissing, nil) // another container
	set(true, "c1", store.ContainerExited, ptr(1))

	// Not shown before a completed round, nor once the last one is old.
	get := func() store.Deployment {
		t.Helper()
		d, err := st.GetDeployment(ctx, dep.ID)
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != store.StatusDeployed || d.StoppedAt != nil || !d.UpdatedAt.Equal(before.UpdatedAt.Time) {
			t.Fatalf("status, stoppedAt or updatedAt changed: %+v", d)
		}
		return d
	}
	hidden := func() {
		t.Helper()
		if d := get(); d.ContainerState != nil || d.ContainerExitCode != nil || d.ContainerStateAt != nil {
			t.Fatalf("shown: %+v", d)
		}
	}
	hidden()
	if err := st.RecordContainerRound(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordContainerRound(ctx); err != nil { // a second worker
		t.Fatal(err)
	}
	d := get()
	if d.ContainerState == nil || *d.ContainerState != "exited" || d.ContainerExitCode == nil || *d.ContainerExitCode != 1 || d.ContainerStateAt == nil {
		t.Fatalf("got %+v", d)
	}
	// Only the exit code changes: the time of the last state change stays.
	set(true, "c1", store.ContainerExited, ptr(2))
	if e := get(); *e.ContainerExitCode != 2 || !e.ContainerStateAt.Equal(d.ContainerStateAt.Time) {
		t.Fatalf("got %+v", e)
	}
	if _, err := pool.Exec(ctx, `UPDATE "WorkerRound" SET "completedAt" = now() - interval '121 seconds'`); err != nil {
		t.Fatal(err)
	}
	hidden()

	// A deleted service is neither listed nor written.
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "deletedAt" = now() WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	live(0)
	set(false, "c1", store.ContainerRunning, nil)
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "deletedAt" = NULL WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	// A retired deployment is not written and shows nothing.
	if err := st.MarkStopped(ctx, []string{dep.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordContainerRound(ctx); err != nil {
		t.Fatal(err)
	}
	live(0)
	set(false, "c1", store.ContainerMissing, nil)
	if d, _ := st.GetDeployment(ctx, dep.ID); d.ContainerState != nil || d.ContainerStateAt != nil {
		t.Fatalf("retired deployment shows %+v", d)
	}
}
