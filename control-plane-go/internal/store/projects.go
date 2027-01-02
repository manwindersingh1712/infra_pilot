package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// projectsFor reads the projects $1 can see. Who made it and when is for
// people of the workspace only.
var projectsFor = withReach("$1") + `SELECT p."id", p."name", CASE WHEN m."role" = 'guest' THEN '' ELSE p."ownerUserId" END,
	CASE WHEN m."role" <> 'guest' THEN p."createdAt" END, p."workspaceId", ` + projectRole("rp") + `, m."role"
	FROM "Project" p ` + joinMember(`p."workspaceId"`, "$1") + `
	` + onReach("rp", LevelProject, `p."id"`) + `WHERE rp."rank" IS NOT NULL `

func scanProject(row pgx.Row) (Project, error) {
	var p Project
	var created *time.Time
	err := row.Scan(&p.ID, &p.Name, &p.OwnerUserID, &created, &p.WorkspaceID, &p.Role, &p.WorkspaceRole)
	if created != nil {
		p.CreatedAt.Time = *created
	}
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
		 SELECT p."id", p."name", p."ownerUserId", p."createdAt", p."workspaceId", $5::text, $5::text FROM p`,
		cuid.New(), name, userID, workspaceID, ws.Role))
	if isForeignKeyViolation(err) { // the workspace was deleted meanwhile
		return Project{}, ErrNotFound
	}
	return p, err
}

// ListProjects returns the projects the user can see, or those of one
// workspace, newest first. Role is RoleGuest on a project in which they can
// only see a service or a deployment.
func (s *Store) ListProjects(ctx context.Context, userID, workspaceID string) ([]Project, error) {
	rows, err := s.db.Query(ctx,
		projectsFor+`AND ($2 = '' OR p."workspaceId" = $2) ORDER BY p."createdAt" DESC`, userID, workspaceID)
	return collect(rows, err, scanProject)
}

// GetProjectFor returns a project the user can see. ErrNotFound for a
// stranger, ErrRoleForbidden for a role below minRole.
func (s *Store) GetProjectFor(ctx context.Context, id, userID string, minRole Role) (Project, error) {
	p, err := scanProject(s.db.QueryRow(ctx, projectsFor+`AND p."id" = $2`, userID, id))
	if err != nil {
		return Project{}, err
	}
	if err := allow(&p.Role, minRole); err != nil {
		return Project{}, err
	}
	return p, nil
}
