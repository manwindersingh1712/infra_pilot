import { useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { ConnectGitHubButton, FinishConnecting } from "../components/github/ConnectGitHub";
import { Logo } from "../components/brand/Logo";
import { Spinner } from "../components/ui/Button";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { useToast } from "../components/ui/toast";
import { noteGitHubStatus, refreshGitHub } from "../hooks/useGitHub";
import { humanizeApiError } from "../lib/api";
import { ApiError } from "../lib/errors";
import { NOTHING_FOUND, callbackView, connectLines, type GitHubConnectResult } from "../lib/github";
import { callbackParams, clearReturnPath, connectOnce, readReturnPath } from "../lib/githubCallback";
import { color, font, fontSize, radius, weight } from "../lib/theme";

type Outcome = { result: GitHubConnectResult } | { error: unknown } | null;

// GitHubCallback is where GitHub sends the browser back to after an install
// or an authorization. A connect with nothing to tell goes straight back to
// the page it began on; everything else stays and says what happened.
export function GitHubCallback() {
  const navigate = useNavigate();
  const toast = useToast();
  const [view] = useState(() => callbackView(callbackParams()));
  const [returnTo] = useState(readReturnPath);
  const [outcome, setOutcome] = useState<Outcome>(null);

  useEffect(() => {
    if (view !== "connect") return;
    let live = true;
    connectOnce().then(
      (result) => {
        if (!live) return;
        noteGitHubStatus(result);
        const lines = connectLines(result);
        if (lines.accounts && lines.skipped.length === 0) {
          clearReturnPath();
          toast({ tone: "success", title: `GitHub connected: ${lines.accounts}` });
          navigate(returnTo, { replace: true });
        } else setOutcome({ result });
      },
      (error) => {
        if (!live) return;
        refreshGitHub();
        setOutcome({ error });
      },
    );
    return () => {
      live = false;
    };
  }, [view, returnTo, navigate, toast]);

  const back = <Link key="back" to={returnTo} replace onClick={clearReturnPath} data-testid="github-back" {...buttonLinkProps("secondary", "lg")}>Back to Infra Pilot</Link>;
  const button = (kind: "install" | "authorize", label: string, reconnect: number | null = null, variant: "primary" | "secondary" = "primary") => (
    <ConnectGitHubButton key={kind} kind={kind} reconnect={reconnect} returnTo={returnTo} variant={variant} size="lg" testId={`github-${kind}`}>{label}</ConnectGitHubButton>
  );

  if (view === "request") {
    return <Frame title="Waiting for approval" actions={back}>Your organization's owner must approve the Infra Pilot app on GitHub. After that, open the account menu here and finish connecting GitHub.</Frame>;
  }
  if (view === "denied" || view === "failed") {
    return <Frame title="GitHub was not connected" actions={[back, button("install", "Connect GitHub")]}>{view === "denied" ? "The request was cancelled on GitHub." : "GitHub did not complete the request. Try again. If it happens again, tell the operator of this server."}<div style={{ marginTop: 12 }}><FinishConnecting returnTo={returnTo} /></div></Frame>;
  }
  if (view === "finish") {
    return <Frame title="Finish connecting GitHub" actions={[back, button("authorize", "Finish connecting GitHub")]}>GitHub asks you once to confirm your account. Then you come back here.</Frame>;
  }
  if (outcome === null) {
    return <Frame title="Connecting GitHub…"><span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}><Spinner size={16} /> Checking your account with GitHub.</span></Frame>;
  }
  if ("error" in outcome) {
    const code = outcome.error instanceof ApiError ? outcome.error.code : "";
    // The code is used up, so a new try starts at GitHub. It names the same
    // account, unless that account is what was refused.
    const named = code === "github_installation_forbidden" || code === "github_installation_linked" ? null : callbackParams().installationId;
    const again = code === "github_not_configured" ? null : button("authorize", code === "github_state_invalid" ? "Finish connecting GitHub" : "Try again", named);
    return <Frame title="GitHub was not connected" alert actions={[back, again]}>{humanizeApiError(outcome.error, { github_access_revoked: "GitHub did not accept this connection. Try again." })}</Frame>;
  }
  const lines = connectLines(outcome.result);
  const again = lines.again.map((a) => (
    <ConnectGitHubButton key={a.installationId} kind="authorize" reconnect={a.installationId} returnTo={returnTo} variant={lines.connected ? "secondary" : "primary"} size="lg" testId="github-again">Connect @{a.accountLogin}{a.before && " again"}</ConnectGitHubButton>
  ));
  // GitHub's install page helps with the other skipped accounts only.
  const installHelps = outcome.result.skipped.length > lines.again.length;
  return (
    <Frame title={lines.connected ? "GitHub connected" : lines.nothing ? "No GitHub account found" : lines.again.some((a) => !a.before) ? "Choose a GitHub account to connect" : "GitHub was not connected"} actions={[back, ...again, !lines.connected && (lines.nothing || installHelps) && button("install", lines.nothing ? "Install on GitHub" : "Open GitHub's install page", null, again.length > 0 ? "secondary" : "primary")]}>
      {lines.connected && <div data-testid="github-linked">{lines.connected}</div>}
      {lines.nothing && <div data-testid="github-nothing">{NOTHING_FOUND}</div>}
      {lines.skipped.length > 0 && (
        <ul data-testid="github-skipped" style={{ margin: lines.connected ? "12px 0 0" : 0, paddingLeft: 18, color: color.textMuted }}>
          {lines.skipped.map((s) => <li key={s} style={{ marginTop: 4 }}>{s}</li>)}
        </ul>
      )}
      {lines.connected && installHelps && <div style={{ marginTop: 16 }}><ConnectGitHubButton returnTo={returnTo} size="sm" testId="github-install">Open GitHub's install page</ConnectGitHubButton></div>}
    </Frame>
  );
}

// Frame is the page: one card in the middle. Its text is announced when it
// changes.
export function Frame({ title, alert = false, actions, children }: { title: string; alert?: boolean; actions?: ReactNode; children: ReactNode }) {
  return (
    <div style={{ minHeight: "100vh", display: "flex", flexDirection: "column", background: color.bg, color: color.text, fontFamily: font.sans }}>
      <header style={{ padding: 24 }}><Logo variant="lockup" size={30} /></header>
      <main style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center", padding: "0 24px 120px" }}>
        <div data-testid="github-callback" style={{ width: "100%", maxWidth: 480, padding: 28, border: `1px solid ${color.border}`, borderRadius: radius.xl, background: color.surface }}>
          <div role={alert ? "alert" : "status"}>
            <h1 style={{ margin: 0, fontSize: fontSize.xl, fontWeight: weight.semibold, lineHeight: 1.35 }}>{title}</h1>
            <div style={{ marginTop: 10, fontSize: fontSize.base, lineHeight: 1.5, color: color.textMuted, overflowWrap: "anywhere" }}>{children}</div>
          </div>
          {actions && <div style={{ display: "flex", flexWrap: "wrap", justifyContent: "flex-end", gap: 8, marginTop: 24 }}>{actions}</div>}
        </div>
      </main>
    </div>
  );
}
