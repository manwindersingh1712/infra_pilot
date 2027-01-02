// Pure helpers: no DOM, no localStorage, no import.meta, so they can be run
// directly by node (see scripts/check-api-logic.ts).

// ApiError carries the HTTP status and the machine code the API sends as
// {"error": "<code>"}. status 0 means the request never got a response.
// retryAfter is the Retry-After header in whole seconds, when the server sent one.
// field and detail are the optional "field" and "message" of a 400
// invalid_settings answer (PATCH /services/:id/settings).
export class ApiError extends Error {
  status: number;
  code: string;
  retryAfter?: number;
  field?: string;
  detail?: string;
  // The "reference" of a 403 reference_forbidden: "db.DATABASE_URL".
  reference?: string;

  constructor(status: number, code: string, retryAfter?: number, field?: string, detail?: string, reference?: string) {
    super(code ? `${status}: ${code}` : String(status));
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.retryAfter = retryAfter;
    this.field = field;
    this.detail = detail;
    this.reference = reference;
  }
}

// parseErrorBody reads {error, field?, message?, reference?}. Missing or non-string
// members are "" (error) or undefined (field, message).
export function parseErrorBody(body: string): { code: string; field?: string; message?: string; reference?: string } {
  const out: ReturnType<typeof parseErrorBody> = { code: parseErrorCode(body) };
  try {
    const v: unknown = JSON.parse(body);
    if (v && typeof v === "object") {
      if ("field" in v && typeof v.field === "string") out.field = v.field;
      if ("message" in v && typeof v.message === "string") out.message = v.message;
      if ("reference" in v && typeof v.reference === "string") out.reference = v.reference;
    }
  } catch {
    // not JSON
  }
  return out;
}

// parseRetryAfter reads a Retry-After header given as delta-seconds. HTTP
// dates and anything else yield undefined (the caller uses its own backoff).
export function parseRetryAfter(header: string | null): number | undefined {
  if (header === null || !/^\d{1,6}$/.test(header.trim())) return undefined;
  return Number(header.trim());
}

// parseErrorCode extracts the "error" string from a response body. Anything
// that is not {"error": "<string>"} yields "".
export function parseErrorCode(body: string): string {
  try {
    const v: unknown = JSON.parse(body);
    if (v && typeof v === "object" && "error" in v && typeof v.error === "string") {
      return v.error;
    }
  } catch {
    // not JSON (proxy error page, empty body)
  }
  return "";
}

export const SESSION_EXPIRED_MESSAGE = "Your session expired, please sign in again.";

const NOT_FOUND_MESSAGE = "That item no longer exists, or you no longer have access to it. Reload the page.";
// The API answers the same for a project that is gone and one the user may not
// see any more.
export const PROJECT_GONE_MESSAGE = "That project no longer exists, or you no longer have access to it.";
const SERVICE_GONE_MESSAGE = "That service no longer exists, or you no longer have access to it.";

