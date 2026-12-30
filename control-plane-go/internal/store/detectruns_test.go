package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestDetectRunRoundTrip(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)

	var id string
	var created bool
	err := st.InTx(ctx, func(tx *store.Store) error {
		var err error
		id, created, err = tx.CreateDetectRun(ctx, f.ServiceID)
		return err
	})
	if err != nil || id == "" || !created {
		t.Fatalf("create: %q %v %v", id, created, err)
	}
	run, err := st.GetDetectRunForOwner(ctx, f.UserID, f.ServiceID, id)
	if err != nil || run.Status != store.DetectQueued || run.Result != nil || run.ServiceID != f.ServiceID {
		t.Fatalf("queued run: %+v %v", run, err)
	}
	b, _ := json.Marshal(run)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if v, has := m["result"]; !has || v != nil || m["status"] != "queued" || len(m) != 6 {
		t.Fatalf("JSON: %s", b)
	}

	pending, err := st.PendingDetectRun(ctx, f.ServiceID, 3*time.Minute)
	if err != nil || pending.ID != id {
		t.Fatalf("pending: %+v %v", pending, err)
	}

	started, err := st.StartDetectRun(ctx, id, time.Hour)
	if err != nil || !started {
		t.Fatalf("start: %v %v", started, err)
	}
	// A retried activity starts the same run again.
	if started, err := st.StartDetectRun(ctx, id, time.Hour); err != nil || !started {
		t.Fatalf("restart: %v %v", started, err)
	}
	if pending, err := st.PendingDetectRun(ctx, f.ServiceID, 3*time.Minute); err != nil || pending.Status != store.DetectRunning {
		t.Fatalf("running is pending: %+v %v", pending, err)
	}

	result := json.RawMessage(`{"builder":"railpack","providers":["node"]}`)
	if err := st.FinishDetectRun(ctx, id, store.DetectDone, result); err != nil {
		t.Fatal(err)
	}
	run, err = st.GetDetectRunForOwner(ctx, f.UserID, f.ServiceID, id)
	if err != nil || run.Status != store.DetectDone {
		t.Fatalf("done run: %+v %v", run, err)
	}
	var got map[string]any
	if err := json.Unmarshal(run.Result, &got); err != nil || got["builder"] != "railpack" {
		t.Fatalf("result %s: %v", run.Result, err)
	}
	if !run.UpdatedAt.After(run.CreatedAt.Time) && !run.UpdatedAt.Equal(run.CreatedAt.Time) {
		t.Fatalf("updatedAt %v before createdAt %v", run.UpdatedAt, run.CreatedAt)
	}
	// Finished: no longer pending, cannot be started, finishing again is a no-op.
	if _, err := st.PendingDetectRun(ctx, f.ServiceID, 3*time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending after done: %v", err)
	}
	if started, err := st.StartDetectRun(ctx, id, time.Hour); err != nil || started {
		t.Fatalf("start finished run: %v %v", started, err)
	}
	if err := st.FinishDetectRun(ctx, id, store.DetectFailed, json.RawMessage(`{"hints":["x"]}`)); err != nil {
		t.Fatalf("finish twice: %v", err)
	}
	if run, _ := st.GetDetectRunForOwner(ctx, f.UserID, f.ServiceID, id); run.Status != store.DetectDone {
		t.Fatalf("second finish overwrote the run: %+v", run)
	}

	if err := st.FinishDetectRun(ctx, id, store.DetectRunning, nil); err == nil {
		t.Fatal("FinishDetectRun accepted a non-final status")
	}
	if err := st.FinishDetectRun(ctx, "missing", store.DetectDone, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("finish missing: %v", err)
	}
	if started, err := st.StartDetectRun(ctx, "missing", time.Hour); err != nil || started {
		t.Fatalf("start missing: %v %v", started, err)
	}
}

