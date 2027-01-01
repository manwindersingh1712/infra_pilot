// Reference variables (Plan 4 P2-6): the grammar of ${{<slug>.<VAR>}} and
// ${{shared.<VAR>}}, mirrored from control-plane-go/internal/refs, plus the
// pure helpers of the Variables tab (autocomplete, hints, the raw .env
// editor). No React, so scripts/check-api-logic.ts can import it.

export const SHARED_NAMESPACE = "shared";
export const REF_OPEN = "${{";

// Same pattern as refs.re (Go), character for character: namespace letters
// of both cases, digits, _ and -; key as runtime.ValidEnvKey; optional
// spaces inside the braces. The space class is spelled out ([\t\n\f\r ],
// RE2's \s) because JS \s would also match NBSP and other Unicode spaces
// (STAFF-3). Any text of this form is a reference: there is no escape.
const REF_RE = /\$\{\{[\t\n\f\r ]*([A-Za-z0-9_-]+)\.([A-Za-z0-9_][A-Za-z0-9_.-]*)[\t\n\f\r ]*\}\}/g;
const KEY_RE = /^[A-Za-z0-9_][A-Za-z0-9_.-]*$/;
export const MAX_KEY_BYTES = 256;
export const MAX_VALUE_BYTES = 32 << 10;

export interface Ref {
  namespace: string;
  key: string;
  start: number;
  end: number;
}

export function findRefs(value: string): Ref[] {
  if (!value.includes(REF_OPEN)) return [];
  const out: Ref[] = [];
  for (const m of value.matchAll(REF_RE)) {
    out.push({ namespace: m[1], key: m[2], start: m.index ?? 0, end: (m.index ?? 0) + m[0].length });
  }
  return out;
}

// isPureReference mirrors refs.IsPure: references back to back, no literal
// text. The API lists such a value unmasked (PROD-2).
export function isPureReference(value: string): boolean {
  const refs = findRefs(value);
  if (refs.length === 0) return false;
  let last = 0;
  for (const r of refs) {
    if (r.start !== last) return false;
    last = r.end;
  }
  return last === value.length;
}

// hasMalformedRef: the value holds a "${{" that starts no well-formed
// reference; the worker uses such text as written (open question 2).
export function hasMalformedRef(value: string): boolean {
  const refs = findRefs(value);
  for (let i = value.indexOf(REF_OPEN); i >= 0; i = value.indexOf(REF_OPEN, i + 1)) {
    if (!refs.some((r) => r.start === i)) return true;
  }
  return false;
}

export const MALFORMED_REF_TEXT =
  "This holds ${{ but no valid reference (${{service.VARIABLE}} or ${{shared.VARIABLE}}), so it is used as written.";

export function refExpr(namespace: string, key: string): string {
  return `${REF_OPEN}${namespace}.${key}}}`;
}

// What GET /projects/{id}/references answers: names only, never values.
export interface RefKey {
  key: string;
  source: "variable" | "published" | "system";
}
export interface RefService {
  id: string;
  name: string;
  slug: string;
  serviceType: string;
  variables: RefKey[];
}
export interface RefData {
  services: RefService[];
  shared: string[];
}

export function parseRefData(raw: unknown): RefData {
  const empty: RefData = { services: [], shared: [] };
  if (!raw || typeof raw !== "object") return empty;
  const r = raw as { services?: unknown; shared?: unknown };
  const services = Array.isArray(r.services)
    ? r.services.filter((s): s is RefService =>
        !!s && typeof s === "object" && typeof (s as RefService).slug === "string" && Array.isArray((s as RefService).variables))
    : [];
  const shared = Array.isArray(r.shared) ? r.shared.filter((k): k is string => typeof k === "string") : [];
  return { services, shared };
}

// A reference's status against the project's names. "unresolved" is a
// database's URL or password before its first deploy cannot be told from
// here; the worker reports it at deploy time.
export type RefStatus = "ok" | "unknown_service" | "unknown_key";

export interface RefCheck {
  ref: Ref;
  label: string; // "<ns>.<KEY>"
  status: RefStatus;
}

export function checkRefs(value: string, data: RefData): RefCheck[] {
  return checkRefList(findRefs(value), data);
}

