// Checks of the container status (plan 2027-01-02, Task 2).
import assert from "node:assert/strict";
import { check } from "./harness.ts";
import { nodeView, type CanvasDeployment } from "../../src/lib/canvasStatus.ts";
import { containerKey, containerNotice, downState, type ContainerFields } from "../../src/lib/containerState.ts";
import { cardStatus, serviceStatus } from "../../src/lib/deployStage.ts";
import { serviceStates } from "../../src/lib/projectsView.ts";
import { StageNews } from "../../src/lib/stageNews.ts";

const row = (id: string, status: string, hour: number, extra: Partial<CanvasDeployment> = {}): CanvasDeployment => ({
  id, serviceId: "api", status, stoppedAt: null, hostPort: null, image: "img", createdAt: `2027-01-01T0${hour}:00:00Z`, ...extra,
});
const RUNNING: ContainerFields = { containerState: "running" };
const RESTARTING: ContainerFields = { containerState: "restarting", containerExitCode: 1 };
const STOPPED: ContainerFields = { containerState: "exited", containerExitCode: 0 };
const CRASHED: ContainerFields = { containerState: "exited", containerExitCode: 1 };
const MISSING: ContainerFields = { containerState: "missing" };

await check("a running or unknown container changes nothing", () => {
  for (const c of [{}, { containerState: null }, RUNNING, { containerState: "new-word" }]) {
    assert.equal(downState(row("a", "deployed", 1, c)), null);
    assert.deepEqual(cardStatus(row("a", "deployed", 1, c)), { label: "Active", tone: "success" });
    assert.deepEqual(serviceStatus([row("a", "deployed", 1, c)]), { label: "Online", tone: "success" });
  }
  // Only a live deployment has a container to speak of.
  assert.equal(cardStatus(row("a", "deployed", 1, { ...CRASHED, stoppedAt: "2027-01-01T02:00:00Z" })).label, "Removed");
  assert.equal(cardStatus(row("a", "failed", 1, CRASHED)).label, "Failed");
});

await check("the word and tone of each container state", () => {
  const cases: [ContainerFields, string, string][] = [
    [RESTARTING, "Restarting", "pending"],
    [STOPPED, "Stopped", "neutral"],
    [{ containerState: "exited", containerExitCode: null }, "Stopped", "neutral"],
    [{ containerState: "exited", containerExitCode: 143 }, "Stopped", "neutral"],
    [CRASHED, "Crashed", "failed"],
    [{ containerState: "exited", containerExitCode: -1 }, "Crashed", "failed"],
    [MISSING, "Not running", "failed"],
  ];
  for (const [c, label, tone] of cases) {
    const d = row("a", "deployed", 1, c);
    assert.deepEqual(cardStatus(d), { label, tone });
    assert.deepEqual(serviceStatus([d]), { label, tone });
    const building = serviceStatus([row("b", "building", 2, { image: null }), d]);
    assert.deepEqual(building, { label: `Building · ${label.toLowerCase()}`, tone: "pending" });
    assert.deepEqual(serviceStatus([row("b", "failed", 2), d]), { label: `${label} · last deploy failed`, tone: "failed" });
  }
});

await check("a restarting service is not deploying on the canvas", () => {
  assert.equal(nodeView("app", [row("a", "deployed", 1, RESTARTING)]).deploying, false);
  assert.equal(nodeView("app", [row("b", "queued", 2), row("a", "deployed", 1, RESTARTING)]).deploying, true);
  assert.equal(nodeView("app", [row("a", "deployed", 1, { ...CRASHED, runtimeUrl: "http://a.localhost/" })]).host, "a.localhost");
});

await check("the project cards do not count a stopped service as online", () => {
  const state = (c: ContainerFields) => serviceStates([row("a", "deployed", 1, c)]).get("api");
  assert.deepEqual([RUNNING, RESTARTING, STOPPED, CRASHED, MISSING].map(state), ["online", "deploying", "unknown", "failed", "failed"]);
});

