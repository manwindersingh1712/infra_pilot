import { useEffect, useState, type CSSProperties } from "react";
import { apiFetch, humanizeApiError } from "../lib/api";
import { downState, type ContainerFields } from "../lib/containerState";
import {
  cliCommand, cliHint, connectPath, connectReference, connectReferenceHint, connectRows, connectionPanelState, localUrlRow, noPasswordNotice, parseConnectInfo,
  type ConnectInfo, type ConnectRow, type DeploymentLike,
} from "../lib/serviceActions";
import { clippedValue, color, font, fontSize, layout, noticeStyle, radius, space, weight } from "../lib/theme";
import { EyeIcon, EyeOffIcon } from "./brand/icons";
import { Button } from "./ui/Button";
import { CopyButton } from "./ui/CopyButton";
import { EmptyState, ErrorState } from "./ui/states";
import { Skeleton, SkeletonGroup } from "./ui/Skeleton";
import { MASK } from "./settings/VariableRows";

// The Connect tab of a managed database (Plan 4 P2-5): the variables it
// publishes to the project's other services (GET /services/:id/connect),
// with the private domain <slug>.internal as the host. Values holding the
// password arrive masked; Reveal (or Copy on such a row) asks the API for
// the plain values, which stay in this component only, are never logged or
// put in a URL of this page, and are dropped when the tab unmounts or the
// deployment changes.
//
// A variable row's main Copy puts the reference ${{<slug>.<KEY>}} on the
// clipboard (Part 2 gate PROD-1): another service that holds the reference
// follows a password change; a pasted value does not. "Copy value" keeps the
// plain value (the reveal rules above). The dev-only local URL and the
// terminal command are not variables and copy their values.

type Load<T> = { kind: "loading" } | { kind: "ready"; info: T } | { kind: "failed"; message: string };

const sectionTitle: CSSProperties = { margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.35 };
const section: CSSProperties = { display: "flex", flexDirection: "column", gap: space.md };

const card: CSSProperties = {
  background: color.surface,
  border: `1px solid ${color.border}`,
  borderRadius: radius.card,
};

const mono: CSSProperties = { fontFamily: font.mono, fontSize: fontSize.md, color: color.text };

// A value (URL, address, command) stays on one line, so it never wraps inside
// a token such as the port (P2-5 PROD-1). When it does not fit, a non-secret
// one ends in an ellipsis and has the whole value as its title; a secret one
// scrolls sideways and never gets a title (walk PROD-4).
const monoValue: CSSProperties = { ...mono, ...clippedValue(false) };
const secretValue: CSSProperties = { ...mono, ...clippedValue(true) };

const muted: CSSProperties = { margin: 0, fontSize: fontSize.sm, color: color.textMuted, lineHeight: 1.5 };

