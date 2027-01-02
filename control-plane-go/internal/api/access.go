package api

import (
	"net/http"

	"infrapilot/internal/store"
)

// grantTarget is the target of a grant in a request body.
type grantTarget struct {
	Type store.Level `json:"type"`
	ID   string      `json:"id"`
}

func (t grantTarget) known() bool {
	return t.Type == store.LevelProject || t.Type == store.LevelService || t.Type == store.LevelDeployment
}

func writeInvalidField(w http.ResponseWriter, field string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "field": field})
}

// auditGrants is grants for an audit line: ids and roles, no names.
func auditGrants(grants []store.Grant) []string {
	out := make([]string, 0, len(grants))
	for _, g := range grants {
		out = append(out, string(g.Target.Type)+":"+g.Target.ID+":"+string(g.Role))
	}
	return out
}

// workspaceAccess lists every member with what they were given.
func (s *Server) workspaceAccess(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	list, err := s.Store.ListWorkspaceAccess(r.Context(), ws.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// setGrant gives a member a role on one target, or changes it.
func (s *Server) setGrant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Target grantTarget `json:"target"`
		Role   store.Role  `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	in := store.NewGrant{Type: body.Target.Type, ID: body.Target.ID, Role: body.Role}
	switch {
	case !body.Target.known():
		writeInvalidField(w, "target")
		return
	case !in.Valid():
		writeError(w, http.StatusBadRequest, "invalid_role")
		return
	}
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	member, ok := pathMember(w, r)
	if !ok {
		return
	}
	g, was, err := store.Grant{}, store.Role(""), store.ErrTargetNotFound
	if idShape.MatchString(in.ID) {
		g, was, err = s.Store.SetGrant(r.Context(), ws.ID, userID(r), member, in, requiredRole(r))
	}
	if s.workspaceRefused(w, r, err) {
		return
	}
	if was != g.Role {
		s.auditWorkspace(r, "access given", ws.ID, "memberId", member, "grantId", g.ID, "targetType", in.Type, "targetId", in.ID, "from", was, "to", g.Role)
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) removeGrant(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	member, ok := pathMember(w, r)
	if !ok {
		return
	}
	id, err := r.PathValue("grantId"), store.ErrGrantNotFound
	if idShape.MatchString(id) {
		err = s.Store.RemoveGrant(r.Context(), ws.ID, userID(r), member, id, requiredRole(r))
	}
	if s.workspaceRefused(w, r, err) {
		return
	}
	s.auditWorkspace(r, "access removed", ws.ID, "memberId", member, "grantId", id)
	w.WriteHeader(http.StatusNoContent)
}

// The three lists of who reaches a target, and why.

func (s *Server) projectAccess(w http.ResponseWriter, r *http.Request) {
	id, _ := pathID(r)
	if p, ok := s.ownedProject(w, r, id); ok {
		s.writeTargetAccess(w, r, p.ID, "", "")
	}
}

func (s *Server) serviceAccess(w http.ResponseWriter, r *http.Request) {
	if svc, ok := s.ownedService(w, r); ok {
		s.writeTargetAccess(w, r, svc.ProjectID, svc.ID, "")
	}
}

func (s *Server) deploymentAccess(w http.ResponseWriter, r *http.Request) {
	d, ok := s.ownedDeployment(w, r)
	if !ok {
		return
	}
	svc, err := s.Store.GetServiceFor(r.Context(), d.ServiceID, userID(r), requiredRole(r))
	if !s.refused(w, r, err, "deployment not found") {
		s.writeTargetAccess(w, r, svc.ProjectID, svc.ID, d.ID)
	}
}

func (s *Server) writeTargetAccess(w http.ResponseWriter, r *http.Request, projectID, serviceID, deploymentID string) {
	list, err := s.Store.ListTargetAccess(r.Context(), projectID, serviceID, deploymentID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// inviteGrants reads the grants of an invite: at most store.MaxInviteGrants,
// each on another target, and at least one for a guest, who would reach nothing
// without.
func inviteGrants(w http.ResponseWriter, role store.Role, in []inviteGrant) ([]store.NewGrant, bool) {
	out := make([]store.NewGrant, 0, len(in))
	seen := map[string]bool{}
	ok := len(in) <= store.MaxInviteGrants && (role != store.RoleGuest || len(in) > 0)
	for _, g := range in {
		ok = ok && g.Target.known() && !seen[g.Target.ID]
		seen[g.Target.ID] = true
		out = append(out, store.NewGrant{Type: g.Target.Type, ID: g.Target.ID, Role: g.Role})
	}
	if !ok {
		writeInvalidField(w, "grants")
		return nil, false
	}
	for _, g := range out {
		if !g.Valid() {
			writeError(w, http.StatusBadRequest, "invalid_role")
			return nil, false
		}
		if !idShape.MatchString(g.ID) {
			writeError(w, http.StatusNotFound, "target_not_found")
			return nil, false
		}
	}
	return out, true
}

type inviteGrant struct {
	Target grantTarget `json:"target"`
	Role   store.Role  `json:"role"`
}
