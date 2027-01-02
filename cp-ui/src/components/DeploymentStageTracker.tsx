import { useId } from "react";
import { StatusBadge } from "./StatusBadge";
import { color, font, fontSize } from "../lib/theme";
import { isLegacyBuildType, isManagedDb, needsRepo } from "../lib/serviceActions";
import { deploymentHeading } from "../lib/deploymentLabel";
import { commitByline, githubLinkUrl } from "../lib/github";
import { useGitHub } from "../hooks/useGitHub";
import { downState } from "../lib/containerState";
import { cardStatus, deployStage, isInProgress } from "../lib/deployStage";
import { builderBadge, parseDetectResult } from "../lib/detect";
import { ChevronDownIcon } from "./brand/icons";
import { Button, Spinner } from "./ui/Button";
import { IconButton } from "./ui/IconButton";
import { DeploymentMenu, DeploymentTime, DeploymentTitle } from "./deployments/DeploymentParts";
import { ContainerNotice } from "./deployments/ContainerNotice";
import { CommitRef } from "./deployments/CommitRef";
import { DeploymentNotes } from "./deployments/DeploymentNotes";
import { FlightTrack } from "./deployments/FlightTrack";
import type { Deployment, PortAction } from "./deployments/types";

interface DeploymentStageTrackerProps {
  deployment: Deployment;
  onViewLogs: (deploymentId: string) => void;
  serviceType: string;
  // The service's configured branch, for the title (PROD-3).
  branch?: string;
  onSetTargetPort?: (port: number) => void;
  onShare?: (deployment: Deployment, title: string) => void;
  portAction?: PortAction | null;
  // Deploys the service again, offered when the live container does not run;
  // absent while that is not possible or already under way.
  onRedeploy?: () => void;
  deploying?: boolean;
  redeploying?: boolean;
  // Without it the flight track always shows (the newest deployment's card).
  isExpanded?: boolean;
  onToggle?: () => void;
  // A history row: its warnings and builder show only when it is expanded.
  compact?: boolean;
}

// DeploymentStageTracker is one deployment: a card on the Deployments tab, or
// a row of its history.
export function DeploymentStageTracker({ deployment, onViewLogs, serviceType, branch, onSetTargetPort, onShare, portAction, onRedeploy, deploying, redeploying, isExpanded, onToggle, compact = false }: DeploymentStageTrackerProps) {
  const detailsId = useId();
  const isDb = isManagedDb(serviceType);
  const info = parseDetectResult(deployment.buildInfo);
  // builder is null for a legacy build (and until an app's build ran); a
  // database has no build at all.
  const builder = deployment.builder ? builderBadge(deployment.builder, info) : isLegacyBuildType(serviceType) ? builderBadge(null) : null;
  const status = cardStatus(deployment);
  const stage = deployStage(deployment, serviceType);
  const title = deploymentHeading(deployment, serviceType, branch);
  // Provenance belongs to GitHub: without it on the server a repo build shows
  // only what it always did.
  const withGithub = useGitHub().configured && needsRepo(serviceType);
  const byline = withGithub ? commitByline(deployment) : "";
  const live = deployment.status === "deployed" && !deployment.stoppedAt;
  const down = downState(deployment);
  // A container that does not run has no place on the track ("Live").
  const open = onToggle ? isExpanded === true : !down;
  const notes = (
    <DeploymentNotes warnings={deployment.warnings ?? []} hints={info?.hints ?? []} onSetTargetPort={onSetTargetPort} portAction={portAction} />
  );
  const hasNotes = (deployment.warnings?.length ?? 0) + (info?.hints?.length ?? 0) > 0;

  return (
    <div data-testid="deployment-card" data-deployment={deployment.id}>
      <div style={{ display: "flex", alignItems: "center", gap: 14, padding: compact ? "10px 12px 10px 16px" : "14px 12px 14px 16px" }}>
        <StatusBadge tone={status.tone} label={status.label} icon={isInProgress(deployment.status) ? <Spinner size={11} /> : undefined} style={{ minWidth: 96 }} />
        <div style={{ flex: 1, minWidth: 0 }}>
          <DeploymentTitle>
            {withGithub ? <CommitRef title={title} sha={deployment.builtCommitSha ?? deployment.commitSha} commitUrl={githubLinkUrl(deployment.commitUrl)} message={deployment.commitMessage ?? null} /> : title}
          </DeploymentTitle>
          <div style={{ marginTop: 1, fontSize: fontSize.sm, color: color.textSubtle }}>
            <DeploymentTime deployment={deployment} />
            {builder && <> · <span data-testid="deployment-builder">{builder}</span></>}
            {byline && <> · <span data-testid="deployment-trigger">{byline}</span></>}
          </div>
        </div>
        <div style={{ display: "flex", alignItems: "center", gap: 4 }}>
          {!isDb && <Button size="sm" variant={compact ? "ghost" : "secondary"} aria-label={`View logs of ${title}`} onClick={() => onViewLogs(deployment.id)}>View logs</Button>}
          <DeploymentMenu deployment={deployment} title={title} url={live && !isDb ? deployment.runtimeUrl : null} onShare={onShare && (() => onShare(deployment, title))} />
          {onToggle && (
            <IconButton
              label={open ? "Hide details" : "Show details"}
              aria-expanded={open}
              aria-controls={open ? detailsId : undefined}
              onClick={onToggle}
              icon={<span style={{ display: "flex", transform: open ? "rotate(180deg)" : undefined }}><ChevronDownIcon size={16} /></span>}
            />
          )}
        </div>
      </div>

      {!compact && down && <ContainerNotice deployment={deployment} down={down} database={isDb} deploying={deploying} onRedeploy={onRedeploy} redeploying={redeploying} />}
      {!compact && hasNotes && <div style={{ padding: "0 16px 14px" }}>{notes}</div>}

      {open && (
        <div id={detailsId} style={{ display: "flex", flexDirection: "column", gap: 12, padding: "14px 16px 16px", borderTop: `1px solid ${color.border}` }}>
          {deployment.status === "failed" && (
            <p style={{ margin: 0, fontSize: fontSize.base, color: color.dangerText }}>
              The deployment failed.{!isDb && " Open the logs for the reason."}
            </p>
          )}
          {deployment.status === "queued" && deployment.image && (
            <p style={{ margin: 0, fontSize: fontSize.md, color: color.textMuted }}>The image is ready. Waiting to start the deploy.</p>
          )}
          {stage && !down && <FlightTrack stage={stage} removed={deployment.status === "deployed" && !live} />}
          {compact && hasNotes && notes}
          {onToggle && (
            <div style={{ fontSize: fontSize.sm, color: color.textSubtle }}>
              Deployment ID <span style={{ fontFamily: font.mono, color: color.textMuted, overflowWrap: "anywhere" }}>{deployment.id}</span>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
