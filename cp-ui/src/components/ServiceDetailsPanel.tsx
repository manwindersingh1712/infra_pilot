import { useEffect, useImperativeHandle, useRef, useState, type KeyboardEvent, type ReactNode, type Ref } from "react";
import { StatusBadge } from "./StatusBadge";
import { DeleteServiceDialog } from "./DeleteServiceDialog";
import { ServiceSettingsTab } from "./ServiceSettingsTab";
import { ConfirmDialog } from "./ConfirmDialog";
import { ConvertBanner } from "./ConvertBanner";
import type { DetectResult } from "../lib/detect";
import { TypeIcon } from "./TypeIcon";
import { apiFetch, getService, humanizeApiError, updateSettings } from "../lib/api";
import {
  canDeploy, deployRequestBody, deploymentsOf, isManagedDb,
  isLegacyBuildType, isRemovedBuilderType, needsRepo, pickConnectionDeployment, serviceTypeLabel, shouldClosePanel,
} from "../lib/serviceActions";
import { ConnectTab } from "./ConnectTab";
import { VariablesTab } from "./VariablesTab";
import { ShareDialog, type ShareTarget } from "./access/ShareDialog";
import { canEdit, canManage, canSee } from "../lib/workspaces";
import { CloseIcon, ShareIcon } from "./brand/icons";
import { Badge } from "./ui/Badge";
import { Button } from "./ui/Button";
import { IconButton } from "./ui/IconButton";
import { TabPanel, Tabs, type TabItem } from "./ui/Tabs";
import { DeploymentsTab } from "./deployments/DeploymentsTab";
import { LogsTab } from "./deployments/LogsTab";
import type { Deployment, PortAction } from "./deployments/types";
import { containerKey } from "../lib/containerState";
import { isInProgress, serviceStatus, shownLogId } from "../lib/deployStage";
import { settingsError } from "../lib/settings";
import { canvasNodeIdAt } from "../lib/canvasLayout";
import { noteRename, pendingRunningSlug, type PendingRename } from "../lib/serviceName";
import { color, escapeClosesPanel, font, fontSize, layout, motion, radius, shadow, weight, z } from "../lib/theme";
import { useDialogFocus } from "../hooks/useDialogFocus";
import { leaveSite, useUnsavedGuard } from "../hooks/useUnsavedGuard";
import { usePrefersReducedMotion } from "../hooks/usePrefersReducedMotion";
import type { LeaveGuard } from "./github/ConnectGitHub";

// nodeUnderBackdrop looks through the backdrop for a canvas node at the
// click point (the backdrop covers the canvas, so the node never gets it).
function nodeUnderBackdrop(backdrop: HTMLElement, x: number, y: number): string | null {
  if (typeof document.elementsFromPoint !== "function") return null;
  return canvasNodeIdAt(document.elementsFromPoint(x, y).filter((el) => el !== backdrop));
}

interface Service {
  id: string;
  name: string;
  serviceType: string;
}

export type PanelTab = "deployments" | "logs" | "env" | "settings" | "connection";

interface ServiceDetailsPanelProps {
  service: Service | null;
  // The user's role on this service, and on its project: that one is needed
  // to delete it, and to change where its code comes from.
  role: string | undefined;
  projectRole: string | undefined;
  projectName: string;
  workspaceId: string | undefined;
  // The services whose variables the user may reference; null for all.
  changeable: ReadonlySet<string> | null;
  isOpen: boolean;
  onClose: () => void;
  // A click on the backdrop over another canvas node opens that node's
  // panel instead of only closing this one (Part 2 gate PROD-6).
  onSwitchService?: (serviceId: string) => void;
  // Gives the page the "Discard changes?" guard, for what leaves the open
  // service from outside the panel (the command palette).
  leaveRef?: Ref<LeaveGuard>;
  // What the panel's live region says: the stages of a deployment.
  announcement?: string;
  // Called after the API accepted the delete of service `id`; the page refreshes the canvas.
  onDeleted?: (id: string) => void;
  // A delete failed after its dialog was gone; the page shows the message.
  onDeleteFailed?: (name: string, message: string) => void;
  // Names of the services joined to this one on the canvas.
  connectedNames?: string[];
  projectId: string;
  // The tab to open on (the New flow's "Open Settings"); Deployments otherwise.
  initialTab?: PanelTab;
  // A detect result for this service from the New flow (VER-OBS-2).
  presetDetect?: DetectResult | null;
  // The newest deployment changed (created, or its status moved): the page
  // refreshes the canvas node status (PROD-5).
  onDeploymentsChanged?: () => void;
  // containerKey of the live deployment the canvas knows. The page polls for
  // both: when this moves, the panel reads its deployments again.
  liveKey?: string;
  // The service was converted to auto-detect (Plan 4 Task 13): its type is
  // now app; the page updates its copy.
  onConverted?: (id: string) => void;
  // The service was renamed in Settings (Plan 4 P2-1).
  onRenamed?: (id: string, name: string) => void;
}

