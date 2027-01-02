import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { noteWorkspace, refreshWorkspaces, selectWorkspace, useWorkspaces } from "../../hooks/useWorkspaces";
import { color, fontSize, radius, weight } from "../../lib/theme";
import { workspaceHint } from "../../lib/workspaces";
import { ChevronDownIcon, PlusIcon, SettingsIcon, WorkspaceIcon } from "../brand/icons";
import type { LeaveGuard } from "../github/ConnectGitHub";
import { Menu, type MenuItem } from "../ui/Menu";
import { useToast } from "../ui/toast";
import { CreateWorkspaceDialog } from "./CreateWorkspaceDialog";

// WorkspaceMenu is the top bar's first crumb: the workspace on screen, the
// others, its settings and a new one. shownId is the open project's
// workspace; without it the current one is shown.
export function WorkspaceMenu({ shownId, leave }: { shownId?: string | null; leave: LeaveGuard }) {
  const navigate = useNavigate();
  const toast = useToast();
  const { list, current, error } = useWorkspaces();
  const [creating, setCreating] = useState(false);
  const shown = list?.find((w) => w.id === shownId) ?? current;

  const open = (id: string) => {
    selectWorkspace(id);
    navigate("/projects");
  };
  const items: MenuItem[] = list
    ? list.map((w) => ({
        id: w.id,
        label: w.name,
        hint: workspaceHint(w, list),
        current: w.id === shown?.id,
        testId: "workspace-item",
        onSelect: () => w.id !== shown?.id && leave(() => open(w.id)),
      }))
    : [{ id: "wait", label: error ? "Could not load your workspaces" : "Loading workspaces…", disabled: true }];

  return (
    <>
      <Menu
        label="Workspaces"
        width={240}
        onOpen={refreshWorkspaces}
        items={[
          ...items,
          { id: "settings", label: "Workspace settings", icon: <SettingsIcon size={16} />, separator: true, disabled: !shown, testId: "workspace-settings", onSelect: () => shown && leave(() => navigate(`/workspace/${shown.id}/settings`)) },
          { id: "new", label: "New workspace", icon: <PlusIcon size={16} />, testId: "workspace-new", onSelect: () => setCreating(true) },
        ]}
        trigger={(props) => (
          <button
            {...props}
            type="button"
            data-testid="workspace-menu"
            aria-label={shown ? `Workspace ${shown.name}` : "Workspaces"}
            className="cp-btn cp-btn--ghost"
            style={{ height: 30, maxWidth: 240, padding: "0 6px 0 8px", margin: "0 -2px", gap: 7, borderRadius: radius.md, fontSize: fontSize.base, fontWeight: weight.medium, color: color.text }}
          >
            <WorkspaceIcon size={16} />
            <span title={shown?.name} style={{ overflow: "hidden", textOverflow: "ellipsis", lineHeight: 1.5 }}>{shown?.name ?? "Workspace"}</span>
            <ChevronDownIcon size={14} />
          </button>
        )}
      />
      <CreateWorkspaceDialog
        open={creating}
        onClose={() => setCreating(false)}
        onCreated={(w) => {
          setCreating(false);
          noteWorkspace(w);
          toast({ tone: "success", title: `Workspace ${w.name} created` });
          leave(() => open(w.id));
        }}
      />
    </>
  );
}
