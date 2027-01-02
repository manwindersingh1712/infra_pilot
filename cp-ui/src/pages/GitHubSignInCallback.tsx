import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Button, Spinner } from "../components/ui/Button";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { useToast } from "../components/ui/toast";
import { refreshGitHub } from "../hooks/useGitHub";
import { humanizeApiError, setSession, setUserEmail, type AuthResult, type NewGitHubAccount } from "../lib/api";
import { callbackView } from "../lib/github";
import { callbackParams, clearReturnPath, createAccountOnce, pendingSignIn, readReturnPath, signInOnce, turnOnOnce } from "../lib/githubCallback";
import { afterSignIn } from "../lib/invite";
import { Frame } from "./GitHubCallback";

function enter(r: AuthResult) {
  setSession(r.token, r.refreshToken);
  setUserEmail(r.user.email);
}

// GitHubSignInCallback is the callback page when this tab began a sign-in with
// GitHub, or turned it on for the signed-in account.
export function GitHubSignInCallback() {
  const navigate = useNavigate();
  const toast = useToast();
  const [linking] = useState(() => pendingSignIn() === "link");
  const [view] = useState(() => callbackView(callbackParams()));
  const [returnTo] = useState(() => (linking ? readReturnPath() : "/login"));
  const [error, setError] = useState<unknown>(null);
  const [offer, setOffer] = useState<NewGitHubAccount["newAccount"] | null>(null);
  const [creating, setCreating] = useState(false);

  useEffect(() => {
    if (view !== "connect") return;
    let live = true;
    const done = linking
      ? turnOnOnce().then((r) => {
          if (live) turnedOn(r.signInLogin);
        })
      : signInOnce().then((r) => {
          if (!live) return;
          if ("newAccount" in r) {
            setOffer(r.newAccount);
            return;
          }
          enter(r);
          navigate(afterSignIn(), { replace: true });
        });
    done.catch((err: unknown) => {
      if (live) setError(err);
    });
    return () => {
      live = false;
    };
    // turnedOn reads only what is listed here
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, linking, returnTo, navigate, toast]);

  function turnedOn(login: string) {
    refreshGitHub();
    clearReturnPath();
    toast({ tone: "success", title: `GitHub sign-in is on for @${login}` });
    navigate(returnTo, { replace: true });
  }

  async function create(ticket: string) {
    setCreating(true);
    try {
      enter(await createAccountOnce(ticket));
      navigate(afterSignIn(), { replace: true });
    } catch (err) {
      setError(err);
    }
  }

  const failed = linking ? "GitHub sign-in was not turned on" : "You are not signed in";
  const back = <Link key="back" to={returnTo} replace onClick={clearReturnPath} data-testid="github-signin-back" {...buttonLinkProps("primary", "lg")}>{linking ? "Back to Infra Pilot" : "Back to sign in"}</Link>;
  if (view !== "connect") {
    return <Frame title={failed} alert actions={back}>{view === "denied" ? "The request was cancelled on GitHub." : "GitHub did not complete the request. Try again."}</Frame>;
  }
  if (error !== null) {
    return <Frame title={failed} alert actions={back}>{humanizeApiError(error, { github_state_invalid: "This sign-in expired. Try again.", github_code_invalid: "GitHub's answer expired or was already used. Try again." })}</Frame>;
  }
  if (offer !== null) {
    return (
      <Frame
        title="Create a new account?"
        actions={[
          <Button key="create" variant="primary" size="lg" loading={creating} data-testid="github-create-account" onClick={() => void create(offer.ticket)}>{creating ? "Creating…" : "Create account"}</Button>,
          <Link key="back" to="/login" replace data-testid="github-signin-back" {...buttonLinkProps("secondary", "lg")}>Sign in with a password</Link>,
        ]}
      >
        No Infra Pilot account uses @{offer.login} yet. A new one would use {offer.email}.
        <div style={{ marginTop: 8 }}>Already have an account? Sign in with your password, then turn on GitHub sign-in in the account menu.</div>
      </Frame>
    );
  }
  return <Frame title={linking ? "Turning on GitHub sign-in…" : "Signing in…"}><span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}><Spinner size={16} /> Checking your account with GitHub.</span></Frame>;
}
