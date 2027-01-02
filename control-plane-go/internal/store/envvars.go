package store

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

const envCols = `"id", "serviceId", "key", "value", "createdAt", "refTargets"`

func scanEnvVar(row pgx.Row) (EnvVar, error) {
	var e EnvVar
	err := row.Scan(&e.ID, &e.ServiceID, &e.Key, &e.Value, &e.CreatedAt.Time, &e.RefTargets)
	return e, noRows(err)
}

func (s *Store) ListEnvVars(ctx context.Context, serviceID string) ([]EnvVar, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+envCols+` FROM "EnvVar" WHERE "serviceId" = $1 ORDER BY "key" ASC`, serviceID)
	return collect(rows, err, scanEnvVar)
}

// GetEnvVar returns one variable, or ErrNotFound.
func (s *Store) GetEnvVar(ctx context.Context, serviceID, key string) (EnvVar, error) {
	return scanEnvVar(s.db.QueryRow(ctx, `SELECT `+envCols+` FROM "EnvVar" WHERE "serviceId" = $1 AND "key" = $2`, serviceID, key))
}

// UpsertEnvVar stores a variable whose references go by the slug: one written
// by somebody with the project's member role.
func (s *Store) UpsertEnvVar(ctx context.Context, serviceID, key, value string) (EnvVar, error) {
	return s.UpsertBoundEnvVar(ctx, serviceID, key, value, nil)
}

// UpsertBoundEnvVar stores a variable with its EnvVar.RefTargets.
func (s *Store) UpsertBoundEnvVar(ctx context.Context, serviceID, key, value string, refTargets map[string]string) (EnvVar, error) {
	var targets any // NULL, not the JSON null
	if refTargets != nil {
		targets = refTargets
	}
	return scanEnvVar(s.db.QueryRow(ctx,
		`INSERT INTO "EnvVar" ("id", "serviceId", "key", "value", "refTargets") VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT ("serviceId", "key") DO UPDATE SET "value" = EXCLUDED."value", "refTargets" = EXCLUDED."refTargets"
		 RETURNING `+envCols,
		cuid.New(), serviceID, key, value, targets))
}

// InsertEnvVarIfAbsent stores the value only when the key is unset and reports
// whether it did. An existing value is never replaced.
func (s *Store) InsertEnvVarIfAbsent(ctx context.Context, serviceID, key, value string) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`INSERT INTO "EnvVar" ("id", "serviceId", "key", "value") VALUES ($1, $2, $3, $4)
		 ON CONFLICT ("serviceId", "key") DO NOTHING`,
		cuid.New(), serviceID, key, value)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ReplaceEnvVarIfEquals swaps the stored value for newValue only while it is
// still exactly oldValue (compare-and-swap) and reports whether it did. Racing
// callers that observed the same old value cannot both win.
func (s *Store) ReplaceEnvVarIfEquals(ctx context.Context, serviceID, key, oldValue, newValue string) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE "EnvVar" SET "value" = $4 WHERE "serviceId" = $1 AND "key" = $2 AND "value" = $3`,
		serviceID, key, oldValue, newValue)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) DeleteEnvVar(ctx context.Context, serviceID, key string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM "EnvVar" WHERE "serviceId" = $1 AND "key" = $2`, serviceID, key)
	return err
}

// EnvMap returns a service's env vars as key → value for docker run.
func (s *Store) EnvMap(ctx context.Context, serviceID string) (map[string]string, error) {
	vars, err := s.ListEnvVars(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(vars))
	for _, v := range vars {
		m[v.Key] = v.Value
	}
	return m, nil
}

// EnvMapKeys is EnvMap limited to the given keys (GATE-SEC-1: a reference
// decrypts only the variables it names). No keys: an empty map, no query.
func (s *Store) EnvMapKeys(ctx context.Context, serviceID string, keys []string) (map[string]string, error) {
	m := map[string]string{}
	if len(keys) == 0 {
		return m, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT `+envCols+` FROM "EnvVar" WHERE "serviceId" = $1 AND "key" = ANY($2)`, serviceID, keys)
	vars, err := collect(rows, err, scanEnvVar)
	if err != nil {
		return nil, err
	}
	for _, v := range vars {
		m[v.Key] = v.Value
	}
	return m, nil
}

// ProjectEnvKeys lists the variable names of every live service of the
// project, by service id, in one query (the references route, GATE-SEC-1).
// Values are not read.
func (s *Store) ProjectEnvKeys(ctx context.Context, projectID string) (map[string][]string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT e."serviceId", e."key" FROM "EnvVar" e JOIN "Service" s ON s."id" = e."serviceId"
		 WHERE s."projectId" = $1 AND s."deletedAt" IS NULL ORDER BY e."serviceId", e."key"`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		out[id] = append(out[id], key)
	}
	return out, rows.Err()
}

