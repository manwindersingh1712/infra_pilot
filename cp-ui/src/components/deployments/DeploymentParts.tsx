import type { ReactNode } from "react";
import { color, fontSize, weight } from "../../lib/theme";
import { relativeTime, startedText } from "../../lib/relativeTime";
import { isInProgress } from "../../lib/deployStage";
import { MoreIcon } from "../brand/icons";
import { IconButton } from "../ui/IconButton";
import { Menu, type MenuItem } from "../ui/Menu";
import { useToast } from "../ui/toast";
import { useNow } from "./useNow";
import type { Deployment } from "./types";

// DeploymentTitle is the title area of a card, a history row: any node, at
// most two lines (CommitRef puts a push's commit message on the second).
export function DeploymentTitle({ children }: { children: ReactNode }) {
  return (
    <div style={{ fontSize: fontSize.base, fontWeight: weight.medium, lineHeight: 1.4, color: color.text, overflow: "hidden", display: "-webkit-box", WebkitBoxOrient: "vertical", WebkitLineClamp: 2, overflowWrap: "anywhere" }}>
      {children}
    </div>
  );
}

// DeploymentTime: "3 minutes ago", or the running time of one in progress;
// the exact time is the tooltip.
export function DeploymentTime({ deployment }: { deployment: Deployment }) {
  const running = isInProgress(deployment.status);
  const now = useNow(running ? 1000 : 30_000);
  return (
    <time dateTime={deployment.createdAt} title={new Date(deployment.createdAt).toLocaleString()} style={{ fontVariantNumeric: "tabular-nums" }}>
      {running ? startedText(deployment.createdAt, now) : relativeTime(deployment.createdAt, now)}
    </time>
  );
}

// DeploymentMenu is the kebab: copies the id, a link to the deployment's own
// page, and the URL while it is served; shares it for who may.
export function DeploymentMenu({ deployment, title, url, onShare }: { deployment: Deployment; title: string; url: string | null; onShare?: () => void }) {
  const toast = useToast();
  async function copy(what: string, value: string) {
    try {
      await navigator.clipboard.writeText(value);
      toast({ tone: "success", title: `${what} copied` });
    } catch {
      toast({ tone: "danger", title: `Could not copy the ${what.toLowerCase().replace("url", "URL")}`, detail: value });
    }
  }
  const items: MenuItem[] = [...(onShare ? [{ id: "share", label: "Share…", testId: "share-deployment", onSelect: onShare }] : []), { id: "link", label: "Copy link to deployment", testId: "copy-deployment-link", onSelect: () => void copy("Link", `${window.location.origin}/deployments/${deployment.id}`) }, { id: "id", label: "Copy deployment ID", testId: "copy-deployment-id", onSelect: () => void copy("Deployment ID", deployment.id) }];
  if (url) items.push({ id: "url", label: "Copy URL", testId: "copy-url", onSelect: () => void copy("URL", url) });
  return (
    <Menu
      label={`Actions for ${title}`}
      align="end"
      items={items}
      trigger={(props) => <IconButton {...props} label={`More actions for ${title}`} icon={<MoreIcon />} />}
    />
  );
}
