// Access by project, service and deployment: the JSON of its routes, and who
// may do what in words. Pure: node runs it in scripts/checks/access.ts.
import { humanizeApiError, ApiError } from "./errors.ts";
import type { RefCheck, RefData } from "./references.ts";
import { aRole, canEdit, canSee, roleLabel, roleRank, type Role, type WorkspaceMember } from "./workspaces.ts";

export type TargetType = "project" | "service" | "deployment";

export interface GrantTarget {
  type: TargetType;
  id: string;
  name: string;
  projectId: string;
  projectName: string;
  serviceId: string | null;
  serviceName: string | null;
}

export interface Grant {
  id: string;
  target: GrantTarget;
  role: Role;
}

// A grant an invite will make.
export type InviteGrant = Omit<Grant, "id">;

export interface NewGrant {
  target: { type: TargetType; id: string };
  role: Role;
}

// A member of a workspace with everything they were given.
export interface MemberAccess {
  userId: string;
  email: string;
  name: string | null;
  // In the workspace.
  role: Role;
  grants: Grant[];
}

export interface AccessVia {
  from: "workspace" | TargetType;
  role: Role;
  // null for the workspace role.
  grantId: string | null;
}

// Somebody who reaches a target, with their highest role there.
export interface TargetAccess {
  userId: string;
  email: string;
  name: string | null;
  role: Role;
  via: AccessVia[];
}

// An invite takes at most this many.
export const MAX_INVITE_GRANTS = 20;

// What sharing one deployment gives away besides its status: its logs, and
// with them whatever the app or its build printed.
export const DEPLOYMENT_LOGS_TEXT = "Sharing a deployment shares its logs, and logs can print secret values such as tokens or passwords. Share it only with people who may see them.";

export const ADDS_ONLY_TEXT = "Sharing only adds access. To limit someone to one project, service or deployment, make them a guest of the workspace and share just that.";

// ---- roles on a target

export const grantRoles = (type: TargetType): Role[] => (type === "deployment" ? ["viewer"] : ["viewer", "member"]);

const ROLE_ON: Record<TargetType, Partial<Record<Role, string>>> = {
  project: {
    viewer: "Sees every service of the project, settings and logs. Secret values stay hidden.",
    member: "Changes and deploys every service of the project, adds and deletes services, and can show secret values.",
  },
  service: {
    viewer: "Sees this service, its settings and logs. Secret values stay hidden.",
    member: "Deploys this service, changes its settings and variables, and can show its secret values.",
  },
  deployment: { viewer: "Sees the status, details and logs of this one deployment, and nothing else of the service." },
};
export const grantRoleText = (type: TargetType, role: Role): string => ROLE_ON[type][role] ?? "";

// What sharing one service cannot keep apart.
export const SERVICE_LIMITS: readonly string[] = [
  "Anyone who can deploy a service can read everything it receives when it runs, including values it takes from other services and shared variables.",
  "Services of one project can reach each other on its private network. Code deployed here can connect to the others.",
];

// ---- targets in words

// targetText: "storefront, the whole project", "api in storefront",
// "deployment “1a2b3c4” of api in storefront".
export function targetText(t: GrantTarget): string {
  switch (t.type) {
    case "project":
      return `${t.projectName}, the whole project`;
    case "service":
      return `${t.name} in ${t.projectName}`;
    default:
      return `deployment “${t.name}” of ${t.serviceName ?? "a service"} in ${t.projectName}`;
  }
}

export const grantText = (g: InviteGrant): string => `${targetText(g.target)} (${roleLabel(g.role).toLowerCase()})`;

// grantsSummary is the line under a name in a list: the first two, and how
// many more.
export function grantsSummary(grants: InviteGrant[], shown = 2): string {
  const more = grants.length - shown;
  return grants.slice(0, shown).map(grantText).join("; ") + (more > 0 ? `; and ${more} more` : "");
}

const FROM: Record<AccessVia["from"], string> = { workspace: "Workspace role", project: "Shared project", service: "Shared service", deployment: "Shared deployment" };

// viaText says where someone's access comes from, seen from a target of type
// `at`: "Workspace role: admin", "Shared project: viewer", "Shared here: member".
export function viaText(via: AccessVia[], at: TargetType): string {
  return via.filter((v) => canSee(v.role)).map((v) => `${v.from === at ? "Shared here" : FROM[v.from]}: ${roleLabel(v.role).toLowerCase()}`).join(" · ");
}

// grantHere is the grant made on the target itself: the only one its share
// dialog can change or remove.
export const grantHere = (a: TargetAccess, at: TargetType): AccessVia | null => a.via.find((v) => v.from === at && v.grantId !== null) ?? null;

// without is the role that stays when the grant made here goes, null for none.
export function without(a: TargetAccess, at: TargetType): Role | null {
  return a.via.filter((v) => v.from !== at).reduce<Role | null>((best, v) => (best === null || roleRank(v.role) > roleRank(best) ? v.role : best), null);
}

// A removed grant closes the door; values already wired up stay.
export const KEPT_VALUES_TEXT = "Services they can still deploy keep the values they already use; change the password if that matters.";
const kept = (type: TargetType): string => (type === "deployment" ? "" : ` ${KEPT_VALUES_TEXT}`);

// removeQuestion asks before a grant made here is removed.
export function removeQuestion(a: TargetAccess, at: TargetType): { title: string; message: string } {
  const left = without(a, at);
  return {
    title: `Stop sharing with ${a.email}?`,
    message: left && canSee(left)
      ? `What was shared here is removed. They keep the access they have from elsewhere, as ${aRole(left)}.${kept(at)}`
      : `They can no longer open this ${at}, and logs they have open stop.${at === "deployment" ? "" : " Secret values they have seen stay known to them."}${kept(at)}`,
  };
}

