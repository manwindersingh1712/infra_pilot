import type { ContainerFields } from "../../lib/containerState";

// A row of GET /deployments?serviceId=.
export interface Deployment extends ContainerFields {
  id: string;
  serviceId: string;
  commitSha: string;
  builtCommitSha?: string | null;
  image: string | null;
  runtimeUrl: string | null;
  status: string;
  hostPort: number | null;
  containerPort: number | null;
  createdAt: string;
  stoppedAt: string | null;
  // Plan 4: null for legacy builds; buildInfo guarantees only builder and
  // providers; warnings [] when none.
  builder?: string | null;
  buildInfo?: unknown;
  warnings?: string[] | null;
  // Plan 5: what started it ("manual" or "push"), and a push's commit.
  trigger?: string;
  commitMessage?: string | null;
  commitAuthor?: string | null;
  commitUrl?: string | null;
  // The signed-in user's role on this deployment.
  role?: string;
}

// The state of the "Set Target port to <p>" button on a discovery warning
// (Task 9 PROD-4).
export interface PortAction {
  port: number;
  state: "saving" | "saved" | "error";
  text?: string;
}
