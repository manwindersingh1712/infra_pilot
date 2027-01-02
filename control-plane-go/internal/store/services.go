package store

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// Every query below hides soft-deleted services ("deletedAt" IS NOT NULL).
const serviceCols = `"id", "projectId", "name", "slug", "serviceType"::text, "repoUrl", "branch", "createdAt", "positionX", "positionY", ` +
	`"githubRepoId", "githubInstallationId", "autoDeploy", "lastPush", ` + settingsCols

// settingsCols are the ServiceSettings columns, in scanSettings order.
const settingsCols = `"rootDirectory", "builder", "dockerfilePath", "buildCommand", "startCommand", "preDeployCommand", ` +
	`"healthcheckPath", "healthcheckTimeout", "restartPolicy", "restartMaxRetries", "targetPort", "image"`

// settingsColsOf qualifies settingsCols with a table alias.
func settingsColsOf(alias string) string {
	cols := strings.Split(settingsCols, ", ")
	for i, c := range cols {
		cols[i] = alias + "." + c
	}
	return strings.Join(cols, ", ")
}

// settingsDest returns the scan destinations for settingsCols.
func settingsDest(v *ServiceSettings) []any {
	return []any{&v.RootDirectory, &v.Builder, &v.DockerfilePath, &v.BuildCommand, &v.StartCommand, &v.PreDeployCommand,
		&v.HealthcheckPath, &v.HealthcheckTimeout, &v.RestartPolicy, &v.RestartMaxRetries, &v.TargetPort, &v.Image}
}

// serviceDest returns the scan destinations for serviceCols.
func serviceDest(v *Service) []any {
	return append([]any{&v.ID, &v.ProjectID, &v.Name, &v.Slug, &v.ServiceType, &v.RepoURL, &v.Branch,
		&v.CreatedAt.Time, &v.PositionX, &v.PositionY,
		&v.GithubRepoID, &v.GithubInstallationID, &v.AutoDeploy, (*[]byte)(&v.LastPush)}, settingsDest(&v.Settings)...)
}

func scanService(row pgx.Row) (Service, error) {
	var v Service
	err := row.Scan(serviceDest(&v)...)
	return v, noRows(err)
}

type NewService struct {
	ProjectID   string
	Name        string
	ServiceType string
	RepoURL     *string
	Branch      string
	// Image is an image service's source image (Plan 4 P2-7; the API
	// validates it with imageref.Check). nil for every other type.
	Image *string
	// AutoName: the API picked Name (the create body had none). CreateService
	// then takes the first free slugCandidate instead of answering
	// ErrNameTaken (CTO P2-1 ruling 1).
	AutoName bool
	// Plan 5 Task 4: the GitHub link. An installation that is no longer
	// linked to the project's workspace is stored as NULL, which is what a
	// disconnect right after the insert leaves (CTO-8).
	GithubRepoID, GithubInstallationID *int64
	AutoDeploy                         bool
}

// slugIndex is migration 00006's partial unique index on live slugs.
const slugIndex = "Service_projectId_slug_key"

// maxSlugLen bounds a slug (a DNS label is at most 63 bytes; <slug>.internal
// is the private domain, P2-3).
const maxSlugLen = 40

// maxAutoNameAttempts bounds CreateService's pick-then-insert loop for a
// defaulted name when concurrent creates take the picked slug (ruling 1).
const maxAutoNameAttempts = 5

// reservedSlugs no service may hold (CTO P2-1 ruling 2): "shared" is the
// ${{shared.VAR}} namespace of project variables (P2-6). Migration 00006's
// backfill and cp-ui/src/lib/serviceName.ts mirror this list.
var reservedSlugs = map[string]bool{"shared": true}

// SlugReserved reports a slug no service may hold.
func SlugReserved(slug string) bool { return reservedSlugs[slug] }

