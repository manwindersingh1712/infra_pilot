package api

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"infrapilot/internal/published"
	"infrapilot/internal/refs"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// Shared variables (Plan 4 P2-6, P2-1 ruling 5): a project's variables that
// services read through ${{shared.VAR}}. Every route checks the caller's role
// first (404 or 403), like the service env routes, and values are
// stored encrypted and answered masked unless ?reveal=true.

// getProjectVariables lists the shared variables, masked; ?reveal=true
// (optionally &keys=A,B) answers plain values and writes an audit line
// without keys or values.
func (s *Server) getProjectVariables(w http.ResponseWriter, r *http.Request) {
	id, ok := s.ownedProjectID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	reveal := wantsReveal(r)
	var only map[string]bool
	if _, filtered := q["keys"]; reveal && filtered {
		if only, ok = parseRevealKeys(q.Get("keys")); !ok {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	vars, err := s.Store.ListProjectVarsFor(r.Context(), id, userID(r))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Project not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if reveal {
		raw, err := s.Store.ProjectVarMap(r.Context(), id)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for i := range vars {
			enc, ok := raw[vars[i].Key]
			if !ok || (only != nil && !only[vars[i].Key]) {
				continue
			}
			if vars[i].Value, err = s.Secrets.Decrypt(enc); err != nil {
				s.internalError(w, r, err)
				return
			}
		}
		// Audit trail only: never the keys or values.
		s.Log.Info("shared variables revealed", "projectId", id, "userId", userID(r), "requestId", requestID(r),
			"filtered", only != nil, "revealedKeys", len(only))
	}
	writeJSON(w, http.StatusOK, vars)
}

// setProjectVariable sets one shared variable with the service env rules:
// runtime.ValidEnvKey, one line, at most 32 KiB, not the masked
// placeholder, and no INFRAPILOT_ name (the system variables' namespace,
// P2-2). A project has no service type, so the per-type reserved names
// (store.ReservedEnvKey) do not apply: a shared variable reaches a service
// only through a reference the service's own variable holds, and that key
// is checked on the service.
func (s *Server) setProjectVariable(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string  `json:"key"`
		Value *string `json:"value"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	id, ok := s.ownedProjectID(w, r)
	if !ok {
		return
	}
	if body.Value == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if !runtime.ValidEnvKey(body.Key) || len(*body.Value) > maxEnvValue ||
		strings.ContainsAny(*body.Value, "\r\n\x00") || *body.Value == maskedValue {
		writeError(w, http.StatusBadRequest, "invalid_env_var")
		return
	}
	if store.IsSystemVarKey(body.Key) {
		writeError(w, http.StatusBadRequest, "reserved_variable")
		return
	}
	enc, err := s.Secrets.Encrypt(*body.Value)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	v, err := s.Store.SetProjectVar(r.Context(), id, body.Key, enc)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "Project not found")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	v.Value = maskedValue
	writeJSON(w, http.StatusOK, v)
}

// deleteProjectVariable removes one shared variable; idempotent like
// DELETE /services/{id}/env/{key}.
func (s *Server) deleteProjectVariable(w http.ResponseWriter, r *http.Request) {
	id, ok := s.ownedProjectID(w, r)
	if !ok {
		return
	}
	if key := r.PathValue("key"); key != "" && len(key) <= maxLegacyKey && utf8.ValidString(key) &&
		!strings.ContainsRune(key, 0) {
		if err := s.Store.DeleteProjectVar(r.Context(), id, key); err != nil && !errors.Is(err, store.ErrNotFound) {
			s.internalError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// refKey is one key a reference to a service can name, and where its value
// comes from: "variable" (the service's own), "published" (a managed
// database's connection variables) or "system" (INFRAPILOT_*). The worker's
// precedence is system, then published, then variable; a key is listed
// once, with the source that wins.
type refKey struct {
	Key    string `json:"key"`
	Source string `json:"source"`
}

type refService struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Slug        string   `json:"slug"`
	ServiceType string   `json:"serviceType"`
	Variables   []refKey `json:"variables"`
}

// refSystemKeys are the system variables a reference to a service can
// read (workflows.targetSystemVars): nothing tied to one of its deployments.
var refSystemKeys = []string{
	store.SystemVarPrefix + "SERVICE_ID", store.SystemVarPrefix + "SERVICE_NAME", store.SystemVarPrefix + "PROJECT_ID",
	store.SystemVarPrefix + "PRIVATE_DOMAIN",
}

// getProjectReferences answers the names a reference can use in the
// project (the Variables tab's ${{ autocomplete): the slug and keys of every
// service the caller can see, and for a viewer of the project the shared
// variables' keys. Never a value.
func (s *Server) getProjectReferences(w http.ResponseWriter, r *http.Request) {
	id, _ := pathID(r)
	project, ok := s.ownedProject(w, r, id)
	if !ok {
		return
	}
	ctx := r.Context()
	svcs, err := s.Store.ListServicesFor(ctx, userID(r), id, store.RoleViewer)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := struct {
		Services []refService `json:"services"`
		Shared   []string     `json:"shared"`
	}{Services: []refService{}, Shared: []string{}}
	// GATE-SEC-1: every live service's variable names in one query (names
	// only, no value is read), not one query per service.
	keys, err := s.Store.ProjectEnvKeys(ctx, id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for _, svc := range svcs {
		if svc.Slug == refs.Shared {
			continue // never a service namespace (P2-1 ruling 2)
		}
		src := map[string]string{}
		for _, k := range keys[svc.ID] {
			if !store.IsSystemVarKey(k) {
				src[k] = "variable"
			}
		}
		for _, v := range published.Masked(svc.ServiceType, svc.Slug, true) {
			src[v.Key] = "published"
		}
		for _, k := range refSystemKeys {
			src[k] = "system"
		}
		if !store.IsManaged(svc.ServiceType) {
			src[store.SystemVarPrefix+"PUBLIC_DOMAIN"] = "system"
		}
		rs := refService{ID: svc.ID, Name: svc.Name, Slug: svc.Slug, ServiceType: svc.ServiceType, Variables: []refKey{}}
		for _, k := range slices.Sorted(maps.Keys(src)) {
			rs.Variables = append(rs.Variables, refKey{Key: k, Source: src[k]})
		}
		out.Services = append(out.Services, rs)
	}
	slices.SortFunc(out.Services, func(a, b refService) int { return strings.Compare(a.Slug, b.Slug) })
	if project.Role.AtLeast(store.RoleViewer) {
		shared, err := s.Store.ProjectVarMap(ctx, id)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Shared = append(out.Shared, slices.Sorted(maps.Keys(shared))...)
	}
	writeJSON(w, http.StatusOK, out)
}

// suggestion is a variable the canvas offers to add when a connection is
// drawn (P2-6): the app's key and the reference to the database's URL.
type suggestion struct {
	ServiceID   string `json:"serviceId"`
	ServiceName string `json:"serviceName"`
	Key         string `json:"key"`
	Value       string `json:"value"`
}

// connectionSuggestions are the suggestions for a connection between a and
// b: when exactly one is a managed database and the other is not, the
// other gets the database's URL variable as a reference (postgres
// DATABASE_URL, mysql MYSQL_URL, redis REDIS_URL, mongodb MONGO_URL),
// unless it already has that key. Never nil.
func (s *Server) connectionSuggestions(r *http.Request, a, b store.Service) ([]suggestion, error) {
	app, db := a, b
	if store.IsManaged(a.ServiceType) {
		app, db = b, a
	}
	out := []suggestion{}
	if store.IsManaged(app.ServiceType) || !store.IsManaged(db.ServiceType) || db.Slug == "" {
		return out, nil
	}
	var key string
	for _, v := range published.Masked(db.ServiceType, db.Slug, true) {
		if strings.HasSuffix(v.Key, "_URL") {
			key = v.Key
			break
		}
	}
	if key == "" {
		return out, nil
	}
	env, err := s.Store.EnvMap(r.Context(), app.ID)
	if err != nil {
		return nil, err
	}
	if _, has := env[key]; has {
		return out, nil
	}
	return append(out, suggestion{ServiceID: app.ID, ServiceName: app.Name, Key: key, Value: refs.Expr(db.Slug, key)}), nil
}