await check("the card's sentences", () => {
  const now = Date.parse("2027-01-01T01:05:00Z");
  const at = { containerStateAt: "2027-01-01T01:00:00Z" };
  const say = (c: ContainerFields, db = false) => {
    const { what, next } = containerNotice(c, downState(row("a", "deployed", 1, c))!, now, db);
    return `${what} ${next}`;
  };
  assert.equal(say({ ...CRASHED, ...at }), "The app crashed 5 minutes ago with exit code 1. View the logs for the reason. Redeploy to start it again.");
  assert.equal(say({ ...STOPPED, ...at }), "The app stopped 5 minutes ago with exit code 0. View the logs for the reason. Redeploy to start it again.");
  assert.equal(say({ containerState: "exited" }), "The app stopped. View the logs for the reason. Redeploy to start it again.");
  assert.match(say({ ...CRASHED, containerExitCode: 137 }), /exit code 137\. It was killed: it ran out of memory, or it was stopped from outside\./);
  assert.match(say({ ...RESTARTING, ...at }), /noticed 5 minutes ago\. The last exit code was 1\./);
  assert.match(say({ ...MISSING, ...at }), /^The container no longer exists\. This was noticed 5 minutes ago\./);
  assert.match(say({ ...CRASHED, containerStateAt: "2026-10-01T00:00:00Z" }), /crashed on 1 Oct 2026 with/);
  const db = say({ ...CRASHED, ...at }, true);
  assert.match(db, /^The database crashed 5 minutes ago.*Its data is kept in the volume\.$/);
  assert.doesNotMatch(db, /logs/);
});

await check("containerKey moves with the state", () => {
  const keys = [{}, RUNNING, CRASHED, { ...CRASHED, containerStateAt: "2027-01-01T01:00:00Z" }].map((c) => containerKey(row("a", "deployed", 1, c)));
  assert.equal(new Set(keys).size, keys.length);
  assert.equal(containerKey(null), "");
});

await check("the live region says each container change once, nothing at first", () => {
  const news = new StageNews();
  const look = (...deployments: CanvasDeployment[]) => news.look([{ id: "api", name: "api", deployments }]);
  const live = (c: ContainerFields, id = "a", hour = 1) => row(id, "deployed", hour, c);
  assert.deepEqual(look(live(CRASHED)), []);
  assert.deepEqual(look(live(RUNNING)), ["api: online"]);
  assert.deepEqual(look(live(RUNNING)), []);
  assert.deepEqual(look(live(CRASHED)), ["api: crashed"]);
  assert.deepEqual(look(live(CRASHED)), []);
  // Not known for a while, and a restart loop, say nothing.
  assert.deepEqual(look(live({})), []);
  assert.deepEqual(look(live(RESTARTING)), []);
  assert.deepEqual(look(live(CRASHED)), []);
  assert.deepEqual(look(live(RUNNING)), ["api: online"]);
  assert.deepEqual(look(live(STOPPED)), ["api: stopped"]);
  // A new deployment says live, not online as well.
  assert.deepEqual(look(row("b", "deploying", 2), live(STOPPED)), ["api: deploying"]);
  assert.deepEqual(look(live(RUNNING, "b", 2)), ["api: live"]);
  assert.deepEqual(look(live(MISSING, "b", 2)), ["api: not running"]);
  // Down by the time it is first seen: it is not called live.
  assert.deepEqual(look(live(CRASHED, "c", 3)), ["api: crashed"]);
  // A redeploy after a crash is live before its container is observed.
  assert.deepEqual(look(row("d", "deploying", 4), live(CRASHED, "c", 3)), ["api: deploying"]);
  assert.deepEqual(look(live({}, "d", 4)), ["api: live"]);
  assert.deepEqual(look(live(RUNNING, "d", 4)), []);
  assert.deepEqual(look(live(CRASHED, "d", 4)), ["api: crashed"]);
});
