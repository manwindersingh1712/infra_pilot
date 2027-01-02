import { useCallback, useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { ShareDialog } from "../components/access/ShareDialog";
import { AppShell } from "../components/AppShell";
import { CanvasIcon, ExternalLinkIcon, ProjectsIcon, ShareIcon } from "../components/brand/icons";
import { usePageVisible } from "../components/canvas/usePageVisible";
import type { Command } from "../components/CommandPalette";
import { ContainerNotice } from "../components/deployments/ContainerNotice";
import { DeploymentNotes } from "../components/deployments/DeploymentNotes";
import { DeploymentMenu, DeploymentTime } from "../components/deployments/DeploymentParts";
import { FlightTrack } from "../components/deployments/FlightTrack";
import { LogViewer } from "../components/LogViewer";
import { StatusBadge } from "../components/StatusBadge";
import { TypeIcon } from "../components/TypeIcon";
import { Button, Spinner } from "../components/ui/Button";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { Card } from "../components/ui/Card";
import { Skeleton, SkeletonGroup } from "../components/ui/Skeleton";
import { EmptyState, ErrorState } from "../components/ui/states";
import { useGitHub } from "../hooks/useGitHub";
import { selectWorkspace } from "../hooks/useWorkspaces";
import { apiFetch, getDeployment, humanizeApiError, type DeploymentDetails } from "../lib/api";
import { downState, NOT_ANSWERING } from "../lib/containerState";
import { deploymentHeading } from "../lib/deploymentLabel";
import { cardStatus, deployStage, isInProgress } from "../lib/deployStage";
import { builderBadge, parseDetectResult } from "../lib/detect";
import { ApiError } from "../lib/errors";
import { commitByline, githubLinkUrl, shortSha } from "../lib/github";
import type { Project } from "../lib/projectsView";
import { isManagedDb, needsRepo, serviceTypeLabel } from "../lib/serviceActions";
import { color, font, fontSize, weight } from "../lib/theme";
import { canManage, canSee } from "../lib/workspaces";

const POLL_MS = 3000;
const IDLE_POLL_MS = 30_000;

// DeploymentPage is /deployments/:id: one deployment on its own, with its
// status, details and logs. It is all that someone sees who was given just
// this deployment, and it never says that there is more.
export function DeploymentPage({ deploymentId }: { deploymentId: string }) {
  const navigate = useNavigate();
  const visible = usePageVisible();
  const [deployment, setDeployment] = useState<DeploymentDetails | null>(null);
  const [gone, setGone] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [project, setProject] = useState<Project | null>(null);
  const [wrap, setWrap] = useState(true);
  const [sharing, setSharing] = useState(false);

  const load = useCallback(() => getDeployment(deploymentId).then(
    (d) => {
      setDeployment((prev) => (JSON.stringify(prev) === JSON.stringify(d) ? prev : d));
      setError(null);
    },
    (err) => {
      if (err instanceof ApiError && err.status === 404) setGone(true);
      else setError(humanizeApiError(err));
    },
  ), [deploymentId]);
  useEffect(() => {
    void load();
  }, [load]);
  const busy = deployment !== null && isInProgress(deployment.status);
  useEffect(() => {
    if (!visible || gone) return;
    const t = setInterval(() => void load(), busy ? POLL_MS : IDLE_POLL_MS);
    return () => clearInterval(t);
  }, [visible, gone, busy, load]);

  // The project's name and workspace, for the top bar. The page works without.
  const projectId = deployment?.service.projectId;
  useEffect(() => {
    if (projectId === undefined) return;
    let live = true;
    apiFetch<Project>(`/projects/${encodeURIComponent(projectId)}`).then((p) => live && setProject(p), () => undefined);
    return () => {
      live = false;
    };
  }, [projectId]);
  const workspaceId = project?.workspaceId;
  useEffect(() => {
    if (workspaceId !== undefined) selectWorkspace(workspaceId);
  }, [workspaceId]);

  const commands: Command[] = [{ id: "projects", group: "Go to", label: "All projects", icon: <ProjectsIcon size={18} />, run: () => navigate("/projects") }];
  const service = deployment?.service;
  const title = deployment && service ? deploymentHeading(deployment, service.serviceType) : "";

  return (
    <AppShell
      workspaceId={gone ? undefined : workspaceId ?? null}
      crumbs={[...(project ? [{ label: project.name, projectId: project.id }] : []), { label: gone ? "Deployment" : service?.name ?? "Deployment" }]}
      railItems={[
        { id: "projects", label: "Projects", icon: <ProjectsIcon />, href: "/projects" },
        ...(project && canSee(project.role) ? [{ id: "canvas", label: "Canvas", icon: <CanvasIcon />, href: `/projects/${project.id}` }] : []),
      ]}
      commands={commands}
    >
      {gone ? (
        <div style={{ display: "grid", placeItems: "center", minHeight: "100%", padding: 32, boxSizing: "border-box" }}>
          <EmptyState headingLevel="h1" title="This deployment is not available" detail="It no longer exists, or it is no longer shared with you. Ask the person who shared it." action={<Link to="/projects" {...buttonLinkProps("primary")}>Go to your projects</Link>} />
        </div>
      ) : !deployment || !service ? (
        error ? (
          <div style={{ display: "flex", justifyContent: "center", paddingTop: 72 }}><ErrorState headingLevel="h1" title="Could not load this deployment" message={error} onRetry={() => {
            setError(null);
            void load();
          }} /></div>
        ) : (
          <div style={{ maxWidth: 980, margin: "0 auto", padding: 32 }}><SkeletonGroup label="Loading deployment…"><div style={{ display: "grid", gap: 16 }}><Skeleton width={320} height={32} /><Skeleton height={170} /><Skeleton height={320} /></div></SkeletonGroup></div>
        )
      ) : (
        <div style={{ boxSizing: "border-box", maxWidth: 1044, minHeight: "100%", margin: "0 auto", padding: "28px 32px 20px", display: "flex", flexDirection: "column", gap: 18 }}>
          <header style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 14 }}>
            <TypeIcon type={service.serviceType} size={30} />
            <div style={{ flex: "1 1 260px", minWidth: 0 }}>
              <h1 title={service.name} style={{ margin: 0, fontSize: fontSize.xxl, fontWeight: weight.semibold, letterSpacing: "-0.01em", lineHeight: 1.35, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{service.name}</h1>
              <p style={{ margin: "2px 0 0", color: color.textMuted, overflowWrap: "anywhere" }}>Deployment {title}{deployment.commitMessage && `: ${deployment.commitMessage}`}</p>
            </div>
            <span role="status"><StatusBadge tone={cardStatus(deployment).tone} label={cardStatus(deployment).label} icon={busy ? <Spinner size={11} /> : undefined} /></span>
            {canManage(deployment.role) && workspaceId && <Button size="sm" data-testid="share" icon={<ShareIcon size={14} />} aria-haspopup="dialog" onClick={() => setSharing(true)}>Share</Button>}
            <DeploymentMenu deployment={deployment} title={title} url={deployment.status === "deployed" && !deployment.stoppedAt ? deployment.runtimeUrl : null} />
          </header>
          {error && <p role="alert" style={{ margin: 0, fontSize: fontSize.md, color: color.dangerText }}>Could not refresh. {error}</p>}
          <Details deployment={deployment} />
          <section aria-labelledby="deployment-logs" style={{ flex: 1, minHeight: 460, display: "flex", flexDirection: "column" }}>
            {/* LogViewer fills this grid: its connection state goes beside the title. */}
            <div style={{ flex: 1, minHeight: 0, height: 460, display: "grid", gridTemplateColumns: "minmax(0, 1fr) auto", gridTemplateRows: "auto minmax(0, 1fr)", columnGap: 16, rowGap: 10 }}>
              <h2 id="deployment-logs" style={{ margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold }}>Logs</h2>
              <LogViewer key={deployment.id} deploymentId={deployment.id} deploymentStatus={deployment.status} wrap={wrap} onWrapChange={setWrap} />
            </div>
          </section>
        </div>
      )}
      {sharing && deployment && service && workspaceId && <ShareDialog workspaceId={workspaceId} target={{ type: "deployment", id: deployment.id, name: title, place: `${service.name} in ${project?.name}` }} onClose={() => setSharing(false)} />}
    </AppShell>
  );
}

function Details({ deployment }: { deployment: DeploymentDetails }) {
  const { service } = deployment;
  const database = isManagedDb(service.serviceType);
  const info = parseDetectResult(deployment.buildInfo);
  const down = downState(deployment);
  const stage = deployStage(deployment, service.serviceType);
  const live = deployment.status === "deployed" && !deployment.stoppedAt;
  const withGithub = useGitHub().configured && needsRepo(service.serviceType);
  const commit = shortSha(deployment.builtCommitSha ?? deployment.commitSha);
  const commitUrl = githubLinkUrl(deployment.commitUrl);
  const url = live && !database ? deployment.runtimeUrl : null;
  const mono = { fontFamily: font.mono, fontSize: fontSize.md, overflowWrap: "anywhere" } as const;
  const external = (href: string, text: string) => <a href={href} target="_blank" rel="noopener noreferrer" style={{ display: "inline-flex", alignItems: "center", gap: 6, color: color.accentText, overflowWrap: "anywhere" }}>{text}<ExternalLinkIcon size={14} /><span className="sr-only">(opens in a new tab)</span></a>;
  const facts: [string, ReactNode][] = [
    ["Started", <DeploymentTime key="t" deployment={deployment} />],
    ["Type", serviceTypeLabel(service.serviceType)],
    ...(commit ? [["Commit", commitUrl ? external(commitUrl, commit) : <span key="c" style={mono}>{commit}</span>] satisfies [string, ReactNode]] : []),
    ...(withGithub && commitByline(deployment) ? [["Started by", commitByline(deployment)] satisfies [string, ReactNode]] : []),
    ...(deployment.builder ? [["Built with", builderBadge(deployment.builder, info)] satisfies [string, ReactNode]] : []),
    ...(url ? [["Public URL", <span key="u">{external(url, url.replace(/^https?:\/\//, "").replace(/\/$/, ""))}{down && <span style={{ display: "block", fontSize: fontSize.sm, color: color.textMuted }}>{NOT_ANSWERING}</span>}</span>] satisfies [string, ReactNode]] : []),
  ];
  const hints = info?.hints ?? [];
  const warnings = deployment.warnings ?? [];
  return (
    <Card padding={0} data-testid="deployment-details">
      {stage && !down && <div style={{ padding: "18px 16px 14px", borderBottom: `1px solid ${color.border}` }}><FlightTrack stage={stage} removed={deployment.status === "deployed" && !live} /></div>}
      {down && <div style={{ paddingTop: 14 }}><ContainerNotice deployment={deployment} down={down} database={database} /></div>}
      <dl style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(190px, 1fr))", gap: "14px 20px", margin: 0, padding: 16 }}>
        {facts.map(([label, value]) => (
          <div key={label} style={{ minWidth: 0 }}>
            <dt style={{ fontSize: fontSize.sm, color: color.textSubtle }}>{label}</dt>
            <dd style={{ margin: "2px 0 0", fontSize: fontSize.md }}>{value}</dd>
          </div>
        ))}
      </dl>
      {warnings.length + hints.length > 0 && <div style={{ padding: "0 16px 16px" }}><DeploymentNotes warnings={warnings} hints={hints} /></div>}
    </Card>
  );
}
