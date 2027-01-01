-- +goose Up
-- Container status (plan 2027-01-02): what the worker last saw each live
-- deployment's container do. NULL: not observed yet. Written by the worker's
-- observe loop only; it never changes "status", "stoppedAt" or "updatedAt".
ALTER TABLE "Deployment"
  ADD COLUMN "containerState" TEXT CHECK ("containerState" IN ('running','restarting','exited','missing')),
  ADD COLUMN "containerExitCode" INTEGER,
  ADD COLUMN "containerStateAt" TIMESTAMP(3); -- when "containerState" last changed

-- The last completed round of a worker loop. The states above are answered
-- only while the 'containers' row is younger than 2 minutes.
CREATE TABLE "WorkerRound" (
    "loop" TEXT PRIMARY KEY,
    "completedAt" TIMESTAMP(3) NOT NULL
);

-- +goose Down
DROP TABLE "WorkerRound";
ALTER TABLE "Deployment" DROP COLUMN "containerStateAt", DROP COLUMN "containerExitCode", DROP COLUMN "containerState";
