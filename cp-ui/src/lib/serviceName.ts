// Pure helpers for renaming a service (Plan 4 P2-1). No DOM, so
// scripts/check-api-logic.ts runs them under node. They mirror
// control-plane-go/internal/store (Slugify, SlugCandidate, reservedSlugs and
// RenameService's rule, CTO P2-1 rulings 1-3); the server is the truth.
import { isValidProjectName, projectNameTooLong } from "./projectName.ts";

// slugify mirrors store.Slugify: ASCII letters lowercased (no other case
// mapping), every run of other characters one dash, at most 40 characters,
// dashes trimmed, "svc" when nothing is left.
export function slugify(name: string): string {
  let out = "";
  let dash = false;
  for (const ch of name) {
    if (/^[A-Za-z0-9]$/.test(ch)) {
      out += ch.toLowerCase();
      dash = false;
    } else if (!dash) {
      out += "-";
      dash = true;
    }
  }
  out = out.replace(/^-+|-+$/g, "");
  if (out.length > 40) out = out.slice(0, 40).replace(/-+$/, "");
  return out === "" ? "svc" : out;
}

// RESERVED_SLUGS mirrors store.reservedSlugs: "shared" is the namespace of
// the project's shared variables (${{shared.VAR}}).
export const RESERVED_SLUGS: ReadonlySet<string> = new Set(["shared"]);

// slugCandidate mirrors store.SlugCandidate: base for n <= 1, else base cut
// so "<base>-n" stays within 40 characters (dashes trimmed) plus "-n".
export function slugCandidate(base: string, n: number): string {
  if (n <= 1) return base;
  const suf = `-${n}`;
  return base.slice(0, 40 - suf.length).replace(/-+$/, "") + suf;
}

function isCandidateOf(slug: string, base: string): boolean {
  if (slug === base) return true;
  const m = /-([1-9][0-9]*)$/.exec(slug);
  if (!m) return false;
  const n = Number(m[1]);
  return n >= 2 && slugCandidate(base, n) === slug;
}

// nextSlug previews the slug a rename gives: the stored slug when it is a
// candidate of the new name's base slug (a cosmetic rename keeps a
// backfilled web-2), else the base slug.
export function nextSlug(currentSlug: string | undefined, draft: string): string {
  const base = slugify(draft.trim());
  return currentSlug && isCandidateOf(currentSlug, base) ? currentSlug : base;
}

export function privateDomain(slug: string): string {
  return `${slug}.internal`;
}

// Service names follow the project-name rule: 2 to 100 characters after
// trimming. One wording for Settings and the New menu (PROD-6).
export const NAME_TOO_SHORT = "Names need at least 2 characters.";
export const NAME_TOO_LONG = "Names can be at most 100 characters.";
export const NAME_RESERVED = 'The name "shared" is reserved for the project\'s shared variables. Choose another name.';

export function nameProblem(raw: string): string | null {
  if (projectNameTooLong(raw)) return NAME_TOO_LONG;
  if (!isValidProjectName(raw)) return NAME_TOO_SHORT;
  return null;
}

// reservedProblem: a typed name whose slug is reserved (the server answers
// 400 name_reserved), unless a rename keeps the current slug.
export function reservedProblem(draft: string, currentSlug?: string): string | null {
  const base = slugify(draft.trim());
  if (!RESERVED_SLUGS.has(base)) return null;
  if (currentSlug && isCandidateOf(currentSlug, base)) return null;
  return NAME_RESERVED;
}

// nameTakenMessage is the 409 name_taken text for a typed name (ruling 4).
export function nameTakenMessage(draft: string): string {
  return `Another service in this project already uses the private domain \`${privateDomain(slugify(draft.trim()))}\`. Choose a name with different letters or numbers.`;
}

// svcFallbackNote: the name has no ASCII letter or digit, so its slug falls
// back to "svc".
export function svcFallbackNote(draft: string): string | null {
  const d = draft.trim();
  return d !== "" && !/[A-Za-z0-9]/.test(d)
    ? "This name has no letters a-z or digits, so the private domain will be `svc.internal`."
    : null;
}

// PendingRename is a slug-changing rename the running deployment does not
// know yet: the slug it answers at, the deployments that existed when the
// service was renamed (null when their list had not loaded), and the time of
// the rename on this browser's clock.
export interface PendingRename {
  runningSlug: string;
  knownDeployments: readonly string[] | null;
  renamedAt: number;
}

interface DeploymentRef {
  id: string;
  status: string;
  createdAt: string;
}

