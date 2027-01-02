// Pure helpers for the Settings tab and the New menu (Plan 4 Task 12): the
// service JSON, the form model, the PATCH diff, inline field errors, the
// derived service name and the help texts. No DOM, no React, no import.meta:
// node runs them in scripts/check-api-logic.ts.
import { SOURCE_LOCKED_TEXT } from "./access.ts";
import { ApiError } from "./errors.ts";
import type { LastPush, ServiceGithub } from "./github.ts";

export interface ServiceSettingsJSON {
  rootDirectory: string | null;
  builder: string | null;
  dockerfilePath: string | null;
  buildCommand: string | null;
  startCommand: string | null;
  preDeployCommand: string | null;
  healthcheckPath: string | null;
  healthcheckTimeout: number | null;
  restartPolicy: string;
  restartMaxRetries: number | null;
  targetPort: number | null;
  image?: string | null;
}

export interface ServiceJSON {
  id: string;
  projectId: string;
  name: string;
  // Unique among the project's live services (Plan 4 P2-1); names the
  // private domain <slug>.internal.
  slug?: string;
  serviceType: string;
  repoUrl: string | null;
  branch: string;
  settings: ServiceSettingsJSON;
  // Plan 5: null while the service is not linked to a GitHub repository.
  github?: ServiceGithub | null;
  autoDeploy?: boolean;
  lastPush?: LastPush | null;
  // The signed-in user's role on this service.
  role?: string;
}

// The form fields, in the order of the tab. Every value is a string while
// editing; settingsDiff turns them into the PATCH body.
export const TEXT_FIELDS = [
  "image", "repoUrl", "branch", "rootDirectory", "dockerfilePath", "buildCommand", "startCommand", "preDeployCommand", "healthcheckPath",
] as const;
export const NUMBER_FIELDS = ["healthcheckTimeout", "restartMaxRetries", "targetPort"] as const;
export const CHOICE_FIELDS = ["builder", "restartPolicy"] as const;

export type FieldName = (typeof TEXT_FIELDS)[number] | (typeof NUMBER_FIELDS)[number] | (typeof CHOICE_FIELDS)[number];
export type SettingsForm = Record<FieldName, string>;
export type SettingsPatch = Partial<Record<FieldName, string | number | null>>;
// The GitHub keys of the same PATCH (Plan 5 Task 4): null unlinks; branch only
// for a service without a repository.
export interface GithubPatch {
  github?: { installationId: number; repoId: number; branch?: string } | null;
  autoDeploy?: boolean;
}

export const FIELD_LABELS: Record<FieldName, string> = {
  image: "Image",
  repoUrl: "Repository URL",
  branch: "Branch",
  rootDirectory: "Root directory",
  builder: "Builder",
  dockerfilePath: "Dockerfile path",
  buildCommand: "Build command",
  startCommand: "Start command",
  preDeployCommand: "Pre-deploy command",
  healthcheckPath: "Healthcheck path",
  healthcheckTimeout: "Healthcheck timeout",
  restartPolicy: "Restart policy",
  restartMaxRetries: "Restart retries",
  targetPort: "Target port",
};

export const DEFAULT_BUILDER = "auto";
export const DEFAULT_RESTART_POLICY = "on_failure";
export const DEFAULT_RESTART_RETRIES = 10;

const str = (v: string | null | undefined) => v ?? "";
const num = (v: number | null | undefined) => (v === null || v === undefined ? "" : String(v));

// formFromService is the form as stored: null is "", the NOT NULL settings
// show their defaults.
export function formFromService(s: Pick<ServiceJSON, "repoUrl" | "branch" | "settings">): SettingsForm {
  const st = s.settings;
  return {
    image: str(st.image),
    repoUrl: str(s.repoUrl),
    branch: str(s.branch),
    rootDirectory: str(st.rootDirectory),
    builder: st.builder || DEFAULT_BUILDER,
    dockerfilePath: str(st.dockerfilePath),
    buildCommand: str(st.buildCommand),
    startCommand: str(st.startCommand),
    preDeployCommand: str(st.preDeployCommand),
    healthcheckPath: str(st.healthcheckPath),
    healthcheckTimeout: num(st.healthcheckTimeout),
    restartPolicy: st.restartPolicy || DEFAULT_RESTART_POLICY,
    restartMaxRetries: num(st.restartMaxRetries ?? DEFAULT_RESTART_RETRIES),
    targetPort: num(st.targetPort),
  };
}

