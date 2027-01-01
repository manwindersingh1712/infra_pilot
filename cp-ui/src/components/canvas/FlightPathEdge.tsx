import { useEffect, useRef, useState } from "react";
import { EdgeLabelRenderer, Position, getBezierPath, useInternalNode, useReactFlow, type Edge, type EdgeProps, type InternalNode } from "@xyflow/react";
import { usePrefersReducedMotion } from "../../hooks/usePrefersReducedMotion";
import { CARD_HEIGHT, CARD_WIDTH, edgeEnds, pointOnPath, type EdgeEnd, type Rect } from "../../lib/canvasLayout";
import type { Flight } from "../../lib/canvasStatus";
import { color, fontSize, radius } from "../../lib/theme";
import { CloseIcon } from "../brand/icons";
import { PlaneShape } from "../brand/PlaneGlyph";

export type FlightEdgeType = Edge<{ flight: Flight | null; name: string; text: string | null }, "flight">;

const POSITION = { left: Position.Left, right: Position.Right, top: Position.Top, bottom: Position.Bottom } as const;
const PLANE_SIZE = 22;

function rectOf(n: InternalNode): Rect {
  return { ...n.internals.positionAbsolute, width: n.measured.width ?? CARD_WIDTH, height: n.measured.height ?? CARD_HEIGHT };
}

function curve(from: EdgeEnd, to: EdgeEnd) {
  return getBezierPath({
    sourceX: from.x, sourceY: from.y, sourcePosition: POSITION[from.side],
    targetX: to.x, targetY: to.y, targetPosition: POSITION[to.side],
  });
}

// FlightPathEdge draws a connection as a dashed flight path between the
// facing sides of two cards. While one of them deploys the path is blue and a
// plane flies to it; otherwise nothing moves. The plane stands for the
// deployment, not for traffic. Hovered or selected, the path has a button
// that deletes the connection.
export function FlightPathEdge({ id, source, target, selected, deletable, data }: EdgeProps<FlightEdgeType>) {
  const a = useInternalNode(source);
  const b = useInternalNode(target);
  const flow = useReactFlow();
  const reduced = usePrefersReducedMotion();
  const [hovered, setHovered] = useState(false);
  // The button lies over the path: leaving one for the other must not hide it.
  const leaving = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(leaving.current), []);
  if (!a || !b) return null;

  function enter() {
    window.clearTimeout(leaving.current);
    setHovered(true);
  }
  function leave() {
    window.clearTimeout(leaving.current);
    leaving.current = window.setTimeout(() => setHovered(false), 150);
  }

  const ends = edgeEnds(rectOf(a), rectOf(b));
  const [path, midX, midY] = curve(ends.source, ends.target);
  const flight = data?.flight ?? null;
  const active = hovered || selected;
  const stroke = active ? color.accent : flight ? color.info : color.edge;
  // The plane always flies along its own path, drawn towards the deploying end.
  const route = flight?.towards === "source" ? curve(ends.target, ends.source)[0] : path;
  const parked = flight?.plane && reduced ? pointOnPath(route, 0.35) : null;
  const at = `translate(-50%, -50%) translate(${midX}px, ${midY}px)`;

  return (
    <>
      <g onMouseEnter={enter} onMouseLeave={leave} data-flight={flight?.towards}>
        <path className="react-flow__edge-interaction" d={path} fill="none" strokeOpacity={0} strokeWidth={16} />
        <path className="cp-edge" d={path} fill="none" stroke={stroke} strokeWidth={1.7} strokeDasharray="6 6" />
        {flight?.plane && !reduced && (
          <g pointerEvents="none" data-plane="moving">
            <PlaneShape size={PLANE_SIZE} angle={90} fill={color.infoText} />
            <animateMotion key={route} path={route} dur="3.6s" repeatCount="indefinite" rotate="auto" keyPoints="0;1" keyTimes="0;1" calcMode="spline" keySplines=".4 0 .4 1" />
          </g>
        )}
        {parked && (
          <g pointerEvents="none" data-plane="parked">
            <PlaneShape x={parked.x} y={parked.y} size={PLANE_SIZE} angle={parked.angle + 90} fill={color.infoText} />
          </g>
        )}
      </g>
      {(active || data?.text) && (
        <EdgeLabelRenderer>
          {active && deletable !== false ? (
            <button
              type="button"
              aria-label={`Delete ${data?.name ?? "connection"}`}
              title="Delete connection"
              className="cp-btn cp-btn--secondary nodrag nopan"
              onMouseEnter={enter}
              onMouseLeave={leave}
              onClick={(e) => {
                e.stopPropagation();
                void flow.deleteElements({ edges: [{ id }] });
              }}
              style={{ position: "absolute", transform: at, pointerEvents: "all", width: 24, height: 24, padding: 0, borderRadius: radius.pill, borderColor: color.accentBorder, zIndex: 1 }}
            >
              <CloseIcon size={13} />
            </button>
          ) : (
            data?.text && (
              <span style={{ position: "absolute", transform: at, padding: "1px 7px", borderRadius: radius.md, border: `1px solid ${color.border}`, background: color.canvas, color: color.textMuted, fontSize: fontSize.xs, maxWidth: 160, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                {data.text}
              </span>
            )
          )}
        </EdgeLabelRenderer>
      )}
    </>
  );
}
