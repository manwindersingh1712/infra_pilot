-- +goose NO TRANSACTION
-- ALTER TYPE ... ADD VALUE cannot share a transaction with statements that
-- use the new values, so this file runs without goose's transaction. The table
-- changes are one StatementBegin/End block: sent as one simple-protocol query,
-- Postgres runs them as one implicit transaction (all or nothing).

-- +goose Up
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'app';
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'image';
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'postgres';
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'mysql';

-- +goose StatementBegin
ALTER TABLE "Service"
  ADD COLUMN "rootDirectory" TEXT,
  ADD COLUMN "builder" TEXT NOT NULL DEFAULT 'auto' CHECK ("builder" IN ('auto','dockerfile','railpack')),
  ADD COLUMN "dockerfilePath" TEXT,
  ADD COLUMN "buildCommand" TEXT,
  ADD COLUMN "startCommand" TEXT,
  ADD COLUMN "preDeployCommand" TEXT,
  ADD COLUMN "healthcheckPath" TEXT,
  ADD COLUMN "healthcheckTimeout" INTEGER CHECK ("healthcheckTimeout" BETWEEN 1 AND 600),
  ADD COLUMN "restartPolicy" TEXT NOT NULL DEFAULT 'on_failure' CHECK ("restartPolicy" IN ('on_failure','always','never')),
  ADD COLUMN "restartMaxRetries" INTEGER NOT NULL DEFAULT 10 CHECK ("restartMaxRetries" BETWEEN 0 AND 100),
  ADD COLUMN "targetPort" INTEGER CHECK ("targetPort" BETWEEN 1 AND 65535),
  ADD COLUMN "image" TEXT;

ALTER TABLE "Deployment"
  ADD COLUMN "builder" TEXT,
  ADD COLUMN "buildInfo" JSONB,
  ADD COLUMN "warnings" JSONB NOT NULL DEFAULT '[]';

-- Asynchronous detect preview (CTO-3): one row per POST /services/:id/detect.
-- "updatedAt" has no default, like the Prisma-era tables: the store sets it.
CREATE TABLE "DetectRun" (
    "id" TEXT NOT NULL,
    "serviceId" TEXT NOT NULL,
    "status" TEXT NOT NULL DEFAULT 'queued' CHECK ("status" IN ('queued','running','done','failed')),
    "result" JSONB,
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updatedAt" TIMESTAMP(3) NOT NULL,
    CONSTRAINT "DetectRun_pkey" PRIMARY KEY ("id"),
    CONSTRAINT "DetectRun_serviceId_fkey" FOREIGN KEY ("serviceId") REFERENCES "Service"("id") ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX "DetectRun_serviceId_createdAt_idx" ON "DetectRun"("serviceId", "createdAt");
-- At most one unfinished run per service (STAFF-6): concurrent creates share it.
CREATE UNIQUE INDEX "DetectRun_serviceId_unfinished_key" ON "DetectRun"("serviceId")
  WHERE "status" IN ('queued','running');
-- +goose StatementEnd

-- +goose Down
-- The guard and the drops are one block (one implicit transaction): Down
-- refuses, and changes nothing, while any service (soft-deleted ones too) has
-- a type the 00004 code does not know (STAFF-3). Convert or delete those
-- services first. Down still drops every service's settings and every
-- deployment's builder, buildInfo and warnings without a copy.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM "Service" WHERE "serviceType"::text IN ('app','image','postgres','mysql')) THEN
    RAISE EXCEPTION '00005 down: convert or delete app/image/postgres/mysql services first';
  END IF;
END $$;
DROP TABLE "DetectRun";
ALTER TABLE "Deployment" DROP COLUMN "warnings", DROP COLUMN "buildInfo", DROP COLUMN "builder";
ALTER TABLE "Service" DROP COLUMN "image", DROP COLUMN "targetPort", DROP COLUMN "restartMaxRetries",
  DROP COLUMN "restartPolicy", DROP COLUMN "healthcheckTimeout", DROP COLUMN "healthcheckPath",
  DROP COLUMN "preDeployCommand", DROP COLUMN "startCommand", DROP COLUMN "buildCommand",
  DROP COLUMN "dockerfilePath", DROP COLUMN "builder", DROP COLUMN "rootDirectory";
-- +goose StatementEnd
-- Enum values cannot be dropped; 'app', 'image', 'postgres' and 'mysql' stay
-- in "ServiceType", unused, after Down.
