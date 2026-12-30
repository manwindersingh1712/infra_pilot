package logs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeHot struct {
	data      map[string][]Entry
	cursors   map[string]string
	setCalls  []string // every cursor value passed to SetFlushCursor
	activeErr error    // returned by ActiveStreams when set
	read      int      // entries returned by ReadAfter/ReadBefore
	pages     int      // ReadAfter/ReadBefore calls
}

func newFakeHot(data map[string][]Entry) *fakeHot {
	return &fakeHot{data: data, cursors: map[string]string{}}
}

func (f *fakeHot) Read(_ context.Context, id string, count int64) ([]Entry, error) {
	e := f.data[id]
	if int64(len(e)) > count {
		e = e[:count]
	}
	return e, nil
}

func (f *fakeHot) ReadLatest(_ context.Context, id string, count int64) ([]Entry, error) {
	e := f.data[id]
	if int64(len(e)) > count {
		e = e[int64(len(e))-count:]
	}
	return e, nil
}

func (f *fakeHot) ActiveStreams(context.Context) ([]string, error) {
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	ids := []string{}
	for id := range f.data {
		ids = append(ids, id)
	}
	return ids, nil
}

// Stream IDs are "1", "2", ... by position.
func (f *fakeHot) ReadAfter(_ context.Context, id, after string, count int64) ([]StreamEntry, error) {
	var out []StreamEntry
	for i, e := range f.data[id] {
		sid := fmt.Sprint(i + 1)
		if after != "" && i+1 <= mustAtoi(after) {
			continue
		}
		if int64(len(out)) == count {
			break
		}
		out = append(out, StreamEntry{ID: sid, Entry: e})
	}
	f.read += len(out)
	f.pages++
	return out, nil
}

// ReadBefore: stream IDs are "1", "2", ... by position; "" means past the end.
func (f *fakeHot) ReadBefore(_ context.Context, id, before string, count int64) ([]StreamEntry, error) {
	all := f.data[id]
	end := len(all)
	if before != "" {
		end = mustAtoi(before) - 1
	}
	start := max(end-int(count), 0)
	f.read += end - start
	f.pages++
	var out []StreamEntry
	for i := start; i < end; i++ {
		out = append(out, StreamEntry{ID: fmt.Sprint(i + 1), Entry: all[i]})
	}
	return out, nil
}

func (f *fakeHot) FlushCursor(_ context.Context, id string) (string, error) {
	return f.cursors[id], nil
}
func (f *fakeHot) SetFlushCursor(_ context.Context, id, c string) error {
	f.setCalls = append(f.setCalls, c)
	f.cursors[id] = c
	return nil
}

func mustAtoi(s string) int {
	var n int
	_, _ = fmt.Sscan(s, &n)
	return n
}

type fakeWarm struct {
	rows      []Entry
	inserted  []Entry
	sizes     []int // batch size of each Insert call
	insertErr error // returned by every Insert when set
	failOn    int   // 1-based Insert call that fails with insertErr or a default error
	lastQ     Query
	queries   int   // Query calls
	queryErr  error // returned by Query when set
}

func (f *fakeWarm) Insert(_ context.Context, e []Entry) error {
	f.sizes = append(f.sizes, len(e))
	if f.failOn > 0 {
		if len(f.sizes) == f.failOn {
			if f.insertErr != nil {
				return f.insertErr
			}
			return errors.New("insert failed")
		}
	} else if f.insertErr != nil {
		return f.insertErr
	}
	f.inserted = append(f.inserted, e...)
	return nil
}
func (f *fakeWarm) Query(_ context.Context, q Query) ([]Entry, error) {
	f.lastQ = q
	f.queries++
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.rows, nil
}
func (f *fakeWarm) Count(context.Context, string) (int, error) { return len(f.rows) + 40, nil }

var now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func entry(msg string) Entry {
	return Entry{DeploymentID: "d", Source: "stdout", Message: msg, Timestamp: "2026-01-01T11:59:00.000Z"}
}

func TestQueryServesRecentLogsFromRedis(t *testing.T) {
	a := &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": {entry("a"), entry("b")}}), Warm: &fakeWarm{}, Now: func() time.Time { return now }}
	res, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 100})
	if err != nil || res.Source != "redis" || len(res.Logs) != 2 || res.TotalCount != nil {
		t.Fatalf("got %+v err %v", res, err)
	}
}

