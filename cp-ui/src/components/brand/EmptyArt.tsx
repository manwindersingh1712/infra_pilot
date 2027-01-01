import { color } from "../../lib/theme";
import { PlaneShape } from "./PlaneGlyph";

const LINE = "#31445e";
const LINE_LIT = color.edge;

// EmptyArt: small line drawings for EmptyState and the 404 page. Static and
// decorative.
export function EmptyArt({ kind, width = 150 }: { kind: "canvas" | "projects" | "notFound" | "logs"; width?: number }) {
  return (
    <svg width={width} height={(width * 110) / 150} viewBox="0 0 150 110" fill="none" aria-hidden="true" style={{ display: "block" }}>
      {kind === "canvas" && (
        <>
          <circle cx="75" cy="55" r="48" stroke={LINE} />
          <circle cx="75" cy="55" r="30" stroke={LINE} strokeDasharray="2 5" />
          <path d="M75 2v12M75 96v12M22 55h12M116 55h12" stroke={LINE_LIT} strokeWidth="1.5" />
          <PlaneShape x={75} y={54} size={34} angle={38} fill={color.accentText} />
        </>
      )}
      {kind === "projects" && (
        <>
          {/* a folded chart with a route drawn on it */}
          <path d="M16 26l38-12 42 12 38-12v70l-38 12-42-12-38 12z" stroke={LINE} strokeLinejoin="round" />
          <path d="M54 14v70M96 26v70" stroke={LINE} strokeDasharray="2 5" />
          <path d="M32 78C48 50 62 72 78 56" stroke={LINE_LIT} strokeWidth="1.8" strokeDasharray="5 6" />
          <circle cx="32" cy="78" r="4.5" stroke={color.textSubtle} strokeWidth="2" />
          <PlaneShape x={92} y={44} size={30} angle={48} fill={color.accentText} />
        </>
      )}
      {kind === "notFound" && (
        <>
          <path d="M12 92C40 30 84 26 112 50" stroke={LINE_LIT} strokeWidth="1.8" strokeDasharray="5 6" />
          <circle cx="12" cy="92" r="5" stroke={color.textSubtle} strokeWidth="2" />
          <path d="M126 56l12 12m0-12l-12 12" stroke={color.dawn} strokeWidth="2.5" strokeLinecap="round" />
          <PlaneShape x={108} y={45} size={24} angle={118} fill={color.accentText} />
        </>
      )}
      {kind === "logs" && (
        <>
          {/* a recorder strip: written lines, the plane where writing starts */}
          <rect x="20" y="14" width="110" height="82" rx="8" stroke={LINE} />
          <path d="M34 34h58M34 48h40" stroke={LINE} strokeWidth="3" strokeLinecap="round" />
          <path d="M34 68h44" stroke={LINE_LIT} strokeWidth="1.8" strokeDasharray="5 6" />
          <PlaneShape x={94} y={68} size={24} angle={90} fill={color.accentText} />
        </>
      )}
    </svg>
  );
}
