package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lucsky/cuid"
)

var deploymentCols = `"id", "serviceId", "commitSha", "image", "status"::text, "containerId", "hostPort", "containerPort", "runtimeUrl", "volumePath", "createdAt", "updatedAt", "stoppedAt", "builder", "buildInfo", "warnings", "builtCommitSha", "trigger", "commitMessage", "commitAuthor", "sourceRepo", ` + containerStateCols

func scanDeployment(row pgx.Row) (Deployment, error) {
	var d Deployment
	var stopped, stateAt *time.Time
	var info []byte
	err := row.Scan(&d.ID, &d.ServiceID, &d.CommitSha, &d.Image, &d.Status, &d.ContainerID,
		&d.HostPort, &d.ContainerPort, &d.RuntimeURL, &d.VolumePath, &d.CreatedAt.Time, &d.UpdatedAt.Time, &stopped,
		&d.Builder, &info, &d.Warnings, &d.BuiltCommitSha,
		&d.Trigger, &d.CommitMessage, &d.CommitAuthor, &d.SourceRepo,
		&d.ContainerState, &d.ContainerExitCode, &stateAt)
	if stateAt != nil {
		d.ContainerStateAt = &Timestamp{*stateAt}
	}
	if stopped != nil {
		d.StoppedAt = &Timestamp{*stopped}
	}
	if info != nil {
		d.BuildInfo = json.RawMessage(info)
	}
	if d.Warnings == nil {
		d.Warnings = []string{}
	}
	return d, noRows(err)
}

// CreateDeployment inserts a queued manual deployment. "updatedAt" has no DB default
// (Prisma set it in app code), so it is set explicitly. A missing or
// soft-deleted service yields ErrNotFound and inserts nothing.
func (s *Store) CreateDeployment(ctx context.Context, serviceID, commitSha string) (Deployment, error) {
	return s.insertDeployment(ctx, QueueInput{ServiceID: serviceID, Ref: commitSha, Trigger: TriggerManual})
}

// maxCommitText is the most characters kept of a commit's title or author.
const maxCommitText = 200

// commitText makes text from a commit, written by whoever can push, safe to
// store and show: its first line with something visible, without control,
// bidirectional-override, zero-width and tag characters or invalid UTF-8, cut
// to maxCommitText characters. nil when nothing is left.
func commitText(s *string) *string {
	if s == nil {
		return nil
	}
	for line := range strings.FieldsFuncSeq(*s, func(r rune) bool { return r == '\r' || r == '\n' }) {
		line = strings.TrimSpace(strings.Map(commitRune, strings.ToValidUTF8(line, "")))
		if !strings.ContainsFunc(line, visibleRune) {
			continue
		}
		if rs := []rune(line); len(rs) > maxCommitText {
			line = strings.TrimSpace(string(rs[:maxCommitText]))
		}
		return &line
	}
	return nil
}

// commitRune is a strings.Map function. The zero-width joiner stays: emoji
// are made with it.
func commitRune(r rune) rune {
	switch {
	case r == '\t':
		return ' '
	case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == '\u2028', r == '\u2029',
		r == '\u200b', r == '\u2060', r == '\ufeff', r >= 0xE0000 && r <= 0xE007F:
		return -1
	}
	return r
}

// visibleRune is false for spaces and for what only changes its neighbours
// (joiners, variation selectors, accents).
func visibleRune(r rune) bool {
	return unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.Is(unicode.M, r)
}

// sourceRepoOf is the owner/name of service s's plain github.com URL, without
// .git and trailing slashes, else NULL. Never the URL: it can hold
// credentials (T4-5).
const sourceRepoOf = `(regexp_match(regexp_replace(s."repoUrl", '(\.git)?/*$', '', 'i'),
		        '^https://github\.com/([A-Za-z0-9_-]+/[A-Za-z0-9._-]+)$', 'i'))[1]`

