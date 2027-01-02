import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  BrowserRouter,
  Routes,
  Route,
  Navigate,
  useNavigate,
  useParams,
} from "react-router-dom";
import { Logo } from "./components/brand/Logo";
import { EmptyState } from "./components/ui/states";
import { ToastProvider } from "./components/ui/ToastProvider";
import { useDialogFocus } from "./hooks/useDialogFocus";
import { getToken, setSessionNotice } from "./lib/api";
import { pendingSignIn } from "./lib/githubCallback";
import { color, font, space, z } from "./lib/theme";
import { LoginPage, SignupPage } from "./pages/AuthPages";
import { GitHubCallback } from "./pages/GitHubCallback";
import { GitHubSignInCallback } from "./pages/GitHubSignInCallback";
import { DeploymentPage } from "./pages/DeploymentPage";
import { LandingPage } from "./pages/LandingPage";
import { InvitePage } from "./pages/InvitePage";
import { NotFoundPage } from "./pages/NotFoundPage";
import { LazyProjectCanvasPage } from "./pages/LazyProjectCanvasPage";
import { ProjectsPage } from "./pages/ProjectsPage";
import { WorkspaceSettingsPage } from "./pages/WorkspaceSettingsPage";

const isNarrow = () => window.innerWidth < 768;

// useIsMobile also answers what had the focus when the window became narrow:
// hidden with the page, it loses it before anything renders.
function useIsMobile() {
  const [state, setState] = useState<{ isMobile: boolean; focused: Element | null }>(() => ({ isMobile: isNarrow(), focused: null }));

  useEffect(() => {
    const checkMobile = () => setState((prev) => (prev.isMobile === isNarrow() ? prev : { isMobile: isNarrow(), focused }));
    let focused = document.activeElement;
    const onFocus = (e: FocusEvent) => {
      if (!isNarrow() && e.target instanceof Element) focused = e.target;
    };
    checkMobile();
    document.addEventListener("focusin", onFocus);
    window.addEventListener("resize", checkMobile);
    return () => {
      document.removeEventListener("focusin", onFocus);
      window.removeEventListener("resize", checkMobile);
    };
  }, []);

  return state;
}

// MobileCheck shows "Desktop required" instead of the page on a narrow window.
// The page stays mounted, so unsaved edits survive a short narrowing, but
// index.css hides everything beside the notice and the notice is the topmost
// modal: no key reaches the page, its canvas or an open panel.
function MobileCheck() {
  const { isMobile, focused } = useIsMobile();
  return isMobile ? createPortal(<DesktopRequired returnTo={focused} />, document.body) : null;
}

function DesktopRequired({ returnTo }: { returnTo: Element | null }) {
  const ref = useRef<HTMLDivElement>(null);
  const onKeyDown = useDialogFocus(ref, true, () => undefined);
  useEffect(() => () => {
    if (returnTo instanceof HTMLElement && returnTo.isConnected) returnTo.focus({ preventScroll: true });
  }, [returnTo]);
  return (
    <div ref={ref} role="dialog" aria-modal="true" aria-label="Desktop required" tabIndex={-1} data-autofocus onKeyDown={onKeyDown} className="cp-desktop-required" style={{ position: "fixed", inset: 0, zIndex: z.toast, overflow: "auto", outline: "none", display: "flex", alignItems: "center", justifyContent: "center", background: color.bg, padding: space.xl, fontFamily: font.sans }}>
      <EmptyState
        headingLevel="h1"
        art={<Logo size={56} />}
        title="Desktop required"
        detail="Please open Infra Pilot on a desktop computer, or make this window wider."
      />
    </div>
  );
}

// Protected route wrapper
function ProtectedRoute({ children, notice }: { children: React.ReactNode; notice?: string }) {
  const token = getToken();
  if (!token) {
    if (notice) setSessionNotice(notice);
    return <Navigate to="/login" replace />;
  }
  return <>{children}</>;
}

// Home route - shows landing page if not authenticated, projects if authenticated
function HomeRoute() {
  const token = getToken();
  if (token) {
    return <Navigate to="/projects" replace />;
  }
  return <LandingPage />;
}

// Canvas route with projectId from URL
function CanvasRoute() {
  const { projectId } = useParams<{ projectId: string }>();
  const navigate = useNavigate();

  if (!projectId) {
    return <Navigate to="/projects" replace />;
  }

  return (
    // A new page per project: the top bar's project menu goes from one canvas
    // to another, and no open panel or dialog may follow it there.
    <LazyProjectCanvasPage
      key={projectId}
      projectId={projectId}
      onBack={() => navigate("/projects")}
    />
  );
}

function WorkspaceSettingsRoute() {
  const { workspaceId = "" } = useParams<{ workspaceId: string }>();
  // A new page per workspace: nothing typed or shown for one follows to another.
  return <WorkspaceSettingsPage key={workspaceId} workspaceId={workspaceId} />;
}

function DeploymentRoute() {
  const { deploymentId = "" } = useParams<{ deploymentId: string }>();
  return <DeploymentPage key={deploymentId} deploymentId={deploymentId} />;
}

// Main app with router
function AppRoutes() {
  return (
    <>
      <MobileCheck />
      <Routes>
        <Route path="/" element={<HomeRoute />} />
        <Route path="/login" element={<LoginPage />} />
        <Route path="/signup" element={<SignupPage />} />
        <Route
          path="/projects"
          element={
            <ProtectedRoute>
              <ProjectsPage />
            </ProtectedRoute>
          }
        />
        <Route
          path="/projects/:projectId"
          element={
            <ProtectedRoute>
              <CanvasRoute />
            </ProtectedRoute>
          }
        />
        <Route
          path="/workspace/:workspaceId/settings"
          element={
            <ProtectedRoute>
              <WorkspaceSettingsRoute />
            </ProtectedRoute>
          }
        />
        <Route
          path="/deployments/:deploymentId"
          element={
            <ProtectedRoute>
              <DeploymentRoute />
            </ProtectedRoute>
          }
        />
        <Route path="/invite" element={<InvitePage />} />
        <Route
          path="/github/callback"
          element={pendingSignIn() ? <GitHubSignInCallback /> :
            <ProtectedRoute notice="This GitHub request expired or began in another tab. Sign in here to try again. To connect repositories, sign in first, then use the account menu.">
              <GitHubCallback />
            </ProtectedRoute>
          }
        />
        <Route path="*" element={<NotFoundPage />} />
      </Routes>
    </>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <BrowserRouter>
        <AppRoutes />
      </BrowserRouter>
    </ToastProvider>
  );
}
