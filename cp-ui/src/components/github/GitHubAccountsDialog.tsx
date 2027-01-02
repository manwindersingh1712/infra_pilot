import { useState } from "react";
import { disconnectGitHub, humanizeApiError, turnOffGitHubSignIn } from "../../lib/api";
import { ApiError } from "../../lib/errors";
import { accountTypeLabel, passwordAsk, PASSWORD_ASK_TEXT, SIGNIN_ONLY_TEXT, signInSwitch, type GitHubInstallation } from "../../lib/github";
import { beginGitHubSignIn, saveReturnPath } from "../../lib/githubCallback";
import { color, fontSize, helpStyle, radius, weight } from "../../lib/theme";
import { ASK_ADMIN_GITHUB } from "../../lib/workspaces";
import { loadGitHub, useGitHub } from "../../hooks/useGitHub";
import { useWorkspaces } from "../../hooks/useWorkspaces";
import { ConfirmDialog } from "../ConfirmDialog";
import { GitHubMark } from "../brand/icons";
import { Badge } from "../ui/Badge";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { useToast } from "../ui/toast";
import { ConnectGitHubButton, FinishConnecting, ManageOnGitHub, type LeaveGuard } from "./ConnectGitHub";
import { SignInPassword } from "./SignInPassword";

// GitHubAccountsDialog lists the connected GitHub accounts; it opens from the
// account menu.
export function GitHubAccountsDialog({ open, workspaceId, onClose, leave }: { open: boolean; workspaceId: string | null; onClose: () => void; leave?: LeaveGuard }) {
  const { installations, configured, canManage, guest } = useGitHub();
  const { list, current } = useWorkspaces();
  const workspace = list?.find((w) => w.id === workspaceId) ?? current;
  const toast = useToast();
  const [asked, setAsked] = useState<GitHubInstallation | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);

  async function disconnect(i: GitHubInstallation) {
    setAsked(null);
    setBusyId(i.installationId);
    try {
      await disconnectGitHub(i.installationId);
      toast({ tone: "success", title: `@${i.accountLogin} disconnected`, detail: "The app stays installed on GitHub until you remove it there. To connect it again, select Finish connecting." });
    } catch (err) {
      // Already gone is what the user asked for.
      if (!(err instanceof ApiError && err.code === "github_installation_not_found")) toast({ tone: "danger", title: `Could not disconnect @${i.accountLogin}`, detail: humanizeApiError(err) });
    } finally {
      await loadGitHub().catch(() => undefined);
      setBusyId(null);
    }
  }

  return (
    <>
      <Dialog open={open} busy={busyId !== null} onClose={() => busyId === null && onClose()} title={guest ? "GitHub sign-in" : "GitHub accounts"} width={560} testId="github-accounts" footer={canManage && <><span style={{ marginRight: "auto", alignSelf: "center" }}><FinishConnecting leave={leave} /></span><ConnectGitHubButton leave={leave} testId="github-add-account">{installations.length > 0 ? "Add account" : "Connect GitHub"}</ConnectGitHubButton></>}>
        {guest ? null : <>
        {workspace && <p style={{ margin: "0 0 12px", color: color.textMuted, overflowWrap: "anywhere" }}>These accounts belong to the workspace {workspace.name}. Everyone who can change its projects can use their repositories.</p>}
        {installations.length === 0 ? (
          <p style={{ margin: 0, color: color.textMuted }}>No GitHub account is connected.</p>
        ) : (
          <ul style={{ listStyle: "none", margin: 0, padding: 0, border: `1px solid ${color.border}`, borderRadius: radius.card }}>
            {installations.map((i, n) => (
              <li key={i.installationId} data-testid="github-account" style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10, padding: "12px 14px", borderTop: n > 0 ? `1px solid ${color.border}` : undefined }}>
                <GitHubMark size={18} />
                <div style={{ flex: "1 1 180px", minWidth: 0 }}>
                  <div style={{ display: "flex", alignItems: "center", gap: 8, fontWeight: weight.medium }}>
                    <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>@{i.accountLogin}</span>
                    {i.suspended && <Badge tone="warning">Suspended on GitHub</Badge>}
                  </div>
                  <div style={{ fontSize: fontSize.sm, color: color.textSubtle }}>{accountTypeLabel(i.accountType)}{i.linkedByLogin !== i.accountLogin && ` · connected by @${i.linkedByLogin}`}</div>
                </div>
                {canManage && <ManageOnGitHub look="button" href={i.manageUrl} label={`Manage @${i.accountLogin} on GitHub`} />}
                {canManage && <Button size="sm" aria-label={`Disconnect @${i.accountLogin}`} data-testid="github-disconnect" loading={busyId === i.installationId} onClick={() => setAsked(i)}>Disconnect</Button>}
              </li>
            ))}
          </ul>
        )}
        {configured && !canManage && <p data-testid="github-ask-admin" style={{ ...helpStyle, marginTop: 12 }}>{ASK_ADMIN_GITHUB}</p>}
        </>}
        <SignInRow leave={leave} />
        {!guest && <p style={{ ...helpStyle, marginTop: 12 }}>Infra Pilot reads the repositories you choose on GitHub. It cannot change them.</p>}
      </Dialog>
      <ConfirmDialog
        open={asked !== null}
        title={`Disconnect @${asked?.accountLogin ?? ""}?`}
        message={`Infra Pilot will stop deploying from @${asked?.accountLogin}'s repositories in this workspace. Services keep their repository URL, but their builds fail until you reconnect the account or disconnect the repository in Settings > Source.`}
        confirmLabel="Disconnect"
        onCancel={() => setAsked(null)}
        onConfirm={() => asked && void disconnect(asked)}
      />
    </>
  );
}

