import type { ReactNode } from "react";
import { color, radius, shadow } from "../../lib/theme";
import { ArrangeIcon, FitIcon, MinusIcon, PlusIcon } from "../brand/icons";
import { IconButton } from "../ui/IconButton";

// CanvasControls: zoom, fit and auto-arrange, bottom left.
export function CanvasControls({ onZoomIn, onZoomOut, onFit, onArrange, arranging, canArrange }: {
  onZoomIn: () => void;
  onZoomOut: () => void;
  onFit: () => void;
  // Without it there is no Auto-arrange button (a viewer).
  onArrange?: () => void;
  arranging: boolean;
  canArrange: boolean;
}) {
  const button = (label: string, icon: ReactNode, onClick: () => void, disabled = false) => (
    <IconButton className="cp-control" label={label} icon={icon} onClick={onClick} disabled={disabled} tooltipSide="right" style={{ borderRadius: 0, border: 0 }} />
  );
  return (
    <div role="group" aria-label="Canvas controls" style={{ display: "flex", flexDirection: "column", overflow: "hidden", border: `1px solid ${color.borderStrong}`, borderRadius: radius.lg, background: color.surface, boxShadow: shadow.card }}>
      {button("Zoom in", <PlusIcon size={15} />, onZoomIn)}
      {button("Zoom out", <MinusIcon size={15} />, onZoomOut)}
      {button("Fit all", <FitIcon size={15} />, onFit)}
      {onArrange && button("Auto-arrange", <ArrangeIcon size={15} />, onArrange, arranging || !canArrange)}
    </div>
  );
}
