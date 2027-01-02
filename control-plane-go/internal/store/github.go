package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// ErrInstallationLinked: another workspace holds the installation (CTO-4).
var ErrInstallationLinked = errors.New("installation linked to another workspace")

// MarkInstallation states, named after GitHub's installation webhook actions.
const (
	InstallationRemoved     = "removed"
	InstallationSuspended   = "suspended"
	InstallationUnsuspended = "unsuspended"
)

// GithubInstallation is a GitHub App installation linked to one workspace.
// UserID is who linked it, which gives no access. It never holds a credential
// (CTO-2).
type GithubInstallation struct {
	ID                   string
	UserID               string
	WorkspaceID          string
	InstallationID       int64
	AccountLogin         string
	AccountType          string
	LinkedByLogin        string
	LinkedByGithubUserID int64
	SuspendedAt          *Timestamp
	RemovedAt            *Timestamp
}

const installationCols = `"id", "userId", "workspaceId", "installationId", "accountLogin", "accountType", "linkedByLogin", "linkedByGithubUserId", "suspendedAt", "removedAt"`

func scanInstallation(row pgx.Row) (GithubInstallation, error) {
	var g GithubInstallation
	var suspended, removed *time.Time
	err := row.Scan(&g.ID, &g.UserID, &g.WorkspaceID, &g.InstallationID, &g.AccountLogin, &g.AccountType,
		&g.LinkedByLogin, &g.LinkedByGithubUserID, &suspended, &removed)
	if suspended != nil {
		g.SuspendedAt = &Timestamp{*suspended}
	}
	if removed != nil {
		g.RemovedAt = &Timestamp{*removed}
	}
	return g, noRows(err)
}

// LinkInstallation links in.InstallationID to the workspace (the ID, UserID,
// WorkspaceID and timestamps of in are ignored). Relinking in the same
// workspace updates who linked it and clears suspendedAt and removedAt. While
// another workspace holds it, even one of the same user, the answer is
// ErrInstallationLinked and nothing changes (CTO-4); nobody holds a removed
// installation, so another workspace may link it. Removing one
// nulls it on the services that are linked at that moment; a link committed
// concurrently can still name it, which is why every read of a usable
// installation checks its workspace (ServiceGithubAccess, GetJob, PushTargets).
// The caller has verified the user's role (LockWorkspace), and with GitHub that
// they may link it.
func (s *Store) LinkInstallation(ctx context.Context, userID, workspaceID string, in GithubInstallation) error {
	tag, err := s.db.Exec(ctx,
		`INSERT INTO "GithubInstallation" AS g ("id", "userId", "installationId", "accountLogin", "accountType",
		        "linkedByGithubUserId", "linkedByLogin", "workspaceId", "updatedAt")
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		 ON CONFLICT ("installationId") DO UPDATE
		 SET "userId" = EXCLUDED."userId", "workspaceId" = EXCLUDED."workspaceId", "accountLogin" = EXCLUDED."accountLogin", "accountType" = EXCLUDED."accountType",
		     "linkedByGithubUserId" = EXCLUDED."linkedByGithubUserId", "linkedByLogin" = EXCLUDED."linkedByLogin",
		     "suspendedAt" = NULL, "removedAt" = NULL, "updatedAt" = now()
		 WHERE g."workspaceId" = EXCLUDED."workspaceId" OR g."removedAt" IS NOT NULL`,
		cuid.New(), userID, in.InstallationID, in.AccountLogin, in.AccountType, in.LinkedByGithubUserID, in.LinkedByLogin, workspaceID)
	if isForeignKeyViolation(err) {
		return ErrNoSuchUser
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstallationLinked
	}
	return nil
}