// Plan 4 Task 7 VER-1: ?sources= applies on the Redis path too, and the
// limit counts only matching lines (oldest first; newest for Newest).
func TestQueryRedisFiltersSources(t *testing.T) {
	b := func(m string) Entry { e := entry(m); e.Source = "build"; return e }
	se := func(m string) Entry { e := entry(m); e.Source = "stderr"; return e }
	hot := newFakeHot(map[string][]Entry{"d": {b("b1"), se("s1"), b("b2"), se("s2"), b("b3")}})
	a := &Aggregator{Hot: hot, Warm: &fakeWarm{}, Now: func() time.Time { return now }}
	msgs := func(es []Entry) string {
		var out []string
		for _, e := range es {
			out = append(out, e.Message)
		}
		return strings.Join(out, ",")
	}
	res, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 2, Sources: []string{"build"}})
	if err != nil || res.Source != "redis" || msgs(res.Logs) != "b1,b2" {
		t.Fatalf("got %+v err %v", res, err)
	}
	res, _ = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 2, Sources: []string{"build"}, Newest: true})
	if msgs(res.Logs) != "b2,b3" {
		t.Fatalf("newest: %q", msgs(res.Logs))
	}
	res, _ = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 100, Sources: []string{"stderr", "stdout"}})
	if msgs(res.Logs) != "s1,s2" {
		t.Fatalf("stderr: %q", msgs(res.Logs))
	}
	res, _ = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 100})
	if len(res.Logs) != 5 {
		t.Fatalf("no filter: %q", msgs(res.Logs))
	}
}

// SEC-R2-1: a ?sources= scan of a full stream with no match reads at most
// hotScanEntries entries (and stops early at hotScanBytes of messages).
func TestQueryRedisSourcesScanIsBounded(t *testing.T) {
	var data []Entry
	for range 10_000 {
		data = append(data, entry("x"))
	}
	for _, newest := range []bool{false, true} {
		hot := newFakeHot(map[string][]Entry{"d": data})
		a := &Aggregator{Hot: hot, Warm: &fakeWarm{}, Now: func() time.Time { return now }}
		res, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 1000, Sources: []string{"build"}, Newest: newest})
		if err != nil || len(res.Logs) != 0 { // no match: ClickHouse completes it (STAFF-R3-1)
			t.Fatalf("newest=%v: %+v %v", newest, res, err)
		}
		if hot.read > hotScanEntries {
			t.Fatalf("newest=%v: read %d entries", newest, hot.read)
		}
	}
	big := strings.Repeat("y", 16<<10)
	var large []Entry
	for range 2000 {
		e := entry(big)
		large = append(large, e)
	}
	hot := newFakeHot(map[string][]Entry{"d": large})
	a := &Aggregator{Hot: hot, Warm: &fakeWarm{}, Now: func() time.Time { return now }}
	if _, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 1000, Sources: []string{"build"}}); err != nil {
		t.Fatal(err)
	}
	if hot.read*len(big) > hotScanBytes+hotScanPage*len(big) {
		t.Fatalf("read %d entries of 16 KiB", hot.read)
	}
	// SEC-R3-1: the page size does not follow limit, so limit=1 with no
	// match costs at most hotScanEntries/hotScanPage Redis calls.
	for _, newest := range []bool{false, true} {
		hot := newFakeHot(map[string][]Entry{"d": data})
		a := &Aggregator{Hot: hot, Warm: &fakeWarm{}, Now: func() time.Time { return now }}
		if _, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 1, Sources: []string{"build"}, Newest: newest}); err != nil {
			t.Fatal(err)
		}
		if hot.pages > hotScanEntries/hotScanPage {
			t.Fatalf("newest=%v: %d Redis calls for limit=1", newest, hot.pages)
		}
	}
	// Matches stop the scan at limit.
	hot = newFakeHot(map[string][]Entry{"d": data})
	a = &Aggregator{Hot: hot, Warm: &fakeWarm{}, Now: func() time.Time { return now }}
	res, _ := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 5, Sources: []string{"stdout"}})
	if len(res.Logs) != 5 || hot.read > hotScanPage {
		t.Fatalf("%d logs, read %d", len(res.Logs), hot.read)
	}
}