// Slugify is a service name's base slug: ASCII letters lowercased (no other
// case mapping, so the result never depends on a locale), every run of other
// characters one dash, at most 40 characters, dashes trimmed, "svc" when
// nothing is left. Migration 00006's backfill computes the same base slug.
func Slugify(name string) string {
	b := make([]byte, 0, len(name))
	dash := false
	for _, c := range name {
		switch {
		case c >= 'A' && c <= 'Z':
			b, dash = append(b, byte(c-'A'+'a')), false // #nosec G115 -- c is ASCII A-Z here
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b, dash = append(b, byte(c)), false // #nosec G115 -- c is ASCII a-z or 0-9 here
		case !dash:
			b, dash = append(b, '-'), true
		}
	}
	slug := strings.Trim(string(b), "-")
	if len(slug) > maxSlugLen {
		slug = strings.TrimRight(slug[:maxSlugLen], "-")
	}
	if slug == "" {
		return "svc"
	}
	return slug
}

// SlugCandidate is the n-th slug tried for base: base itself for n <= 1,
// else base cut so "<base>-n" stays within 40 characters (dashes trimmed
// from the cut) plus "-n". Exactly migration 00006's backfill expression.
func SlugCandidate(base string, n int) string {
	if n <= 1 {
		return base
	}
	suf := "-" + strconv.Itoa(n)
	if keep := maxSlugLen - len(suf); len(base) > keep {
		base = base[:keep]
	}
	return strings.TrimRight(base, "-") + suf
}

// isCandidateOf reports whether slug is SlugCandidate(base, n) for some
// n >= 1.
func isCandidateOf(slug, base string) bool {
	if slug == base {
		return true
	}
	i := strings.LastIndexByte(slug, '-')
	if i < 0 {
		return false
	}
	n, err := strconv.Atoi(slug[i+1:])
	return err == nil && n >= 2 && slug[i+1] != '0' && SlugCandidate(base, n) == slug
}

// CreateService stores Slugify(n.Name) as the slug. A typed name (AutoName
// false) whose slug is reserved is ErrNameReserved, and one a live service
// of the project already holds is ErrNameTaken. A defaulted name takes the
// first SlugCandidate(base, n) that is neither held nor reserved; for n >= 2
// the stored name is that slug too ("redis-2"). A concurrent create taking
// the picked slug is retried, at most maxAutoNameAttempts times, then
// ErrNameTaken.
func (s *Store) CreateService(ctx context.Context, n NewService) (Service, error) {
	base := Slugify(n.Name)
	if !n.AutoName {
		if SlugReserved(base) {
			return Service{}, ErrNameReserved
		}
		return s.insertService(ctx, n, n.Name, base)
	}
	for attempt := 0; attempt < maxAutoNameAttempts; attempt++ {
		held, err := s.liveSlugs(ctx, n.ProjectID)
		if err != nil {
			return Service{}, err
		}
		k := 1
		for held[SlugCandidate(base, k)] || SlugReserved(SlugCandidate(base, k)) {
			k++
		}
		name, slug := n.Name, SlugCandidate(base, k)
		if k >= 2 {
			name = slug
		}
		svc, err := s.insertService(ctx, n, name, slug)
		if !errors.Is(err, ErrNameTaken) {
			return svc, err
		}
	}
	return Service{}, ErrNameTaken
}

func (s *Store) insertService(ctx context.Context, n NewService, name, slug string) (Service, error) {
	svc, err := scanService(s.db.QueryRow(ctx,
		`INSERT INTO "Service" ("id", "projectId", "name", "slug", "serviceType", "repoUrl", "branch", "image",
		        "githubRepoId", "githubInstallationId", "autoDeploy")
		 VALUES ($1, $2, $3, $4, $5::"ServiceType", $6, $7, $8, $9,
		         (SELECT i."installationId" FROM "GithubInstallation" i JOIN "Project" p ON p."workspaceId" = i."workspaceId"
		          WHERE p."id" = $2 AND i."installationId" = $10 AND i."removedAt" IS NULL), $11) RETURNING `+serviceCols,
		cuid.New(), n.ProjectID, name, slug, n.ServiceType, n.RepoURL, n.Branch, n.Image,
		n.GithubRepoID, n.GithubInstallationID, n.AutoDeploy))
	if isUniqueViolationOf(err, slugIndex) {
		return Service{}, ErrNameTaken
	}
	return svc, err
}

