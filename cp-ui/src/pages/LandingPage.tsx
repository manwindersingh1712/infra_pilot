import { Link } from "react-router-dom";
import { HorizonScene } from "../components/brand/HorizonScene";
import { FinalCall, Questions } from "../components/landing/Closing";
import { Features } from "../components/landing/Features";
import { HowItWorks } from "../components/landing/HowItWorks";
import { LandingFooter, LandingNav } from "../components/landing/LandingNav";
import { Security } from "../components/landing/Security";
import { COLUMN } from "../components/landing/styles";
import { ProductPreview } from "../components/projects/ProductPreview";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { color, font, fontSize, lineHeight, weight } from "../lib/theme";

// Every claim on this page is true of the product today (redesign F9). In
// production the build log is a summary, so nothing promises the full output.
export function LandingPage() {
  return (
    <div style={{ minHeight: "100vh", background: color.bg, color: color.text, fontFamily: font.sans }}>
      <LandingNav />
      <main>
        {/* Taller on a wide window, so the horizon stays under the text. The
            scene starts under the see-through navigation (61 px). */}
        <div style={{ position: "relative", minHeight: "max(680px, 46vw)", marginTop: -61 }}>
          <HorizonScene entrance />
          {/* The clouds fade into the page instead of ending at a line. */}
          <div aria-hidden="true" style={{ position: "absolute", left: 0, right: 0, bottom: 0, height: 72, background: `linear-gradient(transparent, ${color.bg})` }} />
          <div style={{ ...COLUMN, position: "relative", paddingTop: "calc(61px + clamp(72px, 8vw, 150px))" }}>
            <h1 style={{ margin: 0, maxWidth: 600, fontSize: fontSize.display, fontWeight: weight.semibold, letterSpacing: "-0.025em", lineHeight: lineHeight.tight, textWrap: "balance" }}>
              Deploy services and see how they connect
            </h1>
            <p style={{ margin: "18px 0 0", fontSize: 18 }}>Your infrastructure, on one flight deck.</p>
            <p style={{ margin: "8px 0 30px", maxWidth: 560, fontSize: fontSize.lg, lineHeight: 1.6, color: color.text, textWrap: "pretty" }}>
              Infra Pilot builds and runs your apps and databases on your own server.
            </p>
            <div style={{ display: "flex", gap: 10 }}>
              <Link to="/signup" {...buttonLinkProps("primary", "lg")}>Get started</Link>
              <a href="#how-it-works" {...buttonLinkProps("secondary", "lg")}>See how it works</a>
            </div>
          </div>
        </div>

        <div style={{ ...COLUMN, position: "relative", marginTop: -56 }}>
          <ProductPreview />
          <HowItWorks />
          <Features />
          <Security />
          <Questions />
          <FinalCall />
        </div>
      </main>
      <LandingFooter />
    </div>
  );
}