// RefreshInstallation stores what GitHub now says about an installation the
// workspace holds, and reports whether it does. It gives no new access, and who
// linked it stays.
func (s *Store) RefreshInstallation(ctx context.Context, workspaceID string, in GithubInstallation, suspended bool) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "GithubInstallation" SET "accountLogin" = $3, "accountType" = $4,
		        "suspendedAt" = CASE WHEN $5 THEN COALESCE("suspendedAt", now()) END, "updatedAt" = now()
		 WHERE "workspaceId" = $1 AND "installationId" = $2 AND "removedAt" IS NULL`,
		workspaceID, in.InstallationID, in.AccountLogin, in.AccountType, suspended)
	return tag.RowsAffected() > 0, err
}

// ListInstallations returns the workspace's installations that are not removed
// (suspended ones included), oldest first. The caller checks access.
func (s *Store) ListInstallations(ctx context.Context, workspaceID string) ([]GithubInstallation, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+installationCols+` FROM "GithubInstallation"
		 WHERE "workspaceId" = $1 AND "removedAt" IS NULL ORDER BY "createdAt", "id"`, workspaceID)
	return collect(rows, err, scanInstallation)
}

// InstallationFor returns an installation of one of the user's workspaces
// (suspended ones included). A missing or removed one, or one of a workspace the
// user is no member of, is ErrNotFound; a role below minRole ErrRoleForbidden.
func (s *Store) InstallationFor(ctx context.Context, userID string, installationID int64, minRole Role) (GithubInstallation, error) {
	return scanFor(s.db.QueryRow(ctx,
		`SELECT (SELECT m."role" FROM "Workspace" w `+joinMember(`w."id"`, "$1")+` WHERE w."id" = "GithubInstallation"."workspaceId"), `+
			installationCols+` FROM "GithubInstallation"
		 WHERE "installationId" = $2 AND "removedAt" IS NULL`, userID, installationID), minRole, scanInstallation)
}

// InstallationForProject returns an installation that services of the project
// may use: one of the same workspace, not removed. Any other is ErrNotFound,
// also when the user holds it in another workspace. The caller checks access to
// the project.
func (s *Store) InstallationForProject(ctx context.Context, projectID string, installationID int64) (GithubInstallation, error) {
	return scanInstallation(s.db.QueryRow(ctx,
		`SELECT `+installationCols+` FROM "GithubInstallation"
		 WHERE "workspaceId" = (SELECT "workspaceId" FROM "Project" WHERE "id" = $1)
		   AND "installationId" = $2 AND "removedAt" IS NULL`, projectID, installationID))
}

// ServiceInstallations returns, by service id, the installation each service
// names, by the rule of InstallationForProject. The caller checks access to the
// services.
func (s *Store) ServiceInstallations(ctx context.Context, serviceIDs []string) (map[string]GithubInstallation, error) {
	rows, err := s.db.Query(ctx,
		`SELECT s."id", i."installationId", i."accountLogin", i."suspendedAt" IS NOT NULL
		 FROM "Service" s JOIN "Project" p ON p."id" = s."projectId"
		 JOIN "GithubInstallation" i ON i."installationId" = s."githubInstallationId" AND i."workspaceId" = p."workspaceId" AND i."removedAt" IS NULL
		 WHERE s."id" = ANY($1)`, serviceIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]GithubInstallation{}
	for rows.Next() {
		var id string
		var g GithubInstallation
		var suspended bool
		if err := rows.Scan(&id, &g.InstallationID, &g.AccountLogin, &suspended); err != nil {
			return nil, err
		}
		if suspended {
			g.SuspendedAt = &Timestamp{}
		}
		out[id] = g
	}
	return out, rows.Err()
}

// RemovedInstallationIDs returns the installations this workspace held when
// they were removed, by a member or by uninstalling the App, and that nobody
// has linked since.
func (s *Store) RemovedInstallationIDs(ctx context.Context, workspaceID string) ([]int64, error) {
	rows, err := s.db.Query(ctx,
		`SELECT "installationId" FROM "GithubInstallation" WHERE "workspaceId" = $1 AND "removedAt" IS NOT NULL`, workspaceID)
	return collect(rows, err, func(row pgx.Row) (int64, error) {
		var id int64
		err := row.Scan(&id)
		return id, err
	})
}

// UnlinkInstallation disconnects one of the workspace's installations: it is
// marked removed and its services lose githubInstallationId only, keeping
// githubRepoId and the repo URL (CTO-8). ErrNotFound: the workspace
// does not hold it. The caller checks the user's role. One statement, so it is atomic with and without InTx.
func (s *Store) UnlinkInstallation(ctx context.Context, workspaceID string, installationID int64) error {
	var n int
	err := s.db.QueryRow(ctx,
		`WITH inst AS (
		   UPDATE "GithubInstallation" SET "removedAt" = now(), "updatedAt" = now()
		   WHERE "workspaceId" = $1 AND "installationId" = $2 AND "removedAt" IS NULL
		   RETURNING "installationId"),
		 svc AS (
		   UPDATE "Service" SET "githubInstallationId" = NULL
		   WHERE "githubInstallationId" IN (SELECT "installationId" FROM inst))
		 SELECT count(*)::int FROM inst`, workspaceID, installationID).Scan(&n)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// unlinkPersonalInstallations disconnects, like UnlinkInstallation, the
// personal GitHub accounts that the user linked to the workspace.
func (s *Store) unlinkPersonalInstallations(ctx context.Context, workspaceID, userID string) error {
	_, err := s.db.Exec(ctx,
		`WITH inst AS (
		   UPDATE "GithubInstallation" SET "removedAt" = now(), "updatedAt" = now()
		   WHERE "workspaceId" = $1 AND "userId" = $2 AND "accountType" = 'User' AND "removedAt" IS NULL
		   RETURNING "installationId")
		 UPDATE "Service" SET "githubInstallationId" = NULL
		 WHERE "githubInstallationId" IN (SELECT "installationId" FROM inst)`, workspaceID, userID)
	return err
}

// MarkInstallation applies an installation webhook: InstallationRemoved (the
// App was uninstalled; the services change as in UnlinkInstallation),
// InstallationSuspended or InstallationUnsuspended (services unchanged). An
// installation nobody linked is a no-op. Atomic with and without InTx.
func (s *Store) MarkInstallation(ctx context.Context, installationID int64, state string) error {
	var q string
	switch state {
	case InstallationRemoved:
		q = `WITH svc AS (UPDATE "Service" SET "githubInstallationId" = NULL WHERE "githubInstallationId" = $1)
		     UPDATE "GithubInstallation" SET "removedAt" = COALESCE("removedAt", now()), "updatedAt" = now()
		     WHERE "installationId" = $1`
	case InstallationSuspended:
		q = `UPDATE "GithubInstallation" SET "suspendedAt" = COALESCE("suspendedAt", now()), "updatedAt" = now()
		     WHERE "installationId" = $1`
	case InstallationUnsuspended:
		q = `UPDATE "GithubInstallation" SET "suspendedAt" = NULL, "updatedAt" = now() WHERE "installationId" = $1`
	default:
		return fmt.Errorf("unknown installation state %q", state)
	}
	_, err := s.db.Exec(ctx, q, installationID)
	return err
}

// RemoveReposFromInstallation nulls githubInstallationId on the services
// built from repos the installation can no longer read, and returns how many
// changed. They keep githubRepoId and the repo URL (CTO-8).
func (s *Store) RemoveReposFromInstallation(ctx context.Context, installationID int64, repoIDs []int64) (int, error) {
	if len(repoIDs) == 0 {
		return 0, nil
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "githubInstallationId" = NULL
		 WHERE "githubInstallationId" = $1 AND "githubRepoId" = ANY($2)`, installationID, repoIDs)
	return int(tag.RowsAffected()), err
}

