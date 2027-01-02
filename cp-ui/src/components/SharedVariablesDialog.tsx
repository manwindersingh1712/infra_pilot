import { createOnce } from "../lib/variableDrafts";
import { useEffect, useRef, useState, type CSSProperties, type FormEvent } from "react";
import { apiFetch, humanizeApiError } from "../lib/api";
import { keyProblem, refExpr, sharedDeletedNotice, SHARED_NAMESPACE } from "../lib/references";
import { isImeKey } from "../lib/ime";
import { SECRET_INPUT_PROPS, clippedValue, color, font, fontSize, inputStyle, noticeStyle, space, weight, radius } from "../lib/theme";
import { refocusInside } from "../hooks/useDialogFocus";
import { ConfirmDialog } from "./ConfirmDialog";
import { CopyIcon, EyeIcon, EyeOffIcon, PlusIcon, TrashIcon } from "./brand/icons";
import { Button } from "./ui/Button";
import { Dialog } from "./ui/Dialog";
import { EmptyState, ErrorState } from "./ui/states";
import { useToast } from "./ui/toast";
import { MASK, RowMenu, RowsSkeleton, VariableRow, VariableTable } from "./settings/VariableRows";

interface SharedVar {
  id: string;
  key: string;
  value: string;
}

const mono: CSSProperties = { fontFamily: font.mono, fontSize: fontSize.md };

