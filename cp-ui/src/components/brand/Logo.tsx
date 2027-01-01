import { color } from "../../lib/theme";
import { PLANE_PATH, WING_LEFT, WING_RIGHT } from "./plane";

// The wordmark is original monoline lettering drawn as strokes: no font.
const WORD = "M44 10V24M49.6 10V24M49.6 17a5.5 5.5 0 0 1 11 0V24M71.8 4.5H70.8a4 4 0 0 0-4 4V24M63.8 11.5H71.8M74.4 10V24M74.4 17.5a6 6 0 0 1 6-6M94 10V24M94 17a5.5 5.5 0 1 1-11 0a5.5 5.5 0 1 1 11 0M104.5 10V30M104.5 17a5.5 5.5 0 1 1 11 0a5.5 5.5 0 1 1-11 0M120.7 10V24M126.3 4V24M131.5 17a5.5 5.5 0 1 1 11 0a5.5 5.5 0 1 1-11 0M148.5 5.5V18.5a4 4 0 0 0 4 4H154M145.5 11.5H154";
const DOTS = "M42.4 4h3.2v3.2h-3.2zM119.1 4h3.2v3.2h-3.2z";

// Logo: size is the height. Smallest: mark 16, lockup 17 (84 wide). Keep a
// quarter of the mark's width clear around it and never rotate it; the moving
// plane is PlaneGlyph. mono draws it in currentColor.
export function Logo({ variant = "mark", size = 24, mono = false }: { variant?: "mark" | "lockup"; size?: number; mono?: boolean }) {
  const lockup = variant === "lockup";
  const ink = mono ? "currentColor" : color.text;
  return (
    <svg role="img" aria-label="Infra Pilot" viewBox={lockup ? "0 0 157 32" : "0 0 32 32"} height={size} width={lockup ? (size * 157) / 32 : size} style={{ display: "block", flexShrink: 0 }}>
      {mono ? (
        <path fill="currentColor" d={PLANE_PATH} />
      ) : (
        <>
          <path fill="#5fd0e8" d={WING_RIGHT} />
          <path fill="#b9ecf7" d={WING_LEFT} />
        </>
      )}
      {lockup && (
        <>
          <path fill="none" stroke={ink} strokeWidth="2.8" d={WORD} />
          <path fill={ink} d={DOTS} />
        </>
      )}
    </svg>
  );
}
