package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Container states (Deployment."containerState", migration 00009); the same
// words as runtime.ObservedContainer's State.
const (
	ContainerRunning    = "running"
	ContainerRestarting = "restarting"
	ContainerExited     = "exited"
	ContainerMissing    = "missing"
)

// containerStateCols are the state columns as readers get them: NULL unless
// the deployment is live and a worker completed a round in the last 2 minutes
// (database clock), so the states a dead worker left are never shown.
var containerStateCols = shownState("containerState") + ", " + shownState("containerExitCode") + ", " + shownState("containerStateAt")

func shownState(col string) string {
	return `CASE WHEN "status" = 'deployed' AND "stoppedAt" IS NULL AND EXISTS (
		SELECT 1 FROM "WorkerRound" wr WHERE wr."loop" = 'containers' AND wr."completedAt" > now() - interval '2 minutes')
		THEN "` + col + `" END`
}

// LiveContainer is a live deployment's container with the state stored for
// it, whatever its age.
type LiveContainer struct {
	DeploymentID string
	ServiceID    string
	ContainerID  string
	State        *string
	ExitCode     *int
}

// ListLiveContainers returns the containers of deployed, not-stopped
// deployments of services that are not deleted, oldest deployment first.
func (s *Store) ListLiveContainers(ctx context.Context) ([]LiveContainer, error) {
	rows, err := s.db.Query(ctx,
		`SELECT d."id", d."serviceId", d."containerId", d."containerState", d."containerExitCode"
		 FROM "Deployment" d JOIN "Service" s ON s."id" = d."serviceId"
		 WHERE d."status" = 'deployed' AND d."containerId" IS NOT NULL AND d."stoppedAt" IS NULL AND s."deletedAt" IS NULL
		 ORDER BY d."createdAt", d."id"`)
	return collect(rows, err, func(row pgx.Row) (LiveContainer, error) {
		var c LiveContainer
		err := row.Scan(&c.DeploymentID, &c.ServiceID, &c.ContainerID, &c.State, &c.ExitCode)
		return c, err
	})
}

// SetContainerState stores what the container does and reports whether the row
// changed. It writes only a new value, and only while the deployment is live
// with this containerId. "updatedAt" stays: ClaimDeploy's stale rule reads it.
// "containerStateAt" moves with the state, not with the exit code alone.
func (s *Store) SetContainerState(ctx context.Context, id, containerID, state string, exitCode *int) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "containerState" = $3, "containerExitCode" = $4,
		     "containerStateAt" = CASE WHEN "containerState" IS DISTINCT FROM $3 THEN now() ELSE "containerStateAt" END
		 WHERE "id" = $1 AND "containerId" = $2 AND "status" = 'deployed' AND "stoppedAt" IS NULL
		   AND ("containerState" IS DISTINCT FROM $3 OR "containerExitCode" IS DISTINCT FROM $4)
		   AND EXISTS (SELECT 1 FROM "Service" s WHERE s."id" = "serviceId" AND s."deletedAt" IS NULL)`,
		id, containerID, state, exitCode)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RecordContainerRound records that a worker just observed every live
// container (any worker's round counts).
func (s *Store) RecordContainerRound(ctx context.Context) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO "WorkerRound" ("loop", "completedAt") VALUES ('containers', now())
		 ON CONFLICT ("loop") DO UPDATE SET "completedAt" = EXCLUDED."completedAt"`)
	return err
}
