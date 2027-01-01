// Package store is the Postgres data layer. Table and column names come from
// the schema Prisma created, so every identifier is double-quoted.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	// ErrNoSuchUser: a write referenced a user id that does not exist.
	ErrNoSuchUser = errors.New("no such user")
	// ErrNameTaken: another live service of the project has the same slug.
	ErrNameTaken = errors.New("name taken")
	// ErrNameReserved: the name's slug is reserved (SlugReserved).
	ErrNameReserved = errors.New("name reserved")
)

// MaskedValue replaces a secret value in every listing for the owner.
const MaskedValue = "********"

// DBTX is satisfied by both *pgxpool.Pool and pgx.Tx.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type Store struct {
	db   DBTX
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Store { return &Store{db: pool, pool: pool} }

// InTx runs fn in a transaction. fn receives a Store bound to that transaction;
// returning an error rolls it back.
func (s *Store) InTx(ctx context.Context, fn func(tx *Store) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return fn(&Store{db: tx, pool: s.pool})
	})
}

// txAttempts is how often InTxRetry runs a transaction.
const txAttempts = 5

// InTxRetry is InTx for work nobody would repeat: a transaction Postgres ended
// with a deadlock or a serialization failure runs again, after a growing pause,
// up to txAttempts times. fn must be safe to run again from the start.
func (s *Store) InTxRetry(ctx context.Context, fn func(tx *Store) error) error {
	for attempt := 1; ; attempt++ {
		err := s.InTx(ctx, fn)
		if err == nil || attempt == txAttempts || !isRetryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt*attempt) * 25 * time.Millisecond):
		}
	}
}

// isRetryable reports a serialization failure (40001) or a deadlock (40P01):
// the transaction was rolled back and may succeed when run again.
func isRetryable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

// Now is the database clock as "createdAt" columns read it: UTC (db.Connect
// fixes the session time zone), in milliseconds.
func (s *Store) Now(ctx context.Context) (time.Time, error) {
	var t time.Time
	err := s.db.QueryRow(ctx, `SELECT LOCALTIMESTAMP(3)`).Scan(&t)
	return t, err
}

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// isUniqueViolationOf reports a unique violation of the named index or
// constraint.
func isUniqueViolationOf(err error, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == name
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func noRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// collect scans every row with scan. It never returns a nil slice, so an
// empty result encodes as [] in JSON.
func collect[T any](rows pgx.Rows, err error, scan func(pgx.Row) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
