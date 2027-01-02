package api

import (
	"errors"
	"net/http"

	"infrapilot/internal/store"
)

// routeRole is the role a route needs in the workspace of what it names.
type routeRole struct {
	role store.Role
	// reveal replaces role for a request with ?reveal=true.
	reveal store.Role
	// self replaces role when the {userId} in the path is the caller.
	self store.Role
}

// accountRoute needs a signed-in user only: it is about the caller's own
// account, or the handler lists what the caller is a member of. Its role is
// empty, which no member has, so a handler that checks one by mistake refuses
// everybody.
var accountRoute = routeRole{}

// logsRole may read a deployment's logs. The stream uses it too: it has a
// ticket instead of a Bearer token and so is not in routeRoles.
const logsRole = store.RoleViewer

// routeRoles is the authorization of the API: every private route, by pattern,
// with the lowest role that may use it. A stranger to the workspace gets 404
// from each of them. private closes a route that is missing here, and
// TestEveryPrivateRouteHasARole fails for it.
var routeRoles = map[string]routeRole{
	"GET /workspaces":                            accountRoute, // the caller's own
	"POST /workspaces":                           accountRoute,
	"PATCH /workspaces/{id}":                     {role: store.RoleAdmin},
	"DELETE /workspaces/{id}":                    {role: store.RoleOwner},
	"GET /workspaces/{id}/members":               {role: store.RoleViewer},
	"PATCH /workspaces/{id}/members/{userId}":    {role: store.RoleAdmin}, // only an owner makes or changes an owner
	"DELETE /workspaces/{id}/members/{userId}":   {role: store.RoleAdmin, self: store.RoleViewer},
	"GET /workspaces/{id}/invites":               {role: store.RoleAdmin},
	"POST /workspaces/{id}/invites":              {role: store.RoleAdmin},
	"DELETE /workspaces/{id}/invites/{inviteId}": {role: store.RoleAdmin},
	"POST /invites/preview":                      accountRoute, // the token, and the caller's email
	"POST /invites/accept":                       accountRoute,

	"POST /projects":                         {role: store.RoleMember},
	"GET /projects":                          {role: store.RoleViewer},
	"GET /projects/{id}":                     {role: store.RoleViewer},
	"GET /projects/{id}/variables":           {role: store.RoleViewer, reveal: store.RoleMember},
	"POST /projects/{id}/variables":          {role: store.RoleMember},
	"DELETE /projects/{id}/variables/{key}":  {role: store.RoleMember},
	"GET /projects/{id}/references":          {role: store.RoleViewer},
	"GET /projects/{id}/canvas":              {role: store.RoleViewer},
	"PUT /projects/{id}/canvas":              {role: store.RoleMember},
	"POST /projects/{id}/canvas/auto-layout": {role: store.RoleMember},

	"POST /services":                    {role: store.RoleMember},
	"GET /services":                     {role: store.RoleViewer},
	"GET /services/{id}":                {role: store.RoleViewer},
	"PATCH /services/{id}":              {role: store.RoleMember},
	"DELETE /services/{id}":             {role: store.RoleMember},
	"POST /services/{id}/deploy":        {role: store.RoleMember},
	"GET /services/{id}/env":            {role: store.RoleViewer, reveal: store.RoleMember},
	"POST /services/{id}/env":           {role: store.RoleMember},
	"DELETE /services/{id}/env/{key}":   {role: store.RoleMember},
	"GET /services/{id}/connect":        {role: store.RoleViewer, reveal: store.RoleMember},
	"PATCH /services/{id}/settings":     {role: store.RoleMember},
	"POST /services/{id}/detect":        {role: store.RoleMember},
	"GET /services/{id}/detect/{runId}": {role: store.RoleViewer},
	"POST /services/{id}/convert":       {role: store.RoleMember},
	"POST /services/{id}/position":      {role: store.RoleMember},
	"POST /services/connections":        {role: store.RoleMember},
	"DELETE /services/connections/{id}": {role: store.RoleMember},

	"GET /github/status":                            {role: store.RoleViewer}, // the links that connect: see githubStatus
	"POST /github/installations":                    {role: connectRole},      // in the workspace the state names
	"DELETE /github/installations/{installationId}": {role: connectRole},
	"GET /github/repos":                             {role: store.RoleMember},
	"GET /github/repos/{repoId}/branches":           {role: store.RoleMember},
	"POST /github/signin/start":                     accountRoute,
	"POST /github/signin":                           accountRoute,
	"DELETE /github/signin":                         accountRoute,

	"GET /deployments":                          {role: store.RoleViewer},
	"GET /logs/deployments/{id}":                {role: logsRole},
	"POST /logs/deployments/{id}/stream-ticket": {role: logsRole},
	"GET /logs/health":                          accountRoute, // the caller's own streams
}

// wantsReveal is the one reading of ?reveal, for the role and for the handler.
func wantsReveal(r *http.Request) bool { return r.URL.Query().Get("reveal") == "true" }

// requiredRole is the role the matched route needs for this request.
func requiredRole(r *http.Request) store.Role {
	rr := routeRoles[r.Pattern]
	switch {
	case rr.reveal != "" && wantsReveal(r):
		return rr.reveal
	case rr.self != "" && r.PathValue("userId") == userID(r):
		return rr.self
	}
	return rr.role
}

// refused answers the error of a store call that checks access, and reports
// whether there was one: 404 with notFound for what the caller may not know of,
// 403 role_forbidden for a member whose role is too low.
func (s *Server) refused(w http.ResponseWriter, r *http.Request, err error, notFound string) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, notFound)
	case errors.Is(err, store.ErrRoleForbidden):
		writeError(w, http.StatusForbidden, "role_forbidden")
	default:
		s.internalError(w, r, err)
	}
	return true
}
