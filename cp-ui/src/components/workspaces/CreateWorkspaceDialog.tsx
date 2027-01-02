import { useState } from "react";
import { createWorkspace, humanizeApiError } from "../../lib/api";
import { noticeStyle } from "../../lib/theme";
import { workspaceNameProblem, type Workspace } from "../../lib/workspaces";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { Field } from "../ui/Field";
import { Input } from "../ui/Input";

// CreateWorkspaceDialog cannot be closed while its request runs.
export function CreateWorkspaceDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (w: Workspace) => void }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const problem = workspaceNameProblem(name);

  function close() {
    if (busy) return;
    setError(null);
    onClose();
  }

  async function create() {
    if (busy || problem) return;
    setBusy(true);
    setError(null);
    try {
      const w = await createWorkspace(name.trim());
      setName("");
      onCreated(w);
    } catch (err) {
      setError(humanizeApiError(err, { invalid_request: "Workspace name must be 2 to 100 characters." }));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open={open}
      title="New workspace"
      width={440}
      onClose={close}
      busy={busy}
      testId="create-workspace"
      footer={
        <>
          <Button onClick={close} disabled={busy}>Cancel</Button>
          <Button variant="primary" loading={busy} disabled={problem !== null} onClick={() => void create()}>{busy ? "Creating…" : "Create workspace"}</Button>
        </>
      }
    >
      <Field
        id="workspace-name"
        label="Workspace name"
        help="A workspace holds projects and GitHub accounts, and the people you share them with. You become its owner."
        error={name.trim().length > 1 ? problem : null}
      >
        <Input
          type="text"
          autoComplete="off"
          placeholder="Acme team"
          value={name}
          onChange={(e) => {
            setName(e.target.value);
            setError(null);
          }}
          onEnter={() => void create()}
          data-autofocus
        />
      </Field>
      {error && <div role="alert" style={{ ...noticeStyle("error"), marginTop: 14, overflowWrap: "anywhere" }}>{error}</div>}
    </Dialog>
  );
}