// SetServiceGithub sets a live service's GitHub link and auto-deploy; nil
// ids clear the link, a nil repoURL keeps the stored one. A missing or
// soft-deleted service, or an installation that is not linked to the
// project's workspace (missing, removed or another's; a suspended one is
// accepted), is ErrNotFound and changes nothing.
func (s *Store) SetServiceGithub(ctx context.Context, serviceID string, repoID, installationID *int64, repoURL *string, autoDeploy bool) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "githubRepoId" = $2, "githubInstallationId" = $3,
		        "repoUrl" = COALESCE($4, "repoUrl"), "autoDeploy" = $5
		 WHERE "id" = $1 AND "deletedAt" IS NULL
		   AND ($3::bigint IS NULL OR EXISTS (
		     SELECT 1 FROM "GithubInstallation" i JOIN "Project" p ON p."workspaceId" = i."workspaceId"
		     WHERE p."id" = "Service"."projectId" AND i."installationId" = $3 AND i."removedAt" IS NULL))`,
		serviceID, repoID, installationID, repoURL, autoDeploy)
	if isForeignKeyViolation(err) { // the installation's row was deleted meanwhile
		return ErrNotFound
	}
	return rowRequired(tag, err)
}

// githubAccessCols and githubAccessJoin read service s's repo id and the
// installation that may be used for it: one that is live (not removed or
// suspended) and linked to the project's workspace, else 0.
const (
	githubAccessCols = `COALESCE(s."githubRepoId", 0), COALESCE(gi."installationId", 0)`
	githubAccessJoin = `JOIN "Project" gp ON gp."id" = s."projectId"
		 LEFT JOIN "GithubInstallation" gi ON gi."installationId" = s."githubInstallationId"
		   AND gi."workspaceId" = gp."workspaceId" AND gi."removedAt" IS NULL AND gi."suspendedAt" IS NULL`
)

// ServiceGithubAccess returns the ids to mint a clone token from, by the
// same rule as GetJob's Job (review T1-2). repoID 0: the service is not
// linked and clones anonymously. repoID set with installationID 0: access
// was removed, which the caller must fail as github_access_revoked, never
// clone anonymously (CTO-8). Use it instead of Service.GithubInstallationID,
// which is only what is stored. A missing or deleted service is ErrNotFound.
func (s *Store) ServiceGithubAccess(ctx context.Context, serviceID string) (repoID, installationID int64, err error) {
	err = s.db.QueryRow(ctx, `SELECT `+githubAccessCols+` FROM "Service" s `+githubAccessJoin+`
		 WHERE s."id" = $1 AND s."deletedAt" IS NULL`, serviceID).Scan(&repoID, &installationID)
	return repoID, installationID, noRows(err)
}

// PushTarget is a live service whose repo and branch a push names. Whether
// it deploys is the caller's decision: AutoDeploy, ServiceType, and
// SameWorkspace (CTO-4).
type PushTarget struct {
	ServiceID      string
	InstallationID *int64
	// SameWorkspace: the installation is neither removed nor suspended and
	// belongs to the workspace of the service's project.
	SameWorkspace bool
	AutoDeploy    bool
	ServiceType   string
}

// PushTargets lists the push targets of a repo's branch and, inside InTx,
// locks their service rows until the transaction ends, in id order, so two
// deliveries for one service serialise. FOR NO KEY UPDATE is ClaimDeploy's
// lock: it does not block concurrent Deployment inserts.
func (s *Store) PushTargets(ctx context.Context, repoID int64, branch string) ([]PushTarget, error) {
	rows, err := s.db.Query(ctx,
		`SELECT s."id", s."githubInstallationId", COALESCE(i."workspaceId" = p."workspaceId", false), s."autoDeploy", s."serviceType"::text
		 FROM "Service" s JOIN "Project" p ON p."id" = s."projectId"
		 LEFT JOIN "GithubInstallation" i ON i."installationId" = s."githubInstallationId" AND i."removedAt" IS NULL AND i."suspendedAt" IS NULL
		 WHERE s."githubRepoId" = $1 AND s."branch" = $2 AND s."deletedAt" IS NULL
		 ORDER BY s."id" FOR NO KEY UPDATE OF s`, repoID, branch)
	return collect(rows, err, func(row pgx.Row) (PushTarget, error) {
		var t PushTarget
		err := row.Scan(&t.ServiceID, &t.InstallationID, &t.SameWorkspace, &t.AutoDeploy, &t.ServiceType)
		return t, err
	})
}

// PushSeen reports whether the service already has a push deployment of sha,
// in any status (the replay defence, CTO-9).
func (s *Store) PushSeen(ctx context.Context, serviceID, sha string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "Deployment"
		WHERE "serviceId" = $1 AND "trigger" = 'push' AND "commitSha" = $2)`, serviceID, sha).Scan(&ok)
	return ok, err
}

