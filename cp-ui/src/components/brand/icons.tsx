import type { ReactNode } from "react";

// One icon set: a 24 grid, 1.7 stroke, drawn for Infra Pilot. Always
// decorative (aria-hidden); the control around an icon has the name.
export interface IconProps {
  size?: number;
}

function Glyph({ size = 18, children }: IconProps & { children: ReactNode }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ flexShrink: 0 }}>
      {children}
    </svg>
  );
}

// Navigation
export const CanvasIcon = (p: IconProps) => <Glyph {...p}><rect x="9" y="3" width="6" height="5" rx="1" /><rect x="3" y="16" width="6" height="5" rx="1" /><rect x="15" y="16" width="6" height="5" rx="1" /><path d="M12 8v4M6 16v-4h12v4" /></Glyph>;
export const ProjectsIcon = (p: IconProps) => <Glyph {...p}><rect x="4" y="4" width="7" height="7" rx="1.5" /><rect x="13" y="4" width="7" height="7" rx="1.5" /><rect x="4" y="13" width="7" height="7" rx="1.5" /><rect x="13" y="13" width="7" height="7" rx="1.5" /></Glyph>;
export const BracesIcon = (p: IconProps) => <Glyph {...p}><path d="M8 4c-3 0-2 4-2 5s-1 3-3 3c2 0 3 2 3 3s-1 5 2 5M16 4c3 0 2 4 2 5s1 3 3 3c-2 0-3 2-3 3s1 5-2 5" /></Glyph>;
export const SearchIcon = (p: IconProps) => <Glyph {...p}><circle cx="11" cy="11" r="6.5" /><path d="M16 16l4.5 4.5" /></Glyph>;
export const SignOutIcon = (p: IconProps) => <Glyph {...p}><path d="M10 4H6a1.5 1.5 0 0 0-1.5 1.5v13A1.5 1.5 0 0 0 6 20h4M15 8l4 4-4 4M19 12H10" /></Glyph>;

export const WorkspaceIcon = (p: IconProps) => <Glyph {...p}><path d="M12 3.5l8.5 4.5-8.5 4.5L3.5 8zM3.5 12.5L12 17l8.5-4.5M3.5 16.5L12 21l8.5-4.5" /></Glyph>;
export const SettingsIcon = (p: IconProps) => <Glyph {...p}><path d="M4 7h9M17 7h3M4 17h3M11 17h9" /><circle cx="15" cy="7" r="2" /><circle cx="9" cy="17" r="2" /></Glyph>;

// Marks
export const CloseIcon = (p: IconProps) => <Glyph {...p}><path d="M6 6l12 12M18 6L6 18" /></Glyph>;
export const PlusIcon = (p: IconProps) => <Glyph {...p}><path d="M12 5v14M5 12h14" /></Glyph>;
export const MinusIcon = (p: IconProps) => <Glyph {...p}><path d="M5 12h14" /></Glyph>;
export const CheckIcon = (p: IconProps) => <Glyph {...p}><path d="M5 12.5l4.5 4.5L19 7" /></Glyph>;
export const InfoIcon = (p: IconProps) => <Glyph {...p}><circle cx="12" cy="12" r="8.5" /><path d="M12 11v5M12 8h.01" /></Glyph>;
export const WarningIcon = (p: IconProps) => <Glyph {...p}><path d="M12 4l8.5 15h-17zM12 10v4M12 16.5h.01" /></Glyph>;
export const MoreIcon = ({ size = 18 }: IconProps) => <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" style={{ flexShrink: 0 }}><circle cx="12" cy="5.5" r="1.5" /><circle cx="12" cy="12" r="1.5" /><circle cx="12" cy="18.5" r="1.5" /></svg>;
export const ChevronDownIcon = (p: IconProps) => <Glyph {...p}><path d="M6 9l6 6 6-6" /></Glyph>;
export const ChevronRightIcon = (p: IconProps) => <Glyph {...p}><path d="M9 6l6 6-6 6" /></Glyph>;
export const ArrowDownIcon = (p: IconProps) => <Glyph {...p}><path d="M12 5v14M6 13l6 6 6-6" /></Glyph>;
export const ExternalLinkIcon = (p: IconProps) => <Glyph {...p}><path d="M9 15L20 4M13 4h7v7M18 14v5H5V6h5" /></Glyph>;

