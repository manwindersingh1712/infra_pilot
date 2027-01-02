import { createOnce, envRecord, notSavedText, rebaseStored, variablesDirty, withoutKey } from "../lib/variableDrafts";
import { useEffect, useRef, useState, type CSSProperties, type FormEvent } from "react";
import { limitedChecks, writableRefs } from "../lib/access";
import { apiFetch, humanizeApiError } from "../lib/api";
import { ApiError } from "../lib/errors";
import {
  RAILPACK_BOOLEAN_NOTE, RAILPACK_BOOLEAN_VARS, RAILPACK_OTHER_VARS, RAILPACK_VERSION_NOTE, RAILPACK_VERSION_VARS,
  VARIABLES_HELP_BAKED, VARIABLES_HELP_DOCKERFILE, VARIABLES_HELP_DOCKERFILE_LEAD, VARIABLES_HELP_INTRO,
  VARIABLES_HELP_LEGACY_DOCKER_PORT, VARIABLES_HELP_MASK, VARIABLES_HELP_PORT, VARIABLES_HELP_RAILPACK,
  VARIABLES_HELP_RAILPACK_LEAD, VARIABLES_HELP_RAILPACK_RESERVED,
} from "../lib/settings";
import {
  checkRefs, diffSummary, diffVars, ENV_CHANGED_EVENT, findRefs, generatedPasswordKey, hasMalformedRef, isGeneratedPassword, keyProblem,
  MALFORMED_REF_TEXT, parseDotenv, parseRefData, refCheckText, refExpr, savedRowChecks, serializeDotenv, type RefCheck, type RefData,
} from "../lib/references";
import { isImeKey } from "../lib/ime";
import { SECRET_INPUT_PROPS, clippedValue, color, font, fontSize, inputStyle, noticeStyle, radius, space, weight, layout } from "../lib/theme";
import { revealByKeys } from "../lib/serviceActions";
import { HelpText } from "./HelpText";
import { ReferenceInput } from "./ReferenceInput";
import { ConfirmDialog } from "./ConfirmDialog";
import { CopyIcon, EditIcon, EyeIcon, EyeOffIcon, PlusIcon, TrashIcon } from "./brand/icons";
import { Button } from "./ui/Button";
import type { MenuItem } from "./ui/Menu";
import { EmptyState, ErrorState } from "./ui/states";
import { useToast } from "./ui/toast";
import { MASK, RowMenu, RowsSkeleton, VariableRow, VariableTable } from "./settings/VariableRows";

interface EnvVar {
  id: string;
  key: string;
  value: string;
  // P2-6: a value made only of references is listed as written (PROD-2);
  // references are the "<ns>.<KEY>" names of any value, masked or not (PROD-1).
  reference?: boolean;
  references?: string[];
}

const mono: CSSProperties = { fontFamily: font.mono, fontSize: fontSize.md };

const REFERENCES_HELP =
  "Reference another service's variable with `${{service.VARIABLE}}` (the service's name as in its private domain, e.g. `${{postgres.DATABASE_URL}}`) and a shared variable with `${{shared.VARIABLE}}`. Type `${{` for suggestions. References are resolved when this service deploys, one level deep; an unknown one fails the deploy. Any text of the form `${{name.VARIABLE}}` is read as a reference; there is no way to escape it. A value made only of references holds no secret and is shown as written.";

function VariablesHelp({ serviceType }: { serviceType: string }) {
  const p = { margin: "6px 0" } as const;
  const code = (names: string[]) => <HelpText text={names.map((n) => "`" + n + "`").join(", ")} />;
  // A legacy docker service builds through Detect with its Dockerfile
  // (variables as build secrets); only its port rules are the old ones
  // (STAFF-3). nodejs/nextjs/react no longer build until converted (Task 13
  // step 5), so they show the help of the service they will become.
  const legacyDocker = serviceType === "docker";
  return (
    <details data-testid="variables-help" style={{ fontSize: fontSize.sm, color: color.textMuted, lineHeight: 1.6 }}>
      <summary style={{ cursor: "pointer", color: color.textMuted }}>How builds and the service use variables</summary>
      <p style={p}><HelpText text={VARIABLES_HELP_INTRO} /></p>
      <p style={p}><HelpText text={REFERENCES_HELP} /></p>
      {!legacyDocker && (
        <div style={p}>
          <strong style={{ color: color.text }}>{VARIABLES_HELP_RAILPACK_LEAD}</strong> {VARIABLES_HELP_RAILPACK}
          <ul style={{ margin: "4px 0", paddingLeft: "18px" }}>
            <li>{code(RAILPACK_VERSION_VARS)} {RAILPACK_VERSION_NOTE}</li>
            <li>{code(RAILPACK_BOOLEAN_VARS)} {RAILPACK_BOOLEAN_NOTE}</li>
            <li>{code(RAILPACK_OTHER_VARS)}</li>
          </ul>
          <HelpText text={VARIABLES_HELP_RAILPACK_RESERVED} />
        </div>
      )}
      <p style={p}>
        <strong style={{ color: color.text }}>{VARIABLES_HELP_DOCKERFILE_LEAD}</strong> <HelpText text={VARIABLES_HELP_DOCKERFILE} />
      </p>
      <p style={p}><HelpText text={VARIABLES_HELP_BAKED} /></p>
      <p style={p}><HelpText text={VARIABLES_HELP_MASK} /></p>
      <p style={p}><HelpText text={legacyDocker ? VARIABLES_HELP_LEGACY_DOCKER_PORT : VARIABLES_HELP_PORT} /></p>
    </details>
  );
}