// SignInRow turns "Continue with GitHub" on and off for the signed-in account.
// It is apart from the accounts above: those give repositories, this one gives
// access to everything here.
function SignInRow({ leave = (go) => go() }: { leave?: LeaveGuard }) {
  const { signInLogin, hasPassword } = useGitHub();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  // The password is asked for once, before the first request: null while the
  // form is closed.
  const [ask, setAsk] = useState<"ask" | "wrong" | null>(null);
  const on = signInLogin !== null;
  // An account made with GitHub has no password: GitHub is its only way in.
  const only = signInSwitch(hasPassword) === "only";
  async function run(what: () => Promise<void>, failed: string) {
    setBusy(true);
    try {
      await what();
    } catch (err) {
      const asked = passwordAsk(err);
      if (asked) setAsk(asked);
      else toast({ tone: "danger", title: failed, detail: humanizeApiError(err) });
    } finally {
      setBusy(false);
    }
  }
  const turnOn = (password: string) => run(() => beginGitHubSignIn("link", (go) => leave(() => {
    saveReturnPath(window.location.pathname);
    go();
  }, true), password), "Could not open GitHub");
  const turnOff = (password: string) => run(async () => {
    await turnOffGitHubSignIn(password);
    setAsk(null);
    await loadGitHub().catch(() => undefined);
    toast({ tone: "success", title: "GitHub sign-in turned off" });
  }, "Could not turn off GitHub sign-in");
  return (
    <div data-testid="github-signin-row" style={{ display: "flex", alignItems: "center", flexWrap: "wrap", gap: 10, marginTop: 16, padding: "12px 14px", border: `1px solid ${color.border}`, borderRadius: radius.card }}>
      <div style={{ flex: 1, minWidth: 0 }}>
        <div style={{ fontWeight: weight.medium }}>Sign in with GitHub</div>
        <div style={{ fontSize: fontSize.sm, color: color.textSubtle, overflowWrap: "anywhere" }}>
          {on ? `On: @${signInLogin} can sign in to this Infra Pilot account.` : "Off. Turn it on to sign in to this account without your password."}
          {on && only && ` ${SIGNIN_ONLY_TEXT}`}
        </div>
      </div>
      {!(on && only) && (
        <Button size="sm" data-testid="github-signin-toggle" aria-label={on ? "Turn off GitHub sign-in" : "Turn on GitHub sign-in"} disabled={ask !== null} onClick={() => setAsk("ask")}>{on ? "Turn off" : "Turn on"}</Button>
      )}
      {ask !== null && !(on && only) && (
        <div style={{ flexBasis: "100%" }}>
          <SignInPassword
            help={on ? PASSWORD_ASK_TEXT.off : PASSWORD_ASK_TEXT.ask}
            wrong={ask === "wrong"}
            busy={busy}
            submitLabel={on ? "Turn off GitHub sign-in" : "Continue to GitHub"}
            onSubmit={(p) => void (on ? turnOff(p) : turnOn(p))}
            onCancel={() => setAsk(null)}
          />
        </div>
      )}
    </div>
  );
}
