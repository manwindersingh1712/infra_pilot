import { useState } from "react";
import { cardStatus } from "../../lib/deployStage";
import { deploymentHeading } from "../../lib/deploymentLabel";
import { relativeTime } from "../../lib/relativeTime";
import { layout } from "../../lib/theme";
import { EmptyArt } from "../brand/EmptyArt";
import { LogViewer } from "../LogViewer";
import { StatusBadge } from "../StatusBadge";
import { EmptyState } from "../ui/states";
import { Select } from "../ui/Input";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { useNow } from "./useNow";
import type { Deployment } from "./types";

// LogsTab: the deployment picker over the log viewer. The picker stays
// mounted (and focused) while the viewer below is replaced.
export function LogsTab({ deployments, loaded, shownId, onPick, serviceType, branch }: {
  deployments: Deployment[];
  loaded: boolean;
  shownId: string | null;
  onPick: (id: string) => void;
  serviceType: string;
  branch?: string;
}) {
  const [wrap, setWrap] = useState(true);
  const now = useNow(30_000);
  const shown = deployments.find((d) => d.id === shownId);
  if (!shownId) {
    return (
      <div style={{ padding: layout.panelBody }}>
        {loaded
          ? <EmptyState art={<EmptyArt kind="logs" />} title="No logs yet" headingLevel="h3" detail="They appear here once the service is deployed." />
          : <SkeletonGroup label="Loading deployments…"><Skeleton height={36} /></SkeletonGroup>}
      </div>
    );
  }
  const status = shown && cardStatus(shown);
  return (
    <div style={{ height: "100%", minHeight: 420, padding: "20px 24px 10px", display: "grid", gridTemplateColumns: "minmax(0, 1fr) auto", gridTemplateRows: "auto minmax(0, 1fr)", columnGap: 16, rowGap: 12 }}>
      <div style={{ display: "flex", alignItems: "center", gap: 12, minWidth: 0 }}>
        <div style={{ flex: "0 1 380px", minWidth: 0 }}>
          <Select aria-label="Deployment" data-testid="log-deployment" value={shownId} onChange={(e) => onPick(e.target.value)}>
            {/* Older than the 50 the API lists. */}
            {!shown && <option value={shownId}>{shownId}</option>}
            {deployments.map((d) => (
              <option key={d.id} value={d.id}>{deploymentHeading(d, serviceType, branch)}, {relativeTime(d.createdAt, now)} ({cardStatus(d).label})</option>
            ))}
          </Select>
        </div>
        {status && <StatusBadge tone={status.tone} label={status.label} />}
      </div>
      <LogViewer key={shownId} deploymentId={shownId} deploymentStatus={shown?.status} wrap={wrap} onWrapChange={setWrap} />
    </div>
  );
}