// numberValue: "" clears (null), a whole number is sent as a number, anything
// else is sent as typed so the server answers invalid_settings for that field
// (the server is the one authority on the rules).
function numberValue(raw: string): string | number | null {
  const t = raw.trim();
  if (t === "") return null;
  return /^-?\d{1,9}$/.test(t) ? Number(t) : t;
}

// settingsDiff is the PATCH body: only the fields that changed and are not
// read-only (set in a repo config file). A cleared text field is null
// (STAFF-1); repoUrl and branch are trimmed; commands keep what was typed.
export function settingsDiff(before: SettingsForm, after: SettingsForm, readOnly: ReadonlySet<string> = new Set()): SettingsPatch {
  const patch: SettingsPatch = {};
  for (const k of TEXT_FIELDS) {
    if (readOnly.has(k) || before[k] === after[k]) continue;
    const source = k === "repoUrl" || k === "branch" || k === "image";
    const v = source ? after[k].trim() : after[k];
    if (source && v === before[k]) continue;
    patch[k] = v.trim() === "" ? null : v;
  }
  for (const k of NUMBER_FIELDS) {
    if (readOnly.has(k) || before[k].trim() === after[k].trim()) continue;
    patch[k] = numberValue(after[k]);
  }
  for (const k of CHOICE_FIELDS) {
    if (readOnly.has(k) || before[k] === after[k]) continue;
    patch[k] = after[k];
  }
  return patch;
}

// FieldError is where a 400 invalid_settings answer goes: under a field, or
// (field "" or unknown) in the form's banner.
// rebaseForm moves a form onto a newer copy of the service: the fields the
// user did not touch take the new values, edits stay.
export function rebaseForm(form: SettingsForm, before: SettingsForm, next: SettingsForm): SettingsForm {
  const out = { ...form };
  for (const k of Object.keys(next) as FieldName[]) if (form[k] === before[k]) out[k] = next[k];
  return out;
}

export interface FieldError {
  field: FieldName | null;
  text: string;
}

function isField(f: string): f is FieldName {
  return Object.hasOwn(FIELD_LABELS, f);
}

// settingsErrorText: a server message that starts with "<field> " is shown
// with the label instead of the JSON key ("Healthcheck timeout must be
// between 1 and 600 seconds"); any other message as is (Task 11 Product D3).
export function settingsErrorText(field: string, message: string): string {
  if (isField(field) && message.startsWith(field + " ")) return `${FIELD_LABELS[field]} ${message.slice(field.length + 1)}`;
  return message;
}

// settingsError maps a failed PATCH to an inline error. Only a 400
// invalid_settings with a known field goes inline; null otherwise (the caller
// shows humanizeApiError in the banner).
export function settingsError(err: unknown): FieldError | null {
  // The source needs a role on the project.
  if (err instanceof ApiError && err.code === "role_forbidden" && err.field && isField(err.field)) return { field: err.field, text: SOURCE_LOCKED_TEXT };
  if (!(err instanceof ApiError) || err.status !== 400 || err.code !== "invalid_settings") return null;
  const message = err.detail ?? "";
  if (err.field && isField(err.field) && message) return { field: err.field, text: settingsErrorText(err.field, message) };
  return { field: null, text: message ? settingsErrorText(err.field ?? "", message) : "One of the settings is not valid. Check the highlighted field." };
}

// ---- New menu: the name the server derives from a repo URL

const MAX_DEFAULT_NAME = 63;

// defaultServiceName mirrors the API's derived name (services.go
// defaultServiceName): the URL path's last segment without ".git", lower
// case, letters and digits with single dashes, at most 63 characters; "app"
// when nothing is left. Shown only as the Name placeholder (Product D1).
export function defaultServiceName(repoUrl: string): string {
  let seg = repoUrl.trim();
  try {
    seg = new URL(seg).pathname;
  } catch {
    // not a URL: use the text as is
  }
  seg = seg.replace(/\/+$/, "");
  seg = seg.slice(seg.lastIndexOf("/") + 1);
  if (seg.toLowerCase().endsWith(".git")) seg = seg.slice(0, -4);
  let out = "";
  let dash = false;
  for (const c of seg.toLowerCase()) {
    if ((c >= "a" && c <= "z") || (c >= "0" && c <= "9")) {
      out += c;
      dash = false;
    } else if (out.length > 0 && !dash) {
      out += "-";
      dash = true;
    }
    if (out.length >= MAX_DEFAULT_NAME) break;
  }
  out = out.replace(/^-+|-+$/g, "");
  return out === "" ? "app" : out;
}

// ---- deployment warnings

