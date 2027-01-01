import type { CSSProperties } from "react";
import { MINI, miniLayout, type CanvasPreview, type MiniStatus } from "../../lib/projectsView";
import { color } from "../../lib/theme";

const DOT: Record<MiniStatus, string> = { online: color.success, deploying: color.info, failed: color.danger, unknown: color.textSubtle };

// The chart's dots, as on the canvas. It covers the whole strip, however wide
// the card is.
const CHART: CSSProperties = {
  height: MINI.height,
  background: `radial-gradient(circle, ${color.chartDot} 0.9px, transparent 1.2px) center / 16px 16px ${color.canvas}`,
};

// CanvasMiniature draws a project's real canvas: services where the user put
// them, connections as dashed flight paths. Without data (loading, failed or
// empty) only the chart shows. Decorative: the card's text says what matters.
export function CanvasMiniature({ canvas, states }: { canvas: CanvasPreview | null; states: Map<string, MiniStatus> }) {
  const mini = canvas && canvas.services.length > 0 ? miniLayout(canvas) : null;
  return (
    <div aria-hidden="true" style={CHART}>
      {mini && (
        <svg className="cp-fade" width="100%" height={MINI.height} viewBox={`0 0 ${MINI.width} ${MINI.height}`} style={{ display: "block" }}>
          {mini.paths.map((p) => (
            <path key={p.id} d={p.d} fill="none" stroke={color.edge} strokeWidth="1.2" strokeDasharray="4 4" />
          ))}
          {mini.nodes.map((n) => {
            const roomy = mini.w >= 28;
            const dot = Math.min(3.5, mini.h / 4);
            return (
              <g key={n.id} transform={`translate(${n.x} ${n.y})`}>
                <rect width={mini.w} height={mini.h} rx={Math.min(5, mini.h / 4)} fill={color.surfaceRaised} stroke={color.chartCross} />
                <circle cx={roomy ? mini.w * 0.2 : mini.w / 2} cy={mini.h / 2} r={dot} fill={DOT[states.get(n.id) ?? "unknown"]} />
                {roomy && <path d={`M${mini.w * 0.36} ${mini.h / 2}H${mini.w * 0.82}`} stroke={color.edge} strokeWidth={mini.h / 10} strokeLinecap="round" />}
              </g>
            );
          })}
        </svg>
      )}
    </div>
  );
}
