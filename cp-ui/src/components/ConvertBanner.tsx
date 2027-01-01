import { useRef, useState } from "react";
import { convertService } from "../lib/api";
import {
  CONVERT_BUTTON, CONVERTED_NOTE, NOTHING_CHANGES_NOTE, WHAT_CHANGES_TITLE, convertBannerText, convertErrorMessage, convertFailedNote,
  parseConvertAnswer, whatChangesLines,
} from "../lib/convert";
import type { DetectOutcome } from "../lib/detect";
import { color, fontSize, radius, weight } from "../lib/theme";
import { DetectCard } from "./DetectCard";
import { Button } from "./ui/Button";

// The conversion banner on a legacy service (Plan 4 Task 13, Task 12
// Product): the button runs a detect and shows the card; a done run is
// checked with a dry-run convert ("What changes"), then Convert. Convert
// never redeploys: afterwards "Converted." offers Deploy.

type Step =
  | { kind: "banner" }
  | { kind: "detecting" }
  | { kind: "failed" }
  | { kind: "checking"; runId: string }
  | { kind: "ready"; runId: string; lines: string[] }
  | { kind: "converting"; runId: string; lines: string[] }
  | { kind: "converted" }
  | { kind: "error"; message: string; runId?: string; lines?: string[] };

interface ConvertBannerProps {
  service: { id: string; serviceType: string };
  // Called once the server converted the service (its type is now app).
  onConverted: () => void;
  // Deploys once; the panel removes the banner afterwards.
  onDeploy: () => Promise<void>;
}

const wrap: React.CSSProperties = {
  margin: "12px 24px 0", padding: 16, borderRadius: radius.card, border: `1px solid ${color.warningBorder}`, background: color.warningSoft, color: color.text,
  fontSize: fontSize.md, lineHeight: 1.5, display: "flex", flexDirection: "column", gap: 12,
};
const start: React.CSSProperties = { alignSelf: "flex-start" };

export function ConvertBanner({ service, onConverted, onDeploy }: ConvertBannerProps) {
  const [step, setStep] = useState<Step>({ kind: "banner" });
  const [deploying, setDeploying] = useState(false);
  const banner = convertBannerText(service.serviceType);
  // The run the banner is working with; an answer for any other run (one
  // that "Detect again" replaced) is dropped (STAFF-8).
  const currentRun = useRef<string | null>(null);

  async function check(runId: string) {
    setStep({ kind: "checking", runId });
    try {
      const ans = parseConvertAnswer(await convertService(service.id, runId, true));
      if (currentRun.current !== runId) return;
      if (!ans) throw new Error("bad answer");
      setStep({ kind: "ready", runId, lines: whatChangesLines(ans.changes) });
    } catch (err) {
      if (currentRun.current === runId) setStep({ kind: "error", message: convertErrorMessage(err) });
    }
  }

  function onOutcome(outcome: DetectOutcome, runId: string) {
    currentRun.current = runId;
    if (outcome.kind === "failed") setStep({ kind: "failed" });
    else void check(runId);
  }

  async function convert(runId: string, lines: string[]) {
    setStep({ kind: "converting", runId, lines });
    try {
      const ans = parseConvertAnswer(await convertService(service.id, runId, false));
      if (currentRun.current !== runId) return;
      if (!ans?.applied) throw new Error("not converted");
      setStep({ kind: "converted" });
      onConverted();
    } catch (err) {
      if (currentRun.current === runId) setStep({ kind: "error", message: convertErrorMessage(err), runId, lines });
    }
  }

  // One deploy per conversion: a second click (even before the re-render)
  // queues nothing; the panel then dismisses the banner (VER-OBS-2).
  const deployClicked = useRef(false);
  async function deploy() {
    if (deployClicked.current) return;
    deployClicked.current = true;
    setDeploying(true);
    try {
      await onDeploy();
    } finally {
      setDeploying(false);
    }
  }

  if (step.kind === "converted") {
    return (
      <div style={wrap} data-testid="convert-banner" data-step="converted">
        <div role="status" style={{ color: color.successText }}>{CONVERTED_NOTE}</div>
        <Button variant="primary" style={start} data-testid="convert-deploy" loading={deploying} onClick={() => void deploy()}>{deploying ? "Deploying…" : "Deploy"}</Button>
      </div>
    );
  }
  if (!banner) return null;

  const lines = step.kind === "ready" || step.kind === "converting" ? step.lines : step.kind === "error" ? step.lines : undefined;
  const runId = step.kind === "ready" || step.kind === "converting" ? step.runId : step.kind === "error" ? step.runId : undefined;
  return (
    <div style={wrap} data-testid="convert-banner" data-step={step.kind}>
      <div>{banner}</div>
      {step.kind === "banner" ? (
        <Button variant="primary" style={start} data-testid="convert-start" onClick={() => setStep({ kind: "detecting" })}>{CONVERT_BUTTON}</Button>
      ) : (
        <DetectCard
          serviceId={service.id}
          autoStart
          onOutcome={onOutcome}
          onStateChange={(k) => {
            // "Detect again" starts over: a new run needs a new check.
            if (k === "running") {
              currentRun.current = null;
              setStep((s) => (s.kind === "banner" ? s : { kind: "detecting" }));
            }
          }}
        />
      )}
      {step.kind === "failed" && <div data-testid="convert-failed" style={{ color: color.warningText }}>{convertFailedNote(service.serviceType)}</div>}
      {step.kind === "checking" && <div role="status" style={{ color: color.textMuted }}>Checking what changes…</div>}
      {lines && (
        <div data-testid="convert-changes">
          <div style={{ fontWeight: weight.semibold, marginBottom: 4 }}>{WHAT_CHANGES_TITLE}</div>
          {lines.length > 0 ? (
            <ul style={{ margin: 0, paddingLeft: 20 }}>
              {lines.map((l, i) => (
                <li key={i}>{l}</li>
              ))}
            </ul>
          ) : (
            <div style={{ color: color.textMuted }}>{NOTHING_CHANGES_NOTE}</div>
          )}
        </div>
      )}
      {step.kind === "error" && <div role="alert" style={{ color: color.dangerText }}>{step.message}</div>}
      {runId && lines && (
        <Button variant="primary" style={start} data-testid="convert-apply" loading={step.kind === "converting"} onClick={() => void convert(runId, lines)}>
          {step.kind === "converting" ? "Converting…" : "Convert"}
        </Button>
      )}
    </div>
  );
}