// RefHints lists each reference of a value and whether the project has it,
// plus warnings (a malformed ${{, open question 2).
// limited: the user may use only some of them (refCheckText).
function RefHints({ checks, warnings = [], limited = false }: { checks: RefCheck[]; warnings?: string[]; limited?: boolean }) {
  if (checks.length === 0 && warnings.length === 0) return null;
  const warn = { fontSize: fontSize.sm, color: color.warningText, lineHeight: 1.5 } as const;
  return (
    <ul style={{ listStyle: "none", margin: `${space.xs}px 0 0`, padding: 0, display: "flex", flexDirection: "column", gap: 2 }}>
      {checks.map((c, i) => (
        <li key={`${c.label}-${i}`} style={c.status === "ok" ? { ...warn, color: color.textMuted } : warn}>
          <span aria-hidden="true" style={{ marginRight: space.xs }}>{c.status === "ok" ? "→" : "!"}</span>
          {refCheckText(c, limited)}
        </li>
      ))}
      {warnings.map((w, i) => (
        <li key={`w-${i}`} style={warn}>
          <span aria-hidden="true" style={{ marginRight: space.xs }}>!</span>
          {w}
        </li>
      ))}
    </ul>
  );
}

const refusedBorder: CSSProperties = { border: `1px solid ${color.danger}` };

// Refused is the reference_forbidden of a field, in words below it.
function Refused({ id, text }: { id: string; text: string }) {
  return <div id={id} role="alert" data-testid="reference-refused" style={{ marginTop: 6, fontSize: fontSize.sm, color: color.dangerText, lineHeight: 1.5, overflowWrap: "anywhere" }}>{text}</div>;
}

// RefValue shows a revealed value with its references highlighted.
function RefValue({ value }: { value: string }) {
  const refs = findRefs(value);
  if (refs.length === 0) return <>{value}</>;
  const parts: React.ReactNode[] = [];
  let last = 0;
  refs.forEach((r, i) => {
    parts.push(value.slice(last, r.start));
    parts.push(
      <span key={i} style={{ color: color.accentText, background: color.accentSoft, borderRadius: radius.sm, padding: "0 3px" }}>
        {value.slice(r.start, r.end)}
      </span>,
    );
    last = r.end;
  });
  parts.push(value.slice(last));
  return <>{parts}</>;
}

