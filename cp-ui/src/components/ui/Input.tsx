import type { ComponentProps, CSSProperties, KeyboardEvent } from "react";
import { isImeKey } from "../../lib/ime";
import { color, font, fontSize, inputStyle } from "../../lib/theme";

interface FieldLook {
  invalid?: boolean;
  mono?: boolean;
}

function look({ invalid, mono }: FieldLook, height: number | undefined, style?: CSSProperties): CSSProperties {
  return {
    ...inputStyle,
    ...(height ? { height, minHeight: height, padding: "0 12px" } : {}),
    fontSize: fontSize.md,
    ...(mono ? { fontFamily: font.mono } : {}),
    // The whole shorthand, never borderColor beside it: React cannot undo that.
    border: `1px solid ${invalid ? color.danger : color.borderInput}`,
    ...style,
  };
}

export interface InputProps extends ComponentProps<"input">, FieldLook {
  // md 36 px; lg 40 px on the auth pages.
  height?: 36 | 40;
  // Called for Enter, unless the key belongs to an input method composition
  // (Japanese, Chinese, …), where Enter picks a word. Use this instead of an
  // own onKeyDown check, or a surrounding <form>: the field keeps a composing
  // Enter from submitting that too.
  onEnter?: () => void;
}

// Input is for non-secret fields. A field that may hold a secret stays a
// native tag with inputStyle and SECRET_INPUT_PROPS (check:logic reads for it).
export function Input({ invalid, mono, height = 36, onEnter, onKeyDown, className, style, ...rest }: InputProps) {
  function handleKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === "Enter" && isImeKey(e.nativeEvent)) {
      e.preventDefault();
      return;
    }
    onKeyDown?.(e);
    if (e.key === "Enter" && onEnter && !e.defaultPrevented) {
      e.preventDefault();
      onEnter();
    }
  }
  return (
    <input
      aria-invalid={invalid || undefined}
      className={`cp-input${className ? ` ${className}` : ""}`}
      style={look({ invalid, mono }, height, style)}
      onKeyDown={handleKeyDown}
      {...rest}
    />
  );
}

export function Textarea({ invalid, mono, className, style, rows = 4, ...rest }: ComponentProps<"textarea"> & FieldLook) {
  return (
    <textarea
      rows={rows}
      aria-invalid={invalid || undefined}
      className={`cp-input${className ? ` ${className}` : ""}`}
      style={{ ...look({ invalid, mono }, undefined, style), resize: "vertical", lineHeight: 1.5 }}
      {...rest}
    />
  );
}

export function Select({ invalid, mono, className, style, children, ...rest }: ComponentProps<"select"> & FieldLook) {
  // The wrapper has the size, so the arrow stays at the field's own edge.
  const { width = "100%", maxWidth, ...fieldStyle } = style ?? {};
  return (
    <span style={{ position: "relative", display: "block", width, maxWidth }}>
      <select
        aria-invalid={invalid || undefined}
        className={`cp-input${className ? ` ${className}` : ""}`}
        style={{ ...look({ invalid, mono }, 36, fieldStyle), width: "100%", appearance: "none", paddingRight: 32, cursor: "pointer" }}
        {...rest}
      >
        {children}
      </select>
      <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke={color.textMuted} strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" style={{ position: "absolute", right: 11, top: 11, pointerEvents: "none" }}>
        <path d="M6 9l6 6 6-6" />
      </svg>
    </span>
  );
}
