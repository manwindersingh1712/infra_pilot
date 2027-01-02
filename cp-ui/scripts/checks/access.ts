// Access by project, service and deployment (src/lib/access.ts), and the
// guest role in the rules of a workspace.
import assert from "node:assert/strict";
import {
  DEPLOYMENT_LOGS_TEXT, KEPT_VALUES_TEXT, accessError, candidates, canvasNote, coveredBy, grantHere, grantRoles, grantRoleText, grantsSummary, inviteGrantsProblem, limitedChecks,
  newGrants, removeGrantQuestion, removeQuestion, roleOnService, sharedAlone, targetText, viaText, withGrant, without, writableRefs,
  type GrantTarget, type InviteGrant, type TargetAccess,
} from "../../src/lib/access.ts";
import { ApiError, humanizeApiError, parseErrorBody } from "../../src/lib/errors.ts";
import { visibleProjects } from "../../src/lib/projectsView.ts";
import { checkRefs, completions, refCheckText } from "../../src/lib/references.ts";
import { settingsError } from "../../src/lib/settings.ts";
import { canSee, isGuest, roleChangeQuestion, type WorkspaceMember } from "../../src/lib/workspaces.ts";
import { check } from "./harness.ts";

const project: GrantTarget = { type: "project", id: "p1", name: "storefront", projectId: "p1", projectName: "storefront", serviceId: null, serviceName: null };
const service: GrantTarget = { ...project, type: "service", id: "s1", name: "api", serviceId: "s1", serviceName: "api" };
const deployment: GrantTarget = { ...service, type: "deployment", id: "d1", name: "Fix login" };
const member = (userId: string, role: WorkspaceMember["role"]): WorkspaceMember => ({ userId, email: `${userId}@x.dev`, name: null, role, joinedAt: "2027-01-01T00:00:00Z", you: false });
const access = (userId: string, role: TargetAccess["role"], via: TargetAccess["via"]): TargetAccess => ({ userId, email: `${userId}@x.dev`, name: null, role, via });

await check("targets in words", () => {
  assert.equal(targetText(project), "storefront, the whole project");
  assert.equal(targetText(service), "api in storefront");
  assert.equal(targetText(deployment), "deployment “Fix login” of api in storefront");
  const g: InviteGrant[] = [{ target: service, role: "member" }, { target: project, role: "viewer" }, { target: deployment, role: "viewer" }];
  assert.equal(grantsSummary(g), "api in storefront (member); storefront, the whole project (viewer); and 1 more");
  assert.equal(grantsSummary(g.slice(0, 1)), "api in storefront (member)");
});

await check("a deployment is shared to look at only", () => {
  assert.deepEqual(grantRoles("deployment"), ["viewer"]);
  for (const t of ["project", "service"] as const) assert.deepEqual(grantRoles(t), ["viewer", "member"]);
  for (const t of ["project", "service", "deployment"] as const) for (const r of grantRoles(t)) assert.ok(grantRoleText(t, r).length > 0);
});

await check("where access comes from", () => {
  const a = access("u", "member", [{ from: "workspace", role: "guest", grantId: null }, { from: "project", role: "viewer", grantId: "g1" }, { from: "service", role: "member", grantId: "g2" }]);
  // Being a guest gives nothing here.
  assert.equal(viaText(a.via, "service"), "Shared project: viewer · Shared here: member");
  assert.equal(grantHere(a, "service")?.grantId, "g2");
  assert.equal(grantHere(a, "deployment"), null);
  assert.equal(without(a, "service"), "viewer");
  assert.match(removeQuestion(a, "service").message, /keep the access they have from elsewhere, as a viewer/);
  const only = access("u", "viewer", [{ from: "workspace", role: "guest", grantId: null }, { from: "deployment", role: "viewer", grantId: "g3" }]);
  assert.equal(without(only, "deployment"), "guest");
  assert.match(removeQuestion(only, "deployment").message, /can no longer open this deployment/);
});

await check("removing a service or project says that used values stay", () => {
  const a = access("u", "member", [{ from: "service", role: "member", grantId: "g" }]);
  assert.ok(removeQuestion(a, "service").message.includes(KEPT_VALUES_TEXT));
  assert.ok(!removeQuestion({ ...a, via: [{ from: "deployment", role: "viewer", grantId: "g" }] }, "deployment").message.includes(KEPT_VALUES_TEXT));
  assert.ok(removeGrantQuestion("u@x.dev", { id: "g", target: project, role: "member" }).message.includes(KEPT_VALUES_TEXT));
  assert.ok(!removeGrantQuestion("u@x.dev", { id: "g", target: deployment, role: "viewer" }).message.includes(KEPT_VALUES_TEXT));
});

await check("who can be given access", () => {
  const people = [member("owner", "owner"), member("dev", "member"), member("view", "viewer"), member("guest", "guest"), member("has", "guest")];
  const now = [
    access("owner", "owner", [{ from: "workspace", role: "owner", grantId: null }]),
    access("dev", "member", [{ from: "workspace", role: "member", grantId: null }]),
    access("view", "viewer", [{ from: "workspace", role: "viewer", grantId: null }]),
    access("has", "viewer", [{ from: "service", role: "viewer", grantId: "g" }]),
  ];
  const of = (t: "project" | "service" | "deployment") => candidates(people, now, t).map((c) => [c.member.userId, c.now, c.roles]);
  assert.deepEqual(of("service"), [["view", "viewer", ["member"]], ["guest", null, ["viewer", "member"]]]);
  // A viewer of the workspace already sees every deployment.
  assert.deepEqual(of("deployment"), [["guest", null, ["viewer"]]]);
});

