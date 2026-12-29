package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// DetectRun statuses (CTO-3: asynchronous detect preview).
const (
	DetectQueued  = "queued"
	DetectRunning = "running"
	DetectDone    = "done"
	DetectFailed  = "failed"
)

// DetectRun is one detect preview of a service: the API inserts it with a
// detect.requested outbox event, the worker's DetectWorkflow fills Result.
type DetectRun struct {
	ID        string          `json:"id"`
	ServiceID string          `json:"serviceId"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result"` // nil encodes as null
	CreatedAt Timestamp       `json:"createdAt"`
	UpdatedAt Timestamp       `json:"updatedAt"`
}

const detectRunCols = `"id", "serviceId", "status", "result", "createdAt", "updatedAt"`

func scanDetectRun(row pgx.Row) (DetectRun, error) {
	var r DetectRun
	var result []byte
	err := row.Scan(&r.ID, &r.ServiceID, &r.Status, &result, &r.CreatedAt.Time, &r.UpdatedAt.Time)
	if result != nil {
		r.Result = json.RawMessage(result)
	}
	return r, noRows(err)
}

// DetectRunStale is the age after which an unfinished (queued or running)
// run counts as abandoned: its outbox event died or its workflow timed out,
// so nothing will finish it. CreateDetectRun deletes such runs.
const DetectRunStale = 5 * time.Minute

// CreateDetectRun returns the service's one unfinished run, creating a queued
// one when there is none (created reports which). In the same statement it
// deletes the service's finished runs and its unfinished runs older than
// DetectRunStale. A partial unique index keeps at most one unfinished run per
// service, so concurrent calls share one run and exactly one of them creates
// it. Call it inside InTx and write the detect.requested outbox event only
// when created is true. A missing or soft-deleted service yields ErrNotFound
// and changes nothing.
func (s *Store) CreateDetectRun(ctx context.Context, serviceID string) (id string, created bool, err error) {
	// Each attempt either inserts, finds the unfinished run it conflicted
	// with, or finds that run already finished or deleted (then retries).
	for range 3 {
		err = s.db.QueryRow(ctx,
			`WITH svc AS (
			     SELECT "id" FROM "Service" WHERE "id" = $2 AND "deletedAt" IS NULL
			 ), old AS (
			     DELETE FROM "DetectRun" WHERE "serviceId" IN (SELECT "id" FROM svc)
			       AND ("status" IN ('done', 'failed') OR "createdAt" < now() - $3::bigint * interval '1 millisecond')
			     RETURNING 1
			 )
			 INSERT INTO "DetectRun" ("id", "serviceId", "status", "updatedAt")
			 -- Reading old makes the DELETE run before the INSERT checks the
			 -- unique index (an unread data-modifying CTE runs last).
			 SELECT $1, "id", 'queued', now() FROM svc WHERE (SELECT count(*) FROM old) >= 0
			 ON CONFLICT ("serviceId") WHERE "status" IN ('queued', 'running') DO NOTHING
			 RETURNING "id"`,
			cuid.New(), serviceID, DetectRunStale.Milliseconds()).Scan(&id)
		if err == nil {
			return id, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", false, err
		}
		// Nothing inserted: the service is gone, or an unfinished run exists.
		var existing *string
		var live bool
		if err = s.db.QueryRow(ctx,
			`SELECT (SELECT "id" FROM "DetectRun" WHERE "serviceId" = $1 AND "status" IN ('queued', 'running')),
			        EXISTS (SELECT 1 FROM "Service" WHERE "id" = $1 AND "deletedAt" IS NULL)`,
			serviceID).Scan(&existing, &live); err != nil {
			return "", false, err
		}
		if !live {
			return "", false, ErrNotFound
		}
		if existing != nil {
			return *existing, false, nil
		}
	}
	return "", false, errors.New("detect run: no run after 3 attempts")
}

// PendingDetectRun returns the service's newest unfinished (queued or
// running) run created less than maxAge ago, or ErrNotFound.
func (s *Store) PendingDetectRun(ctx context.Context, serviceID string, maxAge time.Duration) (DetectRun, error) {
	return scanDetectRun(s.db.QueryRow(ctx,
		`SELECT `+detectRunCols+` FROM "DetectRun"
		 WHERE "serviceId" = $1 AND "status" IN ('queued', 'running')
		   AND "createdAt" > now() - $2::bigint * interval '1 millisecond'
		 ORDER BY "createdAt" DESC, "id" DESC LIMIT 1`,
		serviceID, maxAge.Milliseconds()))
}

// GetDetectRunForOwner returns run runID of service serviceID when the
// service is live and in a project owned by userID; ErrNotFound otherwise.
func (s *Store) GetDetectRunForOwner(ctx context.Context, userID, serviceID, runID string) (DetectRun, error) {
	return scanDetectRun(s.db.QueryRow(ctx,
		`SELECT `+detectRunCols+` FROM "DetectRun"
		 WHERE "id" = $1 AND "serviceId" = $2 AND "serviceId" IN (
		     SELECT s."id" FROM "Service" s JOIN "Project" p ON p."id" = s."projectId"
		     WHERE p."ownerUserId" = $3 AND s."deletedAt" IS NULL)`,
		runID, serviceID, userID))
}

// StartDetectRun moves a run to running. It returns true for a queued or
// already running run (a retried activity continues it) and false for a
// finished or missing one.
func (s *Store) StartDetectRun(ctx context.Context, id string) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "DetectRun" SET "status" = 'running', "updatedAt" = now()
		 WHERE "id" = $1 AND "status" IN ('queued', 'running')`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// FinishDetectRun records the final status (done or failed) and its result.
// A run that is already finished keeps its first result (nil error); a
// missing run yields ErrNotFound.
func (s *Store) FinishDetectRun(ctx context.Context, id, status string, result json.RawMessage) error {
	if status != DetectDone && status != DetectFailed {
		return fmt.Errorf("detect run: invalid final status %q", status)
	}
	var resultArg *string
	if result != nil {
		v := string(result)
		resultArg = &v
	}
	var found bool
	err := s.db.QueryRow(ctx,
		`WITH upd AS (
		     UPDATE "DetectRun" SET "status" = $2, "result" = $3::jsonb, "updatedAt" = now()
		     WHERE "id" = $1 AND "status" IN ('queued', 'running') RETURNING 1
		 )
		 SELECT EXISTS (SELECT 1 FROM upd) OR EXISTS (SELECT 1 FROM "DetectRun" WHERE "id" = $1)`,
		id, status, resultArg).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}
