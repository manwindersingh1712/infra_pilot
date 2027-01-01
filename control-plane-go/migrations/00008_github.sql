-- Plan 5 Task 1: GitHub App installations, the service's repository link,
-- deployment provenance and webhook deliveries. Runs in goose's transaction
-- (all or nothing). The built commit is "Deployment"."builtCommitSha" (00007).

-- +goose Up
-- One row per GitHub App installation, linked to one Infra Pilot user
-- (CTO-4). No GitHub credential is stored (CTO-2). "updatedAt" has no
-- default, like the Prisma-era tables: the store sets it.
CREATE TABLE "GithubInstallation" (
    "id" TEXT PRIMARY KEY,
    "userId" TEXT NOT NULL REFERENCES "User"("id") ON DELETE CASCADE,
    "installationId" BIGINT NOT NULL UNIQUE,
    "accountLogin" TEXT NOT NULL,
    "accountType" TEXT NOT NULL,
    "linkedByGithubUserId" BIGINT NOT NULL,
    "linkedByLogin" TEXT NOT NULL,
    "suspendedAt" TIMESTAMP(3),
    "removedAt" TIMESTAMP(3),
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updatedAt" TIMESTAMP(3) NOT NULL
);

-- "githubRepoId" set with a NULL "githubInstallationId" means access was
-- removed (CTO-8); both NULL means the service is not linked.
ALTER TABLE "Service"
  ADD COLUMN "githubRepoId" BIGINT,
  ADD COLUMN "githubInstallationId" BIGINT REFERENCES "GithubInstallation"("installationId") ON DELETE SET NULL,
  ADD COLUMN "autoDeploy" BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN "lastPush" JSONB;
CREATE INDEX "Service_github_push_idx" ON "Service"("githubRepoId", "branch")
  WHERE "deletedAt" IS NULL AND "githubRepoId" IS NOT NULL;
-- The push cap, disconnects, uninstalls and the foreign key's SET NULL.
CREATE INDEX "Service_githubInstallationId_idx" ON "Service"("githubInstallationId")
  WHERE "githubInstallationId" IS NOT NULL;

ALTER TABLE "Deployment"
  ADD COLUMN "trigger" TEXT NOT NULL DEFAULT 'manual' CHECK ("trigger" IN ('manual','push')),
  ADD COLUMN "commitMessage" TEXT,
  ADD COLUMN "commitAuthor" TEXT,
  ADD COLUMN "sourceRepo" TEXT; -- owner/name on github.com when queued; never a URL (T4-5)

CREATE TABLE "GithubDelivery" (
    "deliveryId" TEXT PRIMARY KEY,
    "event" TEXT NOT NULL,
    "installationId" BIGINT,
    "outcome" TEXT NOT NULL,
    "receivedAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX "GithubDelivery_receivedAt_idx" ON "GithubDelivery"("receivedAt");

-- +goose Down
-- Drops the links, the provenance and the delivery log without a copy;
-- services keep their repo URL and branch.
DROP TABLE "GithubDelivery";
ALTER TABLE "Deployment" DROP COLUMN "sourceRepo", DROP COLUMN "commitAuthor", DROP COLUMN "commitMessage", DROP COLUMN "trigger";
DROP INDEX "Service_githubInstallationId_idx";
DROP INDEX "Service_github_push_idx";
ALTER TABLE "Service" DROP COLUMN "lastPush", DROP COLUMN "autoDeploy",
  DROP COLUMN "githubInstallationId", DROP COLUMN "githubRepoId";
DROP TABLE "GithubInstallation";
