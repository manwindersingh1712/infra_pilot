import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { AppShell } from "../components/AppShell";
import { EmptyArt } from "../components/brand/EmptyArt";
import { CanvasIcon, PlusIcon, ProjectsIcon, SignOutIcon } from "../components/brand/icons";
import type { Command } from "../components/CommandPalette";
import { CreateProjectDialog } from "../components/projects/CreateProjectDialog";
import { PROJECT_GRID } from "../components/projects/grid";
import { ProjectCard } from "../components/projects/ProjectCard";
import { ProjectsSkeleton } from "../components/projects/ProjectsSkeleton";
import { Button } from "../components/ui/Button";
import { Input } from "../components/ui/Input";
import { Segmented } from "../components/ui/Segmented";
import { EmptyState, ErrorState } from "../components/ui/states";
import { apiFetch, humanizeApiError, logout } from "../lib/api";
import { createPreviewLoader, FILTER_FROM, serviceStates, visibleProjects, type MiniStatus, type Project, type ProjectSort } from "../lib/projectsView";
import type { DeploymentLike } from "../lib/serviceActions";
import { color, fontSize, layout, radius, weight } from "../lib/theme";

const NO_STATES: Map<string, MiniStatus> = new Map();

export function ProjectsPage() {
  const navigate = useNavigate();
  const [projects, setProjects] = useState<Project[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [states, setStates] = useState(NO_STATES);
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<ProjectSort>("newest");
  const [creating, setCreating] = useState(false);
  const [loader] = useState(() => createPreviewLoader((id) => apiFetch(`/projects/${id}/canvas`)));

  useEffect(() => {
    let live = true;
    apiFetch<Project[]>("/projects").then(
      (list) => live && setProjects(list),
      (err) => live && setError(humanizeApiError(err)),
    );
    return () => {
      live = false;
    };
  }, [attempt]);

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
      { id: "new-project", group: "Create", label: "New project", icon: <PlusIcon size={18} />, run: () => setCreating(true) },
      ...(projects ?? []).map((p): Command => ({ id: `project-${p.id}`, group: "Go to", label: p.name, hint: "Project", icon: <CanvasIcon size={18} />, run: () => navigate(`/projects/${p.id}`) })),
      { id: "sign-out", group: "Actions", label: "Sign out", keywords: ["log out", "logout"], icon: <SignOutIcon size={18} />, run: () => void logout().finally(() => navigate("/")) },
    ],
    [projects, navigate],
  );

  const count = projects?.length ?? 0;
  const empty = projects !== null && count === 0;

  return (
    <AppShell
      crumbs={[{ label: "Projects" }]}
      railItems={[{ id: "projects", label: "Projects", icon: <ProjectsIcon />, href: "/projects", current: true }]}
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
          {!empty && <Button variant={error ? "secondary" : "primary"} icon={<PlusIcon size={15} />} onClick={() => setCreating(true)}>New project</Button>}
        </div>

        {error ? (
          <div style={{ display: "flex", justifyContent: "center", paddingTop: 72 }}>
            <ErrorState
              title="Could not load your projects"
              message={error}
              onRetry={() => {
                setError(null);
                setAttempt((n) => n + 1);
              }}
            />
          </div>
        ) : projects === null ? (
          <ProjectsSkeleton />
        ) : empty ? (
          <div style={{ display: "grid", placeItems: "center", minHeight: 420, border: `1px dashed ${color.borderStrong}`, borderRadius: radius.xl }}>
            <EmptyState
              art={<EmptyArt kind="projects" width={190} />}
              title="No projects yet"
              detail="Create a project to plan your first flight."
              action={<Button variant="primary" icon={<PlusIcon size={15} />} onClick={() => setCreating(true)}>New project</Button>}
            />
          </div>
        ) : shown.length === 0 ? (
          <div style={{ display: "grid", placeItems: "center", minHeight: 300, overflowWrap: "anywhere" }}>
            <EmptyState title="No matching projects" detail={`No project name contains “${query.trim()}”.`} action={<Button onClick={() => setQuery("")}>Clear filter</Button>} />
          </div>
        ) : (
          <ul aria-label="Projects" style={PROJECT_GRID}>
            {shown.map((p) => (
              <li key={p.id} style={{ minWidth: 0 }}>
                <ProjectCard project={p} loader={loader} states={states} />
              </li>
            ))}
          </ul>
        )}
        <div role="status" className="sr-only">{query.trim() && count > 0 ? `${shown.length} of ${count} projects` : ""}</div>
      </div>

      <CreateProjectDialog open={creating} onClose={() => setCreating(false)} onCreated={(p) => navigate(`/projects/${p.id}`)} />
    </AppShell>
  );
}
