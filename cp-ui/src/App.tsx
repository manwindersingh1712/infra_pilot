import { useEffect, useState } from "react";
import {
  BrowserRouter,
  Routes,
  Route,
  Navigate,
  useNavigate,
  useParams,
} from "react-router-dom";
import { ProjectsPage } from "./pages/ProjectsPage";
import { ProjectCanvasPage } from "./pages/ProjectCanvasPage";
import { LandingPage } from "./pages/LandingPage";
import logoSvg from "./assets/logo.svg";
import { buttonStyle, color, font, fontSize, inputStyle, labelStyle, noticeStyle, radius, space } from "./lib/theme";
import { ApiError, apiFetch, getToken, humanizeApiError, clearSessionNotice, logout as endSession, readSessionNotice, setSession, setUserEmail } from "./lib/api";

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

// Auth context
function useAuth() {
  const [token, setToken] = useState<string>(
    () => getToken()
  );

  const login = async (email: string, password: string) => {
    const r = await apiFetch<{ token: string; refreshToken: string; user: { id: string; email: string; name: string | null } }>(`/auth/login`, {
      method: "POST",
      body: JSON.stringify({ email, password }),
    });
    setSession(r.token, r.refreshToken);
    setUserEmail(r.user.email);
    setToken(r.token);
    return r;
  };

  const register = async (email: string, password: string, name?: string) => {
    const r = await apiFetch<{ token: string; refreshToken: string; user: { id: string; email: string; name: string | null } }>(`/auth/register`, {
      method: "POST",
      body: JSON.stringify({ email, password, name }),
    });
    setSession(r.token, r.refreshToken);
    setUserEmail(r.user.email);
    setToken(r.token);
    return r;
  };

  const logout = () => {
    void endSession();
    setToken("");
  };

  return { token, login, register, logout };
}

// Mobile check component
function MobileCheck() {
  const isMobile = useIsMobile();

  if (isMobile) {
    return (
      <div
        style={{
          minHeight: "100vh",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          background: color.bg,
          padding: space.xl,
          fontFamily: font.sans,
        }}
      >
        <div
          style={{
            background: color.surface,
            border: `1px solid ${color.border}`,
            padding: 40,
            borderRadius: radius.xl,
            textAlign: "center",
            maxWidth: 400,
          }}
        >
          <div aria-hidden="true" style={{ fontSize: 48, marginBottom: space.lg }}>💻</div>
          <h1 style={{ margin: "0 0 12px 0", fontSize: fontSize.xxl, color: color.text }}>
            Desktop Required
          </h1>
          <p style={{ margin: 0, color: color.textMuted, lineHeight: 1.6 }}>
            Please access this website on a desktop computer for the best experience.
          </p>
        </div>
      </div>
    );
  }
  return null;
}

// AuthLayout is the shared frame of the sign-in and sign-up pages: logo
// (a link home), a card with a heading, and a form that submits on Enter.
function AuthLayout({ title, subtitle, onSubmit, children }: { title: string; subtitle: string; onSubmit: () => void; children: React.ReactNode }) {
  const navigate = useNavigate();
  return (
    <main
      style={{
        minHeight: "100vh",
        display: "flex",
        flexDirection: "column",
        alignItems: "center",
        justifyContent: "center",
        background: color.bg,
        fontFamily: font.sans,
        padding: space.xl,
      }}
    >
      <a
        href="/"
        onClick={(e) => {
          e.preventDefault();
          navigate("/");
        }}
        style={{ display: "flex", alignItems: "center", gap: space.md, marginBottom: 40, textDecoration: "none", borderRadius: radius.md }}
      >
        <img src={logoSvg} alt="" style={{ width: 28, height: 28 }} />
        <span style={{ fontSize: fontSize.xl, fontWeight: 600, color: color.text }}>Infra Pilot</span>
      </a>

      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          onSubmit();
        }}
        style={{
          background: color.surface,
          border: `1px solid ${color.border}`,
          borderRadius: radius.xl,
          padding: 32,
          width: "100%",
          maxWidth: 400,
        }}
      >
        <h1 style={{ margin: "0 0 6px 0", fontSize: fontSize.xl, fontWeight: 600, color: color.text }}>{title}</h1>
        <p style={{ margin: "0 0 28px 0", color: color.textMuted, fontSize: fontSize.base }}>{subtitle}</p>
        {children}
      </form>
    </main>
  );
}

function AuthField({ id, label, ...input }: { id: string; label: string } & React.InputHTMLAttributes<HTMLInputElement>) {
  return (
    <div style={{ marginBottom: 18 }}>
      <label htmlFor={id} style={labelStyle}>
        {label}
      </label>
      <input id={id} name={id} {...input} style={inputStyle} />
    </div>
  );
}

function AuthNotice({ tone, children }: { tone: "error" | "warning" | "info"; children: React.ReactNode }) {
  return (
    <div role={tone === "error" ? "alert" : "status"} style={{ ...noticeStyle(tone), marginBottom: space.xl }}>
      {children}
    </div>
  );
}

