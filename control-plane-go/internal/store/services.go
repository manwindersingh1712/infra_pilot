package store

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// Every query below hides soft-deleted services ("deletedAt" IS NOT NULL).
const serviceCols = `"id", "projectId", "name", "serviceType"::text, "repoUrl", "branch", "createdAt", "positionX", "positionY", ` + settingsCols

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
	return append([]any{&v.ID, &v.ProjectID, &v.Name, &v.ServiceType, &v.RepoURL, &v.Branch,
		&v.CreatedAt.Time, &v.PositionX, &v.PositionY}, settingsDest(&v.Settings)...)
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
}

func (s *Store) CreateService(ctx context.Context, n NewService) (Service, error) {
	return scanService(s.db.QueryRow(ctx,
		`INSERT INTO "Service" ("id", "projectId", "name", "serviceType", "repoUrl", "branch")
		 VALUES ($1, $2, $3, $4::"ServiceType", $5, $6) RETURNING `+serviceCols,
		cuid.New(), n.ProjectID, n.Name, n.ServiceType, n.RepoURL, n.Branch))
}

func (s *Store) GetService(ctx context.Context, id string) (Service, error) {
	return scanService(s.db.QueryRow(ctx,
		`SELECT `+serviceCols+` FROM "Service" WHERE "id" = $1 AND "deletedAt" IS NULL`, id))
}

// ListServices returns all services, or one project's when projectID is not
// empty, newest first. API handlers use ListServicesForOwner instead.
func (s *Store) ListServices(ctx context.Context, projectID string) ([]Service, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+serviceCols+` FROM "Service"
		 WHERE "deletedAt" IS NULL AND ($1 = '' OR "projectId" = $1) ORDER BY "createdAt" DESC`, projectID)
	return collect(rows, err, scanService)
}

// ListServicesForOwner returns the caller's services, optionally for one project.
func (s *Store) ListServicesForOwner(ctx context.Context, ownerUserID, projectID string) ([]Service, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+serviceCols+` FROM "Service"
		 WHERE "deletedAt" IS NULL AND ($2 = '' OR "projectId" = $2)
		   AND "projectId" IN (SELECT "id" FROM "Project" WHERE "ownerUserId" = $1)
		 ORDER BY "createdAt" DESC`, ownerUserID, projectID)
	return collect(rows, err, scanService)
}

func (s *Store) GetServiceForOwner(ctx context.Context, id, ownerUserID string) (Service, error) {
	return scanService(s.db.QueryRow(ctx,
		`SELECT `+serviceCols+` FROM "Service"
		 WHERE "id" = $1 AND "deletedAt" IS NULL
		   AND "projectId" IN (SELECT "id" FROM "Project" WHERE "ownerUserId" = $2)`,
		id, ownerUserID))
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

func (s *Store) ListCanvasServices(ctx context.Context, projectID string) ([]CanvasService, error) {
	rows, err := s.db.Query(ctx,
		`SELECT s."id", s."name", s."serviceType"::text, s."positionX", s."positionY",
		        (SELECT count(*) FROM "Deployment" d WHERE d."serviceId" = s."id")::int
		 FROM "Service" s WHERE s."projectId" = $1 AND s."deletedAt" IS NULL
		 ORDER BY s."createdAt" ASC`, projectID)
	return collect(rows, err, func(row pgx.Row) (CanvasService, error) {
		var c CanvasService
		err := row.Scan(&c.ID, &c.Name, &c.ServiceType, &c.PositionX, &c.PositionY, &c.DeploymentCount)
		return c, err
	})
}
