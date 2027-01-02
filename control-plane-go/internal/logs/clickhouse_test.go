package logs

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
)

func TestBuildQueryUsesBoundParameters(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 7_000_000, time.UTC)
	sql, args := buildQuery(Query{
		DeploymentID: "d'1", Start: &start, Sources: []string{"stdout"}, Search: "err'or", Limit: 50, Offset: 10,
	})
	wantSQL := "SELECT deployment_id, source, message, timestamp FROM container_logs" +
		" WHERE deployment_id = ? AND timestamp >= toDateTime64(?, 3, 'UTC') AND has(?, source) AND message ILIKE ?" +
		" ORDER BY timestamp DESC LIMIT 50 OFFSET 10"
	if sql != wantSQL {
		t.Fatalf("sql:\n%s\nwant:\n%s", sql, wantSQL)
	}
	wantArgs := []any{"d'1", "2026-01-01 00:00:00.007", []string{"stdout"}, "%err'or%"}
	if !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("args = %#v", args)
	}
}

func TestBuildQueryDefaultsLimit(t *testing.T) {
	sql, _ := buildQuery(Query{DeploymentID: "d"})
	if want := "SELECT deployment_id, source, message, timestamp FROM container_logs WHERE deployment_id = ? ORDER BY timestamp DESC LIMIT 100 OFFSET 0"; sql != want {
		t.Fatalf("sql = %s", sql)
	}
}

func TestNewClickHouseParseErrorHidesCredentials(t *testing.T) {
	for _, raw := range []string{
		"http://u:s3cretpw@ho st:8123",
		"http://user:s3cretpw@host:99999/%zz",
	} {
		_, err := NewClickHouse(raw, "u", "p")
		if err == nil {
			t.Fatalf("NewClickHouse(%q): want error", raw)
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Fatalf("error leaks credentials: %v", err)
		}
	}
}

func TestClickHouseRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:24.8-alpine",
		tcclickhouse.WithUsername("test"), tcclickhouse.WithPassword("test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	host, _ := ctr.Host(ctx)
	port, err := ctr.MappedPort(ctx, "8123/tcp")
	if err != nil {
		t.Fatal(err)
	}

	ch, err := NewClickHouse("http://"+host+":"+port.Port(), "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Init(ctx); err != nil {
		t.Fatal(err)
	}
	// Timestamps must be recent: the table's 30-day TTL drops older rows.
	base := time.Now().UTC().Truncate(time.Second)
	entries := []Entry{
		{DeploymentID: "d1", Source: "stdout", Message: "first", Timestamp: FormatTime(base.Add(1 * time.Millisecond))},
		{DeploymentID: "d1", Source: "stderr", Message: "it's an error", Timestamp: FormatTime(base.Add(2 * time.Millisecond))},
		{DeploymentID: "d2", Source: "stdout", Message: "other", Timestamp: FormatTime(base.Add(3 * time.Millisecond))},
	}
	if err := ch.Insert(ctx, entries); err != nil {
		t.Fatal(err)
	}

	got, err := ch.Query(ctx, Query{DeploymentID: "d1", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != entries[0] || got[1] != entries[1] {
		t.Fatalf("Query = %+v", got)
	}
	checkHiddenReferences(t, ctx, ch)
	errs, _ := ch.Query(ctx, Query{DeploymentID: "d1", Search: "it's", Sources: []string{"stderr"}})
	if len(errs) != 1 || errs[0].Message != "it's an error" {
		t.Fatalf("filtered = %+v", errs)
	}
	// Sub-second bounds: entries are 1 ms apart, so the bounds must keep ms.
	end0 := ParseTime(entries[0].Timestamp)
	upTo, err := ch.Query(ctx, Query{DeploymentID: "d1", End: &end0})
	if err != nil || len(upTo) != 1 || upTo[0].Message != "first" {
		t.Fatalf("End bound = %+v %v", upTo, err)
	}
	start1 := ParseTime(entries[1].Timestamp)
	from, err := ch.Query(ctx, Query{DeploymentID: "d1", Start: &start1})
	if err != nil || len(from) != 1 || from[0].Message != "it's an error" {
		t.Fatalf("Start bound = %+v %v", from, err)
	}
	if n, err := ch.Count(ctx, "d1"); err != nil || n != 2 {
		t.Fatalf("Count = %d %v", n, err)
	}
}

// A search finds what the reader is shown, and never the text that is hidden,
// in both tiers.
func checkHiddenReferences(t *testing.T, ctx context.Context, ch *ClickHouse) {
	t.Helper()
	now := time.Now()
	line := func(source, message string) Entry {
		return Entry{DeploymentID: "refs", Source: source, Message: message, Timestamp: FormatTime(now)}
	}
	unknown := line("system", "[error] Variable A references secretdb.X, but the service secretdb has no variable X. It publishes HIDDEN_URL. Fix the reference in Variables. [unknown_reference]")
	unresolved := line("system", "[error] Variable B references secretdb.URL, which secretdb publishes only once it has been deployed. [unresolved_reference]")
	app := line("stdout", "[error] Variable A references secretdb.X of the app itself [unknown_reference]")
	other := line("system", "[error] Target port must be a whole number. [invalid_target_port]")
	if err := ch.Insert(ctx, []Entry{unknown, unresolved, app, other}); err != nil {
		t.Fatal(err)
	}
	for _, hot := range [][]Entry{nil, {unknown, app}} { // flushed already: merged by message
		a := &Aggregator{Hot: newFakeHot(map[string][]Entry{"refs": hot}), Warm: ch, Now: func() time.Time { return now.Add(time.Hour) }}
		for _, c := range []struct {
			search             string
			hide               bool
			hidden, named, all int
		}{{"", false, 0, 3, 4}, {"", true, 2, 1, 4}, {"SecretDB", true, 0, 1, 1}, {"hidden_url", true, 0, 0, 0}, {"hidden_url", false, 0, 1, 1}, {"could not be resolved", true, 2, 0, 2}} {
			if hot != nil && c.search != "" {
				continue // the recent lines are not searched
			}
			start := now.Add(-time.Hour)
			end := now.Add(2 * time.Hour)
			res, err := a.Query(ctx, Query{DeploymentID: "refs", Start: &start, End: &end, Search: c.search, HideReferences: c.hide, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			hidden, named := 0, 0
			for _, e := range res.Logs {
				if e.Message == HiddenReferenceError {
					hidden++
				}
				if strings.Contains(e.Message, "secretdb") {
					named++
				}
			}
			if hidden != c.hidden || named != c.named || len(res.Logs) != c.all {
				t.Errorf("search %q, hide %v, %d recent: %+v", c.search, c.hide, len(hot), res.Logs)
			}
		}
	}
}
