import { useId } from "react";
import { SCENE_STYLE, SkyGradient, Stars, Trail } from "./scenery";
import { makeStars } from "./stars";

const STARS = makeStars(90, 1240, 260, 11);
const CENTER = 620;
// Edge lights and centre line, closer together towards the horizon.
const EDGE_LIGHTS = Array.from({ length: 13 }, (_, i) => {
  const t = Math.pow(i / 12, 2.1);
  return { y: 392 + t * 340, half: 14 + t * 560, r: 1 + t * 4.5 };
});
const DASHES = Array.from({ length: 8 }, (_, i) => {
  const top = Math.pow(i / 8, 2) * 330 + 396;
  const bottom = Math.pow((i + 0.5) / 8, 2) * 330 + 396;
  return { top, bottom, halfTop: (top - 392) * 0.02 + 0.6, halfBottom: (bottom - 392) * 0.02 + 0.6 };
});

// RunwayScene fills its parent (position: relative): lined up on a runway at
// dusk, with the airfield buildings on the horizon and the approach lights
// showing "on glide path" (two white, two red). The middle is free for a card
// of about 400 px. Static and decorative.
export function RunwayScene() {
  const id = useId();
  return (
    <svg viewBox="0 0 1240 720" preserveAspectRatio="xMidYMid slice" aria-hidden="true" style={SCENE_STYLE}>
      <defs>
        <SkyGradient id={`${id}sky`} />
        <linearGradient id={`${id}rwy`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#1b2c40" />
          <stop offset="1" stopColor="#0d1624" />
        </linearGradient>
      </defs>
      <rect width="1240" height="394" fill={`url(#${id}sky)`} />
      <Stars stars={STARS} />
      <rect y="390" width="1240" height="330" fill="#0c1728" />
      {/* hangars, terminal and control tower, far away */}
      <g fill="#14273a">
        <path d="M0 391v-7h96v-9q22-9 44 0v9h6v-9q22-9 44 0v16zM858 391v-10h64v-6h118v6h34v10zM1150 391v-8h90v8z" />
        <path d="M1086 391v-34h-5l-3-10h22l-3 10h-5v34zM1088 347v-5h2v-7h1.5v7h1.5v5z" />
      </g>
      <g fill="#ffd9a8" opacity=".75">
        <path d="M1080 350h18v2.6h-18zM930 380h3v2h-3zM942 380h3v2h-3zM954 380h3v2h-3zM972 380h3v2h-3zM996 380h3v2h-3zM1008 380h3v2h-3zM116 384h3v2h-3zM166 384h3v2h-3z" />
      </g>
      <circle cx="1090.8" cy="334" r="1.6" fill="#f2616b" />
      <path d="M0 391H1240" stroke="#ffd2b8" strokeWidth="2" opacity=".8" />
      <path d="M608 392H632L1290 740H-50z" fill={`url(#${id}rwy)`} />
      {DASHES.map((d) => (
        <path key={d.top} d={`M${CENTER - d.halfTop} ${d.top}H${CENTER + d.halfTop}L${CENTER + d.halfBottom} ${d.bottom}H${CENTER - d.halfBottom}z`} fill="#c9d8e6" opacity=".55" />
      ))}
      {EDGE_LIGHTS.flatMap((l) => [-1, 1].map((side) => (
        <g key={`${l.y}${side}`}>
          <circle cx={CENTER + side * l.half} cy={l.y} r={l.r * 2.8} fill="#ffe3c2" opacity=".14" />
          <circle cx={CENTER + side * l.half} cy={l.y} r={l.r} fill="#fff3e0" />
        </g>
      )))}
      {[0, 1, 2, 3].map((i) => (
        <circle key={i} cx={350 + i * 15} cy="470" r="3.6" fill={i < 2 ? "#ffffff" : "#f2616b"} />
      ))}
      <Trail id={`${id}trail`} d="M780 190Q900 150 1010 96" x={1026} y={88} size={32} angle={64} />
    </svg>
  );
}
