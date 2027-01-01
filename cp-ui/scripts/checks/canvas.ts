// Checks of redesign worker B: canvas, new service menu, command palette.
import assert from "node:assert/strict";
import { check } from "./harness.ts";
import { CARD_FOOTPRINT, READABLE_ZOOM, edgeEnds, freeSlotNear, initialView, panForPanel, pointOnPath, type Rect } from "../../src/lib/canvasLayout.ts";
import { MAX_PLANES, flightsOf, mergeDeployments, needsOwnDeployments, nodeView, type CanvasDeployment } from "../../src/lib/canvasStatus.ts";
import { moveIndex, rankCommands } from "../../src/lib/commands.ts";

const dep = (id: number, status: string, extra: Partial<CanvasDeployment> = {}): CanvasDeployment => ({
  id: String(id), serviceId: "s", status, stoppedAt: null, hostPort: null, image: null, createdAt: new Date(id * 1000).toISOString(), ...extra,
});
const line = (type: string, deps: CanvasDeployment[]) => {
  const v = nodeView(type, deps);
  return [v.label, v.tone, v.deploying];
};

await check("nodeView: the status table (F5)", () => {
  const live = dep(1, "deployed");
  assert.deepEqual(line("app", [live, dep(2, "building")]), ["Online · deploying", "pending", true]);
  assert.deepEqual(line("app", [live, dep(2, "failed")]), ["Online · last deploy failed", "failed", false]);
  assert.deepEqual(line("app", [live]), ["Online", "success", false]);
  assert.deepEqual(line("app", [dep(1, "failed"), dep(2, "deployed")]), ["Online", "success", false]);
  assert.deepEqual(line("app", [dep(1, "queued")]), ["Queued", "pending", true]);
  assert.deepEqual(line("app", [dep(1, "building")]), ["Building", "pending", true]);
  assert.deepEqual(line("app", [dep(1, "deploying")]), ["Deploying", "pending", true]);
  assert.deepEqual(line("app", [dep(1, "failed")]), ["Deploy failed", "failed", false]);
  assert.deepEqual(line("app", []), ["Offline", "neutral", false]);
  assert.deepEqual(line("app", [dep(1, "deployed", { stoppedAt: "2026-01-01T00:00:00Z" })]), ["Offline", "neutral", false]);
  // Built and waiting to deploy: not back to "Queued" (F1).
  assert.deepEqual(line("app", [dep(1, "queued", { image: "x" })]), ["Deploying", "pending", true]);
  // The order of the list does not matter.
  assert.deepEqual(line("app", [dep(2, "failed"), live]), line("app", [live, dep(2, "failed")]));
});

await check("nodeView: the public host only of a live routed service", () => {
  const live = dep(1, "deployed", { runtimeUrl: "http://abc.localhost:8081/" });
  assert.equal(nodeView("app", [live]).host, "abc.localhost:8081");
  assert.equal(nodeView("app", [{ ...live, stoppedAt: "2026-01-01T00:00:00Z" }]).host, null);
  assert.equal(nodeView("postgres", [live]).host, null);
  assert.equal(nodeView("app", [{ ...live, runtimeUrl: "not a url" }]).host, null);
});

await check("needsOwnDeployments, mergeDeployments: a service missing from the newest 50", () => {
  assert.equal(needsOwnDeployments(3, []), true);
  assert.equal(needsOwnDeployments(3, [dep(9, "building")]), true);
  assert.equal(needsOwnDeployments(3, [dep(9, "deployed")]), false);
  assert.equal(needsOwnDeployments(0, []), false);
  const merged = mergeDeployments([dep(2, "deployed")], [dep(2, "building"), dep(1, "failed")]);
  assert.deepEqual(merged.map((d) => d.status), ["deployed", "failed"]);
});

await check("flightsOf: planes only while an end deploys, towards it, at most six", () => {
  const c = (id: string, sourceId: string, targetId: string) => ({ id, sourceId, targetId });
  assert.equal(flightsOf([c("1", "a", "b")], new Set()).size, 0);
  assert.equal(flightsOf([c("1", "a", "b")], new Set([""])).size, 0);
  const f = flightsOf([c("1", "a", "b"), c("2", "b", "a"), c("3", "x", "y")], new Set(["a"]));
  assert.deepEqual(f.get("1"), { towards: "source", plane: true });
  assert.deepEqual(f.get("2"), { towards: "target", plane: true });
  assert.equal(f.has("3"), false);
  assert.equal(flightsOf([c("1", "a", "b")], new Set(["a", "b"])).get("1")?.towards, "target");
  const many = flightsOf(Array.from({ length: 9 }, (_, i) => c(String(i), "a", `b${i}`)), new Set(["a"]));
  assert.equal(many.size, 9);
  assert.equal([...many.values()].filter((v) => v.plane).length, MAX_PLANES);
});

