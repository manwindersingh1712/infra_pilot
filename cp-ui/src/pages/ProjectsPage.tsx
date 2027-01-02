import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { AppShell } from "../components/AppShell";
import { EmptyArt } from "../components/brand/EmptyArt";
import { CanvasIcon, PlusIcon, SettingsIcon, SignOutIcon } from "../components/brand/icons";
import type { Command } from "../components/CommandPalette";
import { CreateProjectDialog } from "../components/projects/CreateProjectDialog";
import { PROJECT_GRID } from "../components/projects/grid";
import { ProjectCard } from "../components/projects/ProjectCard";
import { ProjectsSkeleton } from "../components/projects/ProjectsSkeleton";
import { Button } from "../components/ui/Button";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { pageRail } from "../components/workspaces/pageRail";
import { Input } from "../components/ui/Input";
import { Segmented } from "../components/ui/Segmented";
import { EmptyState, ErrorState } from "../components/ui/states";
import { SharedDeploymentList } from "../components/access/SharedDeploymentList";
import { useSharedDeployments } from "../hooks/useSharedDeployments";
import { refreshWorkspaces, useWorkspaces } from "../hooks/useWorkspaces";
import { apiFetch, humanizeApiError, listProjects, logout } from "../lib/api";
import { ApiError } from "../lib/errors";
import { dropInvite } from "../lib/invite";
import { aRole, canEdit, canManage, canSee, isGuest } from "../lib/workspaces";
import { createPreviewLoader, FILTER_FROM, serviceStates, visibleProjects, type MiniStatus, type Project, type ProjectSort } from "../lib/projectsView";
import type { DeploymentLike } from "../lib/serviceActions";
import { color, fontSize, layout, radius, weight } from "../lib/theme";

const NO_STATES: Map<string, MiniStatus> = new Map();

