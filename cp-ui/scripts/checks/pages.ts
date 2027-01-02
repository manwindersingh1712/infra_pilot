// Checks of redesign worker A: pages (projects, auth, landing, 404).
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import {
  cardSummary, createdText, createPreviewLoader, MINI, miniLayout, parseCanvas, previewKind, serviceStates, visibleProjects,
  type CanvasPreview, type Project,
} from "../../src/lib/projectsView.ts";
import type { DeploymentLike } from "../../src/lib/serviceActions.ts";
import { check } from "./harness.ts";

const project = (id: string, name: string, createdAt: string): Project => ({ id, name, createdAt, workspaceId: "w1", role: "owner" });
const at = (serviceId: string, status: string, createdAt: string, stoppedAt: string | null = null) =>
  ({ id: `${serviceId}-${createdAt}`, serviceId, status, createdAt, stoppedAt }) as unknown as DeploymentLike;
const canvasOf = (points: [number, number][], connections: [number, number][] = []): CanvasPreview => ({
  services: points.map(([x, y], i) => ({ id: `s${i}`, x, y })),
  connections: connections.map(([a, b], i) => ({ id: `c${i}`, sourceId: `s${a}`, targetId: `s${b}` })),
});

await check("projects: filter takes every word in any letter case, sort does not change the list", () => {
  const list = [project("a", "Shop 10", "2026-01-01T00:00:00Z"), project("b", "shop 2", "2026-03-01T00:00:00Z"), project("c", "Billing", "2026-02-01T00:00:00Z")];
  const ids = (q: string, s: "newest" | "name") => visibleProjects(list, q, s).map((p) => p.id).join("");
  assert.equal(ids("", "newest"), "bca");
  assert.equal(ids("  ", "name"), "cba");
  assert.equal(ids("10 SHOP", "newest"), "a");
  assert.equal(ids("nothing", "name"), "");
  assert.equal(list.map((p) => p.id).join(""), "abc");
});

await check("projects: created text", () => {
  assert.equal(createdText("2026-04-17T10:00:00Z", "UTC"), "Created 17 Apr 2026");
  assert.equal(createdText("not a date"), "");
});

await check("projects: a service's state is shown only when known", () => {
  const rows = [
    at("live", "deployed", "2026-01-01T00:00:00Z"),
    at("redeploy", "deployed", "2026-01-01T00:00:00Z"),
    at("redeploy", "building", "2026-01-02T00:00:00Z"),
    at("failed-after-live", "deployed", "2026-01-01T00:00:00Z"),
    at("failed-after-live", "failed", "2026-01-02T00:00:00Z"),
    at("failed", "failed", "2026-01-02T00:00:00Z"),
    at("stopped", "deployed", "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"),
  ];
  const states = serviceStates(rows);
  assert.deepEqual(Object.fromEntries(states), { live: "online", redeploy: "deploying", "failed-after-live": "online", failed: "failed", stopped: "unknown" });
  // A full page may hide an older live row: failed is no longer certain.
  const full = [...rows, ...Array.from({ length: 43 }, (_, i) => at("other", "failed", `2025-01-01T00:00:${String(i).padStart(2, "0")}Z`))];
  assert.equal(full.length, 50);
  assert.equal(serviceStates(full).get("failed"), "unknown");
  assert.equal(serviceStates(full).get("live"), "online");
});

await check("projects: card summary leaves out what is not known", () => {
  const created = createdText("2026-04-17T10:00:00Z");
  const busy = new Map([["s0", "deploying"], ["elsewhere", "deploying"]] as const);
  assert.equal(cardSummary(null, busy, "2026-04-17T10:00:00Z"), created);
  assert.equal(cardSummary(canvasOf([]), busy, "2026-04-17T10:00:00Z"), `No services · ${created}`);
  assert.equal(cardSummary(canvasOf([[0, 0]]), new Map(), "x"), "1 service");
  assert.equal(cardSummary(canvasOf([[0, 0], [1, 1]]), busy, "x"), "2 services · 1 deploying");
});

await check("projects: canvas answers are read defensively", () => {
  assert.equal(parseCanvas(null), null);
  assert.equal(parseCanvas({ error: "x" }), null);
  assert.deepEqual(parseCanvas({ services: [{ id: "a", positionX: null, positionY: 4 }] }), { services: [{ id: "a", x: 0, y: 4 }], connections: [] });
});

