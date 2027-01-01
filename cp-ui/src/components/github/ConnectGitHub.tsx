import { useEffect, useState, type ReactNode } from "react";
import { humanizeApiError } from "../../lib/api";
import { color, fontSize, type ButtonVariant } from "../../lib/theme";
import { openGitHub } from "../../hooks/useGitHub";
import { ExternalLinkIcon, GitHubMark } from "../brand/icons";
import { Button, type ButtonSize } from "../ui/Button";
import { buttonLinkProps } from "../ui/buttonLink";
import { useToast } from "../ui/toast";

export type LeaveGuard = (go: () => void) => void;

// ConnectGitHubButton goes to GitHub in this tab, through the page's
// unsaved-changes guard.
export function ConnectGitHubButton({ children, kind = "install", leave = (go) => go(), returnTo, variant = "secondary", size, testId, autoFocus }: {
  children: ReactNode;
  kind?: "install" | "authorize";
  leave?: LeaveGuard;
  // Where to come back to; this page when not set.
  returnTo?: string;
  variant?: ButtonVariant;
  size?: ButtonSize;
  testId?: string;
  autoFocus?: boolean;
}) {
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
      await openGitHub(kind, leave, returnTo ?? window.location.pathname);
    } catch (err) {
      toast({ tone: "danger", title: "Could not open GitHub", detail: humanizeApiError(err) });
    } finally {
      setBusy(false);
    }
  }
  return (
    <Button variant={variant} size={size} loading={busy} icon={<GitHubMark size={size === "sm" ? 14 : 16} />} data-testid={testId} data-autofocus={autoFocus || undefined} onClick={() => void go()}>
      {children}
    </Button>
  );
}

// ManageOnGitHub opens GitHub's page of an installation in a new tab.
export function ManageOnGitHub({ href, children = "Manage on GitHub", look = "link", label }: { href: string; children?: ReactNode; look?: "link" | "button"; label?: string }) {
  const base = look === "button" ? buttonLinkProps("secondary") : null;
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      data-testid="github-manage"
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
