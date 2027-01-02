package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

var (
	// ErrTargetNotFound: a grant's target is missing, deleted or of another
	// workspace.
	ErrTargetNotFound = errors.New("grant target not found")
	// ErrGrantNotFound: the member has no such grant.
	ErrGrantNotFound = errors.New("grant not found")
	// ErrGrantLimit: the member has MaxGrants grants.
	ErrGrantLimit = errors.New("too many grants")
)

const (
	MaxGrants       = 200 // per member, those of deleted services not counted
	MaxInviteGrants = 20
)

// NewGrant is a grant to make: a role on one project, service or deployment.
type NewGrant struct {
	Type Level  `json:"type"`
	ID   string `json:"id"`
	Role Role   `json:"role"`
}

// Valid reports a target type and a role it can have: a deployment is only
// ever viewed.
func (g NewGrant) Valid() bool {
	switch g.Type {
	case LevelProject, LevelService:
		return g.Role == RoleViewer || g.Role == RoleMember
	case LevelDeployment:
		return g.Role == RoleViewer
	}
	return false
}

// GrantTarget names a target and what it belongs to. The name of a deployment
// is its commit's title, or else its revision.
type GrantTarget struct {
	Type        Level   `json:"type"`
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	ProjectID   string  `json:"projectId"`
	ProjectName string  `json:"projectName"`
	ServiceID   *string `json:"serviceId"` // null for a project
	ServiceName *string `json:"serviceName"`
}

// Grant is a grant, or one that an invite will make (no ID).
type Grant struct {
	ID     string      `json:"id,omitempty"`
	Target GrantTarget `json:"target"`
	Role   Role        `json:"role"`
}

// MemberAccess is a member with everything they were given.
type MemberAccess struct {
	UserID string  `json:"userId"`
	Email  string  `json:"email"`
	Name   *string `json:"name"`
	Role   Role    `json:"role"` // in the workspace
	Grants []Grant `json:"grants"`
}

// AccessVia is one reason why somebody reaches a target.
type AccessVia struct {
	From    Level   `json:"from"`
	Role    Role    `json:"role"`
	GrantID *string `json:"grantId"` // null for the workspace role
}

// TargetAccess is somebody who reaches a target, with their highest role there.
type TargetAccess struct {
	UserID string      `json:"userId"`
	Email  string      `json:"email"`
	Name   *string     `json:"name"`
	Role   Role        `json:"role"`
	Via    []AccessVia `json:"via"`
}

// grantTarget is the LATERAL subquery that finds a live target of the
// workspace: one row with targetDest's columns, or none. The arguments are SQL
// expressions, not under the alias p, s or d.
func grantTarget(workspaceID, typ, id string) string {
	return `(SELECT 'project' AS "type", p."id", p."name", p."id" AS "projectId", p."name" AS "projectName", NULL::text AS "serviceId", NULL::text AS "serviceName"
		 FROM "Project" p WHERE ` + typ + ` = 'project' AND p."id" = ` + id + ` AND p."workspaceId" = ` + workspaceID + `
		UNION ALL
		 SELECT 'service', s."id", s."name", p."id", p."name", s."id", s."name"
		 FROM "Service" s JOIN "Project" p ON p."id" = s."projectId"
		 WHERE ` + typ + ` = 'service' AND s."id" = ` + id + ` AND s."deletedAt" IS NULL AND p."workspaceId" = ` + workspaceID + `
		UNION ALL
		 SELECT 'deployment', d."id", COALESCE(d."commitMessage", d."builtCommitSha", d."commitSha"), p."id", p."name", s."id", s."name"
		 FROM "Deployment" d JOIN "Service" s ON s."id" = d."serviceId" JOIN "Project" p ON p."id" = s."projectId"
		 WHERE ` + typ + ` = 'deployment' AND d."id" = ` + id + ` AND s."deletedAt" IS NULL AND p."workspaceId" = ` + workspaceID + `)`
}

const targetCols = `t."type", t."id", t."name", t."projectId", t."projectName", t."serviceId", t."serviceName"`

func targetDest(t *GrantTarget) []any {
	return []any{&t.Type, &t.ID, &t.Name, &t.ProjectID, &t.ProjectName, &t.ServiceID, &t.ServiceName}
}

// liveGrants reads the grants g of workspace $1 whose target still exists.
var liveGrants = ` FROM "AccessGrant" g CROSS JOIN LATERAL ` + grantTarget(`g."workspaceId"`,
	`CASE WHEN g."projectId" IS NOT NULL THEN 'project' WHEN g."serviceId" IS NOT NULL THEN 'service' ELSE 'deployment' END`,
	`COALESCE(g."projectId", g."serviceId", g."deploymentId")`) + ` t WHERE g."workspaceId" = $1 `

