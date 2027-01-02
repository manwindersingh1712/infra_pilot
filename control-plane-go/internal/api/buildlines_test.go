package api

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"testing"

	"infrapilot/internal/logs"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// warmRows is a WarmStore that returns fixed rows (the ClickHouse path).
type warmRows struct{ rows []logs.Entry }

func (warmRows) Insert(context.Context, []logs.Entry) error { return nil }
func (w warmRows) Query(context.Context, logs.Query) ([]logs.Entry, error) {
	return w.rows, nil
}
func (w warmRows) Count(context.Context, string) (int, error) { return len(w.rows), nil }

func buildRows(dep string) []logs.Entry {
	mk := func(src, msg string) logs.Entry {
		return logs.Entry{DeploymentID: dep, Source: src, Message: msg, Timestamp: "2026-01-01T00:00:00.000Z"}
	}
	return []logs.Entry{
		mk("build", "[build] #7 http://169.254.169.254 says SECRET"),
		mk("build", "[detect] raw stderr"),
		mk("build", "[info] Attempt 2 of 6"),
		mk("build", "[hint] No lockfile found."),
		mk("build", "[error] The build failed. [build_failed]"),
		mk("build", "[errorX] not a prefix"),
		mk("stdout", "[build] app output is not a build line"),
	}
}

// Plan 4 Task 7 ruling 3 (SEC-4): outside development the API serves build
// lines only with the [info]/[hint]/[error] prefixes, on the Redis path and
// the ClickHouse path; in development every line.
func TestGetLogsBuildLineGate(t *testing.T) {
	want := []string{"[info] Attempt 2 of 6", "[hint] No lockfile found.", "[error] The build failed. [build_failed]", "[build] app output is not a build line"}
	for _, tier := range []string{"redis", "clickhouse"} {
		for _, full := range []bool{false, true} {
			hs := newHarnessWith(t, func(d *Deps) { d.BuildLogsFull = full })
			f := testutil.Seed(t, hs.st, store.TypeNodejs)
			dep, _ := hs.st.CreateDeployment(context.Background(), f.ServiceID, "main")
			rows := buildRows(dep.ID)
			if tier == "redis" {
				hs.hot.entries[dep.ID] = rows
			} else {
				hs.srv.Logs = &logs.Aggregator{Hot: &fakeHot{entries: map[string][]logs.Entry{}}, Warm: warmRows{rows: rows}, Now: hs.srv.Logs.Now}
			}
			res := decode[struct {
				Logs []logs.Entry `json:"logs"`
				Meta logsMeta     `json:"meta"`
			}](t, hs.do("GET", "/logs/deployments/"+dep.ID, hs.token(f.UserID), nil))
			var got []string
			for _, e := range res.Logs {
				got = append(got, e.Message)
			}
			if res.Meta.Source != tier {
				t.Fatalf("%s: served from %s", tier, res.Meta.Source)
			}
			if full && len(got) != len(rows) {
				t.Fatalf("%s full: %q", tier, got)
			}
			if !full && strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("%s summary: %q", tier, got)
			}
		}
	}
}

// The same gate on the SSE stream: history and live lines.
func TestStreamBuildLineGate(t *testing.T) {
	sf := newStreamFixture(t) // BuildLogsFull false: production-like
	hs, dep := sf.hs, sf.dep
	hs.hot.entries[dep.ID] = buildRows(dep.ID)
	resp, cancel := sf.open(t, sf.ticket())
	defer cancel()
	rd := &sseReader{t: t, rd: bufio.NewReader(resp.Body)}
	fr := rd.next()
	if fr.event != "history" || strings.Contains(fr.data, "169.254") || strings.Contains(fr.data, "raw stderr") ||
		strings.Contains(fr.data, "errorX") || !strings.Contains(fr.data, "[hint] No lockfile found.") {
		t.Fatalf("history: %v", fr)
	}
	hs.live.ch <- logs.Entry{DeploymentID: dep.ID, Source: "build", Message: "[build] #9 SECRET-LIVE", Timestamp: "t1"}
	hs.live.ch <- logs.Entry{DeploymentID: dep.ID, Source: "build", Message: "[error] Retry later. [build_failed]", Timestamp: "t2"}
	fr = rd.next()
	if fr.event != "log" || strings.Contains(fr.data, "SECRET-LIVE") || !strings.Contains(fr.data, "[error] Retry later.") {
		t.Fatalf("live: %v", fr)
	}

	dev := newStreamFixture(t, func(d *Deps) { d.BuildLogsFull = true })
	dev.hs.hot.entries[dev.dep.ID] = buildRows(dev.dep.ID)
	resp2, cancel2 := dev.open(t, dev.ticket())
	defer cancel2()
	rd2 := &sseReader{t: t, rd: bufio.NewReader(resp2.Body)}
	if fr := rd2.next(); !strings.Contains(fr.data, "169.254") {
		t.Fatalf("dev history: %v", fr)
	}
}

// SEC-R2-1: GET /logs/deployments/{id} has its own per-client bucket.
func TestGetLogsRateLimited(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	dep, _ := hs.st.CreateDeployment(context.Background(), f.ServiceID, "main")
	tok := hs.token(f.UserID)
	got429 := false
	for range logsBurst + 5 {
		rec := hs.do("GET", "/logs/deployments/"+dep.ID+"?sources=build", tok, nil)
		if rec.Code == 429 {
			got429 = rec.Header().Get("Retry-After") != ""
			break
		}
	}
	if !got429 {
		t.Fatal("no 429 with Retry-After past the burst")
	}
	// Other routes keep working (own bucket).
	expectStatus(t, hs.do("GET", "/logs/health", tok, nil), 200)
}

// failingWarm is a WarmStore whose Query fails (ClickHouse down).
type failingWarm struct{}

func (failingWarm) Insert(context.Context, []logs.Entry) error { return nil }
func (failingWarm) Query(context.Context, logs.Query) ([]logs.Entry, error) {
	return nil, errors.New("clickhouse down")
}
func (failingWarm) Count(context.Context, string) (int, error) {
	return 0, errors.New("clickhouse down")
}

// STAFF-R3-1: a partial Redis source scan that ClickHouse cannot complete is
// served with hasMore=true, never as a complete answer.
func TestGetLogsPartialScanHasMore(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeNodejs)
	dep, _ := hs.st.CreateDeployment(context.Background(), f.ServiceID, "main")
	hs.hot.entries[dep.ID] = []logs.Entry{{DeploymentID: dep.ID, Source: "stdout", Message: "x", Timestamp: "2026-01-01T00:00:00.000Z"}}
	hs.srv.Logs = &logs.Aggregator{Hot: hs.hot, Warm: failingWarm{}, Now: hs.srv.Logs.Now}
	res := decode[struct {
		Logs []logs.Entry `json:"logs"`
		Meta logsMeta     `json:"meta"`
	}](t, hs.do("GET", "/logs/deployments/"+dep.ID+"?sources=build", hs.token(f.UserID), nil))
	if !res.Meta.HasMore || res.Meta.Source != "redis" || len(res.Logs) != 0 {
		t.Fatalf("meta %+v logs %d", res.Meta, len(res.Logs))
	}
}
