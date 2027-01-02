-- A service that someone was ever given member access to on its own (a member
-- grant on the service itself) never builds on its project's BuildKit builder
-- again: someone who could change only that service's build must not reach
-- the project's build cache, also not through a deployment queued, or
-- settings left, before their access ended. "buildEpoch" counts the changes
-- of the people who may change the service alone: 0 builds on the project's
-- builder, anything else on a builder of the service and the epoch, so every
-- change of those people starts from an empty cache. A viewer cannot change a
-- build: sharing a service read-only costs it nothing.
--
-- The trigger is the only writer and counts every path: a member grant made
-- or removed (also the ones that go with a removed member, the cascade) and
-- a grant given another role, viewer to member or back. It takes the
-- service's row lock after the workspace's, which every grant write holds
-- first.

-- +goose Up
ALTER TABLE "Service" ADD COLUMN "buildEpoch" INTEGER NOT NULL DEFAULT 0;
UPDATE "Service" SET "buildEpoch" = 1 WHERE "id" IN (SELECT "serviceId" FROM "AccessGrant" WHERE "serviceId" IS NOT NULL AND "role" = 'member');
-- +goose StatementBegin
CREATE FUNCTION "AccessGrant_raise_Service_buildEpoch"() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
	service text;
BEGIN
	IF TG_OP = 'DELETE' THEN
		IF OLD."role" = 'member' THEN
			service := OLD."serviceId";
		END IF;
	ELSIF TG_OP = 'INSERT' THEN
		IF NEW."role" = 'member' THEN
			service := NEW."serviceId";
		END IF;
	ELSIF NEW."role" IS DISTINCT FROM OLD."role" THEN
		service := NEW."serviceId";
	END IF;
	UPDATE "Service" SET "buildEpoch" = "buildEpoch" + 1 WHERE "id" = service;
	RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER "AccessGrant_raise_Service_buildEpoch" AFTER INSERT OR DELETE OR UPDATE OF "role" ON "AccessGrant"
  FOR EACH ROW EXECUTE FUNCTION "AccessGrant_raise_Service_buildEpoch"();

-- +goose Down
-- Every service builds on its project's builder again until the binaries of
-- 00013, which go by the grants a service has now, are back.
DROP TRIGGER "AccessGrant_raise_Service_buildEpoch" ON "AccessGrant";
DROP FUNCTION "AccessGrant_raise_Service_buildEpoch"();
ALTER TABLE "Service" DROP COLUMN "buildEpoch";
