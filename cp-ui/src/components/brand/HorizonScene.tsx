import { useEffect, useId, useRef } from "react";
import { usePrefersReducedMotion } from "../../hooks/usePrefersReducedMotion";
import { motion } from "../../lib/theme";
import { SCENE_STYLE, SkyGradient, Stars, Trail } from "./scenery";
import { makeStars } from "./stars";

const STARS = makeStars(120, 1440, 380, 7);
const CLOUD = "M0 40c8-16 26-18 36-10 6-22 42-28 56-6 14-10 36-4 40 10 14-4 30 0 34 10 16-2 26 2 30 8H-20c2-8 10-12 20-12z";
const CLOUDS = [
  { x: 60, y: 572, s: 1.3, near: false }, { x: 400, y: 566, s: 1, near: false }, { x: 690, y: 574, s: 1.4, near: false },
  { x: -60, y: 604, s: 2, near: true }, { x: 300, y: 610, s: 2.2, near: true }, { x: 720, y: 612, s: 2.3, near: true }, { x: 1120, y: 606, s: 2.2, near: true },
];

// HorizonScene fills its parent (position: relative): the horizon from cruise
// altitude with our own wing in front. Put text on the left half, above the
// horizon. Decorative, and static: with entrance, the plane flies up to its
// place once when the scene appears (not with reduced motion). The offset
// follows the last part of its trail.
export function HorizonScene({ entrance = false }: { entrance?: boolean }) {
  const id = useId();
  const plane = useRef<SVGGElement>(null);
  const reduced = usePrefersReducedMotion();
  useEffect(() => {
    if (!entrance || reduced) return;
    const flight = plane.current?.animate(
      [{ transform: "translate(-210px, 98px)", opacity: 0 }, { opacity: 1, offset: 0.3 }, { transform: "none", opacity: 1 }],
      { duration: 1200, easing: motion.ease },
    );
    return () => flight?.cancel();
  }, [entrance, reduced]);
  return (
    <svg viewBox="0 0 1440 640" preserveAspectRatio="xMidYMax slice" aria-hidden="true" style={SCENE_STYLE}>
      <defs>
        <SkyGradient id={`${id}sky`} />
        <linearGradient id={`${id}earth`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#16324a" />
          <stop offset=".35" stopColor="#0c1728" />
          <stop offset="1" stopColor="#0a101b" />
        </linearGradient>
        <linearGradient id={`${id}wing`} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#3f6079" />
          <stop offset="1" stopColor="#13202f" />
        </linearGradient>
        <linearGradient id={`${id}cloud`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#24465f" />
          <stop offset="1" stopColor="#24465f" stopOpacity="0" />
        </linearGradient>
      </defs>
      <rect width="1440" height="566" fill={`url(#${id}sky)`} />
      <rect y="560" width="1440" height="80" fill="#0a101b" />
      <Stars stars={STARS} />
      <path d="M-60 566Q720 482 1500 566V660H-60z" fill={`url(#${id}earth)`} />
      <path d="M-60 566Q720 482 1500 566" fill="none" stroke="#ffe0cb" strokeWidth="2" />
      {CLOUDS.map((c) => (
        <path key={`${c.x}-${c.y}`} transform={`translate(${c.x} ${c.y}) scale(${c.s})`} fill={`url(#${id}cloud)`} opacity={c.near ? 0.55 : 0.8} d={CLOUD} />
      ))}
      <Trail id={`${id}trail`} d="M520 430Q780 350 1030 226" x={1052} y={214} size={50} angle={62} planeRef={plane} />
      {/* our wing, its tip turned up, with the green starboard light */}
      <path d="M1440 500C1330 520 1230 530 1138 528L1112 474l-9 2 5 62c90 24 220 40 332 102z" fill={`url(#${id}wing)`} />
      <path d="M1440 500C1330 520 1230 530 1138 528L1112 474" fill="none" stroke="#9cc3d8" strokeWidth="1.5" opacity=".8" />
      <path d="M1440 590C1340 560 1240 545 1150 538" stroke="#0a101b" strokeWidth="1.5" opacity=".5" fill="none" />
      <circle cx="1107" cy="474" r="10" fill="#7fe0b4" opacity=".2" />
      <circle cx="1107" cy="474" r="3.5" fill="#7fe0b4" />
    </svg>
  );
}
