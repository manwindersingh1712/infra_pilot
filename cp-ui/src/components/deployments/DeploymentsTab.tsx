import { useState } from "react";
import { downState, NOT_ANSWERING } from "../../lib/containerState";
import { isInProgress, splitDeployments } from "../../lib/deployStage";
import { EMPTY_SERVICE_DEPLOY_HINT, isManagedDb } from "../../lib/serviceActions";
import { color, fontSize, layout, noticeStyle, radius, weight } from "../../lib/theme";
import { ChevronRightIcon, ExternalLinkIcon } from "../brand/icons";
import { DeploymentStageTracker } from "../DeploymentStageTracker";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { EmptyState, ErrorState } from "../ui/states";
import type { Deployment, PortAction } from "./types";

const linkButton = { background: "none", border: 0, padding: 0, color: color.accentText, cursor: "pointer", fontSize: "inherit", textDecoration: "underline" } as const;

// DeploymentsTab: the live URL and Deploy on top, the newest deployment, the
// live one when that is another, then the history.
export function DeploymentsTab({ serviceType, branch, deployments, loaded, loadError, deployError, starting, blocked, noRepo, readOnly, onDeploy, onRetry, onOpenSettings, onViewLogs, onSetTargetPort, onShare, portAction }: {
  serviceType: string;
  branch?: string;
  // This service's deployments, newest first.
  deployments: Deployment[];
  loaded: boolean;
  loadError: string | null;
  deployError: string | null;
  starting: boolean;
  // PROD-G3: a nodejs/nextjs/react service cannot deploy until it is
  // converted (the API answers 409 builder_removed); the banner above the
  // tabs carries the way out.
  blocked: boolean;
  // PROD-4: an app without a repository.
  noRepo: boolean;
  // A viewer: no Deploy, no Redeploy, no change of the port.
  readOnly: boolean;
  onDeploy: () => void;
  onRetry: () => void;
  onOpenSettings: () => void;
  onViewLogs: (id: string) => void;
  onSetTargetPort: (port: number) => void;
  // For admins and owners: share one deployment.
  onShare?: (deployment: Deployment, title: string) => void;
  portAction: PortAction | null;
}) {
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const [historyOpen, setHistoryOpen] = useState(false);
  const { newest, live, history } = splitDeployments(deployments);
  const serving = live ?? (newest?.status === "deployed" && !newest.stoppedAt ? newest : null);
  const url = isManagedDb(serviceType) ? null : serving?.runtimeUrl;
  const toggle = (id: string) =>
    setExpanded((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  const notAnswering = serving !== null && downState(serving) !== null;
  const deploying = deployments.some((d) => isInProgress(d.status));
  const redeploy = { deploying, onRedeploy: !readOnly && !blocked && !noRepo && !deploying ? onDeploy : undefined, redeploying: starting };
  const setPort = readOnly ? undefined : onSetTargetPort;
  const common = { serviceType, branch, onViewLogs, onShare, portAction };

  return (
    <div style={{ padding: layout.panelBody, display: "flex", flexDirection: "column", gap: 14 }}>
      <div style={{ display: "flex", alignItems: "center", gap: 16, minHeight: 32 }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          {url && (
            <a href={url} target="_blank" rel="noopener noreferrer" title={url} className="cp-link" style={{ display: "inline-flex", alignItems: "center", gap: 8, maxWidth: "100%", color: color.accentText, fontSize: fontSize.base }}>
              <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{url.replace(/^https?:\/\//, "").replace(/\/$/, "")}</span>
              <ExternalLinkIcon size={15} />
              <span className="sr-only">(opens in a new tab)</span>
            </a>
          )}
          {url && notAnswering && <p data-testid="url-not-answering" style={{ margin: "2px 0 0", fontSize: fontSize.sm, color: color.textMuted }}>{NOT_ANSWERING}</p>}
          {blocked && !readOnly && <p data-testid="deploy-blocked" style={{ margin: 0, fontSize: fontSize.md, color: color.textMuted }}>You can deploy it after the switch to auto-detect.</p>}
          {!blocked && noRepo && !readOnly && (
            <p id="deploy-no-repo" data-testid="deploy-no-repo" style={{ margin: 0, fontSize: fontSize.md, color: color.textMuted }}>
              {EMPTY_SERVICE_DEPLOY_HINT}{" "}
              <button type="button" onClick={onOpenSettings} style={linkButton}>Open Settings</button>
            </p>
          )}
        </div>
        {!blocked && !readOnly && (
          <Button variant="primary" data-testid="deploy" loading={starting} disabled={noRepo} aria-describedby={noRepo ? "deploy-no-repo" : undefined} onClick={onDeploy}>
            {starting ? "Starting…" : "Deploy"}
          </Button>
        )}
      </div>

      {deployError && <div role="alert" style={noticeStyle("error")}>{deployError}</div>}
      {loadError && loaded && <div role="alert" style={noticeStyle("error")}>{loadError}</div>}

      {!loaded ? (
        loadError ? (
          <ErrorState title="Could not load the deployments" message={loadError} onRetry={onRetry} headingLevel="h3" />
        ) : (
          <SkeletonGroup label="Loading deployments…">
            <Skeleton height={156} radius={radius.card} />
          </SkeletonGroup>
        )
      ) : !newest ? (
        <EmptyState
          boxed
          title="No deployments yet"
          headingLevel="h3"
          detail={blocked || noRepo || readOnly ? "They will be listed here." : "Select Deploy to create the first one."}
        />
      ) : (
        <>
          <Card padding={0} style={{ background: color.surfaceRaised }}>
            <DeploymentStageTracker key={newest.id} {...common} deployment={newest} {...redeploy} onSetTargetPort={setPort} />
          </Card>
          {live && (
            // STAFF-7: the port button only on the newest or the live card.
            <Card padding={0} style={{ background: color.surfaceRaised }}>
              <DeploymentStageTracker key={live.id} {...common} deployment={live} {...redeploy} onSetTargetPort={setPort} isExpanded={expanded.has(live.id)} onToggle={() => toggle(live.id)} />
            </Card>
          )}
          {history.length > 0 && (
            <div style={{ marginTop: 6 }}>
              <button
                type="button"
                aria-expanded={historyOpen}
                data-testid="deployment-history"
                className="cp-tab"
                onClick={() => setHistoryOpen(!historyOpen)}
                style={{ display: "flex", alignItems: "center", gap: 8, padding: "6px 4px", background: "none", border: 0, borderRadius: radius.md, cursor: "pointer", fontSize: fontSize.base, fontWeight: weight.medium }}
              >
                <span style={{ display: "flex", transform: historyOpen ? "rotate(90deg)" : undefined }}><ChevronRightIcon size={16} /></span>
                History
                <span style={{ color: color.textSubtle, fontWeight: weight.regular }}>{history.length}</span>
              </button>
              {historyOpen && (
                <ul style={{ listStyle: "none", margin: "8px 0 0", padding: 0, border: `1px solid ${color.border}`, borderRadius: radius.card }}>
                  {history.map((d, i) => (
                    <li key={d.id} style={i > 0 ? { borderTop: `1px solid ${color.border}` } : undefined}>
                      <DeploymentStageTracker {...common} compact deployment={d} isExpanded={expanded.has(d.id)} onToggle={() => toggle(d.id)} />
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
        </>
      )}
    </div>
  );
}
