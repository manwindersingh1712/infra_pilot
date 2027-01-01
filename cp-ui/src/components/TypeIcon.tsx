import type { ReactNode } from "react";
import { serviceTypeLabel } from "../lib/serviceActions";

// TypeIcon draws every service type on one 32 grid, in its product's usual
// colour but as our own drawing, not the vendor's logo. An unknown type gets
// a neutral box. (Redesign Wave 1 removes the older copies for Redis, MongoDB
// and the legacy types from ServiceNode and ServiceDetailsPanel.)
const WHITE = { stroke: "#eef3f9", strokeWidth: 2, strokeLinecap: "round", strokeLinejoin: "round", fill: "none" } as const;

const tile = (fill: string, mark: ReactNode) => (
  <>
    <rect x="3" y="4" width="26" height="24" rx="5" fill={fill} />
    {mark}
  </>
);

const cylinder = (fill: string, mark?: ReactNode) => (
  <>
    <ellipse cx="16" cy="7.5" rx="11" ry="4" fill={fill} />
    <path d="M5 10.5v14c0 2.2 4.9 4 11 4s11-1.8 11-4v-14c0 2.2-4.9 4-11 4s-11-1.8-11-4z" fill={fill} opacity=".72" />
    {mark}
  </>
);

function drawing(type: string): ReactNode {
  switch (type) {
    case "app":
      return tile("#1f5f78", <path d="M12 12l-4 4 4 4M20 12l4 4-4 4" {...WHITE} />);
    case "image":
      return (
        <>
          <path d="M16 3l11.5 6.3v13.4L16 29 4.5 22.7V9.3z" fill="#1f7fb8" />
          <path d="M5 9.6l11 6 11-6M16 15.6V28.5" {...WHITE} strokeWidth="1.6" opacity=".85" />
        </>
      );
    case "postgres":
      return cylinder("#4a86b8");
    case "mysql":
      return cylinder("#1c94a8", <path d="M10 21.5c2-2.4 4 2.4 6 0s4 2.4 6 0" {...WHITE} strokeWidth="1.7" />);
    case "redis":
      return cylinder("#c6453a", <path d="M17.2 16.5l-3.4 4.3h4.4l-3.4 4.2" {...WHITE} strokeWidth="1.7" />);
    case "mongodb":
      return cylinder("#3c9f5c", <path d="M16 16.5c3 2.6 3 5.4 0 7.6-3-2.2-3-5 0-7.6zM16 21v5" {...WHITE} strokeWidth="1.7" />);
    case "docker":
      return tile("#1a7fb5", <path d="M8 18h16c-.8 3.4-3.6 5-8 5s-7.2-1.6-8-5zM10.5 14.5h2M15 14.5h2M19.5 14.5h2M15 11h2" {...WHITE} />);
    case "nodejs":
      return (
        <>
          <path d="M16 3l11.5 6.5v13L16 29 4.5 22.5v-13z" fill="#4b8a3f" />
          <path d="M12 20.5v-9l8 9v-9" {...WHITE} />
        </>
      );
    case "nextjs":
      return (
        <>
          <circle cx="16" cy="16" r="12.5" fill="#05080e" stroke="#66788f" />
          <path d="M12 21v-10l8.5 11M20 11v6.5" {...WHITE} />
        </>
      );
    case "react":
      return (
        <g fill="none" stroke="#5cc8e6" strokeWidth="1.7">
          <ellipse cx="16" cy="16" rx="12.5" ry="4.8" />
          <ellipse cx="16" cy="16" rx="12.5" ry="4.8" transform="rotate(60 16 16)" />
          <ellipse cx="16" cy="16" rx="12.5" ry="4.8" transform="rotate(120 16 16)" />
          <circle cx="16" cy="16" r="2.2" fill="#5cc8e6" stroke="none" />
        </g>
      );
    default:
      return tile("#33455c", <path d="M10 13h12M10 19h7" {...WHITE} />);
  }
}

export function TypeIcon({ type, size = 32 }: { type: string; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" role="img" aria-label={serviceTypeLabel(type)} style={{ display: "block", flexShrink: 0 }}>
      {drawing(type)}
    </svg>
  );
}
