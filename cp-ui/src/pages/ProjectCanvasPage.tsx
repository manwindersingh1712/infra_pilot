import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ReactFlow,
  Background,
  Controls,
  useNodesState,
  useEdgesState,
  addEdge,
  type Edge,
  type Node,
  Panel,
  type Connection,
  type ReactFlowInstance
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { ServiceNode } from "../components/ServiceNode";
import { freeSlotNear, newServiceOverlaps, NODE_HEIGHT, NODE_WIDTH } from "../lib/canvasLayout";
import { NewServiceMenu } from "../components/NewServiceMenu";
import { ServiceDetailsPanel, type PanelTab } from "../components/ServiceDetailsPanel";
import { ApiError, apiFetch, humanizeApiError, logout } from "../lib/api";
import { buttonStyle, color, font, fontSize, noticeStyle, radius } from "../lib/theme";
import { Toast } from "../components/Toast";
import { DELETING_NOTICE, connectedServiceNames, deleteFailedNotice, nodeStatus, type DeploymentLike } from "../lib/serviceActions";
import type { DetectResult } from "../lib/detect";
import { SharedVariablesDialog } from "../components/SharedVariablesDialog";
import {
  ENV_CHANGED_EVENT, parseSuggestions, suggestionDoneText, suggestionExistsQuestion, suggestionKeptText, suggestionQuestion, suggestionSameText, suggestionStep, type Suggestion,
} from "../lib/references";

// The canvas zoom floor, for Fit View and the zoom controls: 0.2 fits about
// ten nodes in a laptop-sized canvas (Part 2 gate PROD-2).
const CANVAS_MIN_ZOOM = 0.2;

const nodeTypes = {
  service: ServiceNode
};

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

// Server sentences ("Connection already exists") may lack a final period.
const sentence = (t: string) => (/[.!?]$/.test(t) ? t : `${t}.`);

