// Plan 5 Task 7: the pure helpers of the GitHub screens and the sentences of
// every error code the GitHub routes can answer.
import assert from "node:assert/strict";
import { buildLostAccess, KNOWN_CODE_TAGS } from "../../src/lib/deployLogs.ts";
import { deploymentHeading } from "../../src/lib/deploymentLabel.ts";
import { failedOutcome } from "../../src/lib/detect.ts";
import { ApiError, codeMessage, humanizeApiError } from "../../src/lib/errors.ts";
import {
  accountTypeLabel, branchChoices, callbackView, commitByline, connectLines, findRepo, findRepoById, githubCreateError, githubLinkUrl, githubRepoName, lastPushText,
  matchingInstallation, passwordAsk, PASSWORD_ASK_TEXT, SIGNIN_ONLY_TEXT, signInSwitch, readCallbackParams, readPending, readReconnect, reconnectValue, relativePushed, safeReturnPath, shortSha, sourceCardState, unlinkedNotice,
  type GitHubInstallation, type ServiceGithub,
} from "../../src/lib/github.ts";
import { formFromService, rebaseForm, settingsDiff, type ServiceJSON } from "../../src/lib/settings.ts";
import { check } from "./harness.ts";

const SHA = "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6A1B2";
const inst = (o: Partial<GitHubInstallation> = {}): GitHubInstallation => ({
  installationId: 77, accountLogin: "acme", accountType: "Organization", suspended: false, linkedByLogin: "octocat",
  manageUrl: "https://github.com/organizations/acme/settings/installations/77", ...o,
});
const gh = (o: Partial<ServiceGithub> = {}): ServiceGithub => ({ installationId: 77, repoId: 5, fullName: "acme/api", accountLogin: "acme", connected: true, ...o });

await check("shortSha follows deploymentHeading: 7 lower-case hex digits", () => {
  assert.equal(shortSha(SHA), "a1b2c3d");
  assert.equal(deploymentHeading({ commitSha: "HEAD", builtCommitSha: SHA }, "app", null), shortSha(SHA));
  for (const bad of ["main", "", "abc", "g1b2c3d4", null, undefined]) assert.equal(shortSha(bad), "");
});

await check("safeReturnPath accepts same-origin paths only", () => {
  assert.equal(safeReturnPath("/projects/x"), "/projects/x");
  assert.equal(safeReturnPath("/projects/x?a=1#b"), "/projects/x?a=1#b");
  for (const bad of [
    "//evil.com", "https://evil.com", "/\\evil.com", "\\/evil.com", "/.//evil.com", "/a/..//evil.com", "/\t/evil.com", "/\n/evil.com", " /projects", "javascript:alert(1)",
    "projects/x", "", null, undefined, "/github/callback", "/github/callback?code=x", "/GitHub/callback/", "/login", "/signup", "/x/../github/callback",
  ]) assert.equal(safeReturnPath(bad), "/projects", String(bad));
});

await check("the account to connect again is a positive integer of the same user", () => {
  const raw = reconnectValue(77, "a@x.dev");
  assert.equal(readReconnect(raw, "a@x.dev"), 77);
  assert.equal(readReconnect(raw, "b@x.dev"), null);
  assert.equal(readReconnect(raw, ""), null);
  for (const bad of [0, -1, 1.5, NaN, 2 ** 53, null, undefined]) assert.equal(reconnectValue(bad, "a@x.dev"), null, String(bad));
  for (const bad of [null, "", "77", "null", "{", "[]", '{"id":77}', '{"id":"77","user":"a@x.dev"}', '{"id":-7,"user":"a@x.dev"}', '{"id":1e99,"user":"a@x.dev"}'])
    assert.equal(readReconnect(bad, "a@x.dev"), null, String(bad));
});