export function ServiceDetailsPanel({ service, role, projectRole, projectName, workspaceId, changeable, isOpen, onClose, onSwitchService, leaveRef, onDeleted, onDeleteFailed, connectedNames = [], announcement = "", projectId, initialTab, presetDetect, onDeploymentsChanged, liveKey = "", onConverted, onRenamed }: ServiceDetailsPanelProps) {
  // A viewer: everything is shown, nothing can be changed.
  const readOnly = !canEdit(role);
  const wholeProject = canEdit(projectRole);
  const mayShare = canManage(role) && workspaceId !== undefined;
  const [sharing, setSharing] = useState<ShareTarget | null>(null);
  // The service converted in this panel: its banner stays to offer Deploy.
  const [convertedId, setConvertedId] = useState<string | null>(null);
  // PROD-G3: no Deploy for a nodejs/nextjs/react service until it is
  // converted (convertedId covers the props still naming the old type).
  const deployBlocked = service !== null && isRemovedBuilderType(service.serviceType) && convertedId !== service.id;
  const [activeTab, setActiveTab] = useState<PanelTab>(initialTab ?? "deployments");
  const panelRef = useRef<HTMLDivElement>(null);
  const onDialogKeyDown = useDialogFocus(panelRef, isOpen && !!service, () => leave(onClose));
  const reducedMotion = usePrefersReducedMotion();
  // Settings has unsaved changes: closing, or switching service or tab, asks
  // first. discard holds what to do once the user agreed; offSite: it leaves
  // for another site, so the edits stay unsaved here (Back may show them again).
  const [settingsDirty, setSettingsDirty] = useState(false);
  const [discard, setDiscard] = useState<{ go: () => void; offSite: boolean } | null>(null);
  const unsaved = isOpen && settingsDirty && (activeTab === "settings" || activeTab === "env");
  function leave(go: () => void, offSite = false) {
    if (unsaved) setDiscard({ go, offSite });
    else go();
  }
  useUnsavedGuard(unsaved, leave);
  useImperativeHandle(leaveRef, () => leave);
  function showTab(tab: PanelTab) {
    if (tab !== activeTab) leave(() => setActiveTab(tab));
  }
  // PROD-3: Escape typed in a form field (e.g. an unsaved Settings edit)
  // never closes the panel; from anywhere else it does.
  const onPanelKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (e.key === "Escape" && !escapeClosesPanel((e.target as HTMLElement).tagName ?? "")) return;
    onDialogKeyDown(e);
  };
  // The "Set Target port to <p>" button on a discovery warning (Task 9 PROD-4).
  const [portAction, setPortAction] = useState<PortAction | null>(null);
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  // The service whose deployment list has loaded; a rename before that knows
  // no deployments (FR-5).
  const [loadedFor, setLoadedFor] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [deployError, setDeployError] = useState<string | null>(null);
  // The service whose deploy request is in flight.
  const [startingFor, setStartingFor] = useState<string | null>(null);
  // The deployment whose logs the user opened (F4); null follows the newest.
  const [chosenLogId, setChosenLogId] = useState<string | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  // PROD-4 (P2-7 fix round): whether a repo-built service has a repository,
  // read with GET /services/:id when the Deployments tab shows (Settings may
  // have added one since). Unknown (no entry) counts as deployable.
  const [repoState, setRepoState] = useState<{ id: string; hasRepo: boolean; branch?: string } | null>(null);
  // Slug-changing renames made in this session, by service id, until a later
  // deployment is live (BB-2).
  const [renames, setRenames] = useState<Record<string, PendingRename>>({});
  // Responses for a service the panel no longer shows are dropped.
  const shownServiceId = useRef<string | undefined>(undefined);
  shownServiceId.current = isOpen ? service?.id : undefined;

  // Reset deploymentId when service changes
  useEffect(() => {
    if (service?.id) {
      setChosenLogId(null);
      setLoadError(null);
      setDeployError(null);
      setSettingsDirty(false);
      setDiscard(null);
      setDeployments([]);
      setLoadedFor(null);
      setActiveTab(initialTab ?? "deployments");
      setDeleteOpen(false);
      setSharing(null);
      setPortAction(null);
    }
  }, [service?.id, initialTab]);

  // Reopening starts on the Deployments tab (or the requested one), so no
  // Connection tab (and no reveal request) is mounted from the old tab state.
  useEffect(() => {
    if (!isOpen) {
      setActiveTab("deployments");
      setChosenLogId(null);
      setSettingsDirty(false);
      setDiscard(null);
    }
    else if (initialTab) setActiveTab(initialTab);
  }, [isOpen, initialTab]);

  const shownId = service?.id;
  const shownType = service?.serviceType;
  useEffect(() => {
    if (!shownId || !shownType || !isOpen || activeTab !== "deployments" || !needsRepo(shownType)) return;
    const id = shownId;
    let live = true;
    getService(id)
      .then((svc) => {
        if (live && svc) setRepoState({ id, hasRepo: canDeploy(svc.serviceType, svc.repoUrl), branch: svc.branch || undefined });
      })
      .catch(() => {
        // Unknown: Deploy stays offered and the API answers repo_url_required.
      });
    return () => {
      live = false;
    };
  }, [shownId, shownType, isOpen, activeTab]);
  const repoBranch = service !== null && repoState?.id === service.id ? repoState.branch : undefined;
  const noRepo = service !== null && needsRepo(service.serviceType) && repoState?.id === service.id && !repoState.hasRepo;

  // Load deployments whenever service changes or panel opens
  useEffect(() => {
    if (service && isOpen) {
      loadDeployments();
    }
  }, [service?.id, isOpen]);

  // Poll deployment status for non-terminal states
  useEffect(() => {
    if (!service || !isOpen) return;

    const hasPendingDeployments = deployments.some((d) => isInProgress(d.status));

    if (!hasPendingDeployments) return;

    const interval = setInterval(() => {
      loadDeployments(false);
    }, 2000);

    return () => clearInterval(interval);
  }, [service?.id, isOpen, deployments]);

  const ownLiveKey = containerKey(pickConnectionDeployment(deployments));
  useEffect(() => {
    if (liveKey && loadedFor !== null && liveKey !== ownLiveKey) void loadDeployments(false);
    // Only a change on the canvas asks; the panel's own rows may be newer.
  }, [liveKey]);

  // Tell the page when this service's newest deployment appears or changes
  // status, or its live container does, so the canvas node status follows (PROD-5).
  const newestKey = deployments[0] ? `${deployments[0].id}:${deployments[0].status}:${ownLiveKey}` : "";
  const onChangedRef = useRef(onDeploymentsChanged);
  useEffect(() => {
    onChangedRef.current = onDeploymentsChanged;
  });
  useEffect(() => {
    if (newestKey) onChangedRef.current?.();
  }, [newestKey]);

  async function loadDeployments(showLoading = true) {
    if (!service) return;
    const requestedFor = service.id;
    if (showLoading) setLoading(true);
    try {
      const data = await apiFetch<Deployment[]>(`/deployments?serviceId=${requestedFor}`);
      if (shownServiceId.current !== requestedFor) return;
      setDeployments(data.sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime()));
      setLoadedFor(requestedFor);
      setLoadError(null);
    } catch (err) {
      if (shownServiceId.current === requestedFor) setLoadError(humanizeApiError(err));
    } finally {
      if (showLoading) setLoading(false);
    }
  }

  async function triggerDeploy() {
    if (!service || startingFor === service.id) return;
    const forService = service.id;
    setStartingFor(forService);
    setDeployError(null);
    try {
      await apiFetch(`/services/${forService}/deploy`, {
        method: "POST",
        body: JSON.stringify(deployRequestBody(service.serviceType))
      });
      if (shownServiceId.current === forService) await loadDeployments(false);
    } catch (err) {
      if (shownServiceId.current === forService) setDeployError(humanizeApiError(err));
    } finally {
      setStartingFor((id) => (id === forService ? null : id));
    }
  }

  // setTargetPort: the explicit PATCH {targetPort} behind the discovery
  // warning's button; the next deploy then skips the port search.
  async function setTargetPort(port: number) {
    if (!service) return;
    const forService = service.id;
    setPortAction({ port, state: "saving" });
    try {
      await updateSettings(forService, { targetPort: port });
      if (shownServiceId.current === forService) setPortAction({ port, state: "saved", text: `Target port set to ${port}. It applies to the next deployment.` });
    } catch (err) {
      if (shownServiceId.current !== forService) return;
      const fe = settingsError(err);
      setPortAction({ port, state: "error", text: fe?.text ?? humanizeApiError(err) });
    }
  }

  const open = isOpen && service !== null;
  // A closed panel stays for its way out, as it was last drawn and out of
  // reach (inert); with reduced motion it goes at once.
  const [phase, setPhase] = useState<"open" | "closing" | "closed">("closed");
  if (open && phase !== "open") setPhase("open");
  if (!open && phase === "open") setPhase(reducedMotion ? "closed" : "closing");
  useEffect(() => {
    if (phase !== "closing") return;
    const t = setTimeout(() => setPhase("closed"), motion.base);
    return () => clearTimeout(t);
  }, [phase]);
  const content = useRef<ReactNode>(null);
  if (open) content.current = renderPanel(service);

  return (
    <>
      {/* The backdrop takes the clicks beside the panel (close it, or open the
          service under the pointer) and leaves the canvas as it is. */}
      {open && (
        <div
          data-testid="panel-backdrop"
          style={{ position: "fixed", inset: 0, zIndex: z.panel }}
          onClick={(e) => {
            const id = onSwitchService ? nodeUnderBackdrop(e.currentTarget, e.clientX, e.clientY) : null;
            leave(id && onSwitchService && id !== service.id ? () => onSwitchService(id) : onClose);
          }}
        />
      )}
      {(open || phase === "closing") && (
        <div
          ref={panelRef}
          role="dialog"
          aria-modal={open}
          aria-labelledby="svc-panel-title"
          inert={!open}
          className={open ? "cp-panel-in" : "cp-panel-out"}
          onKeyDown={onPanelKeyDown}
          style={{
            position: "fixed", top: layout.topBar + layout.panelInset, right: layout.panelInset, bottom: layout.panelInset, zIndex: z.panel + 1,
            width: `min(${layout.panelMax}px, 62vw)`, minWidth: 560, display: "flex", flexDirection: "column", overflow: "hidden",
            background: color.surface, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, boxShadow: shadow.panel,
            fontFamily: font.sans, color: color.text,
          }}
        >
          {content.current}
        </div>
      )}
      <ConfirmDialog
        open={open && discard !== null}
        title="Discard changes?"
        message={`The changes you made in ${activeTab === "env" ? "Variables" : "Settings"} are not saved.`}
        confirmLabel="Discard changes"
        onCancel={() => setDiscard(null)}
        onConfirm={() => {
          setDiscard(null);
          if (discard?.offSite) {
            leaveSite(discard.go);
            return;
          }
          setSettingsDirty(false);
          discard?.go();
        }}
      />
      {open && sharing && mayShare && <ShareDialog workspaceId={workspaceId} target={sharing} onClose={() => setSharing(null)} />}
      {open && deleteOpen && wholeProject && (
        <DeleteServiceDialog
          key={service.id}
          service={service}
          connectedNames={connectedNames}
          onCancel={() => setDeleteOpen(false)}
          // The confirmed delete always updates the canvas, even if this dialog
          // is gone; the panel closes only if it still shows the deleted service.
          onDeleted={() => {
            const id = service.id;
            onDeleted?.(id);
            if (shouldClosePanel(shownServiceId.current, id)) {
              setDeleteOpen(false);
              onClose();
            }
          }}
          onFailed={(message) => onDeleteFailed?.(service.name, message)}
        />
      )}
    </>
  );

  function renderPanel(service: Service) {
    const own = deploymentsOf(service.id, deployments);
    const loaded = loadedFor === service.id;
    const liveDeployment = pickConnectionDeployment(own);
    const status = loaded ? serviceStatus(own) : null;
    const typeLabel = serviceTypeLabel(service.serviceType);
    const tabs: TabItem<PanelTab>[] = isManagedDb(service.serviceType)
      ? [
          { id: "deployments", label: "Deployments" },
          { id: "connection", label: "Connect" },
          { id: "settings", label: "Settings" },
        ]
      : [
          { id: "deployments", label: "Deployments" },
          { id: "env", label: "Variables" },
          { id: "settings", label: "Settings" },
          { id: "logs", label: "Logs" },
        ];
    // Choosing the newest follows it again; an older one stays open whatever
    // is deployed meanwhile (F4).
    // Another role starts a tab again: a shown value or an open form goes.
    const tabKey = `${service.id}-${readOnly}-${wholeProject}`;
    const pickLog = (id: string) => setChosenLogId(id === own[0]?.id ? null : id);

    return (
      <>
        <div style={{ display: "flex", alignItems: "center", gap: 12, padding: "20px 16px 10px 24px", flexShrink: 0 }}>
          <span title={typeLabel} style={{ display: "flex", flexShrink: 0 }}>
            <TypeIcon type={service.serviceType} size={26} />
          </span>
          <h2 id="svc-panel-title" title={service.name} style={{ margin: 0, minWidth: 0, fontSize: fontSize.xl, fontWeight: weight.semibold, lineHeight: 1.35, letterSpacing: "-0.01em", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{service.name}</h2>
          <span className="sr-only">{typeLabel}</span>
          {status && <StatusBadge variant="dot" tone={status.tone} label={status.label} style={{ flexShrink: 0, marginLeft: 4 }} />}
          {readOnly && <Badge style={{ flexShrink: 0 }}>View only</Badge>}
          {mayShare && <Button size="sm" data-testid="share-service" icon={<ShareIcon size={14} />} aria-haspopup="dialog" onClick={() => setSharing({ type: "service", id: service.id, name: service.name, place: projectName })} style={{ marginLeft: "auto", flexShrink: 0 }}>Share</Button>}
          <IconButton label="Close panel" tooltipSide="bottom" icon={<CloseIcon />} data-autofocus onClick={() => leave(onClose)} style={{ marginLeft: mayShare ? 0 : "auto" }} />
        </div>

        {!readOnly && (isLegacyBuildType(service.serviceType) || convertedId === service.id) && (
          <ConvertBanner
            key={service.id}
            service={service}
            onConverted={() => {
              setConvertedId(service.id);
              onConverted?.(service.id);
            }}
            onDeploy={async () => {
              await triggerDeploy();
              // VER-OBS-2: the banner goes once the deploy is queued (the
              // service is app now, so only convertedId kept it).
              setConvertedId(null);
              showTab("deployments");
            }}
          />
        )}

        <Tabs label="Service sections" idPrefix="svc" testIdPrefix="tab-" items={tabs} value={activeTab} onChange={showTab} />

        <TabPanel idPrefix="svc" value={activeTab} style={{ position: "relative", flex: 1, minHeight: 0, overflow: "auto" }}>
          {activeTab === "deployments" ? (
            <DeploymentsTab
              key={service.id}
              serviceType={service.serviceType}
              branch={repoBranch}
              deployments={own}
              loaded={loaded}
              loadError={loadError}
              deployError={deployError}
              starting={startingFor === service.id}
              blocked={deployBlocked}
              noRepo={noRepo}
              readOnly={readOnly}
              onDeploy={() => void triggerDeploy()}
              onRetry={() => {
                setLoadError(null);
                void loadDeployments();
              }}
              onOpenSettings={() => setActiveTab("settings")}
              onViewLogs={(id) => {
                pickLog(id);
                setActiveTab("logs");
              }}
              onShare={mayShare ? (d, title) => setSharing({ type: "deployment", id: d.id, name: title, place: `${service.name} in ${projectName}` }) : undefined}
              onSetTargetPort={(p) => void setTargetPort(p)}
              portAction={portAction}
            />
          ) : activeTab === "env" ? (
            <VariablesTab key={tabKey} viewOnly={readOnly} changeable={changeable} partial={!canSee(projectRole)} serviceId={service.id} serviceType={service.serviceType} projectId={projectId} onDirtyChange={setSettingsDirty} />
          ) : activeTab === "settings" ? (
            <ServiceSettingsTab
              key={tabKey}
              viewOnly={readOnly}
              serviceOnly={!readOnly && !wholeProject}
              projectId={projectId}
              service={service}
              latestBuildInfo={own.find((d) => d.buildInfo)?.buildInfo}
              publicUrl={liveDeployment?.runtimeUrl ?? null}
              initialPreview={presetDetect ?? null}
              onRenamed={onRenamed}
              onDelete={!wholeProject ? undefined : () => setDeleteOpen(true)}
              onDirtyChange={setSettingsDirty}
              deployments={own}
              onLeave={leave}
              runningSlug={pendingRunningSlug(renames[service.id], own)}
              onSlugRenamed={(oldSlug) => setRenames((prev) => ({ ...prev, [service.id]: noteRename(prev[service.id], oldSlug, loaded ? own : null, Date.now()) }))}
            />
          ) : activeTab === "connection" ? (
            <ConnectTab key={tabKey} viewOnly={readOnly} serviceId={service.id} deployments={own} loading={loading} />
          ) : (
            <LogsTab key={service.id} deployments={own} loaded={loaded} shownId={shownLogId(chosenLogId, own)} onPick={pickLog} serviceType={service.serviceType} branch={repoBranch} />
          )}
        </TabPanel>
        <div role="status" className="sr-only">{announcement}</div>
      </>
    );
  }
}
