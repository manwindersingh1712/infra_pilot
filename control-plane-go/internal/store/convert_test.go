package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// Plan 4 Task 13: the store calls of a conversion.
func TestConvertStoreCalls(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	docker := testutil.Seed(t, st, store.TypeDocker)
	node := testutil.Seed(t, st, store.TypeNodejs)
	testutil.Seed(t, st, store.TypeApp) // never listed
	gone := testutil.Seed(t, st, store.TypeReact)
	if err := st.SoftDeleteService(ctx, gone.ServiceID); err != nil {
		t.Fatal(err)
	}

	legacy, err := st.ListLegacyServices(ctx)
	if err != nil || len(legacy) != 2 || legacy[0].ID != docker.ServiceID || legacy[1].ID != node.ServiceID {
		t.Fatalf("legacy %+v %v", legacy, err)
	}

	// LastDeployedImage: the running deployment first, else the newest
	// retired one; never a failed or unbuilt one.
	if _, err := st.LastDeployedImage(ctx, docker.ServiceID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("never deployed: %v", err)
	}
	mk := func(status, image string, stopped bool) {
		t.Helper()
		d, err := st.CreateDeployment(ctx, docker.ServiceID, "main")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "status" = $2, "image" = NULLIF($3, ''),
			"stoppedAt" = CASE WHEN $4 THEN now() END WHERE "id" = $1`, d.ID, status, image, stopped); err != nil {
			t.Fatal(err)
		}
	}
	mk("deployed", "img:live", false)
	mk("deployed", "img:retired-newer", true)
	mk("failed", "img:failed", false)
	mk("deployed", "", false)
	if img, err := st.LastDeployedImage(ctx, docker.ServiceID); err != nil || img != "img:live" {
		t.Fatalf("image %q %v", img, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "Deployment" SET "stoppedAt" = now() WHERE "image" = 'img:live'`); err != nil {
		t.Fatal(err)
	}
	if img, err := st.LastDeployedImage(ctx, docker.ServiceID); err != nil || img != "img:retired-newer" {
		t.Fatalf("image %q %v", img, err)
	}

	// GetServiceDetectRun: this service's run only, with the freshness flag.
	id, _, err := st.CreateDetectRun(ctx, node.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishDetectRun(ctx, id, store.DetectDone, json.RawMessage(`{"builder":"railpack"}`)); err != nil {
		t.Fatal(err)
	}
	run, fresh, err := st.GetServiceDetectRun(ctx, node.ServiceID, id, 3600e9)
	if err != nil || !fresh || run.Status != store.DetectDone || string(run.Result) != `{"builder": "railpack"}` {
		t.Fatalf("run %+v %v %v", run, fresh, err)
	}
	if _, fresh, _ := st.GetServiceDetectRun(ctx, node.ServiceID, id, 1); fresh {
		t.Fatal("a 1 ns window is fresh")
	}
	if _, _, err := st.GetServiceDetectRun(ctx, docker.ServiceID, id, 3600e9); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another service's run: %v", err)
	}

	// ConvertServiceType: only from the expected type, only a live service.
	if err := st.ConvertServiceType(ctx, node.ServiceID, store.TypeDocker, store.TypeApp); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrong from type: %v", err)
	}
	if err := st.ConvertServiceType(ctx, gone.ServiceID, store.TypeReact, store.TypeApp); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if err := st.ConvertServiceType(ctx, node.ServiceID, store.TypeNodejs, store.TypeApp); err != nil {
		t.Fatal(err)
	}
	if svc, err := st.GetService(ctx, node.ServiceID); err != nil || svc.ServiceType != store.TypeApp {
		t.Fatalf("%+v %v", svc, err)
	}
	if legacy, _ := st.ListLegacyServices(ctx); len(legacy) != 1 {
		t.Fatalf("after convert %+v", legacy)
	}
}