export function ProjectCanvasPage({ projectId, onBack }: ProjectCanvasPageProps) {
  const [projectName, setProjectName] = useState("");
  const [services, setServices] = useState<Service[]>([]);
  const [connections, setConnections] = useState<ConnectionData[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [isCreateModalOpen, setIsCreateModalOpen] = useState(false);
  const [selectedService, setSelectedService] = useState<Service | null>(null);
  const flowRef = useRef<ReactFlowInstance | null>(null);
  const [addAnchor, setAddAnchor] = useState<{ top: number; right: number } | undefined>(undefined);
  const canvasBoxRef = useRef<HTMLDivElement | null>(null);
  const [isPanelOpen, setIsPanelOpen] = useState(false);
  // The tab the panel opens on (the New flow's "Open Settings").
  const [panelTab, setPanelTab] = useState<PanelTab | undefined>(undefined);
  // The New flow's detect result, handed to that service's Settings tab
  // (VER-OBS-2), so repo-file locks show without a second preview.
  const [presetDetect, setPresetDetect] = useState<{ serviceId: string; result: DetectResult } | null>(null);
  // The caller's newest deployments (GET /deployments, 50), for the node
  // status (PROD-5).
  const [recentDeployments, setRecentDeployments] = useState<DeploymentLike[]>([]);
  const [showUserDropdown, setShowUserDropdown] = useState(false);
  const [toast, setToast] = useState<string | null>(null);
  const dismissToast = useCallback(() => setToast(null), []);
  // A neutral notice (a delete was accepted); an error toast takes its place.
  const [notice, setNotice] = useState<string | null>(null);
  const loadSeq = useRef(0);
  const dismissNotice = useCallback(() => setNotice(null), []);
  // Plan 4 P2-6: the project's shared variables screen, and the variable the
  // canvas offers after an app is connected to a database.
  const [sharedOpen, setSharedOpen] = useState(false);
  const [suggestion, setSuggestion] = useState<Suggestion | null>(null);
  const [applyingSuggestion, setApplyingSuggestion] = useState(false);
  // The card's second state: the key exists with another value; Replace or
  // Keep, focus on Keep (P2-6 re-review RR-2, instead of window.confirm).
  const [suggestionAsk, setSuggestionAsk] = useState(false);

  function dismissSuggestion(kept = false, s?: Suggestion) {
    setSuggestion(null);
    setSuggestionAsk(false);
    if (kept && s) setNotice(suggestionKeptText(s));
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
          setNotice(suggestionSameText(s));
          return;
        }
        if (step === "ask") {
          setSuggestionAsk(true);
          return;
        }
      }
      await apiFetch(`/services/${s.serviceId}/env`, { method: "POST", body: JSON.stringify({ key: s.key, value: s.value }) });
      dismissSuggestion();
      setNotice(suggestionDoneText(s));
      // PROD-6: an open Variables tab of that service reloads.
      window.dispatchEvent(new CustomEvent(ENV_CHANGED_EVENT, { detail: s.serviceId }));
    } catch (err) {
      dismissSuggestion();
      setToast(`Could not add ${s.key}. ${sentence(humanizeApiError(err))}`);
    } finally {
      setApplyingSuggestion(false);
    }
  }

  // Load project and canvas data
  useEffect(() => {
    loadCanvasData();
  }, [projectId]);

  // background=true is a refresh while the page is already showing: it must
  // not swap the page for the loader or the error screen, because that would
  // unmount open dialogs (Create Service keeps its state across a refresh).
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
      // Load project name
      const project = await apiFetch<{ name: string }>(`/projects/${projectId}`);
      if (seq !== loadSeq.current) return null;
      setProjectName(project.name);

      // Load canvas data
      const canvas = await apiFetch<{ services: Service[]; connections: ConnectionData[] }>(
        `/projects/${projectId}/canvas`
      );
      if (seq !== loadSeq.current) return null;
      setServices(canvas.services);
      loaded = canvas.services;
      setConnections(canvas.connections);
      void loadRecentDeployments();

      // Auto-open create modal if no services exist
      if (!background && canvas.services.length === 0) {
        setIsCreateModalOpen(true);
      }
    } catch (err) {
      if (seq !== loadSeq.current) return null;
      if (background) {
        setToast(`Could not refresh the canvas. ${sentence(humanizeApiError(err))}`);
      } else {
        setError(humanizeApiError(err));
      }
    } finally {
      if (!background) setLoading(false);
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
    if (!loaded || !projectId) return;
    const flow = flowRef.current;
    const box = canvasBoxRef.current?.getBoundingClientRect();
    if (flow && box && box.width > 0) {
      const center = flow.screenToFlowPosition({ x: box.left + box.width / 2, y: box.top + box.height / 2 });
      const slot = freeSlotNear(loaded, serviceId, center);
      try {
        await apiFetch(`/services/${serviceId}/position`, {
          method: "POST",
          body: JSON.stringify({ positionX: slot.x, positionY: slot.y })
        });
      } catch (err) {
        setToast(`Could not place the new service. ${sentence(humanizeApiError(err))} Drag it to where you want it.`);
        return;
      }
      await loadCanvasData(true);
      void flow.setCenter(slot.x + NODE_WIDTH / 2, slot.y + NODE_HEIGHT / 2, { zoom: flow.getZoom(), duration: 300 });
      return;
    }
    if (!newServiceOverlaps(loaded, serviceId)) return;
    try {
      await apiFetch(`/projects/${projectId}/canvas/auto-layout`, { method: "POST" });
    } catch (err) {
      setToast(`Could not arrange the new service. ${sentence(humanizeApiError(err))} Drag it to where you want it.`);
      return;
    }
    await loadCanvasData(true);
  }

  async function loadRecentDeployments() {
    try {
      const deps = await apiFetch<DeploymentLike[]>("/deployments");
      setRecentDeployments(deps);
    } catch {
      // the node falls back to the deployment count
    }
  }

  // openServiceSettings opens the panel of a (possibly just created) service
  // on its Settings tab.
  async function openServiceSettings(serviceId: string, result?: DetectResult) {
    setPresetDetect(result ? { serviceId, result } : null);
    let found = services.find((s) => s.id === serviceId);
    if (!found) found = (await loadCanvasData(true))?.find((s) => s.id === serviceId);
    if (!found) return;
    setPanelTab("settings");
    setSelectedService(found);
    setIsPanelOpen(true);
  }

  function handleLogout() {
    void logout().finally(() => {
      window.location.href = "/";
    });
  }

  // Convert services to React Flow nodes
  const initialNodes: Node[] = useMemo(() => {
    return services.map(service => ({
      id: service.id,
      type: "service",
      position: { x: service.positionX, y: service.positionY },
      data: {
        name: service.name,
        serviceType: service.serviceType,
        deploymentCount: service.deploymentCount,
        status: nodeStatus(recentDeployments.filter((d) => d.serviceId === service.id)),
      }
    }));
  }, [services, recentDeployments]);

  // Convert connections to React Flow edges
  const initialEdges: Edge[] = useMemo(() => {
    return connections.map(conn => ({
      id: conn.id,
      source: conn.sourceId,
      target: conn.targetId,
      label: conn.label,
      type: "smoothstep",
      animated: true,
      style: { stroke: "#8b5cf6" }
    }));
  }, [connections]);

  const [nodes, setNodes, onNodesChange] = useNodesState(initialNodes);
  const [edges, setEdges, onEdgesChange] = useEdgesState(initialEdges);

  // Sync when data changes
  useEffect(() => {
    setNodes(initialNodes);
  }, [initialNodes, setNodes]);

  useEffect(() => {
    setEdges(initialEdges);
  }, [initialEdges, setEdges]);

  // Update position when node is dragged
  const onNodeDragStop = useCallback(
    async (_: React.MouseEvent, node: Node) => {
      try {
        await apiFetch(
          `/services/${node.id}/position`,
          {
            method: "POST",
            body: JSON.stringify({ positionX: node.position.x, positionY: node.position.y })
          }
        );
        // Update local state
        setServices(prev =>
          prev.map(s =>
            s.id === node.id ? { ...s, positionX: node.position.x, positionY: node.position.y } : s
          )
        );
      } catch (err) {
        console.error("Failed to update position:", err);
        setToast(`Could not save the new position. ${sentence(humanizeApiError(err))} It will reset when you reload.`);
      }
    },
    []
  );

  // Handle node click to open panel
  const onNodeClick = useCallback((_event: React.MouseEvent, node: Node) => {
    const service = services.find(s => s.id === node.id);
    if (service) {
      setPanelTab(undefined);
      setSelectedService(service);
      setIsPanelOpen(true);
    }
  }, [services]);

  // Create connection between services
  const onConnect = useCallback(
    async (connection: Connection) => {
      if (!connection.source || !connection.target) return;

      // Optimistically add edge
      const newEdge: Edge = {
        id: `temp-${Date.now()}`,
        source: connection.source,
        target: connection.target,
        type: "smoothstep",
        animated: true,
        style: { stroke: "#8b5cf6" }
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
        setEdges(eds =>
          eds.map(e =>
            e.id === newEdge.id ? { ...e, id: saved.id, label: saved.label } : e
          )
        );
      } catch (err) {
        setEdges(eds => eds.filter(e => e.id !== newEdge.id));
        console.error("Failed to create connection:", err);
        setToast(`Could not connect the services. ${sentence(humanizeApiError(err))}`);
      }
    },
    [setEdges]
  );

  // Delete connection
  const onEdgesDelete = useCallback(
    async (deletedEdges: Edge[]) => {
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
          setToast(`Could not delete the connection. ${sentence(humanizeApiError(err))}`);
        }
      }
    },
    [setEdges]
  );

  if (loading) {
    return (
      <div role="status" style={{
        display: "flex",
        justifyContent: "center",
        alignItems: "center",
        gap: 10,
        height: "100vh",
        background: color.bg,
        color: color.textMuted,
        fontSize: fontSize.base,
        fontFamily: font.sans,
      }}>
        <span aria-hidden="true" style={{ width: 14, height: 14, borderRadius: "50%", border: `2px solid ${color.borderStrong}`, borderTopColor: color.accent, animation: "spin 0.8s linear infinite" }} />
        Loading canvas…
      </div>
    );
  }

  if (error) {
    return (
      <div style={{
        display: "flex",
        justifyContent: "center",
        alignItems: "center",
        background: color.bg,
        minHeight: "100vh",
        padding: 40,
        fontFamily: font.sans,
      }}>
        <div style={{ maxWidth: 440, width: "100%", background: color.surface, border: `1px solid ${color.border}`, borderRadius: radius.xl, padding: 24 }}>
          <h1 style={{ margin: "0 0 12px", fontSize: fontSize.lg, fontWeight: 600, color: color.text }}>Could not load this project</h1>
          <div role="alert" style={{ ...noticeStyle("error"), marginBottom: 16 }}>{error}</div>
          <div style={{ display: "flex", gap: 8 }}>
            <button onClick={() => void loadCanvasData()} style={buttonStyle("primary")}>
              Retry
            </button>
            <button onClick={onBack} style={buttonStyle("secondary")}>
              Back to projects
            </button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div style={{
      height: "100vh",
      display: "flex",
      flexDirection: "column",
      background: color.bg,
      position: "relative",
    }}>
      {/* Dotted Grid Pattern */}
      <div
        style={{
          position: "absolute",
          inset: 0,
          backgroundImage: `radial-gradient(rgba(255, 255, 255, 0.07) 1px, transparent 1px)`,
          backgroundSize: "24px 24px",
          pointerEvents: "none",
          zIndex: 0,
        }}
      />

      {/* Header */}
      <header
        style={{
          background: color.bg,
          borderBottom: `1px solid ${color.border}`,
          padding: "10px 24px",
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          position: "relative",
          zIndex: 10,
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: "16px" }}>
          <button
            onClick={onBack}
            aria-label="Back to projects"
            title="Back to projects"
            style={{
              padding: "6px 12px",
              borderRadius: "8px",
              border: "1px solid rgba(255,255,255,0.1)",
              background: "rgba(255,255,255,0.05)",
              color: "#e5e7eb",
              cursor: "pointer",
              fontSize: "14px",
              display: "flex",
              alignItems: "center",
              gap: "6px",
              transition: "background 0.2s",
            }}
            onMouseEnter={(e) =>
              (e.currentTarget.style.background = "rgba(255,255,255,0.1)")
            }
            onMouseLeave={(e) =>
              (e.currentTarget.style.background = "rgba(255,255,255,0.05)")
            }
          >
            ←
          </button>
          <nav aria-label="Breadcrumb" style={{ display: "flex", alignItems: "center", gap: 8, fontSize: fontSize.base }}>
            <a
              href="/projects"
              onClick={(e) => {
                e.preventDefault();
                onBack();
              }}
              style={{ color: color.textMuted, textDecoration: "none" }}
            >
              Projects
            </a>
            <span aria-hidden="true" style={{ color: color.textSubtle }}>/</span>
            <h1 aria-current="page" style={{ margin: 0, fontSize: fontSize.base, fontWeight: 600, color: color.text }}>
              {projectName}
            </h1>
          </nav>
        </div>

        <div style={{ display: "flex", gap: "12px", alignItems: "center" }}>
          {/* User Avatar Dropdown */}
          <div style={{ position: "relative" }}>
            <div
              style={{
                display: "flex",
                alignItems: "center",
                gap: "8px",
                cursor: "pointer",
                padding: "4px",
                borderRadius: "8px",
                transition: "background 0.2s",
              }}
              role="button"
              tabIndex={0}
              aria-label="Account menu"
              aria-haspopup="menu"
              aria-expanded={showUserDropdown}
              onClick={() => setShowUserDropdown(!showUserDropdown)}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  setShowUserDropdown(!showUserDropdown);
                } else if (e.key === "Escape") {
                  setShowUserDropdown(false);
                }
              }}
              onMouseEnter={(e) =>
                (e.currentTarget.style.background = "rgba(255,255,255,0.05)")
              }
              onMouseLeave={(e) =>
                (e.currentTarget.style.background = "transparent")
              }
            >
              <div
                style={{
                  width: "32px",
                  height: "32px",
                  borderRadius: "50%",
                  background: color.accent,
                  display: "flex",
                  alignItems: "center",
                  justifyContent: "center",
                  fontSize: "12px",
                  fontWeight: 600,
                }}
              >
                U
              </div>
              <span style={{ fontSize: "12px", color: "#9ca3af" }}>▼</span>
            </div>

            {/* Dropdown Menu */}
            {showUserDropdown && (
              <>
                <div
                  style={{
                    position: "fixed",
                    inset: 0,
                    zIndex: 99,
                  }}
                  onClick={() => setShowUserDropdown(false)}
                />
                <div
                  style={{
                    position: "absolute",
                    top: "calc(100% + 8px)",
                    right: 0,
                    width: "240px",
                    background: "#1a1a1a",
                    border: "1px solid rgba(255,255,255,0.1)",
                    borderRadius: "12px",
                    padding: "8px",
                    zIndex: 100,
                    boxShadow: "0 10px 40px rgba(0,0,0,0.5)",
                  }}
                >
                  {/* User Info */}
                  <div
                    style={{
                      padding: "12px",
                      borderBottom: "1px solid rgba(255,255,255,0.1)",
                      marginBottom: "4px",
                    }}
                  >
                    <div
                      style={{
                        fontSize: "14px",
                        fontWeight: 500,
                        color: "#fff",
                        whiteSpace: "nowrap",
                        overflow: "hidden",
                        textOverflow: "ellipsis",
                      }}
                    >
                      user@example.com
                    </div>
                    <div
                      style={{
                        fontSize: "12px",
                        color: "#8b8b94",
                        marginTop: "2px",
                      }}
                    >
                      Free Plan
                    </div>
                  </div>

                  {/* Settings */}
                  <button
                    style={{
                      width: "100%",
                      padding: "10px 12px",
                      background: "transparent",
                      border: "none",
                      borderRadius: "8px",
                      color: "#e5e7eb",
                      fontSize: "14px",
                      textAlign: "left",
                      cursor: "pointer",
                      display: "flex",
                      alignItems: "center",
                      gap: "10px",
                      transition: "background 0.2s",
                    }}
                    onMouseEnter={(e) =>
                      (e.currentTarget.style.background = "rgba(255,255,255,0.05)")
                    }
                    onMouseLeave={(e) =>
                      (e.currentTarget.style.background = "transparent")
                    }
                  >
                    <span>⚙️</span> Settings
                  </button>

                  {/* Sign Out */}
                  <button
                    onClick={handleLogout}
                    style={{
                      width: "100%",
                      padding: "10px 12px",
                      background: "transparent",
                      border: "none",
                      borderRadius: "8px",
                      color: "#f87171",
                      fontSize: "14px",
                      textAlign: "left",
                      cursor: "pointer",
                      display: "flex",
                      alignItems: "center",
                      gap: "10px",
                      transition: "background 0.2s",
                    }}
                    onMouseEnter={(e) =>
                      (e.currentTarget.style.background = "rgba(239,68,68,0.1)")
                    }
                    onMouseLeave={(e) =>
                      (e.currentTarget.style.background = "transparent")
                    }
                  >
                    <span>→</span> Sign out
                  </button>
                </div>
              </>
            )}
          </div>
        </div>
      </header>

      {/* Canvas */}
      <div ref={canvasBoxRef} style={{ flex: 1, position: "relative", zIndex: 1, borderRadius: "16px", overflow: "hidden", margin: "16px" }}>
        <ReactFlow
          onInit={(instance) => {
            flowRef.current = instance;
          }}
          nodes={nodes}
          edges={edges}
          onNodesChange={onNodesChange}
          onEdgesChange={onEdgesChange}
          onNodeDragStop={onNodeDragStop}
          onConnect={onConnect}
          onEdgesDelete={onEdgesDelete}
          onNodeClick={onNodeClick}
          nodeTypes={nodeTypes}
          fitView
          fitViewOptions={{ padding: 0.2, minZoom: CANVAS_MIN_ZOOM }}
          // React Flow's default minZoom (0.5) keeps Fit View from showing a
          // project of about ten services (Part 2 gate PROD-2).
          minZoom={CANVAS_MIN_ZOOM}
          attributionPosition="bottom-right"
          deleteKeyCode="Delete"
        >
          <Background
            gap={24}
            size={2}
            color="rgba(139, 92, 246, 0.25)"
            // variant="dots"
          />
          <Controls
            className="dark-controls"
            style={{
              background: "rgba(30, 30, 40, 0.8)",
              border: "1px solid rgba(255,255,255,0.1)",
              borderRadius: "12px",
              overflow: "hidden",
            }}
          />
          <style>{`
            .dark-controls {
              box-shadow: 0 4px 20px rgba(0,0,0,0.3) !important;
            }
            .dark-controls button {
              background: transparent !important;
              border-bottom: 1px solid rgba(255,255,255,0.05) !important;
              color: #9ca3af !important;
              width: 36px !important;
              height: 36px !important;
              display: flex !important;
              align-items: center !important;
              justify-content: center !important;
            }
            .dark-controls button:last-child {
              border-bottom: none !important;
            }
            .dark-controls button svg {
              fill: #9ca3af !important;
              width: 16px !important;
              height: 16px !important;
            }
            .dark-controls button:hover {
              background: rgba(255,255,255,0.05) !important;
              color: #e5e7eb !important;
            }
            .dark-controls button:hover svg {
              fill: #e5e7eb !important;
            }
          `}</style>
          <Panel position="bottom-center" style={{ marginBottom: "10px" }}>
            <div
              style={{
                background: "rgba(255,255,255,0.05)",
                padding: "8px 16px",
                borderRadius: "20px",
                fontSize: "13px",
                color: "#9ca3af",
                border: "1px solid rgba(255,255,255,0.1)",
              }}
            >
              {services.length} service{services.length !== 1 ? "s" : ""}
              {connections.length > 0 && ` • ${connections.length} connection${connections.length !== 1 ? "s" : ""}`}
            </div>
          </Panel>

          <Panel position="top-right" style={{ marginTop: "10px", marginRight: "10px", display: "flex", gap: "8px" }}>
            <button
              type="button"
              onClick={() => setSharedOpen(true)}
              style={{ ...buttonStyle("secondary"), padding: "8px 14px", borderRadius: radius.lg, background: "rgba(30, 30, 40, 0.8)", backdropFilter: "blur(8px)", fontFamily: font.sans }}
            >
              Shared variables
            </button>
            <button
              type="button"
              aria-haspopup="dialog"
              aria-expanded={isCreateModalOpen}
              onClick={(e) => {
                // UI-2: the menu opens right under "+ Add", right-aligned to it.
                const r = e.currentTarget.getBoundingClientRect();
                setAddAnchor({ top: r.bottom + 8, right: Math.max(8, window.innerWidth - r.right) });
                setIsCreateModalOpen(true);
              }}
              style={{
                padding: "8px 16px",
                borderRadius: "10px",
                border: "1px solid rgba(255,255,255,0.15)",
                background: "rgba(30, 30, 40, 0.8)",
                color: "#e5e7eb",
                cursor: "pointer",
                fontSize: "14px",
                fontWeight: 500,
                transition: "background 0.2s, border-color 0.2s",
                display: "flex",
                alignItems: "center",
                gap: "8px",
                backdropFilter: "blur(8px)",
              }}
              onMouseEnter={(e) => {
                e.currentTarget.style.background = "rgba(40, 40, 50, 0.9)";
                e.currentTarget.style.borderColor = "rgba(255,255,255,0.25)";
              }}
              onMouseLeave={(e) => {
                e.currentTarget.style.background = "rgba(30, 30, 40, 0.8)";
                e.currentTarget.style.borderColor = "rgba(255,255,255,0.15)";
              }}
            >
              <span style={{ fontSize: "16px", fontWeight: 300, opacity: 0.8 }}>+</span> Add
            </button>
          </Panel>
        </ReactFlow>
      </div>

      <SharedVariablesDialog projectId={projectId} open={sharedOpen} onClose={() => setSharedOpen(false)} />

      {suggestion && (
        <div
          role="region"
          aria-label="Suggested variable"
          style={{
            position: "fixed", bottom: "72px", left: "50%", transform: "translateX(-50%)", zIndex: 210, width: "min(440px, calc(100vw - 32px))",
            background: color.surface, border: `1px solid ${color.borderStrong}`, borderRadius: radius.lg, padding: "14px 16px",
            boxShadow: "0 16px 40px rgba(0,0,0,0.5)", color: color.text, fontFamily: font.sans,
          }}
        >
          {suggestionAsk ? (
            <>
              <div role="alert" style={{ fontSize: fontSize.base, fontWeight: 600 }}>{suggestionExistsQuestion(suggestion)}</div>
              <div style={{ fontSize: fontSize.sm, color: color.textMuted, marginTop: "4px" }}>
                Replace overwrites the current value of <code style={{ fontFamily: font.mono }}>{suggestion.key}</code>; Keep leaves it as it is.
              </div>
              <div style={{ display: "flex", gap: "8px", marginTop: "12px" }}>
                <button type="button" key="keep" autoFocus disabled={applyingSuggestion} onClick={() => dismissSuggestion(true, suggestion)} style={buttonStyle("secondary", applyingSuggestion)}>
                  Keep
                </button>
                <button type="button" disabled={applyingSuggestion} onClick={() => void acceptSuggestion(suggestion, true)} style={buttonStyle("danger", applyingSuggestion)}>
                  {applyingSuggestion ? "Replacing…" : "Replace"}
                </button>
              </div>
            </>
          ) : (
            <>
              <div style={{ fontSize: fontSize.base, fontWeight: 600 }}>{suggestionQuestion(suggestion)}</div>
              <div style={{ fontSize: fontSize.sm, color: color.textMuted, marginTop: "4px" }}>
                Sets <code style={{ fontFamily: font.mono }}>{suggestion.key}</code> to{" "}
                <code style={{ fontFamily: font.mono, color: color.accentText }}>{suggestion.value}</code>, resolved when {suggestion.serviceName} deploys.
              </div>
              <div style={{ display: "flex", gap: "8px", marginTop: "12px" }}>
                <button type="button" key="add" autoFocus disabled={applyingSuggestion} onClick={() => void acceptSuggestion(suggestion)} style={buttonStyle("primary", applyingSuggestion)}>
                  {applyingSuggestion ? "Adding…" : `Add ${suggestion.key}`}
                </button>
                <button type="button" disabled={applyingSuggestion} onClick={() => dismissSuggestion()} style={buttonStyle("secondary", applyingSuggestion)}>Not now</button>
              </div>
            </>
          )}
        </div>
      )}

      {/* New service menu */}
      <NewServiceMenu
        projectId={projectId}
        isOpen={isCreateModalOpen}
        anchor={addAnchor}
        onClose={() => setIsCreateModalOpen(false)}
        onCreated={(id) => void handleServiceCreated(id)}
        onOpenSettings={(id, result) => void openServiceSettings(id, result)}
      />

      {/* Service Details Panel */}
      <ServiceDetailsPanel
        service={selectedService}
        isOpen={isPanelOpen}
        onSwitchService={(id) => {
          const next = services.find((s) => s.id === id);
          if (!next) return;
          setPanelTab(undefined);
          setSelectedService(next);
        }}
        projectId={projectId}
        initialTab={panelTab}
        presetDetect={presetDetect && presetDetect.serviceId === selectedService?.id ? presetDetect.result : null}
        onDeploymentsChanged={() => void loadRecentDeployments()}
        onClose={() => {
          setIsPanelOpen(false);
          setSelectedService(null);
          setPanelTab(undefined);
        }}
        connectedNames={selectedService ? connectedServiceNames(selectedService.id, services, connections) : []}
        onDeleted={(gone) => {
          // Hide the node and its edges at once; the refresh below confirms.
          setServices((prev) => prev.filter((s) => s.id !== gone));
          setConnections((prev) => prev.filter((c) => c.sourceId !== gone && c.targetId !== gone));
          setNotice(DELETING_NOTICE);
          void loadCanvasData(true);
        }}
        onDeleteFailed={(name, message) => setToast(deleteFailedNotice(name, message))}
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

      {(toast || notice) && (
        <div
          style={{
            position: "fixed",
            bottom: "24px",
            left: "50%",
            marginLeft: "-180px",
            width: "360px",
            zIndex: 200,
            display: "flex",
            flexDirection: "column",
            gap: "8px",
          }}
        >
          {notice && <Toast stacked message={notice} tone="info" durationMs={9000} onDismiss={dismissNotice} />}
          {toast && <Toast stacked message={toast} onDismiss={dismissToast} />}
        </div>
      )}
    </div>
  );
}
