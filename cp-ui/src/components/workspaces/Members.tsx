import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { refreshGitHub } from "../../hooks/useGitHub";
import { forgetWorkspace, refreshWorkspaces } from "../../hooks/useWorkspaces";
import { grantsSummary, type MemberAccess } from "../../lib/access";
import { humanizeApiError, listMembers, listWorkspaceAccess, removeMember, setMemberRole } from "../../lib/api";
import { relativeTime } from "../../lib/relativeTime";
import { color, fontSize, noticeStyle, radius, weight } from "../../lib/theme";
import { canManage, isGuest, isOwner, memberRules, roleChangeQuestion, roleLabel, type Role, type Workspace, type WorkspaceMember } from "../../lib/workspaces";
import { MemberAccessDialog } from "../access/MemberAccessDialog";
import { ConfirmDialog } from "../ConfirmDialog";
import { ChevronDownIcon } from "../brand/icons";
import { Badge } from "../ui/Badge";
import { Button } from "../ui/Button";
import { Menu } from "../ui/Menu";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { ErrorState } from "../ui/states";
import { useToast } from "../ui/toast";

type Question = { title: string; message: string; label: string; run: () => void };

// Members lists the workspace's members. workspaces is the user's own list:
// it tells their personal workspace from someone else's.
export function Members({ workspace, workspaces, changes, onChanged }: { workspace: Workspace; workspaces: Workspace[]; changes: number; onChanged: () => void }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [members, setMembers] = useState<WorkspaceMember[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [question, setQuestion] = useState<Question | null>(null);
  const [now] = useState(Date.now);
  // What each member was given besides their role, for who may change it.
  const manage = canManage(workspace.role);
  const [access, setAccess] = useState<MemberAccess[] | null>(null);
  const [accessError, setAccessError] = useState<string | null>(null);
  const [accessOf, setAccessOf] = useState<WorkspaceMember | null>(null);

  useEffect(() => {
    let live = true;
    listMembers(workspace.id).then(
      (list) => {
        if (!live) return;
        setMembers(list);
        setLoadError(null);
      },
      (err) => live && setLoadError(humanizeApiError(err)),
    );
    if (manage) listWorkspaceAccess(workspace.id).then(
      (list) => {
        if (!live) return;
        setAccess(list);
        setAccessError(null);
      },
      (err) => live && setAccessError(humanizeApiError(err)),
    );
    return () => {
      live = false;
    };
  }, [workspace.id, changes, manage]);

  async function change(m: WorkspaceMember, role: Role) {
    setQuestion(null);
    setBusyId(m.userId);
    setError(null);
    try {
      await setMemberRole(workspace.id, m.userId, role);
      toast({ tone: "success", title: `${m.you ? "Your role is" : `${m.email} is`} now ${roleLabel(role).toLowerCase()}` });
      if (m.you) refreshWorkspaces();
      // A new guest reaches nothing yet: what they may open comes next.
      else if (isGuest(role)) setAccessOf({ ...m, role });
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setBusyId(null);
      onChanged();
    }
  }

  async function remove(m: WorkspaceMember) {
    setQuestion(null);
    setBusyId(m.userId);
    setError(null);
    try {
      await removeMember(workspace.id, m.userId);
      if (m.you) {
        toast({ tone: "success", title: `You left ${workspace.name}` });
        navigate("/projects");
        forgetWorkspace(workspace.id);
        return;
      }
      toast({ tone: "success", title: `${m.email} removed` });
      refreshWorkspaces();
      refreshGitHub();
    } catch (err) {
      setError(humanizeApiError(err));
    }
    setBusyId(null);
    onChanged();
  }

  function askRole(m: WorkspaceMember, role: Role) {
    if (role === m.role) return;
    const q = roleChangeQuestion(m, role);
    if (q) setQuestion({ ...q, label: "Change role", run: () => void change(m, role) });
    else void change(m, role);
  }
  function askRemove(m: WorkspaceMember) {
    setQuestion(m.you
      ? { title: `Leave ${workspace.name}?`, message: "You lose access to its projects at once. To come back, you need a new invite. If you connected your personal GitHub account here, it is disconnected: services built from it keep running, but new builds fail until someone connects it again.", label: "Leave", run: () => void remove(m) }
      : { title: `Remove ${m.email}?`, message: "They lose access to this workspace's projects at once, and the open invites they made stop working. Secret values they have seen stay known to them. If they connected their personal GitHub account here, it is disconnected: services built from it keep running, but new builds fail until someone connects it again.", label: "Remove", run: () => void remove(m) });
  }

  if (!members) {
    if (loadError) return <ErrorState headingLevel="h3" title="Could not load the members" message={loadError} onRetry={onChanged} />;
    return <SkeletonGroup label="Loading members…"><div style={{ display: "grid", gap: 8 }}><Skeleton height={56} /><Skeleton height={56} /></div></SkeletonGroup>;
  }
  return (
    <>
      {(error ?? loadError) && <div role="alert" style={{ ...noticeStyle("error"), overflowWrap: "anywhere" }}>{error ?? loadError}</div>}
      <ul aria-label="Members" style={{ listStyle: "none", margin: 0, padding: 0, border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.surface }}>
        {members.map((m, n) => {
          const rules = memberRules(workspace, workspaces, members, m);
          const busy = busyId === m.userId;
          const grants = access?.find((a) => a.userId === m.userId)?.grants;
          // Who can change everything needs nothing shared; only an owner
          // changes what an owner has.
          const canShare = manage && (canManage(m.role) ? !!grants?.length && (!isOwner(m.role) || isOwner(workspace.role)) : true);
          return (
            <li key={m.userId} data-testid="member" style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: "8px 10px", padding: "12px 14px", borderTop: n > 0 ? `1px solid ${color.border}` : undefined }}>
              <div style={{ flex: "1 1 220px", minWidth: 0 }}>
                <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                  <span title={m.email} style={{ fontWeight: weight.medium, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{m.email}</span>
                  {m.you && <Badge>You</Badge>}
                </div>
                <div style={{ fontSize: fontSize.sm, color: color.textSubtle, overflowWrap: "anywhere" }}>{[m.name, `joined ${relativeTime(m.joinedAt, now)}`].filter(Boolean).join(" · ")}</div>
                {grants && (grants.length > 0 || isGuest(m.role)) && <div data-testid="member-grants" style={{ marginTop: 4, fontSize: fontSize.sm, color: color.textMuted, overflowWrap: "anywhere" }}>{grants.length === 0 ? "Nothing is shared with this guest yet." : `${isGuest(m.role) ? "Can open" : "Also shared"}: ${grantsSummary(grants)}`}</div>}
                {rules.note && <div style={{ marginTop: 4, fontSize: fontSize.sm, color: color.textMuted }}>{rules.note}</div>}
              </div>
              {canShare && <Button size="sm" variant="ghost" data-testid="member-access" disabled={busyId !== null} aria-label={`Access of ${m.email}`} onClick={() => setAccessOf(m)}>Access</Button>}
              {rules.roles.length > 1 ? (
                <Menu
                  label={`Role of ${m.email}`}
                  align="end"
                  items={rules.roles.map((r) => ({ id: r, label: roleLabel(r), current: r === m.role, testId: `role-${r}`, onSelect: () => askRole(m, r) }))}
                  trigger={(props) => (
                    <Button {...props} size="sm" data-testid="member-role" loading={busy} disabled={busyId !== null} aria-label={`Role of ${m.email}: ${roleLabel(m.role)}. Change it`}>
                      {roleLabel(m.role)}
                      <ChevronDownIcon size={13} />
                    </Button>
                  )}
                />
              ) : (
                <span style={{ padding: "0 10px", fontSize: fontSize.md, color: color.textMuted }}>{roleLabel(m.role)}</span>
              )}
              {rules.canRemove && <Button size="sm" variant="ghost" data-testid="member-remove" disabled={busyId !== null} aria-label={m.you ? "Leave this workspace" : `Remove ${m.email}`} onClick={() => askRemove(m)}>{m.you ? "Leave" : "Remove"}</Button>}
            </li>
          );
        })}
      </ul>
      {accessOf && (
        <MemberAccessDialog
          workspaceId={workspace.id}
          email={accessOf.email}
          access={access?.find((a) => a.userId === accessOf.userId) ?? null}
          loadError={accessError ?? (access && !access.some((a) => a.userId === accessOf.userId) ? "That person is no longer a member of this workspace." : null)}
          onChanged={onChanged}
          onClose={() => setAccessOf(null)}
        />
      )}
      <ConfirmDialog open={question !== null} title={question?.title ?? ""} message={question?.message ?? ""} confirmLabel={question?.label ?? ""} onCancel={() => setQuestion(null)} onConfirm={() => question?.run()} />
    </>
  );
}
