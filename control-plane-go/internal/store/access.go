package store

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrRoleForbidden: the user can see the target, but their role there is too
// low. A user who cannot see it gets ErrNotFound instead.
var ErrRoleForbidden = errors.New("role forbidden")

// Role is a role in a workspace, or on a project, service or deployment, each
// one including those below it.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
	// RoleGuest is in the workspace and reaches nothing in it but their grants.
	// On a project or a service it is somebody who can only see something
	// inside it: they may know that it exists, and no more.
	RoleGuest Role = "guest"
)

// roles is every role, the lowest first.
var roles = []Role{RoleGuest, RoleViewer, RoleMember, RoleAdmin, RoleOwner}

// Valid reports one of the five roles. A guest is one: use AtLeast to decide
// what a role may do.
func (r Role) Valid() bool { return slices.Contains(roles, r) }

// AtLeast reports whether r includes minRole. An unknown role includes
// nothing, and nothing includes an unknown minRole.
func (r Role) AtLeast(minRole Role) bool {
	return r.Valid() && minRole.Valid() && slices.Index(roles, r) >= slices.Index(roles, minRole)
}

// rolesFrom is the SQL list of minRole and the roles above it, which match
// nothing when minRole is unknown.
func rolesFrom(minRole Role) string {
	list := []string{"NULL"}
	for _, r := range roles {
		if r.AtLeast(minRole) {
			list = append(list, "'"+string(r)+"'")
		}
	}
	return "(" + strings.Join(list, ", ") + ")"
}

// Level is where a role is needed.
type Level string

const (
	LevelWorkspace  Level = "workspace"
	LevelProject    Level = "project"
	LevelService    Level = "service"
	LevelDeployment Level = "deployment"
)

// joinMember reaches a workspace: through the membership m, a row with the
// user's role in it.
func joinMember(workspaceID, user string) string {
	return `JOIN "WorkspaceMember" m ON m."workspaceId" = ` + workspaceID + ` AND m."userId" = ` + user
}

// access is the access rule below the workspace, the only one. Each row gives
// the user a role on one project, service or deployment and on everything that
// belongs to it: a workspace role on each of its projects, and the grants. The
// effective role is the highest one that applies. A guest's membership gives
// nothing. Grants end with the membership (a foreign key), so they need no
// check of it. Whether a service is deleted is for the query that reads it.
func access(user string) string {
	return `(SELECT p."id" AS "projectId", NULL::text AS "serviceId", NULL::text AS "deploymentId", m."role", NULL::text AS "grantId"
		 FROM "Project" p ` + joinMember(`p."workspaceId"`, user) + ` WHERE m."role" <> 'guest'
		UNION ALL
		 SELECT g."projectId", g."serviceId", g."deploymentId", g."role", g."id" FROM "AccessGrant" g WHERE g."userId" = ` + user + `)`
}

// inside is what a grant shows of the targets above its own: that the service
// of a deployment, and the project of both, exist.
func inside(user string) string {
	return `(SELECT s."projectId", s."id" AS "serviceId" FROM "AccessGrant" g JOIN "Service" s ON s."id" = g."serviceId"
		 WHERE g."userId" = ` + user + ` AND s."deletedAt" IS NULL
		UNION ALL
		 SELECT s."projectId", s."id" FROM "AccessGrant" g JOIN "Deployment" d ON d."id" = g."deploymentId" JOIN "Service" s ON s."id" = d."serviceId"
		 WHERE g."userId" = ` + user + ` AND s."deletedAt" IS NULL)`
}

// withReach starts a query that needs the user's roles. It reads access and
// inside once into reach: the highest role on each target they name, as a rank
// (the place in roles, from 1). The query joins the targets it reads with
// onReach, so a list costs one join and not one look at the grants per row.
func withReach(user string) string {
	return `WITH reach AS MATERIALIZED (SELECT x."level", x."target", max(array_position(` + roleArray + `, x."role")) AS "rank" FROM (
		 SELECT CASE WHEN acc."projectId" IS NOT NULL THEN 'project' WHEN acc."serviceId" IS NOT NULL THEN 'service' ELSE 'deployment' END AS "level",
		   COALESCE(acc."projectId", acc."serviceId", acc."deploymentId") AS "target", acc."role" FROM ` + access(user) + ` acc
		UNION ALL
		 SELECT v."level", v."target", 'guest' FROM ` + inside(user) + ` ins
		 CROSS JOIN LATERAL (VALUES ('project', ins."projectId"), ('service', ins."serviceId")) v("level", "target")
		) x GROUP BY x."level", x."target") `
}

