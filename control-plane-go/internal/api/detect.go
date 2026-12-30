package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"infrapilot/internal/store"
)

// Detect preview (Plan 4 Task 11, CTO-3 ruling): asynchronous through the
// outbox; the API holds no Temporal client.
//
// Rate limit: detectLimit, 6 POSTs per minute per user (each may start a
// clone and `railpack prepare` on the worker).
const (
	detectEvery = 10 * time.Second
	detectBurst = 6
)

// userLimited applies a per-user limiter (the key is the authenticated
// user, not the address): place it inside s.private.
func userLimited(l *ipLimiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, wait := l.take(userID(r)); !ok {
			writeRetryAfter(w, wait)
			return
		}
		next(w, r)
	}
}

// startDetect is POST /services/{id}/detect: in one transaction it gets or
// creates the service's unfinished run (store.CreateDetectRun) and, only
// when it created one, writes the detect.requested outbox event (payload:
// the run ID). Answers 202 {id, status}: queued for a new run, the existing
// run's status (queued or running) otherwise. The ownership
// check comes first (SEC-3).
func (s *Server) startDetect(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	if !store.NeedsRepo(svc.ServiceType) || svc.RepoURL == nil {
		writeError(w, http.StatusBadRequest, "detect_not_applicable")
		return
	}
	ctx := r.Context()
	var id string
	status := store.DetectQueued
	err := s.Store.InTx(ctx, func(tx *store.Store) error {
		var created bool
		var err error
		if id, created, err = tx.CreateDetectRun(ctx, svc.ID); err != nil {
			return err
		}
		if !created {
			status, err = existingRunStatus(ctx, tx, id)
			return err
		}
		_, err = tx.CreateOutboxEvent(ctx, store.EventDetectRequested, map[string]string{"detectRunId": id})
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": status})
}

// existingRunStatus is the status of the run CreateDetectRun returned
// (STAFF-4). R2-3: a concurrent finish plus a newer POST can delete it in
// between; the answer is then "queued" (the poll's 404 follows), never a 404
// for a live service.
func existingRunStatus(ctx context.Context, tx *store.Store, id string) (string, error) {
	run, err := tx.GetDetectRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.DetectQueued, nil
	}
	if err != nil {
		return "", err
	}
	return run.Status, nil
}

// getDetect is GET /services/{id}/detect/{runId}. Another user's service or
// run, a run of another service and a missing one all answer 404. A run
// still unfinished after store.DetectRunStale (a dead outbox event, a worker
// down, a timed-out workflow) is answered as failed / detect_timeout.
func (s *Server) getDetect(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	runID := r.PathValue("runId")
	if !idShape.MatchString(runID) {
		writeError(w, http.StatusNotFound, "detect_run_not_found")
		return
	}
	run, err := s.Store.GetDetectRunForOwner(r.Context(), userID(r), svc.ID, runID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "detect_run_not_found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detectResponse(run))
}

// detectResponse is the public form of a run: {id, status}, plus result (the
// public DetectResult) when done, or code and hints ([] when none) when
// failed. Staleness (run.Stale) is computed by the database's clock, the
// same one CreateDetectRun and StartDetectRun use (STAFF-5).
func detectResponse(run store.DetectRun) map[string]any {
	resp := map[string]any{"id": run.ID, "status": run.Status}
	failed := func(f store.DetectFailure) {
		if f.Hints == nil {
			f.Hints = []string{}
		}
		resp["status"], resp["code"], resp["hints"] = store.DetectFailed, f.Code, f.Hints
	}
	switch run.Status {
	case store.DetectQueued, store.DetectRunning:
		if run.Stale {
			failed(store.DetectFailure{Code: "detect_timeout"})
		}
	case store.DetectDone:
		resp["result"] = run.Result
	case store.DetectFailed:
		var f store.DetectFailure
		if err := json.Unmarshal(run.Result, &f); err != nil || f.Code == "" {
			f = store.DetectFailure{Code: "detect_failed"}
		}
		failed(f)
	}
	return resp
}
