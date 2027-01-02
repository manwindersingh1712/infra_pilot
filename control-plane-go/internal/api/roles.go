package api

import (
	"errors"
	"net/http"

	"infrapilot/internal/store"
)

// routeRole is the role a route needs, and where: on the workspace, project,
// service or deployment it names. A role above counts below it, never the other
// way round.
type routeRole struct {
	level store.Level
	role  store.Role
	// reveal replaces role for a request with ?reveal=true.
	reveal store.Role
	// self replaces role when the {userId} in the path is the caller.
	self store.Role
}

// accountRoute needs a signed-in user only: it is about the caller's own
// account, or the handler lists what the caller can see. Its role is
// empty, which no member has, so a handler that checks one by mistake refuses
// everybody.
var accountRoute = routeRole{}

// logsRole may read a deployment's logs. The stream uses it too: it has a
// ticket instead of a Bearer token and so is not in routeRoles; mayReadLogs asks
// for it on the deployment.
const logsRole = store.RoleViewer

// routeRoles is the authorization of the API: every private route, by pattern,
// with the lowest role that may use it. Who cannot see what it names gets 404
// from each of them, who can see it with a lower role 403. RoleGuest on a
// project means anyone who can see something in it: those handlers answer only
// what the caller's own role shows. private closes a route that is missing here,
// and TestEveryPrivateRouteHasARole fails for it.
var routeRoles = map[string]routeRole{
	"GET /workspaces":                            accountRoute, // the caller's own
	"POST /workspaces":                           accountRoute,
	"PATCH /workspaces/{id}":                     {level: store.LevelWorkspace, role: store.RoleAdmin},
	"DELETE /workspaces/{id}":                    {level: store.LevelWorkspace, role: store.RoleOwner},
	"GET /workspaces/{id}/members":               {level: store.LevelWorkspace, role: store.RoleViewer},
	"PATCH /workspaces/{id}/members/{userId}":    {level: store.LevelWorkspace, role: store.RoleAdmin}, // only an owner makes or changes an owner
	"DELETE /workspaces/{id}/members/{userId}":   {level: store.LevelWorkspace, role: store.RoleAdmin, self: store.RoleGuest},
	"GET /workspaces/{id}/invites":               {level: store.LevelWorkspace, role: store.RoleAdmin},
	"POST /workspaces/{id}/invites":              {level: store.LevelWorkspace, role: store.RoleAdmin},
	"DELETE /workspaces/{id}/invites/{inviteId}": {level: store.LevelWorkspace, role: store.RoleAdmin},
	"GET /workspaces/{id}/access":                {level: store.LevelWorkspace, role: store.RoleAdmin},
	// Only an owner changes an owner's grants.
	"PUT /workspaces/{id}/members/{userId}/grants":              {level: store.LevelWorkspace, role: store.RoleAdmin},
	"DELETE /workspaces/{id}/members/{userId}/grants/{grantId}": {level: store.LevelWorkspace, role: store.RoleAdmin},
	"POST /invites/preview":                                     accountRoute, // the token, and the caller's email
	"POST /invites/accept":                                      accountRoute,

	"POST /projects":                         {level: store.LevelWorkspace, role: store.RoleMember},
	"GET /projects":                          {level: store.LevelWorkspace, role: store.RoleGuest}, // filtered
	"GET /projects/{id}":                     {level: store.LevelProject, role: store.RoleGuest},
	"GET /projects/{id}/access":              {level: store.LevelProject, role: store.RoleAdmin},
	"GET /projects/{id}/variables":           {level: store.LevelProject, role: store.RoleViewer, reveal: store.RoleMember},
	"POST /projects/{id}/variables":          {level: store.LevelProject, role: store.RoleMember},
	"DELETE /projects/{id}/variables/{key}":  {level: store.LevelProject, role: store.RoleMember},
	"GET /projects/{id}/references":          {level: store.LevelProject, role: store.RoleGuest},
	"GET /projects/{id}/canvas":              {level: store.LevelProject, role: store.RoleGuest},
	"PUT /projects/{id}/canvas":              {level: store.LevelProject, role: store.RoleMember},
	"POST /projects/{id}/canvas/auto-layout": {level: store.LevelProject, role: store.RoleMember},

	"POST /services":                    {level: store.LevelProject, role: store.RoleMember}, // a GitHub repository also needs the workspace: see readGithubSource
	"GET /services":                     {level: store.LevelService, role: store.RoleViewer},
	"GET /services/{id}":                {level: store.LevelService, role: store.RoleViewer},
	"GET /services/{id}/access":         {level: store.LevelService, role: store.RoleAdmin},
	"PATCH /services/{id}":              {level: store.LevelService, role: store.RoleMember},
	"DELETE /services/{id}":             {level: store.LevelProject, role: store.RoleMember},
	"POST /services/{id}/deploy":        {level: store.LevelService, role: store.RoleMember},
	"GET /services/{id}/env":            {level: store.LevelService, role: store.RoleViewer, reveal: store.RoleMember},
	"POST /services/{id}/env":           {level: store.LevelService, role: store.RoleMember},
	"DELETE /services/{id}/env/{key}":   {level: store.LevelService, role: store.RoleMember},
	"GET /services/{id}/connect":        {level: store.LevelService, role: store.RoleViewer, reveal: store.RoleMember},
	"PATCH /services/{id}/settings":     {level: store.LevelService, role: store.RoleMember}, // the source needs the project: see takeUnchangedSource
	"POST /services/{id}/detect":        {level: store.LevelService, role: store.RoleMember},
	"GET /services/{id}/detect/{runId}": {level: store.LevelService, role: store.RoleViewer},
	"POST /services/{id}/convert":       {level: store.LevelService, role: store.RoleMember},
	"POST /services/{id}/position":      {level: store.LevelService, role: store.RoleMember},
	"POST /services/connections":        {level: store.LevelService, role: store.RoleMember}, // on both ends
	"DELETE /services/connections/{id}": {level: store.LevelService, role: store.RoleMember}, // on both ends

	"GET /github/status":                            {level: store.LevelWorkspace, role: store.RoleViewer}, // the links that connect: see githubStatus
	"POST /github/installations":                    {level: store.LevelWorkspace, role: connectRole},      // in the workspace the state names
	"DELETE /github/installations/{installationId}": {level: store.LevelWorkspace, role: connectRole},
	"GET /github/repos":                             {level: store.LevelWorkspace, role: store.RoleMember},
	"GET /github/repos/{repoId}/branches":           {level: store.LevelWorkspace, role: store.RoleMember},
	"POST /github/signin/start":                     accountRoute,
	"POST /github/signin":                           accountRoute,
	"DELETE /github/signin":                         accountRoute,

	"GET /deployments":                          {level: store.LevelDeployment, role: store.RoleViewer}, // filtered
	"GET /deployments/{id}":                     {level: store.LevelDeployment, role: store.RoleViewer},
	"GET /deployments/{id}/access":              {level: store.LevelDeployment, role: store.RoleAdmin},
	"GET /logs/deployments/{id}":                {level: store.LevelDeployment, role: logsRole},
	"POST /logs/deployments/{id}/stream-ticket": {level: store.LevelDeployment, role: logsRole},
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
// 403 role_forbidden for what they can see with a role that is too low.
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
