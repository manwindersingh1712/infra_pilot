// Pure helpers of the log viewer's filter, copy and download.
import type { LogEntry } from "../../lib/logStream.ts";

// filterLines keeps the lines whose message holds the text, in any case.
export function filterLines<T extends Pick<LogEntry, "message">>(text: string, lines: T[]): T[] {
  const q = text.trim().toLowerCase();
  return q === "" ? lines : lines.filter((l) => l.message.toLowerCase().includes(q));
}

// copyText is the messages alone, as a selection with the mouse gives.
export function copyText(lines: Pick<LogEntry, "message">[]): string {
  return lines.map((l) => l.message).join("\n");
}

// fileText is the downloaded file: a time in front of every message.
export function fileText(lines: Pick<LogEntry, "message" | "timestamp">[]): string {
  return lines.map((l) => `${l.timestamp} ${l.message}\n`).join("");
}

export function logFileName(deploymentId: string, view: string): string {
  return `${deploymentId}-${view}.log`;
}