// grantee reads the member whose grants an actor is about to change, with the
// workspace locked. Only an owner touches an owner.
func (s *Store) grantee(ctx context.Context, w Workspace, memberID string) error {
	m, err := scanMember(s.db.QueryRow(ctx, memberSelect+`AND m."userId" = $2`, w.ID, memberID))
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrMemberNotFound
	case err == nil && m.Role == RoleOwner && w.Role != RoleOwner:
		return ErrRoleForbidden
	}
	return err
}

// putGrant makes the grant, or changes the role of the one the member has on
// the same target, with the workspace locked. was is the role it had, "" for a
// new one.
func (s *Store) putGrant(ctx context.Context, workspaceID, memberID, byID string, in NewGrant) (g Grant, was Role, err error) {
	if !in.Valid() {
		return Grant{}, "", errors.New("put grant: invalid type or role")
	}
	column := map[Level]string{LevelProject: `"projectId"`, LevelService: `"serviceId"`, LevelDeployment: `"deploymentId"`}[in.Type]
	g.Role = in.Role
	err = s.db.QueryRow(ctx, `SELECT `+targetCols+` FROM `+grantTarget("$1", "$2::text", "$3")+` t`, workspaceID, in.Type, in.ID).Scan(targetDest(&g.Target)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, "", ErrTargetNotFound
	}
	if err != nil {
		return Grant{}, "", err
	}
	err = s.db.QueryRow(ctx, `SELECT "role" FROM "AccessGrant" WHERE "userId" = $1 AND `+column+` = $2`, memberID, in.ID).Scan(&was)
	if errors.Is(err, pgx.ErrNoRows) {
		var n int
		if err := s.db.QueryRow(ctx, `SELECT count(*)::int`+liveGrants+`AND g."userId" = $2`, workspaceID, memberID).Scan(&n); err != nil {
			return Grant{}, "", err
		}
		if n >= MaxGrants {
			return Grant{}, "", ErrGrantLimit
		}
	} else if err != nil {
		return Grant{}, "", err
	}
	err = s.db.QueryRow(ctx, `INSERT INTO "AccessGrant" ("id", "workspaceId", "userId", `+column+`, "role", "grantedByUserId") VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (`+column+`, "userId") WHERE `+column+` IS NOT NULL
		DO UPDATE SET "role" = EXCLUDED."role", "grantedByUserId" = EXCLUDED."grantedByUserId" RETURNING "id"`,
		cuid.New(), workspaceID, memberID, in.ID, in.Role, byID).Scan(&g.ID)
	if isForeignKeyViolation(err) { // the target was erased meanwhile
		err = ErrTargetNotFound
	}
	return g, was, err
}

// SetGrant gives a member a role on a target of the workspace, or changes it.
// was is the role they had there, "" for a new grant.
func (s *Store) SetGrant(ctx context.Context, workspaceID, actorID, memberID string, in NewGrant, minRole Role) (g Grant, was Role, err error) {
	err = s.inWorkspace(ctx, workspaceID, actorID, minRole, func(tx *Store, w Workspace) error {
		err := tx.grantee(ctx, w, memberID)
		if err == nil {
			g, was, err = tx.putGrant(ctx, workspaceID, memberID, actorID, in)
		}
		return err
	})
	if err != nil {
		return Grant{}, "", err
	}
	return g, was, nil
}

// RemoveGrant takes one grant of the member away.
func (s *Store) RemoveGrant(ctx context.Context, workspaceID, actorID, memberID, grantID string, minRole Role) error {
	return s.inWorkspace(ctx, workspaceID, actorID, minRole, func(tx *Store, w Workspace) error {
		if err := tx.grantee(ctx, w, memberID); err != nil {
			return err
		}
		tag, err := tx.db.Exec(ctx, `DELETE FROM "AccessGrant" WHERE "id" = $1 AND "workspaceId" = $2 AND "userId" = $3`, grantID, workspaceID, memberID)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrGrantNotFound
		}
		return err
	})
}

// ListWorkspaceAccess lists every member with their grants, oldest first. The
// caller checks access.
func (s *Store) ListWorkspaceAccess(ctx context.Context, workspaceID string) ([]MemberAccess, error) {
	members, err := s.ListMembers(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]MemberAccess, len(members))
	at := map[string]int{}
	for i, m := range members {
		out[i] = MemberAccess{UserID: m.UserID, Email: m.Email, Name: m.Name, Role: m.Role, Grants: []Grant{}}
		at[m.UserID] = i
	}
	rows, err := s.db.Query(ctx, `SELECT g."userId", g."id", g."role", `+targetCols+liveGrants+`ORDER BY t."projectName", t."projectId", t."serviceName" NULLS FIRST, g."createdAt", g."id"`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var userID string
		var g Grant
		if err := rows.Scan(append([]any{&userID, &g.ID, &g.Role}, targetDest(&g.Target)...)...); err != nil {
			return nil, err
		}
		if i, ok := at[userID]; ok {
			out[i].Grants = append(out[i].Grants, g)
		}
	}
	return out, rows.Err()
}

