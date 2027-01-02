package api

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestListDeploymentsIsOwnerScoped(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	other := testutil.Seed(t, hs.st, store.TypeNodejs)
	tok := hs.token(f.UserID)
	expectBody(t, hs.do("GET", "/deployments", tok, nil), `[]`)

	dep, _ := hs.st.CreateDeployment(context.Background(), f.ServiceID, "main")
	hs.st.CreateDeployment(context.Background(), other.ServiceID, "main")

	list := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+f.ServiceID, tok, nil))
	if len(list) != 1 || list[0]["id"] != dep.ID || list[0]["status"] != "queued" || list[0]["stoppedAt"] != nil || len(list[0]) != 25 || list[0]["role"] != "owner" || list[0]["containerState"] != nil || list[0]["containerExitCode"] != nil || list[0]["containerStateAt"] != nil || list[0]["commitUrl"] != nil || list[0]["trigger"] != "manual" || list[0]["commitMessage"] != nil || list[0]["commitAuthor"] != nil || list[0]["builtCommitSha"] != nil ||
		list[0]["builder"] != nil || list[0]["buildInfo"] != nil || fmt.Sprint(list[0]["warnings"]) != "[]" {
		t.Fatalf("list %v", list)
	}
	if all := decode[[]map[string]any](t, hs.do("GET", "/deployments", tok, nil)); len(all) != 1 {
		t.Fatalf("other users' deployments leaked: %v", all)
	}
	if foreign := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+other.ServiceID, tok, nil)); len(foreign) != 0 {
		t.Fatalf("foreign %v", foreign)
	}
}

// A malformed serviceId (NUL, invalid UTF-8, too long) must answer exactly like
// a missing or foreign one, never a Postgres 500.
func TestListDeploymentsMalformedServiceIDAnswersLikeMissing(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	hs.st.CreateDeployment(context.Background(), f.ServiceID, "main")
	tok := hs.token(f.UserID)
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	for _, bad := range []string{"a\x00b", "\xff\xfe", "a b", "../x", string(long), "nosuchservice"} {
		rec := hs.do("GET", "/deployments?serviceId="+url.QueryEscape(bad), tok, nil)
		expectStatus(t, rec, 200)
		expectBody(t, rec, `[]`)
	}
}

func TestListDeploymentsHidesSoftDeletedServices(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	hs.st.CreateDeployment(context.Background(), f.ServiceID, "main")
	tok := hs.token(f.UserID)
	expectStatus(t, hs.do("DELETE", "/services/"+f.ServiceID, tok, nil), 202)
	expectBody(t, hs.do("GET", "/deployments", tok, nil), `[]`)
	expectBody(t, hs.do("GET", "/deployments?serviceId="+f.ServiceID, tok, nil), `[]`)
}

func TestListDeploymentsRequiresAuth(t *testing.T) {
	hs := newHarness(t)
	expectStatus(t, hs.do("GET", "/deployments", "", nil), 401)
}

// The UI asks for one service's deployments per panel: a user with two
// services must get only the requested service's rows back (STAFF-1).
func TestListDeploymentsServiceFilterWithinOneOwner(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	second, err := hs.st.CreateService(ctx, store.NewService{
		ProjectID: f.ProjectID, Name: "second", ServiceType: "redis", Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	d1, err := hs.st.CreateDeployment(ctx, f.ServiceID, "main")
	if err != nil {
		t.Fatal(err)
	}
	d2, err := hs.st.CreateDeployment(ctx, second.ID, "latest")
	if err != nil {
		t.Fatal(err)
	}
	tok := hs.token(f.UserID)

	all := decode[[]map[string]any](t, hs.do("GET", "/deployments", tok, nil))
	if len(all) != 2 {
		t.Fatalf("unfiltered list = %d rows, want 2", len(all))
	}
	for _, c := range []struct{ serviceID, depID string }{{f.ServiceID, d1.ID}, {second.ID, d2.ID}} {
		got := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+c.serviceID, tok, nil))
		if len(got) != 1 || got[0]["id"] != c.depID || got[0]["serviceId"] != c.serviceID {
			t.Fatalf("filter %s returned %v, want only %s", c.serviceID, got, c.depID)
		}
	}
}

// At most the 50 newest deployments come back, newest first (STAFF-2).
func TestListDeploymentsNewestFirstAndCappedAt50(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	var ids []string
	for i := 0; i < 52; i++ {
		d, err := hs.st.CreateDeployment(ctx, f.ServiceID, "main")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	got := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+f.ServiceID, hs.token(f.UserID), nil))
	if len(got) != 50 {
		t.Fatalf("got %d rows, want the 50 newest", len(got))
	}
	for i, row := range got {
		want := ids[len(ids)-1-i]
		if row["id"] != want {
			t.Fatalf("row %d is %v, want %s (newest first); the two oldest must be dropped", i, row["id"], want)
		}
	}
}

// Container status: shown only for a live deployment, to its owner, while the
// worker's last completed round is younger than 2 minutes.
func TestListDeploymentsContainerState(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	dep, _ := hs.st.CreateDeployment(ctx, f.ServiceID, "main")
	if err := hs.st.MarkDeployed(ctx, dep.ID, store.DeployedInfo{ContainerID: "c1", ContainerPort: 8080}); err != nil {
		t.Fatal(err)
	}
	row := func() map[string]any {
		t.Helper()
		l := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+f.ServiceID, hs.token(f.UserID), nil))
		if len(l) != 1 {
			t.Fatalf("list %v", l)
		}
		return l[0]
	}
	isNull := func(what string) {
		t.Helper()
		r := row()
		for _, k := range []string{"containerState", "containerExitCode", "containerStateAt"} {
			if v, ok := r[k]; !ok || v != nil {
				t.Fatalf("%s: %s = %v (present %v), want null", what, k, v, ok)
			}
		}
	}
	code := 137
	if err := hs.st.RecordContainerRound(ctx); err != nil {
		t.Fatal(err)
	}
	isNull("not observed")
	if _, err := hs.st.SetContainerState(ctx, dep.ID, "c1", store.ContainerExited, &code); err != nil {
		t.Fatal(err)
	}
	r := row()
	at, _ := r["containerStateAt"].(string)
	if _, err := time.Parse(time.RFC3339, at); err != nil || r["containerState"] != "exited" || r["containerExitCode"] != float64(137) || r["status"] != "deployed" {
		t.Fatalf("row %v (%v)", r, err)
	}
	if l := decode[[]map[string]any](t, hs.do("GET", "/deployments?serviceId="+f.ServiceID, hs.token(other.UserID), nil)); len(l) != 0 {
		t.Fatalf("another user sees %v", l)
	}
	if _, err := pool.Exec(ctx, `UPDATE "WorkerRound" SET "completedAt" = now() - interval '3 minutes'`); err != nil {
		t.Fatal(err)
	}
	isNull("old round")
	if err := hs.st.RecordContainerRound(ctx); err != nil {
		t.Fatal(err)
	}
	if row()["containerState"] != "exited" {
		t.Fatal("a new round shows the state again")
	}
	if err := hs.st.MarkStopped(ctx, []string{dep.ID}); err != nil {
		t.Fatal(err)
	}
	isNull("retired")
}