// pendingRunningSlug is the slug the running deployment answers at while a
// rename still waits for a deploy, else undefined. A deployment created after
// the rename that reached "deployed" ends the wait (BB-2); one that was in
// flight at the rename does not (it loaded the old slug). The known ids decide
// when there are any, since the browser's clock may be off from the server's;
// without them createdAt is compared with the rename time (FR-5).
export function pendingRunningSlug(r: PendingRename | undefined, deployments: readonly DeploymentRef[]): string | undefined {
  if (!r) return undefined;
  const isLater = (d: DeploymentRef) => (r.knownDeployments ? !r.knownDeployments.includes(d.id) : Date.parse(d.createdAt) > r.renamedAt);
  return deployments.some((d) => d.status === "deployed" && isLater(d)) ? undefined : r.runningSlug;
}

// noteRename records a rename away from oldSlug; a second rename before any
// deploy keeps the slug that is really running. deployments is null when the
// list has not loaded.
export function noteRename(prev: PendingRename | undefined, oldSlug: string, deployments: readonly DeploymentRef[] | null, now: number): PendingRename {
  return { runningSlug: pendingRunningSlug(prev, deployments ?? []) ?? oldSlug, knownDeployments: deployments?.map((d) => d.id) ?? null, renamedAt: now };
}

// renameNote is the help under the Name field (rulings 3-4, PROD-4).
// runningSlug (PROD-8) is the slug the running deployment still answers at
// after a rename (pendingRunningSlug): the new domain is live only after the
// next deploy, so the idle help says so.
export function renameNote(currentSlug: string | undefined, draft: string, savedName?: string, runningSlug?: string): string {
  const unchanged = savedName !== undefined && draft.trim() === savedName;
  if (!currentSlug || unchanged || nameProblem(draft) !== null || reservedProblem(draft, currentSlug) !== null) {
    if (currentSlug && runningSlug && runningSlug !== currentSlug) {
      return `Other services in this project reach this one at \`${privateDomain(currentSlug)}\` and use its variables as \`${refExpr(currentSlug)}\` after the next deploy; until then the running deployment answers at \`${privateDomain(runningSlug)}\`.`;
    }
    return currentSlug
      ? `Other services in this project reach this one at \`${privateDomain(currentSlug)}\` and use its variables as \`${refExpr(currentSlug)}\`. Both follow the name: a rename that changes the domain takes effect on the next deploy, and other services' references must then be updated by hand.`
      : "Other services in this project reach this one at its private domain, which follows the name: a rename changes it on the next deploy.";
  }
  const next = nextSlug(currentSlug, draft);
  if (next === currentSlug) return `The private domain stays \`${privateDomain(currentSlug)}\`.`;
  const svc = svcFallbackNote(draft);
  // GATE-STAFF-1: references are bound to the slug, so other services keep
  // the old one until their owner edits them.
  return `Renaming changes the private domain from \`${privateDomain(currentSlug)}\` to \`${privateDomain(next)}\`. The new domain takes effect on the next deploy.${svc ? ` ${svc}` : ""} Other services that use \`${refExpr(currentSlug)}\` or \`${privateDomain(currentSlug)}\` must be updated to \`${refExpr(next)}\` and \`${privateDomain(next)}\`, and reach this service there only after it is redeployed.`;
}

// refExpr is how other services reference this one's variables.
function refExpr(slug: string): string {
  return `\${{${slug}.…}}`;
}

// renamedMessage is the success line after a rename (PROD-4). References
// follow their service: the server rewrites them to the new name. referencedBy
// is the rename answer's list of the other services that still need a hand:
// a variable of theirs names the old slug and was saved before references
// were tied to a service, or when no service had that name (GATE-STAFF-1);
// undefined when the server did not send it. A host written out as
// `<old>.internal` is never changed.
export function renamedMessage(oldSlug: string | undefined, newSlug: string, referencedBy?: readonly string[]): string {
  // PROD-R1-4: the slug had not loaded yet, so whether it changed is unknown.
  if (!oldSlug) return `Renamed. The private domain is \`${privateDomain(newSlug)}\` from the next deploy.`;
  if (oldSlug === newSlug) return `Renamed. The private domain stays \`${privateDomain(newSlug)}\`.`;
  const base = `Renamed. The private domain becomes \`${privateDomain(newSlug)}\` on the next deploy; until then the running service keeps \`${privateDomain(oldSlug)}\`.`;
  const hosts = `A host written out as \`${privateDomain(oldSlug)}\` is not changed.`;
  if (referencedBy === undefined) return `${base} References to this service follow the rename; check other services for any that still say \`${refExpr(oldSlug)}\`. ${hosts}`;
  if (referencedBy.length === 0) return `${base} References to this service in other services' variables follow the rename and now say \`${refExpr(newSlug)}\`. ${hosts}`;
  return `${base} Most references follow the rename, but ${referencedBy.join(", ")} still ${referencedBy.length === 1 ? "has" : "have"} an older one: change \`${refExpr(oldSlug)}\` to \`${refExpr(newSlug)}\` there. ${hosts}`;
}
