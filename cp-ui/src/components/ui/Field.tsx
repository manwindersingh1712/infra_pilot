import { cloneElement, type ReactElement, type ReactNode } from "react";
import { color, fontSize, weight } from "../../lib/theme";

interface ControlProps {
  id?: string;
  "aria-describedby"?: string;
  invalid?: boolean;
}

// Field labels one control (Input, Textarea or Select): it sets the control's
// id, aria-describedby and invalid. The error sits above the help text and
// does not replace it. badge goes at the right of the label.
export function Field({ id, label, help, error, badge, children }: { id: string; label: string; help?: ReactNode; error?: string | null; badge?: ReactNode; children: ReactElement<ControlProps> }) {
  const errorId = error ? `${id}-error` : undefined;
  const helpId = help ? `${id}-help` : undefined;
  const describedBy = [children.props["aria-describedby"], errorId, helpId].filter(Boolean).join(" ") || undefined;
  return (
    <div>
      <div style={{ display: "flex", alignItems: "center", gap: 8, minHeight: 20, marginBottom: 6 }}>
        <label htmlFor={id} style={{ fontSize: fontSize.md, fontWeight: weight.medium, color: color.text }}>{label}</label>
        {badge && <span style={{ marginLeft: "auto" }}>{badge}</span>}
      </div>
      {cloneElement(children, { id, "aria-describedby": describedBy, invalid: children.props.invalid || !!error })}
      {error && <div id={errorId} role="alert" style={{ marginTop: 6, fontSize: fontSize.sm, color: color.dangerText }}>{error}</div>}
      {help && <div id={helpId} style={{ marginTop: 6, fontSize: fontSize.sm, color: color.textSubtle }}>{help}</div>}
    </div>
  );
}
