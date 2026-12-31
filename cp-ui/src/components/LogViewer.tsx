import { useRef, useEffect, useState } from "react";
import { useLogs, type LogEntry, type LogStatus } from "../hooks/useLogs";
import { emptyStateText, entryKey } from "../lib/logStream";
import { defaultView, failureSummary, filterView, lineKind, noSummaryText, type LineKind, type LogView } from "../lib/deployLogs";

interface LogViewerProps {
  deploymentId: string;
  // The deployment's status: picks the Build or Deploy view by default and,
  // for a failed deployment, shows the failure summary on top.
  deploymentStatus?: string;
}

const sourceColors: Record<LogEntry["source"], string> = {
  stdout: "#e5e7eb",
  stderr: "#fca5a5",
  system: "#93c5fd",
  build: "#c4b5fd",
  predeploy: "#5eead4",
};

const sourceLabels: Record<LogEntry["source"], string> = {
  stdout: "OUT",
  stderr: "ERR",
  system: "SYS",
  build: "BLD",
  predeploy: "PRE",
};

// Infra Pilot's own lines: errors red, hints amber (Task 7 carry 7).
const kindColors: Partial<Record<LineKind, string>> = {
  error: "#f87171",
  hint: "#fbbf24",
};

const AMBER = { text: "#fbbf24", bg: "rgba(245,158,11,0.08)", border: "rgba(245,158,11,0.25)" };

const badges: Record<LogStatus, { label: string; color: string; rgb: string }> = {
  live: { label: "Live", color: "#22c55e", rgb: "34,197,94" },
  reconnecting: { label: "Reconnecting…", color: "#f59e0b", rgb: "245,158,11" },
  paused: { label: "Paused", color: "#9ca3af", rgb: "156,163,175" },
  disconnected: { label: "Disconnected", color: "#ef4444", rgb: "239,68,68" },
};

const headerButton = {
  fontSize: 12,
  padding: "6px 12px",
  borderRadius: "4px",
  border: "1px solid rgba(255,255,255,0.1)",
  background: "rgba(255,255,255,0.05)",
  color: "#e5e7eb",
  cursor: "pointer",
  transition: "background 0.2s",
} as const;

const hoverOn = (e: React.MouseEvent<HTMLButtonElement>) => {
  e.currentTarget.style.background = "rgba(255,255,255,0.1)";
};
const hoverOff = (e: React.MouseEvent<HTMLButtonElement>) => {
  e.currentTarget.style.background = "rgba(255,255,255,0.05)";
};

function formatTimestamp(timestamp: string): string {
  const date = new Date(timestamp);
  return date.toLocaleTimeString("en-US", {
    hour12: false,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit"
  });
}

