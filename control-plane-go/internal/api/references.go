package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"

	"infrapilot/internal/refs"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// References resolve when a service is deployed, whoever wrote them, so they
// are a way around the access to one service: its members could print another
// service's secret. Somebody without the project's member role may therefore
// write only references to services whose secrets they can reveal, and keep
// those a variable holds already. Every reference is bound to the service it
// names when it is written: a slug can go to another service later, a
// reference may not, and it follows its service through a rename. Only a
// project member's reference to a name that no service has yet is left to the
// slug: it means whatever will be called so.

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
// the caller may not write, and returns the variable's store.EnvVar.RefTargets.
// live are the project's services the value names (store.LockReferenceTargets,
// by slug). Every path that stores a service variable for a user calls it,
// with the service's row locked.
func (s *Server) mayReference(ctx context.Context, tx *store.Store, svc store.Service, uid, key, value string, live map[string]string) (map[string]string, error) {
	targets := map[string]string{}
	found := refs.Find(value)
	if svc.ProjectRole.AtLeast(store.RoleMember) {
		for _, rf := range found {
			if id, ok := live[rf.Namespace]; ok && !rf.IsShared() {
				targets[rf.Namespace] = id
			}
		}
		return targets, nil
	}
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

// referencedSlugs are the service slugs the value's references name.
func referencedSlugs(value string) []string {
	var out []string
	for _, rf := range refs.Find(value) {
		if !rf.IsShared() && !slices.Contains(out, rf.Namespace) {
			out = append(out, rf.Namespace)
		}
	}
	return out
}

// rewriteBound runs in a rename's transaction, before the slug changes from
// old to slug: in the project's variables with a reference bound to the
// service, the reference's text and its binding take the new slug, so the
// variable reads as it resolves. A variable that cannot be rewritten (past the
// scan caps, unreadable, too long with the new name, or holding another
// reference under the new name) is left: it still resolves by the id.
func (s *Server) rewriteBound(ctx context.Context, tx *store.Store, svc store.Service, slug, reqID string) error {
	complete, err := tx.RewriteBoundEnvVars(ctx, svc.ProjectID, svc.ID, referenceScanMaxRows, referenceScanMaxBytes,
		func(v store.EnvVar) (string, map[string]string, bool) {
			targets := maps.Clone(v.RefTargets)
			var from []string
			for name, id := range v.RefTargets {
				if id == svc.ID && name != slug {
					from = append(from, name)
					delete(targets, name)
				}
			}
			if other, taken := targets[slug]; len(from) == 0 || taken && other != svc.ID {
				return "", nil, false
			}
			plain, err := s.Secrets.Decrypt(v.Value)
			if err != nil {
				s.Log.Warn("rename: could not decrypt a variable, its references keep the old name",
					"requestId", reqID, "serviceId", v.ServiceID, "key", v.Key)
				return "", nil, false
			}
			for _, name := range from {
				plain = refs.Rename(plain, name, slug)
			}
			if len(plain) > runtime.MaxEnvValueBytes {
				return "", nil, false
			}
			enc, err := s.Secrets.Encrypt(plain)
			if err != nil {
				s.Log.Warn("rename: could not encrypt a variable, its references keep the old name",
					"requestId", reqID, "serviceId", v.ServiceID, "key", v.Key)
				return "", nil, false
			}
			targets[slug] = svc.ID
			return enc, targets, true
		})
	if err == nil && !complete {
		s.Log.Warn("rename: too many variables to rewrite every reference", "requestId", reqID, "serviceId", svc.ID)
	}
	return err
}
