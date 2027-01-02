import { useEffect, useRef, useState } from "react";
import { getService, humanizeApiError, listGitHubRepos, updateSettings } from "../../lib/api";
import { findRepo, findRepoById, githubCreateError, githubRepoName, lastPushText, matchingInstallation, sourceCardState } from "../../lib/github";
import { GITHUB_LOCKED_TEXT } from "../../lib/access";
import { settingsError, type GithubPatch, type ServiceJSON } from "../../lib/settings";
import { color, fontSize, helpStyle, noticeStyle, radius, weight } from "../../lib/theme";
import { ASK_ADMIN_GITHUB } from "../../lib/workspaces";
import { useGitHub, useGitHubReturns } from "../../hooks/useGitHub";
import { useFoundRepo, useLostAccess } from "../../hooks/useRepoAccess";
import { ConfirmDialog } from "../ConfirmDialog";
import { GitHubMark } from "../brand/icons";
import type { Deployment } from "../deployments/types";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { ConnectGitHubButton, FinishConnecting, GitHubUnknown, ManageOnGitHub, type LeaveGuard } from "./ConnectGitHub";
import { AutoDeployCheckbox, GitHubRepoPicker, type PickedRepo, type RepoChoice } from "./GitHubRepoPicker";

const UNSAVED = "Save or discard your changes to the repository first.";

