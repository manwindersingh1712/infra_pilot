import { useState, type ComponentProps, type ReactNode } from "react";
import { control, fontSize, radius, weight, type ButtonVariant } from "../../lib/theme";

export type ButtonSize = "sm" | "md" | "lg";

const PAD: Record<ButtonSize, string> = { sm: "0 10px", md: "0 12px", lg: "0 18px" };

export interface ButtonProps extends ComponentProps<"button"> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  // loading sets aria-busy, disables the button and keeps it at least as wide
  // as it was; the caller changes the label ("Saving…").
  loading?: boolean;
  icon?: ReactNode;
}

// Spinner is the ring shown in a busy button and beside loading text.
export function Spinner({ size = 14 }: { size?: number }) {
  return (
    <span
      aria-hidden="true"
      style={{
        width: size, height: size, flexShrink: 0, borderRadius: "50%", border: "2px solid currentColor", borderTopColor: "transparent",
        animation: "spin 0.8s linear infinite",
      }}
    />
  );
}

// Button: one primary per view. Colours and hover states are the
// cp-btn--<variant> classes in index.css.
export function Button({ variant = "secondary", size = "md", loading = false, icon, disabled, type = "button", className, style, onClick, children, ...rest }: ButtonProps) {
  // The width at the click that started the work, so a shorter busy label
  // does not move the buttons beside it.
  const [clickedWidth, setClickedWidth] = useState<number | undefined>(undefined);
  return (
    <button
      type={type}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      className={`cp-btn cp-btn--${variant}${className ? ` ${className}` : ""}`}
      style={{
        height: control[size], padding: PAD[size], gap: 8, flexShrink: 0, borderRadius: radius.lg,
        fontSize: size === "lg" ? fontSize.base : fontSize.md, fontWeight: variant === "primary" ? weight.semibold : weight.medium, lineHeight: 1,
        minWidth: loading ? clickedWidth : undefined,
        ...style,
      }}
      onClick={(e) => {
        setClickedWidth(e.currentTarget.offsetWidth);
        onClick?.(e);
      }}
      {...rest}
    >
      {loading ? <Spinner /> : icon}
      {children}
    </button>
  );
}
