import { useState } from "react";
import { ADDS_ONLY_TEXT, accessError, removeGrantQuestion, targetText, type Grant, type InviteGrant, type MemberAccess } from "../../lib/access";
import { removeGrant, setGrant } from "../../lib/api";
import { color, fontSize, helpStyle, noticeStyle, weight } from "../../lib/theme";
import { canEdit, canManage, isGuest, isOwner, type Role } from "../../lib/workspaces";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { Skeleton, SkeletonGroup } from "../ui/Skeleton";
import { EmptyState, ErrorState } from "../ui/states";
import { useToast } from "../ui/toast";
import { AccessList, AccessRow } from "./AccessList";
import { RoleMenu } from "./RoleMenu";
import { TargetPicker } from "./TargetPicker";

const TYPE_WORD = { project: "Project", service: "Service", deployment: "Deployment" } as const;

function workspaceRoleText(role: Role): string {
  if (isOwner(role) || canManage(role)) return `As ${isOwner(role) ? "an owner" : "an admin"} they can open and change everything in this workspace. What is listed here adds nothing until their role is lowered.`;
  if (isGuest(role)) return "A guest opens only what is listed here. They do not see that anything else exists.";
  return `As a ${canEdit(role) ? "member" : "viewer"} they can already open every project of this workspace${canEdit(role) ? " and change it" : ", without changing anything"}.`;
}

// MemberAccessDialog is what one member was given beside their workspace
// role. access is null while it loads; onChanged reads it again.
export function MemberAccessDialog({ workspaceId, email, access, loadError, onChanged, onClose }: { workspaceId: string; email: string; access: MemberAccess | null; loadError: string | null; onChanged: () => void; onClose: () => void }) {
  const toast = useToast();
  // The grant a request is about; "new" for an added one.
  const [busyId, setBusyId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [asked, setAsked] = useState<Grant | null>(null);
  const grants = access?.grants ?? [];

  async function run(busy: string, what: () => Promise<unknown>, done: string) {
    setBusyId(busy);
    setError(null);
    try {
      await what();
      toast({ tone: "success", title: done });
    } catch (err) {
      setError(accessError(err));
    } finally {
      setBusyId(null);
      onChanged();
    }
  }
  const give = (g: InviteGrant, busy: string) => run(busy, () => setGrant(workspaceId, access!.userId, { target: { type: g.target.type, id: g.target.id }, role: g.role }), `${email} can now open ${targetText(g.target)}`);

  return (
    <>
      <Dialog open onClose={() => busyId === null && onClose()} title={`Access of ${email}`} width={680} testId="member-access" footer={<Button onClick={onClose} disabled={busyId !== null}>Done</Button>}>
        {!access ? (
          loadError ? (
            <ErrorState headingLevel="h3" title="Could not load what they can open" message={loadError} onRetry={onChanged} />
          ) : (
            <SkeletonGroup label="Loading access…"><Skeleton height={56} /></SkeletonGroup>
          )
        ) : (
          <div style={{ display: "grid", gap: 16 }}>
            <p style={{ margin: 0, color: color.textMuted }}>{workspaceRoleText(access.role)}</p>
            {(error ?? loadError) && <div role="alert" style={{ ...noticeStyle("error"), overflowWrap: "anywhere" }}>{error ?? loadError}</div>}
            {grants.length === 0 ? (
              <EmptyState boxed headingLevel="h3" title="Nothing is shared with them" detail={isGuest(access.role) ? "They see an empty list of projects until you add something." : "Their workspace role is all they have."} />
            ) : (
              <AccessList label={`Shared with ${email}`}>
                {grants.map((g, n) => (
                  <AccessRow key={g.id} first={n === 0} testId="member-grant">
                    <div style={{ flex: "1 1 240px", minWidth: 0 }}>
                      <div style={{ fontWeight: weight.medium, overflowWrap: "anywhere" }}>{g.target.name}</div>
                      <div style={{ fontSize: fontSize.sm, color: color.textSubtle, overflowWrap: "anywhere" }}>
                        {[TYPE_WORD[g.target.type], g.target.type === "project" ? "everything in it" : `${g.target.type === "deployment" ? `${g.target.serviceName ?? "a service"} in ` : "in "}${g.target.projectName}`].join(" · ")}
                      </div>
                    </div>
                    <RoleMenu of={targetText(g.target)} type={g.target.type} role={g.role} busy={busyId === g.id} disabled={busyId !== null} onChange={(role) => void give({ ...g, role }, g.id)} />
                    <Button size="sm" variant="ghost" data-testid="grant-remove" disabled={busyId !== null} aria-label={`Remove ${targetText(g.target)}`} onClick={() => setAsked(g)}>Remove</Button>
                  </AccessRow>
                ))}
              </AccessList>
            )}
            {!canManage(access.role) && (
              <section aria-labelledby="add-access">
                <h3 id="add-access" style={{ margin: "0 0 10px", fontSize: fontSize.base, fontWeight: weight.semibold }}>Add access</h3>
                <TargetPicker workspaceId={workspaceId} grants={grants} busy={busyId === "new"} onAdd={(g) => void give(g, "new")} />
              </section>
            )}
            {!isGuest(access.role) && !canManage(access.role) && <p style={{ ...helpStyle, margin: 0 }}>{ADDS_ONLY_TEXT}</p>}
          </div>
        )}
      </Dialog>
      <ConfirmDialog
        open={asked !== null}
        {...(asked ? removeGrantQuestion(email, asked) : { title: "", message: "" })}
        confirmLabel="Remove"
        onCancel={() => setAsked(null)}
        onConfirm={() => {
          const g = asked;
          setAsked(null);
          if (g) void run(g.id, () => removeGrant(workspaceId, access!.userId, g.id), `${email} no longer has ${targetText(g.target)}`);
        }}
      />
    </>
  );
}
