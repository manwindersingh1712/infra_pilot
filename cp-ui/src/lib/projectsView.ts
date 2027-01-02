// Pure helpers of the projects page: filter and sort, the card's texts, the
// service states known from one deployments request, the geometry of the
// canvas miniature, and the queue that limits canvas requests. No React and
// no fetch, so scripts/checks/pages.ts can test them.
import { downState, type ContainerFields, type DownState } from "./containerState.ts";
import { pickConnectionDeployment, type DeploymentLike } from "./serviceActions.ts";

export interface Project {
  id: string;
  name: string;
  // Absent for a workspace guest.
  createdAt?: string;
  workspaceId: string;
  // The signed-in user's role on the project; "guest" when they can open only
  // something in it.
  role: string;
}

export type ProjectSort = "newest" | "name";

// The filter field appears from this many projects.
export const FILTER_FROM = 6;
// GET /deployments answers at most this many rows (the newest ones).
export const DEPLOYMENTS_PAGE = 50;

// visibleProjects filters by name (every typed word must occur, any letter
// case) and sorts a copy.
export function visibleProjects<T extends Project>(projects: T[], query: string, sort: ProjectSort): T[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const list = projects.filter((p) => {
    const name = p.name.toLowerCase();
    return words.every((w) => name.includes(w));
  });
  return list.sort((a, b) =>
    sort === "name"
      ? a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" })
      : (Date.parse(b.createdAt ?? "") || 0) - (Date.parse(a.createdAt ?? "") || 0)
  );
}

// createdText is "Created 17 Apr 2026" in the viewer's time zone, "" for a
// date that cannot be read.
export function createdText(iso: string, timeZone?: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return `Created ${new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric", timeZone }).format(d)}`;
}

export type MiniStatus = "online" | "deploying" | "failed" | "unknown";

// A live service whose container does not run.
const DOWN: Record<DownState, MiniStatus> = { restarting: "deploying", stopped: "unknown", crashed: "failed", missing: "failed" };

const IN_PROGRESS = new Set(["queued", "building", "deploying"]);

// serviceStates answers the state of each service that the newest deployments
// show. A service whose only rows are failed could still be live through a row
// beyond the page, so it is "failed" only when the list is complete.
export function serviceStates(deployments: (DeploymentLike & ContainerFields)[]): Map<string, MiniStatus> {
  const complete = deployments.length < DEPLOYMENTS_PAGE;
  const byService = new Map<string, (DeploymentLike & ContainerFields)[]>();
  for (const d of deployments) {
    if (!d.serviceId) continue;
    const rows = byService.get(d.serviceId);
    if (rows) rows.push(d);
    else byService.set(d.serviceId, [d]);
  }
  const out = new Map<string, MiniStatus>();
  for (const [id, rows] of byService) {
    const newest = rows.reduce((a, b) => (Date.parse(b.createdAt) > Date.parse(a.createdAt) ? b : a));
    const live = pickConnectionDeployment(rows);
    const down = live && downState(live);
    if (rows.some((d) => IN_PROGRESS.has(d.status) && !d.stoppedAt)) out.set(id, "deploying");
    else if (live) out.set(id, down ? DOWN[down] : "online");
    else if (newest.status === "failed" && complete) out.set(id, "failed");
    else out.set(id, "unknown");
  }
  return out;
}

export interface CanvasPreview {
  services: { id: string; x: number; y: number }[];
  connections: { id: string; sourceId: string; targetId: string }[];
}

// parseCanvas reads GET /projects/:id/canvas, null when it is not one.
export function parseCanvas(raw: unknown): CanvasPreview | null {
  if (typeof raw !== "object" || raw === null) return null;
  const { services, connections } = raw as { services?: unknown; connections?: unknown };
  if (!Array.isArray(services)) return null;
  const num = (v: unknown) => (typeof v === "number" && Number.isFinite(v) ? v : 0);
  return {
    services: services.map((s) => ({ id: String(s.id), x: num(s.positionX), y: num(s.positionY) })),
    connections: (Array.isArray(connections) ? connections : []).map((c) => ({ id: String(c.id), sourceId: String(c.sourceId), targetId: String(c.targetId) })),
  };
}

// previewKind says what a card's miniature draws: "unknown" while the canvas
// is loading or after it failed, "empty" for a project without services.
export function previewKind(canvas: CanvasPreview | null): "unknown" | "empty" | "services" {
  if (!canvas) return "unknown";
  return canvas.services.length === 0 ? "empty" : "services";
}

// cardSummary is the card's second line: "3 services · 1 deploying · Created
// 17 Apr 2026". What is not known is left out.
export function cardSummary(canvas: CanvasPreview | null, states: Map<string, MiniStatus>, createdAt: string | undefined): string {
  const parts: string[] = [];
  if (canvas) {
    const n = canvas.services.length;
    parts.push(n === 0 ? "No services" : n === 1 ? "1 service" : `${n} services`);
    const busy = canvas.services.filter((s) => states.get(s.id) === "deploying").length;
    if (busy > 0) parts.push(`${busy} deploying`);
  }
  const created = createdAt === undefined ? "" : createdText(createdAt);
  if (created) parts.push(created);
  return parts.join(" · ");
}