// Messages by server code. The Go API mostly sends snake_case codes but still
// sends a few sentences ("Project not found"); both are keyed here.
const CODE_MESSAGES: Record<string, string> = {
  invalid_request: "That request was not valid. Check what you entered (names up to 100 characters, emails up to 254) and try again.",
  password_too_short: "Password must be at least 8 characters.",
  password_too_long: "Password is too long (the limit is 72 bytes; accented or non-Latin characters take more than one byte).",
  invalid_repo_url: "Enter a public https:// repository URL. SSH and file URLs are not supported.",
  service_not_found: SERVICE_GONE_MESSAGE,
  invalid_env_var:
    "Invalid environment variable. Names use letters, digits, _ . - ; values are a single line of at most 32 KiB (use base64 for multi-line values such as PEM keys).",
  reserved_env_var:
    "That variable name is reserved by the platform (on a database: its generated password and its image settings, POSTGRES_* and PG*, MYSQL_*, MONGO_INITDB_*). Choose another name.",
  reserved_variable:
    "Names starting with INFRAPILOT_ are reserved for the system variables Infra Pilot sets on every service. Choose another name.",
  request_too_large: "That request was too large.",
  too_many_requests: "Too many requests. Wait a moment and try again.",
  too_many_streams: "Your log streams may be at the limit (5 per account). Close other log panels, or wait a few minutes: this panel keeps retrying.",
  invalid_ticket: "The log stream link expired. Reopen the logs.",
  purge_choice_required: "Choose whether to keep or delete the service's data before deleting it.",
  invalid_purge_data: "That data-deletion choice was not valid. Reload the page and try again.",
  invalid_credentials: "Invalid email or password.",
  email_already_exists: "That email is already registered.",
  invalid_refresh_token: SESSION_EXPIRED_MESSAGE,
  unauthorized: SESSION_EXPIRED_MESSAGE,
  session_expired: SESSION_EXPIRED_MESSAGE,
  refresh_unavailable: "Could not refresh your session right now. Try again in a moment.",
  timeout: "The server is taking too long to answer. Try again.",
  network_error: "Cannot reach the server. Check your connection and try again.",
  unavailable: "The service is temporarily unavailable. Try again in a moment.",
  internal_error: "Something went wrong on our side. Try again in a moment.",
  not_found: NOT_FOUND_MESSAGE,
  // Plan 4: creating services, settings and detection (Task 11 Product texts).
  service_type_retired:
    "This service type is no longer offered. Create the service from its GitHub repo: Infra Pilot detects a Dockerfile or the language automatically.",
  repo_url_required: "This service has no repository yet. Enter a repository URL in Settings, then deploy.",
  // Image services (Plan 4 P2-7; also the [code] tags of their [error] log lines).
  image_required: "Enter the image, for example nginx:alpine.",
  invalid_image:
    "The image name is not valid. Use a public image such as nginx:alpine or ghcr.io/owner/app:tag.",
  image_host_forbidden:
    "The image's registry host was not found or is not allowed. Use a public registry such as Docker Hub or ghcr.io.",
  image_not_found: "The image was not found, or it is private. Check the name and tag; private registries are not supported yet.",
  image_platform: "The image has no version for this server's platform. Use a multi-platform tag.",
  image_pull_failed: "Pulling the image failed; this may be a temporary registry problem. Try deploying again.",
  image_services_unavailable:
    "Image services are turned off on this server until its internal registry requires a password. Contact the operator.",
  image_not_built_yet: "This deployment had no image to run; this is not a problem with your app. Deploy again.",
  // Connect tab and references (Plan 4 P2-5/P2-6; GATE-STAFF-5).
  connect_not_applicable: "Only databases have connection details.",
  unknown_reference:
    "A variable references a service or variable that does not exist in this project. Check the ${{…}} references under Variables.",
  unresolved_reference:
    "A variable references a database that has not been deployed yet. Deploy the database first, then deploy this service again.",
  reference_too_large: "A variable is too large once its references are filled in (the limits are 32 KiB per variable and 1 MiB for all of them). Shorten it under Variables.",
  invalid_settings: "One of the settings is not valid. Check the highlighted field.",
  settings_not_supported: "Databases have no build or deploy settings.",
  detect_not_applicable: "Detection needs a service built from a repository.",
  detect_run_not_found: "This detection was replaced or the service was deleted. Run it again.",
  invalid_port_variable: "The PORT variable must be a whole number from 1 to 65535. Fix it under Variables, or delete it to use the default (8080).",
  // Converting a legacy service (Plan 4 Task 13, Task 12 Product).
  detect_stale: "This detection is more than an hour old. Run it again, then convert.",
  detect_not_done: "This detection has not finished or did not succeed. Run it again, then convert.",
  convert_not_applicable: "This service already uses auto-detect, so there is nothing to convert. Reload the page to see its current settings.",
  // Renaming or creating a service (Plan 4 P2-1).
  name_taken:
    "Another service in this project already has this name, or a name that gives the same private domain. Choose another name.",
  name_reserved: 'The name "shared" is reserved for the project\'s shared variables. Choose another name.',
  // Access by project, service and deployment.
  target_not_found: "That project, service or deployment no longer exists. Reload the page.",
  grant_not_found: "That was not shared any more. Reload the page.",
  grant_limit: "This person already has 200 shared things, the most one person can have. Remove one first.",
  reference_forbidden: "You cannot use one of these references here: it does not exist, or was not shared with you.",
  // Workspaces, members and invites.
  role_forbidden: "Your access does not allow that. Ask an admin or owner of the workspace.",
  workspace_not_found: "That workspace no longer exists, or you no longer have access to it.",
  member_not_found: "That person is no longer a member of this workspace.",
  invalid_role: "That role cannot be given here.",
  last_owner: "A workspace always has an owner. Make someone else an owner first.",
  personal_workspace: "That is not possible in a personal workspace: it cannot be deleted, and the person it was made for always stays its owner.",
  workspace_not_empty: "This workspace still has projects. Only a workspace without projects can be deleted, and projects cannot be deleted today.",
  already_member: "That person is already a member of this workspace.",
  invite_limit: "This workspace has 20 open invites, the most it can have. Revoke one first.",
  invite_not_found: "That invite is no longer open: it expired, was used or was revoked.",
  invite_other_email: "This invite was made for another email address.",
  // GitHub (Plan 5 Task 7).
  github_not_configured: "GitHub is not set up on this server. Use a public repository URL.",
  github_state_invalid: "This GitHub link expired. Try connecting again.",
  github_code_invalid: "GitHub's answer expired or was already used. Try connecting again.",
  github_email_unverified: "Your GitHub account has no verified email address. Verify it on GitHub, then connect again.",
  github_installation_forbidden: "You cannot connect this GitHub account. Sign in to GitHub as its owner, or as a member of the organization, then try again.",
  github_installation_linked: "This GitHub account is already connected to another workspace, which may be one of yours. Disconnect it there first.",
  github_installation_not_found: "This GitHub account is not connected to this workspace. An admin or owner can connect it.",
  github_repo_not_found: "This repository was not found on GitHub, or Infra Pilot has no access to it.",
  github_access_revoked: "Infra Pilot can no longer read this repository on GitHub. Reconnect it in Settings > Source.",
  github_email_missing: "GitHub did not share an email address, which a new account needs. Create an account with your email and password, then turn on GitHub sign-in in the account menu.",
  github_email_in_use: "An account with your GitHub email already exists. Sign in with your password, then turn on GitHub sign-in in the account menu under GitHub accounts.",
  github_signin_taken: "This GitHub account already signs in to another Infra Pilot account.",
  github_signin_only: "GitHub is the only way to sign in to this account, so it cannot be turned off or moved to another GitHub account.",
  password_required: "Enter your password to change GitHub sign-in.",
  password_wrong: "That password is not right. Try again.",
  github_unavailable: "GitHub is not answering right now. Try again in a minute.",
  // Detect and build failure codes (also the [code] tags of [error] log lines).
  detect_failed: "Infra Pilot could not work out how to build this app.",
  invalid_root_directory: "The Root Directory is not valid.",
  invalid_build_source: "The repository or branch is not valid.",
  repo_unreachable:
    "Repository not found, or it is private. Check the URL and branch; a private repository must be connected through GitHub.",
  repo_host_forbidden:
    "The repository host was not found or is not allowed. Check the repository URL; use a public Git host such as GitHub or GitLab.",
  repo_too_large: "The repository is too large to build. Remove large files or set a Root Directory.",
  worker_misconfigured: "The build server is misconfigured; this is not a problem with your app. Contact the operator.",
  detect_unavailable: "The build server could not run detection right now. Try again in a minute.",
  detect_timeout: "Detection took too long and was stopped. Try again; if it keeps happening, the build server may be down.",
  build_failed: "The build failed: a build step exited with an error.",
  build_timeout: "The build ran longer than the build time limit and was stopped.",
  // Plan 4 Task 13 step 5: a nodejs/nextjs/react service that was never converted.
  builder_removed: "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again.",
  push_failed: "Pushing the image to the registry failed; this is not a problem with your app.",
  clone_failed: "Cloning the repository failed (network or host error).",
  predeploy_failed: "The pre-deploy command failed; the new version was not started. See the pre-deploy lines in the log.",
  health_check_failed: "The app did not pass its health check; see the deploy log.",
  invalid_spec:
    "A variable has a name or value the container cannot take (names: letters, digits, _ . -; values: one line of valid text). Fix it in Variables.",
  invalid_target_port: "Target port must be a whole number from 1 to 65535. Fix it in Settings.",
  "repoUrl required for docker/nodejs/nextjs/react services": "Enter the repository URL for this service type.",
  "Project not found": PROJECT_GONE_MESSAGE,
  "Service not found": SERVICE_GONE_MESSAGE,
  "Connection not found": "That connection no longer exists.",
  "deployment not found": "That deployment no longer exists.",
};

