import type { ReactNode } from "react";
import { color, fontSize, radius, weight } from "../../lib/theme";
import { BranchIcon, CanvasIcon, DatabaseIcon, ImageIcon } from "../brand/icons";
import { PlaneShape } from "../brand/PlaneGlyph";
import { StatusBadge } from "../StatusBadge";
import { Section } from "./parts";

const chip = { display: "inline-flex", alignItems: "center", gap: 7, padding: "5px 10px", border: `1px solid ${color.border}`, borderRadius: radius.md, background: color.surfaceRaised, fontSize: fontSize.md, color: color.textMuted } as const;

const STEPS: { title: string; text: string; detail: ReactNode }[] = [
  {
    title: "Connect a source",
    text: "Pick a GitHub repository, paste a public Git URL, name a public Docker image, or add a database.",
    detail: (
      <>
        <span style={chip}><BranchIcon size={15} />Repository</span>
        <span style={chip}><ImageIcon size={15} />Image</span>
        <span style={chip}><DatabaseIcon size={15} />Database</span>
      </>
    ),
  },
  {
    title: "Infra Pilot builds it",
    text: "A repository is built with its Dockerfile, or with Railpack when there is none. An image is pulled as it is.",
    detail: <StatusBadge tone="pending" label="Building" />,
  },
  {
    title: "It goes live",
    text: "The new container has to answer a health check. Then the service's web address points to it.",
    detail: <><StatusBadge tone="success" label="Active" /><span style={chip}><CanvasIcon size={15} />Shown on the canvas</span></>,
  },
];

export function HowItWorks() {
  return (
    <Section id="how-it-works" title="From source to running service in three steps">
      {/* A flight path over the three cards. */}
      <svg aria-hidden="true" viewBox="0 0 1200 56" style={{ display: "block", width: "100%", marginBottom: 6 }}>
        <path d="M180 52C330 4 450 4 600 30S900 50 1020 14" fill="none" stroke={color.edge} strokeWidth="1.6" strokeDasharray="6 7" />
        <circle cx="180" cy="50" r="4" fill={color.edge} />
        <PlaneShape x={1024} y={13} size={24} angle={72} fill={color.accentText} />
      </svg>
      <ol style={{ display: "grid", gridTemplateColumns: "repeat(3, minmax(0, 1fr))", gap: 16, margin: 0, padding: 0, listStyle: "none" }}>
        {STEPS.map((s, i) => (
          <li key={s.title} style={{ display: "flex", flexDirection: "column", padding: "22px 22px 20px", border: `1px solid ${color.border}`, borderRadius: radius.xl, background: color.surface }}>
            <span aria-hidden="true" style={{ fontSize: fontSize.md, fontWeight: weight.medium, color: color.textSubtle }}>Step {i + 1}</span>
            <h3 style={{ margin: "8px 0 8px", fontSize: 18, fontWeight: weight.semibold }}>{s.title}</h3>
            <p style={{ margin: "0 0 20px", fontSize: 15, lineHeight: 1.6, color: color.textMuted }}>{s.text}</p>
            <div aria-hidden="true" style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 8, marginTop: "auto" }}>{s.detail}</div>
          </li>
        ))}
      </ol>
    </Section>
  );
}
