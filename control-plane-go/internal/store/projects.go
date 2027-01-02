package store

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// projectCols are read with memberOf, as the user it names.
const projectCols = `p."id", p."name", p."ownerUserId", p."createdAt", p."workspaceId", m."role"`

func scanProject(row pgx.Row) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Name, &p.OwnerUserID, &p.CreatedAt.Time, &p.WorkspaceID, &p.Role)
	return p, noRows(err)
}

// CreateProject makes a project in the workspace, if the user's role there is
// at least minRole at that moment. ErrNotFound: no such workspace, or a
// stranger.
func (s *Store) CreateProject(ctx context.Context, name, userID, workspaceID string, minRole Role) (Project, error) {
	ws, err := s.WorkspaceFor(ctx, workspaceID, userID, minRole)
	if err != nil {
		return Project{}, err
	}
	p, err := scanProject(s.db.QueryRow(ctx,
		`WITH p AS (INSERT INTO "Project" ("id", "name", "ownerUserId", "workspaceId") VALUES ($1, $2, $3, $4) RETURNING *)
		 SELECT p."id", p."name", p."ownerUserId", p."createdAt", p."workspaceId", $5::text FROM p`,
		cuid.New(), name, userID, workspaceID, ws.Role))
	if isForeignKeyViolation(err) { // the workspace was deleted meanwhile
		return Project{}, ErrNotFound
	}
	return p, err
}

// ListProjects returns the projects of every workspace the user is a member
// of, or of one workspace, newest first.
func (s *Store) ListProjects(ctx context.Context, userID, workspaceID string) ([]Project, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+projectCols+` `+memberOf("$1")+`
		 WHERE $2 = '' OR p."workspaceId" = $2 ORDER BY p."createdAt" DESC`, userID, workspaceID)
	return collect(rows, err, scanProject)
}

// GetProjectFor returns a project of one of the user's workspaces. ErrNotFound
// for a stranger, ErrRoleForbidden for a role below minRole.
func (s *Store) GetProjectFor(ctx context.Context, id, userID string, minRole Role) (Project, error) {
	p, err := scanProject(s.db.QueryRow(ctx, `SELECT `+projectCols+` `+memberOf("$2")+` WHERE p."id" = $1`, id, userID))
	if err != nil {
		return Project{}, err
	}
	if err := allow(&p.Role, minRole); err != nil {
		return Project{}, err
	}
	return p, nil
}
