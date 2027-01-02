// Checks of lib/workspaces.ts and of what workspaces changed elsewhere.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { ApiError, humanizeApiError, rateLimitMessage } from "../../src/lib/errors.ts";
import { connectLines, safeReturnPath } from "../../src/lib/github.ts";
import { parseEndEvent, planAfterEnd } from "../../src/lib/logStream.ts";
import {
  LAST_OWNER_TEXT, PERSONAL_OWNER_TEXT, ROLES, ROLE_TEXTS, aRole, canEdit, canManage, choiceValue, deleteBlocked, expiresText, inviteLink, inviteProblem, inviterText,
  isOwner, looksLikeEmail, memberRules, pickWorkspace, readChoice, readInviteToken, roleChangeQuestion, workspaceHint, workspaceNameProblem,
  type Role, type Workspace, type WorkspaceMember,
} from "../../src/lib/workspaces.ts";
import { check } from "./harness.ts";

const ws = (over: Partial<Workspace> = {}): Workspace => ({ id: "w1", name: "Acme", personal: false, role: "owner", memberCount: 2, createdAt: "2027-01-01T00:00:00Z", ...over });
const mine = ws({ id: "ws_me", name: "Personal", personal: true });
const member = (userId: string, role: Role, you = false): WorkspaceMember => ({ userId, email: `${userId}@x.dev`, name: null, role, joinedAt: "2027-01-01T00:00:00Z", you });

await check("workspaces: what each role is offered, and an unknown role gets nothing", () => {
  assert.deepEqual(ROLES.map((r) => [canEdit(r), canManage(r), isOwner(r)]), [[false, false, false], [false, false, false], [true, false, false], [true, true, false], [true, true, true]]);
  for (const r of [undefined, null, "", "root"]) assert.deepEqual([canEdit(r), canManage(r), isOwner(r)], [false, false, false]);
  for (const r of ROLES) assert.ok(ROLE_TEXTS[r].length < 100, r);
  assert.equal(aRole("admin"), "an admin");
  assert.equal(aRole("member"), "a member");
});

await check("workspaces: the choice belongs to its user, and falls back to the personal one", () => {
  const raw = choiceValue("w1", "a@x.dev");
  assert.equal(readChoice(raw, "a@x.dev"), "w1");
  assert.equal(readChoice(raw, "b@x.dev"), null);
  for (const bad of [null, "", "w1", "{}", '{"id":5,"user":"a@x.dev"}', '{"id":"","user":"a@x.dev"}']) assert.equal(readChoice(bad, "a@x.dev"), null, String(bad));
  const list = [mine, ws()];
  assert.equal(pickWorkspace(list, "w1")?.id, "w1");
  assert.equal(pickWorkspace(list, "gone")?.id, "ws_me");
  assert.equal(pickWorkspace(list, null)?.id, "ws_me");
  assert.equal(pickWorkspace([], "w1"), null);
});

await check("workspaces: two called Personal can be told apart", () => {
  const list = [mine, ws({ id: "ws_other", name: "Personal", personal: true, role: "viewer" }), ws({ role: "admin" })];
  assert.deepEqual(list.map((w) => workspaceHint(w, list)), ["Yours", "Shared with you", "Admin"]);
});

await check("workspaces: a name follows the rules of a project's", () => {
  assert.equal(workspaceNameProblem("Acme"), null);
  assert.equal(workspaceNameProblem("a"), "Use 2 to 100 characters.");
  assert.equal(workspaceNameProblem("x".repeat(101)), "Use 2 to 100 characters.");
  assert.equal(workspaceNameProblem("a\u0007b"), "The name has characters that cannot be used.");
});

