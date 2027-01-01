import { useEffect, useRef, useState, type CSSProperties, type FormEvent } from "react";
import { apiFetch, humanizeApiError } from "../lib/api";
import { keyProblem, refExpr, sharedDeletedNotice, SHARED_NAMESPACE } from "../lib/references";
import { buttonStyle, color, font, fontSize, inputStyle, noticeStyle, radius, space } from "../lib/theme";
import { refocusInside, useDialogFocus } from "../hooks/useDialogFocus";
import { ConfirmDialog } from "./ConfirmDialog";

interface SharedVar {
  id: string;
  key: string;
  value: string;
}

const mono: CSSProperties = { fontFamily: font.mono, fontSize: fontSize.md };

// SharedVariablesDialog is the project's shared variables screen (Plan 4
// P2-6): variables that belong to the project, not to one service. A
// service reads one through ${{shared.NAME}} in its own variables; nothing
// is added to a service automatically. Values are masked until shown.
export function SharedVariablesDialog({ projectId, open, onClose }: { projectId: string; open: boolean; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const onKeyDown = useDialogFocus(ref, open, onClose);
  const [vars, setVars] = useState<SharedVar[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [newKey, setNewKey] = useState("");
  const [newValue, setNewValue] = useState("");
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null);
  const [visible, setVisible] = useState<Set<string>>(new Set());
  const [copied, setCopied] = useState<string | null>(null);
  // The key whose delete waits for the in-app confirmation (RR-2).
  const [pendingDelete, setPendingDelete] = useState<string | null>(null);
  // Bumped whenever the dialog closes: a reveal answer that arrives after
  // that is dropped, so no decrypted value outlives the dialog (RR-3).
  const session = useRef(0);
  // Bumped after a delete finished: once the row (and the Delete button that
  // opened the confirmation) is gone, focus goes back into this dialog
  // instead of <body> (STAFF-6).
  const [deletedCount, setDeletedCount] = useState(0);
  useEffect(() => {
    if (deletedCount > 0) refocusInside(ref.current);
  }, [deletedCount]);

  useEffect(() => {
    if (!open) {
      session.current++;
      setPendingDelete(null);
      // Closing drops every decrypted value.
      setRevealed(null);
      setVisible(new Set());
      setNotice(null);
      setError(null);
      return;
    }
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, projectId]);

  async function load() {
    setLoading(true);
    setRevealed(null);
    setVisible(new Set());
    try {
      setVars(await apiFetch<SharedVar[]>(`/projects/${projectId}/variables`));
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  }

  async function add(e: FormEvent) {
    e.preventDefault();
    const key = newKey.trim();
    if (!key || keyProblem(key)) return;
    setError(null);
    setNotice(null);
    try {
      await apiFetch(`/projects/${projectId}/variables`, { method: "POST", body: JSON.stringify({ key, value: newValue }) });
      setNewKey("");
      setNewValue("");
      setNotice(`Saved ${key}. Services that reference ${refExpr(SHARED_NAMESPACE, key)} get it on their next deploy.`);
      await load();
    } catch (err) {
      setError(humanizeApiError(err));
    }
  }

  async function remove(key: string) {
    setPendingDelete(null);
    setError(null);
    setNotice(null);
    try {
      await apiFetch(`/projects/${projectId}/variables/${encodeURIComponent(key)}`, { method: "DELETE" });
      await load();
      setNotice(sharedDeletedNotice(key));
      setDeletedCount((n) => n + 1);
    } catch (err) {
      setError(humanizeApiError(err));
    }
  }

  // Show fetches that one value only (?reveal=true&keys=KEY, SEC-2); Hide
  // drops it from memory.
  async function toggle(key: string) {
    const hiding = visible.has(key);
    if (!hiding && revealed?.[key] === undefined) {
      const mine = session.current;
      try {
        const data = await apiFetch<SharedVar[]>(`/projects/${projectId}/variables?reveal=true&keys=${encodeURIComponent(key)}`);
        if (session.current !== mine) return; // closed meanwhile (RR-3)
        const v = data.find((x) => x.key === key);
        if (!v) return;
        setRevealed((prev) => ({ ...(prev ?? {}), [key]: v.value }));
      } catch (err) {
        if (session.current === mine) setError(humanizeApiError(err));
        return;
      }
    }
    const next = new Set(visible);
    if (hiding) next.delete(key);
    else next.add(key);
    setVisible(next);
    if (hiding) {
      setRevealed((prev) => {
        if (!prev) return prev;
        const rest = { ...prev };
        delete rest[key];
        return Object.keys(rest).length > 0 ? rest : null;
      });
    }
  }

  async function copyRef(key: string) {
    try {
      await navigator.clipboard.writeText(refExpr(SHARED_NAMESPACE, key));
      setCopied(key);
      setTimeout(() => setCopied((c) => (c === key ? null : c)), 1500);
    } catch {
      setError("Could not copy to the clipboard.");
    }
  }

  if (!open) return null;
  const keyIssue = newKey.trim() ? keyProblem(newKey.trim()) : null;
  const small: CSSProperties = { ...buttonStyle("secondary"), padding: "4px 10px", fontSize: fontSize.sm };

  return (
    <div
      style={{ position: "fixed", inset: 0, zIndex: 300, background: "rgba(0,0,0,0.6)", display: "flex", alignItems: "center", justifyContent: "center" }}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        ref={ref}
        role="dialog"
        aria-modal="true"
        aria-labelledby="shared-vars-title"
        onKeyDown={onKeyDown}
        style={{
          width: "min(720px, calc(100vw - 48px))", maxHeight: "calc(100vh - 96px)", overflowY: "auto", background: color.surface,
          border: `1px solid ${color.border}`, borderRadius: radius.xl, boxShadow: "0 24px 64px rgba(0,0,0,0.6)", color: color.text,
          fontFamily: font.sans,
        }}
      >
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start", padding: `${space.xl}px ${space.xl}px ${space.md}px` }}>
          <div>
            <h2 id="shared-vars-title" style={{ margin: 0, fontSize: fontSize.xl, fontWeight: 600 }}>Shared variables</h2>
            <p style={{ margin: `${space.xs}px 0 0`, fontSize: fontSize.md, color: color.textMuted, lineHeight: 1.5 }}>
              Variables of this project that any service can use. Reference one in a service's Variables as{" "}
              <code style={{ ...mono, color: color.accentText }}>{refExpr(SHARED_NAMESPACE, "NAME")}</code>; a change applies when that service next deploys.
            </p>
          </div>
          <button type="button" onClick={onClose} aria-label="Close" style={{ ...buttonStyle("secondary"), padding: "4px 10px" }}>Close</button>
        </div>

        <div style={{ padding: `0 ${space.xl}px ${space.xl}px` }}>
          {error && <div role="alert" style={{ ...noticeStyle("error"), marginBottom: space.md }}>{error}</div>}
          {notice && <div role="status" style={{ ...noticeStyle("info"), marginBottom: space.md }}>{notice}</div>}

          <form onSubmit={add} aria-label="Add a shared variable" style={{ marginBottom: space.lg }}>
            <div style={{ display: "flex", gap: space.sm }}>
              <input
                data-autofocus
                aria-label="Name"
                placeholder="NAME"
                autoComplete="off"
                spellCheck={false}
                value={newKey}
                onChange={(e) => setNewKey(e.target.value)}
                style={{ ...inputStyle, ...mono, flex: 1 }}
              />
              <input
                aria-label="Value"
                placeholder="value"
                autoComplete="off"
                spellCheck={false}
                value={newValue}
                onChange={(e) => setNewValue(e.target.value)}
                style={{ ...inputStyle, ...mono, flex: 1.5 }}
              />
              <button type="submit" disabled={!newKey.trim() || !!keyIssue} style={buttonStyle("primary", !newKey.trim() || !!keyIssue)}>Add</button>
            </div>
            {keyIssue && <div style={{ fontSize: fontSize.sm, color: color.warningText, marginTop: space.xs }}>{keyIssue}</div>}
            <div style={{ fontSize: fontSize.sm, color: color.textSubtle, marginTop: space.xs }}>
              A shared value is used as written: a <code style={mono}>{"${{…}}"}</code> inside it is not resolved.
            </div>
          </form>

          {loading ? (
            <div style={{ textAlign: "center", padding: space.xxl, color: color.textMuted }}>Loading…</div>
          ) : vars.length === 0 ? (
            <div style={{ textAlign: "center", padding: space.xxl, color: color.textMuted, borderRadius: radius.lg, border: `1px dashed ${color.border}` }}>
              <div style={{ color: color.text, fontWeight: 500 }}>No shared variables yet</div>
              <div style={{ fontSize: fontSize.sm, marginTop: space.xs }}>Add values several services need, such as an API key or a region.</div>
            </div>
          ) : (
            <div role="table" aria-label="Shared variables" style={{ border: `1px solid ${color.border}`, borderRadius: radius.lg, overflow: "hidden" }}>
              {vars.map((v, i) => {
                const shown = visible.has(v.key);
                return (
                  <div role="row" key={v.key} style={{ display: "grid", gridTemplateColumns: "minmax(120px, 0.8fr) 1.4fr auto", gap: space.md, alignItems: "center", padding: "10px 12px", borderTop: i === 0 ? "none" : `1px solid ${color.border}` }}>
                    <span role="cell" title={v.key} style={{ ...mono, fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{v.key}</span>
                    <span role="cell" title={shown ? revealed?.[v.key] : undefined} style={{ ...mono, color: shown ? color.text : color.textSubtle, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", userSelect: shown ? "text" : "none" }}>
                      {shown ? (revealed?.[v.key] ?? "…") : "••••••••"}
                    </span>
                    <span role="cell" style={{ display: "flex", gap: space.xs }}>
                      <button type="button" style={small} onClick={() => copyRef(v.key)} aria-label={`Copy the reference to ${v.key}`}>
                        {copied === v.key ? "Copied" : "Copy ref"}
                      </button>
                      <button type="button" style={small} onClick={() => toggle(v.key)} aria-label={`${shown ? "Hide" : "Show"} ${v.key}`}>{shown ? "Hide" : "Show"}</button>
                      <button type="button" style={{ ...buttonStyle("danger"), padding: "4px 10px", fontSize: fontSize.sm }} onClick={() => setPendingDelete(v.key)} aria-label={`Delete ${v.key}`}>Delete</button>
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </div>
        <ConfirmDialog
          open={pendingDelete !== null}
          title="Delete shared variable"
          message={`Delete the shared variable ${pendingDelete ?? ""}? Services that reference it will fail to deploy until the reference is removed.`}
          confirmLabel="Delete"
          onConfirm={() => pendingDelete !== null && void remove(pendingDelete)}
          onCancel={() => setPendingDelete(null)}
        />
      </div>
    </div>
  );
}