const card = (x: number, y: number): Rect => ({ x, y, width: 240, height: 108 });

await check("initialView: everything at most at 100 %, else the densest group at a readable zoom", () => {
  const box = { width: 1380, height: 840 };
  const one = initialView([card(1000, 500)], box);
  assert.equal(one.zoom, 1);
  assert.equal(one.partial, false);
  assert.equal(one.x + 1120 * one.zoom, 690);
  assert.equal(one.y + 554 * one.zoom, 420);
  const group = [card(0, 0), card(300, 0), card(0, 200)];
  const far = initialView([card(9000, 4000), ...group], box);
  assert.equal(far.zoom, READABLE_ZOOM);
  assert.equal(far.partial, true);
  for (const r of group) {
    const x = r.x * far.zoom + far.x;
    const y = r.y * far.zoom + far.y;
    assert.ok(x >= 0 && y >= 0 && x + r.width * far.zoom <= box.width && y + r.height * far.zoom <= box.height, "the group is in view");
  }
  assert.deepEqual(initialView([], box), { x: 0, y: 0, zoom: 1, partial: false });
});

await check("panForPanel: only when needed, into the free part", () => {
  const box = { width: 1380, height: 840 };
  assert.equal(panForPanel(card(100, 100), box, 800), null);
  const move = panForPanel(card(900, 100), box, 800)!;
  assert.equal(900 + move.dx, (580 - 240) / 2);
  assert.equal(move.dy, 0);
  // No room for the whole card: its left edge stays visible.
  assert.equal(900 + panForPanel(card(900, 100), box, 1300)!.dx, 24);
});

await check("edgeEnds: the facing sides", () => {
  const sides = (a: Rect, b: Rect) => {
    const e = edgeEnds(a, b);
    return [e.source.side, e.target.side];
  };
  assert.deepEqual(sides(card(0, 0), card(400, 50)), ["right", "left"]);
  assert.deepEqual(sides(card(400, 50), card(0, 0)), ["left", "right"]);
  assert.deepEqual(sides(card(0, 0), card(40, 300)), ["bottom", "top"]);
  assert.deepEqual(sides(card(0, 300), card(40, 0)), ["top", "bottom"]);
  // Another column, far below: still sideways, not behind the cards between.
  assert.deepEqual(sides(card(0, 0), card(400, 900)), ["right", "left"]);
});

await check("pointOnPath: place and heading on the curve", () => {
  const p = "M0,0 C50,0 50,100 100,100";
  assert.deepEqual(pointOnPath(p, 0), { x: 0, y: 0, angle: 0 });
  const mid = pointOnPath(p, 0.5);
  assert.equal(mid.x, 50);
  assert.equal(mid.y, 50);
  assert.ok(mid.angle > 45 && mid.angle < 90);
  assert.equal(pointOnPath("M-10.5,0 C-20,0 -30,0 -40,0", 1).x, -40);
});

await check("freeSlotNear: the redesigned card keeps its distance", () => {
  const taken = { id: "a", positionX: 0, positionY: 0 };
  const p = freeSlotNear([taken], "new", { x: 120, y: 71 }, undefined, CARD_FOOTPRINT);
  assert.ok(Math.abs(p.x) >= 300 || Math.abs(p.y) >= 192, JSON.stringify(p));
});

await check("rankCommands: prefix first, then words, keywords and substrings", () => {
  const list = [
    { label: "my-postgres" }, { label: "Copy service ID of api", searchOnly: true }, { label: "New database", keywords: ["postgres"] }, { label: "postgres" }, { label: "xpostgresx" }, { label: "api" },
  ];
  const labels = (q: string) => rankCommands(list, q).map((c) => c.label);
  assert.deepEqual(labels("post"), ["postgres", "my-postgres", "New database", "xpostgresx"]);
  assert.deepEqual(labels("  POST "), labels("post"));
  assert.deepEqual(labels("api"), ["api", "Copy service ID of api"]);
  assert.deepEqual(labels("copy api"), ["Copy service ID of api"]);
  assert.deepEqual(labels("zzz"), []);
  assert.deepEqual(labels(" "), ["my-postgres", "New database", "postgres", "xpostgresx", "api"]);
});

await check("moveIndex: wraps, and ignores other keys", () => {
  assert.equal(moveIndex(0, "ArrowDown", 3), 1);
  assert.equal(moveIndex(2, "ArrowDown", 3), 0);
  assert.equal(moveIndex(0, "ArrowUp", 3), 2);
  assert.equal(moveIndex(-1, "ArrowDown", 3), 0);
  assert.equal(moveIndex(0, "a", 3), -1);
  assert.equal(moveIndex(-1, "ArrowDown", 0), -1);
});