await check("workspaces: members an actor may change, remove or leave as", () => {
  const list = [mine, ws()];
  const owner = member("o", "owner");
  const people = [owner, member("m", "member"), member("v", "viewer")];
  const rules = (role: Role, m: WorkspaceMember, all = people) => memberRules(ws({ role }), list, all, m);
  assert.deepEqual(rules("owner", { ...owner, you: true }), { roles: ["owner"], canRemove: false, note: LAST_OWNER_TEXT });
  // With a second owner, an owner may change either and an admin neither.
  const two = [owner, member("o2", "owner"), member("m", "member")];
  assert.deepEqual(rules("owner", owner, two), { roles: [...ROLES], canRemove: true, note: null });
  assert.deepEqual(rules("admin", owner, two), { roles: ["owner"], canRemove: false, note: "Only an owner can change an owner." });
  // An admin never offers ownership.
  assert.deepEqual(rules("admin", people[1]), { roles: ["guest", "viewer", "member", "admin"], canRemove: true, note: null });
  // Below admin: nothing but leaving.
  for (const role of ["viewer", "member"] as const) {
    assert.deepEqual(rules(role, { ...people[1], you: true }), { roles: ["member"], canRemove: true, note: null });
    assert.equal(rules(role, people[2]).canRemove, false);
  }
});

await check("workspaces: a personal workspace keeps its person as owner", () => {
  const me = member("me", "owner", true);
  const list = [mine, ws()];
  assert.deepEqual(memberRules(mine, list, [me], me), { roles: ["owner"], canRemove: false, note: PERSONAL_OWNER_TEXT });
  // Another owner does not free the person it was made for.
  const second = member("o2", "owner");
  assert.equal(memberRules(mine, list, [me, second], me).note, PERSONAL_OWNER_TEXT);
  assert.equal(memberRules(mine, list, [me, second], second).canRemove, true);
  assert.equal(deleteBlocked(mine, 0), "A personal workspace cannot be deleted.");
});

await check("workspaces: what stands in the way of a delete", () => {
  assert.equal(deleteBlocked(ws(), 0), null);
  assert.equal(deleteBlocked(ws(), null), null); // the server decides
  assert.match(deleteBlocked(ws(), 1) ?? "", /^This workspace has 1 project\. .*projects cannot be deleted today\.$/);
  assert.match(deleteBlocked(ws(), 3) ?? "", /has 3 projects/);
});

await check("workspaces: a role change that is hard to take back is asked about", () => {
  const m = member("m", "member");
  assert.equal(roleChangeQuestion(m, "admin"), null);
  assert.equal(roleChangeQuestion(m, "viewer"), null);
  assert.match(roleChangeQuestion(m, "owner")?.title ?? "", /m@x\.dev an owner/);
  assert.match(roleChangeQuestion({ ...m, role: "admin", you: true }, "viewer")?.title ?? "", /your own role/);
});

const TOKEN = "AbC-_".repeat(8) + "xyz";

await check("invites: the link, and only a whole token is read back", () => {
  assert.equal(TOKEN.length, 43);
  const link = inviteLink("https://app.example.com", TOKEN);
  assert.equal(link, `https://app.example.com/invite#${TOKEN}`);
  assert.equal(readInviteToken(new URL(link).hash), TOKEN);
  for (const bad of ["", "#", TOKEN.slice(1), `${TOKEN}x`, `${TOKEN.slice(1)}=`, `#${TOKEN}&a=b`]) assert.equal(readInviteToken(bad), null, bad);
  // A finished GitHub connect never goes back to an invite.
  assert.equal(safeReturnPath("/invite"), "/projects");
});

await check("invites: expiry, inviter and email in words", () => {
  const now = Date.parse("2027-01-01T00:00:00Z");
  const at = (h: number) => expiresText(new Date(now + h * 3_600_000).toISOString(), now);
  assert.deepEqual([at(167), at(48), at(47), at(1), at(0.5), at(0), at(-3)], ["Expires in 6 days", "Expires in 2 days", "Expires in 47 hours", "Expires in 1 hour", "Expires in less than an hour", "Expired", "Expired"]);
  assert.equal(expiresText("nope", now), "");
  const p = { workspaceName: "Acme", role: "member" as const, invitedByEmail: "a@x.dev", invitedByName: null, expiresAt: "" };
  assert.equal(inviterText(p), "a@x.dev");
  assert.equal(inviterText({ ...p, invitedByName: "Ada" }), "Ada (a@x.dev)");
  assert.equal(looksLikeEmail(" a@x.dev "), true);
  for (const bad of ["", "a", "a@", "a b@x.dev"]) assert.equal(looksLikeEmail(bad), false, bad);
});

