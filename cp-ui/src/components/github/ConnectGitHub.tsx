import { useEffect, useState, type ReactNode } from "react";
import { humanizeApiError } from "../../lib/api";
import { githubLinkUrl } from "../../lib/github";
import { color, fontSize, noticeStyle, type ButtonVariant } from "../../lib/theme";
import { loadGitHub, noteGitHubOpened, openGitHub } from "../../hooks/useGitHub";
import { ExternalLinkIcon, GitHubMark } from "../brand/icons";
import { Button, type ButtonSize } from "../ui/Button";
import { buttonLinkProps } from "../ui/buttonLink";
import { useToast } from "../ui/toast";

// The page's unsaved-changes guard. offSite: go leaves Infra Pilot.
export type LeaveGuard = (go: () => void, offSite?: boolean) => void;

// GitHubUnknown says that the server could not be asked about GitHub.
export function GitHubUnknown() {
  const [busy, setBusy] = useState(false);
  return (
    <div role="alert" data-testid="github-unknown" style={{ ...noticeStyle("warning"), display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10 }}>
      <span style={{ flex: "1 1 220px" }}>Infra Pilot could not check your GitHub accounts. Try again.</span>
      <Button size="sm" data-testid="github-retry" loading={busy} onClick={() => {
        setBusy(true);
        void loadGitHub().catch(() => undefined).finally(() => setBusy(false));
      }}>Retry</Button>
    </div>
  );
}

interface GoOptions {
  kind?: "install" | "authorize";
  leave?: LeaveGuard;
  // Where to come back to; this page when not set.
  returnTo?: string;
  // The disconnected account to connect again.
  reconnect?: number | null;
}

// useGoToGitHub goes to GitHub in this tab, through the page's
// unsaved-changes guard.
function useGoToGitHub({ kind = "install", leave = (go) => go(), returnTo, reconnect = null }: GoOptions): { busy: boolean; go: () => Promise<void> } {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  // Back from GitHub, the browser may show this page as it was left.
  useEffect(() => {
    const reset = () => setBusy(false);
    window.addEventListener("pageshow", reset);
    return () => window.removeEventListener("pageshow", reset);
  }, []);
  async function go() {
    setBusy(true);
    try {
      await openGitHub(kind, leave, returnTo ?? window.location.pathname, reconnect);
    } catch (err) {
      toast({ tone: "danger", title: "Could not open GitHub", detail: humanizeApiError(err) });
    } finally {
      setBusy(false);
    }
  }
  return { busy, go };
}

export function ConnectGitHubButton({ children, variant = "secondary", size, testId, autoFocus, ...to }: GoOptions & {
  children: ReactNode;
  variant?: ButtonVariant;
  size?: ButtonSize;
  testId?: string;
  autoFocus?: boolean;
}) {
  const { busy, go } = useGoToGitHub(to);
  return (
    <Button variant={variant} size={size} loading={busy} icon={<GitHubMark size={size === "sm" ? 14 : 16} />} data-testid={testId} data-autofocus={autoFocus || undefined} onClick={() => void go()}>
      {children}
    </Button>
  );
}

// FinishConnecting stands beside every "Connect GitHub": once the app is
// installed, GitHub's install page does not send the browser back, and only
// the authorize link connects the account.
export function FinishConnecting({ leave, returnTo }: Pick<GoOptions, "leave" | "returnTo">) {
  const { busy, go } = useGoToGitHub({ kind: "authorize", leave, returnTo });
  return (
    <span style={{ fontSize: fontSize.sm, lineHeight: 1.5, color: color.textSubtle }}>
      Already installed on GitHub?{" "}
      <button type="button" data-testid="github-finish" disabled={busy} onClick={() => void go()} style={{ background: "none", border: 0, padding: 0, color: color.accentText, cursor: "pointer", fontSize: "inherit", fontFamily: "inherit" }}>
        {busy ? "Opening GitHub…" : "Finish connecting"}
      </button>
    </span>
  );
}

// ManageOnGitHub opens GitHub's page of an installation in a new tab; an
// address elsewhere gives no link.
export function ManageOnGitHub({ href, children = "Manage on GitHub", look = "link", label }: { href: string; children?: ReactNode; look?: "link" | "button"; label?: string }) {
  const url = githubLinkUrl(href);
  if (url === null) return null;
  const base = look === "button" ? buttonLinkProps("secondary") : null;
  return (
    <a
      href={url}
      target="_blank"
      rel="noopener noreferrer"
      data-testid="github-manage"
      onClick={noteGitHubOpened}
      // The middle button opens it too.
      onAuxClick={noteGitHubOpened}
      aria-label={label && `${label} (opens in a new tab)`}
      className={base?.className}
      style={base ? { ...base.style, height: 28, padding: "0 10px", fontSize: fontSize.sm, textDecoration: "none" } : { display: "inline-flex", alignItems: "center", gap: 5, color: color.accentText, fontSize: "inherit" }}
    >
      {children}
      <ExternalLinkIcon size={13} />
      {!label && <span className="sr-only">(opens in a new tab)</span>}
    </a>
  );
}