// RecentPushCount counts the push deployments created within window for
// services that use the installation (CTO-9's per-installation cap).
func (s *Store) RecentPushCount(ctx context.Context, installationID int64, window time.Duration) (int, error) {
	var n int
	err := s.db.QueryRow(ctx,
		`SELECT count(*)::int FROM "Deployment" d JOIN "Service" s ON s."id" = d."serviceId"
		 WHERE s."githubInstallationId" = $1 AND d."trigger" = 'push'
		   AND d."createdAt" > now() - $2::bigint * interval '1 millisecond'`,
		installationID, window.Milliseconds()).Scan(&n)
	return n, err
}

// Outcomes of a push for one service (LastPush.Outcome).
const (
	PushQueued          = "queued"
	PushSkippedCI       = "skipped_ci"
	PushDuplicateCommit = "duplicate_commit"
	PushRateLimited     = "rate_limited"
	PushAutoDeployOff   = "auto_deploy_off"
)

// LastPush is what became of the newest push to a service's branch. Sha is
// the full commit, Outcome one of the Push constants, DeploymentID set when
// one was queued.
type LastPush struct {
	Sha          string    `json:"sha"`
	Outcome      string    `json:"outcome"`
	DeploymentID *string   `json:"deploymentId"`
	At           time.Time `json:"at"`
}

