// Pure helpers of workspaces, members and invites, and the JSON of their
// routes. No DOM, no React, no import.meta: node runs them in
// scripts/checks/workspaces.ts.
import { ApiError, humanizeApiError } from "./errors.ts";
import { isValidProjectName } from "./projectName.ts";

export type Role = "viewer" | "member" | "admin" | "owner";

// From the least to the most.
export const ROLES: readonly Role[] = ["viewer", "member", "admin", "owner"];

export interface Workspace {
  id: string;
  name: string;
  personal: boolean;
  // The signed-in user's role.
  role: Role;
  memberCount: number;
  createdAt: string;
}

export interface WorkspaceMember {
  userId: string;
  email: string;
  name: string | null;
  role: Role;
  joinedAt: string;
  you: boolean;
}

export interface WorkspaceInvite {
  id: string;
  email: string;
  role: Role;
  invitedByEmail: string;
  createdAt: string;
  expiresAt: string;
}

// The answer of a new invite: the only one that ever holds the token.
export interface CreatedInvite extends WorkspaceInvite {
  token: string;
}

export interface InvitePreview {
  workspaceName: string;
  role: Role;
  invitedByEmail: string;
  invitedByName: string | null;
  expiresAt: string;
}

// ---- roles. The server decides; these only choose what a screen offers. An
// unknown role (not loaded yet, or newer than this page) may do nothing.

const rank = (role: string | null | undefined) => ROLES.indexOf(role as Role);

// canEdit: projects, services, variables, deploys.
export const canEdit = (role: string | null | undefined): boolean => rank(role) >= rank("member");
// canManage: the workspace's name, members, invites and GitHub accounts.
export const canManage = (role: string | null | undefined): boolean => rank(role) >= rank("admin");
export const isOwner = (role: string | null | undefined): boolean => role === "owner";

export const ROLE_LABELS: Record<Role, string> = { viewer: "Viewer", member: "Member", admin: "Admin", owner: "Owner" };
export const ROLE_TEXTS: Record<Role, string> = {
  viewer: "Sees projects, settings, build and start commands, and logs. Secret values stay hidden.",
  member: "Creates, changes and deploys services, and can show secret values.",
  admin: "Everything a member can do, and manages members, invites and GitHub accounts.",
  owner: "Everything an admin can do, deletes the workspace and decides who is an owner.",
};

export const roleLabel = (role: string): string => ROLE_LABELS[role as Role] ?? role;

// "an admin", "a member".
export const aRole = (role: string): string => `${/^[aeiou]/.test(role) ? "an" : "a"} ${roleLabel(role).toLowerCase()}`;

export const VIEWER_NOTE = "You can view this project";
export const ASK_ADMIN_GITHUB = "Only an admin or owner of this workspace can connect GitHub accounts. Ask one of them.";

// ---- the chosen workspace, kept per user in localStorage cp_workspace

export const choiceValue = (id: string, user: string): string => JSON.stringify({ id, user });

export function readChoice(raw: string | null, user: string): string | null {
  try {
    const v = JSON.parse(raw ?? "null") as { id?: unknown; user?: unknown } | null;
    return v && v.user === user && typeof v.id === "string" && v.id !== "" ? v.id : null;
  } catch {
    return null;
  }
}

// pickWorkspace is the chosen workspace, or the user's own personal one (the
// API lists it first) when that is gone or was never chosen.
export function pickWorkspace(list: Workspace[], chosen: string | null): Workspace | null {
  return list.find((w) => w.id === chosen) ?? list[0] ?? null;
}

// workspaceHint tells workspaces apart in the menu. Someone else's personal
// workspace is usually called "Personal" too.
export function workspaceHint(w: Workspace, list: Workspace[]): string {
  if (w.personal) return w.id === list[0]?.id ? "Yours" : "Shared with you";
  return roleLabel(w.role);
}

// A workspace's name follows the rules of a project's.
export function workspaceNameProblem(raw: string): string | null {
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f-\u009f]/.test(raw.trim())) return "The name has characters that cannot be used.";
  return isValidProjectName(raw) ? null : "Use 2 to 100 characters.";
}

// ---- what may be done with a member

export interface MemberRules {
  // The roles to choose from; just the current one when it cannot change.
  roles: Role[];
  canRemove: boolean;
  // Why nothing can be changed, in words.
  note: string | null;
}

export const LAST_OWNER_TEXT = "The only owner. A workspace always has one: make someone else an owner first.";
export const PERSONAL_OWNER_TEXT = "The workspace was made for this person, who always stays its owner.";

