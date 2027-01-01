// A new service is created at (0, 0). When another service already sits at the
// same position the new node would hide behind it, so the canvas asks the API
// to lay the project out. Otherwise nobody's positions are touched.
export interface Positioned {
  id: string;
  positionX: number;
  positionY: number;
}

export function newServiceOverlaps(services: Positioned[], newId: string): boolean {
  const n = services.find((s) => s.id === newId);
  if (!n) return false;
  return services.some((s) => s.id !== newId && s.positionX === n.positionX && s.positionY === n.positionY);
}

// The card as it is drawn since the redesign: 240 px wide, 108 px tall, plus
// the 34 px volume strip of a deployed managed database.
export const CARD_WIDTH = 240;
export const CARD_HEIGHT = 108;
export const VOLUME_STRIP_HEIGHT = 34;
export const CARD_FOOTPRINT: Footprint = { width: CARD_WIDTH, height: CARD_HEIGHT + VOLUME_STRIP_HEIGHT };

export interface Footprint {
  width: number;
  height: number;
}

// The card before the redesign. Only the default footprint of freeSlotNear,
// whose checks (scripts/check-api-logic.ts) assert this size's grid; the
// canvas passes CARD_FOOTPRINT. The gap keeps a new node clear of its
// neighbours' edges.
export const NODE_WIDTH = 200;
export const NODE_HEIGHT = 90;
const GAP_X = 60;
const GAP_Y = 50;

function overlaps(a: { x: number; y: number }, b: { x: number; y: number }, size: Footprint): boolean {
  return Math.abs(a.x - b.x) < size.width + GAP_X && Math.abs(a.y - b.y) < size.height + GAP_Y;
}

// freeSlotNear (Part 2 gate PROD-2 / UI-3) returns the top-left corner for a
// new node: the free grid slot closest to `center` (a point in flow
// coordinates, usually the viewport centre), never overlapping another node
// (nodes other than `newId`, with a gap). Slots are searched ring by ring
// around the slot that holds the centre, closest first.
export function freeSlotNear(services: Positioned[], newId: string, center: { x: number; y: number }, maxRings = 30, size: Footprint = { width: NODE_WIDTH, height: NODE_HEIGHT }): { x: number; y: number } {
  const STEP_X = size.width + GAP_X;
  const STEP_Y = size.height + GAP_Y;
  const others = services.filter((s) => s.id !== newId).map((s) => ({ x: s.positionX, y: s.positionY }));
  const baseX = Math.round((center.x - size.width / 2) / STEP_X) * STEP_X;
  const baseY = Math.round((center.y - size.height / 2) / STEP_Y) * STEP_Y;
  const cx = center.x - size.width / 2;
  const cy = center.y - size.height / 2;
  for (let ring = 0; ring <= maxRings; ring++) {
    const candidates: { x: number; y: number }[] = [];
    for (let i = -ring; i <= ring; i++) {
      for (let j = -ring; j <= ring; j++) {
        if (Math.max(Math.abs(i), Math.abs(j)) !== ring) continue;
        candidates.push({ x: baseX + i * STEP_X, y: baseY + j * STEP_Y });
      }
    }
    candidates.sort((a, b) => Math.hypot(a.x - cx, a.y - cy) - Math.hypot(b.x - cx, b.y - cy) || a.y - b.y || a.x - b.x);
    const free = candidates.find((c) => !others.some((o) => overlaps(c, o, size)));
    if (free) return free;
  }
  // Everything near is taken: below the lowest node.
  const maxY = others.reduce((m, o) => Math.max(m, o.y), baseY);
  return { x: baseX, y: maxY + STEP_Y };
}

// canvasNodeIdAt (Part 2 gate PROD-6) is the id of the canvas node under a
// click on the panel's backdrop, so that click switches the panel to that
// node instead of only closing it. `elements` is document.elementsFromPoint.
export function canvasNodeIdAt(elements: Array<{ closest(sel: string): { getAttribute(n: string): string | null } | null }>): string | null {
  for (const el of elements) {
    const node = el.closest(".react-flow__node");
    const id = node?.getAttribute("data-id");
    if (id) return id;
  }
  return null;
}

// ---- View

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface View {
  x: number;
  y: number;
  zoom: number;
}

// The zoom below which a card's text is too small to read.
export const READABLE_ZOOM = 0.6;
const VIEW_PADDING = 0.12;

function bounds(rects: Rect[]): Rect {
  const x = Math.min(...rects.map((r) => r.x));
  const y = Math.min(...rects.map((r) => r.y));
  return { x, y, width: Math.max(...rects.map((r) => r.x + r.width)) - x, height: Math.max(...rects.map((r) => r.y + r.height)) - y };
}