function AuthSubmit({ loading, label, busyLabel }: { loading: boolean; label: string; busyLabel: string }) {
  return (
    <button
      type="submit"
      disabled={loading}
      aria-busy={loading}
      style={{ ...buttonStyle("primary", loading), width: "100%", padding: 11, margin: "6px 0 24px" }}
    >
      {loading ? busyLabel : label}
    </button>
  );
}

function AuthSwitch({ text, linkLabel, to }: { text: string; linkLabel: string; to: string }) {
  const navigate = useNavigate();
  return (
    <p style={{ margin: 0, fontSize: fontSize.md, color: color.textMuted, textAlign: "center" }}>
      {text}{" "}
      <a
        href={to}
        onClick={(e) => {
          e.preventDefault();
          navigate(to);
        }}
        style={{ color: color.accentText, textDecoration: "none", fontWeight: 500 }}
      >
        {linkLabel}
      </a>
    </p>
  );
}

// Login page
function LoginPage() {
  const navigate = useNavigate();
  const { login } = useAuth();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(() => readSessionNotice());
  // Show the notice once: forget it after the first render (idempotent, so
  // StrictMode running the effect twice is harmless).
  useEffect(() => {
    clearSessionNotice();
  }, []);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");

  const handleLogin = async () => {
    if (!email || !password) {
      setError("Please enter email and password");
      return;
    }
    setLoading(true);
    setError(null);
    setNotice(null);
    try {
      await login(email, password);
      navigate("/projects");
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <AuthLayout title="Sign in" subtitle="Enter your email and password to access your account" onSubmit={handleLogin}>
      {notice && !error && <AuthNotice tone="info">{notice}</AuthNotice>}
      {error && <AuthNotice tone="error">{error}</AuthNotice>}
      <AuthField id="email" label="Email" type="email" autoComplete="email" placeholder="john@doe.com" value={email} onChange={(e) => setEmail(e.target.value)} />
      <AuthField id="password" label="Password" type="password" autoComplete="current-password" placeholder="Enter your password" value={password} onChange={(e) => setPassword(e.target.value)} />
      <AuthSubmit loading={loading} label="Sign in" busyLabel="Signing in..." />
      <AuthSwitch text="Don't have an account?" linkLabel="Sign up" to="/signup" />
    </AuthLayout>
  );
}

// Signup page
function SignupPage() {
  const navigate = useNavigate();
  const { register } = useAuth();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");

  const handleSignup = async () => {
    if (!email || !password) {
      setError("Please enter email and password");
      return;
    }
    const passwordBytes = new TextEncoder().encode(password).length;
    if (passwordBytes < 8) {
      setError(humanizeApiError(new ApiError(400, "password_too_short")));
      return;
    }
    if (passwordBytes > 72) {
      setError(humanizeApiError(new ApiError(400, "password_too_long")));
      return;
    }
    if (password !== confirmPassword) {
      setError("Passwords do not match");
      return;
    }
    setLoading(true);
    setError(null);
    try {
      await register(email, password, name || undefined);
      navigate("/projects");
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <AuthLayout title="Create account" subtitle="Enter your details to get started" onSubmit={handleSignup}>
      {error && <AuthNotice tone="error">{error}</AuthNotice>}
      <AuthField id="name" label="Name (optional)" type="text" autoComplete="name" placeholder="John Doe" maxLength={100} value={name} onChange={(e) => setName(e.target.value)} />
      <AuthField id="email" label="Email" type="email" autoComplete="email" maxLength={254} placeholder="john@doe.com" value={email} onChange={(e) => setEmail(e.target.value)} />
      <AuthField id="password" label="Password" type="password" autoComplete="new-password" placeholder="At least 8 characters" value={password} onChange={(e) => setPassword(e.target.value)} />
      <AuthField id="confirm-password" label="Confirm password" type="password" autoComplete="new-password" placeholder="Confirm your password" value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} />
      <AuthSubmit loading={loading} label="Create account" busyLabel="Creating account..." />
      <AuthSwitch text="Already have an account?" linkLabel="Sign in" to="/login" />
    </AuthLayout>
  );
}

// Protected route wrapper
function ProtectedRoute({ children }: { children: React.ReactNode }) {
  const token = getToken();
  if (!token) {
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

// Projects list with logout
function ProjectsRoute() {
  return <ProjectsPage />;
}

// Canvas route with projectId from URL
function CanvasRoute() {
  const { projectId } = useParams<{ projectId: string }>();
  const navigate = useNavigate();

  if (!projectId) {
    return <Navigate to="/projects" replace />;
  }

  return (
    <ProjectCanvasPage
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
              <ProjectsRoute />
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
      </Routes>
    </>
  );
}

export default function App() {
  return (
    <BrowserRouter>
      <AppRoutes />
    </BrowserRouter>
  );
}
