import { useEffect, useRef, useState } from "react";
import { createService, deployService, humanizeApiError } from "../lib/api";
import { ApiError } from "../lib/errors";
import { NAME_TOO_SHORT, nameTakenMessage, nameProblem as serviceNameProblem, reservedProblem, svcFallbackNote } from "../lib/serviceName";
import { REPO_URL_GENERIC_MESSAGE, REPO_URL_HINT, repoUrlProblem } from "../lib/repoUrl";
import { HELP_BRANCH, defaultServiceName } from "../lib/settings";
import { DetectCard } from "./DetectCard";
import { HelpText } from "./HelpText";
import type { DetectResult } from "../lib/detect";

// The New menu (Plan 4 Task 12, Railway-like): GitHub repo, Docker image,
// Database, Empty service. A repo creates an app service and shows the detect
// card (Deploy from there); a database is created and deployed at once.
// Docker image waits for the API (P2-7) and an empty service needs a
// repo-less create (backlog): shown as "Coming soon". PostgreSQL and MySQL
// are available since P2-4.

type Step = "menu" | "repo" | "database" | "detect";
type Database = "postgres" | "mysql" | "redis" | "mongodb";

interface NewServiceMenuProps {
  projectId: string;
  isOpen: boolean;
  onClose: () => void;
  onCreated: (serviceId: string) => void;
  // result: the detect card's result, handed to the Settings tab (VER-OBS-2).
  onOpenSettings: (serviceId: string, result?: DetectResult) => void;
}

const DATABASES: { id: Database; label: string; available: boolean }[] = [
  { id: "postgres", label: "PostgreSQL", available: true },
  { id: "mysql", label: "MySQL", available: true },
  { id: "redis", label: "Redis", available: true },
  { id: "mongodb", label: "MongoDB", available: true },
];

const inputStyle: React.CSSProperties = {
  width: "100%",
  padding: "10px 14px",
  borderRadius: 8,
  border: "1px solid rgba(255,255,255,0.1)",
  fontSize: 13,
  boxSizing: "border-box",
  background: "rgba(255,255,255,0.05)",
  color: "#fff",
  outline: "none",
};

const labelStyle: React.CSSProperties = { display: "block", fontSize: 12, fontWeight: 500, marginBottom: 6, color: "#e5e7eb" };
const helpStyle: React.CSSProperties = { marginTop: 6, fontSize: 12, color: "#9ca3af" };

const GithubIcon = (
  <svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
    <path d="M12 0C5.37 0 0 5.37 0 12c0 5.31 3.435 9.795 8.205 11.385.6.105.825-.255.825-.57 0-.285-.015-1.23-.015-2.235-3.015.555-3.795-.735-4.035-1.41-.135-.345-.72-1.41-1.23-1.695-.42-.225-1.02-.78-.015-.795.945-.015 1.62.87 1.845 1.23 1.08 1.815 2.805 1.305 3.495.99.105-.78.42-1.305.765-1.605-2.67-.3-5.46-1.335-5.46-5.925 0-1.305.465-2.385 1.23-3.225-.12-.3-.54-1.53.12-3.18 0 0 1.005-.315 3.3 1.23.96-.27 1.98-.405 3-.405s2.04.135 3 .405c2.295-1.56 3.3-1.23 3.3-1.23.66 1.65.24 2.88.12 3.18.765.84 1.23 1.905 1.23 3.225 0 4.605-2.805 5.625-5.475 5.925.435.375.81 1.095.81 2.22 0 1.605-.015 2.895-.015 3.3 0 .315.225.69.825.57A12.02 12.02 0 0024 12c0-6.63-5.37-12-12-12z" />
  </svg>
);
const DbIcon = (
  <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <ellipse cx="12" cy="5" rx="9" ry="3" />
    <path d="M3 5V19A9 3 0 0 0 21 19V5" />
    <path d="M3 12A9 3 0 0 0 21 12" />
  </svg>
);
const BoxIcon = (
  <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z" />
  </svg>
);
const EmptyIcon = (
  <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeDasharray="3 3" aria-hidden="true">
    <rect x="3" y="3" width="18" height="18" rx="3" />
  </svg>
);