function checkRefList(refs: Ref[], data: RefData): RefCheck[] {
  return refs.map((ref) => {
    const label = `${ref.namespace}.${ref.key}`;
    if (ref.namespace === SHARED_NAMESPACE) {
      return { ref, label, status: data.shared.includes(ref.key) ? "ok" : "unknown_key" };
    }
    const svc = data.services.find((s) => s.slug === ref.namespace);
    if (!svc) return { ref, label, status: "unknown_service" };
    return { ref, label, status: svc.variables.some((v) => v.key === ref.key) ? "ok" : "unknown_key" };
  });
}

// savedRowChecks are the problems of a saved variable (PROD-1): from the
// plain value when it is shown, from the value itself when the API listed
// it unmasked (a pure reference), else from the "<ns>.<KEY>" names the API
// lists for a masked value. Only the checks that are not "ok".
export interface SavedVar {
  value: string;
  reference?: boolean;
  references?: string[];
}

export function savedRowChecks(v: SavedVar, plain: string | undefined, data: RefData): RefCheck[] {
  let checks: RefCheck[];
  if (plain !== undefined) checks = checkRefs(plain, data);
  else if (v.reference) checks = checkRefs(v.value, data);
  else {
    const refs: Ref[] = [];
    for (const name of v.references ?? []) {
      const dot = name.indexOf(".");
      if (dot > 0 && dot < name.length - 1) refs.push({ namespace: name.slice(0, dot), key: name.slice(dot + 1), start: 0, end: 0 });
    }
    checks = checkRefList(refs, data);
  }
  return checks.filter((c) => c.status !== "ok");
}

export function refCheckText(c: RefCheck): string {
  switch (c.status) {
    case "ok":
      return `${c.label} resolves when this service deploys.`;
    case "unknown_service":
      return c.ref.namespace === c.ref.namespace.toLowerCase()
        ? `No service "${c.ref.namespace}" in this project. The deploy will fail with unknown_reference.`
        : `No service "${c.ref.namespace}" in this project (service names in references are lower case). The deploy will fail with unknown_reference.`;
    default:
      return c.ref.namespace === SHARED_NAMESPACE
        ? `No shared variable ${c.ref.key}. Add it in Shared variables, or the deploy will fail with unknown_reference.`
        : `${c.ref.namespace} has no variable ${c.ref.key}. The deploy will fail with unknown_reference.`;
  }
}

// An unclosed "${{" before the caret: what is being typed.
export interface CompletionContext {
  start: number; // index of "${{"
  stage: "namespace" | "key";
  namespace: string; // stage "key" only
  partial: string;
}

export function completionContext(value: string, caret: number): CompletionContext | null {
  const before = value.slice(0, caret);
  const open = before.lastIndexOf(REF_OPEN);
  if (open < 0) return null;
  const inner = before.slice(open + REF_OPEN.length);
  if (inner.includes("}")) return null;
  const text = inner.replace(/^\s+/, "");
  const m = /^([A-Za-z0-9_-]*)(?:\.([A-Za-z0-9_.-]*))?$/.exec(text);
  if (!m) return null;
  if (m[2] === undefined) return { start: open, stage: "namespace", namespace: "", partial: m[1] };
  return { start: open, stage: "key", namespace: m[1], partial: m[2] };
}

export interface Completion {
  label: string;
  detail: string;
  insert: string; // replaces value[ctx.start:caret]
  complete: boolean; // a whole reference (closes the braces)
}

const SOURCE_LABEL: Record<RefKey["source"], string> = {
  variable: "variable",
  published: "published",
  system: "system",
};

// completions: excludeId leaves out the service being edited (PROD-5; a
// self-reference still resolves when typed). A service's detail is its name
// only when it says more than the slug.
export function completions(ctx: CompletionContext, data: RefData, opts: { limit?: number; excludeId?: string } = {}): Completion[] {
  const limit = opts.limit ?? 50;
  const p = ctx.partial.toLowerCase();
  if (ctx.stage === "namespace") {
    const out: Completion[] = [];
    if (SHARED_NAMESPACE.startsWith(p)) {
      out.push({ label: SHARED_NAMESPACE, detail: "Shared variables of the project", insert: `${REF_OPEN}${SHARED_NAMESPACE}.`, complete: false });
    }
    for (const s of data.services) {
      if (s.id === opts.excludeId || !s.slug.startsWith(p)) continue;
      const detail = s.name.trim().toLowerCase() === s.slug ? "" : s.name;
      out.push({ label: s.slug, detail, insert: `${REF_OPEN}${s.slug}.`, complete: false });
    }
    return out.slice(0, limit);
  }
  const keys: { key: string; detail: string }[] =
    ctx.namespace === SHARED_NAMESPACE
      ? data.shared.map((k) => ({ key: k, detail: "shared" }))
      : (data.services.find((s) => s.slug === ctx.namespace)?.variables ?? []).map((v) => ({ key: v.key, detail: SOURCE_LABEL[v.source] }));
  return keys
    .filter((k) => k.key.toLowerCase().startsWith(p))
    .slice(0, limit)
    .map((k) => ({ label: k.key, detail: k.detail, insert: refExpr(ctx.namespace, k.key), complete: true }));
}

