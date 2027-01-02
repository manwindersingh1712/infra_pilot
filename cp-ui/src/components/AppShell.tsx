import { useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { humanizeApiError, listProjects, logout } from "../lib/api";
import { openGitHub, refreshGitHub, setGitHubWorkspace, useGitHub } from "../hooks/useGitHub";
import { refreshWorkspaces, takeLost, useWorkspaces } from "../hooks/useWorkspaces";
import { dropInvite } from "../lib/invite";
import type { Project } from "../lib/projectsView";
import { isGuest } from "../lib/workspaces";
import { color, font, fontSize, layout, radius, weight, z } from "../lib/theme";
import { AccountMenu } from "./AccountMenu";
import { ChevronDownIcon, GitHubMark, ProjectsIcon, SearchIcon } from "./brand/icons";
import { Logo } from "./brand/Logo";
import { CommandPalette, type Command } from "./CommandPalette";
import type { LeaveGuard } from "./github/ConnectGitHub";
import { GitHubAccountsDialog } from "./github/GitHubAccountsDialog";
import { Kbd } from "./ui/Kbd";
import { IconButton } from "./ui/IconButton";
import { Menu, type MenuItem } from "./ui/Menu";
import { isApple } from "./ui/platform";
import { useToast } from "./ui/toast";
import { Tooltip } from "./ui/Tooltip";
import { WorkspaceMenu } from "./workspaces/WorkspaceMenu";

export interface Crumb {
  label: string;
  // This crumb is the page's <h1> (the canvas; other pages have their own).
  heading?: boolean;
  // The open project: the crumb becomes the menu that switches projects.
  projectId?: string;
}

export interface RailItem {
  id: string;
  // The accessible name and the tooltip.
  label: string;
  icon: ReactNode;
  current?: boolean;
  // A page, or something to open (a dialog).
  href?: string;
  onSelect?: () => void;
  testId?: string;
}

interface AppShellProps {
  crumbs: Crumb[];
  // The open project's workspace, null while it is not known yet. Without it
  // the page belongs to the current workspace.
  workspaceId?: string | null;
  railItems: RailItem[];
  // Muted text after the last crumb ("4 services").
  status?: string;
  // The ⌘K palette's entries. Without any there is no Search button.
  commands?: Command[];
  // The page's unsaved-changes guard, for the links that leave the site.
  leave?: LeaveGuard;
  children: ReactNode;
}

// AppShell frames every signed-in page: a 48 px top bar (mark, crumbs,
// Search, account), a 52 px icon rail, and the page in an inset rounded
// <main> that scrolls. The page brings its own <h1> unless a crumb is one.
export function AppShell({ crumbs, workspaceId, railItems, status, commands = [], leave = (go) => go(), children }: AppShellProps) {
  const navigate = useNavigate();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const toast = useToast();
  const github = useGitHub();
  const [accountsOpen, setAccountsOpen] = useState(false);
  const { list, current, lost, error: workspacesError } = useWorkspaces();
  const shownId = workspaceId === undefined ? current?.id ?? null : workspaceId;
  useEffect(refreshWorkspaces, []);
  // A guest must not ask for the workspace's GitHub accounts, so their role is
  // known first.
  const shownRole = list?.find((w) => w.id === shownId)?.role;
  const asked = shownRole !== undefined || workspacesError !== null;
  const guest = isGuest(shownRole);
  useEffect(() => {
    if (shownId !== null && asked) setGitHubWorkspace(shownId, guest);
  }, [shownId, asked, guest]);
  useEffect(() => {
    if (lost && takeLost()) toast({ tone: "warning", title: "Your workspace is no longer available", detail: "It was deleted, or you are no longer a member. Another one of yours is shown." });
  }, [lost, toast]);
  const hasCommands = commands.length > 0;

  useEffect(() => {
    if (!hasCommands) return;
    function onKey(e: KeyboardEvent) {
      const mod = isApple() ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
      if (!mod || e.altKey || e.shiftKey || e.key.toLowerCase() !== "k") return;
      // Not over an open dialog or panel: it could leave unsaved edits behind.
      if (document.querySelector('[aria-modal="true"]')) return;
      e.preventDefault();
      setPaletteOpen(true);
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [hasCommands]);

  // Nothing about GitHub shows while the server has no GitHub App.
  const accounts = github.installations;
  const goToGitHub = (kind: "install" | "authorize") => void openGitHub(kind, leave, window.location.pathname).catch((err) => toast({ tone: "danger", title: "Could not open GitHub", detail: humanizeApiError(err) }));
  const connectItems: MenuItem[] = github.canManage
    ? [
          { id: "github", label: "Connect GitHub", icon: <GitHubMark size={16} />, testId: "account-github", onSelect: () => goToGitHub("install") },
          // For an app that is installed already: see FinishConnecting.
          { id: "github-finish", label: "Finish connecting GitHub", icon: <GitHubMark size={16} />, testId: "account-github-finish", onSelect: () => goToGitHub("authorize") },
      ]
    : [];
  const githubItems: MenuItem[] = !github.configured
    ? []
    : accounts.length === 0
      ? [
          ...connectItems,
          // With accounts, the GitHub accounts dialog has it.
          { id: "github-signin", label: "GitHub sign-in", hint: github.signInLogin ? "On" : "Off", icon: <GitHubMark size={16} />, testId: "account-github-signin", onSelect: () => setAccountsOpen(true) },
        ]
      : [{ id: "github", label: "GitHub accounts", hint: accounts.length === 1 ? `@${accounts[0].accountLogin}` : String(accounts.length), icon: <GitHubMark size={16} />, testId: "account-github", onSelect: () => setAccountsOpen(true) }];

  return (
    <div style={{ height: "100vh", display: "flex", flexDirection: "column", background: color.bg, color: color.text, fontFamily: font.sans }}>
      <header style={{ height: layout.topBar, flexShrink: 0, display: "flex", alignItems: "center", gap: 10, padding: "0 14px", position: "relative", zIndex: z.shell }}>
        <Link to="/projects" aria-label="Infra Pilot, all projects" style={{ display: "flex", borderRadius: radius.md }}>
          <Logo size={24} />
        </Link>
        <Separated><WorkspaceMenu shownId={shownId} leave={leave} /></Separated>
        {crumbs.map((c) => (
          <Separated key={c.projectId ?? c.label}><CrumbLabel crumb={c} workspaceId={shownId} /></Separated>
        ))}
        {status && <span style={{ color: color.textSubtle, fontSize: fontSize.md, whiteSpace: "nowrap" }}>{status}</span>}
        <span style={{ flex: 1 }} />
        {hasCommands && (
          <>
            <button type="button" className="cp-btn cp-btn--secondary cp-search-full" aria-haspopup="dialog" onClick={() => setPaletteOpen(true)} style={{ height: 32, padding: "0 8px 0 11px", gap: 8, borderRadius: radius.lg, fontSize: fontSize.md, color: color.textMuted, background: "transparent" }}>
              <SearchIcon size={15} />
              Search
              <Kbd keys="mod+k" />
            </button>
            <IconButton className="cp-search-icon" label="Search" icon={<SearchIcon size={16} />} aria-haspopup="dialog" tooltipSide="bottom" onClick={() => setPaletteOpen(true)} />
          </>
        )}
        <AccountMenu extraItems={githubItems} onOpen={refreshGitHub} onSignOut={() => {
          dropInvite();
          void logout().finally(() => navigate("/"));
        }} />
      </header>
      <div style={{ flex: 1, minHeight: 0, display: "flex" }}>
        <nav aria-label="Main" style={{ width: layout.rail, flexShrink: 0, display: "flex", flexDirection: "column", alignItems: "center", gap: 6, paddingTop: 8 }}>
          {railItems.map((it) => <RailButton key={it.id} item={it} />)}
        </nav>
        <main style={{ position: "relative", flex: 1, minWidth: 0, margin: `0 ${layout.panelInset}px ${layout.panelInset}px 0`, border: `1px solid ${color.border}`, borderRadius: radius.xl, background: color.canvas, overflow: "auto" }}>
          {children}
        </main>
      </div>
      <CommandPalette open={paletteOpen} commands={commands} onClose={() => setPaletteOpen(false)} />
      <GitHubAccountsDialog open={accountsOpen} workspaceId={shownId} onClose={() => setAccountsOpen(false)} leave={leave} />
    </div>
  );
}

// Separated is one step of the crumb path.
function Separated({ children }: { children: ReactNode }) {
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 6, minWidth: 0 }}>
      <span aria-hidden="true" style={{ color: color.borderInput, fontSize: fontSize.base, marginRight: 2 }}>/</span>
      {children}
    </div>
  );
}

