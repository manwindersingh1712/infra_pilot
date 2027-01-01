package db_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"infrapilot/internal/db"
	"infrapilot/internal/testutil"
	"infrapilot/migrations"
)

const prismaMigrationsDir = "../../../control-plane/prisma/migrations"

// latestVersion is the highest goose migration version in migrations.FS.
func latestVersion(t *testing.T) int64 {
	t.Helper()
	files, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("list migrations: %v (%d files)", err, len(files))
	}
	var latest int64
	for _, f := range files {
		prefix, _, _ := strings.Cut(f, "_")
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			t.Fatalf("migration %s: %v", f, err)
		}
		latest = max(latest, v)
	}
	return latest
}

// applyPrisma recreates what `prisma migrate deploy` leaves behind: every
// frozen Node migration.sql applied in order, plus a finished
// _prisma_migrations row for each.
func applyPrisma(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	entries, err := os.ReadDir(prismaMigrationsDir)
	if err != nil {
		t.Fatalf("Node migrations directory not available: %v", err)
	}
	_, err = pool.Exec(ctx, `CREATE TABLE "_prisma_migrations" (
		"id" VARCHAR(36) PRIMARY KEY NOT NULL,
		"checksum" VARCHAR(64) NOT NULL,
		"finished_at" TIMESTAMPTZ,
		"migration_name" VARCHAR(255) NOT NULL,
		"logs" TEXT,
		"rolled_back_at" TIMESTAMPTZ,
		"started_at" TIMESTAMPTZ NOT NULL DEFAULT now(),
		"applied_steps_count" INTEGER NOT NULL DEFAULT 0)`)
	if err != nil {
		t.Fatalf("create _prisma_migrations: %v", err)
	}
	n := 0
	for _, e := range entries { // os.ReadDir returns entries sorted by name
		if !e.IsDir() {
			continue
		}
		sqlText, err := os.ReadFile(filepath.Join(prismaMigrationsDir, e.Name(), "migration.sql"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sqlText)); err != nil {
			t.Fatalf("apply %s: %v", e.Name(), err)
		}
		sum := sha256.Sum256(sqlText)
		_, err = pool.Exec(ctx, `INSERT INTO "_prisma_migrations"
			(id, checksum, finished_at, migration_name, applied_steps_count)
			VALUES (gen_random_uuid()::text, $1, now(), $2, 1)`, hex.EncodeToString(sum[:]), e.Name())
		if err != nil {
			t.Fatalf("record %s: %v", e.Name(), err)
		}
		n++
	}
	if n == 0 {
		t.Fatalf("no Prisma migrations in %s", prismaMigrationsDir)
	}
}

func gooseVersions(t *testing.T, pool *pgxpool.Pool) []int64 {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT version_id FROM goose_db_version ORDER BY id`)
	if err != nil {
		t.Fatalf("read goose_db_version: %v", err)
	}
	v, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatalf("read goose_db_version: %v", err)
	}
	return v
}

func maxVersion(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var v int64
	if err := pool.QueryRow(t.Context(),
		`SELECT max(version_id) FROM goose_db_version WHERE is_applied`).Scan(&v); err != nil {
		t.Fatalf("read goose version: %v", err)
	}
	return v
}

func assertNoGooseTable(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(t.Context(),
		`SELECT to_regclass('goose_db_version') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("goose_db_version exists, want none")
	}
}

func assertErrContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
}

func TestConnectWithPrismaSchemaParam(t *testing.T) {
	url, _ := testutil.FreshDB(t, adminURL)
	pool, err := db.Connect(t.Context(), url+"&schema=public&connection_limit=5")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var schema string
	if err := pool.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if schema != "public" {
		t.Fatalf("current_schema() = %q, want public", schema)
	}
}

func TestMigrateEmptyDBThenNoOp(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	if got, want := maxVersion(t, pool), latestVersion(t); got != want {
		t.Fatalf("version = %d, want %d", got, want)
	}
	before := gooseVersions(t, pool)
	if err := db.Migrate(t.Context(), pool); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if after := gooseVersions(t, pool); !slices.Equal(before, after) {
		t.Fatalf("second Migrate changed goose rows: %v -> %v", before, after)
	}
}