const STATUS_MESSAGES: Record<number, string> = {
  0: CODE_MESSAGES.network_error,
  400: CODE_MESSAGES.invalid_request,
  401: SESSION_EXPIRED_MESSAGE,
  403: "You are not allowed to do that.",
  404: NOT_FOUND_MESSAGE,
  413: CODE_MESSAGES.request_too_large,
  429: CODE_MESSAGES.too_many_requests,
  500: CODE_MESSAGES.internal_error,
  503: CODE_MESSAGES.unavailable,
};

// The 429 sentence; says how long to wait when the server sent Retry-After.
export function rateLimitMessage(retryAfter?: number): string {
  if (retryAfter === undefined || !Number.isFinite(retryAfter) || retryAfter < 1) return CODE_MESSAGES.too_many_requests;
  // Creating invites is limited by the hour.
  if (retryAfter >= 120) return `Too many requests. Wait about ${Math.ceil(retryAfter / 60)} minutes and try again.`;
  const n = Math.ceil(retryAfter);
  return `Too many requests. Wait about ${n} ${n === 1 ? "second" : "seconds"} and try again.`;
}

// The github_unavailable sentence; a rate limit can last up to an hour.
function githubUnavailableMessage(retryAfter?: number): string {
  if (retryAfter === undefined || retryAfter < 90) return CODE_MESSAGES.github_unavailable;
  return `GitHub is not answering right now. Try again in about ${Math.ceil(retryAfter / 60)} minutes.`;
}

