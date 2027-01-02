import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { refreshGitHub } from "../../hooks/useGitHub";
import { forgetWorkspace, refreshWorkspaces } from "../../hooks/useWorkspaces";
import { humanizeApiError, listMembers, removeMember, setMemberRole } from "../../lib/api";
import { relativeTime } from "../../lib/relativeTime";
import { color, fontSize, noticeStyle, radius, weight } from "../../lib/theme";
import { memberRules, roleChangeQuestion, roleLabel, type Role, type Workspace, type WorkspaceMember } from "../../lib/workspaces";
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
    return () => {
      live = false;
    };
  }, [workspace.id, changes]);

  async function change(m: WorkspaceMember, role: Role) {
    setQuestion(null);
    setBusyId(m.userId);
    setError(null);
    try {
      await setMemberRole(workspace.id, m.userId, role);
      toast({ tone: "success", title: `${m.you ? "Your role is" : `${m.email} is`} now ${roleLabel(role).toLowerCase()}` });
      if (m.you) refreshWorkspaces();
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
          return (
            <li key={m.userId} data-testid="member" style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: "8px 10px", padding: "12px 14px", borderTop: n > 0 ? `1px solid ${color.border}` : undefined }}>
              <div style={{ flex: "1 1 220px", minWidth: 0 }}>
                <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                  <span title={m.email} style={{ fontWeight: weight.medium, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{m.email}</span>
                  {m.you && <Badge>You</Badge>}
                </div>
                <div style={{ fontSize: fontSize.sm, color: color.textSubtle, overflowWrap: "anywhere" }}>{[m.name, `joined ${relativeTime(m.joinedAt, now)}`].filter(Boolean).join(" · ")}</div>
                {rules.note && <div style={{ marginTop: 4, fontSize: fontSize.sm, color: color.textMuted }}>{rules.note}</div>}
              </div>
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
      <ConfirmDialog open={question !== null} title={question?.title ?? ""} message={question?.message ?? ""} confirmLabel={question?.label ?? ""} onCancel={() => setQuestion(null)} onConfirm={() => question?.run()} />
    </>
  );
}
