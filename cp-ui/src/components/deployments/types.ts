// A row of GET /deployments?serviceId=.
export interface Deployment {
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
}

// The state of the "Set Target port to <p>" button on a discovery warning
// (Task 9 PROD-4).
export interface PortAction {
  port: number;
  state: "saving" | "saved" | "error";
  text?: string;
}
