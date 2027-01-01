// What the canvas shows about a service, from its deployments. Pure module.
import type { ContainerFields } from "./containerState.ts";
import { isInProgress, serviceStatus } from "./deployStage.ts";
import { isManagedDb, pickConnectionDeployment, type DeploymentLike, type StatusTone } from "./serviceActions.ts";

export interface CanvasDeployment extends DeploymentLike, ContainerFields {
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

function hostOf(url: string | null | undefined): string | null {
  if (!url) return null;
  try {
    return new URL(url).host || null;
  } catch {
    return null;
  }
}

// nodeView is serviceStatus plus what only the canvas needs.
export function nodeView(serviceType: string, deployments: CanvasDeployment[]): NodeView {
  const status = serviceStatus(deployments);
  const live = pickConnectionDeployment(deployments);
  return { ...status, deploying: deployments.some((d) => isInProgress(d.status) && !d.stoppedAt), host: live && !isManagedDb(serviceType) ? hostOf(live.runtimeUrl) : null };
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