func TestBaselineThenMigrateKeepsData(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	ctx := t.Context()
	if _, err := pool.Exec(ctx,
		`INSERT INTO "User" (id, email, password) VALUES ('u1', 'a@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkBaseline(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if got, want := maxVersion(t, pool), latestVersion(t); got != want {
		t.Fatalf("version = %d, want %d", got, want)
	}
	var email string
	if err := pool.QueryRow(ctx, `SELECT email FROM "User" WHERE id = 'u1'`).Scan(&email); err != nil {
		t.Fatalf("User row lost: %v", err)
	}
}

func TestBaselineTwiceIsNoOp(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	for i := range 2 {
		if err := db.MarkBaseline(t.Context(), pool); err != nil {
			t.Fatalf("baseline %d: %v", i+1, err)
		}
	}
	if got := gooseVersions(t, pool); !slices.Equal(got, []int64{0, 1}) {
		t.Fatalf("goose rows = %v, want [0 1]", got)
	}
}

func TestBaselineEmptyDBRefused(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	assertErrContains(t, db.MarkBaseline(t.Context(), pool), "no existing schema")
	assertNoGooseTable(t, pool)
}

func TestBaselineMissingPrismaMigrationRefused(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	if _, err := pool.Exec(t.Context(),
		`DELETE FROM "_prisma_migrations" WHERE migration_name = '20260410091445_add_canvas_positioning'`); err != nil {
		t.Fatal(err)
	}
	assertErrContains(t, db.MarkBaseline(t.Context(), pool), "missing")
	assertNoGooseTable(t, pool)
}

func TestBaselineUnfinishedPrismaMigrationRefused(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	// A migration Prisma started but never finished (failed or in progress).
	if _, err := pool.Exec(t.Context(), `INSERT INTO "_prisma_migrations" (id, checksum, migration_name)
		VALUES (gen_random_uuid()::text, 'x', '20990101000000_in_progress')`); err != nil {
		t.Fatal(err)
	}
	assertErrContains(t, db.MarkBaseline(t.Context(), pool), "unfinished")
	assertNoGooseTable(t, pool)
}

func TestBaselineUnknownPrismaMigrationRefused(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	if _, err := pool.Exec(t.Context(), `INSERT INTO "_prisma_migrations" (id, checksum, finished_at, migration_name)
		VALUES (gen_random_uuid()::text, 'x', now(), '20990101000000_extra')`); err != nil {
		t.Fatal(err)
	}
	err := db.MarkBaseline(t.Context(), pool)
	assertErrContains(t, err, "unknown: 20990101000000_extra")
	assertErrContains(t, err, "diverged")
	assertNoGooseTable(t, pool)
}

func TestStatusAllApplied(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	statuses, err := db.Status(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(statuses)) != latestVersion(t) {
		t.Fatalf("got %d statuses, want %d", len(statuses), latestVersion(t))
	}
	for _, s := range statuses {
		if s.State != goose.StateApplied {
			t.Errorf("%s: state %s", s.Source.Path, s.State)
		}
	}
}

func runConcurrently(t *testing.T, n int, fn func(ctx context.Context) error) {
	t.Helper()
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { errs[i] = fn(t.Context()) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("goroutine %d: %v", i, err)
		}
	}
}

func TestConcurrentBaselines(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	runConcurrently(t, 4, func(ctx context.Context) error { return db.MarkBaseline(ctx, pool) })
	if got := gooseVersions(t, pool); !slices.Equal(got, []int64{0, 1}) {
		t.Fatalf("goose rows = %v, want [0 1]", got)
	}
}

func TestConcurrentMigrates(t *testing.T) {
	url, _ := testutil.FreshDB(t, adminURL)
	// 4 connections is the pgxpool default on a 4-core CI runner. With 4
	// concurrent callers every connection can be held by a waiter for the
	// lock, leaving none for the lock holder's own migration work.
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	runConcurrently(t, 4, func(ctx context.Context) error { return db.Migrate(ctx, pool) })
	if got, want := maxVersion(t, pool), latestVersion(t); got != want {
		t.Fatalf("version = %d, want %d", got, want)
	}
	want := []int64{0}
	for v := int64(1); v <= latestVersion(t); v++ {
		want = append(want, v)
	}
	if got := gooseVersions(t, pool); !slices.Equal(got, want) {
		t.Fatalf("goose rows = %v, want %v", got, want)
	}
}

// schemaQueries describe a schema as sorted text rows, excluding the two
// migration bookkeeping tables.
var schemaQueries = map[string]string{
	"columns": `SELECT format('%s.%s %s %s datetime_precision=%s char_max=%s numeric=%s,%s nullable=%s default=%s',
			table_name, column_name, data_type, udt_name,
			coalesce(datetime_precision::text, '-'), coalesce(character_maximum_length::text, '-'),
			coalesce(numeric_precision::text, '-'), coalesce(numeric_scale::text, '-'),
			is_nullable, coalesce(column_default, '<none>'))
		FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name NOT IN ('_prisma_migrations', 'goose_db_version')`,
	"indexes": `SELECT indexdef FROM pg_indexes
		WHERE schemaname = current_schema()
		  AND tablename NOT IN ('_prisma_migrations', 'goose_db_version')`,
	"constraints": `SELECT format('%s.%s %s', c.conrelid::regclass, c.conname, pg_get_constraintdef(c.oid))
		FROM pg_constraint c
		JOIN pg_class r ON r.oid = c.conrelid
		WHERE r.relnamespace = current_schema()::regnamespace
		  AND r.relname NOT IN ('_prisma_migrations', 'goose_db_version')`,
	"enums": `SELECT format('%s %s', t.typname, string_agg(e.enumlabel, ',' ORDER BY e.enumsortorder))
		FROM pg_enum e JOIN pg_type t ON t.oid = e.enumtypid
		WHERE t.typnamespace = current_schema()::regnamespace
		GROUP BY t.typname`,
}

func describeSchema(t *testing.T, pool *pgxpool.Pool, query string) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), query)
	if err != nil {
		t.Fatalf("describe schema: %v", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("describe schema: %v", err)
	}
	slices.Sort(got)
	return got
}

// schemaDiff compares the schemas of the Prisma and goose databases and
// returns, per kind, the rows only one side has.
func schemaDiff(t *testing.T, prisma, gooseDB *pgxpool.Pool) map[string][]string {
	t.Helper()
	diffs := map[string][]string{}
	for _, kind := range []string{"columns", "indexes", "constraints", "enums"} {
		p := describeSchema(t, prisma, schemaQueries[kind])
		g := describeSchema(t, gooseDB, schemaQueries[kind])
		if len(p) == 0 {
			t.Fatalf("%s: Prisma schema is empty", kind)
		}
		var diff []string
		for _, r := range p {
			if !slices.Contains(g, r) {
				diff = append(diff, "- prisma only: "+r)
			}
		}
		for _, r := range g {
			if !slices.Contains(p, r) {
				diff = append(diff, "+ goose only:  "+r)
			}
		}
		if len(diff) > 0 {
			diffs[kind] = diff
		}
	}
	return diffs
}

// prismaAndGooseDBs returns a Prisma-only database and one migrated by goose
// to version 1 only.
func prismaAndGooseDBs(t *testing.T) (prisma, gooseDB *pgxpool.Pool) {
	t.Helper()
	_, prisma = testutil.FreshDB(t, adminURL)
	applyPrisma(t, prisma)
	_, gooseDB = testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(t.Context(), gooseDB, 1); err != nil {
		t.Fatal(err)
	}
	return prisma, gooseDB
}

// TestBaselineMatchesPrismaSchema is the drift guard: goose migration 1 must
// create exactly the schema the frozen Prisma migrations create.
func TestBaselineMatchesPrismaSchema(t *testing.T) {
	prisma, gooseDB := prismaAndGooseDBs(t)
	for kind, diff := range schemaDiff(t, prisma, gooseDB) {
		t.Errorf("%s differ between Prisma and goose 00001:\n%s", kind, strings.Join(diff, "\n"))
	}
}

// TestSchemaDiffCatchesTypeModifier proves the drift guard sees a type
// modifier change (TIMESTAMP(3) vs TIMESTAMP(0)), not only the type name.
func TestSchemaDiffCatchesTypeModifier(t *testing.T) {
	prisma, gooseDB := prismaAndGooseDBs(t)
	if _, err := gooseDB.Exec(t.Context(),
		`ALTER TABLE "Deployment" ALTER COLUMN "createdAt" TYPE timestamp(0)`); err != nil {
		t.Fatal(err)
	}
	diff := schemaDiff(t, prisma, gooseDB)["columns"]
	if !slices.ContainsFunc(diff, func(r string) bool { return strings.Contains(r, "Deployment.createdAt") }) {
		t.Fatalf("drift guard missed TIMESTAMP(3) -> TIMESTAMP(0) on Deployment.createdAt; column diff = %v", diff)
	}
}

// TestMigrateWaitsForLockBeforeTouchingDB: while another session holds the
// migration lock, Migrate must not create goose_db_version (or anything else).
func TestMigrateWaitsForLockBeforeTouchingDB(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	ctx := t.Context()
	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_lock($1)`, db.MigrationLockID); err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			_, _ = holder.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, db.MigrationLockID)
		}
	}()

	done := make(chan error, 1)
	go func() { done <- db.Migrate(ctx, pool) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("Migrate returned while the lock was held: %v", err)
		default:
		}
		var exists bool
		if err := holder.QueryRow(ctx, `SELECT to_regclass('goose_db_version') IS NOT NULL`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Fatal("goose_db_version was created while another session held the migration lock")
		}
		time.Sleep(200 * time.Millisecond)
	}

	if _, err := holder.Exec(ctx, `SELECT pg_advisory_unlock($1)`, db.MigrationLockID); err != nil {
		t.Fatal(err)
	}
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Migrate after unlock: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Migrate did not finish within 10s of the unlock")
	}
	if got, want := maxVersion(t, pool), latestVersion(t); got != want {
		t.Fatalf("version = %d, want %d", got, want)
	}
}

