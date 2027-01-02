import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { color, fontSize, radius, weight } from "../../lib/theme";
import { ChevronDownIcon } from "../brand/icons";
import { PlaneShape } from "../brand/PlaneGlyph";
import { buttonLinkProps } from "../ui/buttonLink";
import { Code, Section } from "./parts";

const QUESTIONS: { q: string; a: ReactNode }[] = [
  { q: "What do I need to run it?", a: "One server with Docker and Docker Compose, and DNS names that point to it: one for the dashboard, one for the API and a wildcard for your apps. HTTPS certificates for the dashboard and the API come from Let's Encrypt." },
  { q: "Do I need a Dockerfile?", a: "No. If the repository has one, it is used. If not, Railpack detects how to build the app. You can also choose the builder in the service's settings." },
  { q: "What happens when a deployment fails?", a: "If a new version of an app fails before the traffic is switched, its container is removed and the version before it keeps serving. The log says what went wrong." },
  { q: "Where is the data of a database kept?", a: "In a Docker volume on your server. It stays when you deploy the database again. Infra Pilot does not make backups, so plan those for your server. When you delete a database, you choose whether its data is erased too." },
  { q: "Can apps and images store files?", a: "Not for long. Only the four database types have a volume. Files that an app or an image writes are lost on the next deployment, so keep them in a database or an outside store." },
  { q: "How do I use private repositories?", a: "The server's owner sets up a GitHub App once. After that you connect your GitHub account and choose the repositories. Public repositories work without it." },
  { q: "How does my app know its port?", a: <>It gets a <Code>PORT</Code> variable, 8080 unless you set another. If it listens on one other port instead, Infra Pilot finds that port and tells you.</> },
];

export function Questions() {
  return (
    <Section id="questions" title="Questions">
      <div style={{ maxWidth: 820, borderTop: `1px solid ${color.borderStrong}` }}>
        {QUESTIONS.map((x) => (
          <details key={x.q} className="cp-faq" style={{ borderBottom: `1px solid ${color.borderStrong}` }}>
            <summary style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 24, padding: "18px 4px", borderRadius: radius.sm, fontSize: fontSize.lg, fontWeight: weight.medium, cursor: "pointer" }}>
              {x.q}
              <span aria-hidden="true" className="cp-faq-mark" style={{ display: "flex", color: color.accentText }}><ChevronDownIcon size={18} /></span>
            </summary>
            <p style={{ margin: 0, maxWidth: 700, padding: "0 4px 22px", fontSize: 15, lineHeight: 1.65, color: color.textMuted }}>{x.a}</p>
          </details>
        ))}
      </div>
    </Section>
  );
}

export function FinalCall() {
  return (
    <section aria-labelledby="start-title" style={{ position: "relative", overflow: "hidden", margin: "112px 0 104px", padding: "60px clamp(28px, 5vw, 64px)", border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, background: color.surface }}>
      <svg aria-hidden="true" viewBox="0 0 560 260" style={{ position: "absolute", right: 0, top: 0, height: "100%", maxWidth: "48%" }}>
        <g fill="none" stroke={color.chartDot} strokeWidth="1.2">
          <circle cx="400" cy="130" r="64" /><circle cx="400" cy="130" r="128" /><path d="M400 0v260M240 130h320" />
        </g>
        <path d="M40 232C190 226 300 190 400 130" fill="none" stroke={color.edge} strokeWidth="1.8" strokeDasharray="6 7" />
        <circle cx="40" cy="232" r="4" fill={color.edge} />
        <PlaneShape x={406} y={126} size={46} angle={58} fill={color.accentText} />
      </svg>
      <div style={{ position: "relative", maxWidth: 440 }}>
        <h2 id="start-title" style={{ margin: 0, fontSize: 32, fontWeight: weight.semibold, letterSpacing: "-0.02em", lineHeight: 1.2, textWrap: "balance" }}>Deploy your first service</h2>
        <p style={{ margin: "12px 0 26px", fontSize: fontSize.lg, lineHeight: 1.6, color: color.textMuted }}>Create an account, start a project and add a repository, an image or a database.</p>
        <div style={{ display: "flex", gap: 10 }}>
          <Link to="/signup" {...buttonLinkProps("primary", "lg")}>Get started</Link>
          <Link to="/login" {...buttonLinkProps("secondary", "lg")}>Sign in</Link>
        </div>
      </div>
    </section>
  );
}
