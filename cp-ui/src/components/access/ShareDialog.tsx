import { useEffect, useState } from "react";
import {
  ADDS_ONLY_TEXT, DEPLOYMENT_LOGS_TEXT, SERVICE_LIMITS, accessError, candidates, grantHere, grantRoleText, grantRoles, removeQuestion, viaText,
  type NewGrant, type TargetAccess, type TargetType,
} from "../../lib/access";
import { createInvite, humanizeApiError, listMembers, listTargetAccess, removeGrant, setGrant } from "../../lib/api";
import { ApiError } from "../../lib/errors";
import { useWorkspaces } from "../../hooks/useWorkspaces";
import { color, fontSize, helpStyle, noticeStyle, weight } from "../../lib/theme";
import { ROLE_LABELS, looksLikeEmail, roleLabel, type CreatedInvite, type Role, type WorkspaceMember } from "../../lib/workspaces";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { Field } from "../ui/Field";
import { Input, Select } from "../ui/Input";
import { Segmented } from "../ui/Segmented";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { ErrorState } from "../ui/states";
import { useToast } from "../ui/toast";
import { AccessList, AccessRow } from "./AccessList";
import { InviteLink } from "./InviteLink";
import { RoleMenu } from "./RoleMenu";

export interface ShareTarget {
  type: TargetType;
  id: string;
  // The project's or service's name, or the deployment's title.
  name: string;
  // Where it is: "storefront", or "api in storefront" for a deployment.
  place?: string;
}

const heading: React.CSSProperties = { margin: "0 0 10px", fontSize: fontSize.base, fontWeight: weight.semibold };

