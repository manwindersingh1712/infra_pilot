import { useEffect, useState } from "react";
import { CARD_HEIGHT, CARD_WIDTH } from "../../lib/canvasLayout";
import { color, radius } from "../../lib/theme";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { CompassRose } from "./ChartBackground";

const CARDS = [{ x: -400, y: -54 }, { x: -60, y: -160 }, { x: -60, y: 40 }];

// CanvasSkeleton: three cards on the chart while the project loads. Nothing
// shows for the first 200 ms, so a fast load does not flash.
export function CanvasSkeleton() {
  const [late, setLate] = useState(false);
  useEffect(() => {
    const t = setTimeout(() => setLate(true), 200);
    return () => clearTimeout(t);
  }, []);
  return (
    <div style={{ position: "relative", height: "100%", overflow: "hidden", backgroundImage: `radial-gradient(${color.chartDot} 0.8px, transparent 0.8px)`, backgroundSize: "24px 24px" }}>
      <CompassRose />
      {late && (
        <SkeletonGroup label="Loading project…">
          <div style={{ position: "absolute", left: "50%", top: "50%", marginLeft: 110 }}>
            {CARDS.map((c) => (
              <div key={`${c.x},${c.y}`} style={{ position: "absolute", left: c.x, top: c.y, width: CARD_WIDTH, height: CARD_HEIGHT, boxSizing: "border-box", padding: 16, border: `1px solid ${color.border}`, borderRadius: radius.xl, background: color.surface }}>
                <div style={{ display: "flex", gap: 12 }}>
                  <Skeleton width={26} height={26} />
                  <div style={{ flex: 1, display: "grid", gap: 8 }}>
                    <Skeleton width="55%" height={13} />
                    <Skeleton width="80%" height={10} />
                  </div>
                </div>
                <div style={{ marginTop: 26 }}><Skeleton width={72} height={11} /></div>
              </div>
            ))}
          </div>
        </SkeletonGroup>
      )}
    </div>
  );
}