func (s *Store) insertDeployment(ctx context.Context, in QueueInput) (Deployment, error) {
	var created *time.Time
	if !in.CreatedAt.IsZero() {
		created = &in.CreatedAt
	}
	return scanDeployment(s.db.QueryRow(ctx,
		`INSERT INTO "Deployment" ("id", "serviceId", "commitSha", "status", "trigger", "commitMessage", "commitAuthor", "sourceRepo", "createdAt", "updatedAt")
		 SELECT $1, s."id", $3, 'queued', $4, $5, $6, `+sourceRepoOf+`, COALESCE($7, LOCALTIMESTAMP(3)), now() FROM "Service" s
		 WHERE s."id" = $2 AND s."deletedAt" IS NULL RETURNING `+deploymentCols,
		cuid.New(), in.ServiceID, in.Ref, in.Trigger, commitText(in.CommitMessage), commitText(in.CommitAuthor), created))
}

// QueueInput is one deployment to queue. Ref is the requested revision
// ("commitSha"), Event the outbox event type (EventBuildRequested, or
// EventDeployRequested when nothing is built), Trigger TriggerManual or
// TriggerPush. CommitMessage and CommitAuthor are stored through commitText.
type QueueInput struct {
	ServiceID, Ref, Event, Trigger string
	CommitMessage, CommitAuthor    *string
	// CreatedAt is when a push arrived (Now), which orders deployments; zero
	// means the start of the transaction.
	CreatedAt time.Time
}

// QueueDeployment inserts a queued deployment and the outbox event that
// starts its workflow. Call it on the store InTx passes, so both are written
// or neither. A missing or soft-deleted service is ErrNotFound.
func (s *Store) QueueDeployment(ctx context.Context, in QueueInput) (Deployment, error) {
	d, err := s.insertDeployment(ctx, in)
	if err != nil {
		return Deployment{}, err
	}
	if _, err := s.CreateOutboxEvent(ctx, in.Event, map[string]string{"deploymentId": d.ID}); err != nil {
		return Deployment{}, err
	}
	return d, nil
}

const supersededPush = "Superseded by a newer push"

// supersededByPush is the warning of a push deployment a newer push replaced.
func supersededByPush(sha string) string {
	return supersededPush + " (" + sha[:min(7, len(sha))] + ")."
}

// WithoutPushCommit is a deployment warning without the commit of another
// deployment that supersededByPush names.
func WithoutPushCommit(warning string) string {
	if strings.HasPrefix(warning, supersededPush+" (") {
		return supersededPush + "."
	}
	return warning
}

const supersededByManual = "Superseded by a newer deployment."

// SupersedeQueuedPush marks the service's queued push deployments failed
// with a "Superseded by a newer push" warning (AddDeploymentWarning's cap and
// dedupe rules) and returns how many (CTO-5). Queued covers a built row
// waiting for ClaimDeploy, too: MarkBuilt returns rows to queued. Building
// rows and manual deployments are untouched, and so is a row that is not
// older than arrived, the new push's QueueInput.CreatedAt: a delivery that
// arrived later but took the service lock first, or committed while this one
// was retried, is newer, exactly as supersededBy orders them (reviews T1-1,
// T6-3). Call it in the transaction that holds the service's lock (PushTargets), before
// QueueDeployment; ClaimDeploy takes the same lock.
func (s *Store) SupersedeQueuedPush(ctx context.Context, serviceID, newSha string, arrived time.Time) (int, error) {
	return s.failQueuedPush(ctx, serviceID, supersededByPush(newSha), &arrived)
}

const pushSettingsChanged = "Not deployed: the service's repository, branch or auto-deploy setting changed after this push."

// CancelQueuedPush marks all of the service's queued push deployments failed
// because the settings they were queued for changed (Plan 5 gate G-3). Like
// SupersedeQueuedPush it needs the service's lock and leaves building rows
// and manual deployments alone.
func (s *Store) CancelQueuedPush(ctx context.Context, serviceID string) error {
	_, err := s.failQueuedPush(ctx, serviceID, pushSettingsChanged, nil)
	return err
}

