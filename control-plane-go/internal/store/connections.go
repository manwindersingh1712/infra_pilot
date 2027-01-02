package store

import (
	"cmp"
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

const connCols = `"id", "sourceId", "targetId", "label", "createdAt"`

func scanConnection(row pgx.Row) (ServiceConnection, error) {
	var c ServiceConnection
	err := row.Scan(&c.ID, &c.SourceID, &c.TargetID, &c.Label, &c.CreatedAt.Time)
	return c, noRows(err)
}

// CreateConnection returns ErrConflict when the pair already exists.
func (s *Store) CreateConnection(ctx context.Context, sourceID, targetID string, label *string) (ServiceConnection, error) {
	c, err := scanConnection(s.db.QueryRow(ctx,
		`INSERT INTO "ServiceConnection" ("id", "sourceId", "targetId", "label") VALUES ($1, $2, $3, $4)
		 RETURNING `+connCols, cuid.New(), sourceID, targetID, label))
	if isUniqueViolation(err) {
		return ServiceConnection{}, ErrConflict
	}
	return c, err
}

// CreateConnectionFor connects two live services of ONE project, when the
// user's role on both is at least minRole. The ends are read first for the
// answer and checked again in the insert, so a concurrent soft delete or
// removed grant cannot slip in between. ErrNotFound: either end is missing,
// soft-deleted or not visible to the user, in a different project, or source ==
// target, without saying which. ErrRoleForbidden: both are visible, and the
// role on one is too low. ErrConflict: the pair exists.
func (s *Store) CreateConnectionFor(ctx context.Context, sourceID, targetID, userID string, minRole Role, label *string) (ServiceConnection, error) {
	_, sourceErr := s.GetServiceFor(ctx, sourceID, userID, minRole)
	_, targetErr := s.GetServiceFor(ctx, targetID, userID, minRole)
	if errors.Is(targetErr, ErrNotFound) { // a hidden end wins over a low role
		return ServiceConnection{}, ErrNotFound
	}
	if err := cmp.Or(sourceErr, targetErr); err != nil {
		return ServiceConnection{}, err
	}
	c, err := scanConnection(s.db.QueryRow(ctx,
		withReach("$5")+`INSERT INTO "ServiceConnection" ("id", "sourceId", "targetId", "label")
		 SELECT $1::text, a."id", b."id", $4::text
		 FROM "Service" a
		 JOIN "Service" b ON b."projectId" = a."projectId"`+
			onReach("rp", LevelProject, `a."projectId"`)+onReach("ra", LevelService, `a."id"`)+onReach("rb", LevelService, `b."id"`)+`
		 WHERE a."id" = $2 AND b."id" = $3 AND a."id" <> b."id"
		   AND a."deletedAt" IS NULL AND b."deletedAt" IS NULL
		   AND `+serviceRole("rp", "ra")+` IN `+rolesFrom(minRole)+`
		   AND `+serviceRole("rp", "rb")+` IN `+rolesFrom(minRole)+`
		 RETURNING `+connCols, cuid.New(), sourceID, targetID, label, userID))
	switch {
	case isUniqueViolation(err):
		return ServiceConnection{}, ErrConflict
	case isForeignKeyViolation(err): // a service was hard-deleted mid-statement
		return ServiceConnection{}, ErrNotFound
	}
	return c, err
}

// aliveIn matches live (not soft-deleted) services of project $1.
const aliveIn = `(SELECT "id" FROM "Service" WHERE "projectId" = $1 AND "deletedAt" IS NULL)`

// ListProjectConnections returns connections whose two ends are both live
// services of the project that the user can see. Legacy rows may link other projects or tenants; they
// are never returned, whichever end is in the project.
func (s *Store) ListProjectConnections(ctx context.Context, projectID, userID string) ([]ServiceConnection, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+connCols+` FROM "ServiceConnection"
		 WHERE "sourceId" IN `+aliveIn+` AND "targetId" IN `+aliveIn+`
		   AND "sourceId" IN `+servicesOf("$2", RoleViewer)+` AND "targetId" IN `+servicesOf("$2", RoleViewer)+`
		 ORDER BY "createdAt" ASC`, projectID, userID)
	return collect(rows, err, scanConnection)
}

// GetConnectionFor finds a connection whose two services are both live and
// visible to the user. Legacy rows may link two projects: the role must
// be at least minRole on both, else ErrRoleForbidden.
func (s *Store) GetConnectionFor(ctx context.Context, id, userID string, minRole Role) (ServiceConnection, error) {
	end := func(col string) string {
		return `(SELECT ` + serviceRole("rp", "rs") + ` FROM "Service" s` +
			onReach("rp", LevelProject, `s."projectId"`) + onReach("rs", LevelService, `s."id"`) + `WHERE s."id" = ` + col + ` AND s."deletedAt" IS NULL)`
	}
	var c ServiceConnection
	var source, target *Role
	err := s.db.QueryRow(ctx,
		withReach("$2")+`SELECT `+connCols+`, `+end(`"sourceId"`)+`, `+end(`"targetId"`)+` FROM "ServiceConnection" WHERE "id" = $1`, id, userID).
		Scan(&c.ID, &c.SourceID, &c.TargetID, &c.Label, &c.CreatedAt.Time, &source, &target)
	if err != nil {
		return ServiceConnection{}, noRows(err)
	}
	if source == nil || target == nil {
		return ServiceConnection{}, ErrNotFound
	}
	if err := errors.Join(allow(source, minRole), allow(target, minRole)); err != nil {
		return ServiceConnection{}, ErrRoleForbidden
	}
	return c, nil
}

func (s *Store) DeleteConnection(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM "ServiceConnection" WHERE "id" = $1`, id)
	return err
}

// ListSourceEdges returns [source, target] pairs whose two ends are both live
// services of the project.
func (s *Store) ListSourceEdges(ctx context.Context, projectID string) ([][2]string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT "sourceId", "targetId" FROM "ServiceConnection"
		 WHERE "sourceId" IN `+aliveIn+` AND "targetId" IN `+aliveIn+`
		 ORDER BY "createdAt" ASC`, projectID)
	return collect(rows, err, func(row pgx.Row) ([2]string, error) {
		var e [2]string
		err := row.Scan(&e[0], &e[1])
		return e, err
	})
}