await check("connectLines names the accounts that can be connected again", () => {
  const r = {
    configured: true as const, workspaceId: "ws_1", canManage: true, installUrl: "", authorizeUrl: "", signInLogin: null, installations: [], linked: [],
    skipped: [{ installationId: 77, accountLogin: "acme", reason: "disconnected" }, { installationId: 78, accountLogin: "globex", reason: "linked_elsewhere" }, { installationId: 0, accountLogin: "bad", reason: "disconnected" }],
  };
  assert.deepEqual(connectLines(r).again.map((a) => a.installationId), [77]);
  assert.match(connectLines(r).skipped[0], /^@acme was disconnected here\. Connect it again/);
});

await check("only access_denied is a cancellation", () => {
  assert.equal(callbackView(readCallbackParams("?error=access_denied&state=s")), "denied");
  for (const e of ["application_suspended", "redirect_uri_mismatch", "<b>"]) assert.equal(callbackView(readCallbackParams(`?error=${encodeURIComponent(e)}&code=c&state=s`)), "failed");
});

await check("findRepo reads on to the exact name", async () => {
  const repo = (id: number, fullName: string) => ({ id, fullName, private: false, defaultBranch: "main", pushedAt: null, archived: false, empty: false });
  const near = Array.from({ length: 100 }, (_, i) => repo(i + 1, `acme/api-${i}`));
  const asked: number[] = [];
  const pages = (last: number, truncated: boolean, hit?: number) => (q: string, page: number) => {
    assert.equal(q, "acme/api");
    asked.push(page);
    return Promise.resolve({ repos: page === hit ? [...near, repo(999, "Acme/API")] : near, hasNext: page < last, truncated });
  };
  const found = await findRepo("acme/api", pages(3, true, 2));
  assert.equal(typeof found === "string" ? found : found.id, 999);
  assert.deepEqual(asked, [1, 2]);
  assert.equal(await findRepo("acme/api", pages(2, false)), "none");
  assert.equal(await findRepo("acme/api", pages(2, true)), "cut");
  asked.length = 0;
  assert.equal(await findRepo("acme/api", pages(Infinity, false)), "cut");
  assert.equal(asked.length, 10);
});

await check("relativePushed", () => {
  const now = Date.parse("2027-01-02T12:00:00Z");
  const at = (ms: number) => new Date(now - ms).toISOString();
  assert.equal(relativePushed(at(10_000), now), "pushed just now");
  assert.equal(relativePushed(at(3 * 3_600_000), now), "pushed 3 hours ago");
  assert.equal(relativePushed(at(-60_000), now), "pushed just now");
  assert.equal(relativePushed(null, now), "");
  assert.equal(relativePushed("nonsense", now), "");
});

await check("findRepoById: the id decides, by name first, then the whole lists", async () => {
  const account = (installationId: number, suspended = false) => ({ installationId, accountLogin: `a${installationId}`, accountType: "User", suspended, linkedByLogin: "o", manageUrl: "" });
  const repo = (id: number, fullName: string) => ({ id, fullName, private: true, defaultBranch: "main", pushedAt: null, archived: false, empty: false });
  const asked: string[] = [];
  const has = (repos: Record<number, ReturnType<typeof repo>[]>, hasNext = false) => async (i: number, q: string, page: number) => {
    asked.push(`${i}:${q}:${page}`);
    if (!repos[i]) throw new Error("github_access_revoked");
    return { repos: repos[i].filter((r) => r.fullName.includes(q)), hasNext, truncated: false };
  };
  const accounts = [account(1), account(2, true), account(3)];
  // Account renamed or repository transferred: the name finds it. An account
  // that fails is passed over, a suspended one is not asked.
  assert.equal((await findRepoById(7, "old/api", accounts, has({ 3: [repo(8, "x/api"), repo(7, "new/api")] })))?.fullName, "new/api");
  assert.deepEqual(asked, ["1:api:1", "3:api:1"]);
  // Renamed too: only the whole list has it.
  assert.equal((await findRepoById(7, "old/api", accounts, has({ 1: [], 3: [repo(7, "new/web")] })))?.account.installationId, 3);
  // The same name with another id is another repository.
  assert.equal(await findRepoById(7, "old/api", accounts, has({ 1: [repo(9, "old/api")], 3: [] })), null);
  asked.length = 0;
  assert.equal(await findRepoById(7, "old/api", accounts, has({ 1: [], 3: [] }, true)), null);
  assert.equal(asked.length, 12);
});

