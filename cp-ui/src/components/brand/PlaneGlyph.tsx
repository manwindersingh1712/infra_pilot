import { PLANE_PATH } from "./plane";

// PlaneGlyph is the plane as its own <svg>, nose up (rotate it with style).
export function PlaneGlyph({ size = 22, color = "currentColor", angle = 0 }: { size?: number; color?: string; angle?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-hidden="true" style={{ display: "block", flexShrink: 0, transform: angle ? `rotate(${angle}deg)` : undefined }}>
      <path d={PLANE_PATH} fill={color} />
    </svg>
  );
}

// PlaneShape is the plane inside another <svg>, centred on x, y. angle 0 is
// nose up. For animateMotion with rotate="auto" use x=0 y=0 angle=90 inside
// the moving <g>: SVG calls "right" forward.
export function PlaneShape({ x = 0, y = 0, size = 22, angle = 0, fill }: { x?: number; y?: number; size?: number; angle?: number; fill: string }) {
  return <path d={PLANE_PATH} fill={fill} transform={`translate(${x} ${y}) rotate(${angle}) scale(${size / 32}) translate(-16 -16)`} />;
}