// Actions
export const CopyIcon = (p: IconProps) => <Glyph {...p}><rect x="8.5" y="8.5" width="11" height="11" rx="2" /><path d="M15.5 8.5v-2a2 2 0 0 0-2-2h-7a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h2" /></Glyph>;
export const DownloadIcon = (p: IconProps) => <Glyph {...p}><path d="M12 4v11M7 11l5 5 5-5M5 20h14" /></Glyph>;
export const EditIcon = (p: IconProps) => <Glyph {...p}><path d="M5 19l1-4L16.5 4.5l3 3L9 18zM14 7l3 3" /></Glyph>;
export const TrashIcon = (p: IconProps) => <Glyph {...p}><path d="M4.5 7h15M9.5 7V4.5h5V7M6.5 7l1 12.5h9l1-12.5M10.5 11v5M13.5 11v5" /></Glyph>;
export const EyeIcon = (p: IconProps) => <Glyph {...p}><path d="M2.5 12C5 7.5 8.3 5.5 12 5.5s7 2 9.5 6.5c-2.5 4.5-5.8 6.5-9.5 6.5S5 16.5 2.5 12z" /><circle cx="12" cy="12" r="2.8" /></Glyph>;
export const EyeOffIcon = (p: IconProps) => <Glyph {...p}><path d="M6 7.5C4.7 8.6 3.5 10.1 2.5 12c2.5 4.5 5.8 6.5 9.5 6.5 1.6 0 3.1-.4 4.5-1.1M10 5.7c.7-.1 1.3-.2 2-.2 3.7 0 7 2 9.5 6.5-.6 1.1-1.3 2.1-2.1 2.9M4 4l16 16" /></Glyph>;
export const WrapIcon = (p: IconProps) => <Glyph {...p}><path d="M4 6h16M4 12h12.5a3.5 3.5 0 0 1 0 7H12M14.5 16.5L12 19l2.5 2.5M4 18h4" /></Glyph>;
export const FitIcon = (p: IconProps) => <Glyph {...p}><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" /></Glyph>;
export const ArrangeIcon = (p: IconProps) => <Glyph {...p}><rect x="3.5" y="9" width="6" height="6" rx="1" /><rect x="14.5" y="3.5" width="6" height="6" rx="1" /><rect x="14.5" y="14.5" width="6" height="6" rx="1" /><path d="M9.5 12H12M14.5 6.5H12v11h2.5" /></Glyph>;

// Things
export const VolumeIcon = (p: IconProps) => <Glyph {...p}><rect x="3" y="12" width="18" height="7" rx="2" /><path d="M5 12l2-7h10l2 7M7 15.5h.1" /></Glyph>;
export const DatabaseIcon = (p: IconProps) => <Glyph {...p}><ellipse cx="12" cy="6" rx="7" ry="2.7" /><path d="M5 6v12c0 1.5 3.1 2.7 7 2.7s7-1.2 7-2.7V6M5 12c0 1.5 3.1 2.7 7 2.7s7-1.2 7-2.7" /></Glyph>;
export const ImageIcon = (p: IconProps) => <Glyph {...p}><path d="M12 3.5l7.5 4.2v8.6L12 20.5l-7.5-4.2V7.7zM4.5 7.7L12 12l7.5-4.3M12 12v8.5" /></Glyph>;
export const EmptyServiceIcon = (p: IconProps) => <Glyph {...p}><rect x="4" y="5" width="16" height="14" rx="3" strokeDasharray="3 3" /></Glyph>;
export const BranchIcon = (p: IconProps) => <Glyph {...p}><circle cx="7" cy="5.5" r="2" /><circle cx="7" cy="18.5" r="2" /><circle cx="17" cy="8.5" r="2" /><path d="M7 7.5v9M17 10.5c0 3.5-6 3-9.3 6.1" /></Glyph>;
export const LinkIcon = (p: IconProps) => <Glyph {...p}><path d="M10 14a4 4 0 0 0 5.7 0l3-3A4 4 0 0 0 13 5.3l-1.2 1.2M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1.2-1.2" /></Glyph>;
export const ShareIcon = (p: IconProps) => <Glyph {...p}><circle cx="9" cy="8" r="3.5" /><path d="M2.5 20c.4-3.6 3-5.5 6.5-5.5 1.5 0 2.8.3 3.9 1M18 13v7M14.5 16.5h7" /></Glyph>;
export const LockIcon = (p: IconProps) => <Glyph {...p}><rect x="5" y="10.5" width="14" height="9.5" rx="2" /><path d="M8 10.5V8a4 4 0 0 1 8 0v2.5" /></Glyph>;
// GitHub's own mark (Octicons, MIT), for links to GitHub only.
export const GitHubMark = ({ size = 18 }: IconProps) => <svg width={size} height={size} viewBox="0 0 16 16" fill="currentColor" aria-hidden="true" style={{ flexShrink: 0 }}><path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0 0 16 8c0-4.42-3.58-8-8-8z" /></svg>;
