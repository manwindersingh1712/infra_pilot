import { useEffect, useState } from "react";
import { accessError, grantText, grantsSummary, inviteGrantsProblem, newGrants, sameTarget, withGrant, type InviteGrant } from "../../lib/access";
import { createInvite, humanizeApiError, listInvites, revokeInvite } from "../../lib/api";
import { ApiError } from "../../lib/errors";
import { color, fontSize, noticeStyle, radius, weight } from "../../lib/theme";
import { ROLES, ROLE_LABELS, ROLE_TEXTS, expiresText, isGuest, looksLikeEmail, roleLabel, type CreatedInvite, type Role, type Workspace, type WorkspaceInvite } from "../../lib/workspaces";
import { AccessList, AccessRow } from "../access/AccessList";
import { InviteLink } from "../access/InviteLink";
import { TargetPicker } from "../access/TargetPicker";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { Field } from "../ui/Field";
import { Input, Select } from "../ui/Input";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { EmptyState, ErrorState } from "../ui/states";
import { useToast } from "../ui/toast";

const INVITE_ROLES = ROLES.filter((r) => r !== "owner");

// Invites makes invite links and lists the open ones. A link is in the answer
// that made it and nowhere else: this page forgets it when it is left.
export function Invites({ workspace, changes }: { workspace: Workspace; changes: number }) {
  const toast = useToast();
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("member");
  // What a guest will be able to open.
  const [grants, setGrants] = useState<InviteGrant[]>([]);
  const [grantsError, setGrantsError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [emailError, setEmailError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [created, setCreated] = useState<CreatedInvite | null>(null);
  const [invites, setInvites] = useState<WorkspaceInvite[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [asked, setAsked] = useState<WorkspaceInvite | null>(null);
  const [revoking, setRevoking] = useState<string | null>(null);
  const [now, setNow] = useState(Date.now);
  const reload = () => setAttempt((n) => n + 1);

  useEffect(() => {
    let live = true;
    listInvites(workspace.id).then(
      (list) => {
        if (!live) return;
        setInvites(list);
        setNow(Date.now());
        setLoadError(null);
      },
      (err) => live && setLoadError(humanizeApiError(err)),
    );
    return () => {
      live = false;
    };
  }, [workspace.id, changes, attempt]);

  async function create() {
    if (busy) return;
    if (!looksLikeEmail(email)) {
      setEmailError("Enter the person's email address.");
      return;
    }
    const missing = isGuest(role) ? inviteGrantsProblem(role, grants) : null;
    if (missing) {
      setGrantsError(missing);
      return;
    }
    setBusy(true);
    setError(null);
    setEmailError(null);
    try {
      setCreated(await createInvite(workspace.id, email.trim(), role, isGuest(role) ? newGrants(grants) : []));
      setEmail("");
      setGrants([]);
      reload();
    } catch (err) {
      if (err instanceof ApiError && err.field === "email") setEmailError("This is not an email address Infra Pilot can use.");
      else setError(accessError(err));
    } finally {
      setBusy(false);
    }
  }

  async function revoke(i: WorkspaceInvite) {
    setAsked(null);
    setRevoking(i.id);
    setError(null);
    try {
      await revokeInvite(workspace.id, i.id);
      toast({ tone: "success", title: `Invite for ${i.email} revoked` });
      if (created?.id === i.id) setCreated(null);
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setRevoking(null);
      reload();
    }
  }

  return (
    <>
      <Card>
        <div style={{ display: "flex", flexWrap: "wrap", gap: 12 }}>
          <div style={{ flex: "2 1 240px", minWidth: 0 }}>
            <Field id="invite-email" label="Email" error={emailError}>
              <Input type="email" autoComplete="off" placeholder="jane@example.com" value={email} disabled={busy} onChange={(e) => {
                setEmail(e.target.value);
                setEmailError(null);
              }} onEnter={() => void create()} />
            </Field>
          </div>
          <div style={{ flex: "1 1 140px" }}>
            <Field id="invite-role" label="Role">
              <Select value={role} disabled={busy} aria-describedby="invite-role-text" onChange={(e) => {
                setRole(e.target.value as Role);
                setGrantsError(null);
              }}>
                {INVITE_ROLES.map((r) => <option key={r} value={r}>{ROLE_LABELS[r]}</option>)}
              </Select>
            </Field>
          </div>
          <Button variant="primary" data-testid="invite-create" loading={busy} onClick={() => void create()} style={{ height: 36, marginTop: 26 }}>{busy ? "Creating…" : "Create invite link"}</Button>
        </div>
        <div style={{ marginTop: 8, fontSize: fontSize.sm, color: color.textMuted }}><span id="invite-role-text">{roleLabel(role)}: {ROLE_TEXTS[role]}</span> Only someone signed in with this email address can use the link. It works once, for 7 days.</div>
        {isGuest(role) && (
          <section aria-labelledby="invite-grants" data-testid="invite-grants" style={{ marginTop: 14, paddingTop: 14, borderTop: `1px solid ${color.border}` }}>
            <h3 id="invite-grants" style={{ margin: "0 0 10px", fontSize: fontSize.base, fontWeight: weight.semibold }}>What they can open</h3>
            {grants.length > 0 && (
              <div style={{ marginBottom: 12 }}>
                <AccessList label="Shared with this invite">
                  {grants.map((g, n) => (
                    <AccessRow key={`${g.target.type}-${g.target.id}`} first={n === 0} testId="invite-grant">
                      <span style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>{grantText(g)}</span>
                      <Button size="sm" variant="ghost" disabled={busy} aria-label={`Remove ${grantText(g)}`} onClick={() => setGrants((list) => list.filter((x) => !sameTarget(x.target, g.target)))}>Remove</Button>
                    </AccessRow>
                  ))}
                </AccessList>
              </div>
            )}
            <TargetPicker workspaceId={workspace.id} grants={grants} onAdd={(g) => {
              setGrants((list) => withGrant(list, g));
              setGrantsError(null);
            }} />
            {grantsError && <div role="alert" style={{ marginTop: 4, fontSize: fontSize.sm, color: color.dangerText }}>{grantsError}</div>}
          </section>
        )}
        {error && <div role="alert" style={{ ...noticeStyle("error"), marginTop: 12, overflowWrap: "anywhere" }}>{error}</div>}
      </Card>

      {created && <InviteLink invite={created} onDone={() => setCreated(null)} />}

      {loadError ? (
        <ErrorState headingLevel="h3" title="Could not load the open invites" message={loadError} onRetry={reload} />
      ) : invites === null ? (
        <SkeletonGroup label="Loading invites…"><Skeleton height={56} /></SkeletonGroup>
      ) : invites.length === 0 ? (
        <EmptyState boxed headingLevel="h3" title="No open invites" detail="An invite you create is listed here until it is used, revoked or expired." />
      ) : (
        <ul aria-label="Open invites" style={{ listStyle: "none", margin: 0, padding: 0, border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surface }}>
          {invites.map((i, n) => (
            <li key={i.id} data-testid="invite" style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10, padding: "12px 14px", borderTop: n > 0 ? `1px solid ${color.border}` : undefined }}>
              <div style={{ flex: "1 1 220px", minWidth: 0 }}>
                <div title={i.email} style={{ fontWeight: weight.medium, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{i.email}</div>
                <div style={{ fontSize: fontSize.sm, color: color.textSubtle, overflowWrap: "anywhere" }}>{[roleLabel(i.role), expiresText(i.expiresAt, now), `invited by ${i.invitedByEmail}`].filter(Boolean).join(" · ")}</div>
                {!!i.grants?.length && <div data-testid="invite-opens" style={{ marginTop: 2, fontSize: fontSize.sm, color: color.textMuted, overflowWrap: "anywhere" }}>Can open: {grantsSummary(i.grants)}</div>}
              </div>
              <Button size="sm" data-testid="invite-revoke" aria-label={`Revoke the invite for ${i.email}`} loading={revoking === i.id} disabled={revoking !== null} onClick={() => setAsked(i)}>{revoking === i.id ? "Revoking…" : "Revoke"}</Button>
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog open={asked !== null} title={`Revoke the invite for ${asked?.email ?? ""}?`} message="Its link stops working at once. You can invite them again with a new link." confirmLabel="Revoke" onCancel={() => setAsked(null)} onConfirm={() => asked && void revoke(asked)} />
    </>
  );
}
