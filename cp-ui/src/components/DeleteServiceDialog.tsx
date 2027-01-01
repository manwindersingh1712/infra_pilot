import { useEffect, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { Button } from "./ui/Button";
import { color, font, fontSize, lineHeight, noticeStyle, radius, shadow, weight, z } from "../lib/theme";
import { useDialogFocus } from "../hooks/useDialogFocus";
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

export function DeleteServiceDialog({ service, connectedNames, onDeleted, onCancel, onFailed }: DeleteServiceDialogProps) {
  const [state, setState] = useState<DeleteState>(openDelete());
  // Updated synchronously so two clicks in a row can never both send.
  const stateRef = useRef<DeleteState>(state);
  const mounted = useRef(true);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // Keep the focus inside the dialog: while pending every button is disabled,
  // so the dialog itself holds it; after an error it returns to Cancel. (Not
  // on open: that focus is useDialogFocus's, which first notes the opener.)
  const failed = state.phase === "confirm" && state.error !== null;
  useEffect(() => {
    if (state.phase === "pending") {
      dialogRef.current?.focus();
    } else if (failed && (document.activeElement === document.body || document.activeElement === dialogRef.current)) {
      cancelRef.current?.focus();
    }
  }, [state.phase, failed]);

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

  // D3: the shared dialog pattern (focus starts on Cancel via
  // data-autofocus and returns to the opener on close; Tab stays inside;
  // Escape dismisses unless a delete is pending). While pending every
  // control is disabled and the dialog itself holds the focus, so Tab is
  // swallowed.
  const dialogKeys = useDialogFocus(dialogRef, true, dismiss);
  function onDialogKeyDown(e: ReactKeyboardEvent<HTMLElement>) {
    if (e.key === "Tab" && stateRef.current.phase === "pending") {
      e.preventDefault();
      return;
    }
    dialogKeys(e);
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

  return createPortal(
    <div
      className="cp-fade"
      style={{ position: "fixed", inset: 0, zIndex: z.dialog, display: "flex", alignItems: "center", justifyContent: "center", padding: 24, background: color.scrim, fontFamily: font.sans, color: color.text }}
      // React sends these clicks to the page that rendered the dialog too.
      onClick={(e) => {
        e.stopPropagation();
        if (e.target === e.currentTarget) dismiss();
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        aria-busy={pending}
        role="dialog"
        aria-modal="true"
        aria-labelledby="delete-service-title"
        className="cp-rise"
        onKeyDown={onDialogKeyDown}
        style={{
          width: "100%", maxWidth: 480, maxHeight: "100%", overflow: "auto", padding: "20px 24px 24px", outline: "none",
          background: color.surface, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, boxShadow: shadow.dialog,
        }}
      >
        <h2 id="delete-service-title" style={{ margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.4, overflowWrap: "anywhere" }}>
          Delete “{service.name}”?
        </h2>
        <div style={{ display: "flex", flexDirection: "column", gap: 12, marginTop: 10 }}>
          <p style={{ ...paragraph, color: color.textMuted }}>
            Stops and removes the container and its URL. Removes env vars and connections. This cannot be undone.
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
                style={armed ? { ...choiceStyle, background: color.dangerSolid, color: "white" } : choiceStyle}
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
          <div style={{ display: "flex", justifyContent: "flex-end", gap: 8, marginTop: 8 }}>
            <Button ref={cancelRef} data-autofocus data-testid="delete-cancel" disabled={pending} onClick={dismiss}>Cancel</Button>
            {!managed && (
              <Button variant="danger" data-testid="delete-confirm" loading={pending} onClick={() => void submit(null)}>
                {pending ? "Deleting…" : "Delete service"}
              </Button>
            )}
          </div>
        </div>
      </div>
    </div>,
    document.body,
  );
}
