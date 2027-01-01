// Checks of redesign worker D: service panel, deployments, logs.
import assert from "node:assert/strict";
import { check } from "./harness.ts";
import { cardStatus, deployStage, serviceStatus, shownLogId, splitDeployments, stageLabels } from "../../src/lib/deployStage.ts";
import { nodeView } from "../../src/lib/canvasStatus.ts";
import { relativeTime, startedText } from "../../src/lib/relativeTime.ts";
import { copyText, fileText, filterLines, logFileName } from "../../src/components/deployments/logLines.ts";

const IMG = "localhost:5001/x@sha256:1";
const row = (id: string, status: string, minutesAgo: number, x: { image?: string | null; stoppedAt?: string | null } = {}) => ({
  id, serviceId: "s", status, hostPort: null, image: null as string | null, stoppedAt: null as string | null,
  createdAt: new Date(Date.UTC(2027, 0, 1) - minutesAgo * 60_000).toISOString(), ...x,
});

await check("deployStage: each status with and without an image (F1, F2)", () => {
  const at = (status: string, image: string | null) => {
    const s = deployStage({ status, image }, "app");
    return s && [s.at, s.state, s.text];
  };
  assert.deepEqual(at("queued", null), [1, "running", "Stage 1 of 4: Queued"]);
  assert.deepEqual(at("queued", IMG), [3, "waiting", "Stage 3 of 4: Deploy, waiting to start"]);
  assert.deepEqual(at("building", null), [2, "running", "Stage 2 of 4: Build"]);
  assert.deepEqual(at("building", IMG), [2, "running", "Stage 2 of 4: Build"]);
  assert.deepEqual(at("deploying", null), [3, "running", "Stage 3 of 4: Deploy"]);
  assert.deepEqual(at("deploying", IMG), [3, "running", "Stage 3 of 4: Deploy"]);
  assert.deepEqual(at("deployed", IMG), [4, "done", "Stage 4 of 4: Live"]);
  assert.deepEqual(at("deployed", null), [4, "done", "Stage 4 of 4: Live"]);
  assert.deepEqual(at("failed", null), [2, "failed", "Stage 2 of 4: Failed"]);
  assert.deepEqual(at("failed", IMG), [3, "failed", "Stage 3 of 4: Failed"]);
  assert.equal(at("paused", null), null);
});

await check("deployStage: a failure never claims a build ran", () => {
  assert.deepEqual(deployStage({ status: "failed", image: null }, "app")?.labels, ["Queued", "Failed", "Deploy", "Live"]);
  assert.deepEqual(deployStage({ status: "failed", image: IMG }, "app")?.labels, ["Queued", "Build", "Failed", "Live"]);
});

await check("stageLabels follow the service type", () => {
  assert.deepEqual(stageLabels("app"), ["Queued", "Build", "Deploy", "Live"]);
  assert.deepEqual(stageLabels("docker"), ["Queued", "Build", "Deploy", "Live"]);
  assert.deepEqual(stageLabels("image"), ["Queued", "Pull image", "Deploy", "Live"]);
  for (const db of ["postgres", "mysql", "redis", "mongodb"]) assert.deepEqual(stageLabels(db), ["Queued", "Prepare", "Start", "Live"]);
});

await check("cardStatus uses the real status (F3)", () => {
  assert.deepEqual(cardStatus(row("a", "deployed", 1)), { label: "Active", tone: "success" });
  assert.deepEqual(cardStatus(row("a", "deployed", 1, { stoppedAt: "2027-01-01T00:00:00Z" })), { label: "Removed", tone: "neutral" });
  assert.deepEqual(cardStatus(row("a", "failed", 1)), { label: "Failed", tone: "failed" });
  assert.deepEqual(cardStatus(row("a", "failed", 1, { stoppedAt: "2027-01-01T00:00:00Z" })), { label: "Failed", tone: "failed" });
  assert.deepEqual(cardStatus(row("a", "building", 1)), { label: "Building", tone: "pending" });
  assert.deepEqual(cardStatus(row("a", "queued", 1)), { label: "Queued", tone: "pending" });
  // Built and waiting: on the track it is at Deploy (F1).
  assert.deepEqual(cardStatus(row("a", "queued", 1, { image: IMG })), { label: "Deploying", tone: "pending" });
  assert.deepEqual(cardStatus(row("a", "paused", 1)), { label: "Paused", tone: "neutral" });
});

