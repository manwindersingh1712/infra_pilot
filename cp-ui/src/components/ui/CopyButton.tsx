import { useEffect, useRef, useState } from "react";
import { CheckIcon, CopyIcon } from "../brand/icons";
import { Button, type ButtonSize } from "./Button";
import { IconButton } from "./IconButton";
import type { ButtonVariant } from "../../lib/theme";

type Source = { value: string; getValue?: undefined } | { value?: undefined; getValue: () => string | Promise<string> };

// CopyButton copies value, or what getValue answers (for a secret that is
// fetched only when asked; it throws when there is nothing to copy). It says
// "Copied" or "Failed" for 1.5 s without changing its width, also to a screen
// reader. The value is never logged, shown or put in an attribute.
// With iconOnly, label is the accessible name ("Copy the host"). Otherwise
// ariaLabel is, when several buttons share one label ("Copy value of PGHOST").
export function CopyButton({ label, ariaLabel, iconOnly = false, size = "md", variant = iconOnly ? "ghost" : "secondary", testId, ...source }: {
  label: string;
  ariaLabel?: string;
  iconOnly?: boolean;
  size?: ButtonSize;
  variant?: ButtonVariant;
  testId?: string;
} & Source) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);

  async function copy() {
    let next: "copied" | "failed" = "copied";
    try {
      await navigator.clipboard.writeText(source.getValue ? await source.getValue() : source.value);
    } catch {
      next = "failed";
    }
    clearTimeout(timer.current);
    setState(next);
    timer.current = setTimeout(() => setState("idle"), 1500);
  }

  const said = state === "copied" ? "Copied" : state === "failed" ? "Could not copy" : "";
  const word = state === "copied" ? "Copied" : state === "failed" ? "Failed" : label;
  return (
    <>
      {iconOnly ? (
        <IconButton label={said || label} icon={state === "copied" ? <CheckIcon size={15} /> : <CopyIcon size={15} />} size={size} variant={variant} onClick={() => void copy()} data-testid={testId} />
      ) : (
        <Button size={size} variant={variant} aria-label={ariaLabel} onClick={() => void copy()} data-testid={testId}>
          {/* The label and "Copied" share one cell, so the button is as wide as
              the longer of the two and nothing beside it moves. */}
          <span style={{ display: "inline-grid", justifyItems: "center" }}>
            {[...new Set([word, label, "Copied"])].map((w) => (
              <span key={w} aria-hidden={w !== word || undefined} style={{ gridArea: "1 / 1", visibility: w === word ? undefined : "hidden" }}>{w}</span>
            ))}
          </span>
        </Button>
      )}
      <span role="status" className="sr-only">{said}</span>
    </>
  );
}
