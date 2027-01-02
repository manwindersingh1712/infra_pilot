import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Button, Spinner } from "../components/ui/Button";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { useToast } from "../components/ui/toast";
import { noteWorkspace, refreshWorkspaces, selectWorkspace } from "../hooks/useWorkspaces";
import { grantText } from "../lib/access";
import { acceptInvite, getToken, getUserEmail, previewInvite } from "../lib/api";
import { dropInvite, useInviteToken } from "../lib/invite";
import { color, weight } from "../lib/theme";
import { ROLE_TEXTS, aRole, expiresText, inviteProblem, inviterText, isGuest, type InvitePreview, type InviteProblem } from "../lib/workspaces";
import { Frame } from "./GitHubCallback";

// InvitePage is where an invite link leads, signed in or not. The token is
// out of the address already (lib/invite.ts).
export function InvitePage() {
  const token = useInviteToken();
  // Why an invite was refused stays on screen after its token is forgotten,
  // until another link is opened.
  const [refused, setRefused] = useState<{ token: string; problem: InviteProblem } | null>(null);
  const signedIn = getToken() !== "";
  const home = <Link to={signedIn ? "/projects" : "/login"} {...buttonLinkProps("primary", "lg")}>{signedIn ? "Go to your projects" : "Sign in"}</Link>;

  if (refused && (token === null || token === refused.token)) {
    return <Frame title={refused.problem.title} alert actions={home}>{refused.problem.text}</Frame>;
  }
  if (token === null) {
    return <Frame title="No invite to show" actions={home}>Open the whole link you were sent. If you did, it is damaged: ask the person who invited you for a new one.</Frame>;
  }
  if (!signedIn) return <SignInFirst />;
  return <Invite key={token} token={token} onRefused={(problem) => {
    setRefused({ token, problem });
    dropInvite();
  }} />;
}

function SignInFirst() {
  const navigate = useNavigate();
  return (
    <Frame
      title="An invite is waiting for you"
      actions={[
        <Button key="ignore" variant="ghost" size="lg" data-testid="invite-ignore" onClick={() => {
          navigate("/", { replace: true });
          dropInvite();
        }}>Ignore it</Button>,
        <Link key="signup" to="/signup" data-testid="invite-signup" {...buttonLinkProps("secondary", "lg")}>Create account</Link>,
        <Link key="login" to="/login" data-testid="invite-login" {...buttonLinkProps("primary", "lg")}>Sign in</Link>,
      ]}
    >
      Someone invited you to work with them on Infra Pilot. Sign in or create an account to see the invite. Use the email address it was sent to.
    </Frame>
  );
}

function Invite({ token, onRefused }: { token: string; onRefused: (p: InviteProblem) => void }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [preview, setPreview] = useState<InvitePreview | null>(null);
  const [problem, setProblem] = useState<InviteProblem | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [accepting, setAccepting] = useState(false);
  const [left, setLeft] = useState(false);
  const [now] = useState(Date.now);
  const email = getUserEmail();

  function fail(err: unknown) {
    const p = inviteProblem(err, email);
    // Already a member: the list may not have that workspace yet.
    if (p.final) {
      refreshWorkspaces();
      onRefused(p);
    } else setProblem(p);
  }

  useEffect(() => {
    let live = true;
    previewInvite(token).then(
      (p) => live && setPreview(p),
      (err) => live && fail(err),
    );
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- asked once per attempt
  }, [token, attempt]);

  // The page is left before the token goes, or it would say "No invite".
  function leave() {
    setLeft(true);
    navigate("/projects", { replace: true });
    setTimeout(dropInvite);
  }

  async function accept() {
    setAccepting(true);
    setProblem(null);
    try {
      const w = await acceptInvite(token);
      noteWorkspace(w);
      selectWorkspace(w.id);
      toast({ tone: "success", title: `You joined ${w.name}`, detail: isGuest(w.role) ? "What was shared with you is listed here." : `You are ${aRole(w.role)} of this workspace.` });
      leave();
    } catch (err) {
      fail(err);
      setAccepting(false);
    }
  }

  function decline() {
    toast({ tone: "info", title: "Invite declined", detail: "The person who invited you is not told. The link works until it expires." });
    leave();
  }

  if (left || (!preview && !problem)) {
    return <Frame title={left ? "Opening your projects…" : "Checking your invite…"}><span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}><Spinner size={16} /> One moment.</span></Frame>;
  }
  if (!preview) {
    return (
      <Frame title={problem?.title ?? ""} alert actions={[
        <Link key="home" to="/projects" {...buttonLinkProps("secondary", "lg")}>Go to your projects</Link>,
        <Button key="again" variant="primary" size="lg" onClick={() => {
          setProblem(null);
          setAttempt((n) => n + 1);
        }}>Try again</Button>,
      ]}>{problem?.text}</Frame>
    );
  }
  return (
    <Frame
      title={`Join ${preview.workspaceName}?`}
      actions={[
        <Button key="decline" size="lg" disabled={accepting} data-testid="invite-decline" onClick={decline}>Decline</Button>,
        <Button key="accept" variant="primary" size="lg" loading={accepting} data-testid="invite-accept" onClick={() => void accept()}>{accepting ? "Joining…" : "Accept"}</Button>,
      ]}
    >
      <p style={{ margin: 0 }}><strong style={{ color: color.text, fontWeight: weight.medium }}>{inviterText(preview)}</strong> invited you to this workspace as {aRole(preview.role)}.</p>
      {!(isGuest(preview.role) && preview.grants?.length) && <p style={{ margin: "10px 0 0" }}>{ROLE_TEXTS[preview.role]}</p>}
      {!!preview.grants?.length && (
        <>
          <p style={{ margin: "10px 0 0" }}>{isGuest(preview.role) ? "You will be able to open only this:" : "Also shared with you:"}</p>
          <ul data-testid="invite-opens" style={{ margin: "4px 0 0", paddingLeft: 20, color: color.text, textAlign: "left", overflowWrap: "anywhere" }}>{preview.grants.map((g) => <li key={`${g.target.type}-${g.target.id}`}>{grantText(g)}</li>)}</ul>
        </>
      )}
      {isGuest(preview.role) && preview.grants?.length === 0 && <p style={{ margin: "10px 0 0" }}>What was shared with this invite no longer exists. You can join, but there is nothing to open yet.</p>}
      <p style={{ margin: "10px 0 0", color: color.textSubtle }}>{[email && `Signed in as ${email}`, expiresText(preview.expiresAt, now)].filter(Boolean).join(" · ")}</p>
      {problem && <p role="alert" style={{ margin: "14px 0 0", color: color.dangerText }}>{problem.text}</p>}
    </Frame>
  );
}
