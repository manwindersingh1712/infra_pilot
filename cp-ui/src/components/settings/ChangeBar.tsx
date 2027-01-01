import { color, fontSize, shadow, radius } from "../../lib/theme";
import { CloseIcon } from "../brand/icons";
import { Button } from "../ui/Button";
import { IconButton } from "../ui/IconButton";

export interface BarMessage {
  tone: "error" | "ok";
  text: string;
}

// ChangeBar floats at the bottom of Settings while something is unsaved, and
// after a save to say how it went. Without either it is not rendered.
export function ChangeBar({ changes, saving, banner, fieldNote, onDiscard, onSave, onDismiss }: {
  changes: number;
  saving: boolean;
  banner: BarMessage | null;
  fieldNote: string | null;
  onDiscard: () => void;
  onSave: () => void;
  onDismiss: () => void;
}) {
  if (changes === 0 && !banner) return null;
  return (
    <div
      className="cp-rise"
      role="region"
      aria-label="Unsaved changes"
      style={{
        position: "sticky", bottom: 16, zIndex: 5, marginTop: 24, display: "flex", alignItems: "center", gap: 8, minHeight: 54, padding: "10px 10px 10px 16px",
        background: color.surfaceOverlay, border: `1px solid ${color.borderStrong}`, borderRadius: radius.card, boxShadow: shadow.menu, fontSize: fontSize.base,
      }}
    >
      <div style={{ flex: 1, minWidth: 0, lineHeight: 1.4 }}>
        {changes > 0 && <div>{changes} unsaved change{changes === 1 ? "" : "s"}</div>}
        {/* The save result sits next to Save, where the user is looking (PROD-2 c). */}
        {banner && (
          <div role={banner.tone === "error" ? "alert" : "status"} data-testid="settings-banner" style={{ fontSize: fontSize.md, color: banner.tone === "error" ? color.dangerText : color.successText }}>
            {banner.text}
          </div>
        )}
        {!banner && fieldNote && <div role="alert" style={{ fontSize: fontSize.md, color: color.dangerText }}>{fieldNote}</div>}
      </div>
      {changes > 0 ? (
        <>
          <Button variant="ghost" disabled={saving} onClick={onDiscard}>Discard</Button>
          <Button variant="primary" data-testid="settings-save" loading={saving} aria-keyshortcuts="Meta+S Control+S" onClick={onSave}>{saving ? "Saving…" : "Save"}</Button>
        </>
      ) : (
        <IconButton label="Dismiss" icon={<CloseIcon size={16} />} onClick={onDismiss} />
      )}
    </div>
  );
}