function MenuItem({ icon, label, onClick, soon, testId }: { icon: React.ReactNode; label: string; onClick?: () => void; soon?: boolean; testId?: string }) {
  return (
    <button
      type="button"
      data-testid={testId}
      disabled={soon}
      onClick={onClick}
      style={{
        width: "100%",
        padding: "10px 12px",
        marginBottom: 2,
        background: "transparent",
        border: "none",
        borderRadius: 6,
        display: "flex",
        alignItems: "center",
        gap: 12,
        cursor: soon ? "not-allowed" : "pointer",
        textAlign: "left",
        opacity: soon ? 0.5 : 1,
      }}
      onMouseEnter={(e) => {
        if (!soon) e.currentTarget.style.background = "rgba(255,255,255,0.05)";
      }}
      onMouseLeave={(e) => {
        e.currentTarget.style.background = "transparent";
      }}
    >
      <span style={{ color: "#9ca3af", display: "flex" }}>{icon}</span>
      <span style={{ flex: 1, color: "#e5e7eb", fontSize: 13 }}>{label}</span>
      <span style={{ color: "#6b7280", fontSize: soon ? 11 : 14 }}>{soon ? "Coming soon" : "›"}</span>
    </button>
  );
}

export function NewServiceMenu({ projectId, isOpen, onClose, onCreated, onOpenSettings }: NewServiceMenuProps) {
  const [step, setStep] = useState<Step>("menu");
  const [repoUrl, setRepoUrl] = useState("");
  const [branch, setBranch] = useState("main");
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [database, setDatabase] = useState<Database>("redis");
  const [repoTouched, setRepoTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Set once POST /services succeeded: a retry then only repeats the deploy
  // (databases) and never creates a second service.
  const [createdId, setCreatedId] = useState<string | null>(null);
  // The detect card's state: its footer says "Close" after a failure (PROD-4).
  const [detectKind, setDetectKind] = useState<string>("idle");
  const [detectResult, setDetectResult] = useState<DetectResult | null>(null);
  // Bumped on reset/close: a request started before must not write into the
  // next use of the dialog.
  const generation = useRef(0);
  const firstInput = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (isOpen && (step === "repo" || step === "database")) setTimeout(() => firstInput.current?.focus(), 50);
  }, [isOpen, step]);

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape" && isOpen) close();
    }
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  });

  if (!isOpen) return null;

  function reset() {
    setNameTouched(false);
    generation.current++;
    setStep("menu");
    setRepoUrl("");
    setBranch("main");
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

  const repoCheck = repoUrlProblem(repoUrl);
  const repoProblem = repoCheck !== null && (repoTouched || repoCheck !== REPO_URL_GENERIC_MESSAGE) ? repoCheck : null;
  const typedName = name.trim();
  // PROD-6: one wording for the name rule (lib/serviceName), as in Settings.
  const nameCheck = typedName !== "" ? serviceNameProblem(name) ?? reservedProblem(name) : null;
  // PROD-R1-2: the too-short message waits for blur or submit (as in Settings).
  const nameProblem = nameCheck !== null && (nameTouched || nameCheck !== NAME_TOO_SHORT) ? nameCheck : null;
  const nameNote = typedName !== "" && nameCheck === null ? svcFallbackNote(name) : null;
  // createError: a 409 for a typed name names the private domain (ruling 4).
  const createError = (err: unknown) =>
    err instanceof ApiError && err.code === "name_taken" && typedName ? nameTakenMessage(typedName) : humanizeApiError(err);
  const derived = repoUrl.trim() && repoCheck === null ? defaultServiceName(repoUrl) : null;

  async function createRepo(e: React.FormEvent) {
    e.preventDefault();
    if (repoUrlProblem(repoUrl) !== null || !repoUrl.trim()) {
      setRepoTouched(true);
      return;
    }
    setNameTouched(true);
    if (nameCheck) return;
    const mine = generation.current;
    setBusy(true);
    setError(null);
    try {
      const svc = await createService({
        projectId,
        repoUrl: repoUrl.trim(),
        branch: branch.trim() || "main",
        ...(typedName ? { name: typedName } : {}),
      });
      onCreated(svc.id);
      if (generation.current !== mine) return;
      setCreatedId(svc.id);
      setStep("detect");
    } catch (err) {
      if (generation.current === mine) setError(createError(err));
    } finally {
      if (generation.current === mine) setBusy(false);
    }
  }

  async function createDatabase(e: React.FormEvent) {
    e.preventDefault();
    setNameTouched(true);
    if (nameCheck) return;
    const mine = generation.current;
    setBusy(true);
    setError(null);
    try {
      let id = createdId;
      if (id === null) {
        const svc = await createService({ projectId, database, ...(typedName ? { name: typedName } : {}) });
        id = svc.id;
        onCreated(id);
        if (generation.current !== mine) return;
        setCreatedId(id);
      }
      try {
        await deployService(id);
      } catch (err) {
        if (generation.current !== mine) return;
        setError(`The database was created, but starting its deployment failed: ${humanizeApiError(err)} Deploy retries only the deployment; or close this dialog and deploy it from the service panel.`);
        return;
      }
      if (generation.current === mine) close();
    } catch (err) {
      if (generation.current === mine) setError(createError(err));
    } finally {
      if (generation.current === mine) setBusy(false);
    }
  }

  function back() {
    if (createdId !== null) {
      close();
      return;
    }
    setError(null);
    setStep("menu");
  }

  const title = step === "repo" ? "GitHub repo" : step === "database" ? "Database" : step === "detect" ? "Service created" : null;
  const dbLabel = DATABASES.find((d) => d.id === database)?.label ?? database;

  const submitStyle = (enabled: boolean): React.CSSProperties => ({
    padding: "10px 20px",
    borderRadius: 8,
    border: "none",
    background: "linear-gradient(135deg, #8b5cf6, #7c3aed)",
    color: "#fff",
    cursor: enabled ? "pointer" : "not-allowed",
    opacity: enabled ? 1 : 0.6,
    fontSize: 14,
    fontWeight: 500,
  });

  return (
    <div
      style={{ position: "fixed", inset: 0, display: "flex", alignItems: "flex-start", justifyContent: "center", paddingTop: 100, zIndex: 1000, fontFamily: 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif' }}
      onClick={close}
    >
      <div
        role="dialog"
        aria-label="New service"
        data-testid="new-service-menu"
        style={{ background: "#1a1a2e", borderRadius: 12, width: "100%", maxWidth: step === "detect" ? 520 : 420, maxHeight: "78vh", overflow: "auto", border: "1px solid rgba(255,255,255,0.1)", boxShadow: "0 20px 40px rgba(0,0,0,0.4), 0 0 0 1px rgba(139,92,246,0.2)" }}
        onClick={(e) => e.stopPropagation()}
      >
        {title && (
          <div style={{ padding: "12px 16px", borderBottom: "1px solid rgba(255,255,255,0.08)", display: "flex", alignItems: "center", gap: 10 }}>
            {step !== "detect" && (
              <button type="button" aria-label="Back" onClick={back} style={{ background: "none", border: "none", color: "#9ca3af", cursor: "pointer", fontSize: 16, padding: 4 }}>
                ←
              </button>
            )}
            <h2 style={{ margin: 0, fontSize: 14, fontWeight: 600, color: "#fff", flex: 1 }}>{title}</h2>
            <button type="button" aria-label="Close" onClick={close} style={{ background: "none", border: "none", fontSize: 18, cursor: "pointer", color: "#9ca3af", padding: 4 }}>
              ×
            </button>
          </div>
        )}

        {step === "menu" && (
          <div style={{ padding: 12 }}>
            <div style={{ padding: "4px 12px 10px", fontSize: 12, color: "#9ca3af" }}>New service</div>
            <MenuItem testId="new-repo" icon={GithubIcon} label="GitHub repo" onClick={() => setStep("repo")} />
            <MenuItem testId="new-image" icon={BoxIcon} label="Docker image" soon />
            <MenuItem testId="new-database" icon={DbIcon} label="Database" onClick={() => setStep("database")} />
            <MenuItem testId="new-empty" icon={EmptyIcon} label="Empty service" soon />
          </div>
        )}

        {error && step !== "menu" && step !== "detect" && (
          <div role="alert" style={{ margin: "16px 20px 0", background: "rgba(239,68,68,0.1)", color: "#ef4444", padding: "12px 16px", borderRadius: 8, fontSize: 13, border: "1px solid rgba(239,68,68,0.2)" }}>
            {error}
          </div>
        )}

        {step === "repo" && (
          <form onSubmit={createRepo} style={{ padding: 20 }}>
            <div style={{ marginBottom: 18 }}>
              <label style={labelStyle} htmlFor="new-repo-url">Repository URL *</label>
              <input
                id="new-repo-url"
                ref={firstInput}
                data-testid="repo-url"
                type="text"
                value={repoUrl}
                onChange={(e) => setRepoUrl(e.target.value)}
                onBlur={() => setRepoTouched(true)}
                placeholder="https://github.com/user/repo"
                aria-invalid={repoProblem !== null}
                aria-describedby="new-repo-url-help"
                disabled={busy}
                style={inputStyle}
              />
              <div id="new-repo-url-help" role={repoProblem ? "alert" : undefined} style={{ ...helpStyle, color: repoProblem ? "#f87171" : "#9ca3af" }}>
                {repoProblem ?? REPO_URL_HINT}
              </div>
            </div>
            <div style={{ marginBottom: 18 }}>
              <label style={labelStyle} htmlFor="new-repo-branch">Branch</label>
              <input id="new-repo-branch" data-testid="repo-branch" type="text" value={branch} onChange={(e) => setBranch(e.target.value)} placeholder="main" disabled={busy} style={inputStyle} />
              <div style={helpStyle}>{HELP_BRANCH}</div>
            </div>
            <div style={{ marginBottom: 22 }}>
              <label style={labelStyle} htmlFor="new-repo-name">Name</label>
              <input id="new-repo-name" data-testid="repo-name" type="text" value={name} onChange={(e) => setName(e.target.value)} onBlur={() => setNameTouched(true)} placeholder={derived ?? "Taken from the repository"} disabled={busy} style={inputStyle} />
              <div role={nameProblem ? "alert" : undefined} style={{ ...helpStyle, color: nameProblem ? "#f87171" : "#9ca3af" }}>
                {nameProblem ?? (nameNote ? <HelpText text={nameNote} /> : null) ?? "Optional. Empty uses the repository name."}
              </div>
            </div>
            <div style={{ display: "flex", gap: 12, justifyContent: "flex-end" }}>
              <button type="button" onClick={close} style={{ padding: "10px 20px", borderRadius: 8, border: "1px solid rgba(255,255,255,0.1)", background: "rgba(255,255,255,0.05)", color: "#e5e7eb", cursor: "pointer", fontSize: 14 }}>
                Cancel
              </button>
              {(() => {
                const ok = !busy && repoUrl.trim() !== "" && repoCheck === null && nameCheck === null;
                return (
                  <button type="submit" data-testid="repo-create" disabled={!ok} style={submitStyle(ok)}>
                    {busy ? "Creating…" : "Create"}
                  </button>
                );
              })()}
            </div>
          </form>
        )}

        {step === "database" && (
          <form onSubmit={createDatabase} style={{ padding: 20 }}>
            <div role="radiogroup" aria-label="Database" style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 8, marginBottom: 18 }}>
              {DATABASES.map((d) => {
                const selected = database === d.id;
                return (
                  <button
                    key={d.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    data-testid={`db-${d.id}`}
                    disabled={!d.available || createdId !== null || busy}
                    onClick={() => setDatabase(d.id)}
                    style={{
                      padding: "10px 12px",
                      borderRadius: 8,
                      textAlign: "left",
                      border: selected ? "1px solid rgba(139,92,246,0.6)" : "1px solid rgba(255,255,255,0.1)",
                      background: selected ? "rgba(139,92,246,0.15)" : "rgba(255,255,255,0.03)",
                      color: "#e5e7eb",
                      cursor: d.available ? "pointer" : "not-allowed",
                      opacity: d.available ? 1 : 0.5,
                      fontSize: 13,
                    }}
                  >
                    <div>{d.label}</div>
                    {!d.available && <div style={{ fontSize: 11, color: "#9ca3af" }}>Coming soon</div>}
                  </button>
                );
              })}
            </div>
            <div style={{ marginBottom: 22 }}>
              <label style={labelStyle} htmlFor="new-db-name">Name</label>
              <input id="new-db-name" ref={firstInput} data-testid="db-name" type="text" value={name} onChange={(e) => setName(e.target.value)} onBlur={() => setNameTouched(true)} placeholder={database} disabled={busy || createdId !== null} style={inputStyle} />
              <div role={nameProblem ? "alert" : undefined} style={{ ...helpStyle, color: nameProblem ? "#f87171" : "#9ca3af" }}>
                {nameProblem ?? (nameNote ? <HelpText text={nameNote} /> : null) ?? "Optional."}
              </div>
            </div>
            <div style={{ display: "flex", gap: 12, justifyContent: "flex-end" }}>
              <button type="button" onClick={close} style={{ padding: "10px 20px", borderRadius: 8, border: "1px solid rgba(255,255,255,0.1)", background: "rgba(255,255,255,0.05)", color: "#e5e7eb", cursor: "pointer", fontSize: 14 }}>
                Cancel
              </button>
              <button type="submit" data-testid="db-create" disabled={busy || nameCheck !== null} style={submitStyle(!busy && nameCheck === null)}>
                {busy ? (createdId ? "Deploying…" : "Creating…") : createdId ? "Deploy" : `Create ${dbLabel}`}
              </button>
            </div>
          </form>
        )}

        {step === "detect" && createdId && (
          <div style={{ padding: 20, display: "flex", flexDirection: "column", gap: 12 }}>
            <div style={{ fontSize: 13, color: "#9ca3af" }}>Infra Pilot reads the repository to see how it will build it. Deploy when you are ready.</div>
            <DetectCard
              serviceId={createdId}
              autoStart
              onStateChange={setDetectKind}
              onResult={setDetectResult}
              onDeploy={async () => {
                await deployService(createdId);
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
              <button type="button" onClick={close} style={{ padding: "8px 16px", borderRadius: 8, border: "1px solid rgba(255,255,255,0.1)", background: "rgba(255,255,255,0.05)", color: "#e5e7eb", cursor: "pointer", fontSize: 13 }}>
                {detectKind === "failed" || detectKind === "error" ? "Close" : "Deploy later"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
