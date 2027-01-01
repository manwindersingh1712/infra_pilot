import { useEffect, useRef, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { HorizonScene } from "../components/brand/HorizonScene";
import { BranchIcon, ChevronRightIcon, DatabaseIcon, LockIcon } from "../components/brand/icons";
import { Logo } from "../components/brand/Logo";
import { PLANE_PATH } from "../components/brand/plane";
import { ProductPreview } from "../components/projects/ProductPreview";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { usePrefersReducedMotion } from "../hooks/usePrefersReducedMotion";
import { color, font, fontSize, layout, lineHeight, motion, radius, weight } from "../lib/theme";

// Each of these is true of the product today (redesign F9). In production the
// build log is a summary, so nothing here promises the full build output.
const FEATURES: { icon: ReactNode; title: string; text: ReactNode }[] = [
  {
    icon: <BranchIcon size={20} />,
    title: "From a repository or an image",
    text: "Point a service at a public Git repository. Infra Pilot builds it with its Dockerfile, or detects how to build it when there is none. Public Docker images run as they are.",
  },
  {
    icon: <DatabaseIcon size={20} />,
    title: "Databases with a data volume",
    text: "Add Postgres, MySQL, Redis or MongoDB. Each one gets a generated password, and a volume that keeps its data when you deploy it again.",
  },
  {
    icon: <LockIcon size={20} />,
    title: "Private network, encrypted variables",
    text: (
      <>
        Services of a project reach each other by private name. Variables are stored encrypted, and one can refer to another service:{" "}
        <code style={{ fontFamily: font.mono, fontSize: fontSize.md, color: color.accentText, whiteSpace: "nowrap" }}>{"${{db.DATABASE_URL}}"}</code>
      </>
    ),
  },
  {
    icon: <ChevronRightIcon size={20} />,
    title: "Live build and deploy logs",
    text: "Follow a deployment from its build to the running app, and keep reading what the app prints as it arrives.",
  },
];

// usePlaneEntrance flies the scene's plane up to its place once. The offset
// follows the last part of the trail the scene already shows.
function usePlaneEntrance() {
  const ref = useRef<HTMLDivElement>(null);
  const reduced = usePrefersReducedMotion();
  useEffect(() => {
    const plane = ref.current?.querySelector(`path[d="${PLANE_PATH}"]`);
    if (!plane || reduced) return;
    const flight = plane.animate([{ translate: "-210px 98px", opacity: 0 }, { opacity: 1, offset: 0.3 }, { translate: "0 0", opacity: 1 }], { duration: 1200, easing: motion.ease });
    return () => flight.cancel();
  }, [reduced]);
  return ref;
}

const COLUMN = { width: "100%", maxWidth: layout.page + 64, margin: "0 auto", padding: "0 32px" } as const;

export function LandingPage() {
  const scene = usePlaneEntrance();
  return (
    <div style={{ minHeight: "100vh", background: color.bg, color: color.text, fontFamily: font.sans }}>
      {/* Taller on a wide window, so the horizon stays under the text. */}
      <div style={{ position: "relative", minHeight: "max(680px, 46vw)", display: "flex", flexDirection: "column" }}>
        <div ref={scene}><HorizonScene /></div>
        {/* The clouds fade into the page instead of ending at a line. */}
        <div aria-hidden="true" style={{ position: "absolute", left: 0, right: 0, bottom: 0, height: 72, background: `linear-gradient(transparent, ${color.bg})` }} />
        <header style={{ ...COLUMN, position: "relative", display: "flex", alignItems: "center", gap: 8, paddingTop: 22 }}>
          <Link to="/" style={{ display: "flex", marginRight: "auto", borderRadius: radius.md }}><Logo variant="lockup" size={32} /></Link>
          <Link to="/login" {...buttonLinkProps("ghost")}>Sign in</Link>
          <Link to="/signup" {...buttonLinkProps("secondary")}>Create account</Link>
        </header>
        <main style={{ ...COLUMN, position: "relative", paddingTop: "clamp(72px, 8vw, 150px)" }}>
          <h1 style={{ margin: 0, maxWidth: 600, fontSize: fontSize.display, fontWeight: weight.semibold, letterSpacing: "-0.025em", lineHeight: lineHeight.tight, textWrap: "balance" }}>
            Deploy services and see how they connect
          </h1>
          <p style={{ margin: "18px 0 30px", fontSize: 18, color: color.text }}>Your infrastructure, on one flight deck.</p>
          <div style={{ display: "flex", gap: 10 }}>
            <Link to="/signup" {...buttonLinkProps("primary", "lg")}>Get started</Link>
            <Link to="/login" {...buttonLinkProps("secondary", "lg")}>Sign in</Link>
          </div>
        </main>
      </div>

      <div style={{ ...COLUMN, position: "relative", marginTop: -56 }}>
        <ProductPreview />
        <section aria-labelledby="features" style={{ padding: "96px 0 104px" }}>
          <h2 id="features" style={{ margin: "0 0 36px", fontSize: 30, fontWeight: weight.semibold, letterSpacing: "-0.015em", lineHeight: 1.25 }}>What you can do with it</h2>
          <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(420px, 1fr))", gap: "40px 64px" }}>
            {FEATURES.map((f) => (
              <div key={f.title} style={{ display: "flex", gap: 16 }}>
                <span aria-hidden="true" style={{ display: "grid", placeItems: "center", width: 38, height: 38, flexShrink: 0, border: `1px solid ${color.borderStrong}`, borderRadius: 10, background: color.surface, color: color.accentText }}>{f.icon}</span>
                <div>
                  <h3 style={{ margin: "0 0 6px", fontSize: fontSize.lg, fontWeight: weight.semibold }}>{f.title}</h3>
                  <p style={{ margin: 0, maxWidth: 460, fontSize: 15, lineHeight: 1.6, color: color.textMuted, textWrap: "pretty" }}>{f.text}</p>
                </div>
              </div>
            ))}
          </div>
        </section>
      </div>

      <footer style={{ borderTop: `1px solid ${color.border}` }}>
        <div style={{ ...COLUMN, display: "flex", alignItems: "center", gap: 24, minHeight: 84, fontSize: fontSize.md }}>
          <span style={{ marginRight: "auto" }}><Logo variant="lockup" size={24} /></span>
          <Link to="/login" className="cp-link">Sign in</Link>
          <Link to="/signup" className="cp-link">Create account</Link>
        </div>
      </footer>
    </div>
  );
}
