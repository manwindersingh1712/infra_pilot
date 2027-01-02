import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import {
  ConnectionLineType, Panel, ReactFlow, addEdge, useEdgesState, useNodesState,
  type Connection, type Node, type ReactFlowInstance,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { ShareDialog } from "../components/access/ShareDialog";
import { SharedDeploymentList } from "../components/access/SharedDeploymentList";
import { AppShell } from "../components/AppShell";
import { EmptyArt } from "../components/brand/EmptyArt";
import { ArrangeIcon, BracesIcon, CanvasIcon, CopyIcon, DatabaseIcon, EmptyServiceIcon, EyeIcon, FitIcon, GitHubMark, ImageIcon, LinkIcon, PlusIcon, ProjectsIcon, ShareIcon, SignOutIcon } from "../components/brand/icons";
import { CanvasControls } from "../components/canvas/CanvasControls";
import { CanvasSkeleton } from "../components/canvas/CanvasSkeleton";
import { ChartGrid } from "../components/canvas/ChartBackground";
import { CompassRose } from "../components/canvas/CompassRose";
import { FlightPathEdge, type FlightEdgeType } from "../components/canvas/FlightPathEdge";
import { SuggestionCard } from "../components/canvas/SuggestionCard";
import { usePageVisible } from "../components/canvas/usePageVisible";
import type { Command } from "../components/CommandPalette";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { useGitHub } from "../hooks/useGitHub";
import { NewServiceMenu, type NewServiceStart } from "../components/NewServiceMenu";
import { ServiceDetailsPanel, type PanelTab } from "../components/ServiceDetailsPanel";
import { ServiceNode, type ServiceNodeType } from "../components/ServiceNode";
import { SharedVariablesDialog } from "../components/SharedVariablesDialog";
import { TypeIcon } from "../components/TypeIcon";
import { Button } from "../components/ui/Button";
import { EmptyState, ErrorState } from "../components/ui/states";
import { useToast } from "../components/ui/toast";
import { usePrefersReducedMotion } from "../hooks/usePrefersReducedMotion";
import { useSharedDeployments } from "../hooks/useSharedDeployments";
import { selectWorkspace } from "../hooks/useWorkspaces";
import { canvasNote, roleOnService } from "../lib/access";
import { ApiError, apiFetch, humanizeApiError, listProjects, listServices, logout, onRoleForbidden } from "../lib/api";
import { dropInvite } from "../lib/invite";
import type { Project } from "../lib/projectsView";
import { canEdit, canManage, canSee } from "../lib/workspaces";
import { CARD_FOOTPRINT, CARD_HEIGHT, CARD_WIDTH, VOLUME_STRIP_HEIGHT, freeSlotNear, initialView, newServiceOverlaps, panForPanel, type Rect } from "../lib/canvasLayout";
import { CardPlaces, type Point } from "../lib/cardPlaces";
import { flightsOf, mergeDeployments, needsOwnDeployments, nodeView, type CanvasDeployment, type NodeView } from "../lib/canvasStatus";
import type { DetectResult } from "../lib/detect";
import {
  ENV_CHANGED_EVENT, parseSuggestions, suggestionDoneText, suggestionKeptText, suggestionSameText, suggestionStep, type Suggestion,
} from "../lib/references";
import { DELETING_NOTICE, MANAGED_DB_TYPES, connectedServiceNames, deleteFailedNotice, isManagedDb, pickConnectionDeployment, serviceTypeLabel } from "../lib/serviceActions";
import { containerKey } from "../lib/containerState";
import { StageNews } from "../lib/stageNews";
import { color, font, fontSize, layout, radius, shadow } from "../lib/theme";
import type { LeaveGuard } from "../components/github/ConnectGitHub";

// The zoom floor, for Fit all and the zoom controls: 0.2 fits about ten
// services in a laptop-sized canvas (Part 2 gate PROD-2).
const MIN_ZOOM = 0.2;
// How often the statuses are read while something deploys (F6).
const POLL_MS = 3000;
// A container can stop without any deployment.
const IDLE_POLL_MS = 30_000;

const nodeTypes = { service: ServiceNode };
const edgeTypes = { flight: FlightPathEdge };

// React Flow's own help text names keys that do something else here.
const ARIA_LABELS = {
  "node.a11yDescription.default": "Press Enter to open the service. The arrow keys move the selected service.",
  "node.a11yDescription.keyboardDisabled": "Press Enter to open the service.",
  "edge.a11yDescription.default": "Press Enter to select the connection, then Delete to remove it.",
};
// A viewer moves and removes nothing.
const VIEWER_ARIA_LABELS = {
  "node.a11yDescription.default": "Press Enter to open the service.",
  "node.a11yDescription.keyboardDisabled": "Press Enter to open the service.",
  "edge.a11yDescription.default": "A connection between two services.",
};

const NO_ROLES: ReadonlyMap<string, string> = new Map();
// The canvas does not say the user's role on a service; the list does.
const readRoles = async (projectId: string): Promise<ReadonlyMap<string, string>> => new Map((await listServices(projectId)).map((s) => [s.id, s.role ?? ""]));

const UNKNOWN_VIEW: NodeView = { label: "Status unknown", tone: "neutral", deploying: false, host: null };

interface Service {
  id: string;
  name: string;
  serviceType: string;
  positionX: number;
  positionY: number;
  deploymentCount: number;
}

interface ConnectionData {
  id: string;
  sourceId: string;
  targetId: string;
  label?: string | null;
}

interface ProjectCanvasPageProps {
  projectId: string;
  onBack: () => void;
}

// React Flow hears its keys on the document, so it asks here first: behind an
// open panel, dialog, palette or menu the Delete key belongs to that surface.
const canvasHasKeys = () => document.querySelector('[aria-modal="true"], [role="menu"]') === null;

// Server sentences ("Connection already exists") may lack a final period.
const sentence = (t: string) => (/[.!?]$/.test(t) ? t : `${t}.`);

export function ProjectCanvasPage({ projectId, onBack }: ProjectCanvasPageProps) {
  const [project, setProject] = useState<Project | null>(null);
  const projectName = project?.name ?? "";
  // What the screen offers; the server checks every request itself.
  const editable = canEdit(project?.role);
  // For someone below project member: their role on each service, which can
  // be higher than the one on the project.
  const [serviceRoles, setServiceRoles] = useState<ReadonlyMap<string, string>>(new Map());
  const roleOf = useCallback((id: string) => roleOnService(project?.role, serviceRoles.get(id)), [project, serviceRoles]);
  const [sharing, setSharing] = useState(false);
  const [services, setServices] = useState<Service[]>([]);
  const [connections, setConnections] = useState<ConnectionData[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [isCreateModalOpen, setIsCreateModalOpen] = useState(false);
  // A new key per opening starts the menu at the asked step.
  const [menuStart, setMenuStart] = useState<{ key: number; start?: NewServiceStart }>({ key: 0 });
  const [selectedService, setSelectedService] = useState<Service | null>(null);
  const flowRef = useRef<ReactFlowInstance<ServiceNodeType, FlightEdgeType> | null>(null);
  const github = useGitHub();
  const addButton = useRef<HTMLButtonElement>(null);
  const [addAnchor, setAddAnchor] = useState<{ top: number; right: number } | undefined>(undefined);
  const panelLeave = useRef<LeaveGuard | null>(null);
  const canvasBoxRef = useRef<HTMLDivElement | null>(null);
  const [isPanelOpen, setIsPanelOpen] = useState(false);
  // The tab the panel opens on (the New flow's "Open Settings").
  const [panelTab, setPanelTab] = useState<PanelTab | undefined>(undefined);
  // The New flow's detect result, handed to that service's Settings tab
  // (VER-OBS-2), so repo-file locks show without a second preview.
  const [presetDetect, setPresetDetect] = useState<{ serviceId: string; result: DetectResult } | null>(null);
  // The caller's newest deployments (GET /deployments, 50), for the nodes'
  // status (PROD-5); null until the first answer. A service they say too
  // little about is asked for on its own, once.
  const [recent, setRecent] = useState<CanvasDeployment[] | null>(null);
  const [recentFailed, setRecentFailed] = useState(false);
  const [older, setOlder] = useState<Record<string, CanvasDeployment[] | "failed">>({});
  const olderAsked = useRef(new Set<string>());
  const deploymentSeq = useRef(0);
  const loadSeq = useRef(0);
  const places = useRef(new CardPlaces());
  // The cards whose place is being saved.
  const placing = useRef(new Set<string>());
  // The service whose panel is open or about to open.
  const panelFor = useRef<string | null>(null);
  // Some services are outside the view the canvas opened with.
  const [partialView, setPartialView] = useState(false);
  const [arrangeOpen, setArrangeOpen] = useState(false);
  const [arranging, setArranging] = useState(false);
  const [projects, setProjects] = useState<{ id: string; name: string }[]>([]);
  const toast = useToast();
  const navigate = useNavigate();
  const visible = usePageVisible();
  const reduced = usePrefersReducedMotion();
  const moveMs = reduced ? 0 : 300;
  // Plan 4 P2-6: the project's shared variables screen, and the variable the
  // canvas offers after an app is connected to a database.
  const [sharedOpen, setSharedOpen] = useState(false);
  const [suggestion, setSuggestion] = useState<Suggestion | null>(null);
  const [applyingSuggestion, setApplyingSuggestion] = useState(false);
  // The card's second state: the key exists with another value; Replace or
  // Keep, focus on Keep (P2-6 re-review RR-2, instead of window.confirm).
  const [suggestionAsk, setSuggestionAsk] = useState(false);

  const fail = useCallback((title: string, detail?: string) => toast({ tone: "danger", title, detail }), [toast]);
  const notify = (title: string) => toast({ title, durationMs: 9000 });

  function dismissSuggestion(kept = false, s?: Suggestion) {
    setSuggestion(null);
    setSuggestionAsk(false);
    if (kept && s) notify(suggestionKeptText(s));
  }

  async function acceptSuggestion(s: Suggestion, replace = false) {
    setApplyingSuggestion(true);
    try {
      // STAFF-6: the POST is an upsert, and the key may have been set since
      // the connection was made (another tab, the Variables tab): ask first.
      if (!replace) {
        const current = await apiFetch<{ key: string; value: string; reference?: boolean }[]>(`/services/${s.serviceId}/env`);
        const step = suggestionStep(current, s);
        if (step === "same") {
          dismissSuggestion();
          notify(suggestionSameText(s));
          return;
        }
        if (step === "ask") {
          setSuggestionAsk(true);
          return;
        }
      }
      await apiFetch(`/services/${s.serviceId}/env`, { method: "POST", body: JSON.stringify({ key: s.key, value: s.value }) });
      dismissSuggestion();
      notify(suggestionDoneText(s));
      // PROD-6: an open Variables tab of that service reloads.
      window.dispatchEvent(new CustomEvent(ENV_CHANGED_EVENT, { detail: s.serviceId }));
    } catch (err) {
      dismissSuggestion();
      fail(`Could not add ${s.key}`, sentence(humanizeApiError(err)));
    } finally {
      setApplyingSuggestion(false);
    }
  }

  // Load project and canvas data
  useEffect(() => {
    void loadCanvasData();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per project
  }, [projectId]);

  // The project's workspace becomes the current one: the top bar, GitHub and
  // the palette's "Go to" list (without it only "All projects" is offered)
  // belong to it.
  const workspaceId = project?.workspaceId;
  useEffect(() => {
    if (workspaceId === undefined) return;
    selectWorkspace(workspaceId);
    let live = true;
    listProjects(workspaceId).then((list) => live && setProjects(list), () => undefined);
    return () => {
      live = false;
    };
  }, [workspaceId]);

  // The user's role can change, and their access can end, while the page is
  // open. The project is read again when the server refused something, and now
  // and then with the statuses.
  const checkAccess = useCallback(async () => {
    try {
      const fresh = await apiFetch<Project>(`/projects/${projectId}`);
      setProject((prev) => (JSON.stringify(prev) === JSON.stringify(fresh) ? prev : fresh));
      if (canEdit(fresh.role)) return;
      // What single services give changes without the project's role.
      const seq = loadSeq.current;
      const [canvas, roles] = await Promise.all([apiFetch<{ services: Service[]; connections: ConnectionData[] }>(`/projects/${projectId}/canvas`), readRoles(projectId)]);
      if (seq !== loadSeq.current) return;
      setServiceRoles((prev) => (JSON.stringify([...prev]) === JSON.stringify([...roles]) ? prev : roles));
      const known = (list: Service[]) => list.map((s) => s.id).sort().join();
      setServices((prev) => (known(prev) === known(canvas.services) ? prev : places.current.overlay(canvas.services, seq)));
      setConnections((prev) => (JSON.stringify(prev) === JSON.stringify(canvas.connections) ? prev : canvas.connections));
      if (panelFor.current !== null && !canvas.services.some((s) => s.id === panelFor.current)) {
        closePanelRef.current();
        toast({ tone: "warning", title: "That service is no longer available to you" });
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setError(humanizeApiError(err));
    }
  }, [projectId, toast]);
  useEffect(() => onRoleForbidden(() => void checkAccess()), [checkAccess]);

  // background=true is a refresh while the page is already showing: it must
  // not swap the page for the loader or the error screen, because that would
  // unmount open dialogs (Create Service keeps its state across a refresh).
  // It answers the services also when a newer load took over, so that the
  // caller can go on; only the state is the newer one's to write.
  async function loadCanvasData(background = false): Promise<Service[] | null> {
    if (!projectId) return null;
    // Only the newest request may write state: an older response that arrives
    // late must not bring back a node that was just deleted.
    const seq = ++loadSeq.current;
    let loaded: Service[] | null = null;
    if (!background) {
      setLoading(true);
      setError(null);
    }

    try {
      const project = await apiFetch<Project>(`/projects/${projectId}`);
      if (seq === loadSeq.current) setProject(project);

      // Load canvas data
      const [canvas, roles] = await Promise.all([
        apiFetch<{ services: Service[]; connections: ConnectionData[] }>(`/projects/${projectId}/canvas`),
        canEdit(project.role) ? NO_ROLES : readRoles(projectId),
      ]);
      loaded = places.current.overlay(canvas.services, seq);
      if (seq !== loadSeq.current) return loaded;
      setServiceRoles(roles);
      setServices(loaded);
      setConnections(canvas.connections);
      void loadDeployments(canvas.services);

      // Auto-open create modal if no services exist
      if (!background && canvas.services.length === 0 && canEdit(project.role)) {
        openMenu();
      }
    } catch (err) {
      if (seq !== loadSeq.current) return null;
      // Gone, or the user was removed: there is nothing left to show.
      if (background && !(err instanceof ApiError && err.status === 404)) {
        fail("Could not refresh the canvas", sentence(humanizeApiError(err)));
      } else {
        setError(humanizeApiError(err));
      }
    } finally {
      // A superseded request leaves the loader to the newer one.
      if (!background && seq === loadSeq.current) setLoading(false);
    }
    return loaded;
  }

  // New services start at (0, 0). The canvas moves a new node to the free
  // grid slot closest to the centre of what the user is looking at (never on
  // top of another node) and scrolls it into view (Part 2 gate PROD-2/UI-3).
  // Without a canvas instance it falls back to the API auto-layout when the
  // new node overlaps another. Everything here is a background refresh.
  async function handleServiceCreated(serviceId: string) {
    const loaded = await loadCanvasData(true);
    if (!projectId) return;
    const flow = flowRef.current;
    const box = canvasBoxRef.current?.getBoundingClientRect();
    if (flow && box && box.width > 0) {
      const center = flow.screenToFlowPosition({ x: box.left + box.width / 2, y: box.top + box.height / 2 });
      const others = loaded ?? flow.getNodes().map((n) => ({ id: n.id, positionX: n.position.x, positionY: n.position.y }));
      const slot = freeSlotNear(others, serviceId, center);
      void placeCard(serviceId, slot, "Could not save the place of the new service");
      // An opening panel brings its service into view itself.
      if (panelFor.current !== serviceId) void flow.setCenter(slot.x + CARD_WIDTH / 2, slot.y + CARD_FOOTPRINT.height / 2, { zoom: flow.getZoom(), duration: moveMs });
      return;
    }
    if (!loaded) return;
    if (!newServiceOverlaps(loaded, serviceId)) return;
    try {
      await apiFetch(`/projects/${projectId}/canvas/auto-layout`, { method: "POST" });
    } catch (err) {
      fail("Could not arrange the new service", `${sentence(humanizeApiError(err))} Drag it to where you want it.`);
      return;
    }
    await loadCanvasData(true);
  }

  // loadDeployments reads the statuses. A failure keeps what is shown; the
  // next poll, or the next look at the tab, tries again. again: a service that
  // only its own list knows is asked for once more.
  async function loadDeployments(of: Service[] = services, again = false) {
    const seq = ++deploymentSeq.current;
    let list: CanvasDeployment[];
    try {
      list = await apiFetch<CanvasDeployment[]>("/deployments");
    } catch {
      if (seq === deploymentSeq.current) setRecentFailed(true);
      return;
    }
    if (seq !== deploymentSeq.current) return;
    setRecentFailed(false);
    // An unchanged answer draws nothing.
    setRecent((prev) => (prev && JSON.stringify(prev) === JSON.stringify(list) ? prev : list));
    for (const s of of) {
      if ((olderAsked.current.has(s.id) && !again) || !needsOwnDeployments(s.deploymentCount, list.filter((d) => d.serviceId === s.id))) continue;
      olderAsked.current.add(s.id);
      const own = await apiFetch<CanvasDeployment[]>(`/deployments?serviceId=${encodeURIComponent(s.id)}`).catch(() => "failed" as const);
      setOlder((prev) => {
        const had = prev[s.id];
        if (had && (own === "failed" || JSON.stringify(had) === JSON.stringify(own))) return prev;
        return { ...prev, [s.id]: own };
      });
    }
  }

  function openMenu(start?: NewServiceStart, anchor?: { top: number; right: number }) {
    setAddAnchor(anchor);
    setMenuStart((prev) => ({ key: prev.key + 1, start }));
    setIsCreateModalOpen(true);
  }

  // openServiceSettings opens the panel of a (possibly just created) service
  // on its Settings tab.
  async function openServiceSettings(serviceId: string, result?: DetectResult) {
    setPresetDetect(result ? { serviceId, result } : null);
    panelFor.current = serviceId;
    let found = services.find((s) => s.id === serviceId);
    if (!found) found = (await loadCanvasData(true))?.find((s) => s.id === serviceId);
    if (!found) {
      panelFor.current = null;
      return;
    }
    setPanelTab("settings");
    setSelectedService(found);
    setIsPanelOpen(true);
  }

  // Every deployment of a service that is known.
  const rowsOf = useCallback((id: string) => {
    const own = older[id];
    return mergeDeployments((recent ?? []).filter((d) => d.serviceId === id), Array.isArray(own) ? own : []);
  }, [recent, older]);

  // Each service's status line; null while it is not known yet.
  const views = useMemo(() => {
    const map = new Map<string, NodeView | null>();
    for (const s of services) {
      const listed = (recent ?? []).filter((d) => d.serviceId === s.id);
      const own = older[s.id];
      const waiting = recent === null || (own === undefined && needsOwnDeployments(s.deploymentCount, listed));
      if (waiting) map.set(s.id, recentFailed && recent === null ? UNKNOWN_VIEW : null);
      else if (own === "failed" && needsOwnDeployments(s.deploymentCount, listed)) map.set(s.id, UNKNOWN_VIEW);
      else map.set(s.id, nodeView(s.serviceType, rowsOf(s.id)));
    }
    return map;
  }, [services, recent, recentFailed, older, rowsOf]);
  const deployingKey = services.filter((s) => views.get(s.id)?.deploying).map((s) => s.id).join(",");

  // F6: poll fast only while a service of this project deploys, slowly
  // otherwise, and never while the tab is hidden; coming back to the tab reads the statuses once.
  const loadDeploymentsRef = useRef(loadDeployments);
  useEffect(() => {
    loadDeploymentsRef.current = loadDeployments;
  });
  // UI-9: each stage of a deployment is said once. An open panel is modal, so
  // it says them itself: a screen reader may ignore the page behind it.
  const stageNews = useRef(new StageNews());
  const [said, setSaid] = useState<{ text: string; inPanel: boolean }>({ text: "", inPanel: false });
  useEffect(() => {
    if (recent === null) return;
    const known = services.filter((s) => views.get(s.id) && views.get(s.id) !== UNKNOWN_VIEW);
    const news = stageNews.current.look(known.map((s) => ({ id: s.id, name: s.name, deployments: rowsOf(s.id) })));
    if (news.length > 0) setSaid({ text: news.join(", "), inPanel: panelFor.current !== null });
  }, [services, recent, rowsOf, views]);
  const busy = deployingKey !== "";
  useEffect(() => {
    if (!busy || !visible) return;
    const t = setInterval(() => void loadDeploymentsRef.current(), POLL_MS);
    return () => clearInterval(t);
  }, [busy, visible]);
  useEffect(() => {
    if (!visible) return;
    const t = setInterval(() => {
      void loadDeploymentsRef.current(undefined, true);
      void checkAccess();
    }, IDLE_POLL_MS);
    return () => clearInterval(t);
  }, [visible, checkAccess]);
  useEffect(() => {
    const onShown = () => document.visibilityState === "visible" && void loadDeploymentsRef.current(undefined, true);
    document.addEventListener("visibilitychange", onShown);
    return () => document.removeEventListener("visibilitychange", onShown);
  }, []);

  const volumes = useMemo(
    () => new Set(services.filter((s) => isManagedDb(s.serviceType) && (s.deploymentCount > 0 || (recent ?? []).some((d) => d.serviceId === s.id))).map((s) => s.id)),
    [services, recent],
  );
  const rectOf = (s: Service): Rect => ({ x: s.positionX, y: s.positionY, width: CARD_WIDTH, height: CARD_HEIGHT + (volumes.has(s.id) ? VOLUME_STRIP_HEIGHT : 0) });

  const initialNodes: ServiceNodeType[] = useMemo(() => services.map((s) => {
    const view = views.get(s.id) ?? null;
    return {
      id: s.id,
      type: "service",
      position: { x: s.positionX, y: s.positionY },
      draggable: canEdit(roleOf(s.id)),
      // The Delete key removes connections, never a service.
      deletable: false,
      ariaLabel: [s.name, serviceTypeLabel(s.serviceType), view?.label].filter(Boolean).join(", "),
      data: {
        name: s.name,
        serviceType: s.serviceType,
        view,
        volume: volumes.has(s.id),
      },
    };
  }), [services, views, volumes, roleOf]);

  const initialEdges: FlightEdgeType[] = useMemo(() => {
    const flights = flightsOf(connections, new Set(deployingKey.split(",")));
    const nameOf = (id: string) => services.find((s) => s.id === id)?.name ?? "a service";
    return connections.map((c) => {
      const name = `Connection from ${nameOf(c.sourceId)} to ${nameOf(c.targetId)}`;
      return { id: c.id, source: c.sourceId, target: c.targetId, type: "flight", ariaLabel: name, deletable: editable, data: { name: `connection from ${nameOf(c.sourceId)} to ${nameOf(c.targetId)}`, flight: flights.get(c.id) ?? null, text: c.label ?? null } };
    });
  }, [connections, deployingKey, services, editable]);

  const [nodes, setNodes, onNodesChange] = useNodesState(initialNodes);
  const [edges, setEdges, onEdgesChange] = useEdgesState(initialEdges);

  // New data keeps what React Flow knows about a node or edge: its size, the
  // selection, and a drag that is under way while the statuses are polled.
  const placedAt = useRef(new Map<string, Point>());
  useEffect(() => {
    const before = placedAt.current;
    placedAt.current = new Map(initialNodes.map((n) => [n.id, n.position]));
    setNodes((prev) => {
      const known = new Map(prev.map((n) => [n.id, n]));
      return initialNodes.map((n) => {
        const old = known.get(n.id);
        const was = before.get(n.id);
        // Not moved by this data: the arrow keys may be moving it right now.
        const same = was !== undefined && was.x === n.position.x && was.y === n.position.y;
        return old ? { ...old, ...n, position: old.dragging || same ? old.position : n.position } : n;
      });
    });
  }, [initialNodes, setNodes]);

  useEffect(() => {
    setEdges((prev) => {
      const known = new Map(prev.map((e) => [e.id, e]));
      return initialEdges.map((e) => ({ ...known.get(e.id), ...e }));
    });
  }, [initialEdges, setEdges]);

  // Opening the panel moves the view, never the zoom, so that the service is
  // in the part of the canvas the panel leaves free. Closing it moves nothing.
  const openId = isPanelOpen ? selectedService?.id : undefined;
  useEffect(() => {
    if (!openId) return;
    setNodes((ns) => ns.map((n) => (!!n.selected === (n.id === openId) ? n : { ...n, selected: n.id === openId })));
    setEdges((es) => (es.some((e) => e.selected) ? es.map((e) => (e.selected ? { ...e, selected: false } : e)) : es));
    let settle: number | undefined;
    const frame = requestAnimationFrame(() => {
      const flow = flowRef.current;
      const box = canvasBoxRef.current?.getBoundingClientRect();
      const node = flow?.getNode(openId);
      if (!flow || !box || !node) return;
      const panel = document.querySelector<HTMLElement>('[role="dialog"][aria-labelledby="svc-panel-title"]');
      const panelWidth = panel?.offsetWidth ?? Math.min(window.innerWidth * 0.6, layout.panelMax);
      const v = flow.getViewport();
      const card = {
        x: node.position.x * v.zoom + v.x, y: node.position.y * v.zoom + v.y,
        width: (node.measured?.width ?? CARD_WIDTH) * v.zoom, height: (node.measured?.height ?? CARD_HEIGHT) * v.zoom,
      };
      const move = panForPanel(card, { width: box.width, height: box.height }, panelWidth - (window.innerWidth - box.right));
      if (!move) return;
      const target = { x: v.x + move.dx, y: v.y + move.dy, zoom: v.zoom };
      void flow.setViewport(target, { duration: moveMs });
      // An interrupted animation would leave the service under the panel. The
      // panel covers the canvas, so this never fights a move of the user.
      settle = window.setTimeout(() => {
        const now = flow.getViewport();
        if (Math.abs(now.x - target.x) > 1 || Math.abs(now.y - target.y) > 1) void flow.setViewport(target);
      }, moveMs + 200);
    });
    return () => {
      cancelAnimationFrame(frame);
      window.clearTimeout(settle);
    };
  }, [openId, moveMs, setNodes, setEdges]);

  function fitAll() {
    setPartialView(false);
    void flowRef.current?.fitView({ padding: 0.15, minZoom: MIN_ZOOM, maxZoom: 1, duration: moveMs });
  }

  async function arrange() {
    setArrangeOpen(false);
    setArranging(true);
    try {
      await apiFetch(`/projects/${projectId}/canvas/auto-layout`, { method: "POST" });
      places.current.clear();
      await loadCanvasData(true);
      // Once React Flow has the new positions.
      requestAnimationFrame(() => requestAnimationFrame(fitAll));
    } catch (err) {
      fail("Could not arrange the services", sentence(humanizeApiError(err)));
    } finally {
      setArranging(false);
    }
  }

  // placeCard puts a card somewhere and then saves it. The card is there from
  // the start, whatever the statuses or a reload bring meanwhile, and it stays
  // there when the save fails. A card moved again during its save is saved once
  // more, at its newest place.
  const placeCard = useCallback(async (id: string, at: Point, failed = "The new position is not saved") => {
    places.current.move(id, at);
    setServices((prev) => prev.map((s) => (s.id === id ? { ...s, positionX: at.x, positionY: at.y } : s)));
    if (placing.current.has(id)) return;
    placing.current.add(id);
    try {
      for (let next: Point | undefined = at; next; ) {
        const sent: Point = next;
        let error: unknown = null;
        try {
          await apiFetch(`/services/${id}/position`, { method: "POST", body: JSON.stringify({ positionX: sent.x, positionY: sent.y }) });
        } catch (err) {
          error = err;
        }
        next = places.current.at(id);
        if (next !== sent) continue;
        if (!error) places.current.saved(id, loadSeq.current);
        else fail(failed, `${sentence(humanizeApiError(error))} The card stays here until you reload. Move it to try again.`);
        return;
      }
    } finally {
      placing.current.delete(id);
    }
  }, [fail]);
  // saveMoved saves the cards that are not where the services say: every
  // selected card moves with a dragged one, or with the arrow keys.
  function saveMoved(moved: Node[]) {
    for (const n of moved) {
      if (!canEdit(roleOf(n.id))) continue;
      const s = services.find((x) => x.id === n.id);
      if (s && (s.positionX !== n.position.x || s.positionY !== n.position.y)) void placeCard(n.id, n.position);
    }
  }

  // The keyboard on a focused node: Enter or Space opens it; React Flow moves
  // it with the arrow keys, and the new place is saved on release.
  const focusedNodeId = (e: KeyboardEvent) => (e.target instanceof HTMLElement && e.target.classList.contains("react-flow__node") ? e.target.dataset.id ?? null : null);
  function onCanvasKeyDown(e: KeyboardEvent) {
    const id = focusedNodeId(e);
    if (!id || (e.key !== "Enter" && e.key !== " ") || e.repeat) return;
    e.preventDefault();
    void openServicePanel(id);
  }
  function onCanvasKeyUp(e: KeyboardEvent) {
    if (focusedNodeId(e) && e.key.startsWith("Arrow")) saveMoved(flowRef.current?.getNodes() ?? []);
  }

  // A project of which the user sees only parts, and none of its services.
  const partly = project !== null && !canSee(project.role);
  const { shared, error: sharedError } = useSharedDeployments(partly && !loading && services.length === 0, 0);
  const alone = shared?.deployments.filter((d) => d.service.projectId === projectId) ?? [];
  const note = canvasNote(project?.role, services.map((s) => roleOf(s.id)));
  const movable = services.some((s) => canEdit(roleOf(s.id)));
  // What the user may reference from a variable: null is everything.
  const changeable = useMemo(() => (editable ? null : new Set(services.filter((s) => canEdit(roleOf(s.id))).map((s) => s.id))), [editable, services, roleOf]);

  const closePanelRef = useRef(closePanel);
  useEffect(() => {
    closePanelRef.current = closePanel;
  });
  function closePanel() {
    panelFor.current = null;
    setSaid({ text: "", inPanel: false });
    setIsPanelOpen(false);
    setSelectedService(null);
    setPanelTab(undefined);
  }

  // openServicePanel opens (or switches to) the panel of a clicked node. A
  // node that is not in the list (the list is reloading, or the service was
  // just deleted) closes the shown panel and reloads the canvas: the panel
  // opens if the service exists, else its node is gone (BB-6).
  async function openServicePanel(serviceId: string) {
    let found = services.find((s) => s.id === serviceId);
    if (!found) {
      closePanel();
      found = (await loadCanvasData(true))?.find((s) => s.id === serviceId);
      if (!found) return;
    }
    panelFor.current = serviceId;
    setPanelTab(undefined);
    setSelectedService(found);
    setIsPanelOpen(true);
  }

  // Create connection between services
  const onConnect = useCallback(
    async (connection: Connection) => {
      if (!connection.source || !connection.target) return;

      // Optimistically add edge
      const newEdge: FlightEdgeType = {
        id: `temp-${Date.now()}`,
        source: connection.source,
        target: connection.target,
        type: "flight",
        // Not on the server yet, so there is nothing to delete.
        deletable: false,
        data: { name: "connection", flight: null, text: null },
      };
      setEdges(eds => addEdge(newEdge, eds));

      try {
        const saved = await apiFetch<ConnectionData>(
          "/services/connections",
          {
            method: "POST",
            body: JSON.stringify({ sourceId: connection.source, targetId: connection.target })
          }
        );
        setConnections(prev => [...prev, saved]);
        setSuggestionAsk(false);
        setSuggestion(parseSuggestions(saved)[0] ?? null);
        setEdges(eds => eds.filter(e => e.id !== newEdge.id));
      } catch (err) {
        setEdges(eds => eds.filter(e => e.id !== newEdge.id));
        console.error("Failed to create connection:", err);
        fail("Could not connect the services", sentence(humanizeApiError(err)));
      }
    },
    [setEdges, fail]
  );

  // Delete connection
  const onEdgesDelete = useCallback(
    async (deletedEdges: FlightEdgeType[]) => {
      for (const edge of deletedEdges) {
        try {
          await apiFetch(`/services/connections/${edge.id}`, { method: "DELETE" });
          setConnections(prev => prev.filter(c => c.id !== edge.id));
        } catch (err) {
          if (err instanceof ApiError && err.status === 404) {
            // Already gone on the server: the removal the user asked for holds.
            setConnections(prev => prev.filter(c => c.id !== edge.id));
            continue;
          }
          console.error("Failed to delete connection:", err);
          // React Flow already removed the edge locally; put it back.
          setEdges(eds => (eds.some(e => e.id === edge.id) ? eds : [...eds, edge]));
          fail("Could not delete the connection", sentence(humanizeApiError(err)));
        }
      }
    },
    [setEdges, fail]
  );

  // leavePanel runs something that leaves the open service (another service, a
  // new one, another page) through the panel's "Discard changes?" guard. The
  // panel provides the guard in panelLeave; a closed panel has nothing to lose.
  // Node clicks beside an open panel reach its backdrop, which has the guard.
  function leavePanel(go: () => void, offSite = false) {
    if (isPanelOpen && panelLeave.current) panelLeave.current(go, offSite);
    else go();
  }

  async function copyId(what: string, id: string) {
    try {
      await navigator.clipboard.writeText(id);
      toast({ tone: "success", title: `${what} copied` });
    } catch {
      fail(`Could not copy the ${what.toLowerCase()}`, id);
    }
  }

  // The ⌘K palette. Nothing here deploys or deletes, and no variable value
  // appears: a mistyped Enter changes nothing that runs.
  const creating: Command[] = [
    ...(github.configured && !github.guest ? [{ id: "new-github", group: "Create", label: "New service from a GitHub repository", keywords: ["create", "add", "repo", "deploy"], icon: <GitHubMark size={18} />, run: () => openMenu({ step: "github" }) } satisfies Command] : []),
    { id: "new-repo", group: "Create", label: "New service from a public Git URL", keywords: ["create", "add", "repository", "github", "gitlab", "deploy"], icon: <LinkIcon size={18} />, run: () => openMenu({ step: "repo" }) },
    { id: "new-image", group: "Create", label: "New service from a Docker image", keywords: ["create", "add", "container"], icon: <ImageIcon size={18} />, run: () => openMenu({ step: "image" }) },
    { id: "new-database", group: "Create", label: "New database", keywords: ["create", "add"], icon: <DatabaseIcon size={18} />, run: () => openMenu({ step: "database" }) },
    { id: "new-empty", group: "Create", label: "New empty service", keywords: ["create", "add"], icon: <EmptyServiceIcon size={18} />, run: () => openMenu({ step: "empty" }) },
    ...MANAGED_DB_TYPES.map((t): Command => ({ id: `new-${t}`, group: "Create", label: `New ${serviceTypeLabel(t)} database`, keywords: [t, "create", "add"], searchOnly: true, icon: <TypeIcon type={t} size={20} />, run: () => openMenu({ step: "database", database: t }) })),
  ];
  const commands: Command[] = [
    ...services.map((s): Command => ({ id: `open-${s.id}`, group: "Services", label: s.name, hint: serviceTypeLabel(s.serviceType), keywords: [serviceTypeLabel(s.serviceType), s.serviceType], icon: <TypeIcon type={s.serviceType} size={20} />, run: () => void openServicePanel(s.id) })),
    ...(editable ? creating : []),
    ...projects.filter((p) => p.id !== projectId).map((p): Command => ({ id: `project-${p.id}`, group: "Go to", label: p.name, hint: "Project", icon: <CanvasIcon size={18} />, run: () => navigate(`/projects/${p.id}`) })),
    { id: "projects", group: "Go to", label: "All projects", icon: <ProjectsIcon size={18} />, run: () => navigate("/projects") },
    ...(canManage(project?.role) ? [{ id: "share", group: "Actions", label: "Share project", keywords: ["access", "invite", "members", "people"], icon: <ShareIcon size={18} />, run: () => setSharing(true) } satisfies Command] : []),
    ...(partly ? [] : [{ id: "shared-variables", group: "Actions", label: "Shared variables", keywords: ["env", "environment"], icon: <BracesIcon size={18} />, run: () => setSharedOpen(true) } satisfies Command]),
    ...(services.length > 0
      ? [
          { id: "fit", group: "Actions", label: "Fit all services", keywords: ["zoom", "view"], icon: <FitIcon size={18} />, run: fitAll },
          ...(editable ? [{ id: "arrange", group: "Actions", label: "Auto-arrange services…", keywords: ["layout"], icon: <ArrangeIcon size={18} />, run: () => setArrangeOpen(true) } satisfies Command] : []),
        ] satisfies Command[]
      : []),
    ...services.map((s): Command => ({ id: `copy-${s.id}`, group: "Actions", label: `Copy service ID of ${s.name}`, searchOnly: true, icon: <CopyIcon size={18} />, run: () => void copyId("Service ID", s.id) })),
    { id: "copy-project", group: "Actions", label: "Copy project ID", icon: <CopyIcon size={18} />, run: () => void copyId("Project ID", projectId) },
    { id: "sign-out", group: "Actions", label: "Sign out", keywords: ["log out", "logout"], icon: <SignOutIcon size={18} />, run: () => {
      dropInvite();
      void logout().finally(() => navigate("/"));
    } },
  ];

  const guardedCommands = commands.map((c) => (c.group !== "Actions" || c.id === "sign-out" ? { ...c, run: () => leavePanel(c.run) } : c));

  const count = (n: number, word: string) => `${n} ${word}${n === 1 ? "" : "s"}`;
  const status = loading || error || (partly && services.length === 0) ? undefined : [count(services.length, "service"), connections.length > 0 && count(connections.length, "connection")].filter(Boolean).join(" · ");

  const shell = (content: ReactNode) => (
    <AppShell
      leave={leavePanel}
      workspaceId={workspaceId ?? null}
      crumbs={[{ label: projectName || (error ? "Project" : "Loading…"), heading: !error, projectId }]}
      railItems={[
        { id: "canvas", label: "Canvas", icon: <CanvasIcon />, href: `/projects/${projectId}`, current: true },
        ...(partly || !project ? [] : [{ id: "shared", label: "Shared variables", icon: <BracesIcon />, onSelect: () => setSharedOpen(true) }]),
      ]}
      status={status}
      commands={loading || error ? [] : guardedCommands}
    >
      {content}
    </AppShell>
  );

  if (loading) return shell(<CanvasSkeleton />);

  if (error) {
    return shell(
      <div style={{ display: "grid", placeItems: "center", minHeight: "100%", padding: 40, boxSizing: "border-box" }}>
        <ErrorState headingLevel="h1" title="Could not load this project" message={error} onRetry={() => void loadCanvasData()} action={<Button onClick={onBack}>Back to projects</Button>} />
      </div>
    );
  }

  return shell(
    <div style={{ height: "100%", position: "relative" }}>
      <div ref={canvasBoxRef} onKeyDown={onCanvasKeyDown} onKeyUp={onCanvasKeyUp} style={{ position: "absolute", inset: 0, overflow: "clip" }}>
        <CompassRose />
        <ReactFlow
          onInit={(instance) => {
            flowRef.current = instance;
            const box = canvasBoxRef.current?.getBoundingClientRect();
            if (!box || services.length === 0) return;
            const { partial, ...view } = initialView(services.map(rectOf), { width: box.width, height: box.height });
            void instance.setViewport(view);
            setPartialView(partial);
          }}
          nodes={nodes}
          edges={edges}
          onNodesChange={onNodesChange}
          onEdgesChange={onEdgesChange}
          onNodeDragStop={(_event, _node, dragged) => saveMoved(dragged)}
          onSelectionDragStop={(_event, dragged) => saveMoved(dragged)}
          onConnect={onConnect}
          onEdgesDelete={onEdgesDelete}
          onNodeClick={(_event, node) => void openServicePanel(node.id)}
          nodesDraggable={movable}
          nodesConnectable={editable}
          nodeTypes={nodeTypes}
          edgeTypes={edgeTypes}
          connectionLineType={ConnectionLineType.Bezier}
          connectionLineStyle={{ stroke: color.accent, strokeWidth: 1.7, strokeDasharray: "6 6" }}
          connectionRadius={36}
          minZoom={MIN_ZOOM}
          attributionPosition="bottom-right"
          deleteKeyCode={editable ? "Delete" : null}
          onBeforeDelete={async () => editable && canvasHasKeys()}
          ariaLabelConfig={editable ? ARIA_LABELS : movable ? { ...ARIA_LABELS, "edge.a11yDescription.default": VIEWER_ARIA_LABELS["edge.a11yDescription.default"] } : VIEWER_ARIA_LABELS}
          style={{ background: "transparent" }}
        >
          <ChartGrid />
          <Panel position="bottom-left" style={{ margin: 14 }}>
            <CanvasControls
              onZoomIn={() => void flowRef.current?.zoomIn({ duration: reduced ? 0 : 150 })}
              onZoomOut={() => void flowRef.current?.zoomOut({ duration: reduced ? 0 : 150 })}
              onFit={fitAll}
              onArrange={editable ? () => setArrangeOpen(true) : undefined}
              arranging={arranging}
              canArrange={services.length > 1}
            />
          </Panel>
          {partialView && (
            <Panel position="bottom-center" style={{ margin: 14 }}>
              <div role="status" style={{ display: "flex", alignItems: "center", gap: 6, padding: "3px 4px 3px 14px", border: `1px solid ${color.borderStrong}`, borderRadius: radius.lg, background: color.surface, boxShadow: shadow.card, color: color.textMuted, fontSize: fontSize.md, fontFamily: font.sans }}>
                Some services are off screen
                <Button variant="ghost" size="sm" onClick={fitAll} style={{ color: color.accentText }}>Fit all</Button>
              </div>
            </Panel>
          )}
          <Panel position="top-right" style={{ margin: 14 }}>
            <div style={{ display: "flex", gap: 8 }}>
            {note && (
              <div role="note" data-testid="viewer-note" style={{ display: "flex", alignItems: "center", gap: 8, padding: "7px 12px", border: `1px solid ${color.borderStrong}`, borderRadius: radius.lg, background: color.surface, boxShadow: shadow.card, color: color.textMuted, fontSize: fontSize.md, fontFamily: font.sans }}>
                <EyeIcon size={15} />
                {note}
              </div>
            )}
            {canManage(project?.role) && <Button data-testid="share" icon={<ShareIcon size={15} />} aria-haspopup="dialog" onClick={() => setSharing(true)} style={{ boxShadow: shadow.card }}>Share</Button>}
            {editable && <Button
              ref={addButton}
              aria-haspopup="dialog"
              aria-expanded={isCreateModalOpen}
              icon={<PlusIcon size={15} />}
              onClick={(e) => {
                // UI-2: the menu opens right under "+ Add", right-aligned to it.
                const r = e.currentTarget.getBoundingClientRect();
                openMenu(undefined, { top: r.bottom + 8, right: Math.max(8, window.innerWidth - r.right) });
              }}
              style={{ boxShadow: shadow.card }}
            >
              Add
            </Button>}
            </div>
          </Panel>
        </ReactFlow>
        {/* D7: canvas empty state (a project with no services). */}
        {services.length === 0 && !isCreateModalOpen && (
          <div style={{ position: "absolute", inset: 0, display: "grid", placeItems: "center", pointerEvents: "none" }}>
            <div style={{ pointerEvents: "auto", padding: "20px 28px", borderRadius: radius.xl, background: color.canvas }}>
              <EmptyState
                art={<EmptyArt kind="canvas" width={170} />}
                title={partly ? (alone.length > 0 ? "Shared with you in this project" : shared || sharedError ? "Nothing to open here" : "Looking for what is shared with you…") : editable ? "Deploy your first service" : "No services yet"}
                detail={partly ? (sharedError ?? (alone.length > 0 ? "Select a deployment to see its status and logs." : shared ? "Nothing in this project is shared with you now. Ask an admin or owner of the workspace." : undefined)) : editable ? <>Add a repository, a Docker image or a database.<br />Clear skies so far.</> : "A member of the workspace can add the first one."}
                action={editable && <Button variant="primary" icon={<PlusIcon size={15} />} onClick={() => openMenu()}>Add a service</Button>}
              />
              {alone.length > 0 && <div style={{ width: 460, maxWidth: "70vw" }}><SharedDeploymentList deployments={alone} projectName={() => undefined} /></div>}
            </div>
          </div>
        )}
      </div>

      <div role="status" className="sr-only">{said.inPanel ? "" : said.text}</div>

      <ConfirmDialog
        open={arrangeOpen && editable}
        title="Arrange all services?"
        message="This replaces their current positions."
        confirmLabel="Arrange"
        danger={false}
        onConfirm={() => void arrange()}
        onCancel={() => setArrangeOpen(false)}
      />

      {sharing && project && canManage(project.role) && <ShareDialog workspaceId={project.workspaceId} target={{ type: "project", id: project.id, name: project.name }} onClose={() => setSharing(false)} />}

      <SharedVariablesDialog projectId={projectId} readOnly={!editable} open={sharedOpen} onClose={() => setSharedOpen(false)} />

      {suggestion && (
        <SuggestionCard
          suggestion={suggestion}
          ask={suggestionAsk}
          busy={applyingSuggestion}
          onAdd={() => void acceptSuggestion(suggestion)}
          onReplace={() => void acceptSuggestion(suggestion, true)}
          onKeep={() => dismissSuggestion(true, suggestion)}
          onDismiss={() => dismissSuggestion()}
        />
      )}

      {/* New service menu */}
      {editable && <NewServiceMenu
        key={menuStart.key}
        start={menuStart.start}
        projectId={projectId}
        isOpen={isCreateModalOpen}
        anchor={addAnchor}
        leave={leavePanel}
        onClose={() => {
          setIsCreateModalOpen(false);
          // A database or an image was created first and deployed after: only
          // now is its deployment in the list (F6).
          void loadDeployments();
        }}
        onCreated={(id) => void handleServiceCreated(id)}
        onOpenSettings={(id, result) => void openServiceSettings(id, result)}
      />}

      {/* Service Details Panel */}
      <ServiceDetailsPanel
        service={selectedService}
        role={selectedService ? roleOf(selectedService.id) : undefined}
        projectRole={project?.role}
        projectName={projectName}
        workspaceId={workspaceId}
        changeable={changeable}
        isOpen={isPanelOpen}
        leaveRef={panelLeave}
        onSwitchService={(id) => void openServicePanel(id)}
        projectId={projectId}
        initialTab={panelTab}
        presetDetect={presetDetect && presetDetect.serviceId === selectedService?.id ? presetDetect.result : null}
        liveKey={selectedService ? containerKey(pickConnectionDeployment(rowsOf(selectedService.id))) : ""}
        onDeploymentsChanged={() => void loadDeployments()}
        onClose={closePanel}
        announcement={said.inPanel ? said.text : ""}
        connectedNames={selectedService ? connectedServiceNames(selectedService.id, services, connections) : []}
        onDeleted={(gone) => {
          // Hide the node and its edges at once; the refresh below confirms.
          setServices((prev) => prev.filter((s) => s.id !== gone));
          setConnections((prev) => prev.filter((c) => c.sourceId !== gone && c.targetId !== gone));
          notify(DELETING_NOTICE);
          // The closing panel gave the focus back to the node, which is gone
          // now: Add takes it, unless the user moved on.
          setTimeout(() => {
            if (document.activeElement === document.body) addButton.current?.focus({ preventScroll: true });
          }, 400);
          void loadCanvasData(true);
        }}
        onDeleteFailed={(name, message) => fail(deleteFailedNotice(name, message))}
        onConverted={(id) => {
          // Plan 4 Task 13: the service is now app; the canvas reload confirms.
          setServices((prev) => prev.map((s) => (s.id === id ? { ...s, serviceType: "app" } : s)));
          setSelectedService((prev) => (prev && prev.id === id ? { ...prev, serviceType: "app" } : prev));
          void loadCanvasData(true);
        }}
        onRenamed={(id, name) => {
          // Plan 4 P2-1: show the new name on the node and in the panel.
          setServices((prev) => prev.map((s) => (s.id === id ? { ...s, name } : s)));
          setSelectedService((prev) => (prev && prev.id === id ? { ...prev, name } : prev));
        }}
      />

    </div>
  );
}