// ListTargetAccess lists who reaches a project, a service of it (serviceID) or
// a deployment of that (deploymentID), by the access rule, the highest role
// first. Unused ids are "". The caller checks access.
func (s *Store) ListTargetAccess(ctx context.Context, projectID, serviceID, deploymentID string) ([]TargetAccess, error) {
	rows, err := s.db.Query(ctx, `SELECT u."id", u."email", u."name", acc."role", acc."grantId",
		  CASE WHEN acc."grantId" IS NULL THEN 'workspace' WHEN acc."projectId" IS NOT NULL THEN 'project' WHEN acc."serviceId" IS NOT NULL THEN 'service' ELSE 'deployment' END
		FROM "Project" pr JOIN "WorkspaceMember" wm ON wm."workspaceId" = pr."workspaceId" JOIN "User" u ON u."id" = wm."userId"
		CROSS JOIN LATERAL `+access(`wm."userId"`)+` acc
		WHERE pr."id" = $1 AND (acc."projectId" = $1 OR acc."serviceId" = $2 OR acc."deploymentId" = $3)
		ORDER BY u."email", u."id", acc."grantId" NULLS FIRST`, projectID, serviceID, deploymentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TargetAccess{}
	for rows.Next() {
		var a TargetAccess
		var v AccessVia
		if err := rows.Scan(&a.UserID, &a.Email, &a.Name, &v.Role, &v.GrantID, &v.From); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].UserID != a.UserID {
			out = append(out, a)
		}
		last := &out[len(out)-1]
		last.Via = append(last.Via, v)
		if last.Role == "" || v.Role.AtLeast(last.Role) {
			last.Role = v.Role
		}
	}
	slices.SortStableFunc(out, func(a, b TargetAccess) int { return slices.Index(roles, b.Role) - slices.Index(roles, a.Role) })
	return out, rows.Err()
}

// inviteGrants reads the grants of invites by invite id, as far as their
// targets still exist.
func (s *Store) inviteGrants(ctx context.Context, inviteIDs ...string) (map[string][]Grant, error) {
	rows, err := s.db.Query(ctx, `SELECT i."id", x."role", `+targetCols+`
		FROM "WorkspaceInvite" i CROSS JOIN LATERAL jsonb_array_elements(i."grants") WITH ORDINALITY e("g", "n")
		CROSS JOIN LATERAL (SELECT e."g"->>'type' AS "type", e."g"->>'id' AS "id", e."g"->>'role' AS "role") x
		CROSS JOIN LATERAL `+grantTarget(`i."workspaceId"`, `x."type"`, `x."id"`)+` t
		WHERE i."id" = ANY($1) ORDER BY i."id", e."n"`, inviteIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Grant{}
	for _, id := range inviteIDs {
		out[id] = []Grant{}
	}
	for rows.Next() {
		var id string
		var g Grant
		if err := rows.Scan(append([]any{&id, &g.Role}, targetDest(&g.Target)...)...); err != nil {
			return nil, err
		}
		out[id] = append(out[id], g)
	}
	return out, rows.Err()
}

// checkInviteGrants makes sure that every target of an invite is there, and
// returns the grants as they are stored.
func (s *Store) checkInviteGrants(ctx context.Context, workspaceID string, grants []NewGrant) ([]byte, error) {
	if len(grants) > MaxInviteGrants {
		return nil, errors.New("create invite: too many grants")
	}
	seen := map[string]bool{}
	for _, g := range grants {
		if !g.Valid() || seen[g.ID] {
			return nil, errors.New("create invite: invalid grant")
		}
		seen[g.ID] = true
		var there bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS `+grantTarget("$1", "$2::text", "$3"), workspaceID, g.Type, g.ID).Scan(&there); err != nil {
			return nil, err
		}
		if !there {
			return nil, ErrTargetNotFound
		}
	}
	return json.Marshal(append([]NewGrant{}, grants...))
}

// BuildScope returns what decides the BuildKit builder of a service's build
// (build.BuilderScope): the workspace of its project and its build epoch. The
// epoch is 0 for a service nobody ever had a member grant on, and is raised
// by the database (migration 00014) whenever a member grant on the service
// itself is made or removed, or a grant on it is given another role, by
// whatever path. A viewer grant made or removed does not count.
func (s *Store) BuildScope(ctx context.Context, serviceID string) (workspaceID string, epoch int, err error) {
	err = s.db.QueryRow(ctx, `SELECT p."workspaceId", s."buildEpoch" FROM "Service" s JOIN "Project" p ON p."id" = s."projectId" WHERE s."id" = $1`,
		serviceID).Scan(&workspaceID, &epoch)
	return workspaceID, epoch, err
}

// ServiceHasOwnMember reports whether someone has a member grant on the
// service itself now: they may change it without being a member of its
// project.
func (s *Store) ServiceHasOwnMember(ctx context.Context, serviceID string) (bool, error) {
	var has bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "AccessGrant" WHERE "serviceId" = $1 AND "role" = 'member')`, serviceID).Scan(&has)
	return has, err
}
