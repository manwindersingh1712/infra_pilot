import type { RailItem } from "../AppShell";
import { ProjectsIcon, SettingsIcon } from "../brand/icons";

// pageRail is the icon rail of the pages outside a project.
export function pageRail(current: "projects" | "settings", workspaceId: string | undefined): RailItem[] {
  return [
    { id: "projects", label: "Projects", icon: <ProjectsIcon />, href: "/projects", current: current === "projects" },
    ...(workspaceId ? [{ id: "workspace-settings", label: "Workspace settings", icon: <SettingsIcon />, href: `/workspace/${workspaceId}/settings`, current: current === "settings" }] : []),
  ];
}
