package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"infrapilot/internal/store"
)

const (
	workspaceEvery = 6 * time.Second // POST /workspaces: 10/min per user
	workspaceBurst = 10
	// POST …/invites per user, a little above the exact store.MaxInvitesPerHour,
	// which forgets the invites of a deleted workspace.
	makeInviteEvery = 3 * time.Minute
	makeInviteBurst = 25
	inviteBurst     = 10 // the two invite routes together, 10/min per address
)

// workspaceOr404 returns the workspace id names when the caller's role there
// allows the route, or answers 404 or 403. A nil id is the caller's personal
// workspace.
func (s *Server) workspaceOr404(w http.ResponseWriter, r *http.Request, id *string) (store.Workspace, bool) {
	uid := userID(r)
	wsID := store.PersonalWorkspaceID(uid)
	if id != nil {
		if wsID = *id; !idShape.MatchString(wsID) {
			writeError(w, http.StatusNotFound, "workspace_not_found")
			return store.Workspace{}, false
		}
	}
	ws, err := s.Store.WorkspaceFor(r.Context(), wsID, uid, requiredRole(r))
	if id == nil && errors.Is(err, store.ErrNotFound) {
		// A validly signed token for a user that no longer exists.
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return ws, false
	}
	return ws, !s.refused(w, r, err, "workspace_not_found")
}

// pathWorkspace is workspaceOr404 for the path's {id}.
func (s *Server) pathWorkspace(w http.ResponseWriter, r *http.Request) (store.Workspace, bool) {
	id, _ := pathID(r)
	return s.workspaceOr404(w, r, &id)
}

// workspaceRefused answers the error of a change to a workspace. Every change
// checks the role again under the workspace's lock.
func (s *Server) workspaceRefused(w http.ResponseWriter, r *http.Request, err error) bool {
	var rate *store.InviteRateError
	conflict := ""
	switch {
	case errors.As(err, &rate):
		writeRetryAfter(w, rate.RetryAfter)
		return true
	case errors.Is(err, store.ErrMemberNotFound):
		writeError(w, http.StatusNotFound, "member_not_found")
		return true
	case errors.Is(err, store.ErrTargetNotFound):
		writeError(w, http.StatusNotFound, "target_not_found")
		return true
	case errors.Is(err, store.ErrGrantNotFound):
		writeError(w, http.StatusNotFound, "grant_not_found")
		return true
	case errors.Is(err, store.ErrInviteNotFound):
		writeError(w, http.StatusNotFound, "invite_not_found")
		return true
	case errors.Is(err, store.ErrInviteOtherEmail):
		writeError(w, http.StatusForbidden, "invite_other_email")
		return true
	case errors.Is(err, store.ErrLastOwner):
		conflict = "last_owner"
	case errors.Is(err, store.ErrPersonalWorkspace):
		conflict = "personal_workspace"
	case errors.Is(err, store.ErrWorkspaceNotEmpty):
		conflict = "workspace_not_empty"
	case errors.Is(err, store.ErrAlreadyMember):
		conflict = "already_member"
	case errors.Is(err, store.ErrGrantLimit):
		conflict = "grant_limit"
	case errors.Is(err, store.ErrInviteLimit):
		conflict = "invite_limit"
	default:
		return s.refused(w, r, err, "workspace_not_found")
	}
	writeError(w, http.StatusConflict, conflict)
	return true
}

func (s *Server) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListWorkspaces(r.Context(), userID(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// workspaceName reads {name}, with a project name's rules.
func workspaceName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return "", false
	}
	name, ok := cleanName(body.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request")
	}
	return name, ok
}

func (s *Server) createWorkspace(w http.ResponseWriter, r *http.Request) {
	name, ok := workspaceName(w, r)
	if !ok {
		return
	}
	ws, err := s.Store.CreateWorkspace(r.Context(), userID(r), name)
	if errors.Is(err, store.ErrNoSuchUser) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.auditWorkspace(r, "workspace created", ws.ID)
	writeJSON(w, http.StatusOK, ws)
}

// auditWorkspace writes an audit line. Never an email or a token.
func (s *Server) auditWorkspace(r *http.Request, msg, workspaceID string, args ...any) {
	s.Log.Info(msg, append([]any{"workspaceId", workspaceID, "userId", userID(r), "requestId", requestID(r)}, args...)...)
}

func (s *Server) renameWorkspace(w http.ResponseWriter, r *http.Request) {
	name, ok := workspaceName(w, r)
	if !ok {
		return
	}
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	ws, err := s.Store.RenameWorkspace(r.Context(), ws.ID, userID(r), name, requiredRole(r))
	if s.workspaceRefused(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

func (s *Server) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	if s.workspaceRefused(w, r, s.Store.DeleteWorkspace(r.Context(), ws.ID, userID(r), requiredRole(r))) {
		return
	}
	s.auditWorkspace(r, "workspace deleted", ws.ID)
	w.WriteHeader(http.StatusNoContent)
}

// memberAnswer marks the caller's own row.
type memberAnswer struct {
	store.WorkspaceMember
	You bool `json:"you"`
}

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	list, err := s.Store.ListMembers(r.Context(), ws.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]memberAnswer, 0, len(list))
	for _, m := range list {
		out = append(out, memberAnswer{m, m.UserID == userID(r)})
	}
	writeJSON(w, http.StatusOK, out)
}