// SetLastPush stores lp on a live service, unless a push that arrived later
// (At) is stored already (two deliveries can take the service's lock in the
// other order) or lp is a duplicate of the stored push's own commit, whose
// outcome still holds. A missing or deleted service is ErrNotFound. Only for a
// service whose workspace holds the installation that pushed (CTO-4, T1-2).
func (s *Store) SetLastPush(ctx context.Context, serviceID string, lp LastPush) error {
	lp.At = lp.At.UTC()
	b, err := json.Marshal(lp)
	if err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "lastPush" = CASE
		   WHEN ("lastPush"->>'at')::timestamptz > ($2::jsonb->>'at')::timestamptz THEN "lastPush"
		   WHEN $2::jsonb->>'outcome' = '`+PushDuplicateCommit+`' AND "lastPush"->>'sha' = $2::jsonb->>'sha' THEN "lastPush"
		   ELSE $2::jsonb END
		 WHERE "id" = $1 AND "deletedAt" IS NULL`, serviceID, string(b))
	return rowRequired(tag, err)
}

// RecordDelivery stores a webhook delivery. inserted is false, and nothing
// changes, when deliveryID was recorded before.
func (s *Store) RecordDelivery(ctx context.Context, deliveryID, event string, installationID *int64, outcome string) (inserted bool, err error) {
	tag, err := s.db.Exec(ctx,
		`INSERT INTO "GithubDelivery" ("deliveryId", "event", "installationId", "outcome")
		 VALUES ($1, $2, $3, $4) ON CONFLICT ("deliveryId") DO NOTHING`, deliveryID, event, installationID, outcome)
	return tag.RowsAffected() == 1, err
}

// SetDeliveryOutcome updates a recorded delivery; a missing one is ErrNotFound.
func (s *Store) SetDeliveryOutcome(ctx context.Context, deliveryID, outcome string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "GithubDelivery" SET "outcome" = $2 WHERE "deliveryId" = $1`, deliveryID, outcome)
	return rowRequired(tag, err)
}

// PurgeDeliveries deletes deliveries received more than olderThan ago.
func (s *Store) PurgeDeliveries(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM "GithubDelivery" WHERE "receivedAt" < now() - $1::bigint * interval '1 millisecond'`,
		olderThan.Milliseconds())
	return tag.RowsAffected(), err
}
