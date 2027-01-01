// What a deployment's card and flight track show, from the only data the API
// has: the status, whether an image is recorded, and stoppedAt. Pure module.
import { downState, type ContainerFields, type DownState } from "./containerState.ts";
import { isManagedDb, pickConnectionDeployment, type DeploymentLike, type StatusTone } from "./serviceActions.ts";

export interface StageDeployment extends ContainerFields {
  status: string;
  image?: string | null;
  stoppedAt?: string | null;
}

export function isInProgress(status: string): boolean {
  return status === "queued" || status === "building" || status === "deploying";
}

// The four waypoints, by what the service does between Queued and Live.
export function stageLabels(serviceType?: string): [string, string, string, string] {
  if (serviceType === "image") return ["Queued", "Pull image", "Deploy", "Live"];
  if (serviceType && isManagedDb(serviceType)) return ["Queued", "Prepare", "Start", "Live"];
  return ["Queued", "Build", "Deploy", "Live"];
}

export interface DeployStage {
  // The waypoint the deployment is at, 1 to 4.
  at: 1 | 2 | 3 | 4;
  // waiting: built and queued again until the deploy phase starts.
  state: "running" | "waiting" | "done" | "failed";
  // The waypoints' words; a failed one reads Failed.
  labels: string[];
  // The track in one sentence, for a screen reader.
  text: string;
}

// deployStage places a deployment on the track, or answers null for a status
// this UI does not know.
// F1: the worker sets a built deployment back to queued (MarkBuilt); its image
// tells it from one that has not started.
// F2: a failed deployment without an image failed before its image was ready.
// It may not have started a build at all, so that waypoint says only Failed.
export function deployStage(d: StageDeployment, serviceType?: string): DeployStage | null {
  const labels: string[] = [...stageLabels(serviceType)];
  const stage = (at: DeployStage["at"], state: DeployStage["state"], note = ""): DeployStage => {
    if (state === "failed") labels[at - 1] = "Failed";
    return { at, state, labels, text: `Stage ${at} of 4: ${labels[at - 1]}${note}` };
  };
  switch (d.status) {
    case "queued":
      return d.image ? stage(3, "waiting", ", waiting to start") : stage(1, "running");
    case "building":
      return stage(2, "running");
    case "deploying":
      return stage(3, "running");
    case "deployed":
      return stage(4, "done", d.stoppedAt ? ", removed since" : "");
    case "failed":
      return stage(d.image ? 3 : 2, "failed");
    default:
      return null;
  }
}

// progressWord is the word for a deployment on its way, null for any other. A
// deployment waits as "queued" twice, before the build and, with an image,
// after it (F1); the second wait is part of the deploy.
export function progressWord(d: StageDeployment): string | null {
  if (d.stoppedAt) return null;
  if (d.status === "building") return "Building";
  if (d.status === "deploying" || (d.status === "queued" && d.image)) return "Deploying";
  return d.status === "queued" ? "Queued" : null;
}

// The words for a live deployment whose container does not run.
const DOWN: Record<DownState, { label: string; tone: StatusTone }> = {
  restarting: { label: "Restarting", tone: "pending" },
  stopped: { label: "Stopped", tone: "neutral" },
  crashed: { label: "Crashed", tone: "failed" },
  missing: { label: "Not running", tone: "failed" },
};

// cardStatus words one deployment: its card, its history row, the log picker
// (F3). A live one is Active, or says how its container stopped, and a replaced
// one is Removed; a failed one stays
// Failed, also once stopped.
export function cardStatus(d: StageDeployment): { label: string; tone: StatusTone } {
  const down = downState(d);
  if (down) return DOWN[down];
  if (d.status === "deployed") return d.stoppedAt ? { label: "Removed", tone: "neutral" } : { label: "Active", tone: "success" };
  if (d.status === "failed") return { label: "Failed", tone: "failed" };
  const word = progressWord(d);
  return word ? { label: word, tone: "pending" } : { label: d.status.charAt(0).toUpperCase() + d.status.slice(1), tone: "neutral" };
}

function newestOf<T extends DeploymentLike>(deployments: T[]): T | null {
  return deployments.reduce<T | null>((best, d) => (best === null || Date.parse(d.createdAt) > Date.parse(best.createdAt) ? d : best), null);
}

// serviceStatus is the one status of a service (F5; the table in the redesign
// spec 8.3), on the canvas and beside the panel's title. A service that keeps
// serving during or after another deployment says both; a failed first deploy
// is not "Offline". A live deployment whose container does not run never says
// Online: "Building · crashed", "Crashed · last deploy failed". The order of the list does not matter.
export function serviceStatus(deployments: (StageDeployment & DeploymentLike)[]): { label: string; tone: StatusTone } {
  const live = pickConnectionDeployment(deployments);
  const downAs = live && downState(live);
  const down = downAs && DOWN[downAs];
  // Any unfinished deployment counts, also one that a newer, already failed
  // one overtook.
  const running = newestOf(deployments.filter((d) => progressWord(d) !== null));
  if (running) return { label: down ? `${progressWord(running)} · ${down.label.toLowerCase()}` : live ? "Online · deploying" : progressWord(running)!, tone: "pending" };
  if (newestOf(deployments)?.status === "failed") return { label: live ? `${down ? down.label : "Online"} · last deploy failed` : "Deploy failed", tone: "failed" };
  if (down) return down;
  return live ? { label: "Online", tone: "success" } : { label: "Offline", tone: "neutral" };
}

// splitDeployments orders the Deployments tab: the newest, the live one when
// that is another, then the history.
export function splitDeployments<T extends StageDeployment & DeploymentLike & { id: string }>(newestFirst: T[]): { newest: T | null; live: T | null; history: T[] } {
  const newest = newestFirst[0] ?? null;
  const current = pickConnectionDeployment(newestFirst);
  const live = current && current.id !== newest?.id ? current : null;
  return { newest, live, history: newestFirst.filter((d) => d.id !== newest?.id && d.id !== live?.id) };
}

// shownLogId is the deployment whose logs are open (F4): the one the user
// chose, whatever a poll brings; the newest only while nothing is chosen.
export function shownLogId(chosen: string | null, newestFirst: { id: string }[]): string | null {
  return chosen ?? newestFirst[0]?.id ?? null;
}
