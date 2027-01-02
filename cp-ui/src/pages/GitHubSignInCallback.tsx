import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Spinner } from "../components/ui/Button";
import { buttonLinkProps } from "../components/ui/buttonLink";
import { useToast } from "../components/ui/toast";
import { refreshGitHub } from "../hooks/useGitHub";
import { humanizeApiError, setSession, setUserEmail } from "../lib/api";
import { callbackView } from "../lib/github";
import { callbackParams, clearReturnPath, pendingSignIn, readReturnPath, signInOnce, turnOnOnce } from "../lib/githubCallback";
import { Frame } from "./GitHubCallback";

// GitHubSignInCallback is the callback page when this tab began a sign-in with
// GitHub, or turned it on for the signed-in account.
export function GitHubSignInCallback() {
  const navigate = useNavigate();
  const toast = useToast();
  const [linking] = useState(() => pendingSignIn() === "link");
  const [view] = useState(() => callbackView(callbackParams()));
  const [returnTo] = useState(() => (linking ? readReturnPath() : "/login"));
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (view !== "connect") return;
    let live = true;
    const done = linking
      ? turnOnOnce().then((r) => {
          if (!live) return;
          refreshGitHub();
          clearReturnPath();
          toast({ tone: "success", title: `GitHub sign-in is on for @${r.signInLogin}` });
          navigate(returnTo, { replace: true });
        })
      : signInOnce().then((r) => {
          if (!live) return;
          setSession(r.token, r.refreshToken);
          setUserEmail(r.user.email);
          navigate("/projects", { replace: true });
        });
    done.catch((err: unknown) => live && setError(err));
    return () => {
      live = false;
    };
  }, [view, linking, returnTo, navigate, toast]);

  const failed = linking ? "GitHub sign-in was not turned on" : "You are not signed in";
  const back = <Link key="back" to={returnTo} replace onClick={clearReturnPath} data-testid="github-signin-back" {...buttonLinkProps("primary", "lg")}>{linking ? "Back to Infra Pilot" : "Back to sign in"}</Link>;
  if (view !== "connect") {
    return <Frame title={failed} alert actions={back}>{view === "denied" ? "The request was cancelled on GitHub." : "GitHub did not complete the request. Try again."}</Frame>;
  }
  if (error !== null) {
    return <Frame title={failed} alert actions={back}>{humanizeApiError(error, { github_state_invalid: "This sign-in expired. Try again.", github_code_invalid: "GitHub's answer expired or was already used. Try again." })}</Frame>;
  }
  return <Frame title={linking ? "Turning on GitHub sign-in…" : "Signing in…"}><span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}><Spinner size={16} /> Checking your account with GitHub.</span></Frame>;
}