func TestMigrateRefusesUnbaselinedPrisma(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	applyPrisma(t, pool)
	ctx := t.Context()
	if err := db.Migrate(ctx, pool); !errors.Is(err, db.ErrNotBaselined) {
		t.Fatalf("Migrate on un-baselined Prisma DB: err = %v, want ErrNotBaselined", err)
	}
	assertNoGooseTable(t, pool)

	// The state a failed `up` used to leave: a version table with only v0.
	if _, err := pool.Exec(ctx, `CREATE TABLE goose_db_version (
		id serial PRIMARY KEY, version_id bigint NOT NULL,
		is_applied boolean NOT NULL, tstamp timestamp NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, true)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); !errors.Is(err, db.ErrNotBaselined) {
		t.Fatalf("Migrate with a v0-only version table: err = %v, want ErrNotBaselined", err)
	}

	if err := db.MarkBaseline(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if got := gooseVersions(t, pool); !slices.Equal(got, wantGooseVersions(t)) {
		t.Fatalf("goose rows = %v, want %v", got, wantGooseVersions(t))
	}
}

func TestConcurrentBaselineAndMigrate(t *testing.T) {
	for run := range 5 {
		t.Run(strconv.Itoa(run+1), func(t *testing.T) {
			_, pool := testutil.FreshDB(t, adminURL)
			applyPrisma(t, pool)
			ctx := t.Context()
			if _, err := pool.Exec(ctx,
				`INSERT INTO "User" (id, email, password) VALUES ('u1', 'a@example.com', 'x')`); err != nil {
				t.Fatal(err)
			}

			start := make(chan struct{})
			var baseErrs, upErrs [2]error
			var wg sync.WaitGroup
			for i := range 2 {
				wg.Go(func() { <-start; baseErrs[i] = db.MarkBaseline(ctx, pool) })
				wg.Go(func() { <-start; upErrs[i] = db.Migrate(ctx, pool) })
			}
			close(start)
			wg.Wait()
			for i, err := range baseErrs {
				if err != nil {
					t.Errorf("MarkBaseline %d: %v", i, err)
				}
			}
			for i, err := range upErrs {
				if err != nil && !errors.Is(err, db.ErrNotBaselined) {
					t.Errorf("Migrate %d: %v (want nil or ErrNotBaselined)", i, err)
				}
			}
			if err := db.Migrate(ctx, pool); err != nil {
				t.Fatalf("final Migrate: %v", err)
			}
			if got := gooseVersions(t, pool); !slices.Equal(got, wantGooseVersions(t)) {
				t.Fatalf("goose rows = %v, want %v", got, wantGooseVersions(t))
			}
			var email string
			if err := pool.QueryRow(ctx, `SELECT email FROM "User" WHERE id = 'u1'`).Scan(&email); err != nil {
				t.Fatalf("User row lost: %v", err)
			}
		})
	}
}

func TestStatusOnEmptyDBDoesNotWrite(t *testing.T) {
	_, pool := testutil.FreshDB(t, adminURL)
	ctx := t.Context()
	statuses, err := db.Status(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(statuses)) != latestVersion(t) {
		t.Fatalf("got %d statuses, want %d", len(statuses), latestVersion(t))
	}
	for _, s := range statuses {
		if s.State != goose.StatePending {
			t.Errorf("%s: state %s, want pending", s.Source.Path, s.State)
		}
	}
	assertNoGooseTable(t, pool)

	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_lock($1)`, db.MigrationLockID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = holder.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, db.MigrationLockID)
	}()
	sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := db.Status(sctx, pool); err != nil {
		t.Fatalf("Status with the migration lock held elsewhere: %v", err)
	}
	assertNoGooseTable(t, pool)
}