func TestPendingDetectRunMaxAge(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	if _, err := st.PendingDetectRun(ctx, f.ServiceID, 3*time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no runs: %v", err)
	}
	id, _, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	age := func(id, by string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE "DetectRun" SET "createdAt" = now() - $2::interval WHERE "id" = $1`, id, by); err != nil {
			t.Fatal(err)
		}
	}
	age(id, "4 minutes")
	if _, err := st.PendingDetectRun(ctx, f.ServiceID, 3*time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old run is pending: %v", err)
	}
	// STAFF-6: an unfinished run younger than DetectRunStale still blocks a
	// new one: create hands back the same run.
	if again, created, err := st.CreateDetectRun(ctx, f.ServiceID); err != nil || created || again != id {
		t.Fatalf("create over a 4-minute run: %q created=%v err=%v, want %q", again, created, err, id)
	}
	// Older than DetectRunStale: deleted, and a new run takes its place.
	age(id, "6 minutes")
	newer, created, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil || !created || newer == id {
		t.Fatalf("create over a stale run: %q created=%v err=%v", newer, created, err)
	}
	if run, err := st.PendingDetectRun(ctx, f.ServiceID, 3*time.Minute); err != nil || run.ID != newer {
		t.Fatalf("pending: %+v %v", run, err)
	}
}

// Creating a run deletes the service's finished runs and its unfinished
// runs older than DetectRunStale (STAFF-6), not other services' runs.
func TestCreateDetectRunDeletesFinishedAndStaleRuns(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)

	mustCreate := func(serviceID string) string {
		t.Helper()
		id, created, err := st.CreateDetectRun(ctx, serviceID)
		if err != nil || !created {
			t.Fatalf("create: %q created=%v err=%v", id, created, err)
		}
		return id
	}
	done := mustCreate(f.ServiceID)
	if err := st.FinishDetectRun(ctx, done, store.DetectDone, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	failed := mustCreate(f.ServiceID)
	if err := st.FinishDetectRun(ctx, failed, store.DetectFailed, json.RawMessage(`{"hints":[]}`)); err != nil {
		t.Fatal(err)
	}
	// A run whose workflow died while running (nothing will finish it).
	stale := mustCreate(f.ServiceID)
	if ok, err := st.StartDetectRun(ctx, stale, time.Hour); err != nil || !ok {
		t.Fatalf("start: %v %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE "DetectRun" SET "createdAt" = now() - interval '6 minutes' WHERE "id" = $1`, stale); err != nil {
		t.Fatal(err)
	}
	// Another service's finished and stale runs are not touched.
	otherDone, otherStale := "od-"+other.ServiceID, "os-"+other.ServiceID
	if _, err := pool.Exec(ctx, `INSERT INTO "DetectRun" ("id","serviceId","status","createdAt","updatedAt") VALUES
		($1, $3, 'done', now(), now()), ($2, $3, 'running', now() - interval '6 minutes', now())`,
		otherDone, otherStale, other.ServiceID); err != nil {
		t.Fatal(err)
	}

	fresh := mustCreate(f.ServiceID)
	exists := func(id string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "DetectRun" WHERE "id" = $1)`, id).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if exists(done) || exists(failed) || exists(stale) || !exists(fresh) || !exists(otherDone) || !exists(otherStale) {
		t.Fatalf("after create: done=%v failed=%v stale=%v fresh=%v otherDone=%v otherStale=%v",
			exists(done), exists(failed), exists(stale), exists(fresh), exists(otherDone), exists(otherStale))
	}
	// The worker finishing a deleted (superseded) run gets ErrNotFound.
	if err := st.FinishDetectRun(ctx, stale, store.DetectDone, json.RawMessage(`{}`)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("finish deleted run: %v", err)
	}
}

// STAFF-6: concurrent creates for one service (two tabs, a double click)
// share one unfinished run; exactly one of them creates it.
func TestCreateDetectRunConcurrentCallsShareOneRun(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	const n = 8
	var (
		wg      sync.WaitGroup
		start   = make(chan struct{})
		ids     [n]string
		created [n]bool
		errs    [n]error
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = st.InTx(ctx, func(tx *store.Store) error {
				var err error
				ids[i], created[i], err = tx.CreateDetectRun(ctx, f.ServiceID)
				if err != nil {
					return err
				}
				// Hold the transaction open, as the API does while it
				// writes the outbox event, so the calls overlap.
				time.Sleep(50 * time.Millisecond)
				return nil
			})
		}()
	}
	close(start)
	wg.Wait()
	nCreated := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("call %d got run %q, call 0 got %q", i, ids[i], ids[0])
		}
		if created[i] {
			nCreated++
		}
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "DetectRun" WHERE "serviceId" = $1`, f.ServiceID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if nCreated != 1 || rows != 1 {
		t.Fatalf("created by %d calls, %d rows; want 1 and 1", nCreated, rows)
	}
}