// failQueuedPush fails the queued push deployments older than before (nil:
// all of them) with a warning.
func (s *Store) failQueuedPush(ctx context.Context, serviceID, warning string, before *time.Time) (int, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "status" = 'failed', "updatedAt" = now(),
		        "warnings" = CASE WHEN jsonb_array_length("warnings") < $4
		                           AND NOT "warnings" @> jsonb_build_array(left($2::text, $3))
		                     THEN "warnings" || to_jsonb(left($2::text, $3)) ELSE "warnings" END
		 WHERE "serviceId" = $1 AND "trigger" = 'push' AND "status" = 'queued'
		   AND ($5::timestamp IS NULL OR "createdAt" < $5)`,
		serviceID, warning, MaxDeploymentWarningChars, MaxDeploymentWarnings, before)
	return int(tag.RowsAffected()), err
}

func (s *Store) GetDeployment(ctx context.Context, id string) (Deployment, error) {
	return scanDeployment(s.db.QueryRow(ctx, `SELECT `+deploymentCols+` FROM "Deployment" WHERE "id" = $1`, id))
}

func (s *Store) DeploymentExists(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "Deployment" WHERE "id" = $1)`, id).Scan(&ok)
	return ok, err
}

// HasOtherStartedDeployment reports whether the service has a deployment
// other than exceptID whose status is not queued (started, or ended without
// starting), so it may have started a managed database on the service's
// volume (Plan 4 P2-4, SEC-1). Counting a queued → failed deployment that
// never ran is the conservative direction: the stored password is kept. Statuses
// never return to queued after building or deploying except through
// MarkBuilt, which managed services never run.
func (s *Store) HasOtherStartedDeployment(ctx context.Context, serviceID, exceptID string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "Deployment"
		WHERE "serviceId" = $1 AND "id" <> $2 AND "status" <> 'queued'::"DeploymentStatus")`, serviceID, exceptID).Scan(&ok)
	return ok, err
}

// ListDeployments returns the 50 newest deployments, optionally for one service.
func (s *Store) ListDeployments(ctx context.Context, serviceID string) ([]Deployment, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+deploymentCols+` FROM "Deployment" WHERE ($1 = '' OR "serviceId" = $1)
		 ORDER BY "createdAt" DESC, "id" DESC LIMIT 50`, serviceID)
	return collect(rows, err, scanDeployment)
}

// ClaimDeployment moves a deployment from one status to another. Only one
// concurrent caller gets true.
func (s *Store) ClaimDeployment(ctx context.Context, id, from, to string) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "status" = $3::"DeploymentStatus", "updatedAt" = now()
		 WHERE "id" = $1 AND "status" = $2::"DeploymentStatus"`, id, from, to)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ClaimResult is the outcome of ClaimDeploy.
type ClaimResult int

const (
	ClaimLost ClaimResult = iota // nothing to do: the row is gone or not queued, its service is deleted, or a newer deployment overtook it (now marked failed)
	ClaimWon                     // the row is now (or already was) deploying
	ClaimBusy                    // another deployment of the service is deploying: retry later
)

// DeployingStaleAfter bounds how long a deploying row can block its service
// (a run killed without cleanup). Nothing refreshes updatedAt while a row is
// deploying, so it must exceed the longest legitimate deploy phase: every
// activity between a won ClaimDeploy and MarkDeployed/MarkFailed, with all
// retries, backoff and the failure cleanup (about 3h29m from the activity
// options; TestDeployingStaleWindowExceedsDeployPhase in internal/workflows
// pins it, STAFF-3).
const DeployingStaleAfter = 4 * time.Hour

