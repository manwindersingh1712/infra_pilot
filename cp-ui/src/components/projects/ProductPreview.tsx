import type { ReactNode } from "react";
import { color, font, fontSize, layout, lineHeight, radius, shadow, weight } from "../../lib/theme";
import { ChevronDownIcon, VolumeIcon } from "../brand/icons";
import { Logo } from "../brand/Logo";
import { PlaneShape } from "../brand/PlaneGlyph";
import { StatusBadge } from "../StatusBadge";
import { TypeIcon } from "../TypeIcon";
import type { StatusTone } from "../../lib/serviceActions";

const CHART = `radial-gradient(circle, ${color.chartDot} 0.9px, transparent 1.2px) center / 24px 24px ${color.canvas}`;
const CANVAS = { width: 580, height: 452 } as const;

// ProductPreview is the landing page's picture of the console: the real status
// badges, icons and colours with sample data. It is one image for assistive
// technology, and nothing in it can be used.
export function ProductPreview() {
  return (
    <div
      role="img"
      aria-label="Example project: an api service that is deploying, connected to a Postgres database and a Redis database, with its live logs beside the canvas."
      style={{ overflow: "hidden", border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, background: color.bg, boxShadow: shadow.dialog, userSelect: "none" }}
    >
      <div aria-hidden="true">
        <div style={{ display: "flex", alignItems: "center", gap: 10, height: layout.topBar, padding: "0 16px", fontSize: fontSize.base, fontWeight: weight.medium }}>
          <Logo size={22} />
          <span style={{ color: color.borderInput }}>/</span>
          storefront
          <span style={{ display: "flex", color: color.textMuted }}><ChevronDownIcon size={14} /></span>
          <span style={{ marginLeft: "auto", fontSize: fontSize.sm, fontWeight: weight.regular, color: color.textSubtle }}>Example project</span>
        </div>
        <div style={{ display: "flex", flexWrap: "wrap", gap: 8, padding: "0 8px 8px" }}>
          <div style={{ flex: "1 1 600px", display: "flex", justifyContent: "center", overflow: "hidden", border: `1px solid ${color.border}`, borderRadius: radius.xl, background: CHART }}>
            <div style={{ position: "relative", flexShrink: 0, ...CANVAS }}>
              <svg width={CANVAS.width} height={CANVAS.height} style={{ position: "absolute", inset: 0 }}>
                <g fill="none" stroke={color.info} strokeWidth="1.7" strokeDasharray="6 6">
                  <path d="M152 182C152 246 236 228 236 292" />
                  <path d="M428 182C428 246 344 228 344 292" />
                </g>
                <PlaneShape x={194} y={237} size={22} angle={140} fill={color.infoText} />
              </svg>
              <Node x={32} y={58} type="postgres" name="postgres" detail="PostgreSQL" tone="success" status="Online" volume />
              <Node x={308} y={58} type="redis" name="redis" detail="Redis" tone="success" status="Online" volume />
              <Node x={170} y={292} type="app" name="api" detail="acme/api" tone="pending" status="Deploying" selected />
            </div>
          </div>
          <div style={{ flex: "1 1 380px", display: "flex", flexDirection: "column", gap: 14, padding: 20, border: `1px solid ${color.border}`, borderRadius: radius.xl, background: color.surface }}>
            <div style={{ display: "flex", alignItems: "center", gap: 10, fontSize: fontSize.lg, fontWeight: weight.semibold }}>
              <TypeIcon type="app" size={26} />
              api
            </div>
            <div style={{ display: "flex", alignItems: "center", gap: 14, padding: 14, border: `1px solid ${color.infoBorder}`, borderRadius: radius.card }}>
              <StatusBadge tone="pending" label="Deploying" />
              <div style={{ minWidth: 0 }}>
                <div style={{ fontSize: fontSize.base, fontWeight: weight.medium }}>main · a1b2c3d</div>
                <div style={{ fontSize: fontSize.sm, color: color.textMuted }}>Started 48 seconds ago · Dockerfile</div>
              </div>
            </div>
            <div style={{ display: "flex", justifyContent: "space-between", fontSize: fontSize.md, fontWeight: weight.medium }}>
              Deploy logs
              <StatusBadge variant="dot" tone="success" label="Live" />
            </div>
            <div style={{ flex: 1, padding: "12px 14px", border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.bg, fontFamily: font.mono, fontSize: fontSize.sm, lineHeight: lineHeight.log }}>
              <Line time="12:05:04">Running migrations</Line>
              <Line time="12:05:07">Migrations finished</Line>
              <Line time="12:05:09">Connected to postgres.internal</Line>
              <Line time="12:05:10">Connected to redis.internal</Line>
              <Line time="12:05:11">Listening on :8080</Line>
              <Line time="12:05:14">GET /health 200</Line>
              <Line time="12:05:22">GET /products 200</Line>
              <Line time="12:05:23">GET /products/42 200</Line>
              <Line time="12:05:27">POST /cart 201</Line>
              <Line time="12:05:31">GET /cart 200</Line>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function Node({ x, y, type, name, detail, tone, status, volume, selected }: { x: number; y: number; type: string; name: string; detail: string; tone: StatusTone; status: string; volume?: boolean; selected?: boolean }) {
  return (
    <div style={{ position: "absolute", left: x, top: y, width: 240, overflow: "hidden", border: `1px solid ${selected ? color.accent : color.borderStrong}`, borderRadius: radius.xl, background: color.surface, boxShadow: shadow.card }}>
      <div style={{ display: "flex", gap: 11, padding: "13px 14px 0" }}>
        <TypeIcon type={type} size={26} />
        <div style={{ lineHeight: lineHeight.snug }}>
          <div style={{ fontSize: fontSize.base, fontWeight: weight.semibold }}>{name}</div>
          <div style={{ fontSize: fontSize.sm, color: color.textMuted }}>{detail}</div>
        </div>
      </div>
      <div style={{ padding: "13px 14px 10px" }}><StatusBadge variant="dot" tone={tone} label={status} /></div>
      {volume && (
        <div style={{ display: "flex", alignItems: "center", gap: 8, padding: "6px 14px", borderTop: `1px solid ${color.border}`, background: color.surfaceRaised, fontSize: fontSize.sm, color: color.textMuted }}>
          <VolumeIcon size={14} />
          Persistent volume
        </div>
      )}
    </div>
  );
}

function Line({ time, children }: { time: string; children: ReactNode }) {
  return (
    <div style={{ display: "flex", gap: 14, whiteSpace: "nowrap", overflow: "hidden" }}>
      <span style={{ color: color.textSubtle }}>{time}</span>
      {children}
    </div>
  );
}