// ShareDialog shares one project, service or deployment: who reaches it and
// from where, a grant for a member, or an invite for someone new with just
// this. For admins and owners.
export function ShareDialog({ workspaceId, target, onClose }: { workspaceId: string; target: ShareTarget; onClose: () => void }) {
  const toast = useToast();
  const workspace = useWorkspaces().list?.find((w) => w.id === workspaceId);
  const [access, setAccess] = useState<TargetAccess[] | null>(null);
  const [members, setMembers] = useState<WorkspaceMember[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [mode, setMode] = useState<"member" | "new">("member");
  const [userId, setUserId] = useState("");
  const [email, setEmail] = useState("");
  const [emailError, setEmailError] = useState<string | null>(null);
  const [role, setRole] = useState<Role>("viewer");
  const [created, setCreated] = useState<CreatedInvite | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The person a change is about; "new" for the form.
  const [busyId, setBusyId] = useState<string | null>(null);
  const [asked, setAsked] = useState<TargetAccess | null>(null);
  const reload = () => setAttempt((n) => n + 1);
  const { type, id } = target;

  useEffect(() => {
    let live = true;
    Promise.all([listTargetAccess(type, id), listMembers(workspaceId)]).then(
      ([a, m]) => {
        if (!live) return;
        setAccess(a);
        setMembers(m);
        setLoadError(null);
      },
      (err) => live && setLoadError(humanizeApiError(err)),
    );
    return () => {
      live = false;
    };
  }, [type, id, workspaceId, attempt]);

  const open = candidates(members, access ?? [], type);
  const chosen = open.find((c) => c.member.userId === userId);
  const roles = mode === "member" && chosen ? chosen.roles : grantRoles(type);
  const given = roles.includes(role) ? role : roles[0];
  const grant = (r: Role): NewGrant => ({ target: { type, id }, role: r });

  async function run(busy: string, what: () => Promise<string>) {
    if (busyId !== null) return;
    setBusyId(busy);
    setError(null);
    try {
      toast({ tone: "success", title: await what() });
    } catch (err) {
      if (err instanceof ApiError && err.field === "email") setEmailError("This is not an email address Infra Pilot can use.");
      else setError(accessError(err));
    } finally {
      setBusyId(null);
      reload();
    }
  }

  const give = () => chosen && run("new", async () => {
    await setGrant(workspaceId, chosen.member.userId, grant(given));
    setUserId("");
    return `Shared with ${chosen.member.email}`;
  });

  function invite() {
    if (!looksLikeEmail(email)) {
      setEmailError("Enter the person's email address.");
      return;
    }
    setEmailError(null);
    void run("new", async () => {
      const made = await createInvite(workspaceId, email.trim(), "guest", [grant(given)]);
      setCreated(made);
      setEmail("");
      return `Invite link for ${made.email} created`;
    });
  }

  const roleField = (
    <div style={{ flex: "0 1 130px", minWidth: 110 }}>
      <Field id="share-role" label="Role">
        <Select data-testid="share-role" value={given} disabled={busyId !== null || roles.length === 1} aria-describedby="share-role-text" onChange={(e) => setRole(e.target.value as Role)}>
          {roles.map((r) => <option key={r} value={r}>{ROLE_LABELS[r]}</option>)}
        </Select>
      </Field>
    </div>
  );
  const submitStyle = { height: 36, marginTop: 26 } as const;

  return (
    <>
      <Dialog open onClose={() => busyId === null && onClose()} title={type === "deployment" ? "Share this deployment" : `Share ${target.name}`} width={640} testId={`share-${type}`} footer={<Button onClick={onClose} disabled={busyId !== null}>Done</Button>}>
        <p style={{ margin: "0 0 16px", color: color.textMuted, overflowWrap: "anywhere" }}>
          {type === "project" ? "The whole project, with every service in it." : type === "service" ? `One service${target.place ? ` of ${target.place}` : ""}, with its deployments and logs.` : `${target.name}${target.place ? `, ${target.place}` : ""}. Only its status, details and logs.`}
        </p>
        {type === "deployment" && <p role="note" data-testid="share-deployment-logs-note" style={{ ...noticeStyle("warning"), margin: "0 0 16px" }}>{DEPLOYMENT_LOGS_TEXT}</p>}
        {!access ? (
          loadError ? <ErrorState headingLevel="h3" title="Could not load who has access" message={loadError} onRetry={reload} /> : <SkeletonGroup label="Loading who has access…"><div style={{ display: "grid", gap: 8 }}><Skeleton height={64} /><Skeleton height={120} /></div></SkeletonGroup>
        ) : (
          <div style={{ display: "grid", gap: 20 }}>
            {(error ?? loadError) && <div role="alert" style={{ ...noticeStyle("error"), overflowWrap: "anywhere" }}>{error ?? loadError}</div>}
            <section aria-label="Give access">
              <div style={{ marginBottom: 12 }}>
                <Segmented label="Who to share with" value={mode} testIdPrefix="share-with-" onChange={(m) => {
                  setMode(m);
                  setError(null);
                  setEmailError(null);
                }} items={[{ id: "member", label: "Someone in the workspace" }, { id: "new", label: "Invite someone new" }]} />
              </div>
              {mode === "new" && created ? (
                <InviteLink invite={created} onDone={() => setCreated(null)} />
              ) : mode === "member" && open.length === 0 ? (
                <p data-testid="share-nobody" style={{ margin: 0, color: color.textMuted }}>Everyone in {workspace?.name ?? "the workspace"} who could be given access here has it already. Use Invite someone new for a person outside it.</p>
              ) : (
                <>
                  <div style={{ display: "flex", flexWrap: "wrap", alignItems: "flex-start", gap: 12 }}>
                    <div style={{ flex: "1 1 240px", minWidth: 0 }}>
                      {mode === "member" ? (
                        <Field id="share-member" label="Member">
                          <Select data-testid="share-member" value={chosen ? userId : ""} disabled={busyId !== null} onChange={(e) => setUserId(e.target.value)}>
                            <option value="">Choose a person</option>
                            {open.map(({ member: m, now }) => <option key={m.userId} value={m.userId}>{m.email} ({now ? `${roleLabel(now).toLowerCase()} here now` : "no access here"})</option>)}
                          </Select>
                        </Field>
                      ) : (
                        <Field id="share-email" label="Email" error={emailError}>
                          <Input type="email" autoComplete="off" placeholder="jane@example.com" value={email} disabled={busyId !== null} onChange={(e) => {
                            setEmail(e.target.value);
                            setEmailError(null);
                          }} onEnter={invite} />
                        </Field>
                      )}
                    </div>
                    {roleField}
                    {mode === "member"
                      ? <Button variant="primary" data-testid="share-give" loading={busyId === "new"} disabled={!chosen || (busyId !== null && busyId !== "new")} onClick={() => void give()} style={submitStyle}>Give access</Button>
                      : <Button variant="primary" data-testid="share-invite" loading={busyId === "new"} disabled={busyId !== null && busyId !== "new"} onClick={invite} style={submitStyle}>Create invite link</Button>}
                  </div>
                  <div style={helpStyle}>
                    <span id="share-role-text">{roleLabel(given)}: {grantRoleText(type, given)}</span>
                    {mode === "new" && ` They join ${workspace?.name ?? "the workspace"} as a guest and can open only this ${type}. The link works once, for 7 days, and only for this email address. Infra Pilot sends no email.`}
                  </div>
                </>
              )}
            </section>

            {type === "service" && (
              <section aria-labelledby="share-limits" data-testid="share-limits" style={{ ...noticeStyle("warning") }}>
                <h3 id="share-limits" style={{ margin: 0, fontSize: fontSize.md, fontWeight: weight.semibold }}>What sharing one service does not hide</h3>
                <ul style={{ margin: "6px 0 0", paddingLeft: 18 }}>{SERVICE_LIMITS.map((t) => <li key={t}>{t}</li>)}</ul>
              </section>
            )}

            <section aria-labelledby="share-who">
              <h3 id="share-who" style={heading}>Who has access <span style={{ fontWeight: weight.regular, color: color.textSubtle }}>{access.length}</span></h3>
              <AccessList label="Who has access">
                {access.map((a, n) => {
                  const here = grantHere(a, type);
                  return (
                    <AccessRow key={a.userId} first={n === 0} testId="share-person">
                      <div style={{ flex: "1 1 240px", minWidth: 0 }}>
                        <div title={a.email} style={{ fontWeight: weight.medium, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{a.email}</div>
                        <div style={{ fontSize: fontSize.sm, color: color.textSubtle, overflowWrap: "anywhere" }}>{[a.name, viaText(a.via, type)].filter(Boolean).join(" · ")}</div>
                      </div>
                      {here ? (
                        <>
                          <RoleMenu of={a.email} type={type} role={here.role} busy={busyId === a.userId} disabled={busyId !== null} onChange={(r) => void run(a.userId, async () => {
                            await setGrant(workspaceId, a.userId, grant(r));
                            return `${a.email} now has the role ${roleLabel(r).toLowerCase()} here`;
                          })} />
                          <Button size="sm" variant="ghost" data-testid="share-remove" disabled={busyId !== null} aria-label={`Stop sharing with ${a.email}`} onClick={() => setAsked(a)}>Remove</Button>
                        </>
                      ) : (
                        <span style={{ padding: "0 10px", fontSize: fontSize.md, color: color.textMuted }}>{roleLabel(a.role)}</span>
                      )}
                    </AccessRow>
                  );
                })}
              </AccessList>
              <p style={{ ...helpStyle, marginBottom: 0 }}>{ADDS_ONLY_TEXT} Workspace roles are changed in Workspace settings.</p>
            </section>
          </div>
        )}
      </Dialog>
      <ConfirmDialog
        open={asked !== null}
        {...(asked ? removeQuestion(asked, type) : { title: "", message: "" })}
        confirmLabel="Stop sharing"
        onCancel={() => setAsked(null)}
        onConfirm={() => {
          const a = asked;
          const here = a && grantHere(a, type);
          setAsked(null);
          if (a && here) void run(a.userId, async () => {
            await removeGrant(workspaceId, a.userId, here.grantId!);
            return `No longer shared with ${a.email}`;
          });
        }}
      />
    </>
  );
}
