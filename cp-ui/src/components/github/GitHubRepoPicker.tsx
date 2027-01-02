import { useEffect, useId, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { humanizeApiError, listGitHubBranches, listGitHubRepos } from "../../lib/api";
import { moveIndex } from "../../lib/commands";
import { accountTypeLabel, branchChoices, relativePushed, type GitHubInstallation, type GitHubRepo } from "../../lib/github";
import { isImeKey } from "../../lib/ime";
import { color, font, fontSize, helpStyle, labelStyle, noticeStyle, radius, space, weight } from "../../lib/theme";
import { ASK_ADMIN_GITHUB } from "../../lib/workspaces";
import { useGitHub, useGitHubReturns } from "../../hooks/useGitHub";
import { ChevronRightIcon, GitHubMark, LockIcon, SearchIcon } from "../brand/icons";
import { Badge } from "../ui/Badge";
import { Button } from "../ui/Button";
import { Input, Select } from "../ui/Input";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { EmptyState } from "../ui/states";
import { ConnectGitHubButton, FinishConnecting, GitHubUnknown, ManageOnGitHub, type LeaveGuard } from "./ConnectGitHub";

export interface PickedRepo {
  installationId: number;
  repo: GitHubRepo;
}

export interface RepoChoice {
  installationId: number;
  repoId: number;
  branch: string;
  autoDeploy: boolean;
}

const SEARCH_DELAY_MS = 250;
// With more branches than this a filter field appears above them.
const BRANCH_FILTER_FROM = 15;

const subtle = { fontSize: fontSize.sm, color: color.textSubtle } as const;
const linkButton = { background: "none", border: 0, padding: 0, color: color.accentText, cursor: "pointer", fontSize: "inherit", fontFamily: "inherit" } as const;

// GitHubRepoPicker chooses a repository of a connected account, then its
// branch. picked lives in the parent, so its Back button can undo it. The
// parent does the request; busy and locked disable the form meanwhile.
export function GitHubRepoPicker({ picked, onPick, leave, children, submit, autoDeployDefault, onSubmit, busy = false, locked = false }: {
  picked: PickedRepo | null;
  onPick: (p: PickedRepo | null) => void;
  leave?: LeaveGuard;
  // More fields of the parent's form (the name).
  children?: ReactNode;
  // The parent's buttons; ready is false until a branch is chosen.
  submit: (ready: boolean) => ReactNode;
  autoDeployDefault: boolean;
  onSubmit: (choice: RepoChoice) => void;
  busy?: boolean;
  // The service exists already: its repository and branch are settled.
  locked?: boolean;
}) {
  const { configured, failed, installations, canManage } = useGitHub();
  const [accountId, setAccountId] = useState<number | null>(null);
  const account = installations.find((i) => i.installationId === accountId) ?? installations.find((i) => !i.suspended) ?? installations[0];

  if (picked) {
    return <RepoForm key={picked.repo.id} picked={picked} onChange={() => onPick(null)} submit={submit} autoDeployDefault={autoDeployDefault} onSubmit={onSubmit} busy={busy} locked={locked}>{children}</RepoForm>;
  }
  if (failed) return <div style={{ padding: space.xl }}><GitHubUnknown /></div>;
  if (!configured) return <p role="status" style={{ margin: 0, padding: space.xl, color: color.textMuted }}>GitHub is not set up on this server. Go back and choose Public Git URL.</p>;
  if (!account) {
    return (
      <div style={{ padding: space.xl }}>
        <EmptyState
          boxed
          headingLevel="h3"
          testId="github-empty"
          title={canManage ? "Connect GitHub" : "No GitHub account is connected"}
          detail={canManage ? "Deploy private repositories, and deploy on every push." : ASK_ADMIN_GITHUB}
          action={canManage && <div style={{ display: "flex", flexDirection: "column", alignItems: "center", gap: space.md }}><ConnectGitHubButton variant="primary" leave={leave} testId="github-connect" autoFocus>Connect GitHub</ConnectGitHubButton><FinishConnecting leave={leave} /></div>}
        />
      </div>
    );
  }
  return (
    <div>
      <div style={{ display: "flex", alignItems: "center", gap: space.sm, padding: `${space.md}px ${space.md}px 0` }}>
        {installations.length > 1 ? (
          <Select aria-label="GitHub account" data-testid="github-installation" style={{ flex: 1 }} value={account.installationId} onChange={(e) => setAccountId(Number(e.target.value))}>
            {installations.map((i) => <option key={i.installationId} value={i.installationId}>@{i.accountLogin} · {accountTypeLabel(i.accountType)}{i.suspended ? " · suspended" : ""}</option>)}
          </Select>
        ) : (
          <span style={{ flex: 1, minWidth: 0, paddingLeft: 4, fontSize: fontSize.md, color: color.textMuted, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>@{account.accountLogin} · {accountTypeLabel(account.accountType)}</span>
        )}
        {canManage && <ConnectGitHubButton leave={leave} testId="github-add-account">Add account</ConnectGitHubButton>}
      </div>
      {canManage && <div style={{ padding: `6px ${space.md}px 0`, textAlign: "right" }}><FinishConnecting leave={leave} /></div>}
      {account.suspended ? (
        <div role="note" data-testid="github-suspended" style={{ ...noticeStyle("warning"), margin: space.md }}>
          Access to @{account.accountLogin} is suspended on GitHub. Unsuspend the Infra Pilot app there to see its repositories. <ManageOnGitHub href={account.manageUrl} />
        </div>
      ) : (
        <RepoList key={account.installationId} account={account} onPick={(repo) => onPick({ installationId: account.installationId, repo })} />
      )}
    </div>
  );
}

interface Listing {
  repos: GitHubRepo[];
  page: number;
  hasNext: boolean;
  truncated: boolean;
}

// RepoList searches one account's repositories on the server, newest push
// first. ArrowDown goes from the search field into the rows, ArrowUp back.
function RepoList({ account, onPick }: { account: GitHubInstallation; onPick: (repo: GitHubRepo) => void }) {
  const [query, setQuery] = useState("");
  const [asked, setAsked] = useState({ q: "", attempt: 0 });
  const [list, setList] = useState<Listing | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const [now] = useState(Date.now);
  const box = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const statusId = useId();
  // Back from GitHub the list is read again.
  const returns = useGitHubReturns();
  // Answers of an older search are dropped.
  const generation = useRef(0);

  useEffect(() => {
    search.current?.focus();
  }, []);
  useEffect(() => {
    const q = query.trim();
    if (q === asked.q) return;
    const t = setTimeout(() => setAsked((a) => ({ ...a, q })), SEARCH_DELAY_MS);
    return () => clearTimeout(t);
  }, [query, asked.q]);

  useEffect(() => {
    const gen = generation;
    const mine = ++gen.current;
    setLoading(true);
    setError(null);
    listGitHubRepos(account.installationId, asked.q, 1).then(
      (p) => {
        if (generation.current !== mine) return;
        setList({ ...p, page: 1 });
        setLoading(false);
      },
      (err) => {
        if (generation.current !== mine) return;
        setList(null);
        setError(err);
        setLoading(false);
      },
    );
    return () => {
      gen.current++;
    };
  }, [account.installationId, asked, returns]);

  // "Load more" was disabled meanwhile: the focus goes on to the new rows.
  const focusRepo = useRef<number | null>(null);
  useEffect(() => {
    if (focusRepo.current !== null) box.current?.querySelector<HTMLElement>(`[data-repo="${focusRepo.current}"]`)?.focus();
    focusRepo.current = null;
  }, [list]);

  async function loadMore() {
    if (!list || loading) return;
    const mine = ++generation.current;
    setLoading(true);
    setError(null);
    try {
      const p = await listGitHubRepos(account.installationId, asked.q, list.page + 1);
      if (generation.current !== mine) return;
      // A push between two pages moves a repository: none is listed twice.
      const known = new Set(list.repos.map((r) => r.id));
      const fresh = p.repos.filter((r) => !known.has(r.id));
      setList({ repos: [...list.repos, ...fresh], page: list.page + 1, hasNext: p.hasNext, truncated: p.truncated });
      focusRepo.current = fresh[0]?.id ?? null;
    } catch (err) {
      if (generation.current === mine) setError(err);
    } finally {
      if (generation.current === mine) setLoading(false);
    }
  }

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    if (isImeKey(e.nativeEvent) || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) return;
    const stops = [search.current, ...(box.current?.querySelectorAll<HTMLElement>("button[data-repo]") ?? [])];
    e.preventDefault();
    stops[moveIndex(stops.indexOf(document.activeElement as HTMLElement), e.key, stops.length)]?.focus();
  }

  const stale = query.trim() !== asked.q;
  const count = list?.repos.length ?? 0;
  const configure = <ManageOnGitHub href={account.manageUrl}>Configure the Infra Pilot app on GitHub</ManageOnGitHub>;
  return (
    <div onKeyDown={onKeyDown}>
      <div style={{ position: "relative", padding: `${space.md}px ${space.md}px ${space.sm}px`, color: color.textSubtle }}>
        <span aria-hidden="true" style={{ position: "absolute", left: 24, top: 22, display: "flex" }}><SearchIcon size={16} /></span>
        <Input ref={search} type="search" data-testid="github-search" aria-label="Search repositories" aria-describedby={statusId} placeholder="Search repositories" autoComplete="off" spellCheck={false} maxLength={200} value={query} onChange={(e) => setQuery(e.target.value)} style={{ paddingLeft: 36 }} />
      </div>
      <div id={statusId} role="status" className="sr-only">
        {error ? "" : loading || stale ? "Loading repositories…" : `${count} ${count === 1 ? "repository" : "repositories"}${list?.hasNext ? ", more can be loaded" : ""}`}
      </div>
      <div ref={box} aria-busy={loading} style={{ position: "relative", maxHeight: 340, overflowY: "auto", padding: `0 ${space.sm}px`, borderTop: `1px solid ${color.border}`, borderBottom: `1px solid ${color.border}` }}>
        {list === null && !error ? (
          <div style={{ padding: 12 }}>
            <SkeletonGroup label="Loading repositories…">
              <div style={{ display: "flex", flexDirection: "column", gap: 14 }}>{[1, 2, 3, 4, 5].map((n) => <Skeleton key={n} height={20} />)}</div>
            </SkeletonGroup>
          </div>
        ) : (
          <ul aria-label="Repositories" style={{ listStyle: "none", margin: 0, padding: `${space.sm}px 0`, opacity: loading && !stale && list?.page === 1 ? 0.6 : 1 }}>
            {list?.repos.map((r) => {
              const pushed = relativePushed(r.pushedAt, now);
              return (
                <li key={r.id}>
                  <button
                    type="button"
                    data-repo={r.id}
                    data-testid="github-repo"
                    className="cp-new-row"
                    onClick={() => onPick(r)}
                    style={{ width: "100%", minHeight: 40, padding: "6px 8px 6px 12px", border: 0, borderRadius: radius.lg, display: "flex", alignItems: "center", gap: space.sm, cursor: "pointer", textAlign: "left", color: color.text, fontFamily: font.sans, fontSize: fontSize.base }}
                  >
                    <span title={r.fullName} style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", fontWeight: weight.medium }}>{r.fullName}</span>
                    {r.private && <span title="Private" style={{ display: "flex", color: color.textMuted }}><LockIcon size={14} /><span className="sr-only">private</span></span>}
                    {r.archived && <Badge>Archived</Badge>}
                    {r.empty && <Badge>No commits</Badge>}
                    <span style={{ ...subtle, marginLeft: "auto", whiteSpace: "nowrap" }}>{pushed}</span>
                    <span style={{ color: color.textSubtle, display: "flex" }}><ChevronRightIcon size={15} /></span>
                  </button>
                </li>
              );
            })}
          </ul>
        )}
        {list && count === 0 && !error && (
          <p data-testid="github-no-repos" style={{ margin: 0, padding: "6px 12px 18px", fontSize: fontSize.md, color: color.textMuted, overflowWrap: "anywhere" }}>
            {asked.q ? `No repository of @${account.accountLogin} matches “${asked.q}”.` : `Infra Pilot can read no repository of @${account.accountLogin} yet.`}
          </p>
        )}
        {error !== null && (
          <div role="alert" data-testid="github-list-error" style={{ ...noticeStyle("error"), margin: `${space.sm}px 4px ${space.md}px` }}>
            <div>{humanizeApiError(error, { github_access_revoked: `Infra Pilot can no longer read @${account.accountLogin}'s repositories on GitHub. Check the app there, or connect the account again.` })}</div>
            <div style={{ marginTop: 10 }}><Button size="sm" onClick={() => (list ? void loadMore() : setAsked((a) => ({ ...a, attempt: a.attempt + 1 })))}>Retry</Button></div>
          </div>
        )}
        {list?.hasNext && !error && (
          <div style={{ padding: `0 4px ${space.md}px` }}>
            <Button size="sm" data-testid="github-more" loading={loading && !stale} onClick={() => void loadMore()} style={{ width: "100%" }}>{loading && !stale ? "Loading…" : "Load more"}</Button>
          </div>
        )}
        {list?.truncated && !list.hasNext && <p data-testid="github-truncated" style={{ ...helpStyle, margin: 0, padding: "0 12px 14px" }}>Only the first 1,000 repositories GitHub lists can be found here. For another one, limit the app to the repositories you need.</p>}
      </div>
      <p style={{ ...helpStyle, margin: 0, padding: `10px ${space.lg}px ${space.md}px` }}>Don't see a repository? {configure}</p>
    </div>
  );
}

// RepoForm is the second half: the branch, the auto-deploy choice and the
// parent's fields and buttons.
function RepoForm({ picked, onChange, children, submit, autoDeployDefault, onSubmit, busy, locked }: {
  picked: PickedRepo;
  onChange: () => void;
  children?: ReactNode;
  submit: (ready: boolean) => ReactNode;
  autoDeployDefault: boolean;
  onSubmit: (choice: RepoChoice) => void;
  busy: boolean;
  locked: boolean;
}) {
  const { repo, installationId } = picked;
  const [branches, setBranches] = useState<string[]>([]);
  const [info, setInfo] = useState<{ page: number; defaultBranch: string | null; hasNext: boolean; hidden: number; empty: boolean; truncated: boolean } | null>(null);
  const [branch, setBranch] = useState("");
  const [filter, setFilter] = useState("");
  const [autoDeploy, setAutoDeploy] = useState(autoDeployDefault);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(false);
  const live = useRef(0);
  const form = useRef<HTMLFormElement>(null);
  const id = useId();

  async function load(page: number) {
    const mine = ++live.current;
    setLoading(true);
    setError(null);
    try {
      const p = await listGitHubBranches(installationId, repo.id, page);
      if (live.current !== mine) return;
      setBranches((cur) => (page === 1 ? p.branches : [...cur, ...p.branches]));
      setInfo((cur) => ({ page, defaultBranch: p.defaultBranch, hasNext: p.hasNext, hidden: p.hiddenBranches + (page === 1 ? 0 : cur?.hidden ?? 0), empty: page === 1 ? p.empty : cur?.empty ?? false, truncated: p.truncated }));
      if (page === 1) setBranch((cur) => cur || (p.defaultBranch ?? ""));
    } catch (err) {
      if (live.current === mine) setError(err);
    } finally {
      if (live.current === mine) setLoading(false);
    }
  }
  useEffect(() => {
    const gen = live;
    void load(1);
    return () => {
      gen.current++;
    };
    // The form is mounted anew for another repository.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  // The row that was pressed is gone: the focus starts at the form.
  const ready = info !== null && !info.empty;
  const focused = useRef(false);
  useEffect(() => {
    if (focused.current) return;
    if (ready) focused.current = true;
    const active = document.activeElement;
    if (active === document.body || active === null || form.current?.contains(active)) form.current?.querySelector<HTMLElement>(ready ? "[data-branch]" : "button")?.focus();
  }, [ready]);

  function onFormSubmit(e: FormEvent) {
    e.preventDefault();
    if (branch && ready && !busy) onSubmit({ installationId, repoId: repo.id, branch, autoDeploy });
  }

  const choices = branchChoices(branches, info?.defaultBranch ?? null, filter, branch);
  const off = busy || locked;
  const notes = info && [
    info.defaultBranch === null && !branch && "The default branch has a name Infra Pilot cannot build. Choose another branch.",
    info.hidden > 0 && `${info.hidden} ${info.hidden === 1 ? "branch with a name" : "branches with names"} Infra Pilot cannot build ${info.hidden === 1 ? "is" : "are"} hidden.`,
    info.truncated && !info.hasNext && "Only the first 1,000 branches are listed.",
  ].filter((n): n is string => typeof n === "string");
  return (
    <form ref={form} onSubmit={onFormSubmit} style={{ padding: space.xl, display: "flex", flexDirection: "column", gap: space.lg }}>
      <div data-testid="github-picked" style={{ display: "flex", alignItems: "center", gap: 10, padding: "10px 12px", border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surfaceRaised }}>
        <GitHubMark size={18} />
        <span title={repo.fullName} style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", fontWeight: weight.medium }}>{repo.fullName}</span>
        {repo.private && <span title="Private" style={{ display: "flex", color: color.textMuted }}><LockIcon size={14} /><span className="sr-only">private</span></span>}
        {repo.archived && <Badge>Archived</Badge>}
        {!locked && <Button size="sm" variant="ghost" aria-label="Change repository" disabled={busy} onClick={onChange} style={{ marginLeft: "auto" }}>Change</Button>}
      </div>

      {info?.empty ? (
        <div role="alert" data-testid="github-repo-empty" style={noticeStyle("warning")}>
          <div>This repository has no commits yet. Push a first commit, then check again.</div>
          <div style={{ marginTop: 10 }}><Button size="sm" loading={loading} onClick={() => void load(1)}>Check again</Button></div>
        </div>
      ) : error !== null && info === null ? (
        <div role="alert" data-testid="github-branches-error" style={noticeStyle("error")}>
          <div>{humanizeApiError(error, { github_access_revoked: "Infra Pilot can no longer read this repository on GitHub. Check the app's access there." })}</div>
          <div style={{ marginTop: 10 }}><Button size="sm" onClick={() => void load(1)}>Retry</Button></div>
        </div>
      ) : (
        <div>
          <label style={labelStyle} htmlFor={`${id}-branch`}>Branch</label>
          {info === null ? (
            <SkeletonGroup label="Loading branches…"><Skeleton height={36} radius={radius.lg} /></SkeletonGroup>
          ) : (
            <>
              {(info.hasNext || branches.length > BRANCH_FILTER_FROM) && (
                <div style={{ marginBottom: 6 }}>
                  <Input type="search" data-testid="github-branch-filter" aria-label="Filter branches" placeholder="Filter branches" autoComplete="off" spellCheck={false} value={filter} disabled={off} onChange={(e) => setFilter(e.target.value)} onEnter={() => undefined} />
                </div>
              )}
              <Select id={`${id}-branch`} data-branch data-testid="github-branch" value={branch} disabled={off} aria-describedby={`${id}-branch-help`} onChange={(e) => setBranch(e.target.value)}>
                {!branch && <option value="" disabled>Choose a branch</option>}
                {choices.map((b) => <option key={b} value={b}>{b}{b === info.defaultBranch ? " (default)" : ""}</option>)}
              </Select>
              <div id={`${id}-branch-help`} style={helpStyle} data-testid="github-branch-notes">
                {notes?.map((n) => <div key={n}>{n}</div>)}
                <span role="status">{filter.trim() && `${choices.filter((b) => b.toLowerCase().includes(filter.trim().toLowerCase())).length} of the loaded branches match.`}</span>
              </div>
              {info.hasNext && !locked && (
                <button type="button" data-testid="github-more-branches" disabled={loading || busy} onClick={() => void load(info.page + 1)} style={{ ...linkButton, marginTop: 6, fontSize: fontSize.sm }}>{loading ? "Loading…" : "Load more branches"}</button>
              )}
              {error !== null && <div role="alert" style={{ ...helpStyle, color: color.dangerText }}>{humanizeApiError(error)}</div>}
            </>
          )}
        </div>
      )}
      {children}
      <AutoDeployCheckbox checked={autoDeploy} disabled={off} onChange={setAutoDeploy} help="Every push to this branch is deployed. A commit with [skip ci] in its message is not." />
      {submit(ready && branch !== "")}
    </form>
  );
}

export function AutoDeployCheckbox({ checked, disabled = false, onChange, help }: { checked: boolean; disabled?: boolean; onChange: (on: boolean) => void; help?: ReactNode }) {
  const id = useId();
  return (
    <div style={{ display: "flex", alignItems: "flex-start", gap: 10 }}>
      <input id={id} type="checkbox" data-testid="github-auto-deploy" checked={checked} disabled={disabled} aria-describedby={help ? `${id}-help` : undefined} onChange={(e) => onChange(e.target.checked)} style={{ width: 16, height: 16, margin: "3px 0 0", flexShrink: 0, accentColor: color.accent }} />
      <div style={{ minWidth: 0 }}>
        <label htmlFor={id} style={{ fontSize: fontSize.base, color: color.text }}>Auto-deploy on push</label>
        {help && <div id={`${id}-help`} style={{ ...helpStyle, marginTop: 2 }}>{help}</div>}
      </div>
    </div>
  );
}
