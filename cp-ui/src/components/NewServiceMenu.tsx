import { useEffect, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { createService, deployService, humanizeApiError } from "../lib/api";
import { ApiError } from "../lib/errors";
import { NAME_TOO_SHORT, nameTakenMessage, nameProblem as serviceNameProblem, reservedProblem, svcFallbackNote } from "../lib/serviceName";
import { serviceTypeLabel } from "../lib/serviceActions";
import { REPO_URL_GENERIC_MESSAGE, REPO_URL_HINT, repoUrlProblem } from "../lib/repoUrl";
import { IMAGE_HINT, defaultImageName, imageProblem } from "../lib/imageRef";
import { HELP_BRANCH, defaultServiceName } from "../lib/settings";
import { SECRET_INPUT_PROPS, buttonStyle, color, font, fontSize, inputStyle, labelStyle, noticeStyle, radius, space } from "../lib/theme";
import { useDialogFocus } from "../hooks/useDialogFocus";
import { DetectCard } from "./DetectCard";
import { HelpText } from "./HelpText";
import type { DetectResult } from "../lib/detect";

// The New menu (Plan 4 Task 12, Railway-like): GitHub repo, Docker image,
// Database, Empty service. A repo creates an app service and shows the detect
// card (Deploy from there); a database and a Docker image (P2-7) are created
// and deployed at once; an empty service (P2-7: an app without a repo yet)
// is created and opens its Settings, where the repository is entered.
// Styled with the design tokens (lib/theme.ts) and keyboard-trapped with
// useDialogFocus (UI polish next steps 1 and 4).

type Step = "menu" | "repo" | "image" | "database" | "empty" | "detect";
type Database = "postgres" | "mysql" | "redis" | "mongodb";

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
}

const DATABASES = (["postgres", "mysql", "redis", "mongodb"] as const satisfies readonly Database[]).map((id) => ({ id, label: serviceTypeLabel(id) }));

const TITLES: Record<Step, string | null> = {
  menu: null,
  repo: "GitHub repo",
  image: "Docker image",
  database: "Database",
  empty: "Empty service",
  detect: "Service created",
};

const field: CSSProperties = { ...inputStyle, fontSize: fontSize.md };
const monoField: CSSProperties = { ...field, fontFamily: font.mono };
const helpStyle: CSSProperties = { marginTop: 6, fontSize: fontSize.sm, color: color.textMuted, lineHeight: 1.5 };
const problemStyle: CSSProperties = { ...helpStyle, color: color.dangerText };
const iconButton: CSSProperties = { background: "none", border: "none", color: color.textMuted, cursor: "pointer", fontSize: fontSize.lg, padding: space.xs, borderRadius: radius.sm };