// wantGooseVersions is the baseline row 0 plus every embedded migration, so a
// new migration cannot leave the expected rows stale.
func wantGooseVersions(t *testing.T) []int64 {
	t.Helper()
	want := []int64{0}
	for v := int64(1); v <= latestVersion(t); v++ {
		want = append(want, v)
	}
	return want
}

// 00004 adds the refresh-token family columns. Rows that exist before it get
// familyId = id (one-token families), NOT NULL holds afterwards, and the
// migration reverses and re-applies cleanly.
func TestMigration00004RefreshFamily(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m@x.co','h', now())`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t1", "t2"} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO "RefreshToken" ("id","userId","tokenHash","expiresAt") VALUES ($1,'u1',$1 || '-hash', now() + interval '1 day')`, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MigrateTo(ctx, pool, 4); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var mismatched, rotated int
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE "familyId" IS DISTINCT FROM "id"), count("rotatedAt") FROM "RefreshToken"`).
			Scan(&mismatched, &rotated); err != nil {
			t.Fatal(err)
		}
		if mismatched != 0 || rotated != 0 {
			t.Fatalf("backfill: %d rows with familyId != id, %d with rotatedAt", mismatched, rotated)
		}
		var nullable string
		if err := pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
			WHERE table_name = 'RefreshToken' AND column_name = 'familyId'`).Scan(&nullable); err != nil || nullable != "NO" {
			t.Fatalf("familyId is_nullable = %q, err %v; want NO", nullable, err)
		}
		var idx int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE indexname = 'RefreshToken_familyId_idx'`).Scan(&idx); err != nil || idx != 1 {
			t.Fatalf("family index count = %d, err %v", idx, err)
		}
	}
	check()

	if err := db.MigrateDownTo(ctx, pool, 3); err != nil {
		t.Fatal(err)
	}
	var cols int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'RefreshToken' AND column_name IN ('familyId','rotatedAt')`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("down left %d columns, err %v", cols, err)
	}
	if err := db.MigrateTo(ctx, pool, 4); err != nil {
		t.Fatal(err)
	}
	check()
}

