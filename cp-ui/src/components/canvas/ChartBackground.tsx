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