export function ConnectTab({
  serviceId,
  deployments,
  loading,
  viewOnly = false,
}: {
  serviceId: string;
  // Only this service's own rows (see deploymentsOf).
  deployments: (DeploymentLike & ContainerFields & { id: string })[];
  loading: boolean;
  // A viewer never gets the password: no Reveal, no copy of a secret.
  viewOnly?: boolean;
}) {
  const [masked, setMasked] = useState<Load<ConnectInfo>>({ kind: "loading" });
  const [revealed, setRevealed] = useState<ConnectInfo | null>(null);
  const [show, setShow] = useState(false);
  const [revealing, setRevealing] = useState(false);
  const [revealError, setRevealError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  // The generation of the current answer: a reveal that finishes after the
  // deployment changed is dropped.
  // (A plain object, not a ref: the effect's cleanup bumps it on purpose.)
  const [generation] = useState(() => ({ n: 0 }));

  const state = connectionPanelState(deployments);
  const deploymentId = state.kind === "live" ? state.deployment.id : null;

  useEffect(() => {
    if (deploymentId === null) return;
    const gen = ++generation.n;
    apiFetch<unknown>(connectPath(serviceId, false))
      .then((raw) => {
        if (gen !== generation.n) return;
        const info = parseConnectInfo(raw);
        setMasked(info ? { kind: "ready", info } : { kind: "failed", message: "Unexpected answer from the server." });
      })
      .catch((err) => {
        if (gen === generation.n) setMasked({ kind: "failed", message: humanizeApiError(err) });
      });
    return () => {
      generation.n++;
      setMasked({ kind: "loading" });
      setRevealed(null);
      setShow(false);
      setRevealError(null);
    };
  }, [serviceId, deploymentId, attempt, generation]);

  // fetchRevealed asks for the plain values once; later calls reuse them.
  async function fetchRevealed(): Promise<ConnectInfo | null> {
    if (revealed) return revealed;
    const gen = generation.n;
    setRevealing(true);
    setRevealError(null);
    try {
      const info = parseConnectInfo(await apiFetch<unknown>(connectPath(serviceId, true)));
      if (gen !== generation.n) return null;
      if (!info) {
        setRevealError("Unexpected answer from the server.");
        return null;
      }
      setRevealed(info);
      return info;
    } catch (err) {
      if (gen === generation.n) setRevealError(humanizeApiError(err));
      return null;
    } finally {
      if (gen === generation.n) setRevealing(false);
    }
  }

  async function toggleReveal() {
    if (show) {
      setShow(false);
      return;
    }
    if (await fetchRevealed()) setShow(true);
  }

  // plainValue is what a Copy button puts on the clipboard. A secret that is
  // still masked is asked for first; without an answer it throws, and the
  // button says so. Nothing is shown by it.
  async function plainValue(row: ConnectRow): Promise<string> {
    if (row.copyValue !== null) return row.copyValue;
    const info = await fetchRevealed();
    const rows = info && masked.kind === "ready" ? [...connectRows(masked.info, info, false), localUrlRow(masked.info, info, false)] : [];
    const value = rows.find((r) => r?.field === row.field)?.copyValue;
    if (!value) throw new Error("no value to copy");
    return value;
  }

  if (deploymentId === null) {
    const notice =
      loading && deployments.length === 0
        ? { title: "Loading…", detail: "" }
        : state.kind === "deploying"
          ? { title: "Deploying…", detail: "Connection details appear when the deployment finishes." }
          : { title: "Not running", detail: "Deploy the database to see its connection details." };
    return (
      <div style={{ padding: layout.panelBody }}>
        <EmptyState boxed testId="connection-empty" headingLevel="h3" title={notice.title} detail={notice.detail || undefined} />
      </div>
    );
  }

  if (masked.kind === "loading") {
    return (
      <div style={{ padding: layout.panelBody }} aria-busy="true">
        <SkeletonGroup label="Loading connection details…">
          <div style={section}>
            <Skeleton width={130} height={20} />
            <Skeleton height={112} radius={radius.card} />
            <Skeleton width={90} height={20} />
            <Skeleton height={220} radius={radius.card} />
          </div>
        </SkeletonGroup>
      </div>
    );
  }

  if (masked.kind === "failed") {
    return (
      <div style={{ padding: layout.panelBody }}>
        <ErrorState
          testId="connect-error"
          headingLevel="h3"
          title="Could not load the connection details"
          message={masked.message}
          action={<Button variant="primary" data-testid="connect-retry" onClick={() => setAttempt((n) => n + 1)}>Retry</Button>}
        />
      </div>
    );
  }

  // A database that does not run answers nowhere: no local address, and the
  // command uses the private one.
  const down = state.kind === "live" && downState(state.deployment) !== null;
  const info = down ? { ...masked.info, local: null } : masked.info;
  const rows = connectRows(info, revealed, show);
  const local = localUrlRow(info, revealed, show);
  const localUrl = viewOnly && local?.secret ? null : local;
  const hasSecrets = !viewOnly && (rows.some((r) => r.secret) || localUrl !== null);
  const cli = cliCommand(info);
  const address = `${info.host}:${info.port}`;

  // A secret that is not revealed is drawn as the same mask as in Variables.
  const drawn = (row: ConnectRow) => (row.secret && !(show && revealed) ? MASK : row.value);

  return (
    <div style={{ padding: layout.panelBody, display: "flex", flexDirection: "column", gap: space.xl, color: color.text }}>
      {down && (
        <div data-testid="connect-not-running" style={noticeStyle("warning")}>
          The database is not running, so nothing answers at its address now. The Deployments tab says since when.
        </div>
      )}
      <section style={section}>
      <h3 style={sectionTitle}>Private network</h3>
      <div style={{ ...card, padding: space.lg, display: "flex", flexDirection: "column", gap: space.md }}>
        <div style={{ display: "flex", alignItems: "center", gap: space.md }}>
          <span style={{ ...monoValue, flex: 1, fontSize: fontSize.base }} data-field="host" title={address}>
            {address}
          </span>
          <CopyButton iconOnly size="sm" label="Copy the private address" value={address} />
        </div>
        <p style={muted}>
          Services in this project reach this database at this address. It is not exposed to the internet.
        </p>
        <p style={{ ...muted, color: color.textSubtle }}>
          Active once the database is deployed under this name. If it was last deployed before private domains were added, or renamed since, deploy it again.
        </p>
        {info.local && (
          <div style={{ display: "flex", flexDirection: "column", gap: space.sm, paddingTop: space.md, borderTop: `1px solid ${color.border}` }}>
            <div style={{ display: "flex", alignItems: "center", gap: space.md }}>
              <span style={{ fontSize: fontSize.sm, color: color.textMuted, minWidth: 96 }}>Local (dev)</span>
              <span style={{ ...monoValue, flex: 1 }} data-field="local" title={`${info.local.host}:${info.local.port}`}>
                {info.local.host}:{info.local.port}
              </span>
              <CopyButton iconOnly size="sm" label="Copy the local address" value={`${info.local.host}:${info.local.port}`} />
            </div>
            {localUrl && (
              <div style={{ display: "flex", alignItems: "center", gap: space.md }} data-field={localUrl.field}>
                <span style={{ fontSize: fontSize.sm, color: color.textMuted, minWidth: 96 }}>{localUrl.label}</span>
                <span style={{ ...(localUrl.secret ? secretValue : monoValue), flex: 1 }} title={localUrl.secret ? undefined : localUrl.value}>{drawn(localUrl)}</span>
                <CopyButton size="sm" variant="ghost" label="Copy" ariaLabel="Copy the local URL" getValue={() => plainValue(localUrl)} />
              </div>
            )}
            <p style={muted}>For use from your machine only (development). Other services cannot reach 127.0.0.1; they use the private address above.</p>
          </div>
        )}
      </div>
      </section>

      {!info.hasPassword && (
        <div role="status" style={noticeStyle("warning")}>
          {noPasswordNotice(info.serviceType)}
        </div>
      )}

      <section style={section}>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", minHeight: 32 }}>
        <h3 style={sectionTitle}>Variables</h3>
        {hasSecrets && (
          <Button
            data-testid="reveal-toggle"
            variant="ghost"
            icon={show ? <EyeOffIcon size={15} /> : <EyeIcon size={15} />}
            onClick={() => void toggleReveal()}
            loading={revealing}
          >
            {revealing ? "Revealing…" : show ? "Hide values" : "Reveal values"}
          </Button>
        )}
      </div>
      {revealError && (
        <div role="alert" data-testid="reveal-error" style={noticeStyle("error")}>
          Could not reveal the values. {revealError}
        </div>
      )}
      <div style={{ ...card, overflow: "hidden" }} role="table" aria-label="Published variables">
        {rows.map((row, i) => (
          <div
            key={row.field}
            role="row"
            data-field={row.field}
            style={{
              display: "grid",
              gridTemplateColumns: "minmax(110px, 0.5fr) minmax(0, 1fr) auto auto",
              alignItems: "center",
              columnGap: space.xs,
              minHeight: 44,
              padding: "5px 6px 5px 16px",
              borderTop: i === 0 ? "none" : `1px solid ${color.border}`,
            }}
          >
            <span role="rowheader" style={{ ...mono, fontWeight: weight.semibold, overflowWrap: "anywhere" }}>
              {row.label}
            </span>
            {/* P2-5 re-review RR-3: a cut-off value shows in full on hover (never a secret). */}
            <span role="cell" style={{ ...(row.secret ? secretValue : monoValue), color: color.textMuted, marginRight: space.sm }} title={row.secret ? undefined : row.value}>
              {drawn(row)}
            </span>
            <span role="cell">
              <CopyButton size="sm" variant="ghost" label="Copy" ariaLabel={`Copy reference to ${row.field}`} value={connectReference(info, row.field)} />
            </span>
            <span role="cell">
              {!(viewOnly && row.secret) && <CopyButton size="sm" variant="ghost" label="Copy value" ariaLabel={`Copy value of ${row.field}`} getValue={() => plainValue(row)} />}
            </span>
          </div>
        ))}
      </div>
      <p style={muted}>
        {viewOnly && "Secret values are hidden from viewers. "}{connectReferenceHint(info)}
      </p>
      </section>

      {cli && (
        <section style={section}>
          <h3 style={sectionTitle}>Connect from a terminal</h3>
          <div style={{ ...card, padding: space.lg, display: "flex", flexDirection: "column", gap: space.sm }}>
            <div style={{ display: "flex", alignItems: "center", gap: space.md }}>
              <code
                data-field="cli"
                title={cli}
                style={{ ...monoValue, flex: 1, background: color.bg, border: `1px solid ${color.border}`, borderRadius: radius.md, padding: `${space.sm}px ${space.md}px` }}
              >
                {cli}
              </code>
              <CopyButton iconOnly size="sm" label="Copy the command" value={cli} />
            </div>
            <p style={muted}>{viewOnly ? "The client asks for the password, which viewers cannot see here." : cliHint(info)}</p>
          </div>
        </section>
      )}
    </div>
  );
}