// describeAll snapshots columns, indexes, constraints and enums.
func describeAll(t *testing.T, pool *pgxpool.Pool) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, kind := range []string{"columns", "indexes", "constraints", "enums"} {
		out[kind] = describeSchema(t, pool, schemaQueries[kind])
	}
	return out
}

// 00005 adds the service settings, the deployment build fields, the new
// service types and the DetectRun table. Rows that exist before it get the
// defaults, the migration reverses (enum values stay) and re-applies to the
// identical schema, and the rows keep working throughout.
func TestMigration00005Railway(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 4); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	for _, q := range []string{
		`INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m@x.co','h', now())`,
		`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p1','proj','u1')`,
		`INSERT INTO "Service" ("id","projectId","name","serviceType","repoUrl") VALUES ('s1','p1','web','nodejs','https://github.com/x/y')`,
		`INSERT INTO "Deployment" ("id","serviceId","commitSha","status","image","updatedAt") VALUES ('d1','s1','main','deployed','reg/s1:main', now())`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.MigrateTo(ctx, pool, 5); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var builder, policy, warnings string
		var retries int
		var root, buildInfo, depBuilder *string
		if err := pool.QueryRow(ctx, `SELECT s."builder", s."restartPolicy", s."restartMaxRetries", s."rootDirectory",
				d."warnings"::text, d."buildInfo"::text, d."builder"
			FROM "Service" s JOIN "Deployment" d ON d."serviceId" = s."id" WHERE s."id" = 's1'`).
			Scan(&builder, &policy, &retries, &root, &warnings, &buildInfo, &depBuilder); err != nil {
			t.Fatal(err)
		}
		if builder != "auto" || policy != "on_failure" || retries != 10 || root != nil ||
			warnings != "[]" || buildInfo != nil || depBuilder != nil {
			t.Fatalf("existing rows: builder=%s policy=%s retries=%d root=%v warnings=%s buildInfo=%v depBuilder=%v",
				builder, policy, retries, root, warnings, buildInfo, depBuilder)
		}
		for _, typ := range []string{"app", "image", "postgres", "mysql"} {
			if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType") VALUES ($1,'p1',$2,$2::text::"ServiceType")`,
				"new-"+typ, typ); err != nil {
				t.Fatalf("insert %s service: %v", typ, err)
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO "DetectRun" ("id","serviceId","updatedAt") VALUES ('r1','s1', now())`); err != nil {
			t.Fatalf("insert DetectRun: %v", err)
		}
		var status string
		if err := pool.QueryRow(ctx, `SELECT "status" FROM "DetectRun" WHERE "id" = 'r1'`).Scan(&status); err != nil || status != "queued" {
			t.Fatalf("DetectRun default status %q, err %v", status, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE "DetectRun" SET "status" = 'bogus' WHERE "id" = 'r1'`); err == nil {
			t.Fatal("DetectRun accepted status 'bogus'")
		}
		var idx int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE indexname = 'DetectRun_serviceId_createdAt_idx'`).Scan(&idx); err != nil || idx != 1 {
			t.Fatalf("DetectRun index count %d, err %v", idx, err)
		}
		// Clean up the rows this check added so the next round starts the same.
		if _, err := pool.Exec(ctx, `DELETE FROM "Service" WHERE "id" LIKE 'new-%'`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM "DetectRun"`); err != nil {
			t.Fatal(err)
		}
	}
	check()
	after := describeAll(t, pool)

	if err := db.MigrateDownTo(ctx, pool, 4); err != nil {
		t.Fatal(err)
	}
	down := describeAll(t, pool)
	// Enum values cannot be dropped: everything else is back to 00004.
	for _, kind := range []string{"columns", "indexes", "constraints"} {
		if !slices.Equal(down[kind], before[kind]) {
			t.Errorf("%s after down differ from 00004:\n got %v\nwant %v", kind, down[kind], before[kind])
		}
	}
	var image string
	if err := pool.QueryRow(ctx, `SELECT "image" FROM "Deployment" WHERE "id" = 'd1'`).Scan(&image); err != nil || image != "reg/s1:main" {
		t.Fatalf("deployment row after down: %q %v", image, err)
	}

	if err := db.MigrateTo(ctx, pool, 5); err != nil {
		t.Fatalf("up again: %v", err)
	}
	check()
	again := describeAll(t, pool)
	for kind := range after {
		if !slices.Equal(again[kind], after[kind]) {
			t.Errorf("%s differ after down+up:\n got %v\nwant %v", kind, again[kind], after[kind])
		}
	}
}

