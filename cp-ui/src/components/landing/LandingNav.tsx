import { Link } from "react-router-dom";
import { color, fontSize, radius, z } from "../../lib/theme";
import { Logo } from "../brand/Logo";
import { buttonLinkProps } from "../ui/buttonLink";
import { COLUMN } from "./styles";

const ANCHORS = [
  { href: "#how-it-works", label: "How it works" },
  { href: "#features", label: "Features" },
  { href: "#security", label: "Security" },
  { href: "#questions", label: "Questions" },
];

export function LandingNav() {
  return (
    <header className="cp-landing-nav" style={{ position: "sticky", top: 0, zIndex: z.shell, borderBottom: `1px solid ${color.border}` }}>
      <div style={{ ...COLUMN, display: "flex", alignItems: "center", gap: 8, height: 60 }}>
        <Link to="/" aria-label="Infra Pilot home" style={{ display: "flex", borderRadius: radius.md }}><Logo variant="lockup" size={28} /></Link>
        <nav aria-label="On this page" style={{ display: "flex", gap: "clamp(14px, 2vw, 26px)", margin: "0 auto 0 clamp(16px, 3vw, 40px)", fontSize: fontSize.base }}>
          {ANCHORS.map((a) => <a key={a.href} href={a.href} className="cp-link" style={{ padding: "6px 0", borderRadius: radius.sm, whiteSpace: "nowrap" }}>{a.label}</a>)}
        </nav>
        <Link to="/login" {...buttonLinkProps("ghost")}>Sign in</Link>
        <Link to="/signup" {...buttonLinkProps("primary")}>Get started</Link>
      </div>
    </header>
  );
}

export function LandingFooter() {
  const column = { display: "flex", flexDirection: "column", alignItems: "flex-start", gap: 10 } as const;
  return (
    <footer style={{ borderTop: `1px solid ${color.border}`, background: color.canvas }}>
      <div style={{ ...COLUMN, display: "flex", gap: "clamp(40px, 8vw, 110px)", paddingTop: 48, paddingBottom: 48, fontSize: fontSize.base }}>
        <div style={{ marginRight: "auto" }}>
          <Logo variant="lockup" size={26} />
          <p style={{ margin: "16px 0 0", maxWidth: 300, color: color.textMuted }}>A deploy platform that runs on your own server.</p>
          <p style={{ margin: "6px 0 0", fontSize: fontSize.md, color: color.textSubtle }}>MIT License</p>
        </div>
        <nav aria-label="Page sections" style={column}>
          {ANCHORS.map((a) => <a key={a.href} href={a.href} className="cp-link">{a.label}</a>)}
        </nav>
        <nav aria-label="Account" style={column}>
          <Link to="/signup" className="cp-link">Create account</Link>
          <Link to="/login" className="cp-link">Sign in</Link>
        </nav>
      </div>
    </footer>
  );
}
