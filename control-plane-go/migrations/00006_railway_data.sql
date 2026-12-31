-- Plan 4 Part 2 Task 1 (P2-1): shared project variables and unique service
-- slugs. Runs in goose's transaction (all or nothing).

-- +goose Up
-- Shared variables of a project. "value" is always an enc:v1: ciphertext
-- (secrets.Box): project variables are encrypted from their first write, so
-- `migrate encrypt-env` (which scans "EnvVar" only) never needs to see them.
CREATE TABLE "ProjectVariable" (
    "id" TEXT NOT NULL,
    "projectId" TEXT NOT NULL,
    "key" TEXT NOT NULL,
    "value" TEXT NOT NULL,
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT "ProjectVariable_pkey" PRIMARY KEY ("id"),
    CONSTRAINT "ProjectVariable_projectId_fkey" FOREIGN KEY ("projectId") REFERENCES "Project"("id") ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE UNIQUE INDEX "ProjectVariable_projectId_key_key" ON "ProjectVariable"("projectId", "key");

ALTER TABLE "Service" ADD COLUMN "slug" TEXT;

-- Backfill (one scan of the project's live slugs per row: fine at today's
-- table sizes, STAFF-6). The base slug is store.Slugify(name): ASCII letters lowercased
-- (translate, not lower(), so the database locale cannot change the result),
-- every run of other characters one dash, at most 40 characters, dashes
-- trimmed, "svc" when nothing is left. Live services of a project claim their
-- slug in createdAt order (id breaks ties); a later duplicate gets -2, -3, ...
-- (the first free one, base cut so the result stays within 40 characters).
-- A live service never claims a reserved slug (store.reservedSlugs: "shared",
-- the ${{shared.VAR}} namespace; CTO P2-1 ruling 2): "Shared" gets shared-2.
-- Soft-deleted services keep their base slug: the unique index ignores them.
-- +goose StatementBegin
DO $$
DECLARE
  r RECORD;
  base TEXT;
  cand TEXT;
  n INT;
BEGIN
  FOR r IN SELECT "id", "projectId", "name", "deletedAt" FROM "Service"
           ORDER BY "projectId", "createdAt", "id" LOOP
    base := regexp_replace(translate(r."name", 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'),
                           '[^a-z0-9]+', '-', 'g');
    base := btrim(left(btrim(base, '-'), 40), '-');
    IF base = '' THEN
      base := 'svc';
    END IF;
    cand := base;
    IF r."deletedAt" IS NULL THEN
      n := 1;
      WHILE cand = 'shared' OR EXISTS (SELECT 1 FROM "Service" WHERE "projectId" = r."projectId" AND "deletedAt" IS NULL
                      AND "slug" = cand AND "id" <> r."id") LOOP
        n := n + 1;
        cand := rtrim(left(base, 40 - length('-' || n)), '-') || '-' || n;
      END LOOP;
    END IF;
    UPDATE "Service" SET "slug" = cand WHERE "id" = r."id";
  END LOOP;
END $$;
-- +goose StatementEnd

ALTER TABLE "Service" ALTER COLUMN "slug" SET NOT NULL;
-- A slug names the service's private domain (<slug>.internal, P2-3) and its
-- references (${{<slug>.VAR}}, P2-6): unique among a project's live services.
CREATE UNIQUE INDEX "Service_projectId_slug_key" ON "Service"("projectId", "slug") WHERE "deletedAt" IS NULL;

-- +goose Down
-- Drops every project variable and every slug without a copy.
DROP INDEX "Service_projectId_slug_key";
ALTER TABLE "Service" DROP COLUMN "slug";
DROP TABLE "ProjectVariable";
