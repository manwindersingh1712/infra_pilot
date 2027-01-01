import { useEffect, useState } from "react";
import { listDeploymentErrors, listGitHubRepos } from "../lib/api";
import { buildLostAccess } from "../lib/deployLogs";
import { findRepoById, type FoundRepo, type GitHubInstallation } from "../lib/github";

// useFoundRepo looks for the repository in the connected accounts, for a
// service whose stored link no longer reads it: a renamed account, a transfer
// or a new name keeps the repository's id. undefined: still looking. enabled
// false: not asked, null. version: look again when it changes.
export function useFoundRepo(enabled: boolean, repoId: number | null, name: string, accounts: GitHubInstallation[], version: number): FoundRepo | null | undefined {
  const key = enabled && repoId !== null ? JSON.stringify([repoId, name, version, accounts]) : null;
  const [done, setDone] = useState<{ key: string; found: FoundRepo | null } | null>(null);
  useEffect(() => {
    if (key === null) return;
    const [id, called, , within] = JSON.parse(key) as [number, string, number, GitHubInstallation[]];
    let live = true;
    void findRepoById(id, called, within, listGitHubRepos).then((found) => {
      if (live) setDone({ key, found });
    });
    return () => {
      live = false;
    };
  }, [key]);
  if (key === null) return null;
  return done?.key === key ? done.found : undefined;
}

// useLostAccess: the log of this failed deployment says that the build could
// not read the repository. Only the log says it; a deployment has no reason.
export function useLostAccess(deploymentId: string | null): boolean {
  const [lost, setLost] = useState<string | null>(null);
  useEffect(() => {
    if (deploymentId === null) return;
    let live = true;
    listDeploymentErrors(deploymentId).then(
      (entries) => {
        if (live && buildLostAccess(entries)) setLost(deploymentId);
      },
      () => undefined,
    );
    return () => {
      live = false;
    };
  }, [deploymentId]);
  return deploymentId !== null && lost === deploymentId;
}