// STAFF-3: 00005 Down refuses while a service of a type 00004 does not know
// (app, image, postgres, mysql) exists, and changes nothing; without such a
// row it goes down.
func TestMigration00005DownRefusesNewTypeRows(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 5); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m@x.co','h', now())`,
		`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p1','proj','u1')`,
		`INSERT INTO "Service" ("id","projectId","name","serviceType","repoUrl") VALUES ('s1','p1','web','nodejs','https://github.com/x/y')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, typ := range []string{"app", "image", "postgres", "mysql"} {
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType","startCommand")
			VALUES ('new','p1','new',$1::text::"ServiceType",'node x.js')`, typ); err != nil {
			t.Fatalf("insert %s: %v", typ, err)
		}
		err := db.MigrateDownTo(ctx, pool, 4)
		assertErrContains(t, err, "00005 down")
		if v := maxVersion(t, pool); v != 5 {
			t.Fatalf("%s: version %d after refused down, want 5", typ, v)
		}
		var cmd string
		if err := pool.QueryRow(ctx, `SELECT "startCommand" FROM "Service" WHERE "id" = 'new'`).Scan(&cmd); err != nil || cmd != "node x.js" {
			t.Fatalf("%s: settings after refused down: %q %v", typ, cmd, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM "Service" WHERE "id" = 'new'`); err != nil {
			t.Fatal(err)
		}
	}
	// A soft-deleted row of a new type still blocks: the row stays after Down.
	if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType","deletedAt")
		VALUES ('gone','p1','gone','postgres', now())`); err != nil {
		t.Fatal(err)
	}
	assertErrContains(t, db.MigrateDownTo(ctx, pool, 4), "00005 down")
	if _, err := pool.Exec(ctx, `DELETE FROM "Service" WHERE "id" = 'gone'`); err != nil {
		t.Fatal(err)
	}

	if err := db.MigrateDownTo(ctx, pool, 4); err != nil {
		t.Fatalf("down without new-type rows: %v", err)
	}
	if v := maxVersion(t, pool); v != 4 {
		t.Fatalf("version %d after down, want 4", v)
	}
}