export function LogViewer({ deploymentId, deploymentStatus }: LogViewerProps) {
  const { logs, status, everConnected, canRetry, cleared, error, clearLogs, retry } = useLogs({ deploymentId });
  // null = follow the deployment (Build while building, Deploy after); a
  // click on the toggle pins the choice.
  const [pinnedView, setPinnedView] = useState<LogView | null>(null);
  const view = pinnedView ?? defaultView(deploymentStatus, logs);
  const shown = filterView(view, logs);
  const failed = deploymentStatus === "failed";
  // Keep the last summary found, so Clear does not turn it into "the log does
  // not show why" (STAFF-4). Adjusting state while rendering is React's
  // pattern for state derived from props.
  const found = failed ? failureSummary(logs) : null;
  const [keptSummary, setKeptSummary] = useState<string | null>(null);
  if (found !== null && found !== keptSummary) setKeptSummary(found);
  const summary = found ?? (failed ? keptSummary : null);
  const badge = badges[status];
  const badgeLabel = status === "reconnecting" && !everConnected ? "Connecting…" : badge.label;
  const scrollRef = useRef<HTMLDivElement>(null);
  const shouldAutoScroll = useRef(true);

  // Auto-scroll to bottom
  useEffect(() => {
    if (scrollRef.current && shouldAutoScroll.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    }
  }, [logs, view]);

  const handleScroll = () => {
    if (scrollRef.current) {
      const { scrollTop, scrollHeight, clientHeight } = scrollRef.current;
      shouldAutoScroll.current = scrollHeight - scrollTop - clientHeight < 50;
    }
  };

  return (
    <div style={{
      border: "1px solid rgba(255,255,255,0.1)",
      borderRadius: 8,
      overflow: "hidden",
      height: "100%",
      display: "flex",
      flexDirection: "column",
      background: "#0a0a0a",
    }}>
      {/* Header */}
      <div
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          padding: "12px 16px",
          background: "rgba(255,255,255,0.03)",
          borderBottom: "1px solid rgba(255,255,255,0.1)",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
          <span style={{ fontWeight: 600, color: "#fff" }}>Logs</span>
          <span
            role="status"
            data-testid="log-status"
            style={{
              fontSize: 12,
              padding: "2px 8px",
              borderRadius: 4,
              background: `rgba(${badge.rgb},0.1)`,
              color: badge.color,
              border: `1px solid rgba(${badge.rgb},0.2)`,
            }}
          >
            {badgeLabel}
          </span>
        </div>
        <div style={{ display: "flex", gap: 8 }}>
          <div role="group" aria-label="Log view" style={{ display: "flex", border: "1px solid rgba(255,255,255,0.1)", borderRadius: 4, overflow: "hidden" }}>
            {(["build", "deploy"] as const).map((v) => (
              <button
                key={v}
                data-testid={`log-view-${v}`}
                aria-pressed={view === v}
                onClick={() => setPinnedView(v)}
                style={{
                  fontSize: 12,
                  padding: "6px 12px",
                  border: "none",
                  background: view === v ? "rgba(139,92,246,0.25)" : "rgba(255,255,255,0.03)",
                  color: view === v ? "#ddd6fe" : "#9ca3af",
                  cursor: "pointer",
                }}
              >
                {v === "build" ? "Build" : "Deploy"}
              </button>
            ))}
          </div>
          {(status === "reconnecting" || status === "disconnected") && canRetry && (
            <button onClick={retry} style={headerButton} onMouseEnter={hoverOn} onMouseLeave={hoverOff}>
              Retry
            </button>
          )}
          <button onClick={clearLogs} style={headerButton} onMouseEnter={hoverOn} onMouseLeave={hoverOff}>
            Clear
          </button>
        </div>
      </div>

      {/* Error message */}
      {error && (
        <div
          role="alert"
          style={{
            padding: "12px 16px",
            background: `rgba(${badge.rgb},0.1)`,
            color: badge.color,
            fontSize: 12,
            borderBottom: `1px solid rgba(${badge.rgb},0.2)`,
          }}
        >
          {error}
        </div>
      )}

      {/* Failed deployment: the reason first (CTO-4, Task 10 D2) */}
      {failed && (
        <div
          role="status"
          data-testid="failure-summary"
          style={{
            padding: "12px 16px",
            background: "rgba(239,68,68,0.08)",
            color: "#fca5a5",
            fontSize: 13,
            lineHeight: 1.5,
            borderBottom: "1px solid rgba(239,68,68,0.2)",
          }}
        >
          <div style={{ fontWeight: 600, color: "#f87171", marginBottom: 2 }}>Deployment failed</div>
          {summary ?? (everConnected || status === "disconnected" ? noSummaryText(deploymentId) : "Loading the failure reason…")}
        </div>
      )}

      {/* Log content */}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        style={{
          flex: 1,
          overflow: "auto",
          background: "#0a0a0a",
          fontFamily: 'ui-monospace, SFMono-Regular, "SF Mono", Consolas, monospace',
          fontSize: 13,
          lineHeight: 1.5,
        }}
      >
        {shown.length === 0 ? (
          <div
            style={{
              padding: 40,
              color: "#6b7280",
              textAlign: "center",
            }}
          >
            {logs.length > 0
              ? view === "build"
                ? "No build lines for this deployment. Switch to Deploy."
                : "No deploy lines yet. Switch to Build to see the build."
              : emptyStateText(status, cleared)}
          </div>
        ) : (
          shown.map((log) => {
            const kind = lineKind(log);
            const color = kindColors[kind] ?? sourceColors[log.source];
            return (
            <div
              key={entryKey(log)}
              data-kind={kind}
              style={{
                display: "flex",
                padding: "2px 16px",
                borderBottom: "1px solid rgba(255,255,255,0.05)",
                ...(kind === "attempt" ? { borderTop: `1px dashed ${AMBER.border}`, marginTop: 6, paddingTop: 6 } : {}),
                ...(kind === "hint" ? { background: AMBER.bg } : {}),
              }}
            >
              <span
                style={{
                  color: "#6b7280",
                  minWidth: 70,
                  flexShrink: 0,
                }}
              >
                {formatTimestamp(log.timestamp)}
              </span>
              <span
                style={{
                  color: sourceColors[log.source],
                  minWidth: 40,
                  flexShrink: 0,
                  fontWeight: 600,
                }}
              >
                {sourceLabels[log.source]}
              </span>
              <span
                style={{
                  color,
                  whiteSpace: "pre-wrap",
                  wordBreak: "break-all",
                  fontWeight: kind === "attempt" ? 600 : undefined,
                }}
              >
                {log.message}
              </span>
            </div>
            );
          })
        )}
      </div>
    </div>
  );
}
