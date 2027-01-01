// What the container of a live deployment does, from the three fields the
// worker records (container status plan, Task 2). Pure module.
import { relativeTime } from "./relativeTime.ts";

export interface ContainerFields {
  // "running", "restarting", "exited" or "missing"; null or absent: not known.
  containerState?: string | null;
  containerExitCode?: number | null;
  // When the state last changed.
  containerStateAt?: string | null;
}

export type DownState = "restarting" | "stopped" | "crashed" | "missing";

// The exit code of an app that was asked to stop (docker stop) and has no
// handler for it: not a crash.
const SIGTERM_EXIT = 143;

// downState says how a live deployment is not serving; null while its
// container runs, when nothing is known (an older API, a worker that is down)
// and for a deployment that is not live.
export function downState(d: ContainerFields & { status: string; stoppedAt?: string | null }): DownState | null {
  if (d.status !== "deployed" || d.stoppedAt) return null;
  switch (d.containerState) {
    case "restarting":
      return "restarting";
    case "exited":
      return d.containerExitCode && d.containerExitCode !== SIGTERM_EXIT ? "crashed" : "stopped";
    case "missing":
      return "missing";
    default:
      return null;
  }
}

// containerKey changes whenever the recorded state does.
export function containerKey(d: (ContainerFields & { id: string }) | null): string {
  return d ? [d.id, d.containerState ?? "", d.containerExitCode ?? "", d.containerStateAt ?? ""].join("|") : "";
}

export const NOT_ANSWERING = "It does not answer now.";

// containerNotice is what the live deployment's card says about a container
// that does not run: what happened and since when, then the next step.
export function containerNotice(d: ContainerFields, down: DownState, now: number, database: boolean): { what: string; next: string } {
  const since = d.containerStateAt ? relativeTime(d.containerStateAt, now) : "";
  const ago = since && ` ${/^\d+ \w+ \d{4}$/.test(since) ? `on ${since}` : since}`;
  const code = d.containerExitCode ?? null;
  const thing = database ? "database" : "app";
  const withCode = code === null ? "" : ` with exit code ${code}`;
  const killed = code === 137 ? " It was killed: it ran out of memory, or it was stopped from outside." : "";
  // A database has no Logs tab.
  const logs = database ? "" : "View the logs for the reason. ";
  const kept = database ? " Its data is kept in the volume." : "";
  switch (down) {
    case "restarting":
      return {
        what: `The ${thing} keeps stopping and is being restarted.${since && ` This was noticed${ago}.`}${code === null ? "" : ` The last exit code was ${code}.`}${killed}`,
        next: `${logs}Redeploy once the cause is fixed.${kept}`,
      };
    case "stopped":
      return { what: `The ${thing} stopped${ago}${withCode}.`, next: `${logs}Redeploy to start it again.${kept}` };
    case "crashed":
      return { what: `The ${thing} crashed${ago}${withCode}.${killed}`, next: `${logs}Redeploy to start it again.${kept}` };
    case "missing":
      return { what: `The container no longer exists.${since && ` This was noticed${ago}.`}`, next: `${logs}Redeploy to create it again.${kept}` };
  }
}
