-- One account per email address whatever its letter case: the API has refused
-- a second one since sign-in with GitHub, and the database now does too (two
-- requests at the same time could pass the API's check). Accounts that differ
-- only in letter case stop the migration: it names how many there are and
-- changes nothing. Decide which of each pair to keep (or give one another
-- address), then run it again.

-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
	n integer;
BEGIN
	SELECT count(*) INTO n FROM (SELECT 1 FROM "User" GROUP BY lower("email") HAVING count(*) > 1) d;
	IF n > 0 THEN
		RAISE EXCEPTION 'migration 00013 stopped: % email address(es) belong to more than one account when letter case is ignored. Find them with SELECT lower("email"), array_agg("id") FROM "User" GROUP BY 1 HAVING count(*) > 1; change or remove the extra accounts, then migrate again', n;
	END IF;
END $$;
-- +goose StatementEnd
CREATE UNIQUE INDEX "User_email_lower_key" ON "User"(lower("email"));

-- +goose Down
DROP INDEX "User_email_lower_key";
