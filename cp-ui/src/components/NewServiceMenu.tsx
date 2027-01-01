import { useEffect, useId, useRef, useState, type CSSProperties, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { createService, deployService, humanizeApiError, updateSettings } from "../lib/api";
import { ApiError } from "../lib/errors";
import { autoDeployOffFailed, githubCreateError } from "../lib/github";
import { NAME_TOO_SHORT, nameTakenMessage, nameProblem as serviceNameProblem, reservedProblem, svcFallbackNote } from "../lib/serviceName";
import { serviceTypeLabel } from "../lib/serviceActions";
import { REPO_URL_GENERIC_MESSAGE, REPO_URL_HINT, repoUrlProblem } from "../lib/repoUrl";
import { IMAGE_HINT, defaultImageName, imageProblem } from "../lib/imageRef";
import { HELP_BRANCH, defaultServiceName } from "../lib/settings";
import { moveIndex, rankCommands } from "../lib/commands";
import { isImeKey } from "../lib/ime";
import { SECRET_INPUT_PROPS, color, font, fontSize, helpStyle, inputStyle, labelStyle, noticeStyle, radius, shadow, space, weight, z } from "../lib/theme";
import { useDialogFocus } from "../hooks/useDialogFocus";
import { refreshGitHub, useGitHub } from "../hooks/useGitHub";
import type { LeaveGuard } from "./github/ConnectGitHub";
import { GitHubRepoPicker, type PickedRepo, type RepoChoice } from "./github/GitHubRepoPicker";
import { ChevronRightIcon, CloseIcon, DatabaseIcon, EmptyServiceIcon, GitHubMark, ImageIcon, LinkIcon, SearchIcon } from "./brand/icons";
import { TypeIcon } from "./TypeIcon";
import { Button } from "./ui/Button";
import { IconButton } from "./ui/IconButton";
import { Input } from "./ui/Input";
import { useToast } from "./ui/toast";
import { DetectCard } from "./DetectCard";
import { HelpText } from "./HelpText";
import type { DetectResult } from "../lib/detect";

// The New menu (Plan 4 Task 12, Railway-like): GitHub repository (Plan 5,
// only while the server has a GitHub App), Public Git URL, Docker image,
// Database, Empty service. A repository of a connected account is created and
// deployed at once; a public URL creates an app service and shows the detect
// card (Deploy from there); a database and a Docker image (P2-7) are created
// and deployed at once; an empty service (P2-7: an app without a repo yet)
// is created and opens its Settings, where the repository is entered.
// The search on top finds a source, or a database by its name.

type Step = "menu" | "github" | "repo" | "image" | "database" | "empty" | "detect";
type Database = "postgres" | "mysql" | "redis" | "mongodb";

// Where the menu opens (the command palette goes straight to a form).
export interface NewServiceStart {
  step: "github" | "repo" | "image" | "database" | "empty";
  database?: Database;
}

interface NewServiceMenuProps {
  projectId: string;
  isOpen: boolean;
  onClose: () => void;
  onCreated: (serviceId: string) => void;
  // result: the detect card's result, handed to the Settings tab (VER-OBS-2).
  onOpenSettings: (serviceId: string, result?: DetectResult) => void;
  // UI-2: viewport position under "+ Add" (top, distance from the right
  // edge); without it the menu is centred near the top.
  anchor?: { top: number; right: number };
  // Read once, when the component is mounted (give it a new key per opening).
  start?: NewServiceStart;
  // The page's unsaved-changes guard, for the links to GitHub.
  leave?: LeaveGuard;
}

const DATABASES = (["postgres", "mysql", "redis", "mongodb"] as const satisfies readonly Database[]).map((id) => ({ id, label: serviceTypeLabel(id) }));

const TITLES: Record<Step, string | null> = {
  menu: null,
  github: "GitHub repository",
  repo: "Public Git URL",
  image: "Docker image",
  database: "Database",
  empty: "Empty service",
  detect: "Service created",
};

const field: CSSProperties = { ...inputStyle, fontSize: fontSize.md };
const problemStyle: CSSProperties = { ...helpStyle, color: color.dangerText };

interface Row {
  testId: string;
  label: string;
  hint: string;
  keywords?: string[];
  searchOnly?: boolean;
  icon: ReactNode;
  start: NewServiceStart;
}

// The rows of the first step. A database has its own row once it is searched.
const ROWS: Row[] = [
  { testId: "new-github", label: "GitHub repository", hint: "Private too, deploys on push", keywords: ["repo", "git", "source", "app"], icon: <GitHubMark size={18} />, start: { step: "github" } },
  { testId: "new-repo", label: "Public Git URL", hint: "Dockerfile or auto-detect", keywords: ["repository", "github", "gitlab", "source", "app"], icon: <LinkIcon size={18} />, start: { step: "repo" } },
  { testId: "new-image", label: "Docker image", hint: "Docker Hub, ghcr.io, …", keywords: ["container", "registry", "ghcr"], icon: <ImageIcon size={18} />, start: { step: "image" } },
  { testId: "new-database", label: "Database", hint: "PostgreSQL, MySQL, Redis, MongoDB", keywords: ["sql", "storage"], icon: <DatabaseIcon size={18} />, start: { step: "database" } },
  { testId: "new-empty", label: "Empty service", hint: "Add a repository later", keywords: ["blank"], icon: <EmptyServiceIcon size={18} />, start: { step: "empty" } },
  ...DATABASES.map((d): Row => ({ testId: `new-db-${d.id}`, label: d.label, hint: "Database", keywords: [d.id, "sql", "database"].filter((k) => k !== "sql" || d.id === "postgres" || d.id === "mysql"), searchOnly: true, icon: <TypeIcon type={d.id} size={20} />, start: { step: "database", database: d.id } })),
];

// SourceList is the first step: a search field over the rows. ArrowDown goes
// from the field to the rows, ArrowUp back; Enter in the field opens the first
// match.
function SourceList({ onPick, inputRef, github }: { github: boolean; onPick: (start: NewServiceStart) => void; inputRef: React.RefObject<HTMLInputElement | null> }) {
  const [query, setQuery] = useState("");
  const list = useRef<HTMLDivElement>(null);
  const statusId = useId();
  const rows = rankCommands(github ? ROWS : ROWS.filter((r) => r.testId !== "new-github"), query);
  const searching = query.trim() !== "";

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    if (isImeKey(e.nativeEvent) || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) return;
    const stops = [inputRef.current, ...(list.current?.querySelectorAll<HTMLElement>("button") ?? [])];
    e.preventDefault();
    stops[moveIndex(stops.indexOf(document.activeElement as HTMLElement), e.key, stops.length)]?.focus();
  }

  return (
    <div onKeyDown={onKeyDown}>
      <div style={{ position: "relative", padding: `${space.md}px ${space.md}px ${space.xs}px`, color: color.textSubtle }}>
        <span aria-hidden="true" style={{ position: "absolute", left: 24, top: 22, display: "flex" }}><SearchIcon size={16} /></span>
        <Input
          ref={inputRef}
          data-autofocus
          data-testid="new-search"
          type="text"
          aria-label="What do you need?"
          aria-describedby={statusId}
          placeholder="What do you need?"
          autoComplete="off"
          spellCheck={false}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onEnter={() => searching && rows[0] && onPick(rows[0].start)}
          style={{ paddingLeft: 36 }}
        />
      </div>
      <div ref={list} style={{ padding: space.sm }}>
        {rows.map((r, i) => (
          <button
            key={r.testId}
            type="button"
            data-testid={r.testId}
            className="cp-new-row"
            data-active={(searching && i === 0) || undefined}
            onClick={() => onPick(r.start)}
            style={{ width: "100%", height: 40, padding: "0 8px 0 12px", border: 0, borderRadius: radius.lg, display: "flex", alignItems: "center", gap: space.md, cursor: "pointer", textAlign: "left", color: color.text, fontFamily: font.sans }}
          >
            <span aria-hidden="true" style={{ width: 20, display: "grid", placeItems: "center", flexShrink: 0, color: color.textMuted }}>{r.icon}</span>
            <span style={{ fontSize: fontSize.base, fontWeight: weight.medium, whiteSpace: "nowrap" }}>{r.label}</span>
            <span style={{ flex: 1, minWidth: 0, textAlign: "right", fontSize: fontSize.sm, color: color.textSubtle, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{r.hint}</span>
            <span style={{ color: color.textSubtle, display: "flex" }}><ChevronRightIcon size={15} /></span>
          </button>
        ))}
        <div id={statusId} role="status" style={rows.length === 0 ? { padding: "14px 12px 18px", fontSize: fontSize.md, color: color.textMuted, overflowWrap: "anywhere" } : undefined}>
          {rows.length === 0 && `Nothing found for “${query.trim()}”. Try “repo”, “image” or “postgres”.`}
        </div>
      </div>
    </div>
  );
}

export function NewServiceMenu({ projectId, isOpen, onClose, onCreated, onOpenSettings, anchor, start, leave }: NewServiceMenuProps) {
  const [step, setStep] = useState<Step>(start?.step ?? "menu");
  const github = useGitHub();
  const toast = useToast();
  const [picked, setPicked] = useState<PickedRepo | null>(null);
  const [repoUrl, setRepoUrl] = useState("");
  const [branch, setBranch] = useState("main");
  const [image, setImage] = useState("");
  const [imageTouched, setImageTouched] = useState(false);
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [database, setDatabase] = useState<Database>(start?.database ?? "redis");
  const [repoTouched, setRepoTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Set once POST /services succeeded: a retry then only repeats the deploy
  // (databases, images) and never creates a second service.
  const [createdId, setCreatedId] = useState<string | null>(null);
  // The detect card's state: its footer says "Close" after a failure (PROD-4).
  const [detectKind, setDetectKind] = useState<string>("idle");
  const [detectResult, setDetectResult] = useState<DetectResult | null>(null);
  // Bumped on reset/close: a request started before must not write into the
  // next use of the dialog.
  const generation = useRef(0);
  const firstInput = useRef<HTMLInputElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);

  function reset() {
    setNameTouched(false);
    generation.current++;
    setStep("menu");
    setPicked(null);
    setRepoUrl("");
    setBranch("main");
    setImage("");
    setImageTouched(false);
    setName("");
    setDatabase("redis");
    setRepoTouched(false);
    setBusy(false);
    setError(null);
    setCreatedId(null);
    setDetectKind("idle");
    setDetectResult(null);
  }

  function close() {
    reset();
    onClose();
  }

  // Escape closes, Tab stays inside, focus returns to "+ Add" (next step 4).
  const onKeyDown = useDialogFocus(dialogRef, isOpen, close);

  useEffect(() => {
    if (isOpen) refreshGitHub();
  }, [isOpen]);

  useEffect(() => {
    // The GitHub step places the focus itself.
    if (!isOpen || step === "detect" || step === "github") return;
    const t = setTimeout(() => (step === "menu" ? searchInput : firstInput).current?.focus(), 50);
    return () => clearTimeout(t);
  }, [isOpen, step]);

  if (!isOpen) return null;

  const repoCheck = repoUrlProblem(repoUrl);
  const repoProblem = repoCheck !== null && (repoTouched || repoCheck !== REPO_URL_GENERIC_MESSAGE) ? repoCheck : null;
  const imageCheck = imageProblem(image);
  const imageShown = imageCheck !== null && imageTouched ? imageCheck : null;
  const typedName = name.trim();
  // PROD-6: one wording for the name rule (lib/serviceName), as in Settings.
  const nameCheck = typedName !== "" ? serviceNameProblem(name) ?? reservedProblem(name) : null;
  // PROD-R1-2: the too-short message waits for blur or submit (as in Settings).
  const nameShown = nameCheck !== null && (nameTouched || nameCheck !== NAME_TOO_SHORT) ? nameCheck : null;
  const nameNote = typedName !== "" && nameCheck === null ? svcFallbackNote(name) : null;
  // createError: a 409 for a typed name names the private domain (ruling 4).
  const createError = (err: unknown) =>
    err instanceof ApiError && err.code === "name_taken" && typedName ? nameTakenMessage(typedName) : githubCreateError(err) ?? humanizeApiError(err, { github_access_revoked: "Infra Pilot can no longer read this repository on GitHub. Check the app's access there, or choose another repository." });
  const derivedRepo = repoUrl.trim() && repoCheck === null ? defaultServiceName(repoUrl) : null;
  const derivedImage = image.trim() && imageCheck === null ? defaultImageName(image) : null;
  const withName = typedName ? { name: typedName } : {};

  // run wraps a submit: one request generation, busy and error handling.
  async function run(fn: (mine: number) => Promise<void>) {
    const mine = generation.current;
    setBusy(true);
    setError(null);
    try {
      await fn(mine);
    } catch (err) {
      if (generation.current === mine) setError(createError(err));
    } finally {
      if (generation.current === mine) setBusy(false);
    }
  }

  // createThenDeploy: databases and images are deployed right away; a failed
  // deploy keeps the created service and lets Deploy retry only the deploy.
  // autoDeployOff: the service is created with auto-deploy on; turning it off
  // comes first, also when the menu was closed meanwhile.
  async function createThenDeploy(mine: number, body: () => Parameters<typeof createService>[0], what: string, serviceType: string, autoDeployOff = false) {
    let id = createdId;
    if (id === null) {
      const svc = await createService(body());
      id = svc.id;
      onCreated(id);
      if (generation.current === mine) setCreatedId(id);
      if (autoDeployOff && !(await turnAutoDeployOff(mine, id))) return;
      if (generation.current !== mine) return;
      // The account was disconnected while the service was created.
      if (svc.github && !svc.github.connected) {
        setError("The service was created, but its GitHub account was disconnected meanwhile. Close this dialog and reconnect it in the service's Settings > Source.");
        return;
      }
    } else if (autoDeployOff && !(await turnAutoDeployOff(mine, id))) return;
    if (generation.current !== mine) return;
    try {
      await deployService(id, serviceType);
    } catch (err) {
      if (generation.current !== mine) return;
      setError(`The ${what} was created, but starting its deployment failed: ${humanizeApiError(err)} Deploy retries only the deployment; or close this dialog and deploy it from the service panel.`);
      return;
    }
    if (generation.current === mine) close();
  }

  // turnAutoDeployOff is true when the server has stored it. A failure is
  // said in the menu, or in a toast when the menu is closed.
  async function turnAutoDeployOff(mine: number, id: string): Promise<boolean> {
    try {
      await updateSettings(id, { autoDeploy: false });
      return true;
    } catch (err) {
      const open = generation.current === mine;
      const text = autoDeployOffFailed(err, humanizeApiError(err), open);
      if (open) setError(text);
      else toast({ tone: "danger", title: "Auto-deploy is not turned off", detail: text, durationMs: 60_000 });
      return false;
    }
  }

  // A repository of a connected account: auto-deploy starts on with the
  // service, so an unticked box turns it off before the first deploy.
  function submitGithub(c: RepoChoice) {
    setNameTouched(true);
    if (nameCheck) return;
    const { installationId, repoId, branch } = c;
    void run((mine) =>
      createThenDeploy(mine, () => ({ projectId, github: { installationId, repoId, branch }, ...withName }), "service", "app", !c.autoDeploy));
  }

  function submitRepo(e: FormEvent) {
    e.preventDefault();
    if (repoUrlProblem(repoUrl) !== null || !repoUrl.trim()) {
      setRepoTouched(true);
      return;
    }
    setNameTouched(true);
    if (nameCheck) return;
    void run(async (mine) => {
      const svc = await createService({ projectId, repoUrl: repoUrl.trim(), branch: branch.trim() || "main", ...withName });
      onCreated(svc.id);
      if (generation.current !== mine) return;
      setCreatedId(svc.id);
      setStep("detect");
    });
  }

  function submitImage(e: FormEvent) {
    e.preventDefault();
    setImageTouched(true);
    setNameTouched(true);
    if (!image.trim() || imageCheck !== null || nameCheck) return;
    void run((mine) => createThenDeploy(mine, () => ({ projectId, image: image.trim(), ...withName }), "service", "image"));
  }

  function submitDatabase(e: FormEvent) {
    e.preventDefault();
    setNameTouched(true);
    if (nameCheck) return;
    void run((mine) => createThenDeploy(mine, () => ({ projectId, database, ...withName }), "database", database));
  }

  function submitEmpty(e: FormEvent) {
    e.preventDefault();
    setNameTouched(true);
    if (nameCheck) return;
    void run(async (mine) => {
      const svc = await createService({ projectId, ...withName });
      onCreated(svc.id);
      if (generation.current !== mine) return;
      close();
      onOpenSettings(svc.id);
    });
  }

  function back() {
    if (createdId !== null) {
      close();
      return;
    }
    setError(null);
    if (step === "github" && picked) {
      setPicked(null);
      return;
    }
    setStep("menu");
  }

  const title = TITLES[step];
  const dbLabel = DATABASES.find((d) => d.id === database)?.label ?? database;

  const nameField = (id: string, placeholder: string, idle: string, first = false) => (
    <div style={{ marginBottom: space.xl }}>
      <label style={labelStyle} htmlFor={id}>Name</label>
      <Input
        id={id}
        ref={first ? firstInput : undefined}
        data-testid={id}
        type="text"
        value={name}
        onChange={(e) => setName(e.target.value)}
        onBlur={() => setNameTouched(true)}
        placeholder={placeholder}
        invalid={nameShown !== null}
        aria-describedby={`${id}-help`}
        disabled={busy || createdId !== null}
      />
      <div id={`${id}-help`} role={nameShown ? "alert" : undefined} style={nameShown ? problemStyle : helpStyle}>
        {nameShown ?? (nameNote ? <HelpText text={nameNote} /> : idle)}
      </div>
    </div>
  );

  const footer = (submitTestId: string, label: string, enabled: boolean) => (
    <div style={{ display: "flex", gap: space.sm, justifyContent: "flex-end" }}>
      <Button onClick={close}>{createdId === null ? "Cancel" : "Close"}</Button>
      <Button type="submit" variant="primary" data-testid={submitTestId} disabled={!enabled} loading={busy}>{label}</Button>
    </div>
  );

  return (
    <div
      style={{ position: "fixed", inset: 0, display: "flex", alignItems: "flex-start", justifyContent: anchor ? "flex-end" : "center", paddingTop: anchor ? anchor.top : 100, paddingRight: anchor ? anchor.right : 0, zIndex: z.dialog, fontFamily: font.sans, color: color.text, background: anchor ? "transparent" : color.scrim }}
      onClick={close}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="new-service-title"
        data-testid="new-service-menu"
        className="cp-rise"
        onKeyDown={onKeyDown}
        style={{ position: "relative", background: color.surface, borderRadius: radius.xl, width: "100%", maxWidth: step === "detect" || step === "github" ? 520 : 440, maxHeight: anchor ? `calc(100vh - ${anchor.top + 16}px)` : "78vh", overflow: "auto", border: `1px solid ${color.borderStrong}`, boxShadow: anchor ? shadow.menu : shadow.dialog }}
        onClick={(e) => e.stopPropagation()}
      >
        <div style={{ padding: title && step !== "detect" ? "10px 10px 10px 8px" : "10px 10px 10px 20px", borderBottom: `1px solid ${color.border}`, display: "flex", alignItems: "center", gap: space.sm }}>
          {title && step !== "detect" && (
            <IconButton label="Back" tooltipSide="bottom" icon={<span style={{ display: "flex", transform: "rotate(180deg)" }}><ChevronRightIcon size={16} /></span>} onClick={back} />
          )}
          <h2 id="new-service-title" style={{ margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.4, flex: 1 }}>{title ?? "New service"}</h2>
          <IconButton label="Close" tooltipSide="bottom" icon={<CloseIcon size={16} />} onClick={close} />
        </div>

        {step === "menu" && (
          <SourceList
            // Without an answer the row stays and its step offers Retry.
            github={github.configured || github.failed}
            inputRef={searchInput}
            onPick={(to) => {
              if (to.database) setDatabase(to.database);
              setStep(to.step);
            }}
          />
        )}

        {error && step !== "menu" && step !== "detect" && (
          <div role="alert" style={{ ...noticeStyle("error"), margin: `${space.lg}px ${space.xl}px 0` }}>
            {error}
          </div>
        )}

        {step === "github" && (
          <GitHubRepoPicker
            picked={picked}
            onPick={(p) => {
              setPicked(p);
              setError(null);
            }}
            leave={leave}
            autoDeployDefault
            busy={busy}
            locked={createdId !== null}
            onSubmit={submitGithub}
            submit={(ready) => footer("github-create", busy ? (createdId ? "Deploying…" : "Creating…") : "Deploy", ready && !busy && nameCheck === null)}
          >
            <div style={{ marginBottom: -space.xl }}>{nameField("github-name", picked ? defaultServiceName(picked.repo.fullName) : "", "Optional. Empty uses the repository name.")}</div>
          </GitHubRepoPicker>
        )}

        {step === "repo" && (
          <form onSubmit={submitRepo} style={{ padding: space.xl }}>
            <div style={{ marginBottom: space.lg }}>
              <label style={labelStyle} htmlFor="new-repo-url">Repository URL *</label>
              <input
                id="new-repo-url"
                ref={firstInput}
                data-testid="repo-url"
                type="text"
                {...SECRET_INPUT_PROPS}
                value={repoUrl}
                onChange={(e) => setRepoUrl(e.target.value)}
                onBlur={() => setRepoTouched(true)}
                placeholder="https://github.com/user/repo"
                aria-invalid={repoProblem !== null}
                aria-describedby="new-repo-url-help"
                disabled={busy}
                // An input method's Enter picks a word; it must not submit.
                onKeyDown={(e) => e.key === "Enter" && isImeKey(e.nativeEvent) && e.preventDefault()}
                className="cp-input"
                style={{ ...field, border: `1px solid ${repoProblem ? color.danger : color.borderInput}` }}
              />
              <div id="new-repo-url-help" role={repoProblem ? "alert" : undefined} style={repoProblem ? problemStyle : helpStyle}>
                {repoProblem ?? REPO_URL_HINT}
              </div>
            </div>
            <div style={{ marginBottom: space.lg }}>
              <label style={labelStyle} htmlFor="new-repo-branch">Branch</label>
              <Input id="new-repo-branch" data-testid="repo-branch" type="text" value={branch} onChange={(e) => setBranch(e.target.value)} placeholder="main" disabled={busy} />
              <div style={helpStyle}>{HELP_BRANCH}</div>
            </div>
            {nameField("repo-name", derivedRepo ?? "Taken from the repository", "Optional. Empty uses the repository name.")}
            {footer("repo-create", busy ? "Creating…" : "Create", !busy && repoUrl.trim() !== "" && repoCheck === null && nameCheck === null)}
          </form>
        )}

        {step === "image" && (
          <form onSubmit={submitImage} style={{ padding: space.xl }}>
            <div style={{ marginBottom: space.lg }}>
              <label style={labelStyle} htmlFor="new-image-ref">Image *</label>
              <Input
                mono
                id="new-image-ref"
                ref={firstInput}
                data-testid="image-ref"
                type="text"
                value={image}
                onChange={(e) => setImage(e.target.value)}
                onBlur={() => setImageTouched(true)}
                placeholder="nginx:alpine"
                spellCheck={false}
                autoCapitalize="off"
                invalid={imageShown !== null}
                aria-describedby="new-image-ref-help"
                disabled={busy || createdId !== null}
              />
              <div id="new-image-ref-help" role={imageShown ? "alert" : undefined} style={imageShown ? problemStyle : helpStyle}>
                {imageShown ?? IMAGE_HINT}
              </div>
            </div>
            {nameField("image-name", derivedImage ?? "Taken from the image", "Optional. Empty uses the image name.")}
            <div style={{ ...helpStyle, marginTop: -space.md, marginBottom: space.xl }}>
              The app gets a <code style={{ fontFamily: font.mono }}>PORT</code> variable (8080); if the image listens on another port, Infra Pilot finds it, or set Target port in Settings.
            </div>
            {footer(
              "image-create",
              busy ? (createdId ? "Deploying…" : "Creating…") : createdId ? "Deploy" : "Create and deploy",
              !busy && image.trim() !== "" && imageCheck === null && nameCheck === null
            )}
          </form>
        )}

        {step === "database" && (
          <form onSubmit={submitDatabase} style={{ padding: space.xl }}>
            <div role="radiogroup" aria-label="Database" style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: space.sm, marginBottom: space.lg }}>
              {DATABASES.map((d) => {
                const selected = database === d.id;
                return (
                  <button
                    key={d.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    data-testid={`db-${d.id}`}
                    disabled={createdId !== null || busy}
                    onClick={() => setDatabase(d.id)}
                    style={{
                      display: "flex",
                      alignItems: "center",
                      gap: 10,
                      height: 44,
                      padding: "0 12px",
                      borderRadius: radius.lg,
                      textAlign: "left",
                      border: `1px solid ${selected ? color.accent : color.borderStrong}`,
                      background: selected ? color.accentSoft : color.surfaceRaised,
                      color: color.text,
                      cursor: "pointer",
                      fontSize: fontSize.md,
                      fontWeight: weight.medium,
                      fontFamily: font.sans,
                    }}
                  >
                    <span aria-hidden="true" style={{ display: "flex" }}><TypeIcon type={d.id} size={22} /></span>
                    {d.label}
                  </button>
                );
              })}
            </div>
            {nameField("db-name", database, "Optional.", true)}
            {footer("db-create", busy ? (createdId ? "Deploying…" : "Creating…") : createdId ? "Deploy" : `Create ${dbLabel}`, !busy && nameCheck === null)}
          </form>
        )}

        {step === "empty" && (
          <form onSubmit={submitEmpty} style={{ padding: space.xl }}>
            <p style={{ ...helpStyle, marginTop: 0, marginBottom: space.lg }}>
              An empty service has no source yet. After it is created, its Settings open: {github.configured ? "choose a GitHub repository or enter a public repository URL there" : "enter a public repository URL there, save"}, then deploy.
            </p>
            {nameField("empty-name", "app", "Optional. Empty names it app.", true)}
            {footer("empty-create", busy ? "Creating…" : "Create", !busy && nameCheck === null)}
          </form>
        )}

        {step === "detect" && createdId && (
          <div style={{ padding: space.xl, display: "flex", flexDirection: "column", gap: space.md }}>
            <div style={{ fontSize: fontSize.md, color: color.textMuted }}>Infra Pilot reads the repository to see how it will build it. Deploy when you are ready.</div>
            <DetectCard
              serviceId={createdId}
              autoStart
              onStateChange={setDetectKind}
              onResult={setDetectResult}
              onDeploy={async () => {
                await deployService(createdId, "app");
                close();
              }}
              onOpenSettings={() => {
                const id = createdId;
                const result = detectResult ?? undefined;
                close();
                onOpenSettings(id, result);
              }}
            />
            <div style={{ display: "flex", justifyContent: "flex-end" }}>
              <Button onClick={close}>{detectKind === "failed" || detectKind === "error" ? "Close" : "Deploy later"}</Button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