// tabAccepts: Tab picks only an item that completes a reference; on a
// namespace it lets focus move, so the field never traps Tab (STAFF-5).
export function tabAccepts(c: Completion | undefined): boolean {
  return !!c && c.complete;
}

// applyCompletion replaces the typed part with the completion; a complete
// reference also swallows a "}}" (or "}") right after the caret.
export function applyCompletion(value: string, caret: number, ctx: CompletionContext, c: Completion): { value: string; caret: number } {
  let rest = value.slice(caret);
  if (c.complete) rest = rest.replace(/^\s*\}\}?/, "");
  const next = value.slice(0, ctx.start) + c.insert + rest;
  return { value: next, caret: ctx.start + c.insert.length };
}

// The raw .env editor: KEY=VALUE lines. Blank lines and lines starting with
// # are ignored; "export " is accepted; a value in matching single or double
// quotes loses them (no escapes are interpreted: values are one line).
export interface DotenvLine {
  key: string;
  value: string;
}
export interface DotenvError {
  line: number; // 1-based
  message: string;
}

const utf8Len = (s: string) => new TextEncoder().encode(s).length;

export function keyProblem(key: string): string | null {
  if (!KEY_RE.test(key)) return "Names use letters, digits, _ . - and cannot start with . or -.";
  if (utf8Len(key) > MAX_KEY_BYTES) return `Names are at most ${MAX_KEY_BYTES} bytes.`;
  if (key.toUpperCase().startsWith("INFRAPILOT_")) return "INFRAPILOT_ names are set by Infra Pilot.";
  return null;
}

export function parseDotenv(text: string): { vars: DotenvLine[]; errors: DotenvError[] } {
  const vars: DotenvLine[] = [];
  const errors: DotenvError[] = [];
  const seen = new Map<string, number>();
  text.split(/\r?\n/).forEach((raw, i) => {
    const line = raw.trim();
    if (line === "" || line.startsWith("#")) return;
    const body = line.startsWith("export ") ? line.slice(7).trimStart() : line;
    const eq = body.indexOf("=");
    if (eq <= 0) {
      errors.push({ line: i + 1, message: "Expected KEY=VALUE." });
      return;
    }
    const key = body.slice(0, eq).trim();
    let value = body.slice(eq + 1).trim();
    if (value.length >= 2 && (value[0] === '"' || value[0] === "'") && value[value.length - 1] === value[0]) {
      value = value.slice(1, -1);
    }
    const kp = keyProblem(key);
    if (kp) {
      errors.push({ line: i + 1, message: `${key}: ${kp}` });
      return;
    }
    if (utf8Len(value) > MAX_VALUE_BYTES) {
      errors.push({ line: i + 1, message: `${key}: values are at most 32 KiB.` });
      return;
    }
    if (seen.has(key)) {
      errors.push({ line: i + 1, message: `${key} is already set on line ${seen.get(key)}.` });
      return;
    }
    seen.set(key, i + 1);
    vars.push({ key, value });
  });
  return { vars, errors };
}

// A value is quoted only when it needs it to read back the same.
export function serializeDotenv(vars: DotenvLine[]): string {
  return vars
    .map(({ key, value }) => {
      const needsQuotes = value !== value.trim() || value.startsWith("#") ||
        (value.length >= 2 && (value[0] === '"' || value[0] === "'") && value[value.length - 1] === value[0]);
      return `${key}=${needsQuotes ? `"${value}"` : value}`;
    })
    .join("\n");
}

