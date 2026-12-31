import { useCallback, useEffect, useRef, useState } from "react";
import { getDetect, humanizeApiError, startDetect } from "../lib/api";
import {
  builderBadge, commandRows, detectedLine, elapsedLabel, ignoredLine, pollDetectRun, startErrorMessage,
  type DetectOutcome, type DetectResult,
} from "../lib/detect";

// The detect preview (Plan 4 Task 12): POST /services/:id/detect once per
// click, then poll the run every 2 s (lib/detect.ts pollDetectRun) until it is
// done or failed, a 404, unmount, or 5m15s.

type CardState =
  | { kind: "idle" }
  | { kind: "running"; startedAt: number }
  | { kind: "result"; outcome: DetectOutcome }
  | { kind: "error"; message: string };

interface DetectCardProps {
  serviceId: string;
  // Start a detection when the card mounts (the New flow).
  autoStart?: boolean;
  onDeploy?: () => Promise<void>;
  onOpenSettings?: () => void;
  onResult?: (r: DetectResult) => void;
  // Every finished run (done or failed) with its id: the conversion banner
  // converts with that run (Plan 4 Task 13).
  onOutcome?: (outcome: DetectOutcome, runId: string) => void;
  // Why the preview cannot run right now (unsaved Settings edits); the
  // button is disabled and the reason shown. A note shown under the idle text.
  disabledReason?: string | null;
  note?: string;
  // The card's state, for the caller's footer ("Close" after a failure).
  onStateChange?: (kind: "idle" | "running" | "done" | "failed" | "error") => void;
}

const AMBER = { text: "#fbbf24", bg: "rgba(245,158,11,0.08)", border: "rgba(245,158,11,0.25)" };

const box: React.CSSProperties = {
  border: "1px solid rgba(255,255,255,0.1)",
  borderRadius: 10,
  background: "rgba(255,255,255,0.03)",
  padding: 16,
  display: "flex",
  flexDirection: "column",
  gap: 10,
  fontSize: 13,
  color: "#e5e7eb",
};

const smallButton: React.CSSProperties = {
  padding: "8px 14px",
  borderRadius: 8,
  border: "1px solid rgba(255,255,255,0.12)",
  background: "rgba(255,255,255,0.05)",
  color: "#e5e7eb",
  cursor: "pointer",
  fontSize: 13,
};

const primaryButton: React.CSSProperties = {
  ...smallButton,
  border: "none",
  background: "linear-gradient(135deg, #8b5cf6, #7c3aed)",
  color: "#fff",
  fontWeight: 500,
};

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const t = setTimeout(resolve, ms);
    signal.addEventListener("abort", () => {
      clearTimeout(t);
      resolve();
    }, { once: true });
  });
}

export function AmberList({ items, testId }: { items: string[]; testId?: string }) {
  if (items.length === 0) return null;
  return (
    <ul data-testid={testId} style={{ margin: 0, padding: "8px 12px 8px 28px", background: AMBER.bg, border: `1px solid ${AMBER.border}`, borderRadius: 8, color: AMBER.text, lineHeight: 1.5 }}>
      {items.map((t, i) => (
        <li key={i}>{t}</li>
      ))}
    </ul>
  );
}

