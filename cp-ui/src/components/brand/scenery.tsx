import { PlaneShape } from "./PlaneGlyph";

// The sky shared by HorizonScene and RunwayScene. Plain SVG without filters;
// dawn (theme color.dawn) appears here and nowhere else.
export function SkyGradient({ id }: { id: string }) {
  return (
    <linearGradient id={id} x1="0" y1="0" x2="0" y2="1">
      <stop offset="0" stopColor="#0a101b" />
      <stop offset=".5" stopColor="#12263c" />
      <stop offset=".8" stopColor="#27516b" />
      <stop offset=".93" stopColor="#7a7f86" />
      <stop offset="1" stopColor="#f0a27c" />
    </linearGradient>
  );
}

// Stars are the same on every render: a small seeded generator places them,
// fading towards the horizon. Call makeStars once, outside the component.
export interface Star {
  x: number;
  y: number;
  r: number;
  o: number;
}

export function Stars({ stars }: { stars: Star[] }) {
  return (
    <g fill="#dcecf8">
      {stars.map((p, i) => (
        <circle key={i} cx={p.x.toFixed(1)} cy={p.y.toFixed(1)} r={p.r.toFixed(2)} opacity={p.o.toFixed(2)} />
      ))}
    </g>
  );
}

// A plane with the trail it has just drawn.
export function Trail({ id, d, x, y, size, angle }: { id: string; d: string; x: number; y: number; size: number; angle: number }) {
  return (
    <>
      <linearGradient id={id} x1="0" x2="1">
        <stop offset="0" stopColor="#b9ecf7" stopOpacity="0" />
        <stop offset="1" stopColor="#b9ecf7" stopOpacity=".8" />
      </linearGradient>
      <path d={d} fill="none" stroke={`url(#${id})`} strokeWidth="2" />
      <PlaneShape x={x} y={y} size={size} angle={angle} fill="#e6f6fb" />
    </>
  );
}

export const SCENE_STYLE = { position: "absolute", inset: 0, width: "100%", height: "100%", display: "block" } as const;