func TestQueryFallsBackToClickHouseAndMerges(t *testing.T) {
	warm := &fakeWarm{rows: []Entry{entry("old"), entry("dup")}}
	a := &Aggregator{Hot: newFakeHot(map[string][]Entry{}), Warm: warm, Now: func() time.Time { return now }}
	res, err := a.Query(context.Background(), Query{DeploymentID: "d"})
	if err != nil || res.Source != "clickhouse" || len(res.Logs) != 2 || res.TotalCount == nil || *res.TotalCount != 42 {
		t.Fatalf("got %+v err %v", res, err)
	}
	if warm.lastQ.Limit != 100 {
		t.Fatalf("limit default not applied: %+v", warm.lastQ)
	}
}

func TestQueryOldRangeSkipsRedis(t *testing.T) {
	old := now.Add(-time.Hour)
	a := &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": {entry("hot")}}), Warm: &fakeWarm{rows: []Entry{entry("warm")}}, Now: func() time.Time { return now }}
	res, _ := a.Query(context.Background(), Query{DeploymentID: "d", Start: &old})
	if res.Source != "clickhouse" || len(res.Logs) != 1 || res.Logs[0].Message != "warm" || res.TotalCount != nil {
		t.Fatalf("got %+v", res)
	}
}

func TestMergeDropsDuplicatesAndKeepsNewestLimit(t *testing.T) {
	merged := mergeTiers([]Entry{entry("1"), entry("2")}, []Entry{entry("2"), entry("3")}, 2)
	if len(merged) != 2 || merged[0].Message != "2" || merged[1].Message != "3" {
		t.Fatalf("got %+v", merged)
	}
}

func TestFlushOnlyCopiesNewEntries(t *testing.T) {
	hot := newFakeHot(map[string][]Entry{"d": {entry("1"), entry("2")}})
	warm := &fakeWarm{}
	a := &Aggregator{Hot: hot, Warm: warm, Now: time.Now}

	if processed, errs := a.Flush(context.Background()); processed != 2 || errs != 0 {
		t.Fatalf("first flush processed=%d errs=%d", processed, errs)
	}
	hot.data["d"] = append(hot.data["d"], entry("3"))
	if processed, _ := a.Flush(context.Background()); processed != 1 {
		t.Fatalf("second flush processed=%d, want 1", processed)
	}
	if processed, _ := a.Flush(context.Background()); processed != 0 {
		t.Fatalf("third flush processed=%d, want 0", processed)
	}
	if len(warm.inserted) != 3 || hot.cursors["d"] != "3" {
		t.Fatalf("inserted=%d cursor=%q", len(warm.inserted), hot.cursors["d"])
	}
}

func TestFlushDrainsInBatches(t *testing.T) {
	hot := newFakeHot(map[string][]Entry{"d": {entry("1"), entry("2"), entry("3"), entry("4"), entry("5")}})
	warm := &fakeWarm{}
	a := &Aggregator{Hot: hot, Warm: warm, Now: time.Now, BatchSize: 2}

	processed, errs := a.Flush(context.Background())
	if processed != 5 || errs != 0 {
		t.Fatalf("processed=%d errs=%d", processed, errs)
	}
	if fmt.Sprint(warm.sizes) != "[2 2 1]" || hot.cursors["d"] != "5" {
		t.Fatalf("insert sizes=%v cursor=%q", warm.sizes, hot.cursors["d"])
	}
	if processed, errs := a.Flush(context.Background()); processed != 0 || errs != 0 || len(warm.sizes) != 3 {
		t.Fatalf("second flush processed=%d errs=%d sizes=%v", processed, errs, warm.sizes)
	}
}

func TestFlushStopsAfterMaxBatches(t *testing.T) {
	var many []Entry
	for i := range maxFlushBatches + 5 {
		many = append(many, entry(fmt.Sprint(i)))
	}
	hot := newFakeHot(map[string][]Entry{"d": many})
	warm := &fakeWarm{}
	a := &Aggregator{Hot: hot, Warm: warm, Now: time.Now, BatchSize: 1}

	if processed, errs := a.Flush(context.Background()); processed != maxFlushBatches || errs != 0 {
		t.Fatalf("processed=%d errs=%d, want %d", processed, errs, maxFlushBatches)
	}
	if processed, _ := a.Flush(context.Background()); processed != 5 {
		t.Fatalf("leftover processed=%d, want 5", processed)
	}
}

