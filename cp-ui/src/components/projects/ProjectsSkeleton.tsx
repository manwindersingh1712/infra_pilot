import { useEffect, useState } from "react";
import { MINI } from "../../lib/projectsView";
import { color, radius } from "../../lib/theme";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { PROJECT_GRID } from "./grid";

// ProjectsSkeleton has the shape of the cards. It shows after 200 ms, so a
// quick load does not flash.
export function ProjectsSkeleton() {
  const [shown, setShown] = useState(false);
  useEffect(() => {
    const t = setTimeout(() => setShown(true), 200);
    return () => clearTimeout(t);
  }, []);
  return (
    <SkeletonGroup label="Loading projects…">
      {shown && (
        <div className="cp-fade" style={PROJECT_GRID}>
          {[0, 1, 2].map((k) => (
            <div key={k} style={{ overflow: "hidden", border: `1px solid ${color.border}`, borderRadius: radius.xl, background: color.surface }}>
              <Skeleton height={MINI.height} radius={0} />
              <div style={{ display: "grid", gap: 9, padding: "17px 16px 18px" }}>
                <Skeleton width={130} height={14} />
                <Skeleton width={210} height={12} />
              </div>
            </div>
          ))}
        </div>
      )}
    </SkeletonGroup>
  );
}
