import type { CSSProperties } from "react";

// The card grid, shared by the list and its skeleton.
export const PROJECT_GRID: CSSProperties = {
  display: "grid",
  gridTemplateColumns: "repeat(auto-fill, minmax(300px, 1fr))",
  gap: 16,
  margin: 0,
  padding: 0,
  listStyle: "none",
};