await check("buildLostAccess: only Infra Pilot's own error line counts", () => {
  const line = (source: "build" | "stdout", message: string) => ({ deploymentId: "d", source, message, timestamp: "2027-01-01T00:00:00Z" });
  const revoked = "[error] Infra Pilot can no longer read this repository on GitHub. Reconnect it in Settings > Source. [github_access_revoked]";
  assert.equal(buildLostAccess([line("build", "[info] Attempt 1"), line("build", revoked)]), true);
  assert.equal(buildLostAccess([line("stdout", revoked)]), false);
  assert.equal(buildLostAccess([line("build", "[error] The build failed. [build_failed]")]), false);
  assert.equal(buildLostAccess([]), false);
});

await check("lastPushText: every outcome, and the deployment's own state when it is known", () => {
  const lp = (outcome: string, deploymentId: string | null = null) => ({ sha: SHA, outcome, deploymentId, at: "2027-01-01T00:00:00Z" });
  assert.equal(lastPushText(null), "");
  assert.equal(lastPushText(lp("queued", "d1")), "Last push a1b2c3d: a deployment was started.");
  const st = (status: string, warnings: string[] = []) => lastPushText(lp("queued", "d1"), { status, warnings });
  assert.equal(st("queued"), "Last push a1b2c3d: deployment queued.");
  assert.equal(st("building"), "Last push a1b2c3d: deploying.");
  assert.equal(st("deploying"), "Last push a1b2c3d: deploying.");
  assert.equal(st("deployed"), "Last push a1b2c3d: deployed.");
  assert.equal(st("failed"), "Last push a1b2c3d: the deployment failed.");
  assert.equal(st("failed", ["Superseded by a newer push (b1b2c3d)."]), "Last push a1b2c3d: not deployed, a newer deployment replaced it.");
  assert.equal(st("failed", ["Not deployed: the service's repository, branch or auto-deploy setting changed after this push."]), "Last push a1b2c3d: not deployed, the service's repository, branch or auto-deploy setting changed after it.");
  assert.equal(lastPushText(lp("skipped_ci")), "Last push a1b2c3d: not deployed, its commit message asks to skip it (for example [skip ci]).");
  assert.equal(lastPushText(lp("duplicate_commit")), "Last push a1b2c3d: not deployed again, this commit already had a deployment from an earlier push. Select Deploy to deploy it.");
  assert.equal(lastPushText(lp("rate_limited")), "Last push a1b2c3d: not deployed, too many pushes in 10 minutes. Select Deploy to deploy it.");
  assert.equal(lastPushText(lp("auto_deploy_off")), "Last push a1b2c3d: not deployed, auto-deploy was off.");
  assert.equal(lastPushText(lp("something_new")), "Last push a1b2c3d: not deployed.");
});

await check("readCallbackParams and callbackView: a code is posted only with its state", () => {
  const view = (q: string) => callbackView(readCallbackParams(q));
  assert.deepEqual(readCallbackParams("?code=c&state=s&installation_id=77&setup_action=install"), { code: "c", state: "s", installationId: 77, setupAction: "install", error: "" });
  assert.equal(view("?code=c&state=s"), "connect");
  assert.equal(view("?code=c&state=s&installation_id=77&setup_action=install"), "connect");
  assert.equal(view("?code=c&installation_id=77&setup_action=install"), "finish");
  assert.equal(view("?code=c&installation_id=77&setup_action=update"), "finish");
  assert.equal(view("?installation_id=77&state=s"), "finish");
  assert.equal(view(""), "finish");
  assert.equal(view("?setup_action=request&state=s"), "request");
  assert.equal(view("?setup_action=request&code=c&state=s"), "request");
  assert.equal(view("?error=access_denied&state=s"), "denied");
  for (const bad of ["0", "-1", "1.5", "1e3", "x", "99999999999999999999", "077"]) assert.equal(readCallbackParams(`?installation_id=${bad}`).installationId, null, bad);
});