function centred(r: Rect, zoom: number, box: Footprint): View {
  return { x: box.width / 2 - (r.x + r.width / 2) * zoom, y: box.height / 2 - (r.y + r.height / 2) * zoom, zoom };
}

// initialView is the view a canvas opens with: everything, at most at 100 %.
// When one far-away service would shrink the rest below READABLE_ZOOM, the
// view stays at that zoom on the densest group instead, and partial is true.
export function initialView(rects: Rect[], box: Footprint): View & { partial: boolean } {
  if (rects.length === 0 || box.width <= 0 || box.height <= 0) return { x: 0, y: 0, zoom: 1, partial: false };
  const all = bounds(rects);
  const room = 1 + VIEW_PADDING;
  const fit = Math.min(1, box.width / (all.width * room), box.height / (all.height * room));
  if (fit >= READABLE_ZOOM) return { ...centred(all, fit, box), partial: false };
  const w = box.width / READABLE_ZOOM / room;
  const h = box.height / READABLE_ZOOM / room;
  let best: Rect[] = [];
  // Every window whose left and top edges touch a card: one of them holds the
  // largest group that fits.
  for (const left of rects) {
    for (const top of rects) {
      const group = rects.filter((r) => r.x >= left.x && r.y >= top.y && r.x + r.width <= left.x + w && r.y + r.height <= top.y + h);
      if (group.length > best.length) best = group;
    }
  }
  return { ...centred(bounds(best.length > 0 ? best : [rects[0]]), READABLE_ZOOM, box), partial: true };
}

// panForPanel answers how far to move the view so that a card (in screen
// pixels, relative to the canvas) is in the part the side panel leaves free;
// null when it already is. The zoom never changes.
export function panForPanel(card: Rect, box: Footprint, panelWidth: number, margin = 24): { dx: number; dy: number } | null {
  const free = Math.max(0, box.width - panelWidth);
  const inside = card.x >= margin && card.x + card.width <= free - margin && card.y >= margin && card.y + card.height <= box.height - margin;
  if (inside) return null;
  // Too narrow for the whole card: its left part, with the name, stays visible.
  const x = Math.max(margin, (free - card.width) / 2);
  const y = card.y >= margin && card.y + card.height <= box.height - margin ? card.y : (box.height - card.height) / 2;
  return { dx: x - card.x, dy: y - card.y };
}

// ---- Flight paths

export type Side = "left" | "right" | "top" | "bottom";

export interface EdgeEnd {
  x: number;
  y: number;
  side: Side;
}

const at = (r: Rect, side: Side): EdgeEnd => ({
  side,
  x: side === "left" ? r.x : side === "right" ? r.x + r.width : r.x + r.width / 2,
  y: side === "top" ? r.y : side === "bottom" ? r.y + r.height : r.y + r.height / 2,
});

// edgeEnds picks the facing sides of two cards, so that a connection leaves
// towards the other card and never loops around its own.
export function edgeEnds(a: Rect, b: Rect): { source: EdgeEnd; target: EdgeEnd } {
  const dx = b.x + b.width / 2 - (a.x + a.width / 2);
  const dy = b.y + b.height / 2 - (a.y + a.height / 2);
  // The room between the cards; negative when they overlap on that axis.
  const gapX = Math.abs(dx) - (a.width + b.width) / 2;
  const gapY = Math.abs(dy) - (a.height + b.height) / 2;
  // Sideways when there is room for the curve: services are laid out in
  // columns, and a vertical path would run behind the cards between them.
  return gapX >= 48 || gapX >= gapY
    ? { source: at(a, dx >= 0 ? "right" : "left"), target: at(b, dx >= 0 ? "left" : "right") }
    : { source: at(a, dy >= 0 ? "bottom" : "top"), target: at(b, dy >= 0 ? "top" : "bottom") };
}

// pointOnPath is the place and heading (degrees, 0 = right) at t (0 to 1) on
// the one cubic curve of a flight path ("Mx,y Cx,y x,y x,y").
export function pointOnPath(path: string, t: number): { x: number; y: number; angle: number } {
  const [x0, y0, x1, y1, x2, y2, x3, y3] = (path.match(/-?\d+(?:\.\d+)?(?:e-?\d+)?/gi) ?? []).map(Number);
  const u = 1 - t;
  const p = (a: number, b: number, c: number, d: number) => u * u * u * a + 3 * u * u * t * b + 3 * u * t * t * c + t * t * t * d;
  const d = (a: number, b: number, c: number, e: number) => 3 * u * u * (b - a) + 6 * u * t * (c - b) + 3 * t * t * (e - c);
  return { x: p(x0, x1, x2, x3), y: p(y0, y1, y2, y3), angle: (Math.atan2(d(y0, y1, y2, y3), d(x0, x1, x2, x3)) * 180) / Math.PI };
}