// SharedVariablesDialog is the project's shared variables screen (Plan 4
// P2-6): variables that belong to the project, not to one service. A
// service reads one through ${{shared.NAME}} in its own variables; nothing
// is added to a service automatically. Values are masked until shown. readOnly: a
// viewer sees the names and copies references.
export function SharedVariablesDialog({ projectId, readOnly, open, onClose }: { projectId: string; readOnly: boolean; open: boolean; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const [vars, setVars] = useState<SharedVar[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loadFailed, setLoadFailed] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [adds, setAdds] = useState(0); // remounts the name field, which takes the focus, after each add
  const toast = useToast();
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [newKey, setNewKey] = useState("");
  const [newValue, setNewValue] = useState("");
  // One request per submit, also when Enter is pressed twice.
  const [once] = useState(createOnce);
  const [addBusy, setAddBusy] = useState(false);
  const latest = useRef({ newKey, newValue });
  latest.current = { newKey, newValue };
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null);
  const [visible, setVisible] = useState<Set<string>>(new Set());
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
      // Closing drops every decrypted or typed value.
      setAdding(false);
      setNewKey("");
      setNewValue("");
      setLoaded(false);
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
    setRevealed(null);
    setVisible(new Set());
    try {
      setVars(await apiFetch<SharedVar[]>(`/projects/${projectId}/variables`));
      setLoadFailed(null);
      setLoaded(true);
    } catch (err) {
      setLoadFailed(humanizeApiError(err));
    }
  }

  function add(e: FormEvent) {
    e.preventDefault();
    const key = newKey.trim();
    if (!key || keyProblem(key)) return;
    const mine = session.current;
    void once("add", async () => {
      setError(null);
      setNotice(null);
      setAddBusy(true);
      try {
        await apiFetch(`/projects/${projectId}/variables`, { method: "POST", body: JSON.stringify({ key, value: newValue }) });
        if (session.current !== mine) return; // closed meanwhile
        // Text typed while the request ran is the next draft: it stays.
        if (latest.current.newKey === newKey && latest.current.newValue === newValue) {
          setNewKey("");
          setNewValue("");
          setAdds((n) => n + 1);
        }
        setNotice(`Saved ${key}. Services that reference ${refExpr(SHARED_NAMESPACE, key)} get it on their next deploy.`);
      } catch (err) {
        if (session.current === mine) setError(humanizeApiError(err));
        return;
      } finally {
        setAddBusy(false);
      }
      await load();
    });
  }

  function remove(key: string) {
    setPendingDelete(null);
    void once(`delete:${key}`, async () => {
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
    });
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
      toast({ tone: "success", title: "Reference copied", detail: refExpr(SHARED_NAMESPACE, key) });
    } catch {
      toast({ tone: "danger", title: "Could not copy the reference" });
    }
  }

  // The form is gone: New variable, or whatever is first, takes the focus.
  function closeAdd() {
    setAdding(false);
    setNewKey("");
    setNewValue("");
    requestAnimationFrame(() => refocusInside(ref.current));
  }

  const keyIssue = newKey.trim() ? keyProblem(newKey.trim()) : null;

  return (
    <Dialog open={open} title="Shared variables" onClose={onClose} width={720}>
      <div ref={ref} style={{ display: "flex", flexDirection: "column", gap: space.lg }}>
        <p style={{ margin: 0, color: color.textMuted }}>
          Variables of this project that any service can use. Reference one in a service's Variables as{" "}
          <code style={{ ...mono, color: color.accentText }}>{refExpr(SHARED_NAMESPACE, "NAME")}</code>; a change applies when that service next deploys.
        </p>
        {error && <div role="alert" style={noticeStyle("error")}>{error}</div>}
        {notice && <div role="status" style={noticeStyle("info")}>{notice}</div>}

        <div style={{ display: "flex", alignItems: "center", gap: space.sm }}>
          <h3 style={{ flex: 1, margin: 0, fontSize: fontSize.base, fontWeight: weight.medium }}>
            {loaded ? `${vars.length} shared variable${vars.length === 1 ? "" : "s"}` : ""}
          </h3>
          {readOnly
            ? <span style={{ fontSize: fontSize.md, color: color.textMuted }}>Values are hidden from viewers.</span>
            : <Button data-autofocus icon={<PlusIcon size={14} />} onClick={() => setAdding(true)} disabled={adding}>New variable</Button>}
        </div>

        {adding && !readOnly && (
          <form
            onSubmit={add}
            aria-label="Add a shared variable"
            onKeyDown={(e) => {
              if (isImeKey(e.nativeEvent)) {
                // Enter picks a word here; it must not submit.
                if (e.key === "Enter") e.preventDefault();
                return;
              }
              if (e.key !== "Escape") return;
              e.stopPropagation();
              closeAdd();
            }}
            style={{ border: `1px solid ${color.accentBorder}`, borderRadius: radius.card, padding: space.md }}
          >
            <div style={{ display: "flex", gap: space.sm, alignItems: "center" }}>
              <input
                key={adds}
                autoFocus
                aria-label="Name"
                placeholder="NAME"
                {...SECRET_INPUT_PROPS}
                value={newKey}
                onChange={(e) => setNewKey(e.target.value)}
                className="cp-input"
                style={{ ...inputStyle, ...mono, flex: 1, minWidth: 0 }}
              />
              <input
                aria-label="Value"
                placeholder="value"
                {...SECRET_INPUT_PROPS}
                value={newValue}
                onChange={(e) => setNewValue(e.target.value)}
                className="cp-input"
                style={{ ...inputStyle, ...mono, flex: 1.6, minWidth: 0 }}
              />
              <Button type="submit" variant="primary" disabled={!newKey.trim() || !!keyIssue} loading={addBusy}>Add</Button>
              <Button variant="ghost" onClick={closeAdd}>Cancel</Button>
            </div>
            {keyIssue && <div role="status" style={{ fontSize: fontSize.sm, color: color.warningText, marginTop: 6 }}>{keyIssue}</div>}
            <div style={{ fontSize: fontSize.sm, color: color.textSubtle, marginTop: 6 }}>
              A shared value is used as written: a <code style={{ fontFamily: font.mono }}>{"${{…}}"}</code> inside it is not resolved.
            </div>
          </form>
        )}

        {loadFailed ? (
          <ErrorState headingLevel="h3" title="Could not load the shared variables" message={loadFailed} onRetry={() => void load()} />
        ) : !loaded ? (
          <RowsSkeleton label="Loading shared variables…" />
        ) : vars.length === 0 ? (
          !adding && (
            <EmptyState boxed headingLevel="h3" title="No shared variables yet" detail={readOnly ? "They are listed here once someone adds one." : "Add values several services need, such as an API key or a region."} />
          )
        ) : (
          <VariableTable label="Shared variables">
            {vars.map((v, i) => {
              const shown = visible.has(v.key) && !readOnly;
              const copy = { id: "copy", label: "Copy reference", icon: <CopyIcon size={15} />, onSelect: () => void copyRef(v.key) };
              return (
                <VariableRow
                  key={v.key}
                  name={v.key}
                  first={i === 0}
                  actions={
                    <RowMenu
                      name={v.key}
                      items={readOnly ? [copy] : [
                        { id: "show", label: shown ? "Hide value" : "Show value", icon: shown ? <EyeOffIcon size={15} /> : <EyeIcon size={15} />, onSelect: () => void toggle(v.key) },
                        copy,
                        { id: "delete", label: "Delete", icon: <TrashIcon size={15} />, danger: true, separator: true, onSelect: () => setPendingDelete(v.key) },
                      ]}
                    />
                  }
                >
                  <span style={{ ...mono, ...clippedValue(true), display: "block", color: shown ? color.text : color.textSubtle, userSelect: shown ? "text" : "none" }}>
                    {shown ? (revealed?.[v.key] ?? "…") : MASK}
                  </span>
                </VariableRow>
              );
            })}
          </VariableTable>
        )}
      </div>
      <ConfirmDialog
        open={pendingDelete !== null && !readOnly}
        title="Delete shared variable"
        message={`Delete the shared variable ${pendingDelete ?? ""}? Services that reference it will fail to deploy until the reference is removed.`}
        confirmLabel="Delete"
        onConfirm={() => pendingDelete !== null && remove(pendingDelete)}
        onCancel={() => setPendingDelete(null)}
      />
    </Dialog>
  );
}
