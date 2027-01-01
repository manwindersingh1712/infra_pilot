import { deploymentTitle, isManagedDb } from "./serviceActions.ts";

const HEX_SHA = /^[0-9a-f]{7,40}$/i;

// deploymentHeading (Part 2 gate PROD-3) titles a deployment card. A repo
// build records the requested ref, which the UI sends as "HEAD"; the card
// shows the branch instead, plus the short commit when the ref is a commit:
// "main · 1a2b3c4". Image services and managed databases keep
// deploymentTitle. Without a known branch the old title stays.
export function deploymentHeading(d: { commitSha: string; image?: string | null }, serviceType?: string, branch?: string | null): string {
  if (!serviceType || serviceType === "image" || isManagedDb(serviceType)) return deploymentTitle(d, serviceType);
  const ref = d.commitSha.trim();
  const b = branch?.trim();
  if (HEX_SHA.test(ref)) return b ? `${b} · ${ref.slice(0, 7).toLowerCase()}` : ref.slice(0, 7).toLowerCase();
  if (b) return b;
  return deploymentTitle(d, serviceType);
}
