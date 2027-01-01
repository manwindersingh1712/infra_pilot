import { useEffect, useRef, useState } from "react";
import { CheckIcon, CopyIcon } from "../brand/icons";
import { Button, type ButtonSize } from "./Button";
import { IconButton } from "./IconButton";
import type { ButtonVariant } from "../../lib/theme";

type Source = { value: string; getValue?: undefined } | { value?: undefined; getValue: () => string | Promise<string> };

// CopyButton copies value, or what getValue answers (for a secret that is
// fetched only when asked). It says "Copied" for 1.5 s, also to a screen
// reader. The value is never logged, shown or put in an attribute.
// With iconOnly, label is the accessible name ("Copy the host").
export function CopyButton({ label, iconOnly = false, size = "md", variant = iconOnly ? "ghost" : "secondary", testId, ...source }: { label: string; iconOnly?: boolean; size?: ButtonSize; variant?: ButtonVariant; testId?: string } & Source) {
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
  const icon = state === "copied" ? <CheckIcon size={15} /> : <CopyIcon size={15} />;
  return (
    <>
      {iconOnly ? (
        <IconButton label={said || label} icon={icon} size={size} variant={variant} onClick={() => void copy()} data-testid={testId} />
      ) : (
        <Button size={size} variant={variant} icon={icon} onClick={() => void copy()} data-testid={testId}>{said || label}</Button>
      )}
      <span role="status" className="sr-only">{said}</span>
    </>
  );
}
