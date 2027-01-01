import type { ComponentProps, ReactNode } from "react";
import { control, radius, type ButtonVariant } from "../../lib/theme";
import { Tooltip } from "./Tooltip";
import type { ButtonSize } from "./Button";

export interface IconButtonProps extends Omit<ComponentProps<"button">, "aria-label" | "title" | "children"> {
  // The accessible name, also shown as the tooltip.
  label: string;
  icon: ReactNode;
  size?: ButtonSize;
  variant?: ButtonVariant;
  tooltipSide?: "top" | "bottom" | "right";
}

export function IconButton({ label, icon, size = "md", variant = "ghost", tooltipSide, type = "button", className, style, ...rest }: IconButtonProps) {
  return (
    <Tooltip text={label} side={tooltipSide} decorative>
      <button
        type={type}
        aria-label={label}
        className={`cp-btn cp-btn--${variant}${className ? ` ${className}` : ""}`}
        style={{ width: control[size], height: control[size], padding: 0, flexShrink: 0, borderRadius: radius.lg, ...style }}
        {...rest}
      >
        {icon}
      </button>
    </Tooltip>
  );
}
