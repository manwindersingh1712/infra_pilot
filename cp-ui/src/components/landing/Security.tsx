import type { ReactNode } from "react";
import { color, fontSize, weight } from "../../lib/theme";
import { BracesIcon, CanvasIcon, GitHubMark, ImageIcon, LockIcon, VolumeIcon } from "../brand/icons";
import { IconTile, Section } from "./parts";

const POINTS: { icon: ReactNode; title: string; text: string }[] = [
  { icon: <VolumeIcon size={20} />, title: "Your own server", text: "Infra Pilot runs on a machine you control. Your apps, databases, images and logs are stored there." },
  { icon: <LockIcon size={20} />, title: "Variables encrypted at rest", text: "Values are stored with AES-256-GCM, and so are generated database passwords. The dashboard hides them until you ask to see one." },
  { icon: <ImageIcon size={20} />, title: "Limits on every container", text: "Each container has a memory, CPU and process limit. Linux capabilities are dropped, except for a short list of allowed ones." },
  { icon: <GitHubMark size={20} />, title: "No stored GitHub tokens", text: "A build asks GitHub for a short-lived token that can read one repository, and revokes it after the clone." },
  { icon: <CanvasIcon size={20} />, title: "A network for each project", text: "Services talk over their project's own network. In production, databases have no port on the server." },
  { icon: <BracesIcon size={20} />, title: "Secrets stay out of the build command", text: "A build gets your variables as build secrets, not as build arguments." },
];

export function Security() {
  return (
    <Section id="security" title="Your server, your data" intro="Infra Pilot is self-hosted. You decide where it runs and who can reach it.">
      <ul style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(310px, 1fr))", gap: "36px 48px", margin: 0, padding: 0, listStyle: "none" }}>
        {POINTS.map((p) => (
          <li key={p.title} style={{ display: "flex", gap: 16 }}>
            <IconTile>{p.icon}</IconTile>
            <div>
              <h3 style={{ margin: "0 0 6px", fontSize: fontSize.lg, fontWeight: weight.semibold }}>{p.title}</h3>
              <p style={{ margin: 0, fontSize: 15, lineHeight: 1.6, color: color.textMuted, textWrap: "pretty" }}>{p.text}</p>
            </div>
          </li>
        ))}
      </ul>
    </Section>
  );
}
