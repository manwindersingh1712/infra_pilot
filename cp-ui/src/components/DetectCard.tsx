import { useCallback, useEffect, useRef, useState } from "react";
import { getDetect, humanizeApiError, startDetect } from "../lib/api";
import {
  builderBadge, commandRows, detectedLine, elapsedLabel, ignoredLine, pollDetectRun, startErrorMessage,
  type DetectOutcome, type DetectResult,
} from "../lib/detect";
import { color, font, fontSize, noticeStyle, radius, weight } from "../lib/theme";
import { Badge } from "./ui/Badge";
import { Button, Spinner } from "./ui/Button";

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

const box: React.CSSProperties = {
  border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surface, padding: 16, display: "flex", flexDirection: "column", gap: 12,
  fontSize: fontSize.md, lineHeight: 1.5, color: color.text,
};
const muted: React.CSSProperties = { color: color.textMuted };
const bad: React.CSSProperties = { color: color.dangerText };
const code: React.CSSProperties = { fontFamily: font.mono, fontSize: fontSize.sm, overflowWrap: "anywhere" };
const actions: React.CSSProperties = { display: "flex", flexWrap: "wrap", gap: 8 };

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
    <ul data-testid={testId} style={{ ...noticeStyle("warning"), margin: 0, paddingLeft: 30 }}>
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
    <Button data-testid="detect-run" disabled={blocked} onClick={() => void run()}>
      {state.kind === "idle" ? "Preview detection" : "Detect again"}
    </Button>
  );
  const reason = disabledReason ? (
    <div data-testid="detect-disabled-reason" style={{ color: color.warningText, fontSize: fontSize.sm }}>{disabledReason}</div>
  ) : note ? (
    <div style={{ ...muted, fontSize: fontSize.sm }}>{note}</div>
  ) : null;

  return (
    <div style={box} data-testid="detect-card" data-state={state.kind === "result" ? state.outcome.kind : state.kind}>
      {state.kind === "idle" && (
        <>
          <div style={muted}>See how Infra Pilot will build this service before you deploy it.</div>
          {reason}
          <div>{detectButton}</div>
        </>
      )}

      {state.kind === "running" && (
        <div role="status" style={{ display: "flex", alignItems: "center", gap: 10, color: color.infoText }}>
          <Spinner />
          {elapsedLabel(now - state.startedAt) ?? "Detecting how to build this app…"}
        </div>
      )}

      {state.kind === "error" && (
        <>
          <div role="alert" style={bad}>{state.message}</div>
          <div>{detectButton}</div>
        </>
      )}

      {state.kind === "result" && state.outcome.kind === "failed" && (
        <>
          <div role="alert" data-testid="detect-failed" style={{ ...bad, fontWeight: weight.semibold }}>{state.outcome.title}</div>
          <AmberList items={state.outcome.hints} testId="detect-hints" />
          <div style={actions}>
            {onOpenSettings && (
              <Button data-testid="detect-open-settings" onClick={onOpenSettings}>Open Settings</Button>
            )}
            {detectButton}
          </div>
        </>
      )}

      {state.kind === "result" && state.outcome.kind === "done" && (
        <DetectResultView result={state.outcome.result}>
          {deployError && <div role="alert" style={bad}>{deployError}</div>}
          <div style={actions}>
            {onDeploy && (
              <Button variant="primary" data-testid="detect-deploy" loading={deploying} onClick={() => void deploy()}>{deploying ? "Deploying…" : "Deploy"}</Button>
            )}
            {onOpenSettings && (
              <Button onClick={onOpenSettings}>Settings</Button>
            )}
            {detectButton}
          </div>
        </DetectResultView>
      )}
      {state.kind !== "idle" && disabledReason && reason}
    </div>
  );
}

function DetectResultView({ result, children }: { result: DetectResult; children?: React.ReactNode }) {
  const detected = detectedLine(result.providers, result.versions);
  const rows = commandRows(result);
  const ignored = ignoredLine(result.ignored);
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
        <Badge tone="neutral" data-testid="detect-builder">{builderBadge(result.builder, { dockerfile: result.dockerfile })}</Badge>
        {detected && <span data-testid="detect-providers" style={{ fontWeight: weight.semibold }}>Detected: {detected}</span>}
      </div>
      {rows.length > 0 && (
        <div style={{ display: "grid", gridTemplateColumns: "auto 1fr", gap: "6px 16px" }}>
          {rows.map((r) => (
            <div key={r.label} style={{ display: "contents" }}>
              <span style={muted}>{r.label}</span>
              <code style={code}>{r.value}</code>
            </div>
          ))}
        </div>
      )}
      {(result.configFile || result.railpackConfig) && (
        <div style={muted}>
          {result.configFile && <>Config: <code style={code}>{result.configFile}</code>. </>}
          {result.railpackConfig && <>Railpack config: <code style={code}>{result.railpackConfig}</code>.</>}
        </div>
      )}
      <AmberList items={[...result.hints, ...result.warnings]} testId="detect-notes" />
      {ignored && <div style={muted}>{ignored}</div>}
      {children}
    </>
  );
}
