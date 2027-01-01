// Checks of the redesign review fixes UI-3, UI-4, UI-7 and UI-9.
import assert from "node:assert/strict";
import { check } from "./harness.ts";
import { freeSlotNear } from "../../src/lib/canvasLayout.ts";
import { CardPlaces } from "../../src/lib/cardPlaces.ts";
import type { CanvasDeployment } from "../../src/lib/canvasStatus.ts";
import { historyStep } from "../../src/lib/historyGuard.ts";
import { StageNews, stageOf } from "../../src/lib/stageNews.ts";

const card = (id: string, x = 0, y = 0) => ({ id, positionX: x, positionY: y });
const where = (s: { positionX: number; positionY: number }[]) => s.map((c) => [c.positionX, c.positionY]);

await check("UI-3: a moved card stays during its save, and after a failed one", () => {
  const p = new CardPlaces();
  p.move("a", { x: 5, y: 6 });
  assert.deepEqual(where(p.overlay([card("a"), card("b", 1, 1)], 1)), [[5, 6], [1, 1]]);
  // Never saved: a later load does not put it back either.
  assert.deepEqual(where(p.overlay([card("a")], 9)), [[5, 6]]);
});

await check("UI-3: after the save only a load that started later is believed", () => {
  const p = new CardPlaces();
  p.move("a", { x: 5, y: 6 });
  p.saved("a", 2);
  assert.deepEqual(where(p.overlay([card("a")], 2)), [[5, 6]]);
  assert.deepEqual(where(p.overlay([card("a", 7, 7)], 3)), [[7, 7]]);
  // Moved again: the newest place counts until it is saved too.
  p.move("a", { x: 8, y: 8 });
  assert.deepEqual(p.at("a"), { x: 8, y: 8 });
  assert.deepEqual(where(p.overlay([card("a")], 4)), [[8, 8]]);
  p.clear();
  assert.deepEqual(where(p.overlay([card("a", 1, 2)], 4)), [[1, 2]]);
});

await check("UI-7: two services created at once take two places", () => {
  const p = new CardPlaces();
  const server = [card("old", 300, 0), card("n1"), card("n2")];
  const first = freeSlotNear(p.overlay(server, 1), "n1", { x: 0, y: 0 });
  p.move("n1", first);
  const second = freeSlotNear(p.overlay(server, 2), "n2", { x: 0, y: 0 });
  assert.notDeepEqual(second, first);
});

await check("UI-4: which history moves are undone and asked about", () => {
  assert.deepEqual(historyStep(1, 0, false), { do: "ask", delta: -1 });
  assert.deepEqual(historyStep(1, 3, false), { do: "ask", delta: 2 });
  assert.deepEqual(historyStep(1, 1, true), { do: "ignore" });
  assert.deepEqual(historyStep(1, 0, true), { do: "pass" });
  assert.deepEqual(historyStep(1, undefined, false), { do: "pass" });
  assert.deepEqual(historyStep(undefined, 0, false), { do: "pass" });
});

const dep = (id: number, status: string, extra: Partial<CanvasDeployment> = {}): CanvasDeployment => ({
  id: String(id), serviceId: "s", status, stoppedAt: null, hostPort: null, image: null, createdAt: new Date(id * 1000).toISOString(), ...extra,
});

await check("UI-9: stageOf words the newest deployment", () => {
  assert.equal(stageOf([]), null);
  assert.equal(stageOf([dep(1, "deployed"), dep(2, "building")])?.word, "building");
  assert.equal(stageOf([dep(2, "queued", { image: "x" })])?.word, "deploying");
  assert.equal(stageOf([dep(2, "failed"), dep(1, "deployed")])?.word, "deploy failed");
  assert.equal(stageOf([dep(1, "deployed", { stoppedAt: "x" })]), null);
});

await check("UI-9: each stage once, and nothing on the first look", () => {
  const news = new StageNews();
  const look = (...deployments: CanvasDeployment[]) => news.look([{ id: "s", name: "api", deployments }]);
  assert.deepEqual(look(dep(1, "building")), []);
  assert.deepEqual(look(dep(1, "building")), []);
  // Built and waiting, then starting: one stage.
  assert.deepEqual(look(dep(1, "queued", { image: "x" })), ["api: deploying"]);
  assert.deepEqual(look(dep(1, "deploying", { image: "x" })), []);
  assert.deepEqual(look(dep(1, "deployed")), ["api: live"]);
  assert.deepEqual(look(dep(1, "deployed"), dep(2, "queued")), ["api: queued"]);
  assert.deepEqual(look(dep(1, "deployed"), dep(2, "failed")), ["api: deploy failed"]);
  // An older answer that arrives late repeats nothing.
  assert.deepEqual(look(dep(1, "deployed")), []);
});

await check("UI-9: a service seen later is news only while it deploys", () => {
  const news = new StageNews();
  assert.deepEqual(news.look([]), []);
  const s = (id: string, status: string) => ({ id, name: id, deployments: [dep(1, status)] });
  assert.deepEqual(news.look([s("old", "deployed"), s("new", "queued")]), ["new: queued"]);
});