await check("the grants of an invite", () => {
  const one: InviteGrant[] = [{ target: service, role: "viewer" }];
  assert.equal(coveredBy(one, deployment, "viewer"), one[0]);
  assert.equal(coveredBy(one, service, "member"), null);
  assert.equal(coveredBy(one, project, "viewer"), null);
  assert.equal(coveredBy([{ target: project, role: "member" }], service, "member")?.target.id, "p1");
  assert.deepEqual(newGrants(withGrant(one, { target: service, role: "member" })), [{ target: { type: "service", id: "s1" }, role: "member" }]);
  assert.equal(withGrant(one, { target: project, role: "viewer" }).length, 2);
  assert.ok(inviteGrantsProblem("guest", []));
  assert.equal(inviteGrantsProblem("guest", one), null);
  assert.equal(inviteGrantsProblem("viewer", []), null);
  assert.ok(inviteGrantsProblem("guest", Array.from({ length: 21 }, () => one[0])));
});

await check("the role on a service is the higher of its own and the project's", () => {
  assert.equal(roleOnService("guest", "member"), "member");
  assert.equal(roleOnService("member", "viewer"), "member");
  assert.equal(roleOnService("viewer", undefined), "viewer");
  assert.equal(roleOnService(undefined, undefined), undefined);
});

await check("the canvas note never hints at hidden services", () => {
  assert.equal(canvasNote("viewer", ["viewer"]), "You can view this project");
  assert.equal(canvasNote("guest", ["viewer"]), "You can view this service");
  assert.equal(canvasNote("guest", ["viewer", "viewer"]), "You can view these services");
  assert.equal(canvasNote("guest", ["viewer", "member"]), null);
  assert.equal(canvasNote("guest", []), null);
  assert.equal(canvasNote("member", []), null);
});

await check("deployments shared on their own", () => {
  const rows = [{ id: "a", serviceId: "s1" }, { id: "b", serviceId: "s2" }];
  assert.deepEqual(sharedAlone(rows, [{ id: "s1" }]).map((d) => d.id), ["b"]);
});

await check("references of someone with single services", () => {
  const data = { services: [{ id: "s1", name: "api", slug: "api", serviceType: "app", variables: [{ key: "TOKEN", source: "variable" as const }] }, { id: "s2", name: "db", slug: "db", serviceType: "postgres", variables: [{ key: "DATABASE_URL", source: "published" as const }] }], shared: ["SMTP"] };
  assert.equal(writableRefs(data, null), data);
  const own = writableRefs(data, new Set(["s1"]));
  assert.deepEqual(own.services.map((s) => s.slug), ["api"]);
  const ns = completions({ stage: "namespace", namespace: "", partial: "", start: 0 }, own).map((c) => c.label);
  assert.ok(!ns.some((l) => l.includes("shared") || l.includes("db")), ns.join());
  const checks = checkRefs("${{db.DATABASE_URL}} ${{shared.SMTP}} ${{api.TOKEN}}", own);
  assert.deepEqual(checks.map((c) => c.status === "ok"), [false, false, true]);
  assert.match(refCheckText(checks[0], true), /does not exist, or was not shared with you/);
  // What the stored value already holds stays allowed.
  assert.deepEqual(limitedChecks(checks, ["db.DATABASE_URL"]).map((c) => c.label), ["shared.SMTP", "api.TOKEN"]);
});

await check("refusals in words", () => {
  const body = parseErrorBody('{"error":"reference_forbidden","reference":"db.DATABASE_URL"}');
  assert.equal(body.reference, "db.DATABASE_URL");
  const err = new ApiError(403, body.code, undefined, body.field, body.message, body.reference);
  assert.match(humanizeApiError(err), /\$\{\{db\.DATABASE_URL\}\}.*does not exist, or was not shared with you/);
  assert.equal(settingsError(new ApiError(403, "role_forbidden", undefined, "repoUrl"))?.field, "repoUrl");
  assert.equal(settingsError(new ApiError(403, "role_forbidden")), null);
  for (const c of ["target_not_found", "grant_not_found", "grant_limit"]) assert.ok(!accessError(new ApiError(409, c)).includes(c), c);
});

await check("guests", () => {
  assert.ok(isGuest("guest") && !canSee("guest") && canSee("viewer"));
  const q = roleChangeQuestion(member("u", "member"), "guest");
  assert.match(q?.message ?? "", /personal GitHub account they connected to this workspace is disconnected/);
  // A guest's projects have no creation date.
  const rows = [{ id: "a", name: "a", role: "guest" }, { id: "b", name: "b", role: "guest" }].map((p) => ({ ...p, workspaceId: "w" }));
  assert.equal(visibleProjects(rows as never, "", "newest" as never).length, 2);
});

await check("sharing a deployment says that its logs are shared and may print secrets", () => {
  assert.match(DEPLOYMENT_LOGS_TEXT, /shares its logs/);
  assert.match(DEPLOYMENT_LOGS_TEXT, /secret values/);
});
