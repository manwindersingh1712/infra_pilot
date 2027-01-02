import { useEffect, useId, useState } from "react";
import { coveredBy, grantRoleText, grantRoles, grantText, type GrantTarget, type InviteGrant } from "../../lib/access";
import { humanizeApiError, listDeployments, listProjects, listServices } from "../../lib/api";
import { deploymentHeading } from "../../lib/deploymentLabel";
import { cardStatus } from "../../lib/deployStage";
import type { Project } from "../../lib/projectsView";
import { relativeTime } from "../../lib/relativeTime";
import type { ServiceJSON } from "../../lib/settings";
import { color, fontSize } from "../../lib/theme";
import { ROLE_LABELS, type Role } from "../../lib/workspaces";
import type { Deployment } from "../deployments/types";
import { Button } from "../ui/Button";
import { Field } from "../ui/Field";
import { Select } from "../ui/Input";

// What one list answered: items null while it loads. `of` is the thing it
// belongs to, so a late answer never fills another one's list.
interface Answer<T> {
  of: string;
  items: T[] | null;
  error: string | null;
}
const WAIT = { items: null, error: null };

function useAnswer<T>(of: string, load: (of: string) => Promise<T[]>): [Answer<T>, () => void] {
  const [answer, setAnswer] = useState<Answer<T>>({ of: "", ...WAIT });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!of) return;
    let live = true;
    load(of).then(
      (items) => live && setAnswer({ of, items, error: null }),
      (err) => live && setAnswer({ of, items: null, error: humanizeApiError(err) }),
    );
    return () => {
      live = false;
    };
  }, [of, load, attempt]);
  const again = () => {
    setAnswer({ of: "", ...WAIT });
    setAttempt((n) => n + 1);
  };
  return [answer.of === of ? answer : { of, ...WAIT }, again];
}

// TargetPicker chooses a project, then all of it, one service or one
// deployment of that, and a role. `grants` is what the person has or will
// get: a choice they already cover cannot be added.
export function TargetPicker({ workspaceId, grants, busy = false, onAdd }: { workspaceId: string; grants: InviteGrant[]; busy?: boolean; onAdd: (g: InviteGrant) => void }) {
  const id = useId();
  const [projectId, setProjectId] = useState("");
  const [serviceId, setServiceId] = useState("");
  const [deploymentId, setDeploymentId] = useState("");
  const [role, setRole] = useState<Role>("viewer");
  const [now] = useState(Date.now);
  const [projects, againProjects] = useAnswer<Project>(workspaceId, listProjects);
  const [services, againServices] = useAnswer<ServiceJSON>(projectId, listServices);
  const [deployments, againDeployments] = useAnswer<Deployment>(serviceId, listDeployments);

  const project = projects.items?.find((p) => p.id === projectId);
  const service = services.items?.find((s) => s.id === serviceId);
  const deployment = deployments.items?.find((d) => d.id === deploymentId);
  const heading = (d: Deployment) => (d.commitMessage ? d.commitMessage : deploymentHeading(d, service?.serviceType, service?.branch));
  const target: GrantTarget | null = !project
    ? null
    : {
        projectId: project.id,
        projectName: project.name,
        serviceId: service?.id ?? null,
        serviceName: service?.name ?? null,
        ...(deployment ? { type: "deployment", id: deployment.id, name: heading(deployment) } : service ? { type: "service", id: service.id, name: service.name } : { type: "project", id: project.id, name: project.name }),
      };
  const type = target?.type ?? "project";
  const given = grantRoles(type).includes(role) ? role : "viewer";
  const covered = target && coveredBy(grants, target, given);
  const failed = ([[projects, againProjects, "projects"], [services, againServices, "services"], [deployments, againDeployments, "deployments"]] as const).find(([a]) => a.error !== null);

  function add() {
    if (!target || covered || busy) return;
    onAdd({ target, role: given });
    setDeploymentId("");
    setServiceId("");
    // The next one starts from the least.
    setRole("viewer");
  }

  return (
    <div data-testid="target-picker">
      <div style={{ display: "flex", flexWrap: "wrap", alignItems: "flex-start", gap: 12 }}>
        <div style={{ flex: "1 1 190px", minWidth: 0 }}>
          <Field id={`${id}project`} label="Project">
            <Select data-testid="target-project" value={projectId} disabled={busy || !projects.items?.length} onChange={(e) => {
              setProjectId(e.target.value);
              setServiceId("");
              setDeploymentId("");
            }}>
              <option value="">{projects.items === null ? (projects.error ? "Not loaded" : "Loading…") : projects.items.length === 0 ? "No projects yet" : "Choose a project"}</option>
              {projects.items?.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </Select>
          </Field>
        </div>
        <div style={{ flex: "1 1 190px", minWidth: 0 }}>
          <Field id={`${id}service`} label="Service">
            <Select data-testid="target-service" value={serviceId} disabled={busy || !projectId || !services.items} onChange={(e) => {
              setServiceId(e.target.value);
              setDeploymentId("");
            }}>
              <option value="">{projectId && services.items === null && !services.error ? "Loading…" : "The whole project"}</option>
              {services.items?.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
            </Select>
          </Field>
        </div>
        {serviceId && (
          <div style={{ flex: "1 1 190px", minWidth: 0 }}>
            <Field id={`${id}deployment`} label="Deployment">
              <Select data-testid="target-deployment" value={deploymentId} disabled={busy || !deployments.items} onChange={(e) => setDeploymentId(e.target.value)}>
                <option value="">{deployments.items === null && !deployments.error ? "Loading…" : "The whole service"}</option>
                {deployments.items?.map((d) => <option key={d.id} value={d.id}>{heading(d)}, {relativeTime(d.createdAt, now)} ({cardStatus(d).label})</option>)}
              </Select>
            </Field>
          </div>
        )}
        <div style={{ flex: "0 1 120px", minWidth: 100 }}>
          <Field id={`${id}role`} label="Role">
            <Select data-testid="target-role" value={given} disabled={busy || !target || grantRoles(type).length === 1} aria-describedby={`${id}text`} onChange={(e) => setRole(e.target.value as Role)}>
              {grantRoles(type).map((r) => <option key={r} value={r}>{ROLE_LABELS[r]}</option>)}
            </Select>
          </Field>
        </div>
        <Button data-testid="target-add" disabled={!target || covered !== null} loading={busy} onClick={add} style={{ height: 36, marginTop: 26 }}>Add</Button>
      </div>
      <div id={`${id}text`} role="status" style={{ marginTop: 8, minHeight: 18, fontSize: fontSize.sm, color: color.textMuted, overflowWrap: "anywhere" }}>
        {covered ? `Already included: ${grantText(covered)}.` : target ? grantRoleText(type, given) : ""}
      </div>
      {failed && (
        <div role="alert" style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10, marginTop: 8, fontSize: fontSize.sm, color: color.dangerText }}>
          Could not load the {failed[2]}. {failed[0].error}
          <Button size="sm" onClick={failed[1]}>Retry</Button>
        </div>
      )}
    </div>
  );
}
