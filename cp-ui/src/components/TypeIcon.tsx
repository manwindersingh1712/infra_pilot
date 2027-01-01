// Icons of the Plan 4 service types (app, image, postgres, mysql). The
// Node-era types and Redis/MongoDB keep their own icons in ServiceNode and
// ServiceDetailsPanel; this returns null for them (lib/serviceActions.ts
// hasTypeIcon).

import { serviceTypeLabel } from "../lib/serviceActions";

function Db({ size, color, label }: { size: number; color: string; label: string }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" fill="none" aria-label={label}>
      <ellipse cx="16" cy="8" rx="11" ry="4" fill={color} />
      <path d="M5 8v16c0 2.2 4.9 4 11 4s11-1.8 11-4V8c0 2.2-4.9 4-11 4S5 10.2 5 8z" fill={color} opacity="0.75" />
      <path d="M5 16c0 2.2 4.9 4 11 4s11-1.8 11-4" stroke="#fff" strokeOpacity="0.5" strokeWidth="1.2" fill="none" />
    </svg>
  );
}

export function TypeIcon({ type, size = 32 }: { type: string; size?: number }) {
  switch (type) {
    case "app":
      return (
        <svg width={size} height={size} viewBox="0 0 32 32" fill="none" aria-label={serviceTypeLabel(type)}>
          <rect x="3" y="5" width="26" height="22" rx="4" fill="#7c3aed" />
          <path d="M11 13l-4 3 4 3M21 13l4 3-4 3M18 11l-4 10" stroke="#fff" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "image":
      return (
        <svg width={size} height={size} viewBox="0 0 32 32" fill="none" aria-label={serviceTypeLabel(type)}>
          <path d="M16 3l11 6v14l-11 6-11-6V9z" fill="#0ea5e9" />
          <path d="M5 9l11 6 11-6M16 15v14" stroke="#fff" strokeOpacity="0.7" strokeWidth="1.5" />
        </svg>
      );
    case "postgres":
      return <Db size={size} color="#336791" label={serviceTypeLabel(type)} />;
    case "mysql":
      return <Db size={size} color="#00758f" label={serviceTypeLabel(type)} />;
    default:
      return null;
  }
}
