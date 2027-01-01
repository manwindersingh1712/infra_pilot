import { useEffect, useState } from "react";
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
import { getToken, setSessionNotice } from "./lib/api";
import { color, font, space } from "./lib/theme";
import { LoginPage, SignupPage } from "./pages/AuthPages";
import { GitHubCallback } from "./pages/GitHubCallback";
import { LandingPage } from "./pages/LandingPage";
import { NotFoundPage } from "./pages/NotFoundPage";
import { ProjectCanvasPage } from "./pages/ProjectCanvasPage";
import { ProjectsPage } from "./pages/ProjectsPage";

function useIsMobile() {
  const [isMobile, setIsMobile] = useState(false);

  useEffect(() => {
    const checkMobile = () => {
      setIsMobile(window.innerWidth < 768);
    };
    checkMobile();
    window.addEventListener("resize", checkMobile);
    return () => window.removeEventListener("resize", checkMobile);
  }, []);

  return isMobile;
}

// MobileCheck shows "Desktop required" above the page on a narrow window.
function MobileCheck() {
  const isMobile = useIsMobile();
  if (!isMobile) return null;
  return (
    <div style={{ minHeight: "100vh", display: "flex", alignItems: "center", justifyContent: "center", background: color.bg, padding: space.xl, fontFamily: font.sans }}>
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
    <ProjectCanvasPage
      key={projectId}
      projectId={projectId}
      onBack={() => navigate("/projects")}
    />
  );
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
          path="/github/callback"
          element={
            <ProtectedRoute notice="Sign in first. Then open the account menu and finish connecting GitHub.">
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
