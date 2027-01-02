-- Sign in with GitHub. "githubUserId" is GitHub's numeric user id, the only
-- thing a GitHub sign-in is matched by; "githubLogin" is for display.
-- "hasPassword" is false for an account made by a GitHub sign-in: its
-- password hash matches nothing anyone knows.

-- +goose Up
ALTER TABLE "User"
  ADD COLUMN "githubUserId" BIGINT UNIQUE,
  ADD COLUMN "githubLogin" TEXT,
  ADD COLUMN "hasPassword" BOOLEAN NOT NULL DEFAULT true;

-- +goose Down
-- Accounts made by a GitHub sign-in stay, and nobody can sign in to them.
ALTER TABLE "User" DROP COLUMN "hasPassword", DROP COLUMN "githubLogin", DROP COLUMN "githubUserId";