await check("githubLinkUrl: only https://github.com is opened", () => {
  assert.equal(githubLinkUrl("https://github.com/apps/x/installations/new?state=s"), "https://github.com/apps/x/installations/new?state=s");
  for (const bad of ["http://github.com/x", "https://github.com.evil.com/", "https://evil.com", "javascript:alert(1)", "//github.com", "https://u@github.com/", "", undefined]) assert.equal(githubLinkUrl(bad), null, String(bad));
});

await check("connectLines: linked, one sentence per skip reason, and nothing found", () => {
  const base = { configured: true as const, workspaceId: "ws_1", canManage: true, installUrl: "", authorizeUrl: "", signInLogin: null, installations: [inst(), inst({ installationId: 78, accountLogin: "octocat", accountType: "User" })] };
  const skip = (reason: string) => ({ installationId: 9, accountLogin: "x", reason });
  assert.deepEqual(connectLines({ ...base, linked: [77, 78], skipped: [] }), { connected: "Connected @acme, @octocat.", accounts: "@acme, @octocat", skipped: [], again: [], nothing: false });
  const r = connectLines({ ...base, linked: [77], skipped: ["linked_elsewhere", "disconnected", "not_account_owner", "unsupported_account", "new_reason"].map(skip) });
  assert.equal(r.connected, "Connected @acme.");
  assert.deepEqual(r.skipped, [
    "@x is connected to another workspace, which may be one of yours. Disconnect it there first.",
    "@x was disconnected here. Connect it again to use its repositories.",
    "@x is not your account. Only its owner can connect it.",
    "@x is a type of GitHub account Infra Pilot cannot use.",
    "@x could not be connected.",
  ]);
  const none = connectLines({ ...base, linked: [], skipped: [] });
  assert.equal(none.nothing, true);
  assert.equal(none.connected, null);
  assert.equal(connectLines({ ...base, linked: [], skipped: [skip("disconnected")] }).nothing, false);
});

await check("githubRepoName and matchingInstallation read the owner of a github.com URL", () => {
  for (const u of ["https://github.com/Acme/Api", "https://github.com/Acme/Api.git", "https://github.com/Acme/Api/", "https://GitHub.com/Acme/Api", "https://t:***@github.com/Acme/Api"]) assert.equal(githubRepoName(u), "Acme/Api", u);
  for (const u of ["https://gitlab.com/a/b", "https://github.com/a", "https://github.com/a/b/c", "http://github.com/a/b", "https://github.com.evil.com/a/b", "https://github.com/a/..", "nope", "", null]) assert.equal(githubRepoName(u), null, String(u));
  assert.equal(matchingInstallation("https://github.com/ACME/api", [inst()])?.installationId, 77);
  assert.equal(matchingInstallation("https://github.com/other/api", [inst()]), null);
  assert.equal(matchingInstallation("https://gitlab.com/acme/api", [inst()]), null);
});

await check("sourceCardState", () => {
  const svc = (o: object) => ({ serviceType: "app", repoUrl: "https://github.com/acme/api", github: null, ...o });
  assert.equal(sourceCardState(svc({ github: gh() }), [inst()]), "linked");
  assert.equal(sourceCardState(svc({ github: gh({ connected: false }) }), [inst({ suspended: true })]), "suspended");
  assert.equal(sourceCardState(svc({ github: gh({ connected: false, installationId: null, accountLogin: null }) }), [inst()]), "lost");
  assert.equal(sourceCardState(svc({}), [inst()]), "linkable");
  assert.equal(sourceCardState(svc({}), []), "connect");
  assert.equal(sourceCardState(svc({}), [inst({ accountLogin: "other" })]), "connect");
  assert.equal(sourceCardState(svc({ repoUrl: null }), [inst()]), "choose");
  assert.equal(sourceCardState(svc({ repoUrl: null }), []), "connect");
  assert.equal(sourceCardState(svc({ repoUrl: "https://gitlab.com/a/b" }), [inst()]), "none");
});