// ScanProjectEnvValues streams the stored (encrypted) variables of every
// live service of the project except exceptID, ordered by service, to fn,
// one row at a time (RC-SEC-1: a rename no longer holds or decrypts the
// whole project at once). fn returns false to skip that service's remaining
// rows. Every row read counts toward maxRows and its value's bytes toward
// maxBytes; past either cap the scan stops and complete is false. Used by
// a rename to find the services whose values reference the old slug
// (GATE-STAFF-1).
func (s *Store) ScanProjectEnvValues(ctx context.Context, projectID, exceptID string, maxRows, maxBytes int,
	fn func(serviceID, key, value string) bool) (complete bool, err error) {
	return s.ScanProjectEnvVars(ctx, projectID, exceptID, maxRows, maxBytes, func(v EnvVar) bool {
		return fn(v.ServiceID, v.Key, v.Value)
	})
}

// ScanProjectEnvVars is ScanProjectEnvValues that also gives fn the
// variable's RefTargets (its id and creation time are not read).
func (s *Store) ScanProjectEnvVars(ctx context.Context, projectID, exceptID string, maxRows, maxBytes int,
	fn func(EnvVar) bool) (complete bool, err error) {
	// One row past the cap tells "cut off" from "exactly maxRows"; without the
	// LIMIT, Close would still read the rest of the project (BB-3).
	rows, err := s.db.Query(ctx,
		`SELECT e."serviceId", e."key", e."value", e."refTargets" FROM "EnvVar" e JOIN "Service" s ON s."id" = e."serviceId"
		 WHERE s."projectId" = $1 AND s."deletedAt" IS NULL AND e."serviceId" <> $2
		 ORDER BY e."serviceId", e."key" LIMIT $3`, projectID, exceptID, int64(maxRows)+1)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	n, size, skip := 0, 0, ""
	for rows.Next() {
		var v EnvVar
		if err := rows.Scan(&v.ServiceID, &v.Key, &v.Value, &v.RefTargets); err != nil {
			return false, err
		}
		id := v.ServiceID
		if n++; n > maxRows {
			return false, nil
		}
		if size += len(v.Value); size > maxBytes {
			return false, nil
		}
		if id == skip {
			continue
		}
		if !fn(v) {
			skip = id
		}
	}
	return rows.Err() == nil, rows.Err()
}

// ListEnvVarsAfter returns up to limit env vars (every service, deleted ones
// included) whose id sorts after afterID, in id order. Keyset paging lets
// encrypt-env walk the table in short reads without holding any lock.
//
// A value longer than maxValueBytes (bytes, not characters) is not read from
// the database: the row comes back with Value "" and TooLarge true (and weighs
// nothing below). If that value starts with enc:v1: (checked on the server,
// only the 7-byte prefix is looked at) the row is flagged EncryptedLarge
// instead of TooLarge: the cap is on plaintext, and the ciphertext of a plain
// value near the cap is about a third bigger than the cap.
//
// A page also stops once the summed sizes of its values would pass
// maxBatchBytes, so memory per page is bounded by that budget, not by
// limit x maxValueBytes. The first row of a page is always returned (progress),
// so a page can exceed the budget by at most one value of at most
// maxValueBytes. The caller continues from the last returned id and treats an
// empty page as the end; a short page is not the end.
func (s *Store) ListEnvVarsAfter(ctx context.Context, afterID string, limit, maxValueBytes, maxBatchBytes int) ([]EnvVar, error) {
	rows, err := s.db.Query(ctx,
		`WITH page AS (
		     SELECT "id", octet_length("value") AS n, substr("value", 1, 7) = 'enc:v1:' AS p FROM "EnvVar" WHERE "id" > $1 ORDER BY "id" ASC LIMIT $2
		 ), sized AS (
		     SELECT "id", n, p,
		            SUM(CASE WHEN n > $3 THEN 0 ELSE n END) OVER (ORDER BY "id") AS cum,
		            ROW_NUMBER() OVER (ORDER BY "id") AS rn
		     FROM page
		 )
		 SELECT e."id", e."serviceId", e."key",
		        CASE WHEN s.n > $3 THEN '' ELSE e."value" END,
		        s.n > $3 AND NOT s.p, s.n > $3 AND s.p, e."createdAt"
		 FROM sized s JOIN "EnvVar" e ON e."id" = s."id"
		 WHERE s.cum <= $4 OR s.rn = 1
		 ORDER BY e."id" ASC`, afterID, limit, maxValueBytes, maxBatchBytes)
	return collect(rows, err, func(row pgx.Row) (EnvVar, error) {
		var e EnvVar
		err := row.Scan(&e.ID, &e.ServiceID, &e.Key, &e.Value, &e.TooLarge, &e.EncryptedLarge, &e.CreatedAt.Time)
		return e, noRows(err)
	})
}