// GitHubSourceCard is the service's GitHub link in Settings > Source. Its
// actions are saved at once, apart from the form's Save; onChanged hands the
// service the API answered to the tab, which keeps unsaved edits.
export function GitHubSourceCard({ service, viewOnly = false, locked = false, deployments, sourceDirty, leave, onChanged, onSaving }: {
  service: ServiceJSON;
  // A viewer sees how the service is connected and changes nothing.
  viewOnly?: boolean;
  // Auto-deploy can be changed and the repository cannot.
  locked?: boolean;
  // This service's deployments: they tell how the last push ended.
  deployments: Deployment[];
  // The repository or branch field has unsaved changes.
  sourceDirty: boolean;
  leave?: LeaveGuard;
  onChanged: (svc: ServiceJSON, sourceChanged: boolean) => void;
  onSaving?: (saving: boolean) => void;
}) {
  const fixed = viewOnly || locked;
  const { configured, failed, installations, canManage } = useGitHub();
  const [busy, setBusy] = useState<"auto" | "link" | "unlink" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [asking, setAsking] = useState(false);
  const [choosing, setChoosing] = useState(false);
  const [picked, setPicked] = useState<PickedRepo | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  // Back from GitHub: whether the repository can be read may have changed.
  // Only that is taken over, and only for the same repository: the answer may
  // be older than a save.
  const returns = useGitHubReturns();
  const seen = useRef(returns);
  const latest = useRef({ service, onChanged });
  useEffect(() => {
    latest.current = { service, onChanged };
  });
  useEffect(() => {
    if (seen.current === returns) return;
    seen.current = returns;
    setError(null);
    const before = latest.current.service;
    void getService(before.id).then(
      (fresh) => {
        const { service: cur, onChanged: changed } = latest.current;
        if (!alive.current || !fresh?.github || cur.github !== before.github || cur.github?.repoId !== fresh.github.repoId) return;
        if (JSON.stringify(cur.github) !== JSON.stringify(fresh.github)) changed({ ...cur, github: fresh.github }, false);
      },
      () => undefined,
    );
  }, [returns]);
  // A finished action may have removed the control that had the focus.
  const wasBusy = useRef(false);
  useEffect(() => {
    if (wasBusy.current && busy === null && document.activeElement === document.body) box.current?.focus({ preventScroll: true });
    wasBusy.current = busy !== null;
  }, [busy]);

  const state = sourceCardState(service, installations);
  const github = service.github ?? null;
  const name = github?.fullName || githubRepoName(service.repoUrl) || "";
  const match = matchingInstallation(service.repoUrl, installations);
  const inst = (github && installations.find((i) => i.installationId === github.installationId)) ?? null;
  // Where the linked repository can be, the likely accounts first.
  const likely = [inst, match].filter((i) => i !== null);
  const accounts = [...new Set([...likely, ...installations])];
  const found = useFoundRepo(configured && !fixed && (state === "lost" || state === "suspended"), github?.repoId ?? null, name, accounts, returns);
  // The stored link can look fine while GitHub refuses it: its event may not
  // have arrived. Then only the last build knows.
  const newest = deployments[0];
  const lostAccess = useLostAccess(state === "linked" && newest?.status === "failed" && !newest.builtCommitSha ? newest.id : null);
  // The newest deployment when the repository was reconnected here.
  const [reconnected, setReconnected] = useState<string | null>(null);
  if (state === "none" || (fixed && (failed || !github))) return null;
  if (failed) return <GitHubUnknown />;
  if (!configured) return null;

  // patch sends one GitHub change; true when it was stored.
  async function patch(kind: "auto" | "link" | "unlink", build: () => Promise<GithubPatch | null>): Promise<boolean> {
    setBusy(kind);
    setError(null);
    onSaving?.(true);
    try {
      const body = await build();
      if (!body) return false;
      const svc = await updateSettings(service.id, body);
      if (alive.current) onChanged(svc, body.github !== undefined);
      return true;
    } catch (err) {
      if (alive.current) setError(githubCreateError(err) ?? settingsError(err)?.text ?? humanizeApiError(err, { github_access_revoked: noAccess }));
      return false;
    } finally {
      if (alive.current) setBusy(null);
      onSaving?.(false);
    }
  }

  const owner = name.split("/")[0];
  const manage = inst ?? match;
  const noAccess = `Infra Pilot has no access to ${name || "this repository"}. Add it to the app on GitHub, then try again.`;
  const notInFirst = `${name} could not be found in the first 1,000 repositories of @${match?.accountLogin}. On GitHub, limit the app to the repositories you need, this one included, then try again.`;
  const isApp = service.serviceType === "app";

  // linkByName finds the repository's id first: the API links by id only.
  const linkByName = () =>
    patch("link", async () => {
      if (!match) return null;
      const repo = await findRepo(name, (q, page) => listGitHubRepos(match.installationId, q, page));
      if (typeof repo === "string") {
        if (alive.current) setError(repo === "cut" ? notInFirst : noAccess);
        return null;
      }
      return { github: { installationId: match.installationId, repoId: repo.id } };
    });

  // reconnect links the same repository id again, through the account that can
  // read it now. The API checks it with GitHub and stores the current URL.
  async function reconnect() {
    const done = await patch("link", async () => {
      if (!github) return null;
      const to = (found ?? (await findRepoById(github.repoId, name, accounts, listGitHubRepos)))?.account ?? likely.find((i) => !i.suspended);
      if (!to) {
        if (alive.current) setError(noAccess);
        return null;
      }
      return { github: { installationId: to.installationId, repoId: github.repoId } };
    });
    if (done && alive.current) setReconnected(newest?.id ?? "");
  }

  async function linkChosen(c: RepoChoice) {
    if (await patch("link", () => Promise.resolve({ github: { installationId: c.installationId, repoId: c.repoId, branch: c.branch }, autoDeploy: c.autoDeploy }))) closePicker();
  }
  function closePicker() {
    setChoosing(false);
    setPicked(null);
    setError(null);
  }

  const problem = error && !choosing && <div role="alert" data-testid="github-source-error" style={{ ...helpStyle, color: color.dangerText }}>{error}{manage && (error === noAccess || error === notInFirst) && <> <ManageOnGitHub href={manage.manageUrl} /></>}</div>;
  const card = { border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surfaceRaised, padding: 16, display: "flex", flexDirection: "column", gap: 12, outline: "none" } as const;

  if (!github) {
    const blocked = sourceDirty && state !== "connect";
    return (
      <div ref={box} tabIndex={-1} data-testid="github-source" data-state={state} role="group" aria-label="GitHub" style={card}>
        <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 12 }}>
          <GitHubMark size={20} />
          <div style={{ flex: "1 1 220px", minWidth: 0, fontSize: fontSize.md, color: color.textMuted }}>
            {state === "connect" && !canManage ? ASK_ADMIN_GITHUB : state === "choose" ? "Use a repository of a connected GitHub account." : state === "linkable" ? `@${match?.accountLogin} is connected. Connect this repository to deploy on push.` : owner ? `If @${owner} is your account or organization, connect GitHub to build private repositories and deploy on push. Otherwise its owner must install the Infra Pilot app, or the repository must be public.` : "Connect GitHub to build private repositories and deploy on push."}
          </div>
          {state === "choose" && <Button size="sm" data-testid="github-choose" disabled={blocked} onClick={() => setChoosing(true)}>Choose repository</Button>}
          {state === "linkable" && (match?.suspended ? <ManageOnGitHub look="button" href={match.manageUrl} /> : <Button size="sm" data-testid="github-link" loading={busy === "link"} disabled={blocked} onClick={() => void linkByName()}>{busy === "link" ? "Connecting…" : "Connect repository"}</Button>)}
          {state === "connect" && canManage && <ConnectGitHubButton size="sm" leave={leave} testId="github-connect">Connect GitHub</ConnectGitHubButton>}
        </div>
        {state === "connect" && canManage && <FinishConnecting leave={leave} />}
        {blocked && <div style={{ ...helpStyle, marginTop: 0 }}>{UNSAVED}</div>}
        {state === "linkable" && match?.suspended && <div style={{ ...helpStyle, marginTop: 0 }}>Access to @{match.accountLogin} is suspended on GitHub.</div>}
        {problem}
        <Dialog open={choosing} onClose={() => busy === null && closePicker()} title="Choose a GitHub repository" width={560} busy={busy !== null} testId="github-choose-dialog">
          <div style={{ margin: "0 -24px -24px" }}>
            {error && <div role="alert" style={{ ...noticeStyle("error"), margin: "0 24px" }}>{error}</div>}
            <GitHubRepoPicker
              picked={picked}
              onPick={(p) => {
                setPicked(p);
                setError(null);
              }}
              leave={leave}
              autoDeployDefault={false}
              busy={busy !== null}
              onSubmit={(c) => void linkChosen(c)}
              submit={(ready) => (
                <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                  <Button disabled={busy !== null} onClick={closePicker}>Cancel</Button>
                  <Button type="submit" variant="primary" data-testid="github-use" disabled={!ready} loading={busy === "link"}>{busy === "link" ? "Saving…" : "Use this repository"}</Button>
                </div>
              )}
            />
          </div>
        </Dialog>
      </div>
    );
  }

  const pushed = service.lastPush?.deploymentId ? deployments.find((d) => d.id === service.lastPush?.deploymentId) : undefined;
  const push = lastPushText(service.lastPush, pushed);
  const canReconnect = !fixed && (Boolean(found) || (state === "lost" && match !== null && !match.suspended));
  const connectFirst = !fixed && canManage && state === "lost" && !match && found === null;
  const reconnectButton = <Button size="sm" data-testid="github-relink" loading={busy === "link"} disabled={busy !== null} onClick={() => void reconnect()}>{busy === "link" ? "Reconnecting…" : "Reconnect repository"}</Button>;
  return (
    <div ref={box} tabIndex={-1} data-testid="github-source" data-state={state} role="group" aria-label="GitHub" style={card}>
      <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
        <GitHubMark size={20} />
        <div style={{ flex: 1, minWidth: 0 }}>
          <div title={name} style={{ fontSize: fontSize.base, fontWeight: weight.medium, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{name || "GitHub repository"} · {service.branch}</div>
          {state === "linked" && <div style={{ fontSize: fontSize.sm, color: color.textSubtle }}>Connected through @{github.accountLogin}</div>}
        </div>
        {!fixed && <Button size="sm" data-testid="github-unlink" loading={busy === "unlink"} disabled={busy !== null} onClick={() => setAsking(true)}>Disconnect repository</Button>}
      </div>
      {state !== "linked" && (
        <div role="note" data-testid="github-lost" style={{ ...noticeStyle("warning"), display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10 }}>
          <span style={{ flex: "1 1 240px" }}>
            {found
              ? `Infra Pilot can no longer read this repository through its old connection, but @${found.account.accountLogin} has it${found.fullName.toLowerCase() === name.toLowerCase() ? "" : ` as ${found.fullName}`}. Reconnect it to build and deploy on push again.`
              : state === "suspended"
              ? `Access to @${github.accountLogin} is suspended on GitHub, so this repository cannot be read. Unsuspend the Infra Pilot app there.`
              : "Infra Pilot can no longer read this repository. Reconnect GitHub or give the app access to it."}
          </span>
          {!fixed && !found && state === "suspended" && inst && <ManageOnGitHub look="button" href={inst.manageUrl} />}
          {!fixed && !found && state === "lost" && match && <ManageOnGitHub look="button" href={match.manageUrl} />}
          {canReconnect && reconnectButton}
          {connectFirst && <ConnectGitHubButton size="sm" leave={leave} testId="github-connect">Connect GitHub</ConnectGitHubButton>}
          {!fixed && state === "lost" && !match && found === undefined && <span role="status" style={{ color: color.textMuted }}>Looking in your connected accounts…</span>}
          {connectFirst && <FinishConnecting leave={leave} />}
        </div>
      )}
      {state === "linked" && lostAccess && reconnected !== newest?.id && (
        <div role="note" data-testid="github-last-build" style={{ ...noticeStyle("warning"), display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10 }}>
          <span style={{ flex: "1 1 240px" }}>The last build could not read this repository. Give the app access to it on GitHub, then reconnect it.</span>
          {!fixed && inst && <ManageOnGitHub look="button" href={inst.manageUrl} />}
          {!fixed && reconnectButton}
        </div>
      )}
      {state === "linked" && reconnected === (newest?.id ?? "") && <div role="status" data-testid="github-reconnected" style={{ fontSize: fontSize.sm, color: color.textMuted }}>Repository reconnected. Deploy the service to build it.</div>}
      {locked && <div data-testid="github-locked" style={{ fontSize: fontSize.sm, color: color.textMuted }}>{GITHUB_LOCKED_TEXT}</div>}
      <AutoDeployCheckbox
        checked={service.autoDeploy === true}
        // Without the connection it can only be turned off.
        disabled={viewOnly || busy !== null || !isApp || (github.installationId === null && !service.autoDeploy)}
        onChange={(on) => void patch("auto", () => Promise.resolve({ autoDeploy: on }))}
        help={isApp ? `Every push to ${service.branch} is deployed. A commit with [skip ci] in its message is not.` : "Switch this service to auto-detect first."}
      />
      {push && <div data-testid="github-last-push" style={{ fontSize: fontSize.sm, color: color.textMuted }}>{push}</div>}
      {problem}
      <ConfirmDialog
        open={asking}
        title={`Disconnect ${name || "this repository"}?`}
        message="Auto-deploy is turned off. The service keeps its repository URL; a private repository cannot be built until you connect it again."
        confirmLabel="Disconnect"
        onCancel={() => setAsking(false)}
        onConfirm={() => {
          setAsking(false);
          void patch("unlink", () => Promise.resolve({ github: null }));
        }}
      />
    </div>
  );
}