await check("branchChoices: default first, kept choice, filter, no duplicate", () => {
  const all = ["a", "feature/x", "main"];
  assert.deepEqual(branchChoices(all, "main", "", ""), ["main", "a", "feature/x"]);
  assert.deepEqual(branchChoices(all, "trunk", "", ""), ["trunk", "a", "feature/x", "main"]);
  assert.deepEqual(branchChoices(all, null, "FEAT", ""), ["feature/x"]);
  assert.deepEqual(branchChoices(all, "main", "feat", "a"), ["a", "feature/x"]);
  assert.deepEqual(branchChoices([...all, "a"], null, "", ""), all);
});

await check("commitByline: who started the deployment", () => {
  assert.equal(commitByline({ trigger: "push", commitAuthor: "octocat" }), "Push by octocat");
  assert.equal(commitByline({ trigger: "push", commitAuthor: null }), "Push");
  assert.equal(commitByline({ trigger: "manual", commitAuthor: null }), "Manual");
  assert.equal(commitByline({}), "");
  assert.equal(accountTypeLabel("User"), "Personal");
  assert.equal(accountTypeLabel("Organization"), "Organization");
});

await check("unlinkedNotice: only when a save of the URL dropped the link", () => {
  const before = { github: gh(), autoDeploy: true };
  const text = "Saved. The new repository is not connected through GitHub, so auto-deploy is off. Changes apply to the next deployment.";
  assert.equal(unlinkedNotice(before, { github: null }, { repoUrl: "https://github.com/a/b" }), text);
  assert.equal(unlinkedNotice({ ...before, autoDeploy: false }, { github: null }, { repoUrl: "x" }), "Saved. The new repository is not connected through GitHub. Changes apply to the next deployment.");
  assert.equal(unlinkedNotice(before, { github: gh() }, { repoUrl: "x" }), null);
  assert.equal(unlinkedNotice(before, { github: null }, {}), null);
  assert.equal(unlinkedNotice({ github: null, autoDeploy: false }, { github: null }, { repoUrl: "x" }), null);
});

await check("rebaseForm takes the server's new values and keeps the user's edits", () => {
  const svc: ServiceJSON = {
    id: "s", projectId: "p", name: "n", serviceType: "app", repoUrl: null, branch: "main",
    settings: { rootDirectory: null, builder: null, dockerfilePath: null, buildCommand: null, startCommand: null, preDeployCommand: null, healthcheckPath: null, healthcheckTimeout: null, restartPolicy: "on_failure", restartMaxRetries: 10, targetPort: null },
  };
  const before = formFromService(svc);
  const next = formFromService({ ...svc, repoUrl: "https://github.com/acme/api", branch: "dev" });
  const form = rebaseForm({ ...before, startCommand: "npm start" }, before, next);
  assert.equal(form.repoUrl, "https://github.com/acme/api");
  assert.equal(form.branch, "dev");
  assert.deepEqual(settingsDiff(next, form), { startCommand: "npm start" });
});

