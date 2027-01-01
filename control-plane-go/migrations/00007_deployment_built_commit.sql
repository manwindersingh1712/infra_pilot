-- Plan 4 Part 2 backlog (PROD-3): the commit a repo build checked out
-- (git rev-parse HEAD, BuildOutput.CommitSha). NULL for managed databases,
-- image services, legacy builds and deployments made before this migration.

-- +goose Up
ALTER TABLE "Deployment" ADD COLUMN "builtCommitSha" TEXT;

-- +goose Down
ALTER TABLE "Deployment" DROP COLUMN "builtCommitSha";