// pathMember is the path's {userId}, or 404 when it cannot be a user's id.
func pathMember(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("userId")
	ok := idShape.MatchString(id)
	if !ok {
		writeError(w, http.StatusNotFound, "member_not_found")
	}
	return id, ok
}

func (s *Server) setMemberRole(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role store.Role `json:"role"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if !body.Role.Valid() {
		writeError(w, http.StatusBadRequest, "invalid_role")
		return
	}
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	target, ok := pathMember(w, r)
	if !ok {
		return
	}
	m, was, err := s.Store.SetMemberRole(r.Context(), ws.ID, userID(r), target, body.Role, requiredRole(r))
	if s.workspaceRefused(w, r, err) {
		return
	}
	if was != m.Role {
		s.auditWorkspace(r, "workspace role changed", ws.ID, "memberId", target, "from", was, "to", m.Role)
	}
	writeJSON(w, http.StatusOK, memberAnswer{m, target == userID(r)})
}

// removeMember removes a member, or lets the caller leave.
func (s *Server) removeMember(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	target, ok := pathMember(w, r)
	if !ok {
		return
	}
	if s.workspaceRefused(w, r, s.Store.RemoveMember(r.Context(), ws.ID, userID(r), target, requiredRole(r))) {
		return
	}
	s.auditWorkspace(r, "workspace member removed", ws.ID, "memberId", target)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listInvites(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	list, err := s.Store.ListInvites(r.Context(), ws.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// inviteTokenLen is 32 random bytes in unpadded base64url.
const inviteTokenLen = 43

func inviteHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// createInvite answers the invite with its token, this once: only the token's
// hash is stored. The link is the UI's page with the token in the fragment,
// which reaches no server and no log.
func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email  string        `json:"email"`
		Role   store.Role    `json:"role"`
		Grants []inviteGrant `json:"grants"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if !validEmail(body.Email) {
		writeInvalidField(w, "email")
		return
	}
	if !body.Role.Valid() || body.Role == store.RoleOwner {
		writeError(w, http.StatusBadRequest, "invalid_role")
		return
	}
	grants, ok := inviteGrants(w, body.Role, body.Grants)
	if !ok {
		return
	}
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	buf := make([]byte, 32)
	_, _ = rand.Read(buf) // never fails (crypto/rand)
	token := base64.RawURLEncoding.EncodeToString(buf)
	inv, err := s.Store.CreateInvite(r.Context(), ws.ID, userID(r), body.Email, body.Role, inviteHash(token), requiredRole(r), grants...)
	if s.workspaceRefused(w, r, err) {
		return
	}
	s.auditWorkspace(r, "workspace invite made", ws.ID, "inviteId", inv.ID, "role", inv.Role, "grants", auditGrants(inv.Grants))
	writeJSON(w, http.StatusOK, struct {
		store.WorkspaceInvite
		Token string `json:"token"`
	}{inv, token})
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.pathWorkspace(w, r)
	if !ok {
		return
	}
	id := r.PathValue("inviteId")
	err := store.ErrInviteNotFound
	if idShape.MatchString(id) {
		err = s.Store.RevokeInvite(r.Context(), ws.ID, userID(r), id, requiredRole(r))
	}
	if s.workspaceRefused(w, r, err) {
		return
	}
	s.auditWorkspace(r, "workspace invite revoked", ws.ID, "inviteId", id)
	w.WriteHeader(http.StatusNoContent)
}

// inviteTokenHash reads {token}. A malformed one answers like an unknown one.
func inviteTokenHash(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return "", false
	}
	if len(body.Token) != inviteTokenLen {
		writeError(w, http.StatusNotFound, "invite_not_found")
		return "", false
	}
	return inviteHash(body.Token), true
}

func (s *Server) previewInvite(w http.ResponseWriter, r *http.Request) {
	hash, ok := inviteTokenHash(w, r)
	if !ok {
		return
	}
	p, err := s.Store.PreviewInvite(r.Context(), userID(r), hash)
	if s.workspaceRefused(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	hash, ok := inviteTokenHash(w, r)
	if !ok {
		return
	}
	ws, grants, err := s.Store.AcceptInvite(r.Context(), userID(r), hash)
	if s.workspaceRefused(w, r, err) {
		return
	}
	s.auditWorkspace(r, "workspace invite accepted", ws.ID, "role", ws.Role, "grants", auditGrants(grants))
	writeJSON(w, http.StatusOK, ws)
}
