import { memo, useDeferredValue, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { useLogs, type LogEntry, type LogStatus } from "../hooks/useLogs";
import { emptyStateText, entryKey } from "../lib/logStream";
import { defaultView, failureSummary, filterView, lineKind, noSummaryText, type LineKind, type LogView } from "../lib/deployLogs";
import { color, font, fontSize, lineHeight, radius, shadow, weight } from "../lib/theme";
import { ArrowDownIcon, DownloadIcon, SearchIcon, WrapIcon } from "./brand/icons";
import { Button } from "./ui/Button";
import { CopyButton } from "./ui/CopyButton";
import { IconButton } from "./ui/IconButton";
import { Input } from "./ui/Input";
import { Segmented } from "./ui/Segmented";
import { useToast } from "./ui/toast";
import { copyText, fileText, filterLines, logFileName } from "./deployments/logLines";

interface LogViewerProps {
  deploymentId: string;
  // The deployment's status: picks the Build or Deploy view by default and,
  // for a failed deployment, shows the failure summary on top.
  deploymentStatus?: string;
  // Long lines wrap; off, the log scrolls sideways. Kept by the parent, so it
  // stays when another deployment is picked.
  wrap: boolean;
  onWrapChange: (wrap: boolean) => void;
}

// The colour bar at the left of a line. Never the only sign: the message
// starts with [error] or [hint], and stderr and system lines carry a word.
const SOURCE_BAR: Record<LogEntry["source"], string> = {
  stdout: color.chartCross,
  build: color.chartCross,
  predeploy: color.accent,
  system: color.info,
  stderr: color.danger,
};
const KIND_BAR: Partial<Record<LineKind, string>> = { error: color.danger, hint: color.warning };
const KIND_TEXT: Partial<Record<LineKind, string>> = { error: color.dangerText, hint: color.warningText };
const SOURCE_TITLE: Record<LogEntry["source"], string> = {
  stdout: "Standard output",
  stderr: "Standard error",
  system: "Written by Infra Pilot",
  build: "Build",
  predeploy: "Pre-deploy command",
};
const SOURCE_WORD: Partial<Record<LogEntry["source"], string>> = { stderr: "stderr", system: "system", predeploy: "pre-deploy" };

const STATUS: Record<LogStatus, { label: string; dot: string; fg: string }> = {
  live: { label: "Live", dot: color.success, fg: color.successText },
  reconnecting: { label: "Reconnecting…", dot: color.warning, fg: color.warningText },
  paused: { label: "Paused", dot: color.textSubtle, fg: color.textMuted },
  disconnected: { label: "Disconnected", dot: color.danger, fg: color.dangerText },
};

// Within this distance of the end the log follows new lines.
const FOLLOW_PX = 50;

function formatTimestamp(timestamp: string): string {
  return new Date(timestamp).toLocaleTimeString("en-US", { hourCycle: "h23", hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

const notice: CSSProperties = { padding: "10px 14px", borderRadius: radius.lg, fontSize: fontSize.md, lineHeight: lineHeight.normal, overflowWrap: "anywhere" };
// Kept out of a selection, so copied text is the messages alone.
const notCopied: CSSProperties = { userSelect: "none", WebkitUserSelect: "none" };

// LogViewer fills the grid of deployments/LogsTab: the connection state goes
// into its first row, beside the deployment picker; the rest below.
export function LogViewer({ deploymentId, deploymentStatus, wrap, onWrapChange }: LogViewerProps) {
  const { logs, status, everConnected, canRetry, cleared, error, clearLogs, retry } = useLogs({ deploymentId });
  const toast = useToast();
  // null = follow the deployment (Build while building, Deploy after); a
  // click on the toggle pins the choice.
  const [pinnedView, setPinnedView] = useState<LogView | null>(null);
  const view = pinnedView ?? defaultView(deploymentStatus, logs);
  const [filter, setFilter] = useState("");
  const appliedFilter = useDeferredValue(filter);
  const inView = useMemo(() => filterView(view, logs), [view, logs]);
  const shown = useMemo(() => filterLines(appliedFilter, inView), [appliedFilter, inView]);
  const filtering = filter.trim() !== "";
  const failed = deploymentStatus === "failed";
  // Keep the last summary found, so Clear does not turn it into "the log does
  // not show why" (STAFF-4). Adjusting state while rendering is React's
  // pattern for state derived from props.
  const found = failed ? failureSummary(logs) : null;
  const [keptSummary, setKeptSummary] = useState<string | null>(null);
  if (found !== null && found !== keptSummary) setKeptSummary(found);
  const summary = found ?? (failed ? keptSummary : null);
  const state = STATUS[status];
  const stateLabel = status === "reconnecting" && !everConnected ? "Connecting…" : state.label;
  const scrollRef = useRef<HTMLDivElement>(null);
  const shouldAutoScroll = useRef(true);
  const [away, setAway] = useState(false);

  // Where the last auto-scroll left the log: its late scroll event, seen once
  // more lines are in, must not read as the user scrolling away.
  const autoTop = useRef(-1);

  // Auto-scroll to bottom, before the new lines are painted
  useLayoutEffect(() => {
    if (scrollRef.current && shouldAutoScroll.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
      autoTop.current = scrollRef.current.scrollTop;
    }
  }, [shown, view, wrap]);

  const handleScroll = () => {
    if (scrollRef.current) {
      const { scrollTop, scrollHeight, clientHeight } = scrollRef.current;
      if (shouldAutoScroll.current && scrollTop === autoTop.current) return;
      shouldAutoScroll.current = scrollHeight - scrollTop - clientHeight < FOLLOW_PX;
      setAway(!shouldAutoScroll.current);
    }
  };

  function jumpToLatest() {
    const el = scrollRef.current;
    if (!el) return;
    shouldAutoScroll.current = true;
    setAway(false);
    el.scrollTop = el.scrollHeight;
    // The button goes away; the log itself takes the focus.
    el.focus({ preventScroll: true });
  }

  function download() {
    const url = URL.createObjectURL(new Blob([fileText(shown)], { type: "text/plain;charset=utf-8" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = logFileName(deploymentId, view);
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    toast({ tone: "success", title: "Log downloaded", detail: a.download });
  }

  return (
    <>
      <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
        <span role="status" data-testid="log-status" style={{ display: "inline-flex", alignItems: "center", gap: 7, fontSize: fontSize.md, color: state.fg, whiteSpace: "nowrap" }}>
          <span aria-hidden="true" style={{ width: 8, height: 8, borderRadius: "50%", background: state.dot }} />
          {stateLabel}
        </span>
        {(status === "reconnecting" || status === "disconnected") && canRetry && <Button size="sm" onClick={retry}>Retry</Button>}
      </div>

      <div style={{ gridColumn: "1 / -1", minHeight: 0, display: "flex", flexDirection: "column", gap: 12 }}>
        <div style={{ display: "flex", alignItems: "center", flexWrap: "wrap", gap: 8 }}>
          <Segmented label="Log view" testIdPrefix="log-view-" value={view} onChange={setPinnedView} items={[{ id: "build", label: "Build logs" }, { id: "deploy", label: "Deploy logs" }]} />
          <div style={{ position: "relative", flex: "1 1 180px" }}>
            <span style={{ position: "absolute", left: 11, top: 0, height: "100%", display: "flex", alignItems: "center", color: color.textSubtle, pointerEvents: "none" }}><SearchIcon size={15} /></span>
            <Input type="search" aria-label="Filter loaded lines" placeholder="Filter loaded lines" data-testid="log-filter" value={filter} onChange={(e) => setFilter(e.target.value)} style={{ height: 32, minHeight: 32, paddingLeft: 34 }} />
          </div>
          <div style={{ display: "flex", alignItems: "center", gap: 2 }}>
            <IconButton label="Wrap long lines" aria-pressed={wrap} icon={<WrapIcon />} onClick={() => onWrapChange(!wrap)} style={wrap ? { color: color.accentText, background: color.accentSoft } : undefined} />
            <CopyButton iconOnly label="Copy the lines shown" getValue={() => copyText(shown)} />
            <IconButton label="Download the lines shown" icon={<DownloadIcon />} disabled={shown.length === 0} onClick={download} />
            <Button variant="ghost" onClick={clearLogs}>Clear</Button>
          </div>
        </div>

        {error && <div role="alert" style={{ ...notice, color: state.fg, background: color.neutralSoft, border: `1px solid ${color.borderStrong}` }}>{error}</div>}

        {/* Failed deployment: the reason first (CTO-4, Task 10 D2) */}
        {failed && (
          <div role="status" data-testid="failure-summary" style={{ ...notice, color: color.text, background: color.dangerSoft, border: `1px solid ${color.dangerBorder}` }}>
            <div style={{ fontWeight: weight.semibold, color: color.dangerText, marginBottom: 2 }}>Deployment failed</div>
            {summary ?? (everConnected || status === "disconnected" ? noSummaryText(deploymentId) : "Loading the failure reason…")}
          </div>
        )}

        <div style={{ position: "relative", flex: 1, minHeight: 160, display: "flex", flexDirection: "column", border: `1px solid ${color.border}`, borderRadius: radius.card, background: color.bg, overflow: "hidden" }}>
          {/* Focusable, so the keyboard can scroll it. */}
          <div ref={scrollRef} onScroll={handleScroll} tabIndex={0} role="region" aria-label={view === "build" ? "Build logs" : "Deploy logs"} style={{ flex: 1, minHeight: 0, overflow: "auto", outlineOffset: -2 }}>
            {shown.length === 0 ? (
              <div style={{ padding: 40, fontSize: fontSize.base, color: color.textMuted, textAlign: "center" }}>
                {inView.length > 0
                  ? "No loaded line matches the filter."
                  : logs.length > 0
                    ? view === "build"
                      ? "No build lines for this deployment. Switch to Deploy logs."
                      : "No deploy lines yet. Switch to Build logs to see the build."
                    : emptyStateText(status, cleared)}
              </div>
            ) : (
              <div style={{ width: wrap ? undefined : "max-content", minWidth: "100%", padding: "10px 0", fontFamily: font.mono, fontSize: 12.5, lineHeight: lineHeight.log }}>
                {shown.map((log) => <LogLine key={entryKey(log)} log={log} wrap={wrap} />)}
              </div>
            )}
          </div>
          {away && shown.length > 0 && (
            <Button size="sm" icon={<ArrowDownIcon size={14} />} onClick={jumpToLatest} style={{ position: "absolute", bottom: 14, left: "50%", transform: "translateX(-50%)", background: color.surfaceOverlay, boxShadow: shadow.card }}>
              Jump to latest
            </Button>
          )}
        </div>
        <div role="status" style={{ minHeight: 18, marginTop: -4, fontSize: fontSize.sm, color: color.textSubtle, fontVariantNumeric: "tabular-nums" }}>
          {filtering && `${shown.length} of ${inView.length} ${inView.length === 1 ? "line" : "lines"}`}
        </div>
      </div>
    </>
  );
}

// Memoised: an entry keeps its identity, so a new line renders only itself.
const LogLine = memo(function LogLine({ log, wrap }: { log: LogEntry; wrap: boolean }) {
  const kind = lineKind(log);
  const word = SOURCE_WORD[log.source];
  return (
    <div
      data-kind={kind}
      style={{
        display: "grid", gridTemplateColumns: wrap ? "3px 62px minmax(0, 1fr)" : "3px 62px max-content", columnGap: 12, paddingRight: 14,
        ...(kind === "attempt" ? { borderTop: `1px dashed ${color.borderStrong}`, marginTop: 8, paddingTop: 8 } : {}),
        ...(kind === "hint" ? { background: color.warningSoft } : kind === "error" ? { background: color.dangerSoft } : {}),
      }}
    >
      <span aria-hidden="true" style={{ background: KIND_BAR[kind] ?? SOURCE_BAR[log.source], ...notCopied }} />
      <span title={`${SOURCE_TITLE[log.source]}, ${new Date(log.timestamp).toLocaleString()}`} style={{ color: color.textSubtle, ...notCopied }}>{formatTimestamp(log.timestamp)}</span>
      <span style={{ color: KIND_TEXT[kind] ?? (kind === "info" ? color.textMuted : color.text), whiteSpace: wrap ? "pre-wrap" : "pre", overflowWrap: wrap ? "anywhere" : undefined, fontWeight: kind === "attempt" ? weight.semibold : undefined }}>
        {word && <span style={{ marginRight: 8, color: log.source === "stderr" ? color.dangerText : log.source === "system" ? color.infoText : color.accentText, ...notCopied }}>{word}</span>}
        {log.message}
      </span>
    </div>
  );
});
