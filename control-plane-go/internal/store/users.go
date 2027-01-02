package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

const userCols = `"id", "email", "password", "name", "createdAt", "updatedAt"`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.Password, &u.Name, &u.CreatedAt.Time, &u.UpdatedAt.Time)
	return u, noRows(err)
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM "User" WHERE "email" = $1`, email))
}

// withPersonalWorkspace makes one statement, so it is atomic with and without
// InTx, of insertUser (an INSERT INTO "User" without RETURNING): the user,
// their personal workspace and their membership as its owner. ON CONFLICT DO
// NOTHING is for UpsertDevUser, whose user may exist.
func withPersonalWorkspace(insertUser string) string {
	return `WITH u AS (` + insertUser + ` RETURNING ` + userCols + `),
		 w AS (INSERT INTO "Workspace" ("id", "name", "personal") SELECT 'ws_' || "id", 'Personal', true FROM u ON CONFLICT DO NOTHING),
		 m AS (INSERT INTO "WorkspaceMember" ("workspaceId", "userId", "role") SELECT 'ws_' || "id", "id", 'owner' FROM u ON CONFLICT DO NOTHING)
		 SELECT ` + userCols + ` FROM u`
}

// EnsurePersonalWorkspace makes the personal workspace of a user who has none:
// an API older than migration 00011 made them while or after it ran.
func (s *Store) EnsurePersonalWorkspace(ctx context.Context, userID string) error {
	_, err := s.db.Exec(ctx,
		`WITH w AS (INSERT INTO "Workspace" ("id", "name", "personal")
		   SELECT 'ws_' || u."id", 'Personal', true FROM "User" u
		   WHERE u."id" = $1 AND NOT EXISTS (SELECT 1 FROM "Workspace" WHERE "id" = 'ws_' || u."id")
		   ON CONFLICT DO NOTHING RETURNING "id")
		 INSERT INTO "WorkspaceMember" ("workspaceId", "userId", "role") SELECT "id", $1, 'owner' FROM w`, userID)
	return err
}

// CreateUser makes a user and their personal workspace. It returns ErrConflict
// when the email is already registered.
func (s *Store) CreateUser(ctx context.Context, email, passwordHash string, name *string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx,
		withPersonalWorkspace(`INSERT INTO "User" ("id", "email", "password", "name") VALUES ($1, $2, $3, $4)`),
		cuid.New(), email, passwordHash, name))
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	return u, err
}

// UpsertDevUser finds or creates dev@local, with a personal workspace, for
// POST /dev/login.
func (s *Store) UpsertDevUser(ctx context.Context) (User, error) {
	return scanUser(s.db.QueryRow(ctx,
		withPersonalWorkspace(`INSERT INTO "User" ("id", "email", "password") VALUES ($1, 'dev@local', 'dev-password-not-used')
		 ON CONFLICT ("email") DO UPDATE SET "email" = EXCLUDED."email"`), cuid.New()))
}

// GetUserByGithubID finds the user who signs in as GitHub user githubID.
func (s *Store) GetUserByGithubID(ctx context.Context, githubID int64) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM "User" WHERE "githubUserId" = $1`, githubID))
}

// EmailInUse compares without regard to letter case: a GitHub sign-in must
// not make a second account for an address that already has one.
func (s *Store) EmailInUse(ctx context.Context, email string) (bool, error) {
	var used bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "User" WHERE lower("email") = lower($1))`, email).Scan(&used)
	return used, err
}

// CreateGithubUser makes an account that signs in with GitHub only, with a
// personal workspace. ErrConflict: the email or the GitHub user already has one.
func (s *Store) CreateGithubUser(ctx context.Context, email, passwordHash string, githubID int64, login string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx,
		withPersonalWorkspace(`INSERT INTO "User" ("id", "email", "password", "githubUserId", "githubLogin", "hasPassword")
		 VALUES ($1, $2, $3, $4, $5, false)`),
		cuid.New(), email, passwordHash, githubID, login))
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	return u, err
}

// GithubSignIn is the GitHub login the user signs in with, nil when it is off.
func (s *Store) GithubSignIn(ctx context.Context, userID string) (*string, error) {
	var login *string
	err := s.db.QueryRow(ctx, `SELECT "githubLogin" FROM "User" WHERE "id" = $1`, userID).Scan(&login)
	return login, noRows(err)
}

// ErrGithubSignInOnly: the account has no password, so GitHub is its only
// way in and the GitHub user it has cannot be replaced.
var ErrGithubSignInOnly = errors.New("github is the account's only sign-in")

// SetGithubSignIn lets GitHub user githubID sign in as userID. When it replaces
// another GitHub user, the account's sessions end, except the one that
// keepHash (a refresh token's hash) belongs to. ErrConflict: that GitHub user
// signs in to another account. ErrGithubSignInOnly: the account has no
// password and another GitHub user; the same one again is fine.
func (s *Store) SetGithubSignIn(ctx context.Context, userID string, githubID int64, login, keepHash string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before *int64
		var hasPassword bool
		if err := tx.QueryRow(ctx, `SELECT "githubUserId", "hasPassword" FROM "User" WHERE "id" = $1 FOR UPDATE`, userID).Scan(&before, &hasPassword); err != nil {
			return noRows(err)
		}
		if !hasPassword && before != nil && *before != githubID {
			return ErrGithubSignInOnly
		}
		if _, err := tx.Exec(ctx,
			`UPDATE "User" SET "githubUserId" = $2, "githubLogin" = $3, "updatedAt" = now() WHERE "id" = $1`, userID, githubID, login); err != nil {
			return err
		}
		if before == nil || *before == githubID {
			return nil
		}
		return revokeOtherFamilies(ctx, tx, userID, keepHash)
	})
	if isUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// ClearGithubSignIn turns GitHub sign-in off and ends the account's sessions,
// except keepHash's: one may be the GitHub user's. ErrConflict: the account
// has no password, so nobody could sign in to it any more.
func (s *Store) ClearGithubSignIn(ctx context.Context, userID, keepHash string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before *int64
		var hasPassword bool
		if err := tx.QueryRow(ctx, `SELECT "githubUserId", "hasPassword" FROM "User" WHERE "id" = $1 FOR UPDATE`, userID).Scan(&before, &hasPassword); err != nil {
			return noRows(err)
		}
		if !hasPassword {
			return ErrConflict
		}
		if before == nil {
			return nil
		}
		if _, err := tx.Exec(ctx,
			`UPDATE "User" SET "githubUserId" = NULL, "githubLogin" = NULL, "updatedAt" = now() WHERE "id" = $1`, userID); err != nil {
			return err
		}
		return revokeOtherFamilies(ctx, tx, userID, keepHash)
	})
}

// UserPassword is the user's password hash, and whether they have a password:
// an account made with GitHub has the hash of one nobody knows.
func (s *Store) UserPassword(ctx context.Context, userID string) (hash string, has bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT "password", "hasPassword" FROM "User" WHERE "id" = $1`, userID).Scan(&hash, &has)
	return hash, has, noRows(err)
}
