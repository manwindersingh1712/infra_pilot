import { useId } from "react";
import { color } from "../lib/theme";
import { Button } from "./ui/Button";
import { Dialog } from "./ui/Dialog";

// ConfirmDialog replaces the browser's window.confirm (P2-6 re-review RR-2).
// Focus starts on Cancel (the safe choice); Escape and a press on the
// backdrop cancel. Inside another dialog the outer one ignores its keys while
// it is open.
export function ConfirmDialog({
  open,
  title,
  message,
  confirmLabel,
  danger = true,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  message: string;
  confirmLabel: string;
  danger?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const bodyId = useId();
  return (
    <Dialog
      open={open}
      title={title}
      onClose={onCancel}
      width={420}
      role="alertdialog"
      describedBy={bodyId}
      closeButton={false}
      testId="confirm-dialog"
      footer={
        <>
          <Button data-autofocus data-testid="confirm-cancel" onClick={onCancel}>Cancel</Button>
          <Button variant={danger ? "danger" : "primary"} data-testid="confirm-ok" onClick={onConfirm}>{confirmLabel}</Button>
        </>
      }
    >
      <p id={bodyId} style={{ margin: 0, color: color.textMuted, overflowWrap: "anywhere" }}>{message}</p>
    </Dialog>
  );
}