// LockReferenceTargets locks, in id order, the service and the live services
// of its project that have one of the slugs, and returns the latter's ids by
// slug. A variable's write takes it before it binds the value's references, and
// a rename locks the row it renames: a reference is bound either to the
// service that had the slug before the rename, which then rewrites it, or to
// what has the slug after it. The one order keeps two writes from waiting for
// each other.
func (s *Store) LockReferenceTargets(ctx context.Context, serviceID, projectID string, slugs []string) (map[string]string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT "id", "slug", "projectId" FROM "Service"
		 WHERE "deletedAt" IS NULL AND ("id" = $1 OR ("projectId" = $2 AND "slug" = ANY($3)))
		 ORDER BY "id" FOR UPDATE`, serviceID, projectID, slugs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, slug, project string
		if err := rows.Scan(&id, &slug, &project); err != nil {
			return nil, err
		}
		if project == projectID && slices.Contains(slugs, slug) {
			out[slug] = id
		}
	}
	return out, rows.Err()
}

// RewriteBoundEnvVars gives fn, one at a time and with the row locked, each
// variable of the project's live services that has a reference bound to the
// service targetID, and stores the value and targets fn returns when it says
// so. At most maxRows variables and maxBytes of stored values are read; the
// rest is left as it is and complete is false. It runs in the caller's
// transaction (a rename's).
func (s *Store) RewriteBoundEnvVars(ctx context.Context, projectID, targetID string, maxRows, maxBytes int,
	fn func(EnvVar) (value string, targets map[string]string, write bool)) (complete bool, err error) {
	type row struct {
		id   string
		size int
	}
	found, err := s.db.Query(ctx,
		`SELECT e."id", octet_length(e."value") FROM "EnvVar" e JOIN "Service" s ON s."id" = e."serviceId"
		 WHERE s."projectId" = $1 AND s."deletedAt" IS NULL AND e."refTargets" IS NOT NULL
		   AND EXISTS (SELECT 1 FROM jsonb_each_text(e."refTargets") t WHERE t.value = $2)
		 ORDER BY e."id" LIMIT $3 FOR UPDATE OF e`, projectID, targetID, int64(maxRows)+1)
	rows, err := collect(found, err, func(r pgx.Row) (row, error) {
		var v row
		return v, r.Scan(&v.id, &v.size)
	})
	if err != nil {
		return false, err
	}
	size := 0
	for i, r := range rows {
		if size += r.size; i >= maxRows || size > maxBytes {
			return false, nil
		}
		v, err := scanEnvVar(s.db.QueryRow(ctx, `SELECT `+envCols+` FROM "EnvVar" WHERE "id" = $1`, r.id))
		if err != nil {
			return false, err
		}
		value, targets, write := fn(v)
		if !write {
			continue
		}
		if _, err := s.db.Exec(ctx, `UPDATE "EnvVar" SET "value" = $2, "refTargets" = $3 WHERE "id" = $1`, r.id, value, targets); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ListUnboundEnvVars returns up to limit variables of live services that have
// no RefTargets (written before references were bound), in id order after
// afterID, each with its service's project.
func (s *Store) ListUnboundEnvVars(ctx context.Context, afterID string, limit int) ([]EnvVar, []string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT e."id", e."serviceId", e."key", e."value", s."projectId" FROM "EnvVar" e JOIN "Service" s ON s."id" = e."serviceId"
		 WHERE s."deletedAt" IS NULL AND e."refTargets" IS NULL AND e."id" > $1 ORDER BY e."id" LIMIT $2`, afterID, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var vars []EnvVar
	var projects []string
	for rows.Next() {
		var v EnvVar
		var project string
		if err := rows.Scan(&v.ID, &v.ServiceID, &v.Key, &v.Value, &project); err != nil {
			return nil, nil, err
		}
		vars, projects = append(vars, v), append(projects, project)
	}
	return vars, projects, rows.Err()
}

// BindEnvVarIfUnbound stores the targets of a variable that still has none
// and the value it was read with, and reports whether it did.
func (s *Store) BindEnvVarIfUnbound(ctx context.Context, id, value string, targets map[string]string) (bool, error) {
	if targets == nil {
		targets = map[string]string{}
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE "EnvVar" SET "refTargets" = $3 WHERE "id" = $1 AND "value" = $2 AND "refTargets" IS NULL`, id, value, targets)
	return tag.RowsAffected() == 1, err
}

// ServiceIDsBySlug are the ids of the project's live services that have one of
// the slugs, by slug, without a lock.
func (s *Store) ServiceIDsBySlug(ctx context.Context, projectID string, slugs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(slugs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT "slug", "id" FROM "Service" WHERE "deletedAt" IS NULL AND "projectId" = $1 AND "slug" = ANY($2)`, projectID, slugs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var slug, id string
		if err := rows.Scan(&slug, &id); err != nil {
			return nil, err
		}
		out[slug] = id
	}
	return out, rows.Err()
}
