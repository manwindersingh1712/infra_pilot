package store

import (
	"context"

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

// CreateUser returns ErrConflict when the email is already registered.
func (s *Store) CreateUser(ctx context.Context, email, passwordHash string, name *string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx,
		`INSERT INTO "User" ("id", "email", "password", "name") VALUES ($1, $2, $3, $4) RETURNING `+userCols,
		cuid.New(), email, passwordHash, name))
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	return u, err
}

// UpsertDevUser finds or creates dev@local for POST /dev/login.
func (s *Store) UpsertDevUser(ctx context.Context) (User, error) {
	return scanUser(s.db.QueryRow(ctx,
		`INSERT INTO "User" ("id", "email", "password") VALUES ($1, 'dev@local', 'dev-password-not-used')
		 ON CONFLICT ("email") DO UPDATE SET "email" = EXCLUDED."email"
		 RETURNING `+userCols, cuid.New()))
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

// CreateGithubUser makes an account that signs in with GitHub only.
// ErrConflict: the email or the GitHub user already has one.
func (s *Store) CreateGithubUser(ctx context.Context, email, passwordHash string, githubID int64, login string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx,
		`INSERT INTO "User" ("id", "email", "password", "githubUserId", "githubLogin", "hasPassword")
		 VALUES ($1, $2, $3, $4, $5, false) RETURNING `+userCols,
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

// SetGithubSignIn lets GitHub user githubID sign in as userID, replacing the
// user's earlier one. ErrConflict: that GitHub user signs in to another
// account.
func (s *Store) SetGithubSignIn(ctx context.Context, userID string, githubID int64, login string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "User" SET "githubUserId" = $2, "githubLogin" = $3, "updatedAt" = now() WHERE "id" = $1`, userID, githubID, login)
	switch {
	case isUniqueViolation(err):
		return ErrConflict
	case err != nil:
		return err
	case tag.RowsAffected() == 0:
		return ErrNotFound
	}
	return nil
}

// ClearGithubSignIn turns GitHub sign-in off. ErrConflict: the account has no
// password, so nobody could sign in to it any more.
func (s *Store) ClearGithubSignIn(ctx context.Context, userID string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE "User" SET "githubUserId" = NULL, "githubLogin" = NULL, "updatedAt" = now() WHERE "id" = $1 AND "hasPassword"`, userID)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	if _, err := s.GithubSignIn(ctx, userID); err != nil {
		return err
	}
	return ErrConflict
}