// liveSlugs is the set of slugs the project's live services hold.
func (s *Store) liveSlugs(ctx context.Context, projectID string) (map[string]bool, error) {
	rows, err := s.db.Query(ctx,
		`SELECT "slug" FROM "Service" WHERE "projectId" = $1 AND "deletedAt" IS NULL`, projectID)
	if err != nil {
		return nil, err
	}
	held := map[string]bool{}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			rows.Close()
			return nil, err
		}
		held[slug] = true
	}
	return held, rows.Err()
}

// RenameService sets a live service's name and returns the service (CTO
// P2-1 ruling 3), in one transaction with the row locked: base =
// Slugify(name); a stored slug that is SlugCandidate(base, n) for some n is
// kept (a cosmetic rename: "web" -> "Web" keeps a backfilled web-2); else a
// reserved base is ErrNameReserved; else the slug becomes base, and a live
// service of the project holding it is ErrNameTaken (no suffix on rename).
// ErrNotFound: missing or soft-deleted. The running containers keep the old
// private domain until the next deploy.
func (s *Store) RenameService(ctx context.Context, id, name string) (Service, error) {
	return s.RenameServiceIf(ctx, id, name, nil)
}

// RenameServiceIf is RenameService that first calls newSlug, when the slug
// changes from old to slug, with the row locked; its error stops the rename.
func (s *Store) RenameServiceIf(ctx context.Context, id, name string, newSlug func(tx *Store, old, slug string) error) (Service, error) {
	var out Service
	err := s.InTx(ctx, func(tx *Store) error {
		var stored string
		if err := tx.db.QueryRow(ctx,
			`SELECT "slug" FROM "Service" WHERE "id" = $1 AND "deletedAt" IS NULL FOR UPDATE`, id,
		).Scan(&stored); err != nil {
			return noRows(err)
		}
		base, slug := Slugify(name), stored
		if !isCandidateOf(stored, base) {
			if SlugReserved(base) {
				return ErrNameReserved
			}
			slug = base
			if newSlug != nil {
				if err := newSlug(tx, stored, slug); err != nil {
					return err
				}
			}
		}
		svc, err := scanService(tx.db.QueryRow(ctx,
			`UPDATE "Service" SET "name" = $2, "slug" = $3 WHERE "id" = $1 RETURNING `+serviceCols,
			id, name, slug))
		if isUniqueViolationOf(err, slugIndex) {
			return ErrNameTaken
		}
		out = svc
		return err
	})
	if err != nil {
		return Service{}, err
	}
	return out, nil
}

func (s *Store) GetService(ctx context.Context, id string) (Service, error) {
	return scanService(s.db.QueryRow(ctx,
		`SELECT `+serviceCols+` FROM "Service" WHERE "id" = $1 AND "deletedAt" IS NULL`, id))
}

// ListServices returns all services, or one project's when projectID is not
// empty, newest first. API handlers use ListServicesFor instead.
func (s *Store) ListServices(ctx context.Context, projectID string) ([]Service, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+serviceCols+` FROM "Service"
		 WHERE "deletedAt" IS NULL AND ($1 = '' OR "projectId" = $1) ORDER BY "createdAt" DESC`, projectID)
	return collect(rows, err, scanService)
}

// servicesFor reads live services with the roles of $1 on them.
var servicesFor = withReach("$1") + `SELECT ` + serviceRole("rp", "rs") + `, COALESCE(` + projectRole("rp") + `, ''), ` + serviceCols + `
	FROM "Service"` + onReach("rp", LevelProject, `"Service"."projectId"`) + onReach("rs", LevelService, `"Service"."id"`) + `
	WHERE "deletedAt" IS NULL `

func scanServiceFor(row pgx.Row) (Service, error) {
	var role *Role
	var project Role
	v, err := scanService(&prefixed{row, []any{&role, &project}})
	if err != nil {
		return Service{}, err
	}
	if role == nil {
		return Service{}, ErrNotFound
	}
	v.Role, v.ProjectRole = *role, project
	return v, nil
}