// What saving the raw editor does: keys to set (new or changed) and keys to
// delete (gone from the text). Keys the editor must not touch (a managed
// database's generated password) are left alone.
export function diffVars(
  before: Record<string, string>,
  after: DotenvLine[],
  keep: (key: string) => boolean = () => false,
): { set: DotenvLine[]; remove: string[] } {
  const next = new Map(after.map((v) => [v.key, v.value]));
  const set = after.filter((v) => before[v.key] !== v.value && !keep(v.key));
  const remove = Object.keys(before).filter((k) => !next.has(k) && !keep(k)).sort();
  return { set, remove };
}

export function diffSummary(d: { set: DotenvLine[]; remove: string[] }, before: Record<string, string>): string {
  const added = d.set.filter((v) => !(v.key in before)).length;
  const changed = d.set.length - added;
  const parts: string[] = [];
  if (added) parts.push(`${added} added`);
  if (changed) parts.push(`${changed} changed`);
  if (d.remove.length) parts.push(`${d.remove.length} removed`);
  return parts.length ? parts.join(", ") : "No changes";
}

// Canvas (P2-6): POST /services/connections answers suggestions, a
// variable the app can take from the database it was connected to.
export interface Suggestion {
  serviceId: string;
  serviceName: string;
  key: string;
  value: string;
}

export function parseSuggestions(raw: unknown): Suggestion[] {
  if (!raw || typeof raw !== "object") return [];
  const s = (raw as { suggestions?: unknown }).suggestions;
  if (!Array.isArray(s)) return [];
  return s.filter((x): x is Suggestion =>
    !!x && typeof x === "object" && ["serviceId", "serviceName", "key", "value"].every((k) => typeof (x as Record<string, unknown>)[k] === "string"));
}

export function suggestionQuestion(s: Suggestion): string {
  return `Add ${s.key} to ${s.serviceName}?`;
}

export function suggestionDoneText(s: Suggestion): string {
  return `Added ${s.key} to ${s.serviceName}. Deploy ${s.serviceName} to use it.`;
}

// STAFF-6: the key was set since the connection was made; ask first.
export function suggestionExistsQuestion(s: Suggestion): string {
  return `${s.serviceName} already has ${s.key}. Replace it with ${s.value}?`;
}

// suggestionStep decides the canvas card's next step from the service's
// current variables (P2-6 re-review RR-2): "add" when the key is not set,
// "same" when it already holds exactly the suggested reference (a pure
// reference is listed as written, so it can be compared; nothing to ask),
// "ask" otherwise (the card switches to Replace / Keep).
export function suggestionStep(current: { key: string; value: string; reference?: boolean }[], s: Suggestion): "add" | "same" | "ask" {
  const v = current.find((x) => x.key === s.key);
  if (!v) return "add";
  return v.reference === true && v.value === s.value ? "same" : "ask";
}

export function suggestionSameText(s: Suggestion): string {
  return `${s.serviceName} already has ${s.key} set to ${s.value}. Nothing to change.`;
}

export function suggestionKeptText(s: Suggestion): string {
  return `Kept the existing ${s.key} on ${s.serviceName}.`;
}

// ENV_CHANGED_EVENT is dispatched on window (detail: the service id) when a
// service's variables change outside its Variables tab (the canvas
// suggestion), so an open tab reloads (PROD-6).
export const ENV_CHANGED_EVENT = "cp:env-changed";

// The generated password of a managed database (the API refuses to set or
// delete it): the raw editor leaves it alone.
const GENERATED_PASSWORD: Record<string, string> = {
  redis: "REDIS_PASSWORD",
  mongodb: "MONGO_INITDB_ROOT_PASSWORD",
  postgres: "POSTGRES_PASSWORD",
  mysql: "MYSQL_ROOT_PASSWORD",
};

export function generatedPasswordKey(serviceType: string): string {
  return GENERATED_PASSWORD[serviceType] ?? "";
}

export function isGeneratedPassword(serviceType: string, key: string): boolean {
  return GENERATED_PASSWORD[serviceType] === key;
}

// sharedDeletedNotice is the notice after a shared variable is deleted
// (Plan 4 P2-7 fix round, PROD-6).
export function sharedDeletedNotice(key: string): string {
  return `Deleted ${key}. Services that reference ${refExpr(SHARED_NAMESPACE, key)} will fail to deploy until the reference is removed.`;
}