// memberRules mirrors the server: only an owner touches an owner or makes one,
// the last owner stays, and so does the person a personal workspace is for.
// When several owners share a personal workspace, only the server knows whose
// it is. Everyone else may leave, whatever their role.
export function memberRules(w: Workspace, list: Workspace[], members: WorkspaceMember[], m: WorkspaceMember): MemberRules {
  const fixed = (note: string | null): MemberRules => ({ roles: [m.role], canRemove: false, note });
  if (m.role === "owner") {
    const only = members.filter((x) => x.role === "owner").length === 1;
    if (w.personal && (only || (m.you && w.id === list[0]?.id))) return fixed(PERSONAL_OWNER_TEXT);
    if (only) return fixed(LAST_OWNER_TEXT);
    if (!isOwner(w.role)) return fixed(canManage(w.role) ? "Only an owner can change an owner." : null);
  }
  if (!canManage(w.role)) return { roles: [m.role], canRemove: m.you, note: null };
  return { roles: isOwner(w.role) ? [...ROLES] : ROLES.filter((r) => r !== "owner"), canRemove: true, note: null };
}

// roleChangeQuestion asks before a change that is hard to take back: giving
// ownership, or lowering one's own role. null: no question.
export function roleChangeQuestion(m: WorkspaceMember, to: Role): { title: string; message: string } | null {
  if (m.you && rank(to) < rank(m.role)) {
    return { title: `Change your own role to ${roleLabel(to).toLowerCase()}?`, message: "You lose rights in this workspace at once. Only someone with a higher role can give them back." };
  }
  if (to === "owner") {
    return { title: `Make ${m.email} an owner?`, message: "An owner can delete the workspace, and change or remove every member, you included." };
  }
  return null;
}

// ---- invites

export const INVITE_PATH = "/invite";
const TOKEN = /^[A-Za-z0-9_-]{43}$/;

export function inviteLink(origin: string, token: string): string {
  return `${origin}${INVITE_PATH}#${token}`;
}

// readInviteToken is the token of an invite link's fragment, or null.
export function readInviteToken(hash: string): string | null {
  const t = hash.replace(/^#/, "");
  return TOKEN.test(t) ? t : null;
}

// A rough check, for the button only: the server decides.
export const looksLikeEmail = (raw: string): boolean => /^[^\s@]+@[^\s@]+$/.test(raw.trim()) && raw.trim().length <= 254;

// expiresText: "Expires in 6 days", "Expires in 5 hours", "Expires in less
// than an hour", "Expired"; "" for an unreadable time.
export function expiresText(iso: string, now: number): string {
  const at = Date.parse(iso);
  if (Number.isNaN(at)) return "";
  const hours = (at - now) / 3_600_000;
  if (hours <= 0) return "Expired";
  if (hours < 1) return "Expires in less than an hour";
  const [n, unit] = hours < 48 ? [Math.floor(hours), "hour"] : [Math.floor(hours / 24), "day"];
  return `Expires in ${n} ${unit}${n === 1 ? "" : "s"}`;
}

export const inviterText = (p: InvitePreview): string => (p.invitedByName ? `${p.invitedByName} (${p.invitedByEmail})` : p.invitedByEmail);

export interface InviteProblem {
  title: string;
  text: string;
  // The invite cannot be used from here any more: its token is forgotten.
  final: boolean;
}

// inviteProblem is a failed preview or accept in words. Nothing of it comes
// from the link.
export function inviteProblem(err: unknown, email: string): InviteProblem {
  const code = err instanceof ApiError ? err.code : "";
  switch (code) {
    case "invite_not_found":
      return { title: "This invite cannot be used", text: "It expired, was already used, or was withdrawn. Ask the person who invited you for a new link.", final: true };
    case "invite_other_email":
      return { title: "This invite is for someone else", text: `It was made for another email address. You are signed in${email ? ` as ${email}` : ""}. Sign in with the invited address and open the link again, or ask for an invite to this address.`, final: true };
    case "already_member":
      return { title: "You are already a member", text: "You already belong to this workspace, and your role stays as it is.", final: true };
  }
  return { title: "The invite could not be checked", text: humanizeApiError(err), final: false };
}

// deleteBlocked says why a workspace cannot be deleted, before it is tried.
export function deleteBlocked(w: Workspace, projects: number | null): string | null {
  if (w.personal) return "A personal workspace cannot be deleted.";
  if (projects) return `This workspace has ${projects} ${projects === 1 ? "project" : "projects"}. Only a workspace without projects can be deleted, and projects cannot be deleted today.`;
  return null;
}
