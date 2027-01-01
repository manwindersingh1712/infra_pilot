// Times in words for the deployment cards. Pure: the caller passes the clock
// ("now", in ms), so scripts/checks/deployments.ts can test it.
const MINUTE = 60;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

const count = (n: number, unit: string) => `${n} ${unit}${n === 1 ? "" : "s"}`;

// Whole seconds since iso. A server clock a little ahead of the browser's
// counts as now; an unreadable time is null.
function secondsSince(iso: string, now: number): number | null {
  const at = Date.parse(iso);
  return Number.isNaN(at) ? null : Math.max(0, Math.floor((now - at) / 1000));
}

// relativeTime: "just now", "3 minutes ago", "5 hours ago", "12 days ago";
// after 30 days the date. "" for an unreadable time.
export function relativeTime(iso: string, now: number): string {
  const s = secondsSince(iso, now);
  if (s === null) return "";
  if (s < MINUTE) return "just now";
  if (s < HOUR) return `${count(Math.floor(s / MINUTE), "minute")} ago`;
  if (s < DAY) return `${count(Math.floor(s / HOUR), "hour")} ago`;
  if (s < 30 * DAY) return `${count(Math.floor(s / DAY), "day")} ago`;
  return new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });
}

// startedText counts a running deployment up by the second: "Started 48
// seconds ago", "Started 2 min 5 s ago", "Started 1 h 4 min ago".
export function startedText(iso: string, now: number): string {
  const s = secondsSince(iso, now);
  if (s === null) return "";
  if (s < MINUTE) return `Started ${count(s, "second")} ago`;
  if (s < HOUR) return `Started ${Math.floor(s / MINUTE)} min ${s % MINUTE} s ago`;
  return `Started ${Math.floor(s / HOUR)} h ${Math.floor((s % HOUR) / MINUTE)} min ago`;
}
