import { useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Logo } from "../components/brand/Logo";
import { RunwayScene } from "../components/brand/RunwayScene";
import { Button } from "../components/ui/Button";
import { Field } from "../components/ui/Field";
import { Input, type InputProps } from "../components/ui/Input";
import { GitHubMark } from "../components/brand/icons";
import { ApiError, apiFetch, clearSessionNotice, getAuthMethods, humanizeApiError, readSessionNotice, setSession, setUserEmail, type AuthResult } from "../lib/api";
import { beginGitHubSignIn } from "../lib/githubCallback";
import { afterSignIn, useInviteToken } from "../lib/invite";
import { color, font, fontSize, noticeStyle, radius, shadow, weight } from "../lib/theme";

// useAuth signs in or registers and stores the session.
function useAuth() {
  const login = async (email: string, password: string) => {
    const r = await apiFetch<AuthResult>(`/auth/login`, {
      method: "POST",
      body: JSON.stringify({ email, password }),
    });
    setSession(r.token, r.refreshToken);
    setUserEmail(r.user.email);
    return r;
  };

  const register = async (email: string, password: string, name?: string) => {
    const r = await apiFetch<AuthResult>(`/auth/register`, {
      method: "POST",
      body: JSON.stringify({ email, password, name }),
    });
    setSession(r.token, r.refreshToken);
    setUserEmail(r.user.email);
    return r;
  };

  return { login, register };
}

// The card is 96 % opaque: a hint of the runway shows through.
const CARD_FILL = `color-mix(in srgb, ${color.surface} 96%, transparent)`;

// AuthLayout is the shared frame of the sign-in and sign-up pages: a card over
// the runway with the logo (a link home), a heading, and a form that submits
// on Enter. In a low window the page scrolls; the card is never cut off.
function AuthLayout({ title, subtitle, onSubmit, children }: { title: string; subtitle: string; onSubmit: () => void; children: ReactNode }) {
  return (
    <main style={{ position: "relative", minHeight: "100vh", display: "flex", padding: 24, background: color.bg, color: color.text, fontFamily: font.sans }}>
      <RunwayScene />
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          onSubmit();
        }}
        style={{
          position: "relative", width: "100%", maxWidth: 392, margin: "auto", padding: 30,
          background: CARD_FILL, border: `1px solid ${color.borderStrong}`, borderRadius: radius.xl, boxShadow: shadow.dialog,
        }}
      >
        <Link to="/" style={{ display: "inline-flex", marginBottom: 28, borderRadius: radius.md }}>
          <Logo variant="lockup" size={31} />
        </Link>
        <h1 style={{ margin: 0, fontSize: fontSize.xl, fontWeight: weight.semibold, lineHeight: 1.35 }}>{title}</h1>
        <p style={{ margin: "4px 0 20px", fontSize: fontSize.base, color: color.textMuted }}>{subtitle}</p>
        {children}
      </form>
    </main>
  );
}

function AuthField({ id, label, ...input }: { id: string; label: string } & InputProps) {
  return (
    <div style={{ marginBottom: 16 }}>
      <Field id={id} label={label}>
        <Input name={id} height={40} {...input} />
      </Field>
    </div>
  );
}

function AuthNotice({ tone, children }: { tone: "error" | "info"; children: ReactNode }) {
  return (
    <div role={tone === "error" ? "alert" : "status"} style={{ ...noticeStyle(tone), marginBottom: 18, overflowWrap: "anywhere" }}>
      {children}
    </div>
  );
}

// InviteNotice: an invite link was opened in this tab; it comes next.
function InviteNotice({ verb }: { verb: string }) {
  return useInviteToken() === null ? null : <AuthNotice tone="info">An invite is waiting for you. {verb} the email address it was sent to, and you see it next.</AuthNotice>;
}

function AuthSubmit({ loading, label, busyLabel }: { loading: boolean; label: string; busyLabel: string }) {
  return (
    <Button type="submit" variant="primary" size="lg" loading={loading} style={{ width: "100%", marginTop: 6 }}>
      {loading ? busyLabel : label}
    </Button>
  );
}

