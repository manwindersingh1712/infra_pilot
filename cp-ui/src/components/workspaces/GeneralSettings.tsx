import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { forgetWorkspace, noteWorkspace } from "../../hooks/useWorkspaces";
import { deleteWorkspace, humanizeApiError, removeMember, renameWorkspace, signedInUserId } from "../../lib/api";
import { color, fontSize, radius, weight } from "../../lib/theme";
import { canManage, deleteBlocked, workspaceNameProblem, type Workspace } from "../../lib/workspaces";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "../ui/Button";
import { Field } from "../ui/Field";
import { Input } from "../ui/Input";
import { useToast } from "../ui/toast";

// GuestAccess is all a guest's settings say about members: their own role, and
// the way out.
export function GuestAccess({ workspace }: { workspace: Workspace }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function leave() {
    setAsking(false);
    setBusy(true);
    setError(null);
    try {
      await removeMember(workspace.id, signedInUserId());
      toast({ tone: "success", title: `You left ${workspace.name}` });
      navigate("/projects");
      forgetWorkspace(workspace.id);
    } catch (err) {
      setError(humanizeApiError(err));
      setBusy(false);
    }
  }

  return (
    <>
      <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 12 }}>
        <p style={{ flex: "1 1 320px", margin: 0, color: color.textMuted }}>You are a guest here: you can open what was shared with you, listed under Projects. An admin or owner of the workspace changes what that is.</p>
        <Button data-testid="guest-leave" loading={busy} onClick={() => setAsking(true)}>Leave workspace</Button>
      </div>
      {error && <div role="alert" style={{ fontSize: fontSize.md, color: color.dangerText }}>{error}</div>}
      <ConfirmDialog open={asking} title={`Leave ${workspace.name}?`} message="You can no longer open what was shared with you here. To come back, you need a new invite." confirmLabel="Leave" onCancel={() => setAsking(false)} onConfirm={() => void leave()} />
    </>
  );
}

// RenameWorkspace is mounted again for a new name, which resets the field.
export function RenameWorkspace({ workspace }: { workspace: Workspace }) {
  const toast = useToast();
  const [draft, setDraft] = useState(workspace.name);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const changed = draft.trim() !== workspace.name;
  const problem = changed ? workspaceNameProblem(draft) : null;
  const allowed = canManage(workspace.role);

  async function rename() {
    if (!changed || problem || busy) return;
    setBusy(true);
    setError(null);
    try {
      const w = await renameWorkspace(workspace.id, draft.trim());
      toast({ tone: "success", title: "Workspace renamed" });
      setBusy(false);
      noteWorkspace(w);
    } catch (err) {
      setError(humanizeApiError(err, { invalid_request: "Workspace name must be 2 to 100 characters." }));
      setBusy(false);
    }
  }

  const help = [allowed ? "" : "Only an admin or owner can rename the workspace.", workspace.personal ? "This is a personal workspace: it was made with its owner's account and cannot be deleted. You can still invite people to it." : ""].filter(Boolean).join(" ");
  return (
    <div style={{ display: "flex", gap: 8 }}>
      <div style={{ flex: 1, minWidth: 0 }}>
        <Field id="workspace-settings-name" label="Name" error={error ?? problem} help={allowed ? help : help.replace(" You can still invite people to it.", "")}>
          <Input
            type="text"
            autoComplete="off"
            value={draft}
            readOnly={!allowed}
            disabled={busy}
            onChange={(e) => {
              setDraft(e.target.value);
              setError(null);
            }}
            onEnter={() => void rename()}
          />
        </Field>
      </div>
      {/* Level with the field, below its label. */}
      {allowed && <Button data-testid="workspace-rename" loading={busy} disabled={!changed || problem !== null} onClick={() => void rename()} style={{ height: 36, marginTop: 26 }}>{busy ? "Renaming…" : "Rename"}</Button>}
    </div>
  );
}

export function DeleteWorkspace({ workspace, projects }: { workspace: Workspace; projects: number | null }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const blocked = deleteBlocked(workspace, projects);

  async function remove() {
    setAsking(false);
    setBusy(true);
    setError(null);
    try {
      await deleteWorkspace(workspace.id);
      toast({ tone: "success", title: `Workspace ${workspace.name} deleted` });
      navigate("/projects");
      forgetWorkspace(workspace.id);
    } catch (err) {
      setError(humanizeApiError(err));
      setBusy(false);
    }
  }

  return (
    <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 16, border: `1px solid ${color.dangerBorder}`, borderRadius: radius.card, padding: 16 }}>
      <div style={{ flex: "1 1 260px", minWidth: 0 }}>
        <div style={{ fontWeight: weight.medium, overflowWrap: "anywhere" }}>Delete {workspace.name}</div>
        <div id="delete-workspace-text" style={{ marginTop: 2, fontSize: fontSize.md, color: color.textMuted }}>
          {blocked ?? "Only a workspace without projects can be deleted. Its members lose access, and its GitHub accounts are disconnected."}
        </div>
        {error && <div role="alert" style={{ marginTop: 8, fontSize: fontSize.md, color: color.dangerText }}>{error}</div>}
      </div>
      <Button variant="danger" data-testid="workspace-delete" aria-describedby="delete-workspace-text" disabled={blocked !== null} loading={busy} onClick={() => setAsking(true)}>{busy ? "Deleting…" : "Delete workspace"}</Button>
      <ConfirmDialog
        open={asking}
        title={`Delete ${workspace.name}?`}
        message="Every member loses access and its open invites stop working. This cannot be undone."
        confirmLabel="Delete workspace"
        onCancel={() => setAsking(false)}
        onConfirm={() => void remove()}
      />
    </div>
  );
}