// targetPortFromWarning reads the port of the discovery warning (Task 9 D1:
// the frozen sentence "App listens on port <p>, not on PORT=…").
export function targetPortFromWarning(w: string): number | null {
  const m = /^App listens on port (\d+),/.exec(w);
  if (!m) return null;
  const p = Number(m[1]);
  return p >= 1 && p <= 65535 ? p : null;
}

// ---- help texts (verbatim from the Task 6/8/9/10/11 Product reviews)

export const HELP_BRANCH = "The branch to deploy (often main or master).";
export const HELP_COMMAND_SECRET = "Visible to everyone who can open this service, viewers included, and stored in plain text. Keep secrets in Variables and use $VAR.";
export const HELP_PREDEPLOY =
  'Runs once in the new image before it starts, for example database migrations. It gets your variables and can reach your databases, but not volumes; files it writes are not kept. Runs as `sh -c "<command>"` without the image\'s ENTRYPOINT, so the image needs `sh` (call an entrypoint script yourself if you need it). Limit: 10 minutes. If it fails, the deploy stops and the running version keeps serving.';
export const HELP_HEALTHCHECK_PATH =
  "The deploy waits until this path answers with a 2xx status before switching traffic. Without a path, Infra Pilot waits until the port accepts connections. Checked only during a deploy.";
export const HELP_HEALTHCHECK_TIMEOUT = "Seconds to wait, at most 600. Empty uses the server default (60 s unless the operator changed it).";
export const HELP_RESTART =
  "On failure (default): restart after a crash, up to N times over the life of this deployment; after that it stays stopped until you deploy again. Always: restart whenever it stops. Never: do not restart. 0 retries means do not restart.";
export const RESTART_MANAGED = "Always (managed)";
export const HELP_TARGET_PORT =
  "The port Infra Pilot sends traffic to. Leave empty and your app gets a `PORT` variable (8080, or your own `PORT` if you set one); listen on `0.0.0.0:$PORT`. Set a target port if your app always listens on a fixed port: traffic goes there, and `PORT` is set to the same number unless you set your own. If your app listens on another port, Infra Pilot finds it and routes there, with a warning; set Target port to skip the search.";
export const HELP_TARGET_PORT_LEGACY = "Available after switching to auto-detect.";
// Task 12 Product D3 (final texts).
export const HELP_ROOT_DIRECTORY =
  "The folder of the repository to build, for a monorepo (for example apps/api). Empty builds from the repository root. Config files (railway.json, railpack.json) and the Dockerfile are read from this folder.";
export const HELP_BUILDER =
  "Auto: use the Dockerfile when there is one (see Dockerfile path), otherwise Railpack detects the language and builds without one. Dockerfile: always use the Dockerfile; the build fails if it is missing. Railpack: ignore any Dockerfile.";
export const HELP_DOCKERFILE_PATH = "Path to the Dockerfile, relative to the root directory (for example docker/Dockerfile.prod). Empty uses Dockerfile.";
export const HELP_DETECTED_COMMAND = "Empty uses the detected command.";
// The Builder field of a legacy docker service, whose builder is forced to
// dockerfile (Task 13 PROD-2): it does nothing until the service is converted.
export const HELP_LEGACY_BUILD_FIELD = "Applies after switching this service to auto-detect.";
// The detect preview reads the saved settings (Product D4).
export const PREVIEW_SAVED_NOTE = "The preview uses the saved settings.";
export const PREVIEW_UNSAVED_NOTE = "Save your changes first; the preview uses the saved settings.";

// Variables tab (Task 6 PROD-4 with its correction, Task 7 ruling 6 and SEC-6,
// Task 8 PROD-4).
export const VARIABLES_HELP_INTRO = "Variables are available to the running service, and to builds as build secrets.";
// Variables help paragraphs: a bold lead-in, then the text (PROD-3). The
// Railpack names are listed separately so they wrap as code.
export const VARIABLES_HELP_RAILPACK_LEAD = "Auto-detected builds (Railpack):";
export const VARIABLES_HELP_RAILPACK = "every build step sees them as environment variables. Railpack settings you can use:";
export const RAILPACK_VERSION_VARS = [
  "RAILPACK_NODE_VERSION", "RAILPACK_BUN_VERSION", "RAILPACK_DENO_VERSION", "RAILPACK_PYTHON_VERSION", "RAILPACK_GO_VERSION",
  "RAILPACK_RUBY_VERSION", "RAILPACK_RUST_VERSION", "RAILPACK_ELIXIR_VERSION", "RAILPACK_ERLANG_VERSION", "RAILPACK_JDK_VERSION",
  "RAILPACK_GRADLE_VERSION", "RAILPACK_DOTNET_VERSION",
];
export const RAILPACK_VERSION_NOTE = "(a plain version such as 22 or 3.12)";
export const RAILPACK_BOOLEAN_VARS = [
  "RAILPACK_NO_SPA", "RAILPACK_PRUNE_DEPS", "RAILPACK_NODE_PLAYWRIGHT_INSTALL", "RAILPACK_PYTHON_PLAYWRIGHT_INSTALL", "RAILPACK_GLEAM_INCLUDE_SOURCE",
];
export const RAILPACK_BOOLEAN_NOTE = "(true or false)";
export const RAILPACK_OTHER_VARS = ["RAILPACK_ANGULAR_PROJECT"];
export const VARIABLES_HELP_RAILPACK_RESERVED =
  "Names that would change the builder itself (`PATH`, `DOCKER_*`, `RAILPACK_VERBOSE`, other `RAILPACK_*` names, …) are not used for detection; Railpack's build steps do not see them; Dockerfile builds and the running service do.";