// 00006 (Plan 4 P2-1) adds ProjectVariable and Service."slug". Existing
// services get a slug from their name (ASCII lowercase, [a-z0-9-], at most 40
// characters, dashes trimmed, "svc" when nothing is left); live duplicates in
// a project get -2, -3, ... in createdAt order; soft-deleted rows keep their
// base slug and never block a live one. The migration reverses and
// re-applies to the identical schema.
func TestMigration00006RailwayData(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 5); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	long := strings.Repeat("a", 39) + "-" + strings.Repeat("b", 20) // 60 chars, a dash at 40
	forty := strings.Repeat("x", 45)
	type row struct {
		id, project, name string
		minute            int
		deleted           bool
		want              string
	}
	rows := []row{
		{"s1", "p1", "Web", 1, false, "web"},
		{"s2", "p1", "web", 2, false, "web-2"},
		{"s3", "p1", "web!!", 3, false, "web-3"},
		{"s4", "p1", "web-2", 4, false, "web-2-2"}, // its natural slug went to s2 (older)
		{"s5", "p1", "web", 0, true, "web"},        // soft-deleted: base slug, not counted
		{"s6", "p1", "Café Ünïcode", 5, false, "caf-n-code"},
		{"s7", "p1", "日本語", 6, false, "svc"},
		{"s8", "p1", "---", 7, false, "svc-2"},
		{"s9", "p1", long, 8, false, strings.Repeat("a", 39)},
		{"s10", "p1", forty, 9, false, strings.Repeat("x", 40)},
		{"s11", "p1", forty, 10, false, strings.Repeat("x", 38) + "-2"},
		{"s12", "p2", "web", 1, false, "web"}, // another project
		{"s13", "p1", "KELVIN \u212a", 11, false, "kelvin"},
		{"s14", "p1", "Shared", 12, false, "shared-2"}, // "shared" is reserved for ${{shared.VAR}}
		{"s15", "p1", "SHARED!", 13, false, "shared-3"},
		{"s16", "p1", "shared", 0, true, "shared"}, // soft-deleted: base slug, not counted
	}
	for _, q := range []string{
		`INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m@x.co','h', now())`,
		`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p1','proj','u1'), ('p2','proj2','u1'), ('p3','proj3','u1')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, r := range rows {
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType","createdAt","deletedAt")
			VALUES ($1,$2,$3,'app', timestamp '2026-01-01' + make_interval(mins => $4::int),
			        CASE WHEN $5::bool THEN now() END)`, r.id, r.project, r.name, r.minute, r.deleted); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	if err := db.MigrateTo(ctx, pool, 6); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		for _, r := range rows {
			var slug string
			if err := pool.QueryRow(ctx, `SELECT "slug" FROM "Service" WHERE "id" = $1`, r.id).Scan(&slug); err != nil {
				t.Fatal(err)
			}
			if slug != r.want {
				t.Errorf("%s (%q): slug %q, want %q", r.id, r.name, slug, r.want)
			}
		}
		var nullable string
		if err := pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
			WHERE table_name = 'Service' AND column_name = 'slug'`).Scan(&nullable); err != nil || nullable != "NO" {
			t.Fatalf("slug is_nullable = %q, err %v; want NO", nullable, err)
		}
		// The unique index covers live rows only.
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType","slug")
			VALUES ('dup','p1','web','app','web')`); err == nil {
			t.Fatal("a second live slug 'web' in p1 was accepted")
		}
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType","slug","deletedAt")
			VALUES ('dup-gone','p1','web','app','web', now())`); err != nil {
			t.Fatalf("a soft-deleted duplicate slug was refused: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE "Service" SET "deletedAt" = now() WHERE "id" = 's1'`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType","slug")
			VALUES ('dup-live','p1','web','app','web')`); err != nil {
			t.Fatalf("live 'web' after the old one was soft-deleted: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO "Service" ("id","projectId","name","serviceType")
			VALUES ('noslug','p1','x','app')`); err == nil {
			t.Fatal("a service without a slug was accepted")
		}
		// ProjectVariable: unique per project, cascades with the project.
		if _, err := pool.Exec(ctx, `INSERT INTO "ProjectVariable" ("id","projectId","key","value")
			VALUES ('v1','p3','API_KEY','enc:v1:x'), ('v2','p1','API_KEY','enc:v1:y')`); err != nil {
			t.Fatalf("insert ProjectVariable: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO "ProjectVariable" ("id","projectId","key","value")
			VALUES ('v3','p3','API_KEY','enc:v1:z')`); err == nil {
			t.Fatal("a duplicate (projectId, key) was accepted")
		}
		var created bool
		if err := pool.QueryRow(ctx, `SELECT "createdAt" IS NOT NULL FROM "ProjectVariable" WHERE "id" = 'v1'`).Scan(&created); err != nil || !created {
			t.Fatalf("createdAt default: %v %v", created, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM "Project" WHERE "id" = 'p3'`); err != nil {
			t.Fatalf("delete project with variables: %v", err)
		}
		var left int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM "ProjectVariable" WHERE "projectId" = 'p3'`).Scan(&left); err != nil || left != 0 {
			t.Fatalf("cascade left %d variables, err %v", left, err)
		}
		// Clean up so the next round starts the same.
		for _, q := range []string{
			`DELETE FROM "Service" WHERE "id" LIKE 'dup%'`,
			`UPDATE "Service" SET "deletedAt" = NULL WHERE "id" = 's1'`,
			`DELETE FROM "ProjectVariable"`,
			`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p3','proj3','u1')`,
		} {
			if _, err := pool.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	check()
	after := describeAll(t, pool)

	if err := db.MigrateDownTo(ctx, pool, 5); err != nil {
		t.Fatal(err)
	}
	down := describeAll(t, pool)
	for kind := range before {
		if !slices.Equal(down[kind], before[kind]) {
			t.Errorf("%s after down differ from 00005:\n got %v\nwant %v", kind, down[kind], before[kind])
		}
	}
	if err := db.MigrateTo(ctx, pool, 6); err != nil {
		t.Fatalf("up again: %v", err)
	}
	check()
	again := describeAll(t, pool)
	for kind := range after {
		if !slices.Equal(again[kind], after[kind]) {
			t.Errorf("%s differ after down+up:\n got %v\nwant %v", kind, again[kind], after[kind])
		}
	}
}