// ---- miniature geometry

export const MINI = { width: 280, height: 132, pad: 16 } as const;
// A canvas node's size, and the largest and smallest it is drawn.
const NODE = { w: 240, h: 124 } as const;
const MAX_SCALE = 58 / NODE.w;
const MIN_NODE = { w: 14, h: 8 } as const;

export interface MiniNode {
  id: string;
  x: number;
  y: number;
}
export interface MiniLayout {
  w: number;
  h: number;
  nodes: MiniNode[];
  paths: { id: string; d: string }[];
}

const r1 = (n: number) => Math.round(n * 10) / 10;

// miniLayout fits the real positions into the miniature, centred. Nodes never
// grow beyond 58 px, and never shrink below a visible size, however far one
// service was dragged away.
export function miniLayout({ services, connections }: CanvasPreview): MiniLayout {
  if (services.length === 0) return { w: 0, h: 0, nodes: [], paths: [] };
  const xs = services.map((s) => s.x);
  const ys = services.map((s) => s.y);
  const minX = Math.min(...xs);
  const minY = Math.min(...ys);
  const spanX = Math.max(...xs) - minX;
  const spanY = Math.max(...ys) - minY;
  const room = { w: MINI.width - 2 * MINI.pad, h: MINI.height - 2 * MINI.pad };
  const scale = Math.min(MAX_SCALE, room.w / (spanX + NODE.w), room.h / (spanY + NODE.h));
  const w = Math.max(MIN_NODE.w, NODE.w * scale);
  const h = Math.max(MIN_NODE.h, NODE.h * scale);
  // Recomputed for the clamped node, so the outermost ones stay inside.
  const kx = spanX > 0 ? Math.min(scale, (room.w - w) / spanX) : 0;
  const ky = spanY > 0 ? Math.min(scale, (room.h - h) / spanY) : 0;
  const left = (MINI.width - spanX * kx - w) / 2;
  const top = (MINI.height - spanY * ky - h) / 2;
  const at = new Map(services.map((s) => [s.id, { x: left + (s.x - minX) * kx, y: top + (s.y - minY) * ky }]));
  const paths = connections.flatMap((c) => {
    const a = at.get(c.sourceId);
    const b = at.get(c.targetId);
    if (!a || !b || a === b) return [];
    return [{ id: c.id, d: flightPath(a, b, w, h) }];
  });
  return { w: r1(w), h: r1(h), nodes: services.map((s) => ({ id: s.id, x: r1(at.get(s.id)!.x), y: r1(at.get(s.id)!.y) })), paths };
}

// flightPath curves between the facing edges of two equal boxes.
function flightPath(a: { x: number; y: number }, b: { x: number; y: number }, w: number, h: number): string {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  if (Math.abs(dx) >= w) {
    const [x1, x2] = dx > 0 ? [a.x + w, b.x] : [a.x, b.x + w];
    const mid = (x1 + x2) / 2;
    return `M${r1(x1)} ${r1(a.y + h / 2)}C${r1(mid)} ${r1(a.y + h / 2)} ${r1(mid)} ${r1(b.y + h / 2)} ${r1(x2)} ${r1(b.y + h / 2)}`;
  }
  const [y1, y2] = dy > 0 ? [a.y + h, b.y] : [a.y, b.y + h];
  const mid = (y1 + y2) / 2;
  return `M${r1(a.x + w / 2)} ${r1(y1)}C${r1(a.x + w / 2)} ${r1(mid)} ${r1(b.x + w / 2)} ${r1(mid)} ${r1(b.x + w / 2)} ${r1(y2)}`;
}

// ---- request queue

export interface PreviewLoader {
  load(id: string): Promise<CanvasPreview | null>;
  // stop drops what has not started (the page was left). load works again after.
  stop(): void;
}

// createPreviewLoader asks for each project's canvas once, at most `max` at a
// time. A failure answers null: a card without its miniature, never an error.
export function createPreviewLoader(fetchCanvas: (id: string) => Promise<unknown>, max = 4): PreviewLoader {
  const known = new Map<string, Promise<CanvasPreview | null>>();
  let waiting: { id: string; start: () => void; drop: () => void }[] = [];
  let running = 0;

  function next() {
    while (running < max && waiting.length > 0) {
      running++;
      waiting.shift()!.start();
    }
  }

  return {
    load(id) {
      const have = known.get(id);
      if (have) return have;
      const p = new Promise<CanvasPreview | null>((resolve) => {
        waiting.push({
          id,
          drop: () => resolve(null),
          start: () => {
            fetchCanvas(id)
              .then(parseCanvas)
              .catch(() => null)
              .then((c) => {
                running--;
                resolve(c);
                next();
              });
          },
        });
      });
      known.set(id, p);
      next();
      return p;
    },
    stop() {
      const dropped = waiting;
      waiting = [];
      for (const w of dropped) {
        known.delete(w.id);
        w.drop();
      }
    },
  };
}
