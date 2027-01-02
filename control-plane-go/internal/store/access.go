package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// ErrRoleForbidden: the user is a member of the workspace, but their role is
// too low. A user who is no member gets ErrNotFound instead.
var ErrRoleForbidden = errors.New("role forbidden")

// Role is a member's role in a workspace, each one including those below it.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
)

func (r Role) rank() int {
	switch r {
	case RoleOwner:
		return 4
	case RoleAdmin:
		return 3
	case RoleMember:
		return 2
	case RoleViewer:
		return 1
	}
	return 0
}

// Valid reports one of the four roles.
func (r Role) Valid() bool { return r.rank() > 0 }

// AtLeast reports whether r includes minRole. An unknown role includes
// nothing, and nothing includes an unknown minRole.
func (r Role) AtLeast(minRole Role) bool {
	return r.Valid() && minRole.Valid() && r.rank() >= minRole.rank()
}

// joinMember is the access rule, the only one: a user reaches what belongs to
// a workspace through their membership m, a row with their role.
func joinMember(workspaceID, user string) string {
	return `JOIN "WorkspaceMember" m ON m."workspaceId" = ` + workspaceID + ` AND m."userId" = ` + user
}

// memberOf applies it to projects p. Everything below a project (services,
// deployments, variables, detect runs, connections) is reached through it.
func memberOf(user string) string {
	return `FROM "Project" p ` + joinMember(`p."workspaceId"`, user)
}

// projectsOf is the subquery of the ids of every project the user can see.
func projectsOf(user string) string { return `(SELECT p."id" ` + memberOf(user) + `)` }

// roleOn is the subquery of the user's role on the project, NULL for a
// stranger. projectID and user are SQL expressions or placeholders.
func roleOn(projectID, user string) string {
	return `(SELECT m."role" ` + memberOf(user) + ` WHERE p."id" = ` + projectID + `)`
}

// allow turns what roleOn read into nil, ErrNotFound or ErrRoleForbidden.
func allow(role *Role, minRole Role) error {
	switch {
	case role == nil:
		return ErrNotFound
	case !role.AtLeast(minRole):
		return ErrRoleForbidden
	}
	return nil
}

// withRole scans a row that starts with a roleOn column, the rest with scan.
type withRole struct {
	pgx.Row
	role *Role
}

func (r *withRole) Scan(dest ...any) error { return r.Row.Scan(append([]any{&r.role}, dest...)...) }

// scanFor reads one row whose first column is roleOn and checks the role. On
// an error the value is empty, so nothing can be used by mistake.
func scanFor[T any](row pgx.Row, minRole Role, scan func(pgx.Row) (T, error)) (T, error) {
	var zero T
	r := &withRole{Row: row}
	v, err := scan(r)
	if err != nil {
		return zero, err
	}
	if err := allow(r.role, minRole); err != nil {
		return zero, err
	}
	return v, nil
}

// PersonalWorkspaceID is the id of the workspace made with the user.
func PersonalWorkspaceID(userID string) string { return "ws_" + userID }

// LockWorkspace locks the workspace's row until the transaction ends and then
// reads the user's role. Every change to members, invites and installations
// goes through it, so two of them never decide from the same old state. Only
// inside InTx. ErrNotFound: no such workspace, or a stranger.
func (s *Store) LockWorkspace(ctx context.Context, workspaceID, userID string, minRole Role) (Workspace, error) {
	if err := s.db.QueryRow(ctx, `SELECT "id" FROM "Workspace" WHERE "id" = $1 FOR UPDATE`, workspaceID).Scan(&workspaceID); err != nil {
		return Workspace{}, noRows(err)
	}
	return s.WorkspaceFor(ctx, workspaceID, userID, minRole) // a new snapshot, after the lock
}