await check("projects: an empty project is not drawn like a failed or loading one, services without a position are drawn", () => {
  assert.equal(previewKind(null), "unknown");
  assert.equal(previewKind(parseCanvas({ error: "internal" })), "unknown");
  assert.equal(previewKind(parseCanvas({ services: [], connections: [] })), "empty");
  const unplaced = parseCanvas({ services: [{ id: "a" }, { id: "b", positionX: null, positionY: null }], connections: [] });
  assert.equal(previewKind(unplaced), "services");
  const m = miniLayout(unplaced!);
  assert.equal(m.nodes.length, 2);
  for (const n of m.nodes) assert.ok(Math.abs(n.x + m.w / 2 - MINI.width / 2) < 0.2 && Math.abs(n.y + m.h / 2 - MINI.height / 2) < 0.2, JSON.stringify(n));
});

await check("projects: the miniature keeps every node inside and never larger than 58 px", () => {
  const grid = Array.from({ length: 30 }, (_, i): [number, number] => [(i % 6) * 300, Math.floor(i / 6) * 180]);
  for (const points of [[[500, 500]], [[0, 0], [300, 0]], grid, [[0, 0], [250, 0], [90000, -70000]], [[0, 0], [0, 0]]] as [number, number][][]) {
    const m = miniLayout(canvasOf(points));
    assert.equal(m.nodes.length, points.length);
    assert.ok(m.w >= 14 && m.w <= 58.1 && m.h >= 8, `size ${m.w}x${m.h}`);
    for (const n of m.nodes) assert.ok(n.x >= 0 && n.y >= 0 && n.x + m.w <= MINI.width && n.y + m.h <= MINI.height, JSON.stringify({ n, m }));
  }
  const two = miniLayout(canvasOf([[0, 0], [400, 0]], [[0, 1], [0, 0], [0, 7]]));
  assert.ok(two.nodes[0].x < two.nodes[1].x);
  assert.equal(two.paths.length, 1, "no path to itself or to a missing service");
  assert.ok(!/NaN|Infinity/.test(two.paths[0].d));
  assert.deepEqual(miniLayout(canvasOf([])).nodes, []);
});

await check("projects: at most 4 canvas requests at once, each project once, a failure answers null", async () => {
  let open = 0;
  let most = 0;
  const asked: string[] = [];
  const loader = createPreviewLoader(async (id) => {
    asked.push(id);
    most = Math.max(most, ++open);
    await new Promise((r) => setTimeout(r, 1));
    open--;
    if (id === "3") throw new Error("down");
    return { services: [], connections: [] };
  });
  const ids = Array.from({ length: 12 }, (_, i) => String(i));
  const got = await Promise.all([...ids, "5"].map((id) => loader.load(id)));
  assert.equal(most, 4);
  assert.deepEqual(asked, ids);
  assert.equal(got[3], null);
  assert.ok(got[4] && got[11]);
});

await check("projects: leaving the page drops waiting requests, and they can be asked again", async () => {
  const asked: string[] = [];
  const loader = createPreviewLoader(async (id) => {
    asked.push(id);
    return { services: [] };
  }, 1);
  const first = loader.load("a");
  const second = loader.load("b");
  loader.stop();
  assert.equal(await second, null);
  assert.ok(await first);
  assert.deepEqual(asked, ["a"]);
  assert.ok(await loader.load("b"));
  assert.deepEqual(asked, ["a", "b"]);
});

await check("landing: none of the removed claims came back (F9)", () => {
  const dir = new URL("../../src/components/landing/", import.meta.url);
  const files = [new URL("../../src/pages/LandingPage.tsx", import.meta.url), ...readdirSync(dir).map((f) => new URL(f, dir))];
  const src = files.map((f) => readFileSync(f, "utf8")).join("\n");
  for (const claim of [/websocket/i, /metric/i, /pricing/i, /automatically/i, /monitor/i, /full build/i, /free/i, /autoscal/i, /multi-region/i, /custom domain/i, /uptime/i]) {
    // Comments may explain; the page's text may not claim.
    assert.ok(!claim.test(src.replace(/^\s*\/\/.*$/gm, "")), String(claim));
  }
});
