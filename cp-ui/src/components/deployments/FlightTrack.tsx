import { useState } from "react";
import { color, fontSize, motion, weight } from "../../lib/theme";
import type { DeployStage } from "../../lib/deployStage";
import { PlaneGlyph } from "../brand/PlaneGlyph";

// The centre of waypoint n (1 to 4) in a row of four equal columns.
const centre = (n: number) => `${(n - 0.5) * 25}%`;
const DOT = 12;
const PLANE = 30;
const MID = PLANE / 2; // the line's height inside the track

// FlightTrack draws a deployment's four waypoints, with the plane at the one
// it is at. The plane moves once per stage change (transform only; the
// reduced-motion rule of index.css turns it into a jump). A deployment seen
// going live keeps its plane at Live; one that was live already has none.
export function FlightTrack({ stage, removed = false }: { stage: DeployStage; removed?: boolean }) {
  const moving = stage.state === "running" || stage.state === "waiting";
  const [seenMoving, setSeenMoving] = useState(moving);
  if (moving && !seenMoving) setSeenMoving(true);

  const tone =
    stage.state === "failed" ? color.danger
    : stage.state === "done" ? (removed ? color.textSubtle : color.success)
    : color.info;
  const plane = moving || (stage.state === "done" && seenMoving && !removed);
  const ms = stage.state === "done" ? 600 : motion.slow;

  return (
    <div role="img" aria-label={stage.text} data-testid="flight-track" data-stage={stage.at} data-state={stage.state} style={{ position: "relative" }}>
      <div style={{ position: "absolute", top: MID - 1, left: centre(1), right: centre(1), height: 2, backgroundImage: `linear-gradient(to right, ${color.chartCross} 3px, transparent 3px)`, backgroundSize: "9px 2px" }} />
      <div
        style={{
          position: "absolute", top: MID - 1, left: centre(1), right: centre(1), height: 2, background: tone,
          transform: `scaleX(${(stage.at - 1) / 3})`, transformOrigin: "left", transition: `transform ${ms}ms ${motion.ease}`,
        }}
      />
      <div style={{ position: "relative", display: "grid", gridTemplateColumns: "repeat(4, 1fr)" }}>
        {stage.labels.map((label, i) => {
          const n = i + 1;
          const reached = n <= stage.at;
          const filled = n < stage.at || (n === stage.at && !moving);
          const failed = stage.state === "failed" && n === stage.at;
          return (
            <div key={i} style={{ display: "flex", flexDirection: "column", alignItems: "center", gap: 4 }}>
              <span style={{ height: PLANE, display: "flex", alignItems: "center" }}>
                <span style={{ width: DOT, height: DOT, borderRadius: "50%", border: `2px solid ${reached ? tone : color.borderInput}`, background: filled ? tone : color.surfaceRaised }} />
              </span>
              <span style={{ fontSize: fontSize.md, lineHeight: 1.4, fontWeight: n === stage.at ? weight.medium : weight.regular, color: failed ? color.dangerText : reached ? color.text : color.textSubtle }}>{label}</span>
            </div>
          );
        })}
      </div>
      {plane && (
        // As wide as the track, so 25 % of its width is one waypoint.
        <div style={{ position: "absolute", top: 0, left: 0, width: "100%", pointerEvents: "none", transform: `translateX(${(stage.at - 1) * 25}%)`, transition: `transform ${ms}ms ${motion.ease}` }}>
          <span style={{ position: "absolute", left: centre(1), marginLeft: -MID, width: PLANE, height: PLANE, borderRadius: "50%", background: color.surfaceRaised, display: "flex", alignItems: "center", justifyContent: "center" }}>
            <PlaneGlyph size={24} angle={90} color={moving ? color.infoText : color.successText} />
          </span>
        </div>
      )}
    </div>
  );
}