await check("invites: refusals are final and a passing failure is not", () => {
  const p = (status: number, code: string) => inviteProblem(new ApiError(status, code), "me@x.dev");
  for (const [s, c] of [[404, "invite_not_found"], [403, "invite_other_email"], [409, "already_member"]] as const) assert.equal(p(s, c).final, true, c);
  assert.match(p(403, "invite_other_email").text, /signed in as me@x\.dev/);
  for (const [s, c] of [[429, "too_many_requests"], [500, "internal_error"], [0, "network_error"]] as const) assert.equal(p(s, c).final, false, c);
});

await check("invites: the token stays out of lasting storage and the console, and leaves the address first", () => {
  const src = (p: string) => readFileSync(new URL(`../../src/${p}`, import.meta.url), "utf8");
  for (const f of ["lib/invite.ts", "pages/InvitePage.tsx", "components/workspaces/Invites.tsx"]) assert.doesNotMatch(src(f), /console\.|localStorage\./, f);
  const main = src("main.tsx");
  const at = main.indexOf("\ncaptureInvite()");
  assert.ok(at > 0 && at < main.indexOf("\ninstallHistoryGuard()") && at < main.indexOf("createRoot(document"));
});

await check("workspaces: the server's refusals in words", () => {
  for (const c of ["role_forbidden", "workspace_not_found", "member_not_found", "last_owner", "personal_workspace", "workspace_not_empty", "already_member", "invite_limit", "invite_not_found", "invite_other_email", "invalid_role"]) {
    assert.doesNotMatch(humanizeApiError(new ApiError(409, c)), /_|went wrong/, c);
  }
  assert.match(humanizeApiError(new ApiError(404, "Project not found")), /no longer have access/);
  assert.equal(humanizeApiError(new ApiError(403, "")), "You are not allowed to do that.");
  assert.equal(rateLimitMessage(1800), "Too many requests. Wait about 30 minutes and try again.");
  // The server explains a refused GitHub organisation itself.
  assert.equal(humanizeApiError(new ApiError(403, "github_installation_forbidden", undefined, undefined, "Only an administrator.")), "Only an administrator.");
});

await check("GitHub: an organization's skip reasons, and accounts that must be named", () => {
  const base = { configured: true as const, workspaceId: "w1", canManage: true, installUrl: "", authorizeUrl: "", signInLogin: null, installations: [], linked: [] };
  const lines = (reason: string) => connectLines({ ...base, skipped: [{ installationId: 7, accountLogin: "acme", reason }] });
  assert.match(lines("not_org_admin").skipped[0], /^@acme is an organization you do not administer\./);
  assert.match(lines("org_unreadable").skipped[0], /^@acme could not be connected: .*Members: read/);
  assert.match(lines("needs_choice").skipped[0], /everyone in this workspace with the member role or higher can read and deploy/);
  assert.deepEqual(lines("needs_choice").again, [{ installationId: 7, accountLogin: "acme", before: false }]);
  assert.deepEqual(lines("disconnected").again, [{ installationId: 7, accountLogin: "acme", before: true }]);
  assert.deepEqual(lines("not_org_admin").again, []);
});

await check("logs: removed access is final, an access that could not be checked is not", () => {
  assert.equal(parseEndEvent('{"reason":"access_removed"}'), "access_removed");
  assert.equal(parseEndEvent('{"reason":"unavailable"}'), "unavailable");
  const plan = (reason: "max_duration" | "unavailable", msSinceOpen: number) => planAfterEnd({ reason, msSinceOpen, msSinceLastSilent: 1e9, attempts: 1, rand: 0.5 });
  for (const ms of [1_000, 60_000]) assert.deepEqual(plan("unavailable", ms), plan("max_duration", ms));
});
