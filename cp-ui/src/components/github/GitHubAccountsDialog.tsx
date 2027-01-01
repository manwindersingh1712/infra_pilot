import { useState } from "react";
import { disconnectGitHub, humanizeApiError } from "../../lib/api";
import { ApiError } from "../../lib/errors";
import { accountTypeLabel, type GitHubInstallation } from "../../lib/github";
import { color, fontSize, helpStyle, radius, weight } from "../../lib/theme";
import { loadGitHub, useGitHub } from "../../hooks/useGitHub";
import { ConfirmDialog } from "../ConfirmDialog";
import { GitHubMark } from "../brand/icons";
import { Badge } from "../ui/Badge";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { useToast } from "../ui/toast";
import { ConnectGitHubButton, FinishConnecting, ManageOnGitHub, type LeaveGuard } from "./ConnectGitHub";

// GitHubAccountsDialog lists the connected GitHub accounts; it opens from the
// account menu.
export function GitHubAccountsDialog({ open, onClose, leave }: { open: boolean; onClose: () => void; leave?: LeaveGuard }) {
  const { installations } = useGitHub();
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
      <Dialog open={open} busy={busyId !== null} onClose={() => busyId === null && onClose()} title="GitHub accounts" width={560} testId="github-accounts" footer={<><span style={{ marginRight: "auto", alignSelf: "center" }}><FinishConnecting leave={leave} /></span><ConnectGitHubButton leave={leave} testId="github-add-account">{installations.length > 0 ? "Add account" : "Connect GitHub"}</ConnectGitHubButton></>}>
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
                <ManageOnGitHub look="button" href={i.manageUrl} label={`Manage @${i.accountLogin} on GitHub`} />
                <Button size="sm" aria-label={`Disconnect @${i.accountLogin}`} data-testid="github-disconnect" loading={busyId === i.installationId} onClick={() => setAsked(i)}>Disconnect</Button>
              </li>
            ))}
          </ul>
        )}
        <p style={{ ...helpStyle, marginTop: 12 }}>Infra Pilot reads the repositories you choose on GitHub. It cannot change them.</p>
      </Dialog>
      <ConfirmDialog
        open={asked !== null}
        title={`Disconnect @${asked?.accountLogin ?? ""}?`}
        message={`Infra Pilot will stop deploying from @${asked?.accountLogin}'s repositories. Services keep their repository URL, but their builds fail until you reconnect the account or disconnect the repository in Settings > Source.`}
        confirmLabel="Disconnect"
        onCancel={() => setAsked(null)}
        onConfirm={() => asked && void disconnect(asked)}
      />
    </>
  );
}
