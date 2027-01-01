import type { ReactNode } from "react";
import { color, fontSize, radius, weight } from "../../lib/theme";

// Segmented switches a view between 2 to 4 choices (Build logs / Deploy logs).
export function Segmented<T extends string>({ items, value, onChange, label, testIdPrefix }: {
  items: { id: T; label: string; icon?: ReactNode }[];
  value: T;
  onChange: (id: T) => void;
  label: string;
  testIdPrefix?: string;
}) {
  return (
    <div role="group" aria-label={label} style={{ display: "inline-flex", gap: 2, padding: 2, border: `1px solid ${color.borderStrong}`, borderRadius: radius.lg, background: color.bg }}>
      {items.map((it) => (
        <button
          key={it.id}
          type="button"
          aria-pressed={it.id === value}
          data-testid={testIdPrefix ? `${testIdPrefix}${it.id}` : undefined}
          className="cp-seg"
          onClick={() => onChange(it.id)}
          style={{ display: "inline-flex", alignItems: "center", gap: 6, height: 26, padding: "0 10px", border: 0, borderRadius: radius.md, cursor: "pointer", fontSize: fontSize.md, fontWeight: weight.medium, whiteSpace: "nowrap" }}
        >
          {it.icon}
          {it.label}
        </button>
      ))}
    </div>
  );
}