func TestFlushRefreshesCursorOnInsertFailure(t *testing.T) {
	hot := newFakeHot(map[string][]Entry{"d": {entry("1"), entry("2"), entry("3")}})
	hot.cursors["d"] = "1"
	warm := &fakeWarm{insertErr: errors.New("clickhouse down")}
	a := &Aggregator{Hot: hot, Warm: warm, Now: time.Now}

	processed, errs := a.Flush(context.Background())
	if processed != 0 || errs != 1 {
		t.Fatalf("processed=%d errs=%d", processed, errs)
	}
	if fmt.Sprint(hot.setCalls) != "[1]" || hot.cursors["d"] != "1" || len(warm.sizes) != 1 {
		t.Fatalf("setCalls=%v cursor=%q inserts=%v", hot.setCalls, hot.cursors["d"], warm.sizes)
	}
}

func TestFlushRefreshesCursorWhenIdle(t *testing.T) {
	hot := newFakeHot(map[string][]Entry{"d": {entry("1"), entry("2")}})
	hot.cursors["d"] = "2"
	warm := &fakeWarm{}
	a := &Aggregator{Hot: hot, Warm: warm, Now: time.Now}

	processed, errs := a.Flush(context.Background())
	if processed != 0 || errs != 0 {
		t.Fatalf("processed=%d errs=%d", processed, errs)
	}
	if fmt.Sprint(hot.setCalls) != "[2]" || len(warm.sizes) != 0 {
		t.Fatalf("setCalls=%v inserts=%v", hot.setCalls, warm.sizes)
	}
}

func TestFlushLogsFailedInsertWithDeploymentID(t *testing.T) {
	hot := newFakeHot(map[string][]Entry{"d": {entry("1"), entry("2"), entry("3"), entry("4"), entry("5")}})
	warm := &fakeWarm{failOn: 2, insertErr: errors.New("clickhouse down")}
	var buf bytes.Buffer
	a := &Aggregator{Hot: hot, Warm: warm, Now: time.Now, BatchSize: 2, Logger: slog.New(slog.NewJSONHandler(&buf, nil))}

	processed, errs := a.Flush(context.Background())
	if processed != 2 || errs != 1 || hot.cursors["d"] != "2" {
		t.Fatalf("processed=%d errs=%d cursor=%q", processed, errs, hot.cursors["d"])
	}
	out := buf.String()
	for _, want := range []string{`"msg":"log flush failed"`, `"level":"WARN"`, `"deploymentId":"d"`, `"step":"insert"`, `clickhouse down`} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %s: %s", want, out)
		}
	}
}

func TestFlushLogsActiveStreamsError(t *testing.T) {
	hot := newFakeHot(map[string][]Entry{"d": {entry("1")}})
	hot.activeErr = errors.New("redis down")
	var buf bytes.Buffer
	a := &Aggregator{Hot: hot, Warm: &fakeWarm{}, Now: time.Now, Logger: slog.New(slog.NewJSONHandler(&buf, nil))}

	if processed, errs := a.Flush(context.Background()); processed != 0 || errs != 1 {
		t.Fatalf("processed=%d errs=%d", processed, errs)
	}
	out := buf.String()
	for _, want := range []string{`"msg":"log flush failed"`, `"step":"activeStreams"`, `redis down`} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %s: %s", want, out)
		}
	}
	if strings.Contains(out, "deploymentId") {
		t.Fatalf("activeStreams log has deploymentId: %s", out)
	}
}

// OBS-1: Newest asks the hot tier for the newest lines (SSE history); the
// default stays oldest-first for the HTTP pagination.
func TestQueryNewestReadsLatestHotLines(t *testing.T) {
	var data []Entry
	for i := 1; i <= 5; i++ {
		data = append(data, Entry{DeploymentID: "d", Message: string(rune('a' + i - 1)), Timestamp: "t"})
	}
	a := &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": data}), Now: time.Now}
	res, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 2, Newest: true})
	if err != nil || len(res.Logs) != 2 || res.Logs[0].Message != "d" || res.Logs[1].Message != "e" || res.Source != "redis" {
		t.Fatalf("newest: %+v %v", res, err)
	}
	res, err = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 2})
	if err != nil || len(res.Logs) != 2 || res.Logs[0].Message != "a" {
		t.Fatalf("default: %+v %v", res, err)
	}
}

