package api

import (
	"errors"
	"net/http"

	"infrapilot/internal/convert"
	"infrapilot/internal/store"
)

// errDryRun rolls back a dry-run conversion's transaction (nothing is
// written either way; the rollback also releases the row lock early).
var errDryRun = errors.New("convert: dry run")

// convertService is POST /services/{id}/convert (Plan 4 Task 13): body
// {detectRunId, dryRun?}. It converts one owned legacy service (docker,
// nodejs, nextjs, react) to app with the proposal computed from that detect
// run (convert.Run: the row locked, the type gates re-checked under the lock,
// a done run of this service at most an hour old, an existing PORT variable
// validated, the settings normalized and validated). dryRun answers the
// proposal without writing. It never redeploys.
//
// Answers 200 {service, proposal: {settings, changes}, applied}; 404
// service_not_found (another user's, deleted or malformed) or
// detect_run_not_found; 409 convert_not_applicable, detect_not_done or
// detect_stale; 400 invalid_request, invalid_port_variable or
// invalid_settings (with the field).
func (s *Server) convertService(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DetectRunID string `json:"detectRunId"`
		DryRun      bool   `json:"dryRun"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	if !idShape.MatchString(body.DetectRunID) {
		writeError(w, http.StatusNotFound, convert.CodeDetectRunNotFound)
		return
	}
	ctx := r.Context()
	var res convert.Result
	err := s.Store.InTx(ctx, func(tx *store.Store) error {
		var err error
		res, err = convert.Run(ctx, tx, s.Secrets, svc.ID, body.DetectRunID, !body.DryRun)
		if err == nil && body.DryRun {
			return errDryRun
		}
		return err
	})
	var prob *convert.Problem
	switch {
	case errors.Is(err, errDryRun), err == nil:
	case errors.As(err, &prob):
		writeProblem(w, prob)
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	default:
		s.internalError(w, r, err)
		return
	}
	out := res.Before
	if res.Applied {
		out.ServiceType, out.Settings = store.TypeApp, res.Proposal.Settings
		s.Log.Info("service converted", "serviceId", svc.ID, "userId", userID(r), "from", res.Before.ServiceType)
	}
	s.writeService(w, r, out, func(a serviceAnswer) any {
		return map[string]any{"service": a, "proposal": res.Proposal, "applied": res.Applied}
	})
}

// writeProblem answers a conversion problem with its code.
func writeProblem(w http.ResponseWriter, p *convert.Problem) {
	switch p.Code {
	case convert.CodeDetectRunNotFound:
		writeError(w, http.StatusNotFound, p.Code)
	case convert.CodeNotApplicable, convert.CodeDetectNotDone, convert.CodeDetectStale:
		writeError(w, http.StatusConflict, p.Code)
	case convert.CodeInvalidSettings:
		writeSettingsInvalid(w, &settingsInvalid{Field: p.Field, Message: p.Text})
	default: // invalid_port_variable
		writeError(w, http.StatusBadRequest, p.Code)
	}
}