// ClaimDeploy is the service-scoped queued -> deploying claim. One transaction
// locks the service row with FOR NO KEY UPDATE, which serialises the claims of
// one service (other services are unaffected) but, unlike FOR UPDATE, does not
// block the FOR KEY SHARE that Deployment inserts take on the Service foreign
// key. A row already deploying is this deployment's own
// retry or resumed run and wins again. A queued deployment that a newer one
// of the service overtook (supersededBy) is marked failed with a
// warning and lost (Plan 5 Q1 ruling), before the busy check so it never
// waits behind the newer one. Otherwise a queued row wins unless another
// deployment of the service is deploying and was updated within
// DeployingStaleAfter.
func (s *Store) ClaimDeploy(ctx context.Context, id string) (ClaimResult, error) {
	res := ClaimLost
	err := s.InTx(ctx, func(tx *Store) error {
		var serviceID string
		if err := tx.db.QueryRow(ctx, `SELECT "serviceId" FROM "Deployment" WHERE "id" = $1`, id).Scan(&serviceID); err != nil {
			if noRows(err) == ErrNotFound {
				return nil
			}
			return err
		}
		var deleted bool
		if err := tx.db.QueryRow(ctx,
			`SELECT "deletedAt" IS NOT NULL FROM "Service" WHERE "id" = $1 FOR NO KEY UPDATE`, serviceID).Scan(&deleted); err != nil {
			return err
		}
		if deleted {
			return nil // a deleted service must not start a container; teardown owns it
		}
		var status string
		if err := tx.db.QueryRow(ctx, `SELECT "status"::text FROM "Deployment" WHERE "id" = $1`, id).Scan(&status); err != nil {
			return err
		}
		switch status {
		case StatusDeploying:
			res = ClaimWon
			return nil
		case StatusQueued:
		default:
			return nil
		}
		warning, err := tx.supersededBy(ctx, id)
		if err != nil {
			return err
		}
		if warning != "" {
			if err := tx.AddDeploymentWarning(ctx, id, warning); err != nil {
				return err
			}
			return tx.SetDeploymentStatus(ctx, id, StatusFailed)
		}
		var busy bool
		if err := tx.db.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM "Deployment" WHERE "serviceId" = $1 AND "id" <> $2
			   AND "status" = 'deploying' AND "updatedAt" > now() - $3::bigint * interval '1 second')`,
			serviceID, id, int64(DeployingStaleAfter/time.Second)).Scan(&busy); err != nil {
			return err
		}
		if busy {
			res = ClaimBusy
			return nil
		}
		if _, err := tx.db.Exec(ctx,
			`UPDATE "Deployment" SET "status" = 'deploying', "updatedAt" = now() WHERE "id" = $1`, id); err != nil {
			return err
		}
		res = ClaimWon
		return nil
	})
	if err != nil {
		return ClaimLost, err
	}
	return res, nil
}

// supersededBy returns the warning for a deployment that must not run any
// more, "" otherwise. A push deployment loses when a newer
// deployment of its service, of either trigger, is deployed (retired
// included) or deploying and updated within DeployingStaleAfter (a row left
// by a killed run neither blocks nor supersedes). Newer is arrival order at Infra
// Pilot ("createdAt", then "id"), not commit order. A newer queued, building
// or failed row does not count: it deploys later, or never did.
//
// A manual deployment of a branch tip (its ref is not a commit id) loses only
// to a newer push that is deployed: it may have cloned the commit before that
// push (Plan 5 gate G-1). While such a push is deploying it waits (ClaimBusy),
// since the push may fail. One that names a commit never loses, so a rollback
// always runs.
func (s *Store) supersededBy(ctx context.Context, id string) (string, error) {
	var trigger, sha string
	err := s.db.QueryRow(ctx,
		`SELECT n."trigger", n."commitSha" FROM "Deployment" d JOIN "Deployment" n ON n."serviceId" = d."serviceId"
		 WHERE d."id" = $1
		   AND CASE WHEN d."trigger" = 'push' THEN n."status" = 'deployed'
		                 OR (n."status" = 'deploying' AND n."updatedAt" > now() - $2::bigint * interval '1 second')
		            ELSE d."commitSha" !~* '^[0-9a-f]{7,64}$' AND n."trigger" = 'push' AND n."status" = 'deployed' END
		   AND (n."createdAt", n."id") > (d."createdAt", d."id")
		 ORDER BY n."createdAt" DESC, n."id" DESC LIMIT 1`, id, int64(DeployingStaleAfter/time.Second)).Scan(&trigger, &sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if trigger == TriggerPush {
		return supersededByPush(sha), nil
	}
	return supersededByManual, nil
}

func (s *Store) SetDeploymentStatus(ctx context.Context, id, status string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "status" = $2::"DeploymentStatus", "updatedAt" = now() WHERE "id" = $1`,
		id, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkBuilt stores the pushed image, the builder ("dockerfile" or
// "railpack"; "" stores NULL) and the build info JSON (nil stores NULL), and
// returns the deployment to queued for the deploy step (the same transition
// the Node worker used).
func (s *Store) MarkBuilt(ctx context.Context, id, image string, builder string, info json.RawMessage) error {
	var infoArg *string
	if info != nil {
		v := string(info)
		infoArg = &v
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "image" = $2, "builder" = NULLIF($3, ''), "buildInfo" = $4::jsonb,
		        "status" = 'queued', "updatedAt" = now()
		 WHERE "id" = $1`,
		id, image, builder, infoArg)
	return rowRequired(tag, err)
}

// builtCommitRe matches a full git object name (SHA-1 or SHA-256).
var builtCommitRe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// SetBuiltCommitSha stores the commit a build checked out (PROD-3). sha is
// lower-cased and must be a full hex object name; anything else is an error
// and stores nothing. A missing deployment is ErrNotFound.
func (s *Store) SetBuiltCommitSha(ctx context.Context, id, sha string) error {
	sha = strings.ToLower(sha)
	if !builtCommitRe.MatchString(sha) {
		return fmt.Errorf("built commit is not a full hex commit id")
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "builtCommitSha" = $2, "updatedAt" = now() WHERE "id" = $1`, id, sha)
	return rowRequired(tag, err)
}

// MaxDeploymentWarnings and MaxDeploymentWarningChars bound a deployment's
// warnings (Plan 4 Task 8, Task 1 review SEC-4).
const (
	MaxDeploymentWarnings     = 20
	MaxDeploymentWarningChars = 500
)

// AddDeploymentWarning appends msg, cut to MaxDeploymentWarningChars
// characters, to the deployment's warnings (a JSON array of strings). Once
// the deployment holds MaxDeploymentWarnings warnings, or when the same text
// is already there (an activity retry repeats its warning), nothing is added
// and nil is returned. A missing deployment is ErrNotFound. Callers pass
// fixed wording and numbers only, never env values or paths.
func (s *Store) AddDeploymentWarning(ctx context.Context, id, msg string) error {
	var exists bool
	err := s.db.QueryRow(ctx,
		`WITH upd AS (
		   UPDATE "Deployment" SET "warnings" = "warnings" || to_jsonb(left($2::text, $3)), "updatedAt" = now()
		   WHERE "id" = $1 AND jsonb_array_length("warnings") < $4
		     AND NOT "warnings" @> jsonb_build_array(left($2::text, $3))
		   RETURNING 1)
		 SELECT EXISTS (SELECT 1 FROM "Deployment" WHERE "id" = $1)`,
		id, msg, MaxDeploymentWarningChars, MaxDeploymentWarnings).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

// RemoveDeploymentWarning removes every warning of the deployment equal to
// msg (as stored: cut like AddDeploymentWarning); a text it does not hold
// is a no-op. A missing deployment is ErrNotFound. Part 2 gate PROD-5: the
// port-discovery warning replaces the image's EXPOSE warning for the port
// it routed to.
func (s *Store) RemoveDeploymentWarning(ctx context.Context, id, msg string) error {
	var exists bool
	err := s.db.QueryRow(ctx,
		`WITH upd AS (
		   UPDATE "Deployment" SET "warnings" = COALESCE(
		       (SELECT jsonb_agg(w ORDER BY n) FROM jsonb_array_elements("warnings") WITH ORDINALITY AS e(w, n)
		         WHERE w <> to_jsonb(left($2::text, $3))), '[]'::jsonb),
		     "updatedAt" = now()
		   WHERE "id" = $1 AND "warnings" @> jsonb_build_array(left($2::text, $3))
		   RETURNING 1)
		 SELECT EXISTS (SELECT 1 FROM "Deployment" WHERE "id" = $1)`,
		id, msg, MaxDeploymentWarningChars).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

// MarkFailed records a failed deployment unless it already reached a final
// state (deployed or failed). It returns true only when a row changed; a
// missing row and a final row both give (false, nil).
func (s *Store) MarkFailed(ctx context.Context, id string) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "status" = 'failed', "updatedAt" = now()
		 WHERE "id" = $1 AND "status" NOT IN ('deployed', 'failed')`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// rowRequired maps an UPDATE that matched no row to ErrNotFound.
func rowRequired(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type DeployedInfo struct {
	ContainerID   string
	HostPort      *int // only for managed DBs exposed on 127.0.0.1 in dev
	ContainerPort int
	RuntimeURL    *string // nil for managed DBs (no HTTP route)
	VolumePath    *string // managed DB volume name; nil keeps the stored value
}

func (s *Store) MarkDeployed(ctx context.Context, id string, info DeployedInfo) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "Deployment"
		 SET "containerId" = $2, "hostPort" = $3, "containerPort" = $4, "runtimeUrl" = $5,
		     "volumePath" = COALESCE($6, "volumePath"), "status" = 'deployed', "updatedAt" = now()
		 WHERE "id" = $1`,
		id, info.ContainerID, info.HostPort, info.ContainerPort, info.RuntimeURL, info.VolumePath)
	return rowRequired(tag, err)
}

// UsedHostPorts lists host ports held by deployments whose container still runs.
func (s *Store) UsedHostPorts(ctx context.Context) ([]int, error) {
	rows, err := s.db.Query(ctx,
		`SELECT "hostPort" FROM "Deployment" WHERE "hostPort" IS NOT NULL AND "stoppedAt" IS NULL ORDER BY "hostPort"`)
	return collect(rows, err, func(row pgx.Row) (int, error) {
		var p int
		err := row.Scan(&p)
		return p, err
	})
}

// MarkStopped records that these deployments' containers were removed.
func (s *Store) MarkStopped(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Exec(ctx,
		`UPDATE "Deployment" SET "stoppedAt" = now(), "updatedAt" = now()
		 WHERE "id" = ANY($1) AND "stoppedAt" IS NULL`, ids)
	return err
}

// ListLiveDeployments returns a service's deployments that still own a
// container, except exceptID.
func (s *Store) ListLiveDeployments(ctx context.Context, serviceID, exceptID string) ([]Deployment, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+deploymentCols+` FROM "Deployment"
		 WHERE "serviceId" = $1 AND "id" <> $2 AND "containerId" IS NOT NULL AND "stoppedAt" IS NULL
		 ORDER BY "createdAt"`, serviceID, exceptID)
	return collect(rows, err, scanDeployment)
}

// LastDeployedImage returns the image of the service's last deployed
// deployment: the running one first, else the newest retired one (Plan 4
// Task 13: a legacy docker service's conversion reads its EXPOSEd ports).
// ErrNotFound when the service never deployed.
func (s *Store) LastDeployedImage(ctx context.Context, serviceID string) (string, error) {
	var image string
	err := s.db.QueryRow(ctx,
		`SELECT "image" FROM "Deployment"
		 WHERE "serviceId" = $1 AND "status" = 'deployed' AND "image" IS NOT NULL AND "image" <> ''
		 ORDER BY ("stoppedAt" IS NULL) DESC, "createdAt" DESC, "id" DESC LIMIT 1`, serviceID).Scan(&image)
	return image, noRows(err)
}

// ListRunningDeployments returns deployed, not-stopped deployments with a
// container: the ones whose logs should be streamed.
func (s *Store) ListRunningDeployments(ctx context.Context) ([]Deployment, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+deploymentCols+` FROM "Deployment"
		 WHERE "status" = 'deployed' AND "containerId" IS NOT NULL AND "stoppedAt" IS NULL
		 ORDER BY "createdAt"`)
	return collect(rows, err, scanDeployment)
}

// ListRunningProjectIDs returns the distinct projects that have a running
// deployment (as in ListRunningDeployments) of a service that is not
// soft-deleted. The worker reattaches nginx to their networks at startup.
func (s *Store) ListRunningProjectIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT DISTINCT s."projectId" FROM "Deployment" d JOIN "Service" s ON s."id" = d."serviceId"
		 WHERE d."status" = 'deployed' AND d."containerId" IS NOT NULL AND d."stoppedAt" IS NULL
		   AND s."deletedAt" IS NULL
		 ORDER BY s."projectId"`)
	return collect(rows, err, func(row pgx.Row) (string, error) {
		var id string
		return id, row.Scan(&id)
	})
}

// Job is everything the deploy workflow needs about one deployment.
type Job struct {
	DeploymentID string
	Status       string
	CommitSha    string
	Image        *string // the built (or pulled) image of this deployment
	VolumePath   *string
	ServiceID    string
	ServiceType  string
	RepoURL      *string
	Branch       string
	ProjectID    string
	Settings     ServiceSettings
	SourceImage  *string  // the service's "image" setting (TypeImage services)
	Providers    []string // string elements of buildInfo.providers, in order; [] when none
	// ServiceName and Slug feed the system variables (Plan 4 P2-2:
	// INFRAPILOT_SERVICE_NAME, INFRAPILOT_PRIVATE_DOMAIN). A job recorded in
	// a workflow history before P2-2 has neither; the activities then read
	// them again from the store.
	ServiceName string
	Slug        string
	// GitCommitSha is the commit the build checked out (BuildOutput.CommitSha,
	// set by the workflow's build step; never read from the database): ""
	// until a build ran. CommitSha is the requested ref (a branch name, HEAD
	// or a commit).
	GitCommitSha string `json:",omitempty"`
	// GithubRepoID and GithubInstallationID are the service's GitHub link
	// (Plan 5; see ServiceGithubAccess), 0 when unset. A repo id with
	// installation 0 is revoked access, never an anonymous clone. Ids only,
	// never a credential: a Job is stored in workflow histories.
	GithubRepoID         int64 `json:",omitempty"`
	GithubInstallationID int64 `json:",omitempty"`
}

// GetJob returns ErrNotFound for a deployment whose service is soft-deleted, so
// no build or deploy step acts on it.
func (s *Store) GetJob(ctx context.Context, id string) (Job, error) {
	var j Job
	dest := append([]any{&j.DeploymentID, &j.Status, &j.CommitSha, &j.Image, &j.VolumePath,
		&j.ServiceID, &j.ServiceType, &j.RepoURL, &j.Branch, &j.ProjectID, &j.Providers, &j.ServiceName, &j.Slug,
		&j.GithubRepoID, &j.GithubInstallationID},
		settingsDest(&j.Settings)...)
	err := s.db.QueryRow(ctx,
		`SELECT d."id", d."status"::text, d."commitSha", d."image", d."volumePath",
		        s."id", s."serviceType"::text, s."repoUrl", s."branch", s."projectId",
		        CASE WHEN jsonb_typeof(d."buildInfo"->'providers') = 'array'
		             THEN ARRAY(SELECT e #>> '{}'
		                        FROM jsonb_array_elements(d."buildInfo"->'providers') WITH ORDINALITY AS p(e, n)
		                        WHERE jsonb_typeof(e) = 'string' ORDER BY n)
		             ELSE '{}'::text[] END,
		        s."name", s."slug", `+githubAccessCols+`,
		        `+settingsColsOf("s")+`
		 FROM "Deployment" d JOIN "Service" s ON s."id" = d."serviceId" `+githubAccessJoin+`
		 WHERE d."id" = $1 AND s."deletedAt" IS NULL`, id).
		Scan(dest...)
	if j.Providers == nil {
		j.Providers = []string{}
	}
	j.SourceImage = j.Settings.Image
	return j, noRows(err)
}

// deploymentsFor reads deployments of live services with the roles of $1 on
// them.
var deploymentsFor = withReach("$1") + `SELECT ` + deploymentRole("rp", "rs", "rd") + `, COALESCE(` + serviceRole("rp", "rs") + `, ''), COALESCE(` +
	projectRole("rp") + `, ''), ` + deploymentCols + `
	FROM "Deployment" CROSS JOIN LATERAL
	  (SELECT v."id" AS "sid", v."projectId" AS "pid" FROM "Service" v WHERE v."id" = "Deployment"."serviceId" AND v."deletedAt" IS NULL) s ` +
	onReach("rp", LevelProject, `s."pid"`) + onReach("rs", LevelService, `s."sid"`) + onReach("rd", LevelDeployment, `"Deployment"."id"`)

func scanDeploymentFor(row pgx.Row) (Deployment, error) {
	var role *Role
	var service, project Role
	d, err := scanDeployment(&prefixed{row, []any{&role, &service, &project}})
	if err != nil {
		return Deployment{}, err
	}
	if role == nil {
		return Deployment{}, ErrNotFound
	}
	d.Role, d.ServiceRole, d.ProjectRole = *role, service, project
	return d, nil
}

// GetDeploymentFor returns a deployment of a live service. ErrNotFound for
// who cannot see it, ErrRoleForbidden for a role below minRole.
func (s *Store) GetDeploymentFor(ctx context.Context, id, userID string, minRole Role) (Deployment, error) {
	d, err := scanDeploymentFor(s.db.QueryRow(ctx, deploymentsFor+`WHERE "Deployment"."id" = $2`, userID, id))
	if err != nil {
		return Deployment{}, err
	}
	if err := allow(&d.Role, minRole); err != nil {
		return Deployment{}, err
	}
	return d, nil
}

// ListDeploymentsFor returns the 50 newest deployments the user can see,
// optionally for one service.
func (s *Store) ListDeploymentsFor(ctx context.Context, userID, serviceID string) ([]Deployment, error) {
	// The ids first: the roles are then read for 50 rows, not for all.
	rows, err := s.db.Query(ctx, deploymentsFor+`WHERE "Deployment"."id" IN (
		   SELECT x."id" FROM (
		     SELECT d."id", d."createdAt" FROM "Deployment" d JOIN "Service" s ON s."id" = d."serviceId" AND s."deletedAt" IS NULL
		     WHERE ($2 = '' OR d."serviceId" = $2) AND d."serviceId" IN `+servicesOf("$1", RoleViewer)+`
		    UNION
		     SELECT d."id", d."createdAt" FROM `+access("$1")+` a JOIN "Deployment" d ON d."id" = a."deploymentId"
		     JOIN "Service" s ON s."id" = d."serviceId" AND s."deletedAt" IS NULL
		     WHERE ($2 = '' OR d."serviceId" = $2)
		   ) x ORDER BY x."createdAt" DESC, x."id" DESC LIMIT 50)
		 ORDER BY "createdAt" DESC, "id" DESC`, userID, serviceID)
	return collect(rows, err, scanDeploymentFor)
}
