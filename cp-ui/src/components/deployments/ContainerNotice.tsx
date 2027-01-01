import { containerNotice, type DownState } from "../../lib/containerState";
import { color, fontSize, noticeStyle } from "../../lib/theme";
import { Button } from "../ui/Button";
import type { Deployment } from "./types";
import { useNow } from "./useNow";

// The notice has the tone of the card's status; a stop without an error is
// neutral.
const neutral = { background: color.surface, color: color.textMuted, border: `1px solid ${color.border}` } as const;

// ContainerNotice: the live deployment's container does not run. What
// happened and since when, and Redeploy; View logs is on the card above it.
export function ContainerNotice({ deployment, down, database, deploying = false, onRedeploy, redeploying = false }: {
  deployment: Deployment;
  down: DownState;
  database: boolean;
  // A new deployment is under way.
  deploying?: boolean;
  onRedeploy?: () => void;
  redeploying?: boolean;
}) {
  const { what, next } = containerNotice(deployment, down, useNow(30_000), database);
  const at = deployment.containerStateAt;
  return (
    <div style={{ padding: "0 16px 14px" }}>
      <div data-testid="container-notice" style={{ ...noticeStyle(down === "restarting" ? "info" : "error"), ...(down === "stopped" && neutral), display: "flex", alignItems: "center", gap: 16 }}>
        <div style={{ flex: 1, minWidth: 0, fontSize: fontSize.md, lineHeight: 1.5 }} title={at ? new Date(at).toLocaleString() : undefined}>
          <div>{what}</div>
          <div>{deploying ? "A new deployment is on its way." : next}</div>
        </div>
        {onRedeploy && <Button size="sm" variant="secondary" data-testid="redeploy" loading={redeploying} onClick={onRedeploy}>{redeploying ? "Starting…" : "Redeploy"}</Button>}
      </div>
    </div>
  );
}
