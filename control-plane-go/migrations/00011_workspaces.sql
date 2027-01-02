-- Workspaces: projects and GitHub installations belong to a workspace, and a
-- user reaches them through a membership with a role. Runs in goose's
-- transaction (all or nothing).
--
-- STOP THE API BEFORE THIS MIGRATION. An older API makes users without a
-- personal workspace, and its inserts into "Project" and "GithubInstallation"
-- fail because "workspaceId" is required. The worker may keep running: it
-- inserts neither, and the columns it reads stay.
--
-- "Project"."ownerUserId" is from now on who made the project, and
-- "GithubInstallation"."userId" who linked it. Neither gives access.

-- +goose Up
CREATE TABLE "Workspace" (
    "id" TEXT PRIMARY KEY, -- 'ws_' || the user's id for a personal one, which keeps it unique per user
    "name" TEXT NOT NULL,
    "personal" BOOLEAN NOT NULL DEFAULT false,
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE "WorkspaceMember" (
    "workspaceId" TEXT NOT NULL REFERENCES "Workspace"("id") ON DELETE CASCADE,
    "userId" TEXT NOT NULL REFERENCES "User"("id") ON DELETE CASCADE,
    "role" TEXT NOT NULL CHECK ("role" IN ('owner', 'admin', 'member', 'viewer')),
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY ("workspaceId", "userId")
);
CREATE INDEX "WorkspaceMember_userId_idx" ON "WorkspaceMember"("userId");

-- "tokenHash" is the SHA-256 (hex) of the token; the token itself is never stored.
CREATE TABLE "WorkspaceInvite" (
    "id" TEXT PRIMARY KEY,
    "workspaceId" TEXT NOT NULL REFERENCES "Workspace"("id") ON DELETE CASCADE,
    "email" TEXT NOT NULL,
    "role" TEXT NOT NULL CHECK ("role" IN ('admin', 'member', 'viewer')),
    "tokenHash" TEXT NOT NULL UNIQUE,
    "invitedByUserId" TEXT NOT NULL REFERENCES "User"("id") ON DELETE CASCADE,
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "expiresAt" TIMESTAMP(3) NOT NULL,
    "acceptedAt" TIMESTAMP(3),
    "revokedAt" TIMESTAMP(3)
);
-- One open invite per address; a new one revokes the older.
CREATE UNIQUE INDEX "WorkspaceInvite_open_key" ON "WorkspaceInvite"("workspaceId", "email")
  WHERE "acceptedAt" IS NULL AND "revokedAt" IS NULL;
CREATE INDEX "WorkspaceInvite_invitedByUserId_createdAt_idx" ON "WorkspaceInvite"("invitedByUserId", "createdAt");

-- No user may be added between the backfill and the commit.
LOCK TABLE "User", "Project", "GithubInstallation" IN SHARE ROW EXCLUSIVE MODE;
INSERT INTO "Workspace" ("id", "name", "personal", "createdAt")
  SELECT 'ws_' || "id", 'Personal', true, "createdAt" FROM "User";
INSERT INTO "WorkspaceMember" ("workspaceId", "userId", "role", "createdAt")
  SELECT 'ws_' || "id", "id", 'owner', "createdAt" FROM "User";

ALTER TABLE "Project" ADD COLUMN "workspaceId" TEXT;
UPDATE "Project" SET "workspaceId" = 'ws_' || "ownerUserId";
ALTER TABLE "Project" ALTER COLUMN "workspaceId" SET NOT NULL,
  ADD CONSTRAINT "Project_workspaceId_fkey" FOREIGN KEY ("workspaceId") REFERENCES "Workspace"("id") ON DELETE RESTRICT;
CREATE INDEX "Project_workspaceId_idx" ON "Project"("workspaceId");

ALTER TABLE "GithubInstallation" ADD COLUMN "workspaceId" TEXT;
UPDATE "GithubInstallation" SET "workspaceId" = 'ws_' || "userId";
ALTER TABLE "GithubInstallation" ALTER COLUMN "workspaceId" SET NOT NULL,
  ADD CONSTRAINT "GithubInstallation_workspaceId_fkey" FOREIGN KEY ("workspaceId") REFERENCES "Workspace"("id") ON DELETE CASCADE;
CREATE INDEX "GithubInstallation_workspaceId_idx" ON "GithubInstallation"("workspaceId");

-- +goose Down
-- Members and invites are lost. A project or an installation of a shared
-- workspace goes back to the user who made or linked it, EVEN IF THEY WERE
-- REMOVED FROM IT, with its variables and secrets, and the remaining owners lose
-- it. Once shared workspaces exist, restore a backup instead.
ALTER TABLE "GithubInstallation" DROP COLUMN "workspaceId";
ALTER TABLE "Project" DROP COLUMN "workspaceId";
DROP TABLE "WorkspaceInvite";
DROP TABLE "WorkspaceMember";
DROP TABLE "Workspace";