// STAFF-R3-2: a newest-first source scan across several pages returns
// exactly the newest `limit` matches, in stream order, without duplicates
// (a wrong backward cursor re-reads a page).
func TestQueryRedisSourcesNewestAcrossPages(t *testing.T) {
	var data []Entry
	for i := range 700 {
		e := entry(fmt.Sprintf("m%d", i))
		if i%2 == 0 {
			e.Source = "build"
		}
		data = append(data, e)
	}
	a := &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": data}), Warm: &fakeWarm{}, Now: func() time.Time { return now }}
	res, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 250, Sources: []string{"build"}, Newest: true})
	if err != nil || res.Source != "redis" {
		t.Fatalf("%+v %v", res, err)
	}
	var want []string
	for i := 700 - 500; i < 700; i += 2 {
		want = append(want, fmt.Sprintf("m%d", i))
	}
	var got []string
	for _, e := range res.Logs {
		got = append(got, e.Message)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %d entries, first %q last %q; want %d", len(got), got[:min(3, len(got))], got[max(len(got)-3, 0):], len(want))
	}
}

// STAFF-R3-1: a source scan that stops on its budget, or ends the hot stream
// without filling limit, falls back to ClickHouse (WHERE source IN ...) and
// merges, like the unfiltered path; a scan that fills limit does not.
func TestQueryRedisSourcesFallsBackToClickHouse(t *testing.T) {
	mk := func(src, msg, ts string) Entry {
		return Entry{DeploymentID: "d", Source: src, Message: msg, Timestamp: ts}
	}
	// (a) a big build fills the scan budget; stdout lines exist only after it
	// in Redis and (flushed) in ClickHouse.
	var big []Entry
	for i := range 2500 {
		big = append(big, mk("build", fmt.Sprintf("b%d", i), "2026-01-01T11:58:00.000Z"))
	}
	big = append(big, mk("stdout", "app up", "2026-01-01T11:59:00.000Z"))
	warm := &fakeWarm{rows: []Entry{mk("stdout", "app up", "2026-01-01T11:59:00.000Z")}}
	a := &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": big}), Warm: warm, Now: func() time.Time { return now }}
	res, err := a.Query(context.Background(), Query{DeploymentID: "d", Limit: 100, Sources: []string{"stdout", "stderr"}})
	if err != nil || res.Source != "clickhouse" || len(res.Logs) != 1 || res.Logs[0].Message != "app up" || warm.queries != 1 {
		t.Fatalf("(a) %+v err %v queries %d", res, err, warm.queries)
	}
	if !slices.Equal(warm.lastQ.Sources, []string{"stdout", "stderr"}) {
		t.Fatalf("(a) warm query lost the sources: %+v", warm.lastQ)
	}
	// (b) a noisy app trimmed the build lines out of Redis; ClickHouse has them.
	var noisy []Entry
	for i := range 300 {
		noisy = append(noisy, mk("stdout", fmt.Sprintf("s%d", i), "2026-01-01T11:59:30.000Z"))
	}
	warm = &fakeWarm{rows: []Entry{mk("build", "[info] Attempt 2 of 6", "2026-01-01T11:50:00.000Z"), mk("build", "[error] x", "2026-01-01T11:51:00.000Z")}}
	a = &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": noisy}), Warm: warm, Now: func() time.Time { return now }}
	res, err = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 100, Sources: []string{"build"}})
	if err != nil || res.Source != "clickhouse" || len(res.Logs) != 2 || res.TotalCount == nil {
		t.Fatalf("(b) %+v err %v", res, err)
	}
	// limit filled from Redis: no ClickHouse query.
	warm = &fakeWarm{}
	a = &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": noisy}), Warm: warm, Now: func() time.Time { return now }}
	res, _ = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 50, Sources: []string{"stdout"}})
	if res.Source != "redis" || len(res.Logs) != 50 || warm.queries != 0 || res.Truncated {
		t.Fatalf("filled: %+v queries %d", res, warm.queries)
	}
	// ClickHouse unavailable: the Redis part with Truncated (hasMore).
	warm = &fakeWarm{queryErr: errors.New("clickhouse down")}
	a = &Aggregator{Hot: newFakeHot(map[string][]Entry{"d": big}), Warm: warm, Now: func() time.Time { return now }}
	res, err = a.Query(context.Background(), Query{DeploymentID: "d", Limit: 100, Sources: []string{"stdout"}})
	if err != nil || res.Source != "redis" || !res.Truncated {
		t.Fatalf("warm down: %+v err %v", res, err)
	}
}
