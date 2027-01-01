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

// Node footprint used for placement (ServiceNode is 200 px wide and about
// 90 px tall); the gap keeps a new node clear of its neighbours' edges.
export const NODE_WIDTH = 200;
export const NODE_HEIGHT = 90;
const GAP_X = 60;
const GAP_Y = 50;
const STEP_X = NODE_WIDTH + GAP_X;
const STEP_Y = NODE_HEIGHT + GAP_Y;

function overlaps(a: { x: number; y: number }, b: { x: number; y: number }): boolean {
  return Math.abs(a.x - b.x) < NODE_WIDTH + GAP_X && Math.abs(a.y - b.y) < NODE_HEIGHT + GAP_Y;
}

// freeSlotNear (Part 2 gate PROD-2 / UI-3) returns the top-left corner for a
// new node: the free grid slot closest to `center` (a point in flow
// coordinates, usually the viewport centre), never overlapping another node
// (nodes other than `newId`, with a gap). Slots are searched ring by ring
// around the slot that holds the centre, closest first.
export function freeSlotNear(services: Positioned[], newId: string, center: { x: number; y: number }, maxRings = 30): { x: number; y: number } {
  const others = services.filter((s) => s.id !== newId).map((s) => ({ x: s.positionX, y: s.positionY }));
  const baseX = Math.round((center.x - NODE_WIDTH / 2) / STEP_X) * STEP_X;
  const baseY = Math.round((center.y - NODE_HEIGHT / 2) / STEP_Y) * STEP_Y;
  const cx = center.x - NODE_WIDTH / 2;
  const cy = center.y - NODE_HEIGHT / 2;
  for (let ring = 0; ring <= maxRings; ring++) {
    const candidates: { x: number; y: number }[] = [];
    for (let i = -ring; i <= ring; i++) {
      for (let j = -ring; j <= ring; j++) {
        if (Math.max(Math.abs(i), Math.abs(j)) !== ring) continue;
        candidates.push({ x: baseX + i * STEP_X, y: baseY + j * STEP_Y });
      }
    }
    candidates.sort((a, b) => Math.hypot(a.x - cx, a.y - cy) - Math.hypot(b.x - cx, b.y - cy) || a.y - b.y || a.x - b.x);
    const free = candidates.find((c) => !others.some((o) => overlaps(c, o)));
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