// humanizeApiError turns any thrown value into text a user can act on.
// `overrides` lets a call site give a code a more specific message (for
// example invalid_request in the create-project dialog).
// codeOf is the machine code of a server code string: "invalid_root_directory:
// does not exist" → "invalid_root_directory" (Task 5 PROD-2: match the prefix
// before ":"). A sentence ("Project not found") is returned as is.
export function codeOf(code: string): string {
  const m = /^([a-z][a-z0-9_]*):/.exec(code);
  return m ? m[1] : code;
}

// codeMessage is the text for a code (or a "code: detail" string), or null
// when the code is unknown.
export function codeMessage(code: string): string | null {
  for (const c of [code, codeOf(code)]) {
    if (c && Object.hasOwn(CODE_MESSAGES, c)) return CODE_MESSAGES[c];
  }
  return null;
}

// The same for a hidden service as for one that does not exist.
export const referenceForbiddenText = (ref: string): string =>
  `You cannot use \${{${ref}}} here: it does not exist, or was not shared with you. Use a variable of a service you can change, or ask a member of the project to add this one.`;

export function humanizeApiError(err: unknown, overrides: Record<string, string> = {}): string {
  if (err instanceof ApiError) {
    const base = codeOf(err.code);
    if (base === "reference_forbidden" && err.reference) return referenceForbiddenText(err.reference);
    if (err.code && Object.hasOwn(overrides, err.code)) return overrides[err.code];
    if (base && Object.hasOwn(overrides, base)) return overrides[base];
    if (base === "too_many_requests") return rateLimitMessage(err.retryAfter);
    if (base === "github_unavailable") return githubUnavailableMessage(err.retryAfter);
    // The server says why this GitHub account was refused.
    if (base === "github_installation_forbidden" && err.detail) return err.detail;
    const known = codeMessage(err.code);
    if (known !== null) return known;
    if (Object.hasOwn(STATUS_MESSAGES, err.status)) return STATUS_MESSAGES[err.status];
    // A sentence the server wrote for people ("Connection already exists").
    if (err.code.includes(" ")) return err.code;
    if (err.status >= 500) return CODE_MESSAGES.internal_error;
    return "Something went wrong. Try again.";
  }
  if (err instanceof TypeError) return CODE_MESSAGES.network_error;
  return "Something went wrong. Try again.";
}
