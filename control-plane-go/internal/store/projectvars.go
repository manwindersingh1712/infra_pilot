package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

const projectVarCols = `"id", "projectId", "key", "value", "createdAt"`

func scanProjectVar(row pgx.Row) (ProjectVariable, error) {
	var v ProjectVariable
	err := row.Scan(&v.ID, &v.ProjectID, &v.Key, &v.Value, &v.CreatedAt.Time)
	return v, noRows(err)
}

// ErrNotEncrypted: SetProjectVar got a value without the enc:v1: prefix.
// The error never holds the value.
var ErrNotEncrypted = errors.New("project variable value must be encrypted (enc:v1:)")

// encPrefix is secrets' ciphertext prefix (store does not import secrets).
const encPrefix = "enc:v1:"

// SetProjectVar stores a shared variable of the project, replacing the value
// of an existing key. value must already be an enc:v1: ciphertext
// (secrets.Box): project variables are never stored in plain text, which is
// why `migrate encrypt-env` does not scan them. ErrNotFound: no such project.
// The caller checks access and the key.
func (s *Store) SetProjectVar(ctx context.Context, projectID, key, value string) (ProjectVariable, error) {
	if !strings.HasPrefix(value, encPrefix) {
		return ProjectVariable{}, ErrNotEncrypted
	}
	v, err := scanProjectVar(s.db.QueryRow(ctx,
		`INSERT INTO "ProjectVariable" ("id", "projectId", "key", "value") VALUES ($1, $2, $3, $4)
		 ON CONFLICT ("projectId", "key") DO UPDATE SET "value" = EXCLUDED."value"
		 RETURNING `+projectVarCols,
		cuid.New(), projectID, key, value))
	if isForeignKeyViolation(err) {
		return ProjectVariable{}, ErrNotFound
	}
	return v, err
}

// DeleteProjectVar removes one shared variable. ErrNotFound: the project has
// no such key.
func (s *Store) DeleteProjectVar(ctx context.Context, projectID, key string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM "ProjectVariable" WHERE "projectId" = $1 AND "key" = $2`, projectID, key)
	return rowRequired(tag, err)
}

// ProjectVarMap returns the project's shared variables as key → stored
// (encrypted) value; the worker decrypts them.
func (s *Store) ProjectVarMap(ctx context.Context, projectID string) (map[string]string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+projectVarCols+` FROM "ProjectVariable" WHERE "projectId" = $1`, projectID)
	vars, err := collect(rows, err, scanProjectVar)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(vars))
	for _, v := range vars {
		m[v.Key] = v.Value
	}
	return m, nil
}

// ProjectVarMapKeys is ProjectVarMap limited to the given keys (GATE-SEC-1:
// a deploy decrypts only the shared variables its references name). No
// keys: an empty map, no query.
func (s *Store) ProjectVarMapKeys(ctx context.Context, projectID string, keys []string) (map[string]string, error) {
	m := map[string]string{}
	if len(keys) == 0 {
		return m, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT `+projectVarCols+` FROM "ProjectVariable" WHERE "projectId" = $1 AND "key" = ANY($2)`, projectID, keys)
	vars, err := collect(rows, err, scanProjectVar)
	if err != nil {
		return nil, err
	}
	for _, v := range vars {
		m[v.Key] = v.Value
	}
	return m, nil
}

// ListProjectVarsFor lists the shared variables of a project on which the
// user is at least a viewer, by key, every value MaskedValue. ErrNotFound: the
// project is missing, or they are not.
func (s *Store) ListProjectVarsFor(ctx context.Context, projectID, userID string) ([]ProjectVariable, error) {
	rows, err := s.db.Query(ctx,
		`SELECT v."id", v."projectId", v."key", v."createdAt"
		 FROM "Project" p LEFT JOIN "ProjectVariable" v ON v."projectId" = p."id"
		 WHERE p."id" = $1 AND p."id" IN `+projectsOf("$2", RoleViewer)+`
		 ORDER BY v."key" ASC`, projectID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, found := []ProjectVariable{}, false
	for rows.Next() {
		found = true
		var id, pid, key *string
		var created *time.Time
		if err := rows.Scan(&id, &pid, &key, &created); err != nil {
			return nil, err
		}
		if id == nil { // the project has no variables (LEFT JOIN)
			continue
		}
		out = append(out, ProjectVariable{ID: *id, ProjectID: *pid, Key: *key, Value: MaskedValue,
			CreatedAt: Timestamp{Time: *created}})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	return out, nil
}