export const VARIABLES_HELP_DOCKERFILE_LEAD = "Dockerfile builds:";
export const VARIABLES_HELP_DOCKERFILE =
  "unlike Railway, variables are not build args, so `ARG KEY` stays empty. Read one in the step that needs it: `RUN --mount=type=secret,id=KEY,env=KEY npm run build` (or read the file `/run/secrets/KEY`). Start the Dockerfile with `# syntax=docker/dockerfile:1`. To rebuild cached steps when a variable changes, add `ARG secrets-hash` before them.";
export const VARIABLES_HELP_BAKED =
  "Values a build bakes into its output (for example `NEXT_PUBLIC_*`, `VITE_*`) end up in the image and are visible to anyone who loads the app.";
export const VARIABLES_HELP_MASK = "Variable values shorter than 8 characters are not masked in build errors and logs.";
export const VARIABLES_HELP_PORT =
  "`PORT` is set for you (8080 or the target port); add your own `PORT` to change it. Node apps built by Railpack also get `NODE_ENV=production`; Dockerfile builds do not, so set it here or in your Dockerfile.";
// A legacy docker service builds through Detect with its Dockerfile and gets
// variables as build secrets (STAFF-3); only its port rules are the old ones.
export const VARIABLES_HELP_LEGACY_DOCKER_PORT =
  "This service still uses the old port rules: the running service gets `NODE_ENV=production` and no `PORT`, and traffic goes to the lowest port its image EXPOSEs (3080 if it EXPOSEs none). Switch to auto-detect to get `PORT` and Target port.";

// ---- Settings form helpers (Task 12 fix round 1)

// displayValue is what a control shows: a field set in a repo config file is
// read-only and shows the effective value from that file (STAFF-2); every
// other field shows the form. The form state itself keeps the dashboard
// value, so settingsDiff never sends a repo-file value.
export function displayValue(
  form: SettingsForm,
  effective: Record<string, string | number | null | undefined> | null | undefined,
  readOnly: ReadonlySet<string>,
  k: FieldName
): string {
  if (!readOnly.has(k) || !effective) return form[k];
  const v = effective[k];
  return v === null || v === undefined ? "" : String(v);
}

// sourceProblem: a repo service always has a branch, and a repository once
// it has one, so clearing either is refused before the round trip
// (STAFF-10); an empty service (Plan 4 P2-7, hadRepo false) may save other
// settings before its repository. An image service always has an image.
export function sourceProblem(
  form: SettingsForm,
  opts: { serviceType?: string; hadRepo?: boolean } = {}
): { field: "repoUrl" | "branch" | "image"; text: string } | null {
  if (opts.serviceType === "image") {
    return form.image.trim() === "" ? { field: "image", text: "Enter the image, for example nginx:alpine." } : null;
  }
  if (form.repoUrl.trim() === "" && opts.hadRepo !== false) return { field: "repoUrl", text: "Enter the repository URL." };
  if (form.branch.trim() === "") return { field: "branch", text: "Enter a branch name." };
  return null;
}

// HELP_IMAGE: the Image field of an image service (Plan 4 P2-7).
export const HELP_IMAGE =
  "A public image, for example nginx:alpine or ghcr.io/owner/app:1.2. Each deploy pulls it again and runs it pinned to the digest it got, so a new push to the same tag is picked up on the next deploy. Private registries are not supported yet.";
// HELP_EMPTY_SOURCE: an empty service before it has a repository.
export const EMPTY_SERVICE_GITHUB_NOTE = "This service has no source yet. Choose a GitHub repository, or enter a public repository URL and Save. Then deploy.";
export const EMPTY_SERVICE_NOTE = "This service has no source yet. Enter a public repository URL and Save, then deploy.";
