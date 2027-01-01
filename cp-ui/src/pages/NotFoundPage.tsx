import { Link } from "react-router-dom";
import { EmptyArt } from "../components/brand/EmptyArt";
import { Logo } from "../components/brand/Logo";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { EmptyState } from "../components/ui/states";
import { color, font, radius } from "../lib/theme";

// NotFoundPage answers every address without a route (redesign F10).
export function NotFoundPage() {
  return (
    <div style={{ minHeight: "100vh", display: "flex", flexDirection: "column", background: color.bg, fontFamily: font.sans }}>
      <header style={{ padding: 24 }}>
        <Link to="/" style={{ display: "inline-flex", borderRadius: radius.md }}>
          <Logo variant="lockup" size={30} />
        </Link>
      </header>
      <main style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center", paddingBottom: 120 }}>
        <EmptyState
          headingLevel="h1"
          art={<EmptyArt kind="notFound" width={220} />}
          title="Page not found"
          detail="This address is not on the chart."
          action={<Link to="/projects" {...buttonLinkProps("secondary")}>Back to projects</Link>}
        />
      </main>
    </div>
  );
}
