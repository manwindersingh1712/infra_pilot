import { useState } from "react";
import { apiFetch, humanizeApiError } from "../../lib/api";
import { isValidProjectName, projectNameTooLong } from "../../lib/projectName";
import type { Project } from "../../lib/projectsView";
import { color, noticeStyle } from "../../lib/theme";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { Field } from "../ui/Field";
import { Input } from "../ui/Input";

// CreateProjectDialog stays mounted, so a name typed before Cancel is still
// there when it opens again. It cannot be closed while the request runs.
export function CreateProjectDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (project: Project) => void }) {
  const [name, setName] = useState("");
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const tooLong = projectNameTooLong(name);

  function close() {
    if (creating) return;
    setError(null);
    onClose();
  }

  async function create() {
    if (creating || !isValidProjectName(name)) return;
    setCreating(true);
    setError(null);
    try {
      const project = await apiFetch<Project>("/projects", { method: "POST", body: JSON.stringify({ name: name.trim() }) });
      onCreated(project);
    } catch (err) {
      // Shown in the dialog, so the user keeps what they typed.
      setError(humanizeApiError(err, { invalid_request: "Project name must be 2-100 characters." }));
      setCreating(false);
    }
  }

  return (
    <Dialog
      open={open}
      title="New project"
      width={440}
      onClose={close}
      footer={
        <>
          <Button onClick={close} disabled={creating}>Cancel</Button>
          <Button variant="primary" loading={creating} disabled={!isValidProjectName(name)} onClick={() => void create()}>
            {creating ? "Creating…" : "Create project"}
          </Button>
        </>
      }
    >
      <Field
        id="project-name"
        label="Project name"
        help="2 to 100 characters."
        error={tooLong ? "This name is too long." : null}
      >
        <Input
          type="text"
          autoComplete="off"
          placeholder="storefront"
          value={name}
          onChange={(e) => {
            setName(e.target.value);
            setError(null);
          }}
          onEnter={() => void create()}
          data-autofocus
          // Input toggles borderColor over the border shorthand, which React
          // cannot undo: after an error the edge would stay the wrong colour.
          style={{ border: undefined, borderWidth: 1, borderStyle: "solid", borderColor: tooLong ? color.danger : color.borderInput }}
        />
      </Field>
      {error && <div role="alert" style={{ ...noticeStyle("error"), marginTop: 14, overflowWrap: "anywhere" }}>{error}</div>}
    </Dialog>
  );
}
