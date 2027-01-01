package store_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// envRowsTracer records how many rows Postgres sent for the last EnvVar
// SELECT (the command tag), rows discarded by Close included.
type envRowsTracer struct{ rows atomic.Int64 }

type envQueryKey struct{}

func (e *envRowsTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, envQueryKey{}, strings.Contains(d.SQL, `FROM "EnvVar"`))
}

func (e *envRowsTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if is, _ := ctx.Value(envQueryKey{}).(bool); is {
		e.rows.Store(d.CommandTag.RowsAffected())
	}
}

// BB-3: past the row cap the database does not send the rest of the
// project's variables either, and the cap keeps its meaning: exactly maxRows
// rows are a complete scan, one more is not.
func TestScanProjectEnvValuesLimitsTheQuery(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	if _, err := pool.Exec(ctx, `INSERT INTO "EnvVar" ("id","serviceId","key","value")
		SELECT 'scan-' || n, $1, 'K' || n, 'enc:v1:x' FROM generate_series(1, 50) n`, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config()
	tracer := &envRowsTracer{}
	cfg.ConnConfig.Tracer = tracer
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	tst := store.New(traced)

	for _, c := range []struct {
		name             string
		maxRows          int
		complete         bool
		wantSeen, wantDB int64
	}{
		{"below the cap", 51, true, 50, 50},
		{"exactly the cap", 50, true, 50, 50},
		{"one past the cap", 49, false, 49, 50},
		{"far past the cap", 5, false, 5, 6},
	} {
		var seen int64
		complete, err := tst.ScanProjectEnvValues(ctx, f.ProjectID, "", c.maxRows, 1<<20, func(string, string, string) bool { seen++; return true })
		if err != nil || complete != c.complete || seen != c.wantSeen {
			t.Errorf("%s: complete %v seen %d err %v; want %v %d", c.name, complete, seen, err, c.complete, c.wantSeen)
		}
		if got := tracer.rows.Load(); got != c.wantDB {
			t.Errorf("%s: the database sent %d rows, want %d", c.name, got, c.wantDB)
		}
	}
}