func servicesList(minRole Role) string {
	return servicesFor + `AND ($2 = '' OR "projectId" = $2) AND "id" IN ` + servicesOf("$1", minRole) + `
		 ORDER BY "createdAt" DESC`
}

// ListServicesFor returns the services on which the user's role is at least
// minRole, optionally for one project.
func (s *Store) ListServicesFor(ctx context.Context, userID, projectID string, minRole Role) ([]Service, error) {
	rows, err := s.db.Query(ctx, servicesList(minRole), userID, projectID)
	return collect(rows, err, scanServiceFor)
}

// GetServiceFor returns a live service. ErrNotFound for who cannot see it,
// ErrRoleForbidden for a role on it below minRole.
func (s *Store) GetServiceFor(ctx context.Context, id, userID string, minRole Role) (Service, error) {
	return s.GetServiceAt(ctx, id, userID, LevelService, minRole)
}

// GetServiceAt is GetServiceFor with the level at which minRole is needed:
// LevelProject for what a role on the service alone does not allow.
func (s *Store) GetServiceAt(ctx context.Context, id, userID string, level Level, minRole Role) (Service, error) {
	v, err := scanServiceFor(s.db.QueryRow(ctx, servicesFor+`AND "id" = $2`, userID, id))
	if err != nil {
		return Service{}, err
	}
	role := Role("") // no other level: refuse
	switch level {
	case LevelService:
		role = v.Role
	case LevelProject:
		role = v.ProjectRole
	}
	if err := allow(&role, minRole); err != nil {
		return Service{}, err
	}
	return v, nil
}

// ServiceRoles are the user's roles on the given live services, by id.
func (s *Store) ServiceRoles(ctx context.Context, userID string, ids []string) (map[string]Role, error) {
	rows, err := s.db.Query(ctx, servicesFor+`AND "id" = ANY($2)`, userID, ids)
	svcs, err := collect(rows, err, scanServiceFor)
	out := make(map[string]Role, len(svcs))
	for _, v := range svcs {
		out[v.ID] = v.Role
	}
	return out, err
}

