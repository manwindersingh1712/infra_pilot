// What the canvas shows about a service, from its deployments. Pure module.
import { isManagedDb, pickConnectionDeployment, type DeploymentLike, type StatusTone } from "./serviceActions.ts";

export interface CanvasDeployment extends DeploymentLike {
  id: string;
  image?: string | null;
  runtimeUrl?: string | null;
}

export interface NodeView {
  label: string;
  tone: StatusTone;
  // A deployment is on its way: the connections light up and the page polls.
  deploying: boolean;
  // The public host of a live routed service.
  host: string | null;
}

const time = (d: DeploymentLike) => Date.parse(d.createdAt);

function newestOf(deployments: CanvasDeployment[]): CanvasDeployment | null {
  return deployments.reduce<CanvasDeployment | null>((best, d) => (best === null || time(d) > time(best) ? d : best), null);
}

// progressLabel: a deployment waits as "queued" twice, before the build and,
// with an image, after it (F1); the second wait is part of the deploy.
function progressLabel(d: CanvasDeployment): string | null {
  if (d.stoppedAt) return null;
  if (d.status === "building") return "Building";
  if (d.status === "deploying") return "Deploying";
  if (d.status === "queued") return d.image ? "Deploying" : "Queued";
  return null;
}

function hostOf(url: string | null | undefined): string | null {
  if (!url) return null;
  try {
    return new URL(url).host || null;
  } catch {
    return null;
  }
}

// nodeView is a node's status line (F5): a live service that redeploys, or
// whose last deploy failed, says both; a failed first deploy is not "Offline".
export function nodeView(serviceType: string, deployments: CanvasDeployment[]): NodeView {
  const live = pickConnectionDeployment(deployments);
  const newest = newestOf(deployments);
  // Any unfinished deployment counts, also one that a newer, already failed
  // one overtook.
  const running = newestOf(deployments.filter((d) => progressLabel(d) !== null));
  const host = live && !isManagedDb(serviceType) ? hostOf(live.runtimeUrl) : null;
  if (running) return { label: live ? "Online · deploying" : progressLabel(running)!, tone: "pending", deploying: true, host };
  if (newest?.status === "failed") return { label: live ? "Online · last deploy failed" : "Deploy failed", tone: "failed", deploying: false, host };
  return live ? { label: "Online", tone: "success", deploying: false, host } : { label: "Offline", tone: "neutral", deploying: false, host: null };
}

// needsOwnDeployments says whether GET /deployments (the caller's newest 50)
// is too short to know the service's state: it has more deployments than are
// listed, and none of the listed ones is live.
export function needsOwnDeployments(deploymentCount: number, known: CanvasDeployment[]): boolean {
  return deploymentCount > known.length && pickConnectionDeployment(known) === null;
}

// mergeDeployments adds older rows to the newest ones; a row in both is taken
// from the newest list.
export function mergeDeployments(newest: CanvasDeployment[], older: CanvasDeployment[]): CanvasDeployment[] {
  const seen = new Set(newest.map((d) => d.id));
  return [...newest, ...older.filter((d) => !seen.has(d.id))];
}

// The planes that move at the same time, at most.
export const MAX_PLANES = 6;

export interface Flight {
  // The end that deploys; the target when both do.
  towards: "source" | "target";
  plane: boolean;
}

// flightsOf answers the connections with a deploying end, by id. The first
// MAX_PLANES carry a plane, the rest only the colour.
export function flightsOf(connections: { id: string; sourceId: string; targetId: string }[], deploying: ReadonlySet<string>): Map<string, Flight> {
  const flights = new Map<string, Flight>();
  for (const c of connections) {
    const towards = deploying.has(c.targetId) ? "target" : deploying.has(c.sourceId) ? "source" : null;
    if (towards) flights.set(c.id, { towards, plane: flights.size < MAX_PLANES });
  }
  return flights;
}
