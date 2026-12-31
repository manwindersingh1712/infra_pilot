package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func TestParseConvertArgs(t *testing.T) {
	ok := []struct {
		args []string
		want convertOptions
	}{
		{nil, convertOptions{}},
		{[]string{"--dry-run"}, convertOptions{}},
		{[]string{"--apply", "--all-clean"}, convertOptions{Apply: true, AllClean: true}},
		{[]string{"--apply", "--ids", "a, b,,a"}, convertOptions{Apply: true, IDs: []string{"a", "b"}}},
	}
	for _, c := range ok {
		got, err := parseConvertArgs(c.args)
		if err != nil || got.Apply != c.want.Apply || got.AllClean != c.want.AllClean ||
			strings.Join(got.IDs, ",") != strings.Join(c.want.IDs, ",") || got.Wait != convertWait || got.Poll != convertPoll {
			t.Fatalf("%v: %+v %v", c.args, got, err)
		}
	}
	for _, bad := range [][]string{
		{"--apply"}, {"--apply", "--ids", "a", "--all-clean"}, {"--ids", "a"}, {"--all-clean"},
		{"--dry-run", "--apply", "--all-clean"}, {"extra"}, {"--bogus"}, {"--apply", "--ids", " , "},
	} {
		if _, err := parseConvertArgs(bad); err == nil || !strings.Contains(err.Error(), "usage: migrate convert-services") {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

// fakeWorker finishes every queued detect run like the Go worker's
// DetectWorkflow, with the outcome given per service.
func fakeWorker(t *testing.T, st *store.Store, outcomes map[string][2]string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			rows, err := pool.Query(ctx, `SELECT "id", "serviceId" FROM "DetectRun" WHERE "status" = 'queued'`)
			if err == nil {
				var ids, svcs []string
				for rows.Next() {
					var id, svc string
					if rows.Scan(&id, &svc) == nil {
						ids, svcs = append(ids, id), append(svcs, svc)
					}
				}
				rows.Close()
				for i, id := range ids {
					if o, ok := outcomes[svcs[i]]; ok {
						_ = st.FinishDetectRun(ctx, id, o[0], json.RawMessage(o[1]))
					}
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return func() { cancel(); <-done }
}

// Plan 4 Task 13: the dry run detects every legacy service and prints the
// table (no conversion); --apply --all-clean converts the clean ones only;
// --apply --ids with a problem service exits 3. Every detect run comes with
// its detect.requested outbox event (the API's store calls).
func TestConvertServices(t *testing.T) {
	st := store.New(testutil.NeedDB(t, pool))
	ctx := context.Background()
	box := newBox(t, 9)
	node := testutil.Seed(t, st, store.TypeNodejs)
	docker := testutil.Seed(t, st, store.TypeDocker)
	broken := testutil.Seed(t, st, store.TypeReact)
	slow := testutil.Seed(t, st, store.TypeNextjs)
	after := testutil.Seed(t, st, store.TypeNodejs) // never detected: the run stops at slow's timeout
	testutil.Seed(t, st, store.TypeApp)             // never listed
	if _, err := pool.Exec(ctx, `UPDATE "Service" SET "name" = E'evil\nname\x1b[2J' WHERE "id" = $1`, node.ServiceID); err != nil {
		t.Fatal(err)
	}
	stop := fakeWorker(t, st, map[string][2]string{
		node.ServiceID:   {store.DetectDone, `{"builder":"railpack","providers":["node"],"startCommand":"node index.js\n\u001b[31mred"}`},
		docker.ServiceID: {store.DetectDone, `{"builder":"dockerfile","providers":[],"legacyImagePorts":[3000]}`},
		broken.ServiceID: {store.DetectFailed, `{"code":"detect_failed","hints":["No start command found."]}`},
		// slow: never finished (no worker answer)
	})
	defer stop()
	opt := convertOptions{Wait: 300 * time.Millisecond, Poll: 10 * time.Millisecond}

	var out bytes.Buffer
	if err := convertServices(ctx, st, box, opt, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"5 legacy service(s) to detect",
		docker.ServiceID, "serviceType=app builder=dockerfile targetPort=3000",
		`"evil\nname\x1b[2J"`, `"node index.js\n\x1b[31mred"`, "serviceType=app builder=auto ",
		"detect failed: detect_failed; No start command found.",
		"detect_timeout: the worker did not finish the run",
		"Target port will be set to 3000, the port your image declares.",
		"changes for " + docker.ServiceID + " (svc):",
		"... clean\n", "... problem: detect failed: detect_failed\n",
		"stopping: the detect run was not finished in 300ms. Is a Go worker running?",
		after.ServiceID, "not detected: stopped after a detect_timeout (is a Go worker running?)",
		"dry run: 2 clean, 3 with problems: " + broken.ServiceID + "," + slow.ServiceID + "," + after.ServiceID + "; nothing converted.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\x1b") || strings.Contains(text, "evil\nname") {
		t.Fatalf("raw control characters printed:\n%q", text)
	}
	legacy, _ := st.ListLegacyServices(ctx)
	if len(legacy) != 5 {
		t.Fatalf("dry run converted: %d legacy left", len(legacy))
	}
	var runs, events int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM "DetectRun"),
		(SELECT count(*) FROM "OutboxEvent" WHERE "type" = 'detect.requested')`).Scan(&runs, &events); err != nil {
		t.Fatal(err)
	}
	if runs != 4 || events != 4 { // after was never detected
		t.Fatalf("%d runs, %d events", runs, events)
	}

	// --apply --ids with one clean and one failing service: exit 3.
	out.Reset()
	opt.Apply, opt.IDs = true, []string{node.ServiceID, broken.ServiceID, "nope\x1b[2J"}
	err := convertServices(ctx, st, box, opt, &out)
	var ec *exitCodeError
	if !errors.As(err, &ec) || ec.code != 3 || !strings.Contains(err.Error(), "2 selected service(s) not converted") {
		t.Fatalf("exit %v\n%s", err, out.String())
	}
	if svc, _ := st.GetService(ctx, node.ServiceID); svc.ServiceType != store.TypeApp {
		t.Fatalf("node not converted: %+v", svc)
	}
	if !strings.Contains(out.String(), `"nope\x1b[2J"`) || strings.Contains(out.String(), "\x1b") ||
		!strings.Contains(out.String(), "not a live docker/nodejs/nextjs/react service") {
		t.Fatalf("unknown id not listed:\n%s", out.String())
	}

	// --apply --all-clean: the docker service; broken and slow stay.
	out.Reset()
	opt.IDs, opt.AllClean = nil, true
	if err := convertServices(ctx, st, box, opt, &out); err != nil {
		t.Fatal(err)
	}
	svc, _ := st.GetService(ctx, docker.ServiceID)
	if svc.ServiceType != store.TypeApp || svc.Settings.TargetPort == nil || *svc.Settings.TargetPort != 3000 {
		t.Fatalf("docker %+v", svc)
	}
	for _, id := range []string{broken.ServiceID, slow.ServiceID, after.ServiceID} {
		if s, _ := st.GetService(ctx, id); !store.IsLegacyBuildType(s.ServiceType) {
			t.Fatalf("%s converted", id)
		}
	}
	if !strings.Contains(out.String(), "converted 1 service(s), 3 left unconverted (3 with problems: ") ||
		!strings.Contains(out.String(), "... converted\n") {
		t.Fatalf("%s", out.String())
	}
	var deps int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "Deployment"`).Scan(&deps); err != nil || deps != 0 {
		t.Fatalf("deployments %d %v", deps, err)
	}
}

// The key is checked before any connection; --apply refuses an unknown
// target.
func TestRunConvertServicesChecksFirst(t *testing.T) {
	called := false
	connect := func(context.Context, string) (*pgxpool.Pool, func(), error) {
		called = true
		return pool, func() {}, nil
	}
	env := map[string]string{"DATABASE_URL": "postgres://u:hunter2@localhost:1/none"}
	var out bytes.Buffer
	err := runConvertServices(context.Background(), nil, func(k string) string { return env[k] }, connect, &out)
	if err == nil || called || strings.Contains(out.String()+err.Error(), "hunter2") {
		t.Fatalf("missing key: %v called=%v %q", err, called, out.String())
	}
	if err := runConvertServices(context.Background(), []string{"--apply"}, func(k string) string { return env[k] }, connect, &out); err == nil || called {
		t.Fatalf("bad flags: %v", err)
	}
}

// SEC-3: an invalid UTF-8 byte (the 8-bit CSI 0x9b) and an operator's --ids
// value are quoted like any control character.
func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"plain name": "plain name", "a\x9bb": `"a\x9bb"`, "tab\there": `"tab\there"`, "rlo\u202e": `"rlo\u202e"`, "nl\n": `"nl\n"`,
	} {
		if got := printable(in); got != want {
			t.Fatalf("printable(%q) = %s, want %s", in, got, want)
		}
	}
}