// SoftDeleteService hides the service; TeardownWorkflow removes its containers.
func (s *Store) SoftDeleteService(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "deletedAt" = now() WHERE "id" = $1 AND "deletedAt" IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetServiceForUpdate is GetService with the row locked (SELECT ... FOR
// UPDATE) until the transaction ends: call it inside InTx, so a
// read-merge-write of the settings cannot lose a concurrent update (Plan 4
// Task 11 STAFF-4).
func (s *Store) GetServiceForUpdate(ctx context.Context, id string) (Service, error) {
	return scanService(s.db.QueryRow(ctx,
		`SELECT `+serviceCols+` FROM "Service" WHERE "id" = $1 AND "deletedAt" IS NULL FOR UPDATE`, id))
}

// UpdateServiceSource sets a live service's repo URL and branch (Plan 4
// Task 11 fix round 1, PROD-1; the API validates both first). A missing or
// soft-deleted service yields ErrNotFound.
func (s *Store) UpdateServiceSource(ctx context.Context, id string, repoURL *string, branch string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "repoUrl" = $2, "branch" = $3 WHERE "id" = $1 AND "deletedAt" IS NULL`,
		id, repoURL, branch)
	return rowRequired(tag, err)
}

// UpdateRepoURLIfUnchanged replaces a live service's repo URL when it is
// still old and the service is still linked to the GitHub repository repoID
// (Plan 5: a linked repository was renamed), and reports whether it did: false
// when the owner changed the URL or the link meanwhile, or the service is gone.
func (s *Store) UpdateRepoURLIfUnchanged(ctx context.Context, id, old, repoURL string, repoID int64) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "repoUrl" = $3 WHERE "id" = $1 AND "repoUrl" = $2 AND "githubRepoId" = $4 AND "deletedAt" IS NULL`,
		id, old, repoURL, repoID)
	return tag.RowsAffected() > 0, err
}

// ConvertServiceType sets a live service's type from `from` to `to` (Plan 4
// Task 13: a legacy build type becomes app). It changes nothing and yields
// ErrNotFound when the service is missing, soft-deleted or no longer of type
// from. Call it inside InTx after GetServiceForUpdate.
func (s *Store) ConvertServiceType(ctx context.Context, id, from, to string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "serviceType" = $3::"ServiceType"
		 WHERE "id" = $1 AND "deletedAt" IS NULL AND "serviceType"::text = $2`, id, from, to)
	return rowRequired(tag, err)
}

// ListLegacyServices returns every live service of a legacy build type
// (docker, nodejs, nextjs, react), oldest first (Plan 4 Task 13
// convert-services; not owner-scoped: an operator command).
func (s *Store) ListLegacyServices(ctx context.Context) ([]Service, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+serviceCols+` FROM "Service"
		 WHERE "deletedAt" IS NULL AND "serviceType"::text IN ('docker', 'nodejs', 'nextjs', 'react')
		 ORDER BY "createdAt", "id"`)
	return collect(rows, err, scanService)
}

// UpdateServiceSettings replaces all of a live service's settings. Nil
// optional fields are stored as NULL; a nil Builder, empty RestartPolicy and
// nil RestartMaxRetries store the column defaults. The table's CHECK
// constraints reject out-of-range values (the API validates first, Task 2).
// A missing or soft-deleted service yields ErrNotFound.
func (s *Store) UpdateServiceSettings(ctx context.Context, id string, v ServiceSettings) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "rootDirectory" = $2, "builder" = COALESCE($3, 'auto'), "dockerfilePath" = $4,
		        "buildCommand" = $5, "startCommand" = $6, "preDeployCommand" = $7, "healthcheckPath" = $8,
		        "healthcheckTimeout" = $9, "restartPolicy" = COALESCE(NULLIF($10, ''), 'on_failure'),
		        "restartMaxRetries" = COALESCE($11, 10), "targetPort" = $12, "image" = $13
		 WHERE "id" = $1 AND "deletedAt" IS NULL`,
		id, v.RootDirectory, v.Builder, v.DockerfilePath, v.BuildCommand, v.StartCommand, v.PreDeployCommand,
		v.HealthcheckPath, v.HealthcheckTimeout, v.RestartPolicy, v.RestartMaxRetries, v.TargetPort, v.Image)
	return rowRequired(tag, err)
}

func (s *Store) UpdateServicePosition(ctx context.Context, id string, x, y float64) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "positionX" = $2, "positionY" = $3 WHERE "id" = $1 AND "deletedAt" IS NULL`, id, x, y)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateServicePositionInProject ignores services outside projectID (no error), like Prisma's updateMany.
func (s *Store) UpdateServicePositionInProject(ctx context.Context, id, projectID string, x, y float64) error {
	_, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "positionX" = $3, "positionY" = $4
		 WHERE "id" = $1 AND "projectId" = $2 AND "deletedAt" IS NULL`,
		id, projectID, x, y)
	return err
}

// CanvasService is the canvas view of a service.
type CanvasService struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	ServiceType     string  `json:"serviceType"`
	PositionX       float64 `json:"positionX"`
	PositionY       float64 `json:"positionY"`
	DeploymentCount int     `json:"deploymentCount"`
}

// ListCanvasServices lists the project's services the user can see.
func (s *Store) ListCanvasServices(ctx context.Context, projectID, userID string) ([]CanvasService, error) {
	rows, err := s.db.Query(ctx,
		`SELECT s."id", s."name", s."serviceType"::text, s."positionX", s."positionY",
		        (SELECT count(*) FROM "Deployment" d WHERE d."serviceId" = s."id")::int
		 FROM "Service" s WHERE s."projectId" = $1 AND s."deletedAt" IS NULL AND s."id" IN `+servicesOf("$2", RoleViewer)+`
		 ORDER BY s."createdAt" ASC, s."id" ASC`, projectID, userID)
	return collect(rows, err, func(row pgx.Row) (CanvasService, error) {
		var c CanvasService
		err := row.Scan(&c.ID, &c.Name, &c.ServiceType, &c.PositionX, &c.PositionY, &c.DeploymentCount)
		return c, err
	})
}
