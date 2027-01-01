import { useEffect, useRef, useState, type CSSProperties } from "react";
import { Button } from "./ui/Button";
import { Dialog } from "./ui/Dialog";
import { color, fontSize, lineHeight, noticeStyle, radius, weight } from "../lib/theme";
import { apiFetch } from "../lib/api";
import {
  PURGE_ARM_MS, beginDelete, cancelDelete, classifyDeleteError, deletePath, disarmPurge, failDelete, isManagedDb,
  openDelete, purgeButtonLabel, purgeDetail,
  type ActivationInput, type DeleteChoice, type DeleteState,
} from "../lib/serviceActions";

interface DeleteServiceDialogProps {
  service: { id: string; name: string; serviceType: string };
  connectedNames: string[];
  // Called once the API accepted the delete (or said the service is gone).
  onDeleted: () => void;
  // Called when the user dismisses the dialog without deleting.
  onCancel: () => void;
  // Called with a readable message when the delete failed after this dialog
  // was already unmounted (nothing is left to show the error in).
  onFailed?: (message: string) => void;
}

// A choice with a title and its consequence under it; the colours and hover
// states are the cp-btn classes.
const choiceStyle: CSSProperties = {
  display: "block", width: "100%", padding: "12px 14px", borderRadius: radius.lg, textAlign: "left", whiteSpace: "normal",
  fontSize: fontSize.md, fontWeight: weight.semibold, lineHeight: lineHeight.normal,
};
const choiceDetail: CSSProperties = { display: "block", marginTop: 2, fontSize: fontSize.sm, fontWeight: weight.regular };
const paragraph: CSSProperties = { margin: 0, fontSize: fontSize.base, lineHeight: lineHeight.normal };

// DeleteServiceDialog asks before a delete; Escape and the backdrop dismiss it
// unless the request runs. For a database the two choices are the buttons.
export function DeleteServiceDialog({ service, connectedNames, onDeleted, onCancel, onFailed }: DeleteServiceDialogProps) {
  const [state, setState] = useState<DeleteState>(openDelete());
  // Updated synchronously so two clicks in a row can never both send.
  const stateRef = useRef<DeleteState>(state);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const armed = state.phase === "confirm" && state.armed;
  useEffect(() => {
    if (!armed) return;
    const t = setTimeout(() => {
      const next = disarmPurge(stateRef.current);
      stateRef.current = next;
      setState(next);
    }, PURGE_ARM_MS);
    return () => clearTimeout(t);
  }, [armed]);

  const managed = isManagedDb(service.serviceType);
  const pending = state.phase === "pending";

  function dismiss() {
    const next = cancelDelete(stateRef.current);
    if (next.phase === "closed") onCancel();
  }

  async function submit(choice: DeleteChoice | null, input?: ActivationInput) {
    const step = beginDelete(stateRef.current, service.serviceType, choice, input);
    if (step.state !== stateRef.current) {
      stateRef.current = step.state;
      setState(step.state);
    }
    if (!step.send) return;
    try {
      await apiFetch(deletePath(service.id, step.purgeData), { method: "DELETE" });
      onDeleted();
    } catch (err) {
      const outcome = classifyDeleteError(err);
      if (outcome.kind === "done") {
        onDeleted();
        return;
      }
      if (!mounted.current) {
        onFailed?.(outcome.message);
        return;
      }
      const next = failDelete(stateRef.current, outcome.message);
      stateRef.current = next;
      setState(next);
    }
  }

  return (
    <Dialog
      open
      title={`Delete “${service.name}”?`}
      onClose={dismiss}
      busy={pending}
      closeButton={false}
      footer={
        <>
          <Button data-autofocus data-testid="delete-cancel" disabled={pending} onClick={dismiss}>Cancel</Button>
          {!managed && (
            <Button variant="danger" data-testid="delete-confirm" loading={pending} onClick={() => void submit(null)}>
              {pending ? "Deleting…" : "Delete service"}
            </Button>
          )}
        </>
      }
    >
      <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
        <p style={{ ...paragraph, color: color.textMuted }}>
          Stops and removes the container and its URL. Removes its variables and connections. This cannot be undone.
          Services that use this one are not updated.
        </p>
        {connectedNames.length > 0 && (
          <p data-testid="connected" style={{ margin: 0, overflowWrap: "anywhere", ...noticeStyle("warning") }}>
            {connectedNames.length === 1 ? "1 service is" : `${connectedNames.length} services are`} connected to this
            one and may break: {connectedNames.join(", ")}.
          </p>
        )}
        {pending && (
          <p role="status" data-testid="pending-text" style={{ margin: 0, overflowWrap: "anywhere", ...noticeStyle("info") }}>
            Deleting “{service.name}”… this takes a few seconds. Keep this window open.
          </p>
        )}
        {state.phase === "confirm" && state.error && <div role="alert" style={noticeStyle("error")}>{state.error}</div>}

        {managed && (
          <>
            <p style={{ ...paragraph, marginTop: 4, fontWeight: weight.medium }}>Choose what happens to the stored data:</p>
            <button
              type="button"
              data-testid="delete-purge"
              disabled={pending}
              className="cp-btn cp-btn--danger"
              onClick={(e) => void submit("purge", { now: performance.now(), detail: e.detail })}
              // A held Enter repeats keydown and would repeat the click.
              onKeyDown={(e) => {
                if (e.repeat) e.preventDefault();
              }}
              style={armed ? { ...choiceStyle, background: color.dangerSolid, color: color.dangerInk } : choiceStyle}
            >
              {purgeButtonLabel(state)}
              <span style={choiceDetail}>{purgeDetail(service.serviceType)}</span>
            </button>
            <button type="button" data-testid="delete-keep" disabled={pending} className="cp-btn cp-btn--secondary" onClick={() => void submit("keep")} style={choiceStyle}>
              Delete service, keep data volume on disk
              <span style={{ ...choiceDetail, color: color.textMuted }}>
                The data stays on the server disk but is no longer reachable from Infra Pilot, and the service cannot
                be restored from here. Only the server administrator can recover or erase the data.
              </span>
            </button>
          </>
        )}
      </div>
    </Dialog>
  );
}