// 00008 (Plan 5 Task 1) adds the GitHub tables, the service link columns and
// the deployment provenance. Existing rows get the defaults, the migration
// reverses to the 00007 schema and re-applies to the identical one.
func TestMigration00008Github(t *testing.T) {
	ctx := t.Context()
	_, pool := testutil.FreshDB(t, adminURL)
	if err := db.MigrateTo(ctx, pool, 7); err != nil {
		t.Fatal(err)
	}
	before := describeAll(t, pool)
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	refused := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Fatalf("accepted: %s", q)
		}
	}
	for _, q := range []string{
		`INSERT INTO "User" ("id","email","password","updatedAt") VALUES ('u1','m@x.co','h', now())`,
		`INSERT INTO "Project" ("id","name","ownerUserId") VALUES ('p1','proj','u1')`,
		`INSERT INTO "Service" ("id","projectId","name","slug","serviceType","repoUrl") VALUES ('s1','p1','web','web','app','https://github.com/x/y')`,
		`INSERT INTO "Deployment" ("id","serviceId","commitSha","status","updatedAt") VALUES ('d1','s1','main','deployed', now())`,
	} {
		exec(q)
	}
	if err := db.MigrateTo(ctx, pool, 8); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var trigger string
		var auto bool
		var message, author, source, lastPush *string
		var repoID, instID *int64
		if err := pool.QueryRow(ctx, `SELECT d."trigger", d."commitMessage", d."commitAuthor", d."sourceRepo",
				s."githubRepoId", s."githubInstallationId", s."autoDeploy", s."lastPush"::text
			FROM "Service" s JOIN "Deployment" d ON d."serviceId" = s."id" WHERE s."id" = 's1'`).
			Scan(&trigger, &message, &author, &source, &repoID, &instID, &auto, &lastPush); err != nil {
			t.Fatal(err)
		}
		if trigger != "manual" || message != nil || author != nil || source != nil || repoID != nil || instID != nil || auto || lastPush != nil {
			t.Fatalf("existing rows: trigger=%s message=%v author=%v repo=%v installation=%v auto=%v lastPush=%v",
				trigger, message, author, repoID, instID, auto, lastPush)
		}
		refused(`UPDATE "Deployment" SET "trigger" = 'cron' WHERE "id" = 'd1'`)
		refused(`UPDATE "Service" SET "githubInstallationId" = 1 WHERE "id" = 's1'`)
		exec(`INSERT INTO "GithubInstallation" ("id","userId","installationId","accountLogin","accountType","linkedByGithubUserId","linkedByLogin","updatedAt")
			VALUES ('i1','u1',5000000000,'octo','User',7,'octo', now())`)
		refused(`INSERT INTO "GithubInstallation" ("id","userId","installationId","accountLogin","accountType","linkedByGithubUserId","linkedByLogin","updatedAt")
			VALUES ('i2','u1',5000000000,'octo','User',7,'octo', now())`)
		exec(`UPDATE "Service" SET "githubRepoId" = 6000000000, "githubInstallationId" = 5000000000 WHERE "id" = 's1'`)
		exec(`INSERT INTO "GithubDelivery" ("deliveryId","event","outcome") VALUES ('x1','push','received')`)
		refused(`INSERT INTO "GithubDelivery" ("deliveryId","event","outcome") VALUES ('x1','push','received')`)
		// Every lookup by installation, the foreign key's included, is indexed (T6-6).
		var idx string
		if err := pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'Service_githubInstallationId_idx'`).Scan(&idx); err != nil ||
			!strings.Contains(idx, `("githubInstallationId") WHERE ("githubInstallationId" IS NOT NULL)`) {
			t.Fatalf("installation index: %q, %v", idx, err)
		}
		exec(`DELETE FROM "GithubInstallation"`)
		if err := pool.QueryRow(ctx, `SELECT "githubRepoId", "githubInstallationId" FROM "Service" WHERE "id" = 's1'`).
			Scan(&repoID, &instID); err != nil || repoID == nil || instID != nil {
			t.Fatalf("after deleting the installation: repo=%v installation=%v, %v", repoID, instID, err)
		}
		// Clean up so the next round starts the same.
		exec(`DELETE FROM "GithubDelivery"`)
		exec(`UPDATE "Service" SET "githubRepoId" = NULL WHERE "id" = 's1'`)
	}
	check()
	after := describeAll(t, pool)

	// Down has no data guard: linked services lose the link, keep the URL.
	exec(`UPDATE "Service" SET "githubRepoId" = 1, "autoDeploy" = true WHERE "id" = 's1'`)
	if err := db.MigrateDownTo(ctx, pool, 7); err != nil {
		t.Fatal(err)
	}
	down := describeAll(t, pool)
	for kind := range before {
		if !slices.Equal(down[kind], before[kind]) {
			t.Errorf("%s after down differ from 00007:\n got %v\nwant %v", kind, down[kind], before[kind])
		}
	}
	var url string
	if err := pool.QueryRow(ctx, `SELECT "repoUrl" FROM "Service" WHERE "id" = 's1'`).Scan(&url); err != nil || url != "https://github.com/x/y" {
		t.Fatalf("repo URL after down: %q, %v", url, err)
	}
	if err := db.MigrateTo(ctx, pool, 8); err != nil {
		t.Fatalf("up again: %v", err)
	}
	check()
	again := describeAll(t, pool)
	for kind := range after {
		if !slices.Equal(again[kind], after[kind]) {
			t.Errorf("%s differ after down+up:\n got %v\nwant %v", kind, again[kind], after[kind])
		}
	}
}
