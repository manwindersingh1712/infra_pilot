import { useEffect, useRef, useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { apiFetch, humanizeApiError } from "../lib/api";
import { isValidProjectName, projectInitial, projectNameTooLong } from "../lib/projectName";
import { color, fontSize, noticeStyle, radius } from "../lib/theme";
import { AppShell } from "../components/AppShell";
import { PlusIcon, ProjectsIcon } from "../components/brand/icons";
import { Button } from "../components/ui/Button";
import { Input } from "../components/ui/Input";
import { useDialogFocus } from "../hooks/useDialogFocus";

interface Project {
  id: string;
  name: string;
  createdAt: string;
}

export function ProjectsPage() {
  const navigate = useNavigate();
  const [projects, setProjects] = useState<Project[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [newProjectName, setNewProjectName] = useState("");
  const [isCreating, setIsCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);
  const [showCreateModal, setShowCreateModal] = useState(false);

  useEffect(() => {
    loadProjects();
  }, []);

  async function loadProjects() {
    setLoading(true);
    try {
      const data = await apiFetch<Project[]>("/projects");
      setProjects(data);
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  }

  async function createProject() {
    if (isCreating || !isValidProjectName(newProjectName)) return;
    setIsCreating(true);
    setCreateError(null);
    try {
      await apiFetch("/projects", {
        method: "POST",
        body: JSON.stringify({ name: newProjectName.trim() }),
      });
      setNewProjectName("");
      setShowCreateModal(false);
      await loadProjects();
    } catch (err) {
      // Shown inside the dialog so the user keeps what they typed.
      setCreateError(
        humanizeApiError(err, {
          invalid_request: "Project name must be 2-100 characters.",
        })
      );
    } finally {
      setIsCreating(false);
    }
  }

  function openCreateModal() {
    setCreateError(null);
    setShowCreateModal(true);
  }

  const createRef = useRef<HTMLDivElement>(null);
  const onCreateKeyDown = useDialogFocus(createRef, showCreateModal, () => setShowCreateModal(false));

  const shell = (content: ReactNode) => (
    <AppShell crumbs={[{ label: "Projects" }]} railItems={[{ id: "projects", label: "Projects", icon: <ProjectsIcon />, href: "/projects", current: true }]}>
      {content}
    </AppShell>
  );

  if (loading) {
    return shell(
      <div role="status" aria-label="Loading projects" style={{ padding: 32 }}>
        <div aria-hidden="true" style={{ maxWidth: 1200, margin: "0 auto" }}>
          <div style={{ width: 140, height: 24, borderRadius: radius.md, background: color.surfaceRaised, marginBottom: 12, animation: "cp-skeleton 1.4s ease-in-out infinite" }} />
          <div style={{ width: 260, height: 14, borderRadius: radius.md, background: color.surfaceRaised, marginBottom: 32, animation: "cp-skeleton 1.4s ease-in-out infinite" }} />
          <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fill, minmax(300px, 1fr))", gap: 16 }}>
            {[0, 1, 2].map((k) => (
              <div key={k} style={{ height: 96, borderRadius: radius.lg, border: `1px solid ${color.border}`, background: color.surface, animation: "cp-skeleton 1.4s ease-in-out infinite" }} />
            ))}
          </div>
        </div>
        <span className="sr-only">Loading projects…</span>
      </div>
    );
  }

  return shell(
    <>
      {/* Main Content */}
      <div style={{ padding: "32px", maxWidth: 1264, margin: "0 auto" }}>
        {/* Title */}
        <div style={{ display: "flex", alignItems: "center", gap: 16, marginBottom: "28px" }}>
          <div style={{ flex: 1 }}>
          <h1 style={{ margin: "0 0 4px 0", fontSize: fontSize.xxl, fontWeight: 600, letterSpacing: "-0.01em" }}>
            Projects
          </h1>
          <p style={{ margin: 0, fontSize: fontSize.base, color: color.textMuted }}>
            Manage and deploy your applications
          </p>
          </div>
          <Button variant="primary" icon={<PlusIcon size={15} />} onClick={openCreateModal}>New project</Button>
        </div>

        {error && (
          <div role="alert" style={{ ...noticeStyle("error"), marginBottom: "24px" }}>
            {error}
          </div>
        )}

        {/* Projects Grid */}
        {projects.length > 0 && (
          <div
            style={{
              display: "grid",
              gridTemplateColumns: "repeat(auto-fill, minmax(300px, 1fr))",
              gap: "16px",
            }}
          >
            {projects.map((project) => (
              <a
                key={project.id}
                href={`/projects/${project.id}`}
                onClick={(e) => {
                  if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                  e.preventDefault();
                  navigate(`/projects/${project.id}`);
                }}
                style={{
                  display: "block",
                  textDecoration: "none",
                  background: color.surface,
                  borderRadius: radius.lg,
                  padding: "18px",
                  cursor: "pointer",
                  border: `1px solid ${color.border}`,
                  transition: "border-color 0.15s, background 0.15s",
                }}
                onMouseEnter={(e) => {
                  e.currentTarget.style.borderColor = color.borderStrong;
                  e.currentTarget.style.background = color.surfaceRaised;
                }}
                onMouseLeave={(e) => {
                  e.currentTarget.style.borderColor = color.border;
                  e.currentTarget.style.background = color.surface;
                }}
              >
                <div
                  style={{
                    display: "flex",
                    alignItems: "center",
                    gap: "12px",
                    marginBottom: "12px",
                  }}
                >
                  <div
                    aria-hidden="true"
                    style={{
                      width: "36px",
                      height: "36px",
                      background: color.accentSoft,
                      border: `1px solid ${color.accentBorder}`,
                      borderRadius: radius.md,
                      display: "flex",
                      alignItems: "center",
                      justifyContent: "center",
                      color: color.accentText,
                      fontSize: fontSize.base,
                      fontWeight: 600,
                      textTransform: "uppercase",
                    }}
                  >
                    {projectInitial(project.name)}
                  </div>
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <h3
                      style={{
                        margin: 0,
                        fontSize: fontSize.base,
                        fontWeight: 600,
                        color: color.text,
                        whiteSpace: "nowrap",
                        overflow: "hidden",
                        textOverflow: "ellipsis",
                      }}
                    >
                      {project.name}
                    </h3>
                  </div>
                </div>
                <p style={{ margin: 0, fontSize: fontSize.sm, color: color.textSubtle }}>
                  Created {new Date(project.createdAt).toLocaleDateString()}
                </p>
              </a>
            ))}
          </div>
        )}

        {/* Empty State */}
        {projects.length === 0 && !loading && (
          <div
            style={{
              display: "flex",
              flexDirection: "column",
              alignItems: "center",
              justifyContent: "center",
              padding: "80px 24px",
              textAlign: "center",
            }}
          >
            {/* Folder Icon */}
            <div
              style={{
                width: "64px",
                height: "64px",
                background: "rgba(255,255,255,0.05)",
                border: "1px solid rgba(255,255,255,0.1)",
                borderRadius: "16px",
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                fontSize: "28px",
                marginBottom: "24px",
              }}
            >
              📁
            </div>

            <h2
              id="create-project-title"
              style={{
                margin: "0 0 8px 0",
                fontSize: "20px",
                fontWeight: 600,
                color: "#fff",
              }}
            >
              No projects yet
            </h2>

            <p
              style={{
                margin: "0 0 24px 0",
                fontSize: "14px",
                color: "#9ca3af",
                maxWidth: "400px",
                lineHeight: 1.6,
              }}
            >
              Create your first project to start deploying applications from
              GitHub.
            </p>

            <Button variant="primary" onClick={openCreateModal}>Create your first project</Button>
          </div>
        )}
      </div>

      {/* Create Project Modal */}
      {showCreateModal && (
        <div
          style={{
            position: "fixed",
            inset: 0,
            background: "rgba(0,0,0,0.7)",
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            zIndex: 100,
          }}
          onClick={(e) => {
            if (e.target === e.currentTarget) setShowCreateModal(false);
          }}
        >
          <div
            ref={createRef}
            role="dialog"
            aria-modal="true"
            aria-labelledby="create-project-title"
            onKeyDown={onCreateKeyDown}
            style={{
              background: color.surface,
              border: `1px solid ${color.border}`,
              borderRadius: radius.xl,
              padding: "32px",
              width: "100%",
              maxWidth: "400px",
            }}
          >
            <h2
              style={{
                margin: "0 0 8px 0",
                fontSize: "20px",
                fontWeight: 600,
                color: "#fff",
              }}
            >
              Create New Project
            </h2>
            <p
              style={{
                margin: "0 0 24px 0",
                fontSize: "14px",
                color: "#9ca3af",
              }}
            >
              Enter a name for your new project
            </p>

            <Input
              type="text"
              placeholder="Project name..."
              value={newProjectName}
              onChange={(e) => {
                setNewProjectName(e.target.value);
                setCreateError(null);
              }}
              onEnter={() => void createProject()}
              data-autofocus
              style={{ marginBottom: 8 }}
            />
            <div
              style={{
                fontSize: "12px",
                color: projectNameTooLong(newProjectName) ? "#ef4444" : color.textSubtle,
                marginBottom: createError ? "12px" : "24px",
              }}
            >
              {projectNameTooLong(newProjectName) ? "Names are 2 to 100 characters. This one is too long." : "2-100 characters"}
            </div>
            {createError && (
              <div
                role="alert"
                style={{
                  background: "rgba(239,68,68,0.1)",
                  color: "#ef4444",
                  padding: "10px 12px",
                  borderRadius: "8px",
                  marginBottom: "24px",
                  fontSize: "13px",
                  border: "1px solid rgba(239,68,68,0.2)",
                }}
              >
                {createError}
              </div>
            )}

            <div style={{ display: "flex", gap: "12px" }}>
              <button
                onClick={() => setShowCreateModal(false)}
                style={{
                  flex: 1,
                  padding: "12px",
                  background: "rgba(255,255,255,0.05)",
                  color: "#9ca3af",
                  border: "1px solid rgba(255,255,255,0.1)",
                  borderRadius: "8px",
                  cursor: "pointer",
                  fontSize: "14px",
                }}
              >
                Cancel
              </button>
              <button
                onClick={createProject}
                disabled={isCreating || !isValidProjectName(newProjectName)}
                style={{
                  flex: 1,
                  padding: "12px",
                  background: color.accent,
                  color: color.accentInk,
                  border: "none",
                  borderRadius: "8px",
                  cursor:
                    isCreating || !isValidProjectName(newProjectName)
                      ? "not-allowed"
                      : "pointer",
                  opacity: isCreating || !isValidProjectName(newProjectName) ? 0.6 : 1,
                  fontWeight: 500,
                  fontSize: "14px",
                }}
              >
                {isCreating ? "Creating..." : "Create"}
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
