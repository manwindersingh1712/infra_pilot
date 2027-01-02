import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { AppShell } from "../components/AppShell";
import { CanvasIcon, ProjectsIcon } from "../components/brand/icons";
import type { Command } from "../components/CommandPalette";
import { Section, SettingsSections } from "../components/settings/Sections";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { Skeleton, SkeletonGroup } from "../components/ui/Skeleton";
import { ErrorState, EmptyState } from "../components/ui/states";
import { DeleteWorkspace, GuestAccess, RenameWorkspace } from "../components/workspaces/GeneralSettings";
import { Invites } from "../components/workspaces/Invites";
import { Members } from "../components/workspaces/Members";
import { pageRail } from "../components/workspaces/pageRail";
import { refreshWorkspaces, selectWorkspace, useWorkspaces } from "../hooks/useWorkspaces";
import { listProjects } from "../lib/api";
import type { Project } from "../lib/projectsView";
import { color, fontSize, weight } from "../lib/theme";
import { ADDS_ONLY_TEXT } from "../lib/access";
import { ROLES, ROLE_LABELS, ROLE_TEXTS, canManage, isGuest, isOwner } from "../lib/workspaces";

// WorkspaceSettingsPage is /workspace/:id/settings. Opening it makes the
// workspace the current one.
export function WorkspaceSettingsPage({ workspaceId }: { workspaceId: string }) {
  const navigate = useNavigate();
  const { list, error } = useWorkspaces();
  const workspace = list?.find((w) => w.id === workspaceId) ?? null;
  const known = workspace !== null;
  useEffect(() => {
    if (known) selectWorkspace(workspaceId);
  }, [known, workspaceId]);

  // Counts what may have changed the members and the invites at once: a member
  // who leaves takes the invites they made along.
  const [changes, setChanges] = useState(0);
  const changed = () => setChanges((n) => n + 1);

  // null: not known, and the server decides whether it may be deleted.
  const [projects, setProjects] = useState<Project[] | null>(null);
  useEffect(() => {
    if (!known) return;
    let live = true;
    listProjects(workspaceId).then((p) => live && setProjects(p), () => undefined);
    return () => {
      live = false;
    };
  }, [known, workspaceId]);

  const commands = useMemo<Command[]>(
    () => [
      { id: "all", group: "Go to", label: "All projects", icon: <ProjectsIcon size={18} />, run: () => navigate("/projects") },
      ...(projects ?? []).map((p): Command => ({ id: `project-${p.id}`, group: "Go to", label: p.name, hint: "Project", icon: <CanvasIcon size={18} />, run: () => navigate(`/projects/${p.id}`) })),
    ],
    [projects, navigate],
  );

  const manage = canManage(workspace?.role);
  const removable = isOwner(workspace?.role) && !workspace?.personal;
  return (
    <AppShell crumbs={[{ label: "Settings" }]} railItems={pageRail("settings", workspaceId)} commands={commands}>
      <div style={{ maxWidth: 920, margin: "0 auto", padding: "32px 8px" }}>
        {workspace ? (
          <>
            <div style={{ padding: "0 24px 12px" }}>
              <h1 style={{ margin: 0, fontSize: fontSize.xxl, fontWeight: weight.semibold, letterSpacing: "-0.01em", lineHeight: 1.35 }}>Workspace settings</h1>
              <p style={{ margin: "2px 0 0", color: color.textMuted, overflowWrap: "anywhere" }}>{workspace.name}</p>
            </div>
            <SettingsSections
              testId="workspace-settings-page"
              sections={[{ id: "general", title: "General" }, { id: "members", title: isGuest(workspace.role) ? "Your access" : "Members" }, ...(manage ? [{ id: "invites", title: "Invites" }] : []), ...(removable ? [{ id: "danger", title: "Danger zone" }] : [])]}
            >
              <Section id="general" title="General" headingLevel="h2"><RenameWorkspace key={workspace.name} workspace={workspace} /></Section>
              {isGuest(workspace.role) ? <Section id="members" title="Your access" headingLevel="h2"><GuestAccess workspace={workspace} /></Section> : <Section id="members" title="Members" headingLevel="h2" purpose={manage ? "The people of this workspace, and what they can open." : "The people who can open this workspace's projects. An admin or owner manages them."}>
                <Members workspace={workspace} workspaces={list ?? []} changes={changes} onChanged={changed} />
                <dl aria-label="Roles" style={{ display: "grid", gridTemplateColumns: "72px minmax(0, 1fr)", gap: "6px 12px", margin: 0, fontSize: fontSize.md, color: color.textMuted }}>
                  {ROLES.map((r) => (
                    <div key={r} style={{ display: "contents" }}>
                      <dt style={{ color: color.text, fontWeight: weight.medium }}>{ROLE_LABELS[r]}</dt>
                      <dd style={{ margin: 0 }}>{ROLE_TEXTS[r]}</dd>
                    </div>
                  ))}
                </dl>
                {manage && <p style={{ margin: 0, fontSize: fontSize.md, color: color.textMuted }}>{ADDS_ONLY_TEXT}</p>}
              </Section>}
              {manage && <Section id="invites" title="Invites" headingLevel="h2" purpose="Infra Pilot sends no email. You make a link here and send it yourself."><Invites workspace={workspace} changes={changes} /></Section>}
              {removable && <Section id="danger" title="Danger zone" headingLevel="h2" tone="danger"><DeleteWorkspace workspace={workspace} projects={projects?.length ?? null} /></Section>}
            </SettingsSections>
          </>
        ) : list ? (
          <div style={{ paddingTop: 72 }}>
            <EmptyState
              headingLevel="h1"
              title="This workspace is not available"
              detail="It was deleted, or you are not a member of it."
              action={<Link to="/projects" {...buttonLinkProps("primary")}>Go to your projects</Link>}
            />
          </div>
        ) : error ? (
          <div style={{ display: "flex", justifyContent: "center", paddingTop: 72 }}>
            <ErrorState headingLevel="h1" title="Could not load this workspace" message={error} onRetry={refreshWorkspaces} />
          </div>
        ) : (
          <SkeletonGroup label="Loading workspace…">
            <div style={{ display: "grid", gap: 16, padding: "0 24px" }}>
              <Skeleton width={240} height={28} />
              <Skeleton height={90} />
              <Skeleton height={180} />
            </div>
          </SkeletonGroup>
        )}
      </div>
    </AppShell>
  );
}
