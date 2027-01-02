package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"infrapilot/internal/logs"
	"infrapilot/internal/store"
)

const (
	maxLogLimit  = 1000 // spec §5: at most 1000 lines per request
	maxSearchLen = 256
	// maxLogLineBytes caps one log message in every response and event. Log
	// content is tenant data of unbounded size; it is cut, never interpreted.
	maxLogLineBytes = 8 << 10
	truncatedSuffix = "...[truncated]"
)

// validSources are the logs.Entry sources a ?sources= filter may name:
// container stdout/stderr, the worker's system lines (and, from Plan 4 Task
// 10, a failed deploy step's [error] line), the build log (Task 7) and the
// pre-deploy command's output (Task 10).
var validSources = map[string]bool{"stdout": true, "stderr": true, "system": true, "build": true, "predeploy": true}

type logsMeta struct {
	Source     string `json:"source"`
	Count      int    `json:"count"`
	TotalCount *int   `json:"totalCount,omitempty"`
	HasMore    bool   `json:"hasMore"`
}

// capEntry cuts an over-long message at a rune boundary. Nothing else about
// the content is changed or interpreted.
func capEntry(e logs.Entry) logs.Entry {
	if len(e.Message) <= maxLogLineBytes {
		return e
	}
	cut := maxLogLineBytes
	for cut > 0 && !utf8.RuneStart(e.Message[cut]) {
		cut--
	}
	e.Message = e.Message[:cut] + truncatedSuffix
	return e
}

func capEntries(in []logs.Entry) []logs.Entry {
	out := make([]logs.Entry, len(in))
	for i, e := range in {
		out[i] = capEntry(e)
	}
	return out
}

// escapeLike makes s literal inside an ILIKE pattern (ClickHouse escapes with a
// backslash), so searching for "%" or "_" does not match every row.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func parseLogQuery(deploymentID string, v url.Values) (logs.Query, error) {
	q := logs.Query{DeploymentID: deploymentID, Limit: 100}
	if l, err := strconv.Atoi(v.Get("limit")); err == nil && l > 0 {
		q.Limit = min(l, maxLogLimit)
	}
	if search := v.Get("search"); search != "" {
		if len(search) > maxSearchLen {
			return q, fmt.Errorf("search is longer than %d bytes", maxSearchLen)
		}
		q.Search = escapeLike(search)
	}
	for name, dst := range map[string]**time.Time{"after": &q.Start, "before": &q.End} {
		raw := v.Get(name)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return q, fmt.Errorf("invalid %s: expected an ISO-8601 timestamp", name)
		}
		*dst = &t
	}
	if src := v.Get("sources"); src != "" {
		q.Sources = strings.Split(src, ",")
		if len(q.Sources) > len(validSources) {
			return q, errors.New("invalid sources")
		}
		for _, s := range q.Sources {
			if !validSources[s] {
				return q, errors.New("invalid sources: use stdout, stderr, system, build or predeploy")
			}
		}
	}
	return q, nil
}

// mayReadLogs reports whether uid may read the deployment's logs now, and
// whether hidesReferences applies. Missing, foreign and soft-deleted
// deployments are all false.
func (s *Server) mayReadLogs(ctx context.Context, id, uid string) (may, hide bool, err error) {
	d, err := s.Store.GetDeploymentFor(ctx, id, uid, logsRole)
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrRoleForbidden) {
		return false, true, nil
	}
	return err == nil, hidesReferences(d), err
}

// hidesReferences reports whether the log must not name other services of the
// project: the caller of GetDeploymentFor may not know of them.
func hidesReferences(d store.Deployment) bool { return !d.ProjectRole.AtLeast(store.RoleViewer) }

// ownedDeployment returns the path's deployment after the access check.
// It writes the same 404 for missing, malformed, hidden and soft-deleted ids.
func (s *Server) ownedDeployment(w http.ResponseWriter, r *http.Request) (store.Deployment, bool) {
	id, shaped := pathID(r)
	if !shaped {
		writeError(w, http.StatusNotFound, "deployment not found")
		return store.Deployment{}, false
	}
	d, err := s.Store.GetDeploymentFor(r.Context(), id, userID(r), requiredRole(r))
	return d, !s.refused(w, r, err, "deployment not found")
}

// streamTicket issues a short-lived (the ticket store's TTL, 60 s in cmd/api),
// single-use ticket bound to this user and this deployment. EventSource cannot
// send an Authorization header, so the stream route accepts the ticket in the
// query string instead of the JWT.
func (s *Server) streamTicket(w http.ResponseWriter, r *http.Request) {
	dep, ok := s.ownedDeployment(w, r)
	if !ok {
		return
	}
	ticket, err := s.Tickets.Issue(r.Context(), userID(r)+":"+dep.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"ticket": ticket})
}

// summaryPrefixes are the build line prefixes served outside development
// (ruling 3): Infra Pilot's own lines, never tool output.
var summaryPrefixes = []string{"[info] ", "[hint] ", "[error] "}

// servable reports whether e may be served: every non-build line; a build
// line in full mode, or when it is one of Infra Pilot's own.
func (s *Server) servable(e logs.Entry) bool {
	if e.Source != "build" || s.BuildLogsFull {
		return true
	}
	for _, p := range summaryPrefixes {
		if strings.HasPrefix(e.Message, p) {
			return true
		}
	}
	return false
}

// servableEntries is in without the entries servable refuses.
func (s *Server) servableEntries(in []logs.Entry) []logs.Entry {
	if s.BuildLogsFull {
		return in
	}
	out := make([]logs.Entry, 0, len(in))
	for _, e := range in {
		if s.servable(e) {
			out = append(out, e)
		}
	}
	return out
}

// getLogs returns history from the right tier (Redis for the last 10 minutes,
// ClickHouse otherwise; the aggregator decides). Same JSON as the Node API.
func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	dep, ok := s.ownedDeployment(w, r)
	if !ok {
		return
	}
	q, err := parseLogQuery(dep.ID, r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q.HideReferences = hidesReferences(dep)
	res, err := s.Logs.Query(r.Context(), q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	entries := capEntries(s.servableEntries(res.Logs))
	meta := logsMeta{Source: res.Source, Count: len(entries), TotalCount: res.TotalCount}
	if res.TotalCount != nil && *res.TotalCount > 0 {
		meta.HasMore = len(entries) < *res.TotalCount
	}
	if res.Truncated { // a bounded Redis scan ClickHouse could not complete (STAFF-R3-1)
		meta.HasMore = true
	}
	writeJSON(w, http.StatusOK, struct {
		Logs []logs.Entry `json:"logs"`
		Meta logsMeta     `json:"meta"`
	}{entries, meta})
}

// logsHealth reports the caller's own open log streams on this instance. A
// global count would let any registered user watch other tenants' activity
// (SEC-4); the field name is kept for compatibility with the Node API.
func (s *Server) logsHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "healthy", "activeLogStreams": s.streams.forUser(userID(r))})
}