function AuthSwitch({ text, linkLabel, to }: { text: string; linkLabel: string; to: string }) {
  return (
    <p style={{ margin: "18px 0 0", fontSize: fontSize.md, color: color.textMuted, textAlign: "center" }}>
      {text}{" "}
      <Link to={to} style={{ color: color.accentText, fontWeight: weight.medium, textUnderlineOffset: 3, borderRadius: radius.sm }}>
        {linkLabel}
      </Link>
    </p>
  );
}

// GitHubSignIn is "Continue with GitHub" under the form. It shows nothing
// until the server said that it has a GitHub App. A new GitHub user gets an
// account, so both pages have the same button.
function GitHubSignIn({ disabled, onError }: { disabled: boolean; onError: (text: string | null) => void }) {
  const [offered, setOffered] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let live = true;
    getAuthMethods().then((m) => live && setOffered(m.github), () => undefined);
    // Back from GitHub, the browser may show this page as it was left.
    const reset = () => setBusy(false);
    window.addEventListener("pageshow", reset);
    return () => {
      live = false;
      window.removeEventListener("pageshow", reset);
    };
  }, []);
  if (!offered) return null;
  const go = async () => {
    setBusy(true);
    onError(null);
    try {
      await beginGitHubSignIn("signin");
    } catch (err) {
      setBusy(false);
      onError(humanizeApiError(err));
    }
  };
  const line = <span aria-hidden="true" style={{ flex: 1, height: 1, background: color.border }} />;
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", gap: 12, margin: "18px 0", fontSize: fontSize.sm, color: color.textSubtle }}>{line}or{line}</div>
      <Button type="button" size="lg" loading={busy} disabled={disabled} icon={<GitHubMark size={17} />} data-testid="github-signin" onClick={() => void go()} style={{ width: "100%" }}>
        {busy ? "Opening GitHub…" : "Continue with GitHub"}
      </Button>
    </>
  );
}

// Login page
export function LoginPage() {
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
      navigate(afterSignIn());
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <AuthLayout title="Sign in" subtitle="Use your email and password." onSubmit={handleLogin}>
      <InviteNotice verb="Sign in with" />
      {notice && !error && <AuthNotice tone="info">{notice}</AuthNotice>}
      {error && <AuthNotice tone="error">{error}</AuthNotice>}
      <AuthField id="email" label="Email" type="email" autoComplete="email" placeholder="john@doe.com" value={email} onChange={(e) => setEmail(e.target.value)} />
      <AuthField id="password" label="Password" type="password" autoComplete="current-password" placeholder="Enter your password" value={password} onChange={(e) => setPassword(e.target.value)} />
      <AuthSubmit loading={loading} label="Sign in" busyLabel="Signing in…" />
      <GitHubSignIn disabled={loading} onError={setError} />
      <AuthSwitch text="No account yet?" linkLabel="Sign up" to="/signup" />
    </AuthLayout>
  );
}

// Signup page
export function SignupPage() {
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
      navigate(afterSignIn());
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  };

  return (
    <AuthLayout title="Create account" subtitle="Enter your details to get started." onSubmit={handleSignup}>
      <InviteNotice verb="Use" />
      {error && <AuthNotice tone="error">{error}</AuthNotice>}
      <AuthField id="name" label="Name (optional)" type="text" autoComplete="name" placeholder="John Doe" maxLength={100} value={name} onChange={(e) => setName(e.target.value)} />
      <AuthField id="email" label="Email" type="email" autoComplete="email" maxLength={254} placeholder="john@doe.com" value={email} onChange={(e) => setEmail(e.target.value)} />
      <AuthField id="password" label="Password" type="password" autoComplete="new-password" placeholder="At least 8 characters" value={password} onChange={(e) => setPassword(e.target.value)} />
      <AuthField id="confirm-password" label="Confirm password" type="password" autoComplete="new-password" placeholder="Confirm your password" value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} />
      <AuthSubmit loading={loading} label="Create account" busyLabel="Creating account…" />
      <GitHubSignIn disabled={loading} onError={setError} />
      <AuthSwitch text="Already have an account?" linkLabel="Sign in" to="/login" />
    </AuthLayout>
  );
}