function CrumbLabel({ crumb, workspaceId }: { crumb: Crumb; workspaceId: string | null }) {
  const text: React.CSSProperties = { margin: 0, minWidth: 0, fontSize: fontSize.base, fontWeight: weight.medium, lineHeight: 1.5, color: color.text };
  const label = crumb.projectId ? <ProjectMenu projectId={crumb.projectId} name={crumb.label} workspaceId={workspaceId} /> : crumb.label;
  return crumb.heading ? <h1 style={text}>{label}</h1> : <div style={text}>{label}</div>;
}

function RailButton({ item }: { item: RailItem }) {
  const common = {
    "aria-label": item.label,
    "aria-current": item.current ? ("page" as const) : undefined,
    "data-testid": item.testId,
    className: "cp-rail-item",
    style: { width: 36, height: 36, display: "grid", placeItems: "center", padding: 0, border: 0, borderRadius: radius.lg, cursor: "pointer" },
  };
  return (
    <Tooltip text={item.label} side="right" decorative>
      {item.href ? <Link to={item.href} {...common}>{item.icon}</Link> : <button type="button" onClick={item.onSelect} {...common}>{item.icon}</button>}
    </Tooltip>
  );
}

// ProjectMenu switches to another project of the workspace. The list is loaded with the page,
// so the menu opens filled, and again on each open.
function ProjectMenu({ projectId, name, workspaceId }: { projectId: string; name: string; workspaceId: string | null }) {
  const navigate = useNavigate();
  const [projects, setProjects] = useState<Project[] | null>(null);
  const [failed, setFailed] = useState(false);

  async function load() {
    if (workspaceId === null) return;
    try {
      setProjects(await listProjects(workspaceId));
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }
  useEffect(() => {
    if (workspaceId === null) return;
    let live = true;
    listProjects(workspaceId).then(
      (list) => live && setProjects(list),
      () => live && setFailed(true),
    );
    return () => {
      live = false;
    };
  }, [workspaceId]);

  const list: MenuItem[] = projects
    ? projects.map((p) => ({ id: p.id, label: p.name, current: p.id === projectId, onSelect: () => p.id !== projectId && navigate(`/projects/${p.id}`) }))
    : [{ id: "wait", label: failed ? "Could not load your projects" : "Loading projects…", disabled: true }];
  return (
    <Menu
      label="Projects"
      width={240}
      onOpen={() => void load()}
      items={[...list, { id: "all", label: "All projects", icon: <ProjectsIcon size={16} />, separator: true, onSelect: () => navigate("/projects") }]}
      trigger={(props) => (
        <button {...props} type="button" className="cp-btn cp-btn--ghost" style={{ height: 30, maxWidth: 360, padding: "0 6px 0 8px", margin: "0 -2px", gap: 6, borderRadius: radius.md, fontSize: fontSize.base, fontWeight: weight.medium, color: color.text }}>
          <span title={name} style={{ overflow: "hidden", textOverflow: "ellipsis", lineHeight: 1.5 }}>{name}</span>
          <ChevronDownIcon size={14} />
        </button>
      )}
    />
  );
}