export function DetectCard({ serviceId, autoStart = false, onDeploy, onOpenSettings, onResult, onOutcome, disabledReason, note, onStateChange }: DetectCardProps) {
  const [state, setState] = useState<CardState>({ kind: "idle" });
  const [now, setNow] = useState(() => Date.now());
  const [deploying, setDeploying] = useState(false);
  const [deployError, setDeployError] = useState<string | null>(null);
  const abort = useRef<AbortController | null>(null);
  const onResultRef = useRef(onResult);
  onResultRef.current = onResult;
  const onOutcomeRef = useRef(onOutcome);
  onOutcomeRef.current = onOutcome;

  const run = useCallback(async () => {
    abort.current?.abort();
    const ctl = new AbortController();
    abort.current = ctl;
    const startedAt = Date.now();
    setState({ kind: "running", startedAt });
    setNow(startedAt);
    let runId: string;
    try {
      runId = (await startDetect(serviceId)).id;
    } catch (err) {
      if (!ctl.signal.aborted) setState({ kind: "error", message: startErrorMessage(err) });
      return;
    }
    if (ctl.signal.aborted) return;
    const res = await pollDetectRun(
      { get: (signal) => getDetect(serviceId, runId, signal), sleep, now: Date.now, signal: ctl.signal },
      startedAt
    );
    if (res === null || ctl.signal.aborted) return;
    if ("error" in res) {
      setState({ kind: "error", message: res.error });
      return;
    }
    setState({ kind: "result", outcome: res.outcome });
    if (res.outcome.kind === "done") onResultRef.current?.(res.outcome.result);
    onOutcomeRef.current?.(res.outcome, runId);
  }, [serviceId]);

  // Stop polling on unmount (or a service switch).
  useEffect(() => () => abort.current?.abort(), [serviceId]);

  useEffect(() => {
    if (autoStart) void run();
  }, [autoStart, run]);

  const stateKind = state.kind === "result" ? state.outcome.kind : state.kind;
  const onStateRef = useRef(onStateChange);
  useEffect(() => {
    onStateRef.current = onStateChange;
  });
  useEffect(() => {
    onStateRef.current?.(stateKind);
  }, [stateKind]);

  // The elapsed timer ticks once a second while a run is in flight.
  useEffect(() => {
    if (state.kind !== "running") return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [state.kind]);

  async function deploy() {
    if (!onDeploy) return;
    setDeploying(true);
    setDeployError(null);
    try {
      await onDeploy();
    } catch (err) {
      setDeployError(humanizeApiError(err));
    } finally {
      setDeploying(false);
    }
  }

  const running = state.kind === "running";
  const blocked = running || !!disabledReason;
  const detectButton = (
    <button data-testid="detect-run" style={{ ...smallButton, opacity: blocked ? 0.5 : 1, cursor: blocked ? "not-allowed" : "pointer" }} disabled={blocked} onClick={() => void run()}>
      {state.kind === "idle" ? "Preview detection" : "Detect again"}
    </button>
  );
  const reason = disabledReason ? (
    <div data-testid="detect-disabled-reason" style={{ color: "#fbbf24", fontSize: 12 }}>{disabledReason}</div>
  ) : note ? (
    <div style={{ color: "#9ca3af", fontSize: 12 }}>{note}</div>
  ) : null;

  return (
    <div style={box} data-testid="detect-card" data-state={state.kind === "result" ? state.outcome.kind : state.kind}>
      {state.kind === "idle" && (
        <>
          <div style={{ color: "#9ca3af" }}>See how Infra Pilot will build this service before you deploy it.</div>
          {reason}
          <div>{detectButton}</div>
        </>
      )}

      {state.kind === "running" && (
        <div role="status" style={{ display: "flex", alignItems: "center", gap: 10, color: "#9ca3af" }}>
          <span style={{ display: "inline-block", width: 14, height: 14, border: "2px solid rgba(139,92,246,0.3)", borderTopColor: "#8b5cf6", borderRadius: "50%", animation: "spin 1s linear infinite" }} />
          {elapsedLabel(now - state.startedAt) ?? "Detecting how to build this app…"}
        </div>
      )}

      {state.kind === "error" && (
        <>
          <div role="alert" style={{ color: "#f87171" }}>{state.message}</div>
          <div>{detectButton}</div>
        </>
      )}

      {state.kind === "result" && state.outcome.kind === "failed" && (
        <>
          <div role="alert" data-testid="detect-failed" style={{ color: "#f87171", fontWeight: 600 }}>{state.outcome.title}</div>
          <AmberList items={state.outcome.hints} testId="detect-hints" />
          <div style={{ display: "flex", gap: 8 }}>
            {onOpenSettings && (
              <button data-testid="detect-open-settings" style={smallButton} onClick={onOpenSettings}>
                Open Settings
              </button>
            )}
            {detectButton}
          </div>
        </>
      )}

      {state.kind === "result" && state.outcome.kind === "done" && (
        <DetectResultView result={state.outcome.result}>
          {deployError && <div role="alert" style={{ color: "#f87171" }}>{deployError}</div>}
          <div style={{ display: "flex", gap: 8 }}>
            {onDeploy && (
              <button data-testid="detect-deploy" style={{ ...primaryButton, opacity: deploying ? 0.6 : 1 }} disabled={deploying} onClick={() => void deploy()}>
                {deploying ? "Deploying…" : "Deploy"}
              </button>
            )}
            {onOpenSettings && (
              <button style={smallButton} onClick={onOpenSettings}>
                Settings
              </button>
            )}
            {detectButton}
          </div>
        </DetectResultView>
      )}
      {state.kind !== "idle" && disabledReason && reason}
    </div>
  );
}

export function DetectResultView({ result, children }: { result: DetectResult; children?: React.ReactNode }) {
  const detected = detectedLine(result.providers, result.versions);
  const rows = commandRows(result);
  const ignored = ignoredLine(result.ignored);
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
        <span data-testid="detect-builder" style={{ fontSize: 12, padding: "3px 8px", borderRadius: 4, background: "rgba(139,92,246,0.15)", color: "#c4b5fd", border: "1px solid rgba(139,92,246,0.3)" }}>
          {builderBadge(result.builder, { dockerfile: result.dockerfile })}
        </span>
        {detected && <span data-testid="detect-providers" style={{ fontWeight: 600 }}>Detected: {detected}</span>}
      </div>
      {rows.length > 0 && (
        <div style={{ display: "grid", gridTemplateColumns: "auto 1fr", gap: "4px 12px" }}>
          {rows.map((r) => (
            <div key={r.label} style={{ display: "contents" }}>
              <span style={{ color: "#9ca3af" }}>{r.label}</span>
              <code style={{ fontFamily: "ui-monospace, monospace", fontSize: 12, wordBreak: "break-all" }}>{r.value}</code>
            </div>
          ))}
        </div>
      )}
      {(result.configFile || result.railpackConfig) && (
        <div style={{ color: "#9ca3af" }}>
          {result.configFile && <>Config: <code>{result.configFile}</code>. </>}
          {result.railpackConfig && <>Railpack config: <code>{result.railpackConfig}</code>.</>}
        </div>
      )}
      <AmberList items={[...result.hints, ...result.warnings]} testId="detect-notes" />
      {ignored && <div style={{ color: "#9ca3af" }}>{ignored}</div>}
      {children}
    </>
  );
}
