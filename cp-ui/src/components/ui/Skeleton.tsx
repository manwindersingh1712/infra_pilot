import { useEffect, useState, type ReactNode } from "react";
import { color, radius as r } from "../../lib/theme";

// Skeleton is one placeholder block, shaped like the content it stands for.
export function Skeleton({ width = "100%", height = 14, radius = r.md }: { width?: number | string; height?: number | string; radius?: number }) {
  return <div aria-hidden="true" style={{ width, height, borderRadius: radius, background: color.surfaceRaised, animation: "cp-skeleton 1.4s ease-in-out infinite" }} />;
}

// SkeletonGroup announces the wait once ("Loading projects…") and shows its
// blocks after 200 ms, so a fast answer never flashes them.
export function SkeletonGroup({ label, children }: { label: string; children: ReactNode }) {
  const [late, setLate] = useState(false);
  useEffect(() => {
    const t = setTimeout(() => setLate(true), 200);
    return () => clearTimeout(t);
  }, []);
  return (
    <div role="status">
      <span className="sr-only">{label}</span>
      {late && children}
    </div>
  );
}
