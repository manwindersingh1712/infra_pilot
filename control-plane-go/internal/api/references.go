package api

import (
	"context"
	"errors"
	"net/http"

	"infrapilot/internal/refs"
	"infrapilot/internal/store"
)

// References resolve when a service is deployed, whoever wrote them, so they
// are a way around the access to one service: its members could print another
// service's secret. Somebody without the project's member role may therefore
// write only references to services whose secrets they can reveal, and keep
// those a variable holds already. Theirs are bound to the services they name
// now: a slug can go to another service later, a reference may not.

// referenceForbidden is a 403 reference_forbidden. It says what the caller
// wrote, and the same for a service that does not exist as for a hidden one.
type referenceForbidden struct{ ref string }

func (e *referenceForbidden) Error() string { return "reference forbidden" }

func (e *referenceForbidden) write(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "reference_forbidden", "reference": e.ref})
}

// writableSlugs are the slugs of the project's services whose variables the
// user may change and reveal.
func writableSlugs(ctx context.Context, tx *store.Store, projectID, uid string) (map[string]store.Service, error) {
	svcs, err := tx.ListServicesFor(ctx, uid, projectID, store.RoleMember)
	out := make(map[string]store.Service, len(svcs))
	for _, v := range svcs {
		out[v.Slug] = v
	}
	return out, err
}

// mayReference refuses a value for the service's variable key with a reference
// the caller may not write, and returns the variable's store.EnvVar.RefTargets:
// nil for a member of the project. Every path that stores a service variable
// for a user calls it, with the service's row locked.
func (s *Server) mayReference(ctx context.Context, tx *store.Store, svc store.Service, uid, key, value string) (map[string]string, error) {
	if svc.ProjectRole.AtLeast(store.RoleMember) {
		return nil, nil
	}
	targets := map[string]string{}
	found := refs.Find(value)
	if len(found) == 0 {
		return targets, nil
	}
	stored, err := tx.GetEnvVar(ctx, svc.ID, key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	held := map[string]bool{}
	if plain, err := s.Secrets.Decrypt(stored.Value); err == nil { // an unreadable value holds none
		for _, rf := range refs.Find(plain) {
			held[rf.String()] = true
		}
	}
	slugs, err := writableSlugs(ctx, tx, svc.ProjectID, uid)
	if err != nil {
		return nil, err
	}
	kept := stored.RefTargets // a bound reference that is kept stays bound as it was
	for _, rf := range found {
		target, may := slugs[rf.Namespace]
		switch {
		case may && !rf.IsShared():
			targets[rf.Namespace] = target.ID
			continue
		case !held[rf.String()]:
			return nil, &referenceForbidden{rf.String()}
		case rf.IsShared():
			continue
		case kept == nil: // from a project member: what it names now
			if kept, err = liveSlugs(ctx, tx, svc.ProjectID); err != nil {
				return nil, err
			}
		}
		targets[rf.Namespace] = kept[rf.Namespace]
	}
	return targets, nil
}

// liveSlugs are the ids of the project's services by slug.
func liveSlugs(ctx context.Context, tx *store.Store, projectID string) (map[string]string, error) {
	svcs, err := tx.ListServices(ctx, projectID)
	out := make(map[string]string, len(svcs))
	for _, v := range svcs {
		out[v.Slug] = v.ID
	}
	return out, err
}

// knownReferences reports which references the user may be told of without
// revealing the value that holds them: those to services they can see, and
// shared variables for who can list them.
func (s *Server) knownReferences(ctx context.Context, svc store.Service, uid string) (func(refs.Ref) bool, error) {
	if svc.ProjectRole.AtLeast(store.RoleViewer) {
		return func(refs.Ref) bool { return true }, nil
	}
	svcs, err := s.Store.ListServicesFor(ctx, uid, svc.ProjectID, store.RoleViewer)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, v := range svcs {
		seen[v.Slug] = true
	}
	return func(r refs.Ref) bool { return !r.IsShared() && seen[r.Namespace] }, nil
}
