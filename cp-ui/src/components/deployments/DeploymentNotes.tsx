import { useState } from "react";
import { color, fontSize, radius } from "../../lib/theme";
import { targetPortFromWarning } from "../../lib/settings";
import { InfoIcon, WarningIcon } from "../brand/icons";
import { Button } from "../ui/Button";
import type { PortAction } from "./types";

const SHOWN = 2;

// DeploymentNotes lists a deployment's warnings (as stored, in order), then
// its build hints. More than two fold behind "Show 3 more".
export function DeploymentNotes({ warnings, hints, onSetTargetPort, portAction }: {
  warnings: string[];
  hints: string[];
  // Without it the "Set Target port" button is left out.
  onSetTargetPort?: (port: number) => void;
  portAction?: PortAction | null;
}) {
  const [all, setAll] = useState(false);
  const notes = [...warnings.map((text) => ({ text, warning: true })), ...hints.map((text) => ({ text, warning: false }))];
  if (notes.length === 0) return null;
  const hidden = notes.length - SHOWN;
  return (
    <div style={{ display: "flex", flexDirection: "column", alignItems: "flex-start", gap: 8 }}>
      {(all ? notes : notes.slice(0, SHOWN)).map((note, i) => {
        const port = note.warning ? targetPortFromWarning(note.text) : null;
        const mine = port !== null && portAction?.port === port ? portAction : null;
        return (
          <div
            key={i}
            data-testid={note.warning ? "deployment-warning" : "deployment-hint"}
            style={{
              display: "flex", gap: 10, width: "100%", padding: "9px 12px", borderRadius: radius.lg, fontSize: fontSize.md, lineHeight: 1.5, overflowWrap: "anywhere",
              color: note.warning ? color.warningText : color.textMuted,
              background: note.warning ? color.warningSoft : color.neutralSoft,
              border: `1px solid ${note.warning ? color.warningBorder : color.border}`,
            }}
          >
            <span style={{ paddingTop: 2 }}>{note.warning ? <WarningIcon size={16} /> : <InfoIcon size={16} />}</span>
            <div style={{ minWidth: 0 }}>
              <div>{note.text}</div>
              {port !== null && onSetTargetPort && (
                <div style={{ marginTop: 8, display: "flex", alignItems: "center", flexWrap: "wrap", gap: 10 }}>
                  <Button size="sm" data-testid="set-target-port" loading={mine?.state === "saving"} disabled={mine?.state === "saved"} onClick={() => onSetTargetPort(port)}>
                    {mine?.state === "saving" ? "Saving…" : `Set Target port to ${port}`}
                  </Button>
                  {mine?.text && <span role={mine.state === "error" ? "alert" : "status"} style={{ color: mine.state === "error" ? color.dangerText : color.successText }}>{mine.text}</span>}
                </div>
              )}
            </div>
          </div>
        );
      })}
      {hidden > 0 && (
        <Button size="sm" variant="ghost" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? "Show fewer" : `Show ${hidden} more`}
        </Button>
      )}
    </div>
  );
}