func TestCreateDetectRunNeedsLiveService(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	if _, _, err := st.CreateDetectRun(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing service: %v", err)
	}
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateDetectRun(ctx, f.ServiceID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted service: %v", err)
	}
}

func TestDetectRunCascadesOnServiceDelete(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	id, _, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM "Service" WHERE "id" = $1`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "DetectRun" WHERE "id" = $1`, id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("run survived the service delete: n=%d err=%v", n, err)
	}
}

func TestGetDetectRunForOwnerChecksOwnerAndService(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	intruder := testutil.Seed(t, st, store.TypeApp)
	id, _, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ user, svc, run string }{
		"other user":             {intruder.UserID, f.ServiceID, id},
		"other user's service":   {intruder.UserID, intruder.ServiceID, id},
		"run of another service": {f.UserID, "missing", id},
		"missing run":            {f.UserID, f.ServiceID, "missing"},
	} {
		if _, err := st.GetDetectRunForOwner(ctx, c.user, c.svc, c.run); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", name, err)
		}
	}
	// The intruder's own service does not unlock someone else's run.
	other, _, _ := st.CreateDetectRun(ctx, intruder.ServiceID)
	if _, err := st.GetDetectRunForOwner(ctx, f.UserID, intruder.ServiceID, other); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign run: %v", err)
	}
	if _, err := st.GetDetectRunForOwner(ctx, f.UserID, f.ServiceID, other); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("run of another service under own service: %v", err)
	}
	// A soft-deleted service hides its runs.
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetDetectRunForOwner(ctx, f.UserID, f.ServiceID, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted service: %v", err)
	}
}

func TestGetDetectRun(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	id, _, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.GetDetectRun(ctx, id)
	if err != nil || run.ID != id || run.ServiceID != f.ServiceID || run.Status != store.DetectQueued {
		t.Fatalf("get: %+v %v", run, err)
	}
	if _, err := st.GetDetectRun(ctx, "cmissingrun0000000000"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

// STAFF-1 / STAFF-5: a run too old to start is finished as detect_timeout
// by StartDetectRun; a run finished after the stale window keeps
// detect_timeout; the stale flag uses the database clock.
func TestDetectRunStaleRules(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	age := func(id string, d time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE "DetectRun" SET "createdAt" = now() - $2::bigint * interval '1 millisecond' WHERE "id" = $1`,
			id, d.Milliseconds()); err != nil {
			t.Fatal(err)
		}
	}
	id, _, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if run, _ := st.GetDetectRun(ctx, id); run.Stale {
		t.Fatal("fresh run is stale")
	}
	age(id, 2*time.Minute)
	if ok, err := st.StartDetectRun(ctx, id, time.Minute); err != nil || ok {
		t.Fatalf("too old to start: %v %v", ok, err)
	}
	run, _ := st.GetDetectRun(ctx, id)
	if run.Status != store.DetectFailed || string(run.Result) != `{"code": "detect_timeout", "hints": []}` || run.Stale {
		t.Fatalf("expired run %+v %s", run, run.Result)
	}

	id2, _, err := st.CreateDetectRun(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.StartDetectRun(ctx, id2, time.Minute); err != nil || !ok {
		t.Fatalf("start: %v %v", ok, err)
	}
	age(id2, store.DetectRunStale+time.Second)
	if run, _ := st.GetDetectRun(ctx, id2); !run.Stale {
		t.Fatal("old running run is not stale")
	}
	if err := st.FinishDetectRun(ctx, id2, store.DetectDone, json.RawMessage(`{"builder":"railpack"}`)); err != nil {
		t.Fatal(err)
	}
	run, _ = st.GetDetectRun(ctx, id2)
	if run.Status != store.DetectFailed || !strings.Contains(string(run.Result), "detect_timeout") || run.Stale {
		t.Fatalf("late finish %+v %s", run, run.Result)
	}
}

func TestDeleteUnfinishedDetectRuns(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	open, _, _ := st.CreateDetectRun(ctx, f.ServiceID)
	otherRun, _, _ := st.CreateDetectRun(ctx, other.ServiceID)
	if _, err := pool.Exec(ctx, `INSERT INTO "DetectRun" ("id","serviceId","status","updatedAt") VALUES ('cdone0000000000000000', $1, 'done', now())`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUnfinishedDetectRuns(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{open: false, otherRun: true, "cdone0000000000000000": true} {
		if _, err := st.GetDetectRun(ctx, id); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", id, err == nil, want)
		}
	}
}
