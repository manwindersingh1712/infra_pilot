-- Access by project, service and deployment: a grant gives one member of a
-- workspace one role on one target and what belongs to it. A guest is a member
-- who reaches nothing but their grants. Additive: code of 00011 runs with it.

-- +goose Up
ALTER TABLE "WorkspaceMember" DROP CONSTRAINT "WorkspaceMember_role_check",
  ADD CONSTRAINT "WorkspaceMember_role_check" CHECK ("role" IN ('owner', 'admin', 'member', 'viewer', 'guest'));
ALTER TABLE "WorkspaceInvite" DROP CONSTRAINT "WorkspaceInvite_role_check",
  ADD CONSTRAINT "WorkspaceInvite_role_check" CHECK ("role" IN ('admin', 'member', 'viewer', 'guest')),
  ADD COLUMN "grants" JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof("grants") = 'array'); -- [{type, id, role}], made when it is accepted

-- "workspaceId" is the target's workspace: the store checks it under the
-- workspace's lock, and projects never move. The key to the membership ends a
-- person's grants with it.
CREATE TABLE "AccessGrant" (
    "id" TEXT PRIMARY KEY,
    "workspaceId" TEXT NOT NULL,
    "userId" TEXT NOT NULL,
    "projectId" TEXT REFERENCES "Project"("id") ON DELETE CASCADE,
    "serviceId" TEXT REFERENCES "Service"("id") ON DELETE CASCADE,
    "deploymentId" TEXT REFERENCES "Deployment"("id") ON DELETE CASCADE,
    "role" TEXT NOT NULL CHECK ("role" IN ('viewer', 'member')),
    "grantedByUserId" TEXT REFERENCES "User"("id") ON DELETE SET NULL,
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY ("workspaceId", "userId") REFERENCES "WorkspaceMember"("workspaceId", "userId") ON DELETE CASCADE,
    CHECK (num_nonnulls("projectId", "serviceId", "deploymentId") = 1),
    CHECK ("deploymentId" IS NULL OR "role" = 'viewer')
);
CREATE INDEX "AccessGrant_userId_idx" ON "AccessGrant"("userId");
CREATE INDEX "AccessGrant_workspaceId_userId_idx" ON "AccessGrant"("workspaceId", "userId");
CREATE INDEX "AccessGrant_grantedByUserId_idx" ON "AccessGrant"("grantedByUserId");
CREATE UNIQUE INDEX "AccessGrant_projectId_userId_key" ON "AccessGrant"("projectId", "userId") WHERE "projectId" IS NOT NULL;
CREATE UNIQUE INDEX "AccessGrant_serviceId_userId_key" ON "AccessGrant"("serviceId", "userId") WHERE "serviceId" IS NOT NULL;
CREATE UNIQUE INDEX "AccessGrant_deploymentId_userId_key" ON "AccessGrant"("deploymentId", "userId") WHERE "deploymentId" IS NOT NULL;

-- +goose Down
-- Every grant is lost, and guests are removed from their workspaces.
DROP TABLE "AccessGrant";
DELETE FROM "WorkspaceInvite" WHERE "role" = 'guest';
DELETE FROM "WorkspaceMember" WHERE "role" = 'guest';
ALTER TABLE "WorkspaceInvite" DROP COLUMN "grants", DROP CONSTRAINT "WorkspaceInvite_role_check",
  ADD CONSTRAINT "WorkspaceInvite_role_check" CHECK ("role" IN ('admin', 'member', 'viewer'));
ALTER TABLE "WorkspaceMember" DROP CONSTRAINT "WorkspaceMember_role_check",
  ADD CONSTRAINT "WorkspaceMember_role_check" CHECK ("role" IN ('owner', 'admin', 'member', 'viewer'));