await check("every GitHub error code has its own sentence", () => {
  const codes = [
    "github_not_configured", "github_state_invalid", "github_code_invalid", "github_email_unverified", "github_installation_forbidden",
    "github_installation_linked", "github_installation_not_found", "github_repo_not_found", "github_access_revoked", "github_unavailable",
  ];
  const texts = codes.map((c) => codeMessage(c));
  for (const [i, t] of texts.entries()) assert.ok(t && /^[A-Z].*\.$/.test(t) && !t.includes("_"), codes[i]);
  assert.equal(new Set(texts).size, codes.length);
  assert.equal(codeMessage("github_state_invalid"), "This GitHub link expired. Try connecting again.");
  assert.equal(codeMessage("github_installation_linked"), "This GitHub account is already connected to another workspace, which may be one of yours. Disconnect it there first.");
  assert.equal(humanizeApiError(new ApiError(503, "github_unavailable")), "GitHub is not answering right now. Try again in a minute.");
  assert.equal(humanizeApiError(new ApiError(503, "github_unavailable", 30)), "GitHub is not answering right now. Try again in a minute.");
  assert.equal(humanizeApiError(new ApiError(503, "github_unavailable", 1500)), "GitHub is not answering right now. Try again in about 25 minutes.");
  assert.equal(codeMessage("repo_unreachable"), "Repository not found, or it is private. Check the URL and branch; a private repository must be connected through GitHub.");
  for (const c of ["github_access_revoked", "github_unavailable"]) {
    assert.ok(KNOWN_CODE_TAGS.has(c), c);
    assert.deepEqual(failedOutcome(c), { kind: "failed", code: c, title: codeMessage(c), hints: [] });
  }
});

await check("githubCreateError: the branch answer carries no message", () => {
  assert.equal(githubCreateError(new ApiError(400, "invalid_request", undefined, "branch")), "This branch no longer exists in the repository. Choose another one.");
  assert.equal(githubCreateError(new ApiError(400, "invalid_settings", undefined, "branch", "branch does not exist in this repository")), "This branch no longer exists in the repository. Choose another one.");
  assert.equal(githubCreateError(new ApiError(400, "invalid_request")), null);
  assert.equal(githubCreateError(new ApiError(404, "github_repo_not_found")), null);
});

await check("readPending: a sign-in is finished only by the tab that began it, within 10 minutes", () => {
  const p = { kind: "signin", state: "s", verifier: "v", at: 1000 };
  const read = (o: object, now = 2000) => readPending(JSON.stringify({ ...p, ...o }), now);
  assert.deepEqual(read({}), p);
  assert.equal(read({ kind: "link" })?.kind, "link");
  for (const bad of [{ kind: "connect" }, { state: "" }, { verifier: "" }, { verifier: 1 }, { at: "x" }, { at: 3000 }]) assert.equal(read(bad), null);
  assert.equal(read({}, 1000 + 10 * 60_000 + 1), null);
  for (const raw of [null, "", "x", "null", "[]", "1"]) assert.equal(readPending(raw, 2000), null);
});

await check("every sign-in error code has its own sentence", () => {
  for (const c of ["github_email_missing", "github_email_in_use", "github_signin_taken", "github_signin_only", "password_required", "password_wrong"]) assert.ok(codeMessage(c), c);
});

await check("the GitHub sign-in switch asks for the password once, before any request, and an account made with GitHub keeps it on", () => {
  assert.equal(signInSwitch(true), "ask");
  assert.equal(signInSwitch(false), "only");
  assert.ok(/only way/.test(SIGNIN_ONLY_TEXT) && /only way/.test(codeMessage("github_signin_only") ?? ""));
  assert.notEqual(PASSWORD_ASK_TEXT.ask, PASSWORD_ASK_TEXT.off);
});

await check("a password the server still asks for, or refuses, shows the password form", () => {
  assert.equal(passwordAsk(new ApiError(403, "password_required")), "ask");
  assert.equal(passwordAsk(new ApiError(403, "password_wrong")), "wrong");
  for (const e of [new ApiError(403, "role_forbidden"), new ApiError(400, "password_required"), new ApiError(429, "too_many_requests"), new Error("x"), null]) assert.equal(passwordAsk(e), null);
  for (const t of Object.values(PASSWORD_ASK_TEXT)) assert.ok(/password/i.test(t));
});
