package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

// ErrInstallationLinked: another Infra Pilot user holds the installation (CTO-4).
var ErrInstallationLinked = errors.New("installation linked to another user")

// MarkInstallation states, named after GitHub's installation webhook actions.
const (
	InstallationRemoved     = "removed"
	InstallationSuspended   = "suspended"
	InstallationUnsuspended = "unsuspended"
)

// GithubInstallation is a GitHub App installation linked to one user. It
// never holds a credential (CTO-2).
type GithubInstallation struct {
	ID                   string
	UserID               string
	InstallationID       int64
	AccountLogin         string
	AccountType          string
	LinkedByLogin        string
	LinkedByGithubUserID int64
	SuspendedAt          *Timestamp
	RemovedAt            *Timestamp
}

const installationCols = `"id", "userId", "installationId", "accountLogin", "accountType", "linkedByLogin", "linkedByGithubUserId", "suspendedAt", "removedAt"`

func scanInstallation(row pgx.Row) (GithubInstallation, error) {
	var g GithubInstallation
	var suspended, removed *time.Time
	err := row.Scan(&g.ID, &g.UserID, &g.InstallationID, &g.AccountLogin, &g.AccountType,
		&g.LinkedByLogin, &g.LinkedByGithubUserID, &suspended, &removed)
	if suspended != nil {
		g.SuspendedAt = &Timestamp{*suspended}
	}
	if removed != nil {
		g.RemovedAt = &Timestamp{*removed}
	}
	return g, noRows(err)
}

// LinkInstallation links in.InstallationID to userID (the ID, UserID and
// timestamps of in are ignored). Relinking by the same user updates the
// logins and clears suspendedAt and removedAt. While another user holds it
// the answer is ErrInstallationLinked and nothing changes (CTO-4); nobody
// holds a removed installation, and removing one already nulled it on every
// service, so another user may link it. The caller has verified with GitHub
// that the user can access the installation.
func (s *Store) LinkInstallation(ctx context.Context, userID string, in GithubInstallation) error {
	tag, err := s.db.Exec(ctx,
		`INSERT INTO "GithubInstallation" AS g ("id", "userId", "installationId", "accountLogin", "accountType",
		        "linkedByGithubUserId", "linkedByLogin", "updatedAt")
		 VALUES ($1, $2, $3, $4, $5, $6, $7, now())
		 ON CONFLICT ("installationId") DO UPDATE
		 SET "userId" = EXCLUDED."userId", "accountLogin" = EXCLUDED."accountLogin", "accountType" = EXCLUDED."accountType",
		     "linkedByGithubUserId" = EXCLUDED."linkedByGithubUserId", "linkedByLogin" = EXCLUDED."linkedByLogin",
		     "suspendedAt" = NULL, "removedAt" = NULL, "updatedAt" = now()
		 WHERE g."userId" = EXCLUDED."userId" OR g."removedAt" IS NOT NULL`,
		cuid.New(), userID, in.InstallationID, in.AccountLogin, in.AccountType, in.LinkedByGithubUserID, in.LinkedByLogin)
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

// ListInstallationsForUser returns the user's installations that are not
// removed (suspended ones included), oldest first.
func (s *Store) ListInstallationsForUser(ctx context.Context, userID string) ([]GithubInstallation, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+installationCols+` FROM "GithubInstallation"
		 WHERE "userId" = $1 AND "removedAt" IS NULL ORDER BY "createdAt", "id"`, userID)
	return collect(rows, err, scanInstallation)
}

// InstallationForUser returns one of the user's installations (suspended ones
// included). A missing, removed or other user's installation is ErrNotFound.
func (s *Store) InstallationForUser(ctx context.Context, userID string, installationID int64) (GithubInstallation, error) {
	return scanInstallation(s.db.QueryRow(ctx,
		`SELECT `+installationCols+` FROM "GithubInstallation"
		 WHERE "userId" = $1 AND "installationId" = $2 AND "removedAt" IS NULL`, userID, installationID))
}

// UnlinkInstallation disconnects one of the user's installations: it is
// marked removed and its services lose githubInstallationId only, keeping
// githubRepoId and the repo URL (CTO-8). ErrNotFound like InstallationForUser.
// One statement, so it is atomic with and without InTx.
func (s *Store) UnlinkInstallation(ctx context.Context, userID string, installationID int64) error {
	var n int
	err := s.db.QueryRow(ctx,
		`WITH inst AS (
		   UPDATE "GithubInstallation" SET "removedAt" = now(), "updatedAt" = now()
		   WHERE "userId" = $1 AND "installationId" = $2 AND "removedAt" IS NULL
		   RETURNING "installationId"),
		 svc AS (
		   UPDATE "Service" SET "githubInstallationId" = NULL
		   WHERE "githubInstallationId" IN (SELECT "installationId" FROM inst))
		 SELECT count(*)::int FROM inst`, userID, installationID).Scan(&n)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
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
// ids clear the link, a nil repoURL keeps the stored one. The caller has
// checked that the installation is the service owner's (InstallationForUser).
// A missing or soft-deleted service, or an installation that was never
// linked, is ErrNotFound.
func (s *Store) SetServiceGithub(ctx context.Context, serviceID string, repoID, installationID *int64, repoURL *string, autoDeploy bool) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Service" SET "githubRepoId" = $2, "githubInstallationId" = $3,
		        "repoUrl" = COALESCE($4, "repoUrl"), "autoDeploy" = $5
		 WHERE "id" = $1 AND "deletedAt" IS NULL`, serviceID, repoID, installationID, repoURL, autoDeploy)
	if isForeignKeyViolation(err) {
		return ErrNotFound
	}
	return rowRequired(tag, err)
}

// PushTarget is a live service whose repo and branch a push names. Whether
// it deploys is the caller's decision: AutoDeploy, ServiceType, and
// InstallationOwner == OwnerUserID (CTO-4).
type PushTarget struct {
	ServiceID         string
	OwnerUserID       string
	InstallationID    *int64
	InstallationOwner *string // nil without a live installation
	AutoDeploy        bool
	ServiceType       string
}

// PushTargets lists the push targets of a repo's branch and, inside InTx,
// locks their service rows until the transaction ends, in id order, so two
// deliveries for one service serialise. FOR NO KEY UPDATE is ClaimDeploy's
// lock: it does not block concurrent Deployment inserts.
func (s *Store) PushTargets(ctx context.Context, repoID int64, branch string) ([]PushTarget, error) {
	rows, err := s.db.Query(ctx,
		`SELECT s."id", p."ownerUserId", s."githubInstallationId", i."userId", s."autoDeploy", s."serviceType"::text
		 FROM "Service" s JOIN "Project" p ON p."id" = s."projectId"
		 LEFT JOIN "GithubInstallation" i ON i."installationId" = s."githubInstallationId" AND i."removedAt" IS NULL
		 WHERE s."githubRepoId" = $1 AND s."branch" = $2 AND s."deletedAt" IS NULL
		 ORDER BY s."id" FOR NO KEY UPDATE OF s`, repoID, branch)
	return collect(rows, err, func(row pgx.Row) (PushTarget, error) {
		var t PushTarget
		err := row.Scan(&t.ServiceID, &t.OwnerUserID, &t.InstallationID, &t.InstallationOwner, &t.AutoDeploy, &t.ServiceType)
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
