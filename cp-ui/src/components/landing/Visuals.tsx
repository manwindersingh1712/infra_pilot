import { color, fontSize, radius, weight } from "../../lib/theme";
import type { StatusTone } from "../../lib/serviceActions";
import { ArrowDownIcon, GitHubMark } from "../brand/icons";
import { StatusBadge } from "../StatusBadge";
import { TypeIcon } from "../TypeIcon";
import { Picture } from "./parts";
import { monoBlock } from "./styles";

// Sample pictures of the feature groups, in the console's own words.

const DEPLOYS: { title: string; by: string; tone: StatusTone; status: string }[] = [
  { title: "Add order search", by: "Push by Mira · main · 7f3c2e1", tone: "pending", status: "Building" },
  { title: "Fix cart total", by: "Push by Jon · main · a1b2c3d", tone: "success", status: "Active" },
  { title: "Update checkout form", by: "Push by Mira · main · 5d09b4e", tone: "neutral", status: "Removed" },
];

export function DeploysPicture() {
  return (
    <Picture title="Deployments" label="Example deployment list of a service linked to GitHub: the newest push is building, the one before it is active, and an older one was removed.">
      <div style={{ display: "flex", alignItems: "center", gap: 10, padding: "14px 16px", borderBottom: `1px solid ${color.border}`, fontSize: fontSize.base }}>
        <GitHubMark size={18} />
        <span style={{ fontWeight: weight.medium }}>acme/storefront</span>
        <span style={{ marginLeft: "auto", fontSize: fontSize.md, color: color.textMuted }}>Deploy on push: on</span>
      </div>
      <div style={{ display: "grid", gap: 10, padding: 16 }}>
        {DEPLOYS.map((d) => (
          <div key={d.title} style={{ display: "flex", alignItems: "center", gap: 14, padding: "12px 14px", border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surfaceRaised }}>
            <StatusBadge tone={d.tone} label={d.status} />
            <div style={{ minWidth: 0 }}>
              <div style={{ fontSize: fontSize.base, fontWeight: weight.medium }}>{d.title}</div>
              <div style={{ fontSize: fontSize.sm, color: color.textMuted }}>{d.by}</div>
            </div>
          </div>
        ))}
      </div>
    </Picture>
  );
}

const DATABASES = [["postgres", "Postgres"], ["mysql", "MySQL"], ["redis", "Redis"], ["mongodb", "MongoDB"]] as const;

export function ReferencePicture() {
  const box = { ...monoBlock, padding: "11px 14px", border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.bg, overflowWrap: "anywhere" } as const;
  return (
    <Picture title="Variables of api" label="Example: the variable DATABASE_URL of the api service is written as a reference to the db service. The running app gets the full Postgres address on the private network.">
      <div style={{ padding: 16, fontSize: fontSize.md, color: color.textMuted }}>
        What you write
        <div style={{ ...box, margin: "8px 0 0", color: color.text }}>DATABASE_URL=<span style={{ color: color.accentText }}>{"${{db.DATABASE_URL}}"}</span></div>
        <div style={{ display: "grid", placeItems: "center", padding: "10px 0 2px", color: color.edge }}><ArrowDownIcon size={18} /></div>
        What the app gets
        <div style={{ ...box, margin: "8px 0 0", color: color.text }}>postgresql://postgres:<span style={{ color: color.textSubtle }}>********</span>@db.internal:5432/app</div>
      </div>
      <div style={{ display: "grid", gridTemplateColumns: "repeat(4, minmax(0, 1fr))", borderTop: `1px solid ${color.border}` }}>
        {DATABASES.map(([type, name]) => (
          <div key={type} style={{ display: "grid", justifyItems: "center", gap: 7, padding: "16px 4px", fontSize: fontSize.md, color: color.textMuted }}>
            <TypeIcon type={type} size={28} />
            {name}
          </div>
        ))}
      </div>
    </Picture>
  );
}

const RELEASE: { step: string; note: string; after?: boolean }[] = [
  { step: "Build the image", note: "Version 1 serves" },
  { step: "Run the pre-deploy command", note: "Version 1 serves" },
  { step: "Start the new container", note: "Version 1 serves" },
  { step: "Wait for the health check", note: "Version 1 serves" },
  { step: "Switch the traffic", note: "Version 2 serves", after: true },
  { step: "Remove the old container", note: "Version 2 serves", after: true },
];

export function ReleasePicture() {
  return (
    <Picture title="Order of a release" label="Order of a release: build the image, run the pre-deploy command, start the new container and wait for its health check while version 1 serves. Then switch the traffic to version 2 and remove the old container.">
      <div style={{ padding: "10px 16px" }}>
        {RELEASE.map((r, i) => (
          <div key={r.step} style={{ position: "relative", display: "flex", alignItems: "center", gap: 14, minHeight: 46, fontSize: fontSize.base }}>
            {i < RELEASE.length - 1 && <span style={{ position: "absolute", left: 11, top: 34, width: 1, height: 24, background: color.borderStrong }} />}
            <span style={{ display: "grid", placeItems: "center", width: 23, height: 23, flexShrink: 0, border: `1px solid ${color.borderStrong}`, borderRadius: "50%", background: color.surfaceRaised, fontSize: fontSize.sm, color: color.textMuted }}>{i + 1}</span>
            <span>{r.step}</span>
            <span style={{ marginLeft: "auto", fontSize: fontSize.sm, color: r.after ? color.text : color.textMuted, whiteSpace: "nowrap" }}>{r.note}</span>
          </div>
        ))}
      </div>
    </Picture>
  );
}

// The [info] lines are the worker's real sentences (activities predeploy.go).
const LOG: [string, string][] = [
  ["12:04:58", "[info] Running the pre-deploy command."],
  ["12:05:02", "Applied migration 0042_orders"],
  ["12:05:03", "[info] The pre-deploy command finished."],
  ["12:05:06", "Connected to db.internal"],
  ["12:05:07", "Listening on :8080"],
  ["12:05:09", "GET /health 200"],
  ["12:05:41", "GET /orders 200"],
  ["12:05:43", "POST /orders 201"],
];

export function LogPicture() {
  return (
    <Picture title="Deploy logs" label="Example deploy log: the pre-deploy command runs a migration and finishes, the app connects to its database, listens on port 8080, answers the health check and then serves requests.">
      <div style={{ ...monoBlock, padding: "14px 16px", background: color.bg }}>
        {LOG.map(([time, line]) => (
          <div key={time} style={{ display: "flex", gap: 14 }}>
            <span style={{ color: color.textSubtle }}>{time}</span>
            <span style={{ minWidth: 0, color: line.startsWith("[info]") ? color.infoText : color.text }}>{line}</span>
          </div>
        ))}
      </div>
      <div style={{ padding: "10px 16px", borderTop: `1px solid ${color.border}` }}><StatusBadge variant="dot" tone="success" label="Live" /></div>
    </Picture>
  );
}
