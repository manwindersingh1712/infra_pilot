import type { ReactNode } from "react";
import { color, fontSize, weight } from "../../lib/theme";
import { Code, Section } from "./parts";
import { DeploysPicture, LogPicture, ReferencePicture, ReleasePicture } from "./Visuals";

interface Group { title: string; text: string; picture: ReactNode; items: { title: string; text: ReactNode }[] }

const GROUPS: Group[] = [
  {
    title: "Deploy from GitHub, a Git URL or an image",
    text: "Use the code you have. A Dockerfile is welcome, but not required.",
    picture: <DeploysPicture />,
    items: [
      { title: "Private repositories", text: "Connect GitHub, choose which repositories Infra Pilot may read, and pick one from the list." },
      { title: "Deploy on push", text: "A push to the branch you chose starts a deployment of that commit. You can turn this off for each service." },
      { title: "Dockerfile or detection", text: "Without a Dockerfile, Railpack works out the language, the versions and the start command. You can preview the result without a build." },
      { title: "Public Docker images", text: <>Run an image such as <Code>nginx:alpine</Code> without a build. Each deployment keeps the exact digest that was pulled.</> },
    ],
  },
  {
    title: "Databases that are easy to connect",
    text: "Add Postgres, MySQL, Redis or MongoDB next to your app. Each gets a generated password and a volume that keeps its data between deployments.",
    picture: <ReferencePicture />,
    items: [
      { title: "Connect with one click", text: "Draw a line from a database to an app on the canvas, and Infra Pilot offers to add the connection variable." },
      { title: "Private names", text: <>Services of one project reach each other at <Code>{"<name>.internal"}</Code>. Other projects cannot use that name.</> },
      { title: "References", text: <>Write <Code>{"${{db.DATABASE_URL}}"}</Code> instead of copying a password. It is filled in when you deploy.</> },
      { title: "Shared variables", text: <>Set a value once for the project and use it in any service as <Code>{"${{shared.NAME}}"}</Code>.</> },
    ],
  },
  {
    title: "The old version serves until the new one answers",
    text: "For apps and images, a release that does not pass its health check gets no traffic. The version before it keeps running.",
    picture: <ReleasePicture />,
    items: [
      { title: "Health checks", text: "Infra Pilot checks that the port is open, or that a path you set answers with success." },
      { title: "Pre-deploy command", text: "Run a database migration in the new image first. If it fails, the release stops there." },
      { title: "Restart policy", text: "Choose what happens when an app stops: restart on failure up to a limit, always, or never." },
      { title: "Container status", text: "If a live container crashes, stops or keeps restarting, the canvas says so in words." },
    ],
  },
  {
    title: "Logs, live and from before",
    text: "Follow what your app prints as it arrives. Logs are kept for 30 days, also when the container is gone.",
    picture: <LogPicture />,
    items: [
      { title: "Each deployment has its own log", text: "Open an older deployment and read what it printed, also after a new one has replaced it." },
      { title: "Build and deploy apart", text: "Switch between the build and the running app. The output of the pre-deploy command is there too." },
      { title: "Filter, copy, download", text: "Filter the lines you have loaded, then copy them or save them to a file." },
      { title: "Clear reasons", text: "When a build or a health check fails, a short sentence in the log says why." },
    ],
  },
];

export function Features() {
  return (
    <Section id="features" title="What you need to run an app and its data" intro="Apps, images and databases of a project sit on one canvas, with their connections and their status.">
      <div style={{ display: "grid", gap: 88, paddingTop: 16 }}>
        {GROUPS.map((g, i) => (
          <div key={g.title}>
            <div className="cp-landing-split" data-flip={i % 2 === 1 || undefined}>
              <div>
                <h3 style={{ margin: 0, fontSize: fontSize.xxl, fontWeight: weight.semibold, letterSpacing: "-0.015em", lineHeight: 1.25, textWrap: "balance" }}>{g.title}</h3>
                <p style={{ margin: "14px 0 0", maxWidth: 460, fontSize: fontSize.lg, lineHeight: 1.6, color: color.textMuted, textWrap: "pretty" }}>{g.text}</p>
              </div>
              {g.picture}
            </div>
            <ul className="cp-landing-items">
              {g.items.map((it) => (
                <li key={it.title} style={{ paddingTop: 16, borderTop: `1px solid ${color.borderStrong}` }}>
                  <h4 style={{ margin: "0 0 6px", fontSize: 15, fontWeight: weight.semibold }}>{it.title}</h4>
                  <p style={{ margin: 0, fontSize: fontSize.base, lineHeight: 1.6, color: color.textMuted }}>{it.text}</p>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </Section>
  );
}