await check("serviceStatus says both for a service that serves and deploys", () => {
  const live = row("l", "deployed", 60);
  const label = (...d: ReturnType<typeof row>[]) => serviceStatus(d).label;
  assert.equal(label(), "Offline");
  assert.equal(label(live), "Online");
  assert.equal(label(row("n", "building", 1), live), "Online · deploying");
  assert.equal(label(row("n", "building", 1)), "Building");
  assert.equal(label(row("n", "failed", 1), live), "Online · last deploy failed");
  assert.equal(label(row("n", "failed", 1)), "Deploy failed");
  assert.equal(label(row("n", "deployed", 1, { stoppedAt: "2027-01-01T00:00:00Z" })), "Offline");
});

await check("one wording: the panel and the canvas say the same for every state", () => {
  const live = row("l", "deployed", 60);
  for (const status of ["queued", "building", "deploying", "failed", "deployed"]) {
    for (const image of [null, IMG]) {
      for (const rest of [[], [live]]) {
        const rows = [row("n", status, 1, { image }), ...rest];
        const { label, tone } = nodeView("app", rows);
        assert.deepEqual({ label, tone }, serviceStatus(rows), `${status} ${image} ${rest.length}`);
        // Without a live deployment beside it, the card's word is the service's.
        if (rest.length === 0 && tone === "pending") assert.equal(cardStatus(rows[0]).label, label);
      }
    }
  }
});

await check("splitDeployments: newest, the live one wherever it is, history", () => {
  const ids = (rows: ReturnType<typeof row>[]) => {
    const s = splitDeployments(rows);
    return [s.newest?.id ?? null, s.live?.id ?? null, s.history.map((d) => d.id)];
  };
  const live = row("live", "deployed", 50);
  assert.deepEqual(ids([]), [null, null, []]);
  assert.deepEqual(ids([live]), ["live", null, []]);
  assert.deepEqual(ids([row("f2", "failed", 1), row("f1", "failed", 2), live, row("old", "deployed", 90, { stoppedAt: "2027-01-01T00:00:00Z" })]), ["f2", "live", ["f1", "old"]]);
  assert.deepEqual(ids([row("f2", "failed", 1), row("f1", "failed", 2)]), ["f2", null, ["f1"]]);
});

await check("an opened older log stays open when a newer deployment appears (F4)", () => {
  assert.equal(shownLogId(null, []), null);
  assert.equal(shownLogId(null, [{ id: "new" }, { id: "old" }]), "new");
  assert.equal(shownLogId("old", [{ id: "newer" }, { id: "new" }, { id: "old" }]), "old");
});

await check("relative times", () => {
  const now = Date.UTC(2027, 0, 1, 12);
  const ago = (s: number) => new Date(now - s * 1000).toISOString();
  const words = [-5, 0, 59, 60, 179, 3600, 7200, 86_400, 29 * 86_400].map((s) => relativeTime(ago(s), now));
  assert.deepEqual(words, ["just now", "just now", "just now", "1 minute ago", "2 minutes ago", "1 hour ago", "2 hours ago", "1 day ago", "29 days ago"]);
  assert.match(relativeTime(ago(40 * 86_400), now), /^2[123] Nov 2026$/);
  assert.equal(relativeTime("nonsense", now), "");
  assert.deepEqual([-5, 1, 48, 125, 3840].map((s) => startedText(ago(s), now)), ["Started 0 seconds ago", "Started 1 second ago", "Started 48 seconds ago", "Started 2 min 5 s ago", "Started 1 h 4 min ago"]);
});

await check("log filter, copy and download", () => {
  const lines = ["Listening on :8080", "GET /health 200", "[error] Boom"].map((message, i) => ({ message, timestamp: `2027-01-01T00:00:0${i}Z` }));
  assert.equal(filterLines("  ", lines), lines);
  assert.deepEqual(filterLines("HEALTH", lines).map((l) => l.message), ["GET /health 200"]);
  assert.deepEqual(filterLines("(", lines), []);
  assert.equal(copyText(lines.slice(0, 2)), "Listening on :8080\nGET /health 200");
  assert.equal(fileText(lines.slice(0, 1)), "2027-01-01T00:00:00Z Listening on :8080\n");
  assert.equal(logFileName("d1", "build"), "d1-build.log");
});
