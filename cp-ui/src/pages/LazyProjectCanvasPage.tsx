import { Suspense, lazy, type ComponentProps } from "react";
import { AppShell } from "../components/AppShell";
import { BracesIcon, CanvasIcon } from "../components/brand/icons";
import { CanvasSkeleton } from "../components/canvas/CanvasSkeleton";
import { Button } from "../components/ui/Button";
import { ErrorState } from "../components/ui/states";
import { getToken } from "../lib/api";
import type { ProjectCanvasPage } from "./ProjectCanvasPage";

type Props = ComponentProps<typeof ProjectCanvasPage>;

// The code could not be fetched: offline, or this tab is older than the last
// upgrade and its files are gone. Only a reload helps.
function CanvasNotLoaded({ onBack }: Props) {
  return (
    <AppShell crumbs={[{ label: "Project" }]} railItems={[]}>
      <div style={{ display: "grid", placeItems: "center", minHeight: "100%", padding: 40, boxSizing: "border-box" }}>
        <ErrorState headingLevel="h1" title="Could not load this page" message="Check your connection, then reload the page." onRetry={() => window.location.reload()} action={<Button onClick={onBack}>Back to projects</Button>} />
      </div>
    </AppShell>
  );
}

// UI-10: the canvas (React Flow and the service panel) is half of the app's
// code, which the landing, login and projects pages do not need to wait for.
const load = () => import("./ProjectCanvasPage").then((m) => ({ default: m.ProjectCanvasPage }), () => ({ default: CanvasNotLoaded }));
const Canvas = lazy(load);
// Who is signed in goes to a canvas next: fetch it beside the first page.
if (getToken()) void load();

export function LazyProjectCanvasPage(props: Props) {
  return (
    <Suspense
      fallback={
        // The frame the page itself shows while its project loads.
        <AppShell
          workspaceId={null}
          crumbs={[{ label: "Loading…", heading: true }]}
          railItems={[
            { id: "canvas", label: "Canvas", icon: <CanvasIcon />, href: `/projects/${props.projectId}`, current: true },
            { id: "shared", label: "Shared variables", icon: <BracesIcon /> },
          ]}
        >
          <CanvasSkeleton />
        </AppShell>
      }
    >
      <Canvas {...props} />
    </Suspense>
  );
}