// roleArray is roles in SQL.
var roleArray = func() string {
	list := make([]string, len(roles))
	for i, r := range roles {
		list[i] = "'" + string(r) + "'"
	}
	return `ARRAY[` + strings.Join(list, ", ") + `]`
}()

// onReach joins the user's row of reach for one target, a column, as alias.
func onReach(alias string, level Level, target string) string {
	return ` LEFT JOIN reach ` + alias + ` ON ` + alias + `."level" = '` + string(level) + `' AND ` + alias + `."target" = ` + target + ` `
}

// projectRole is the user's role on a project, in SQL: RoleGuest when they can
// only see something inside it, NULL when they cannot see it. The arguments,
// here and below, are aliases of onReach.
func projectRole(project string) string { return roleOf(project + `."rank"`) }

// serviceRole is projectRole for a service; the caller checks "deletedAt".
func serviceRole(project, service string) string {
	return roleOf(`GREATEST(` + passedDown(project) + `, ` + service + `."rank")`)
}

// deploymentRole is projectRole for a deployment; the caller checks the
// service's "deletedAt".
func deploymentRole(project, service, deployment string) string {
	return roleOf(`GREATEST(` + passedDown(project) + `, ` + passedDown(service) + `, ` + deployment + `."rank")`)
}

// passedDown is the rank that what is inside a target takes from it: none from
// RoleGuest, the lowest, which only says that the target exists.
func passedDown(alias string) string { return `NULLIF(` + alias + `."rank", 1)` }

func roleOf(rank string) string { return `(` + roleArray + `)[` + rank + `]` }

// projectsOf is the subquery of the ids of the projects on which the user's
// role is at least minRole. It is the same rule as projectRole, read from the
// user's side, so a list does not ask for every row of the table.
func projectsOf(user string, minRole Role) string {
	return `(SELECT acc."projectId" FROM ` + access(user) + ` acc WHERE acc."projectId" IS NOT NULL AND acc."role" IN ` + rolesFrom(minRole) + `)`
}

// servicesOf is projectsOf for services, deleted ones included.
func servicesOf(user string, minRole Role) string {
	return `(SELECT s."id" FROM "Service" s WHERE s."projectId" IN ` + projectsOf(user, minRole) + `
		UNION ALL SELECT acc."serviceId" FROM ` + access(user) + ` acc WHERE acc."serviceId" IS NOT NULL AND acc."role" IN ` + rolesFrom(minRole) + `)`
}

// allow turns the role a query read into nil, ErrNotFound or ErrRoleForbidden.
func allow(role *Role, minRole Role) error {
	switch {
	case role == nil:
		return ErrNotFound
	case !role.AtLeast(minRole):
		return ErrRoleForbidden
	}
	return nil
}

// prefixed scans a row that starts with extra columns, the rest with scan.
type prefixed struct {
	pgx.Row
	first []any
}

func (r *prefixed) Scan(dest ...any) error { return r.Row.Scan(slices.Concat(r.first, dest)...) }

// scanFor reads one row whose first column is a role and checks the role. On
// an error the value is empty, so nothing can be used by mistake.
func scanFor[T any](row pgx.Row, minRole Role, scan func(pgx.Row) (T, error)) (T, error) {
	var zero T
	var role *Role
	v, err := scan(&prefixed{row, []any{&role}})
	if err != nil {
		return zero, err
	}
	if err := allow(role, minRole); err != nil {
		return zero, err
	}
	return v, nil
}

// PersonalWorkspaceID is the id of the workspace made with the user.
func PersonalWorkspaceID(userID string) string { return "ws_" + userID }

// LockWorkspace locks the workspace's row until the transaction ends and then
// reads the user's role. Every change to members, grants, invites and installations
// goes through it, so two of them never decide from the same old state. Only
// inside InTx. ErrNotFound: no such workspace, or a stranger.
func (s *Store) LockWorkspace(ctx context.Context, workspaceID, userID string, minRole Role) (Workspace, error) {
	if err := s.db.QueryRow(ctx, `SELECT "id" FROM "Workspace" WHERE "id" = $1 FOR UPDATE`, workspaceID).Scan(&workspaceID); err != nil {
		return Workspace{}, noRows(err)
	}
	return s.WorkspaceFor(ctx, workspaceID, userID, minRole) // a new snapshot, after the lock
}
