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
	// Stale: the run is unfinished and older than DetectRunStale (database
	// clock). The API answers it as failed / detect_timeout.
	Stale bool `json:"-"`
}

// DetectFailure is the result of a failed run: a code (detect_failed,
// invalid_root_directory, invalid_build_source, repo_unreachable,
// repo_too_large, worker_misconfigured, detect_unavailable, detect_timeout)
// and the user-facing hints (Infra Pilot's own sentences, or detect hints
// that are already scrubbed). Hints is [] when there are none.
type DetectFailure struct {
	Code  string   `json:"code"`
	Hints []string `json:"hints"`
}

// detectRunCols ends with the stale flag, computed with the database's
// clock (STAFF-5): the same clock CreateDetectRun, StartDetectRun and
// FinishDetectRun judge staleness with.
var detectRunCols = `"id", "serviceId", "status", "result", "createdAt", "updatedAt", ` +
	`("status" IN ('queued', 'running') AND "createdAt" <= now() - ` + staleInterval + `)`

// staleInterval is DetectRunStale as an SQL interval literal.
var staleInterval = fmt.Sprintf("interval '%d milliseconds'", DetectRunStale.Milliseconds())

// DetectTimeoutResult is the result a run gets when it is finished as
// detect_timeout by the store (too old to start, or finished after the stale
// window): a DetectFailure.
var DetectTimeoutResult = json.RawMessage(`{"code":"detect_timeout","hints":[]}`)

func scanDetectRun(row pgx.Row) (DetectRun, error) {
	var r DetectRun
	var result []byte
	err := row.Scan(&r.ID, &r.ServiceID, &r.Status, &result, &r.CreatedAt.Time, &r.UpdatedAt.Time, &r.Stale)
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

// GetServiceDetectRun returns run runID of service serviceID (no owner
// check: the caller already checked the service) and whether it finished
// less than maxAge ago (its updatedAt, database clock). ErrNotFound when the
// run is missing or belongs to another service. Plan 4 Task 13: a
// conversion needs a done run at most an hour old.
func (s *Store) GetServiceDetectRun(ctx context.Context, serviceID, runID string, maxAge time.Duration) (DetectRun, bool, error) {
	var fresh bool
	var r DetectRun
	var result []byte
	err := s.db.QueryRow(ctx,
		`SELECT `+detectRunCols+`, "updatedAt" > now() - $3::bigint * interval '1 millisecond'
		 FROM "DetectRun" WHERE "id" = $1 AND "serviceId" = $2`,
		runID, serviceID, maxAge.Milliseconds()).Scan(&r.ID, &r.ServiceID, &r.Status, &result,
		&r.CreatedAt.Time, &r.UpdatedAt.Time, &r.Stale, &fresh)
	if result != nil {
		r.Result = json.RawMessage(result)
	}
	return r, fresh, noRows(err)
}

// DeleteDetectRuns deletes every detect run of the service, so a settings
// change supersedes a preview of the old settings (Task 11 fix round 2,
// R2-1): an unfinished run's workflow treats the missing row as superseded,
// and a finished run can no longer drive a conversion (Plan 4 Task 13
// STAFF-2 / SEC-1; convert then answers detect_run_not_found).
func (s *Store) DeleteDetectRuns(ctx context.Context, serviceID string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM "DetectRun" WHERE "serviceId" = $1`, serviceID)
	return err
}

// GetDetectRun returns run id (the worker's DetectWorkflow; no owner check:
// the run id comes from an outbox event the API wrote), or ErrNotFound.
func (s *Store) GetDetectRun(ctx context.Context, id string) (DetectRun, error) {
	return scanDetectRun(s.db.QueryRow(ctx, `SELECT `+detectRunCols+` FROM "DetectRun" WHERE "id" = $1`, id))
}

// StartDetectRun moves a run to running. It returns true for a queued or
// already running run (a retried activity continues it) created less than
// maxAge ago, and false for a finished or missing one. An unfinished run
// older than maxAge is finished as failed / detect_timeout in the same
// statement (STAFF-1: it could not end inside the API's stale window, which
// already answers it as detect_timeout), so the worker never clones for it.
func (s *Store) StartDetectRun(ctx context.Context, id string, maxAge time.Duration) (bool, error) {
	var started bool
	err := s.db.QueryRow(ctx,
		`WITH expired AS (
		     UPDATE "DetectRun" SET "status" = 'failed', "result" = $3::jsonb, "updatedAt" = now()
		     WHERE "id" = $1 AND "status" IN ('queued', 'running')
		       AND "createdAt" <= now() - $2::bigint * interval '1 millisecond'
		     RETURNING 1
		 ), started AS (
		     UPDATE "DetectRun" SET "status" = 'running', "updatedAt" = now()
		     WHERE "id" = $1 AND "status" IN ('queued', 'running')
		       AND "createdAt" > now() - $2::bigint * interval '1 millisecond'
		     RETURNING 1
		 )
		 SELECT EXISTS (SELECT 1 FROM started) AND NOT EXISTS (SELECT 1 FROM expired)`,
		id, maxAge.Milliseconds(), string(DetectTimeoutResult)).Scan(&started)
	return started, err
}

// FinishDetectRun records the final status (done or failed) and its result;
// a run older than DetectRunStale is stored as failed / detect_timeout
// instead.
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
	// A run past the stale window was already answered as detect_timeout by
	// the API (and may have been replaced): it keeps that outcome (STAFF-1).
	err := s.db.QueryRow(ctx,
		`WITH upd AS (
		     UPDATE "DetectRun" SET
		         "status" = CASE WHEN "createdAt" <= now() - `+staleInterval+` THEN 'failed' ELSE $2 END,
		         "result" = CASE WHEN "createdAt" <= now() - `+staleInterval+` THEN $4::jsonb ELSE $3::jsonb END,
		         "updatedAt" = now()
		     WHERE "id" = $1 AND "status" IN ('queued', 'running') RETURNING 1
		 )
		 SELECT EXISTS (SELECT 1 FROM upd) OR EXISTS (SELECT 1 FROM "DetectRun" WHERE "id" = $1)`,
		id, status, resultArg, string(DetectTimeoutResult)).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}
