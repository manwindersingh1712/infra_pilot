package api

import (
	"context"
	"net/http"

	"infrapilot/internal/refs"
	"infrapilot/internal/store"
)

// References resolve when a service is deployed, whoever wrote them, so they
// are a way around the access to one service: its members could print another
// service's secret. Somebody without the project's member role may therefore
// write only references to services whose secrets they can reveal, and keep
// those a variable holds already.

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
// the caller may not write. Every path that stores a service variable for a
// user calls it, with the service's row locked.
func (s *Server) mayReference(ctx context.Context, tx *store.Store, svc store.Service, uid, key, value string) error {
	found := refs.Find(value)
	if len(found) == 0 || svc.ProjectRole.AtLeast(store.RoleMember) {
		return nil
	}
	stored, err := tx.EnvMapKeys(ctx, svc.ID, []string{key})
	if err != nil {
		return err
	}
	held := map[string]bool{}
	if plain, err := s.Secrets.Decrypt(stored[key]); err == nil { // an unreadable value holds none
		for _, rf := range refs.Find(plain) {
			held[rf.String()] = true
		}
	}
	slugs, err := writableSlugs(ctx, tx, svc.ProjectID, uid)
	if err != nil {
		return err
	}
	for _, rf := range found {
		_, may := slugs[rf.Namespace]
		if !held[rf.String()] && (rf.IsShared() || !may) {
			return &referenceForbidden{rf.String()}
		}
	}
	return nil
}

// keepsReferences refuses a new slug for the service while a variable the
// caller can write names the old one: once it is free, another service may take
// it, and the reference would read that one's secrets.
func (s *Server) keepsReferences(ctx context.Context, tx *store.Store, svc store.Service, uid string) error {
	if svc.ProjectRole.AtLeast(store.RoleMember) {
		return nil
	}
	slugs, err := writableSlugs(ctx, tx, svc.ProjectID, uid)
	if err != nil {
		return err
	}
	for _, other := range slugs {
		vars, err := tx.ListEnvVars(ctx, other.ID)
		if err != nil {
			return err
		}
		for _, v := range vars {
			plain, err := s.Secrets.Decrypt(v.Value)
			if err != nil {
				continue
			}
			for _, rf := range refs.Find(plain) {
				if rf.Namespace == svc.Slug {
					return &referenceForbidden{rf.String()}
				}
			}
		}
	}
	return nil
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
