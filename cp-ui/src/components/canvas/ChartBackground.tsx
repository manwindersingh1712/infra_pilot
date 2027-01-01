import { Background, BackgroundVariant } from "@xyflow/react";
import { color } from "../../lib/theme";

// ChartGrid: dots every 24 px and a small cross every 120 px. Both move with
// the canvas.
export function ChartGrid() {
  return (
    <>
      <Background id="chart-dots" variant={BackgroundVariant.Dots} gap={24} size={1.6} color={color.chartDot} />
      <Background id="chart-crosses" variant={BackgroundVariant.Cross} gap={120} size={7} color={color.chartCross} />
    </>
  );
}

const TICKS = Array.from({ length: 36 }, (_, i) => i);

// CompassRose is the chart's compass, fixed in the bottom right corner behind
// the services. Static and decorative.
export function CompassRose() {
  return (
    <svg width={340} height={340} viewBox="-170 -170 340 340" aria-hidden="true" fill="none" stroke={color.chartCross} style={{ position: "absolute", right: -40, bottom: -50, opacity: 0.5, pointerEvents: "none" }}>
      <circle r="150" />
      <circle r="104" strokeDasharray="2 7" />
      {TICKS.map((i) => <path key={i} d={`M0 -150v${i % 9 ? 6 : 14}`} transform={`rotate(${i * 10})`} />)}
      <path d="M0 -122l7 14h-14z" fill={color.chartCross} stroke="none" />
    </svg>
  );
}