// candidates are the members who would gain something from a grant here and
// have none yet. One who has is in the list, with a menu for its role.
export function candidates(members: WorkspaceMember[], access: TargetAccess[], at: TargetType): { member: WorkspaceMember; now: Role | null; roles: Role[] }[] {
  const by = new Map(access.map((a) => [a.userId, a]));
  return members.flatMap((member) => {
    const a = by.get(member.userId);
    if (a && grantHere(a, at)) return [];
    const now = a?.role ?? (canSee(member.role) ? member.role : null);
    const roles = grantRoles(at).filter((r) => roleRank(r) > roleRank(now));
    return roles.length > 0 ? [{ member, now, roles }] : [];
  });
}

// removeGrantQuestion asks the same from the list of one person's grants.
export const removeGrantQuestion = (email: string, g: Grant): { title: string; message: string } => ({
  title: "Remove this access?",
  message: `${email} loses ${grantText(g)}, unless they can open it another way. Logs they have open stop.${kept(g.target.type)}`,
});

// ---- the grants of a new invite

export const sameTarget = (a: { type: TargetType; id: string }, b: { type: TargetType; id: string }): boolean => a.type === b.type && a.id === b.id;

// coveredBy is the grant that already gives what a new one would, or null.
export function coveredBy(grants: InviteGrant[], target: GrantTarget, role: Role): InviteGrant | null {
  return grants.find((g) => {
    if (roleRank(g.role) < roleRank(role)) return false;
    return sameTarget(g.target, target) || (g.target.type === "project" && g.target.id === target.projectId) || (g.target.type === "service" && g.target.id === target.serviceId);
  }) ?? null;
}

// withGrant adds a grant, or changes the role of the one on the same target.
export const withGrant = (grants: InviteGrant[], g: InviteGrant): InviteGrant[] =>
  grants.some((x) => sameTarget(x.target, g.target)) ? grants.map((x) => (sameTarget(x.target, g.target) ? g : x)) : [...grants, g];

export const newGrants = (grants: InviteGrant[]): NewGrant[] => grants.map((g) => ({ target: { type: g.target.type, id: g.target.id }, role: g.role }));

// inviteGrantsProblem: what stops an invite with these grants, or null.
export function inviteGrantsProblem(role: Role, grants: InviteGrant[]): string | null {
  if (role === "guest" && grants.length === 0) return "Choose what the guest can open, then select Add.";
  return grants.length > MAX_INVITE_GRANTS ? `An invite can share at most ${MAX_INVITE_GRANTS} things.` : null;
}

// accessError is a failed change of access in words.
export function accessError(err: unknown): string {
  if (err instanceof ApiError && err.code === "invalid_request" && err.field === "grants") return "These targets cannot be used together. Remove one and try again.";
  return humanizeApiError(err, { invalid_request: "That could not be shared. Reload the page and try again." });
}

// ---- what someone sees who has only parts of a project

// sharedAlone are the deployments someone can open without seeing their
// service, newest first as the API lists them.
export function sharedAlone<T extends { serviceId: string }>(deployments: T[], visibleServices: { id: string }[]): T[] {
  const seen = new Set(visibleServices.map((s) => s.id));
  return deployments.filter((d) => !seen.has(d.serviceId));
}

// roleOnService is the effective role: a role on the project counts on every
// service of it. roles is what GET /services said; a service it does not have
// yet has the project's.
export function roleOnService(project: string | null | undefined, service: string | null | undefined): string | undefined {
  return roleRank(service) > roleRank(project) ? service ?? undefined : project ?? undefined;
}

// canvasNote is the note on a canvas that cannot be changed, null when
// something can. It never says that there is more than what is shown.
export function canvasNote(project: string | null | undefined, services: (string | undefined)[]): string | null {
  if (canEdit(project) || services.some(canEdit)) return null;
  if (canSee(project)) return "You can view this project";
  return services.length > 0 ? `You can view ${services.length === 1 ? "this service" : "these services"}` : null;
}

// writableRefs leaves only what the caller may reference from a variable: with
// a role on single services, the services they can change. null: everything.
export function writableRefs(data: RefData, changeable: ReadonlySet<string> | null): RefData {
  return changeable === null ? data : { services: data.services.filter((s) => changeable.has(s.id)), shared: [], limited: true };
}

// limitedChecks keeps the problems worth showing to someone who may use only
// some references: not for the ones the stored value already holds, which stay
// allowed, whether or not the user can see where they point.
export const limitedChecks = (checks: RefCheck[], held: readonly string[]): RefCheck[] => checks.filter((c) => c.status === "ok" || !held.includes(c.label));

export const SOURCE_LOCKED_TEXT = "Your access covers this service, not where its code comes from. A member of the project can change this.";
export const GITHUB_LOCKED_TEXT = "Your access covers this service, not its GitHub connection. A member of the project can change it.";

// renameRefused: a rename that would change the address, refused.
export const RENAME_LIMITED_HELP = "Your access covers this service only: you can change how the name is written, as long as the private domain stays the same. A member of the project can do any rename.";
export const renameRefusedText = (domain: string | undefined): string =>
  `This name would change the service's private domain${domain ? ` (now ${domain})` : ""}, which the project may depend on. Keep a name that gives the same domain, or ask a member of the project to rename it.`;
