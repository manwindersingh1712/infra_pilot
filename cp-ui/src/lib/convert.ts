// Pure helpers for converting a legacy service to auto-detect (Plan 4 Task
// 13; texts from review/plan4/task-12-product.md "What Task 13 must carry").
// No DOM, no React, no import.meta, so scripts/check-api-logic.ts runs them.
import { ApiError, humanizeApiError } from "./errors.ts";
import { isLegacyBuildType } from "./serviceActions.ts";
import { FIELD_LABELS, type FieldName } from "./settings.ts";

// Plan 4 Part 1 gate PROD-G1: since Task 13 step 5 a JS service cannot deploy at all.
export const CONVERT_BANNER_JS =
  "This service uses the old Node/Next/React builder, which has been removed. It cannot deploy until you switch it to auto-detect. Switching shows the build first and does not redeploy.";
export const CONVERT_BANNER_DOCKER =
  "Built with the old Dockerfile builder. Switch to auto-detect to get a PORT variable, the Target port setting and port discovery. The image is still built the same way.";
export const CONVERT_BUTTON = "Switch to auto-detect";
export const CONVERT_FAILED_NOTE =
  "Fix the repository or Settings and try again; the service keeps building with the old builder until then.";
// PROD-G1: the failed note of a nodejs/nextjs/react service (no old builder left).
export const CONVERT_FAILED_NOTE_JS =
  "Fix the repository or Settings and try again. Until then this service cannot deploy; the running version keeps serving.";

// convertFailedNote is the note under a failed conversion: docker keeps
// building with the old builder, the JS types cannot deploy.
export function convertFailedNote(serviceType: string): string {
  return serviceType === "docker" ? CONVERT_FAILED_NOTE : CONVERT_FAILED_NOTE_JS;
}
export const CONVERTED_NOTE = "Converted. Deploy to build it with the new builder.";
export const WHAT_CHANGES_TITLE = "What changes";
// Shown under the title when the dry run has no line (Product, deviation 7).
export const NOTHING_CHANGES_NOTE = "Your app keeps its port and variables. The new builder is used from the next deploy.";

// The fixed "What changes" lines (the server sends the same texts; the UI
// keeps its own copy so Product owns the wording).
export const CHANGE_NO_SINGLE_PORT =
  "Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it).";
export const CHANGE_NODE_ENV = "NODE_ENV=production will no longer be set; add it under Variables if your app needs it.";
export const CHANGE_BUILDER =
  "Builder will be set to Dockerfile, which this service builds with today (the old builder ignored the saved Builder setting).";
export const CHANGE_PORT_VARIABLE =
  "Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps.";

export function changeTargetPort(port: number): string {
  return `Target port will be set to ${port}, the port your image declares.`;
}

// convertBannerText is the banner of a legacy service, or null.
export function convertBannerText(serviceType: string): string | null {
  if (!isLegacyBuildType(serviceType)) return null;
  return serviceType === "docker" ? CONVERT_BANNER_DOCKER : CONVERT_BANNER_JS;
}

export interface ConvertChange {
  code: string;
  port?: number;
  text?: string;
}

export interface ConvertAnswer {
  applied: boolean;
  serviceType: string;
  changes: ConvertChange[];
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

// parseConvertAnswer reads POST /services/:id/convert's 200 body; null when
// it is not one.
export function parseConvertAnswer(v: unknown): ConvertAnswer | null {
  if (!isRecord(v) || typeof v.applied !== "boolean" || !isRecord(v.service) || typeof v.service.serviceType !== "string") return null;
  const changes: ConvertChange[] = [];
  const raw = isRecord(v.proposal) && Array.isArray(v.proposal.changes) ? v.proposal.changes : [];
  for (const c of raw) {
    if (!isRecord(c) || typeof c.code !== "string") continue;
    changes.push({
      code: c.code,
      port: typeof c.port === "number" ? c.port : undefined,
      text: typeof c.text === "string" ? c.text : undefined,
    });
  }
  return { applied: v.applied, serviceType: v.service.serviceType, changes };
}

// invisible: a control, zero-width, bidi or line-separator character.
function invisible(ch: string): boolean {
  const c = ch.codePointAt(0) ?? 0;
  return c < 0x20 || (c >= 0x7f && c <= 0x9f) || (c >= 0x200b && c <= 0x200f) || (c >= 0x2028 && c <= 0x202e) || (c >= 0x2066 && c <= 0x2069) || c === 0xfeff;
}

// A line the server wrote (repo config notices): one line of printable
// text, at most 300 characters; anything else is dropped.
function serverLine(t: string | undefined): string | null {
  if (!t) return null;
  if (t.length > 300 || [...t].some(invisible)) return null;
  return t;
}

// whatChangesLines are the "What changes" lines, in the server's order, each
// only when it applies (the server decides that). An unknown code, a bad
// port or a malformed repo notice is skipped.
export function whatChangesLines(changes: ConvertChange[]): string[] {
  const out: string[] = [];
  for (const c of changes) {
    switch (c.code) {
      case "target_port":
        if (c.port !== undefined && Number.isInteger(c.port) && c.port >= 1 && c.port <= 65535) out.push(changeTargetPort(c.port));
        break;
      case "no_single_port":
        out.push(CHANGE_NO_SINGLE_PORT);
        break;
      case "builder_dockerfile":
        out.push(CHANGE_BUILDER);
        break;
      case "node_env_dropped":
        out.push(CHANGE_NODE_ENV);
        break;
      case "port_variable":
        out.push(CHANGE_PORT_VARIABLE);
        break;
      case "repo_config": {
        const line = serverLine(c.text);
        if (line) out.push(line);
        break;
      }
    }
  }
  return out;
}

// convertErrorMessage words a failed dry run or Convert in the banner. A 400
// invalid_settings names the field by its Settings label, never the server's
// message (it carries the JSON key; PROD-4).
export function convertErrorMessage(err: unknown): string {
  if (err instanceof ApiError && err.code === "invalid_settings") {
    const label = err.field && Object.hasOwn(FIELD_LABELS, err.field) ? FIELD_LABELS[err.field as FieldName] : null;
    return label
      ? `One of this service's saved settings is not valid (${label}). Fix it in Settings, then try again.`
      : "One of this service's saved settings is not valid. Fix it in Settings, then try again.";
  }
  return humanizeApiError(err);
}
