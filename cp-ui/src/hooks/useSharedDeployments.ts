import { useEffect, useState } from "react";
import { sharedAlone } from "../lib/access";
import { getDeployment, humanizeApiError, listDeployments, listServices, type DeploymentDetails } from "../lib/api";

export interface SharedDeployments {
  // Deployments the user can open without their service, newest first.
  deployments: DeploymentDetails[];
  // The projects with a service the user can see.
  projects: ReadonlySet<string>;
}

// useSharedDeployments finds the deployments shared on their own, for someone
// who sees only parts of a workspace. They are in no project's canvas, and the
// list names no service, so each is asked for. null while it loads.
export function useSharedDeployments(enabled: boolean, version: number): { shared: SharedDeployments | null; error: string | null } {
  const [shared, setShared] = useState<SharedDeployments | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (!enabled) return;
    let live = true;
    void (async () => {
      try {
        const [rows, services] = await Promise.all([listDeployments(), listServices()]);
        // One that cannot be read any more was just taken away.
        const found = await Promise.all(sharedAlone(rows, services).map((d) => getDeployment(d.id).catch(() => null)));
        if (!live) return;
        setShared({ deployments: found.filter((d) => d !== null), projects: new Set(services.map((s) => s.projectId)) });
        setError(null);
      } catch (err) {
        if (live) setError(humanizeApiError(err));
      }
    })();
    return () => {
      live = false;
    };
  }, [enabled, version]);
  return { shared, error };
}