// VariablesTab is a service's Variables tab (Plan 4 P2-6 on the design
// tokens): the variables (masked until shown) with a menu per row, an add row
// with ${{ autocomplete and reference hints, and a raw .env editor.
// onDirtyChange reports text that is not saved yet (a new variable, an edited
// row, the raw editor), so the panel can ask before it goes. viewOnly: a viewer
// sees the names and copies references, and nothing else. changeable: the
// services whose variables the user may reference, null for all of them and the
// shared ones. partial: the user sees only parts of the project, so a
// reference to what they cannot see is not reported as a mistake.
export function VariablesTab({ serviceId, serviceType, projectId, viewOnly = false, changeable = null, partial = false, onDirtyChange }: { changeable?: ReadonlySet<string> | null; partial?: boolean; serviceId: string; viewOnly?: boolean; serviceType: string; projectId: string; onDirtyChange?: (dirty: boolean) => void }) {
  const [envVars, setEnvVars] = useState<EnvVar[]>([]);
  const [loading, setLoading] = useState(false);
  // False until the first answer: no empty state before it.
  const [loaded, setLoaded] = useState(false);
  const [loadFailed, setLoadFailed] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [adds, setAdds] = useState(0); // remounts the name field, which takes the focus, after each add
  const [pendingDelete, setPendingDelete] = useState<string | null>(null);
  const newButton = useRef<HTMLButtonElement>(null);
  const toast = useToast();
  const [newKey, setNewKey] = useState("");
  const [newValue, setNewValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  // A reference the user may not use, at the field it was typed in: "add",
  // "raw" or "edit". Typing clears it.
  const [refused, setRefused] = useState<{ at: "add" | "edit" | "raw"; text: string } | null>(null);
  const refusedId = `refused-${serviceId}`;
  function saveFailed(err: unknown, at: "add" | "edit") {
    if (err instanceof ApiError && err.code === "reference_forbidden") setRefused({ at, text: humanizeApiError(err) });
    else setError(humanizeApiError(err));
  }
  const [visible, setVisible] = useState<Set<string>>(new Set());
  // Plain values: Show fetches only that key (?reveal=true&keys=KEY, SEC-2);
  // the raw editor fetches all of them, into rawBase. The list endpoint
  // returns masked values (pure references excepted).
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null);
  const [refData, setRefData] = useState<RefData>({ services: [], shared: [] });
  const [raw, setRaw] = useState<string | null>(null); // the raw editor's text; null = closed
  // What the editor compares against: the values that are stored. rawStart is
  // the text it opened with; null once a save failed halfway.
  const [rawBase, setRawBase] = useState<Record<string, string>>({});
  const [rawStart, setRawStart] = useState<string | null>(null);
  // The raw editor's save waits for the in-app confirmation of its deletes
  // (P2-6 re-review RR-2).
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [saving, setSaving] = useState(false);
  // One request per submit: a second Enter does nothing while the first runs.
  const [once] = useState(createOnce);
  const [addBusy, setAddBusy] = useState(false);
  const [editBusy, setEditBusy] = useState<string | null>(null);
  // PROD-7: the row being edited in place (POST of the same key overwrites).
  const [editing, setEditing] = useState<{ key: string; value: string; stored: string } | null>(null);
  const latest = useRef({ newKey, newValue, editing });
  latest.current = { newKey, newValue, editing };
  // What to do once the user agreed to drop the unsaved text.
  const [discard, setDiscard] = useState<{ go: () => void } | null>(null);
  const dirty = variablesDirty({ adding, newKey, newValue, editing, raw, rawStart });
  const reportDirty = useRef(onDirtyChange);
  reportDirty.current = onDirtyChange;
  useEffect(() => {
    reportDirty.current?.(dirty);
  }, [dirty]);
  // The tab is gone, and its drafts with it.
  useEffect(() => () => reportDirty.current?.(false), []);
  // PROD-2: the row whose menu button takes the focus back once its inline
  // form is gone (Save, Cancel, Escape), unless the user moved on meanwhile.
  const refocusKey = useRef<string | null>(null);
  const tableRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const key = refocusKey.current;
    if (editing !== null || key === null) return;
    refocusKey.current = null;
    if (document.activeElement !== document.body) return;
    const buttons = Array.from(tableRef.current?.querySelectorAll<HTMLElement>("[data-row-key]") ?? []);
    buttons.find((b) => b.dataset.rowKey === key)?.focus();
  }, [editing]);

  // The form (or the deleted row) that had the focus is gone: New variable
  // takes it, unless the user moved on.
  const [gone, setGone] = useState(0);
  useEffect(() => {
    if (gone > 0 && document.activeElement === document.body) newButton.current?.focus();
  }, [gone]);

  function closeAdd() {
    setRefused(null);
    setGone((n) => n + 1);
    setAdding(false);
    setNewKey("");
    setNewValue("");
  }

  function closeEdit(key: string) {
    setRefused(null);
    refocusKey.current = key;
    setEditing(null);
  }

  // Responses for a service the panel no longer shows must be dropped.
  const currentService = useRef(serviceId);
  useEffect(() => {
    currentService.current = serviceId;
    setRaw(null);
    void loadEnvVars();
    void loadRefs();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serviceId]);

  // PROD-6: the canvas suggestion added a variable to this service. The raw
  // editor keeps its text (reloading would reset what it diffs against).
  const rawOpen = useRef(false);
  rawOpen.current = raw !== null;
  useEffect(() => {
    function onChanged(e: Event) {
      if ((e as CustomEvent<string>).detail !== serviceId) return;
      void loadRefs();
      if (rawOpen.current) setNotice("Variables changed outside this editor. Cancel and reopen it to see them.");
      else void loadEnvVars();
    }
    window.addEventListener(ENV_CHANGED_EVENT, onChanged);
    return () => window.removeEventListener(ENV_CHANGED_EVENT, onChanged);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serviceId]);

  async function loadRefs() {
    try {
      const data = parseRefData(await apiFetch<unknown>(`/projects/${projectId}/references`));
      if (currentService.current === serviceId) setRefData(data);
    } catch {
      // Autocomplete and hints only: the tab works without them.
    }
  }

  async function loadEnvVars() {
    setLoading(true);
    setRevealed(null);
    setVisible(new Set());
    try {
      const data = await apiFetch<EnvVar[]>(`/services/${serviceId}/env`);
      if (currentService.current !== serviceId) return;
      setEnvVars(data);
      setLoadFailed(null);
      setLoaded(true);
    } catch (err) {
      if (currentService.current === serviceId) setLoadFailed(humanizeApiError(err));
    } finally {
      if (currentService.current === serviceId) setLoading(false);
    }
  }

  // fetchStored reads every plain value, for the raw editor only.
  async function fetchStored(): Promise<EnvVar[] | null> {
    const data = await apiFetch<EnvVar[]>(`/services/${serviceId}/env?reveal=true`);
    return currentService.current === serviceId ? data : null;
  }

  // revealKey fetches one plain value (SEC-2) and returns it (undefined on
  // failure). A key the API's ?keys= list cannot name (a comma or outer
  // spaces, RR-4) is read from the full reveal; only that key is kept.
  async function revealKey(key: string): Promise<string | undefined> {
    if (revealed?.[key] !== undefined) return revealed[key];
    try {
      const q = revealByKeys(key) ? `?reveal=true&keys=${encodeURIComponent(key)}` : "?reveal=true";
      const data = await apiFetch<EnvVar[]>(`/services/${serviceId}/env${q}`);
      if (currentService.current !== serviceId) return undefined;
      const v = data.find((x) => x.key === key);
      if (!v) return undefined;
      setRevealed((prev) => ({ ...(prev ?? {}), [key]: v.value }));
      return v.value;
    } catch (err) {
      setError(humanizeApiError(err));
      return undefined;
    }
  }

  async function startEdit(v: EnvVar) {
    setError(null);
    setNotice(null);
    const value = v.reference ? v.value : await revealKey(v.key);
    if (value === undefined || currentService.current !== serviceId) return;
    setEditing({ key: v.key, value, stored: value });
  }

  function saveEdit(e: FormEvent) {
    e.preventDefault();
    const sent = editing;
    if (!sent) return;
    void once(`edit:${sent.key}`, async () => {
      setError(null);
      setRefused(null);
      setNotice(null);
      setEditBusy(sent.key);
      try {
        await apiFetch(`/services/${serviceId}/env`, { method: "POST", body: JSON.stringify({ key: sent.key, value: sent.value }) });
        // Text typed while the request ran stays, as an unsaved edit.
        if (latest.current.editing === sent) closeEdit(sent.key);
        else setEditing((cur) => (cur?.key === sent.key ? { ...cur, stored: sent.value } : cur));
        setNotice(`Saved ${sent.key}. Redeploy to apply it.`);
      } catch (err) {
        saveFailed(err, "edit");
        return;
      } finally {
        setEditBusy(null);
      }
      await loadEnvVars();
    });
  }

  function addEnvVar(e: FormEvent) {
    e.preventDefault();
    const key = newKey.trim();
    if (!key) return;
    void once("add", async () => {
      setError(null);
      setRefused(null);
      setNotice(null);
      setAddBusy(true);
      try {
        await apiFetch(`/services/${serviceId}/env`, { method: "POST", body: JSON.stringify({ key, value: newValue }) });
        // Text typed while the request ran is the next draft: it stays.
        if (latest.current.newKey === newKey && latest.current.newValue === newValue) {
          setNewKey("");
          setNewValue("");
          setAdds((n) => n + 1);
        }
        setNotice(`Saved ${key}. Redeploy to apply it.`);
      } catch (err) {
        saveFailed(err, "add");
        return;
      } finally {
        setAddBusy(false);
      }
      await loadEnvVars();
    });
  }

  function deleteEnvVar(key: string) {
    setPendingDelete(null);
    void once(`delete:${key}`, async () => {
      setError(null);
      setNotice(null);
      try {
        await apiFetch(`/services/${serviceId}/env/${encodeURIComponent(key)}`, { method: "DELETE" });
        setNotice(`Deleted ${key}. Redeploy to apply it.`);
        await loadEnvVars();
        setGone((n) => n + 1);
      } catch (err) {
        setError(humanizeApiError(err));
      }
    });
  }

  async function toggle(key: string) {
    if (!visible.has(key) && (await revealKey(key)) === undefined) return;
    const next = new Set(visible);
    const hiding = next.has(key);
    if (hiding) next.delete(key);
    else next.add(key);
    setVisible(next);
    // A hidden value leaves memory; the next Show fetches it again.
    if (hiding) {
      setRevealed((prev) => {
        if (!prev) return prev;
        const rest = { ...prev };
        delete rest[key];
        return Object.keys(rest).length > 0 ? rest : null;
      });
    }
  }

  async function copyReference(slug: string, key: string) {
    try {
      await navigator.clipboard.writeText(refExpr(slug, key));
      toast({ tone: "success", title: "Reference copied", detail: refExpr(slug, key) });
    } catch {
      toast({ tone: "danger", title: "Could not copy the reference" });
    }
  }

  async function openRaw() {
    setError(null);
    setNotice(null);
    let stored: EnvVar[] | null;
    try {
      stored = await fetchStored();
    } catch (err) {
      setError(humanizeApiError(err));
      return;
    }
    if (!stored) return;
    setAdding(false);
    setEditing(null);
    setNewKey("");
    setNewValue("");
    const text = serializeDotenv(stored.filter((v) => !isGeneratedPassword(serviceType, v.key)).map((v) => ({ key: v.key, value: v.value })));
    setRawBase(envRecord(stored));
    setRawStart(text);
    setRaw(text);
  }

  // Closing the raw editor drops its plain values.
  function closeRaw() {
    setRefused(null);
    setRaw(null);
    setRawBase({});
    setRawStart(null);
  }

  // Changing the view drops a draft or the changed raw text: ask first, like
  // the panel does for a tab change.
  function switchView(go: () => void) {
    if (dirty) setDiscard({ go });
    else go();
  }

  const generated = (k: string) => isGeneratedPassword(serviceType, k);
  const parsed = raw === null ? null : parseDotenv(raw);
  const diff = parsed ? diffVars(rawBase, parsed.vars, generated) : null;

  async function saveRaw(confirmed = false) {
    if (!parsed || !diff || parsed.errors.length > 0) return;
    if (diff.remove.length > 0 && !confirmed) {
      setConfirmRemove(true);
      return;
    }
    setConfirmRemove(false);
    await once("raw", async () => {
      setSaving(true);
      setError(null);
      setRefused(null);
      setNotice(null);
      const summary = diffSummary(diff, rawBase);
      let done = rawBase;
      let failure: unknown = null;
      let at = "";
      try {
        for (const v of diff.set) {
          at = v.key;
          await apiFetch(`/services/${serviceId}/env`, { method: "POST", body: JSON.stringify(v) });
          done = { ...done, [v.key]: v.value };
        }
        for (const k of diff.remove) {
          await apiFetch(`/services/${serviceId}/env/${encodeURIComponent(k)}`, { method: "DELETE" });
          done = withoutKey(done, k);
        }
      } catch (err) {
        failure = err;
        // The failed request may have been carried out (a lost answer): ask
        // what is stored. Without an answer, what was confirmed counts.
        try {
          const stored = await fetchStored();
          if (!stored) return;
          done = rebaseStored(rawBase, envRecord(stored), [...diff.set.map((v) => v.key), ...diff.remove]);
        } catch {
          // done holds the confirmed changes.
        }
      }
      const left = diffVars(done, parsed.vars, generated);
      if (left.set.length + left.remove.length === 0) {
        closeRaw();
        setNotice(`${summary}. Redeploy to apply the changes.`);
      } else {
        setRawBase(done);
        setRawStart(null);
        if (failure instanceof ApiError && failure.code === "reference_forbidden") setRefused({ at: "raw", text: `${at}: ${humanizeApiError(failure)} ${notSavedText(left)}` });
        else setError(`${humanizeApiError(failure)} ${notSavedText(left)}`);
      }
      setSaving(false);
      await loadEnvVars();
    });
  }

  const keyIssue = newKey.trim() ? keyProblem(newKey.trim()) : null;
  const writable = writableRefs(refData, changeable);
  const limited = changeable !== null;
  // What the stored value of a key already references stays allowed.
  const problems = (key: string, value: string) => {
    const checks = checkRefs(value, writable);
    return limited ? limitedChecks(checks, envVars.find((v) => v.key === key)?.references ?? []) : checks;
  };
  const newChecks = problems(newKey.trim(), newValue);
  const self = refData.services.find((x) => x.id === serviceId);
  const provided = (self?.variables ?? []).filter((x) => x.source === "system").map((x) => x.key);
  const rawBlocked = !parsed || !diff || parsed.errors.length > 0 || (diff.set.length === 0 && diff.remove.length === 0);

  function rowItems(v: EnvVar): MenuItem[] {
    const shown = visible.has(v.key);
    const own = !viewOnly && !isGeneratedPassword(serviceType, v.key);
    const items: MenuItem[] = [];
    if (!v.reference && !viewOnly) items.push({ id: "show", label: shown ? "Hide value" : "Show value", icon: shown ? <EyeOffIcon size={15} /> : <EyeIcon size={15} />, onSelect: () => void toggle(v.key) });
    if (own) items.push({ id: "edit", label: "Edit", icon: <EditIcon size={15} />, onSelect: () => void startEdit(v) });
    if (self) items.push({ id: "copy", label: "Copy reference", icon: <CopyIcon size={15} />, onSelect: () => void copyReference(self.slug, v.key) });
    if (own) items.push({ id: "delete", label: "Delete", icon: <TrashIcon size={15} />, danger: true, separator: true, onSelect: () => setPendingDelete(v.key) });
    return items;
  }

  return (
    <div style={{ padding: layout.panelBody, color: color.text, display: "flex", flexDirection: "column", gap: space.lg }}>
      {error && <div role="alert" style={noticeStyle("error")}>{error}</div>}

      <div style={{ display: "flex", alignItems: "flex-start", gap: space.sm }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          <h3 style={{ margin: 0, fontSize: fontSize.lg, fontWeight: weight.semibold, lineHeight: 1.35 }}>
            {loaded ? `${envVars.length} variable${envVars.length === 1 ? "" : "s"}` : "Variables"}
          </h3>
          {/* PROD-2: the notice has its own line, always there, so showing or
              clearing it never moves the table under the pointer. */}
          <div style={{ minHeight: 20, lineHeight: "20px", fontSize: fontSize.md, color: color.textMuted }}>
            {!notice && (viewOnly ? "Values are hidden from viewers." : "Changes apply to the next deployment.")}
            <div role="status" data-testid="variables-notice" title={notice ?? undefined} style={{ color: color.infoText, ...(raw === null ? clippedValue(false) : {}) }}>
              {notice}
            </div>
          </div>
        </div>
        {viewOnly ? null : raw === null ? (
          <>
            <Button variant="ghost" onClick={() => switchView(() => void openRaw())} disabled={loading || !loaded}>Raw editor</Button>
            <Button ref={newButton} icon={<PlusIcon size={14} />} onClick={() => setAdding(true)} disabled={adding || !loaded}>New variable</Button>
          </>
        ) : (
          <Button variant="ghost" onClick={() => switchView(closeRaw)} disabled={saving}>Table view</Button>
        )}
      </div>

      {raw !== null && parsed && diff ? (
        <section aria-label="Raw editor">
          <label htmlFor={`raw-${serviceId}`} style={{ display: "block", fontSize: fontSize.sm, color: color.textMuted, marginBottom: space.sm }}>
            One <code style={mono}>KEY=VALUE</code> per line; <code style={mono}>#</code> starts a comment. A removed line deletes that variable.
            {generatedPasswordKey(serviceType) && " The generated password is not shown here and is never changed."}
          </label>
          <textarea
            id={`raw-${serviceId}`}
            data-autofocus
            value={raw}
            readOnly={saving}
            aria-invalid={refused?.at === "raw" || undefined}
            aria-describedby={refused?.at === "raw" ? refusedId : undefined}
            onChange={(e) => {
              setRaw(e.target.value);
              setRefused(null);
            }}
            {...SECRET_INPUT_PROPS}
            className="cp-input"
            rows={Math.min(Math.max(raw.split("\n").length + 2, 8), 24)}
            style={{ ...inputStyle, ...mono, lineHeight: 1.6, resize: "vertical", whiteSpace: "pre", overflowX: "auto", ...(refused?.at === "raw" ? refusedBorder : {}) }}
          />
          {refused?.at === "raw" && <Refused id={refusedId} text={refused.text} />}
          {parsed.errors.length > 0 && (
            <ul style={{ ...noticeStyle("error"), listStyle: "none", margin: `${space.sm}px 0 0` }}>
              {parsed.errors.slice(0, 10).map((e) => <li key={e.line}>Line {e.line}: {e.message}</li>)}
            </ul>
          )}
          <RefHints
            checks={parsed.vars.flatMap((v) => problems(v.key, v.value)).filter((c) => c.status !== "ok")}
            limited={limited}
            warnings={parsed.vars.filter((v) => hasMalformedRef(v.value)).map((v) => `${v.key}: ${MALFORMED_REF_TEXT}`)}
          />
          <div style={{ display: "flex", alignItems: "center", gap: space.sm, marginTop: space.md }}>
            <Button variant="primary" onClick={() => void saveRaw()} disabled={rawBlocked} loading={saving}>{saving ? "Saving…" : "Save changes"}</Button>
            <Button variant="ghost" onClick={() => switchView(closeRaw)} disabled={saving}>Cancel</Button>
            <span style={{ fontSize: fontSize.sm, color: color.textMuted }}>{diffSummary(diff, rawBase)}</span>
          </div>
        </section>
      ) : (
        <>
          {adding && (
            <form
              onSubmit={addEnvVar}
              aria-label="Add a variable"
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
              <div style={{ display: "flex", flexWrap: "wrap", gap: space.sm, alignItems: "flex-start" }}>
                <input
                  key={adds}
                  autoFocus
                  type="text"
                  aria-label="Name"
                  placeholder="NAME"
                  {...SECRET_INPUT_PROPS}
                  value={newKey}
                  onChange={(e) => setNewKey(e.target.value)}
                  className="cp-input"
                  style={{ ...inputStyle, ...mono, flex: "1 1 150px", width: 150 }}
                />
                <ReferenceInput
                  value={newValue}
                  onChange={(v) => {
                    setNewValue(v);
                    setRefused(null);
                  }}
                  invalid={refused?.at === "add"}
                  describedBy={refused?.at === "add" ? refusedId : undefined}
                  refData={writable}
                  ariaLabel="Value"
                  placeholder="value or ${{service.VARIABLE}}"
                  excludeId={serviceId}
                  style={{ flex: "1.6 1 220px" }}
                />
                <div style={{ display: "flex", gap: space.sm, paddingTop: 2 }}>
                  <Button type="submit" variant="primary" disabled={!newKey.trim() || !!keyIssue} loading={addBusy}>Add</Button>
                  <Button variant="ghost" onClick={closeAdd}>Cancel</Button>
                </div>
              </div>
              {keyIssue && <div role="status" style={{ fontSize: fontSize.sm, color: color.warningText, marginTop: 6 }}>{keyIssue}</div>}
              {refused?.at === "add" && <Refused id={refusedId} text={refused.text} />}
              <RefHints limited={limited} checks={refused?.at === "add" ? newChecks.filter((c) => c.status === "ok") : newChecks} warnings={hasMalformedRef(newValue) ? [MALFORMED_REF_TEXT] : []} />
              <div style={{ fontSize: fontSize.sm, color: color.textSubtle, marginTop: 6 }}>
                Names: letters, digits, <code style={{ fontFamily: font.mono }}>_ . -</code>. Values: one line, up to 32 KiB. Type <code style={{ fontFamily: font.mono }}>{"${{"}</code> to reference {limited ? "a service you can change" : "another service"}.
              </div>
            </form>
          )}

          {/* A refresh after a save keeps the table in place (PROD-2). */}
          {loadFailed ? (
            <ErrorState headingLevel="h3" title="Could not load the variables" message={loadFailed} onRetry={() => void loadEnvVars()} />
          ) : !loaded ? (
            <RowsSkeleton label="Loading variables…" />
          ) : envVars.length === 0 ? (
            !adding && (
              <EmptyState boxed headingLevel="h3" title="No variables yet" detail={viewOnly ? "They are listed here once someone adds one." : "Add one with New variable, or paste a .env file in the Raw editor."} />
            )
          ) : (
            <div ref={tableRef}>
              <VariableTable label="Variables">
                {envVars.map((v, i) => {
                  // PROD-2: a pure reference holds no secret and is listed as written.
                  const pure = !!v.reference;
                  const revealedHere = visible.has(v.key);
                  const shown = pure || revealedHere;
                  const plain = pure ? v.value : revealed?.[v.key];
                  // PROD-1: checked while masked too, from the names the API
                  // lists. A resolved reference is already highlighted in the
                  // value, so its line is for masked values and problems only.
                  const checks = savedRowChecks(v, revealedHere ? plain : undefined, refData).filter((c) => (!shown || c.status !== "ok") && (!partial || c.status === "ok"));
                  const warnings = shown && plain !== undefined && hasMalformedRef(plain) ? [MALFORMED_REF_TEXT] : [];
                  const editingHere = editing?.key === v.key;
                  return (
                    <VariableRow key={v.key} name={v.key} first={i === 0} actions={!editingHere && rowItems(v).length > 0 && <RowMenu name={v.key} items={rowItems(v)} />}>
                      {editingHere ? (
                        <form
                          onSubmit={saveEdit}
                          onKeyDown={(e) => {
                            if (isImeKey(e.nativeEvent)) {
                              // Enter picks a word here; it must not submit.
                              if (e.key === "Enter") e.preventDefault();
                              return;
                            }
                            if (e.key !== "Escape") return;
                            e.stopPropagation();
                            closeEdit(v.key);
                          }}
                          style={{ display: "flex", gap: space.xs, alignItems: "center" }}
                        >
                          <input
                            autoFocus
                            {...SECRET_INPUT_PROPS}
                            aria-label={`New value for ${v.key}`}
                            value={editing.value}
                            aria-invalid={refused?.at === "edit" || undefined}
                            aria-describedby={refused?.at === "edit" ? refusedId : undefined}
                            onChange={(e) => {
                              setEditing({ ...editing, value: e.target.value });
                              setRefused(null);
                            }}
                            className="cp-input"
                            style={{ ...inputStyle, ...mono, flex: 1, minWidth: 0, minHeight: 32, padding: "4px 10px", ...(refused?.at === "edit" ? refusedBorder : {}) }}
                          />
                          <Button type="submit" size="sm" variant="primary" loading={editBusy === v.key}>Save</Button>
                          <Button size="sm" variant="ghost" onClick={() => closeEdit(v.key)}>Cancel</Button>
                        </form>
                      ) : (
                        <span
                          // Only a pure reference may be a title: a revealed value is a secret (PROD-4).
                          title={pure ? plain : undefined}
                          style={{ ...mono, ...clippedValue(!pure), display: "block", color: shown ? color.text : color.textSubtle, userSelect: shown ? "text" : "none" }}
                        >
                          {shown ? (plain === undefined ? "…" : <RefValue value={plain} />) : MASK}
                        </span>
                      )}
                      {editingHere && refused?.at === "edit" && <Refused id={refusedId} text={refused.text} />}
                      <RefHints checks={checks} warnings={warnings} />
                    </VariableRow>
                  );
                })}
              </VariableTable>
            </div>
          )}

          {provided.length > 0 && (
            <details data-testid="variables-provided" style={{ fontSize: fontSize.sm, color: color.textMuted, lineHeight: 1.6 }}>
              <summary style={{ cursor: "pointer" }}>{provided.length} variables Infra Pilot provides</summary>
              <ul style={{ listStyle: "none", margin: `${space.sm}px 0 0`, padding: 0, display: "flex", flexWrap: "wrap", gap: 6 }}>
                {provided.map((k) => (
                  <li key={k} style={{ fontFamily: font.mono, color: color.textMuted, background: color.neutralSoft, borderRadius: radius.md, padding: "2px 8px" }}>{k}</li>
                ))}
              </ul>
              <div style={{ marginTop: 6 }}>Set for every deployment. They cannot be changed.</div>
            </details>
          )}
        </>
      )}
      <VariablesHelp serviceType={serviceType} />
      <ConfirmDialog
        open={discard !== null}
        title="Discard changes?"
        message="The changes you made in Variables are not saved."
        confirmLabel="Discard changes"
        onConfirm={() => {
          setDiscard(null);
          discard?.go();
        }}
        onCancel={() => setDiscard(null)}
      />
      <ConfirmDialog
        open={pendingDelete !== null}
        title="Delete variable?"
        message={`Delete ${pendingDelete ?? ""}? The running deployment keeps it until you redeploy.`}
        confirmLabel="Delete"
        onConfirm={() => pendingDelete !== null && deleteEnvVar(pendingDelete)}
        onCancel={() => setPendingDelete(null)}
      />
      <ConfirmDialog
        open={confirmRemove && diff !== null && diff.remove.length > 0}
        title={`Delete ${diff?.remove.length ?? 0} variable${diff?.remove.length === 1 ? "" : "s"}?`}
        message={`Saving deletes ${diff?.remove.join(", ") ?? ""}. The running deployment keeps them until you redeploy.`}
        confirmLabel="Delete and save"
        onConfirm={() => void saveRaw(true)}
        onCancel={() => setConfirmRemove(false)}
      />
    </div>
  );
}