const icon = (d: ReactNode, dashed = false) => (
  <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" strokeDasharray={dashed ? "3 3" : undefined} aria-hidden="true">
    {d}
  </svg>
);
const GithubIcon = (
  <svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
    <path d="M12 0C5.37 0 0 5.37 0 12c0 5.31 3.435 9.795 8.205 11.385.6.105.825-.255.825-.57 0-.285-.015-1.23-.015-2.235-3.015.555-3.795-.735-4.035-1.41-.135-.345-.72-1.41-1.23-1.695-.42-.225-1.02-.78-.015-.795.945-.015 1.62.87 1.845 1.23 1.08 1.815 2.805 1.305 3.495.99.105-.78.42-1.305.765-1.605-2.67-.3-5.46-1.335-5.46-5.925 0-1.305.465-2.385 1.23-3.225-.12-.3-.54-1.53.12-3.18 0 0 1.005-.315 3.3 1.23.96-.27 1.98-.405 3-.405s2.04.135 3 .405c2.295-1.56 3.3-1.23 3.3-1.23.66 1.65.24 2.88.12 3.18.765.84 1.23 1.905 1.23 3.225 0 4.605-2.805 5.625-5.475 5.925.435.375.81 1.095.81 2.22 0 1.605-.015 2.895-.015 3.3 0 .315.225.69.825.57A12.02 12.02 0 0024 12c0-6.63-5.37-12-12-12z" />
  </svg>
);
const DbIcon = icon(
  <>
    <ellipse cx="12" cy="5" rx="9" ry="3" />
    <path d="M3 5V19A9 3 0 0 0 21 19V5" />
    <path d="M3 12A9 3 0 0 0 21 12" />
  </>
);
const BoxIcon = icon(<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z" />);
const EmptyIcon = icon(<rect x="3" y="3" width="18" height="18" rx="3" />, true);

function MenuItem({ icon, label, hint, onClick, testId }: { icon: ReactNode; label: string; hint: string; onClick: () => void; testId: string }) {
  return (
    <button
      type="button"
      data-testid={testId}
      onClick={onClick}
      style={{
        width: "100%",
        padding: `${space.md}px ${space.md}px`,
        marginBottom: 2,
        background: "transparent",
        border: "1px solid transparent",
        borderRadius: radius.md,
        display: "flex",
        alignItems: "center",
        gap: space.md,
        cursor: "pointer",
        textAlign: "left",
        color: color.text,
      }}
      onMouseEnter={(e) => {
        e.currentTarget.style.background = color.surfaceRaised;
        e.currentTarget.style.borderColor = color.border;
      }}
      onMouseLeave={(e) => {
        e.currentTarget.style.background = "transparent";
        e.currentTarget.style.borderColor = "transparent";
      }}
    >
      <span style={{ color: color.textMuted, display: "flex", width: 32, height: 32, alignItems: "center", justifyContent: "center", borderRadius: radius.md, background: color.surfaceRaised, border: `1px solid ${color.border}` }}>{icon}</span>
      <span style={{ flex: 1, display: "flex", flexDirection: "column", gap: 2 }}>
        <span style={{ fontSize: fontSize.md, fontWeight: 500 }}>{label}</span>
        <span style={{ fontSize: fontSize.sm, color: color.textSubtle }}>{hint}</span>
      </span>
      <span aria-hidden="true" style={{ color: color.textSubtle, fontSize: fontSize.base }}>›</span>
    </button>
  );
}

export function NewServiceMenu({ projectId, isOpen, onClose, onCreated, onOpenSettings, anchor }: NewServiceMenuProps) {
  const [step, setStep] = useState<Step>("menu");
  const [repoUrl, setRepoUrl] = useState("");
  const [branch, setBranch] = useState("main");
  const [image, setImage] = useState("");
  const [imageTouched, setImageTouched] = useState(false);
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [database, setDatabase] = useState<Database>("redis");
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
  const dialogRef = useRef<HTMLDivElement>(null);

  function reset() {
    setNameTouched(false);
    generation.current++;
    setStep("menu");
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
    if (isOpen && step !== "menu" && step !== "detect") setTimeout(() => firstInput.current?.focus(), 50);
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
    err instanceof ApiError && err.code === "name_taken" && typedName ? nameTakenMessage(typedName) : humanizeApiError(err);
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
  async function createThenDeploy(mine: number, body: () => Parameters<typeof createService>[0], what: string, serviceType: string) {
    let id = createdId;
    if (id === null) {
      const svc = await createService(body());
      id = svc.id;
      onCreated(id);
      if (generation.current !== mine) return;
      setCreatedId(id);
    }
    try {
      await deployService(id, serviceType);
    } catch (err) {
      if (generation.current !== mine) return;
      setError(`The ${what} was created, but starting its deployment failed: ${humanizeApiError(err)} Deploy retries only the deployment; or close this dialog and deploy it from the service panel.`);
      return;
    }
    if (generation.current === mine) close();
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
    setStep("menu");
  }

  const title = TITLES[step];
  const dbLabel = DATABASES.find((d) => d.id === database)?.label ?? database;

  const nameField = (id: string, placeholder: string, idle: string, first = false) => (
    <div style={{ marginBottom: space.xl }}>
      <label style={labelStyle} htmlFor={id}>Name</label>
      <input
        id={id}
        ref={first ? firstInput : undefined}
        data-testid={id}
        type="text"
        value={name}
        onChange={(e) => setName(e.target.value)}
        onBlur={() => setNameTouched(true)}
        placeholder={placeholder}
        aria-invalid={nameShown !== null}
        aria-describedby={`${id}-help`}
        disabled={busy || createdId !== null}
        style={field}
      />
      <div id={`${id}-help`} role={nameShown ? "alert" : undefined} style={nameShown ? problemStyle : helpStyle}>
        {nameShown ?? (nameNote ? <HelpText text={nameNote} /> : idle)}
      </div>
    </div>
  );

  const footer = (submitTestId: string, label: string, enabled: boolean) => (
    <div style={{ display: "flex", gap: space.md, justifyContent: "flex-end" }}>
      <button type="button" onClick={close} style={buttonStyle("secondary")}>
        Cancel
      </button>
      <button type="submit" data-testid={submitTestId} disabled={!enabled} style={buttonStyle("primary", !enabled)}>
        {label}
      </button>
    </div>
  );

  return (
    <div
      style={{ position: "fixed", inset: 0, display: "flex", alignItems: "flex-start", justifyContent: anchor ? "flex-end" : "center", paddingTop: anchor ? anchor.top : 100, paddingRight: anchor ? anchor.right : 0, zIndex: 1000, fontFamily: font.sans, background: anchor ? "rgba(0,0,0,0.25)" : "rgba(0,0,0,0.45)" }}
      onClick={close}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="new-service-title"
        data-testid="new-service-menu"
        onKeyDown={onKeyDown}
        style={{ background: color.surface, borderRadius: radius.xl, width: "100%", maxWidth: step === "detect" ? 520 : 440, maxHeight: anchor ? `calc(100vh - ${anchor.top + 16}px)` : "78vh", overflow: "auto", border: `1px solid ${color.border}`, boxShadow: "0 24px 48px rgba(0,0,0,0.5)" }}
        onClick={(e) => e.stopPropagation()}
      >
        <div style={{ padding: `${space.md}px ${space.lg}px`, borderBottom: `1px solid ${color.border}`, display: "flex", alignItems: "center", gap: space.sm }}>
          {title && step !== "detect" && (
            <button type="button" aria-label="Back" onClick={back} style={iconButton}>
              ←
            </button>
          )}
          <h2 id="new-service-title" style={{ margin: 0, fontSize: fontSize.base, fontWeight: 600, color: color.text, flex: 1 }}>{title ?? "New service"}</h2>
          <button type="button" aria-label="Close" onClick={close} style={iconButton}>
            ×
          </button>
        </div>

        {step === "menu" && (
          <div style={{ padding: space.sm }}>
            <MenuItem testId="new-repo" icon={GithubIcon} label="GitHub repo" hint="Build a public repository with its Dockerfile or auto-detect." onClick={() => setStep("repo")} />
            <MenuItem testId="new-image" icon={BoxIcon} label="Docker image" hint="Run a public image from Docker Hub, ghcr.io or another registry." onClick={() => setStep("image")} />
            <MenuItem testId="new-database" icon={DbIcon} label="Database" hint="PostgreSQL, MySQL, Redis or MongoDB, with a data volume." onClick={() => setStep("database")} />
            <MenuItem testId="new-empty" icon={EmptyIcon} label="Empty service" hint="Create it now, connect a repository later in Settings." onClick={() => setStep("empty")} />
          </div>
        )}

        {error && step !== "menu" && step !== "detect" && (
          <div role="alert" style={{ ...noticeStyle("error"), margin: `${space.lg}px ${space.xl}px 0` }}>
            {error}
          </div>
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
                style={field}
              />
              <div id="new-repo-url-help" role={repoProblem ? "alert" : undefined} style={repoProblem ? problemStyle : helpStyle}>
                {repoProblem ?? REPO_URL_HINT}
              </div>
            </div>
            <div style={{ marginBottom: space.lg }}>
              <label style={labelStyle} htmlFor="new-repo-branch">Branch</label>
              <input id="new-repo-branch" data-testid="repo-branch" type="text" value={branch} onChange={(e) => setBranch(e.target.value)} placeholder="main" disabled={busy} style={field} />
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
              <input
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
                aria-invalid={imageShown !== null}
                aria-describedby="new-image-ref-help"
                disabled={busy || createdId !== null}
                style={monoField}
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
                      padding: `${space.md}px ${space.md}px`,
                      borderRadius: radius.md,
                      textAlign: "left",
                      border: `1px solid ${selected ? color.accent : color.border}`,
                      background: selected ? color.accentSoft : color.surfaceRaised,
                      color: color.text,
                      cursor: "pointer",
                      fontSize: fontSize.md,
                    }}
                  >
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
              An empty service has no source yet. After it is created, its Settings open: enter a public repository URL there, save, then deploy.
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
              <button type="button" onClick={close} style={buttonStyle("secondary")}>
                {detectKind === "failed" || detectKind === "error" ? "Close" : "Deploy later"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