export function ProjectsPage() {
  const navigate = useNavigate();
  const { current: workspace, error: workspacesError } = useWorkspaces();
  const workspaceId = workspace?.id;
  const editable = canEdit(workspace?.role);
  // An answer counts for the workspace it was asked for only.
  const [answer, setAnswer] = useState<{ workspaceId: string; projects?: Project[]; error?: string } | null>(null);
  const mine = answer?.workspaceId === workspaceId ? answer : null;
  const [attempt, setAttempt] = useState(0);
  // A guest may have single deployments, which are in no project's canvas: a
  // project with nothing else to open is not listed, its deployments are.
  const guest = isGuest(workspace?.role);
  const { shared, error: sharedError } = useSharedDeployments(guest, attempt);
  const alone = useMemo(() => {
    const ids = new Set(mine?.projects?.map((p) => p.id));
    return guest ? shared?.deployments.filter((d) => ids.has(d.service.projectId)) ?? [] : [];
  }, [guest, shared, mine]);
  const projects = useMemo(() => {
    if (!mine?.projects || !guest) return mine?.projects ?? null;
    if (!shared) return sharedError === null ? null : mine.projects;
    const only = new Set(alone.map((d) => d.service.projectId));
    return mine.projects.filter((p) => canSee(p.role) || shared.projects.has(p.id) || !only.has(p.id));
  }, [mine, guest, shared, sharedError, alone]);
  const error = workspace ? mine?.error ?? null : workspacesError;
  const [states, setStates] = useState(NO_STATES);
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<ProjectSort>("newest");
  const [creating, setCreating] = useState(false);
  const [loader] = useState(() => createPreviewLoader((id) => apiFetch(`/projects/${id}/canvas`)));

  useEffect(() => {
    if (!workspaceId) return;
    let live = true;
    listProjects(workspaceId).then(
      (list) => live && setAnswer({ workspaceId, projects: list }),
      (err) => {
        if (!live) return;
        setAnswer({ workspaceId, error: humanizeApiError(err) });
        // Removed from it, or it is gone: the list says which ones are left.
        if (err instanceof ApiError && err.code === "workspace_not_found") refreshWorkspaces();
      },
    );
    return () => {
      live = false;
    };
  }, [attempt, workspaceId]);

  // One request for the dots' colours. Without it they stay grey.
  const hasProjects = !!projects?.length;
  useEffect(() => {
    if (!hasProjects) return;
    let live = true;
    apiFetch<DeploymentLike[]>("/deployments").then(
      (rows) => live && setStates(serviceStates(rows)),
      () => undefined,
    );
    return () => {
      live = false;
    };
  }, [hasProjects]);

  useEffect(() => () => loader.stop(), [loader]);

  const shown = useMemo(() => visibleProjects(projects ?? [], query, sort), [projects, query, sort]);
  const commands = useMemo<Command[]>(
    () => [
      ...(editable ? [{ id: "new-project", group: "Create", label: "New project", icon: <PlusIcon size={18} />, run: () => setCreating(true) } satisfies Command] : []),
      ...(projects ?? []).map((p): Command => ({ id: `project-${p.id}`, group: "Go to", label: p.name, hint: "Project", icon: <CanvasIcon size={18} />, run: () => navigate(`/projects/${p.id}`) })),
      ...(workspaceId ? [{ id: "workspace-settings", group: "Go to", label: "Workspace settings", keywords: ["members", "invites", "team"], icon: <SettingsIcon size={18} />, run: () => navigate(`/workspace/${workspaceId}/settings`) } satisfies Command] : []),
      { id: "sign-out", group: "Actions", label: "Sign out", keywords: ["log out", "logout"], icon: <SignOutIcon size={18} />, run: () => {
        dropInvite();
        void logout().finally(() => navigate("/"));
      } },
    ],
    [projects, navigate, editable, workspaceId],
  );

  const count = projects?.length ?? 0;
  const empty = projects !== null && count === 0 && alone.length === 0;

  return (
    <AppShell
      crumbs={[{ label: "Projects" }]}
      railItems={pageRail("projects", workspaceId)}
      commands={commands}
    >
      <div style={{ maxWidth: layout.page + 64, margin: "0 auto", padding: 32 }}>
        <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 12, minHeight: 36, marginBottom: 24 }}>
          <h1 style={{ margin: 0, fontSize: fontSize.xxl, fontWeight: weight.semibold, letterSpacing: "-0.01em", lineHeight: 1.35 }}>Projects</h1>
          {count > 0 && <span style={{ marginTop: 5, fontSize: fontSize.base, color: color.textSubtle }}>{count}<span className="sr-only"> in total</span></span>}
          <span style={{ flex: 1 }} />
          {count >= FILTER_FROM && (
            <Input type="search" aria-label="Filter projects" placeholder="Filter projects" autoComplete="off" value={query} onChange={(e) => setQuery(e.target.value)} style={{ width: 220, height: 32, minHeight: 32 }} />
          )}
          {count > 1 && <Segmented label="Sort projects" value={sort} onChange={setSort} items={[{ id: "newest", label: "Newest" }, { id: "name", label: "Name" }]} />}
          {/* The empty page has its own button, and after an error Retry comes first. */}
          {!empty && editable && <Button variant={error ? "secondary" : "primary"} icon={<PlusIcon size={15} />} onClick={() => setCreating(true)}>New project</Button>}
        </div>

        {error ? (
          <div style={{ display: "flex", justifyContent: "center", paddingTop: 72 }}>
            <ErrorState
              title="Could not load your projects"
              message={error}
              onRetry={() => {
                setAnswer(null);
                setAttempt((n) => n + 1);
                if (!workspace) refreshWorkspaces();
              }}
            />
          </div>
        ) : projects === null ? (
          <ProjectsSkeleton />
        ) : empty ? (
          <div style={{ display: "grid", placeItems: "center", minHeight: 420, border: `1px dashed ${color.borderStrong}`, borderRadius: radius.xl }}>
            <EmptyState
              art={<EmptyArt kind="projects" width={190} />}
              title={guest ? "Nothing is shared with you here" : "No projects yet"}
              detail={guest ? `You are a guest of ${workspace?.name ?? "this workspace"}. Projects, services and deployments someone shares with you are listed here. If you could open something before, it is no longer shared: ask an admin or owner of the workspace.` : !editable ? `You are ${aRole(workspace?.role ?? "viewer")} of this workspace. A member can create a project.` : workspace?.memberCount === 1 && !workspace.personal ? "Create a project to plan your first flight, and invite people to work on it with you." : "Create a project to plan your first flight."}
              action={guest ? <Button onClick={() => setAttempt((n) => n + 1)}>Check again</Button> : editable && <><Button variant="primary" icon={<PlusIcon size={15} />} onClick={() => setCreating(true)}>New project</Button>{canManage(workspace?.role) && !workspace?.personal && <Link to={`/workspace/${workspaceId}/settings`} {...buttonLinkProps("secondary")}>Invite people</Link>}</>}
            />
          </div>
        ) : count > 0 && shown.length === 0 ? (
          <div style={{ display: "grid", placeItems: "center", minHeight: 300, overflowWrap: "anywhere" }}>
            <EmptyState title="No matching projects" detail={`No project name contains “${query.trim()}”.`} action={<Button onClick={() => setQuery("")}>Clear filter</Button>} />
          </div>
        ) : (
          count > 0 && <ul aria-label="Projects" style={PROJECT_GRID}>
            {shown.map((p) => (
              <li key={p.id} style={{ minWidth: 0 }}>
                <ProjectCard project={p} loader={loader} states={states} />
              </li>
            ))}
          </ul>
        )}
        {sharedError && !error && <p role="alert" style={{ margin: "24px 0 0", fontSize: fontSize.md, color: color.dangerText }}>Could not check for single deployments shared with you. {sharedError}</p>}
        {alone.length > 0 && projects !== null && !error && (
          <section aria-labelledby="shared-deployments" style={{ marginTop: count > 0 ? 36 : 0 }}>
            <h2 id="shared-deployments" style={{ margin: "0 0 12px", fontSize: fontSize.lg, fontWeight: weight.semibold }}>Deployments shared with you</h2>
            <SharedDeploymentList deployments={alone} projectName={(id) => mine?.projects?.find((p) => p.id === id)?.name} />
          </section>
        )}
        <div role="status" className="sr-only">{query.trim() && count > 0 ? `${shown.length} of ${count} projects` : ""}</div>
      </div>

      <CreateProjectDialog open={creating} workspaceId={workspaceId} workspaceName={workspace?.name} onClose={() => setCreating(false)} onCreated={(p) => navigate(`/projects/${p.id}`)} />
    </AppShell>
  );
}
