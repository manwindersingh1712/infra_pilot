import { useEffect, useRef, useState, type CSSProperties, type FormEvent } from "react";
import { apiFetch, humanizeApiError } from "../lib/api";
import {
  RAILPACK_BOOLEAN_NOTE, RAILPACK_BOOLEAN_VARS, RAILPACK_OTHER_VARS, RAILPACK_VERSION_NOTE, RAILPACK_VERSION_VARS,
  VARIABLES_HELP_BAKED, VARIABLES_HELP_DOCKERFILE, VARIABLES_HELP_DOCKERFILE_LEAD, VARIABLES_HELP_INTRO,
  VARIABLES_HELP_LEGACY_DOCKER_PORT, VARIABLES_HELP_MASK, VARIABLES_HELP_PORT, VARIABLES_HELP_RAILPACK,
  VARIABLES_HELP_RAILPACK_LEAD, VARIABLES_HELP_RAILPACK_RESERVED,
} from "../lib/settings";
import {
  checkRefs, diffSummary, diffVars, ENV_CHANGED_EVENT, findRefs, generatedPasswordKey, hasMalformedRef, isGeneratedPassword, keyProblem,
  MALFORMED_REF_TEXT, parseDotenv, parseRefData, refCheckText, savedRowChecks, serializeDotenv, type RefCheck, type RefData,
} from "../lib/references";
import { isImeKey } from "../lib/ime";
import { SECRET_INPUT_PROPS, buttonStyle, clippedValue, color, font, fontSize, inputStyle, noticeStyle, radius, space } from "../lib/theme";
import { revealByKeys } from "../lib/serviceActions";
import { HelpText } from "./HelpText";
import { ReferenceInput } from "./ReferenceInput";
import { ConfirmDialog } from "./ConfirmDialog";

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
const MASK = "••••••••";

export const REFERENCES_HELP =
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
    <details data-testid="variables-help" style={{ fontSize: fontSize.sm, color: color.textMuted, lineHeight: 1.6, marginBottom: space.lg }}>
      <summary style={{ cursor: "pointer", color: color.accentText }}>How builds and the service use variables</summary>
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
export function RefHints({ checks, warnings = [] }: { checks: RefCheck[]; warnings?: string[] }) {
  if (checks.length === 0 && warnings.length === 0) return null;
  const warn = { fontSize: fontSize.sm, color: color.warningText, lineHeight: 1.5 } as const;
  return (
    <ul style={{ listStyle: "none", margin: `${space.xs}px 0 0`, padding: 0, display: "flex", flexDirection: "column", gap: 2 }}>
      {checks.map((c, i) => (
        <li key={`${c.label}-${i}`} style={c.status === "ok" ? { ...warn, color: color.textMuted } : warn}>
          <span aria-hidden="true" style={{ marginRight: space.xs }}>{c.status === "ok" ? "→" : "!"}</span>
          {refCheckText(c)}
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
// tokens): a table of the variables (masked until shown), an add row with
// ${{ autocomplete and reference hints, and a raw .env editor.
export function VariablesTab({ serviceId, serviceType, projectId }: { serviceId: string; serviceType: string; projectId: string }) {
  const [envVars, setEnvVars] = useState<EnvVar[]>([]);
  const [loading, setLoading] = useState(false);
  const [newKey, setNewKey] = useState("");
  const [newValue, setNewValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [visible, setVisible] = useState<Set<string>>(new Set());
  // Plain values: Show fetches only that key (?reveal=true&keys=KEY, SEC-2);
  // the raw editor fetches all of them (revealedAll). The list endpoint
  // returns masked values (pure references excepted).
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null);
  const [revealedAll, setRevealedAll] = useState(false);
  const [refData, setRefData] = useState<RefData>({ services: [], shared: [] });
  const [raw, setRaw] = useState<string | null>(null); // the raw editor's text; null = closed
  // The raw editor's save waits for the in-app confirmation of its deletes
  // (P2-6 re-review RR-2).
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [saving, setSaving] = useState(false);
  // PROD-7: the row being edited in place (POST of the same key overwrites).
  const [editing, setEditing] = useState<{ key: string; value: string } | null>(null);
  // PROD-2: the row whose Edit button takes the focus back once its inline
  // form is gone (Save, Cancel, Escape), unless the user moved on meanwhile.
  const refocusKey = useRef<string | null>(null);
  const tableRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const key = refocusKey.current;
    if (editing !== null || key === null) return;
    refocusKey.current = null;
    if (document.activeElement !== document.body) return;
    const buttons = Array.from(tableRef.current?.querySelectorAll<HTMLElement>("[data-edit-key]") ?? []);
    buttons.find((b) => b.dataset.editKey === key)?.focus();
  }, [editing]);

  function closeEdit(key: string) {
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
    setRevealedAll(false);
    setVisible(new Set());
    try {
      const data = await apiFetch<EnvVar[]>(`/services/${serviceId}/env`);
      if (currentService.current !== serviceId) return;
      setEnvVars(data);
    } catch (err) {
      setError(humanizeApiError(err));
    } finally {
      setLoading(false);
    }
  }

  // revealAll is for the raw editor only.
  async function revealAll(): Promise<Record<string, string> | null> {
    if (revealed && revealedAll) return revealed;
    try {
      const data = await apiFetch<EnvVar[]>(`/services/${serviceId}/env?reveal=true`);
      if (currentService.current !== serviceId) return null;
      const m = Object.fromEntries(data.map((v) => [v.key, v.value]));
      setRevealed(m);
      setRevealedAll(true);
      return m;
    } catch (err) {
      setError(humanizeApiError(err));
      return null;
    }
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
    setEditing({ key: v.key, value });
  }

  async function saveEdit(e: FormEvent) {
    e.preventDefault();
    if (!editing) return;
    setError(null);
    setNotice(null);
    try {
      await apiFetch(`/services/${serviceId}/env`, { method: "POST", body: JSON.stringify(editing) });
      const key = editing.key;
      closeEdit(key);
      setRevealed((prev) => (prev ? { ...prev, [key]: editing.value } : prev));
      setNotice(`Saved ${key}. Redeploy to apply it.`);
      await loadEnvVars();
    } catch (err) {
      setError(humanizeApiError(err));
    }
  }

  async function addEnvVar(e: FormEvent) {
    e.preventDefault();
    const key = newKey.trim();
    if (!key) return;
    setError(null);
    setNotice(null);
    try {
      await apiFetch(`/services/${serviceId}/env`, { method: "POST", body: JSON.stringify({ key, value: newValue }) });
      setNewKey("");
      setNewValue("");
      setNotice(`Saved ${key}. Redeploy to apply it.`);
      await loadEnvVars();
    } catch (err) {
      setError(humanizeApiError(err));
    }
  }

  async function deleteEnvVar(key: string) {
    setError(null);
    setNotice(null);
    try {
      await apiFetch(`/services/${serviceId}/env/${encodeURIComponent(key)}`, { method: "DELETE" });
      await loadEnvVars();
    } catch (err) {
      setError(humanizeApiError(err));
    }
  }

  async function toggle(key: string) {
    if (!visible.has(key) && (await revealKey(key)) === undefined) return;
    const next = new Set(visible);
    const hiding = next.has(key);
    if (hiding) next.delete(key);
    else next.add(key);
    setVisible(next);
    // A hidden value leaves memory (unless the raw editor needs it); the
    // next Show fetches it again.
    if (hiding && raw === null) {
      setRevealedAll(false);
      setRevealed((prev) => {
        if (!prev) return prev;
        const rest = { ...prev };
        delete rest[key];
        return Object.keys(rest).length > 0 ? rest : null;
      });
    }
  }

  async function openRaw() {
    setError(null);
    setNotice(null);
    const values = await revealAll();
    if (!values) return;
    setRaw(serializeDotenv(envVars.filter((v) => !isGeneratedPassword(serviceType, v.key)).map((v) => ({ key: v.key, value: values[v.key] ?? "" }))));
  }

  // Closing the raw editor keeps only the values still shown.
  function closeRaw() {
    setRaw(null);
    setRevealedAll(false);
    setRevealed((prev) => {
      if (!prev || visible.size === 0) return null;
      return Object.fromEntries(Object.entries(prev).filter(([k]) => visible.has(k)));
    });
  }

  const parsed = raw === null ? null : parseDotenv(raw);
  const before = revealed ?? {};
  const diff = parsed ? diffVars(before, parsed.vars, (k) => isGeneratedPassword(serviceType, k)) : null;

  async function saveRaw(confirmed = false) {
    if (!parsed || !diff || parsed.errors.length > 0) return;
    if (diff.remove.length > 0 && !confirmed) {
      setConfirmRemove(true);
      return;
    }
    setConfirmRemove(false);
    setSaving(true);
    setError(null);
    const summary = diffSummary(diff, before);
    try {
      for (const v of diff.set) {
        await apiFetch(`/services/${serviceId}/env`, { method: "POST", body: JSON.stringify(v) });
      }
      for (const k of diff.remove) {
        await apiFetch(`/services/${serviceId}/env/${encodeURIComponent(k)}`, { method: "DELETE" });
      }
      setRaw(null);
      setNotice(`${summary}. Redeploy to apply the changes.`);
    } catch (err) {
      setError(`${humanizeApiError(err)} Some changes may already be saved; the list shows what is stored.`);
    } finally {
      setSaving(false);
      await loadEnvVars();
    }
  }

  const keyIssue = newKey.trim() ? keyProblem(newKey.trim()) : null;
  const newChecks = checkRefs(newValue, refData);
  const iconButton: CSSProperties = { ...buttonStyle("secondary"), padding: "4px 10px", fontSize: fontSize.sm };

  return (
    <div style={{ padding: space.xl, color: color.text }}>
      {error && <div role="alert" style={{ ...noticeStyle("error"), marginBottom: space.lg }}>{error}</div>}

      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", marginBottom: space.md }}>
        <div>
          <div style={{ fontSize: fontSize.lg, fontWeight: 600 }}>Variables</div>
          <div style={{ fontSize: fontSize.sm, color: color.textMuted, marginTop: 2 }}>
            Changes apply to the next deployment. Names: letters, digits, <code style={mono}>_ . -</code>; values: one line, up to 32 KiB.
          </div>
        </div>
        {raw === null ? (
          <button type="button" onClick={openRaw} style={buttonStyle("secondary")} disabled={loading}>Raw editor</button>
        ) : (
          <button type="button" onClick={closeRaw} style={buttonStyle("secondary")}>Table view</button>
        )}
      </div>
      {/* PROD-2: the notice has its own line, always there, so showing or
          clearing it never moves the table under the pointer. */}
      <div
        role="status"
        data-testid="variables-notice"
        title={notice ?? undefined}
        style={{ minHeight: 20, lineHeight: "20px", marginBottom: space.sm, fontSize: fontSize.sm, color: color.infoText, ...(raw === null ? clippedValue(false) : {}) }}
      >
        {notice}
      </div>
      <VariablesHelp serviceType={serviceType} />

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
            onChange={(e) => setRaw(e.target.value)}
            {...SECRET_INPUT_PROPS}
            rows={Math.min(Math.max(raw.split("\n").length + 2, 8), 24)}
            style={{ ...inputStyle, ...mono, lineHeight: 1.6, resize: "vertical", whiteSpace: "pre", overflowX: "auto" }}
          />
          {parsed.errors.length > 0 && (
            <ul style={{ ...noticeStyle("error"), listStyle: "none", margin: `${space.sm}px 0 0` }}>
              {parsed.errors.slice(0, 10).map((e) => <li key={e.line}>Line {e.line}: {e.message}</li>)}
            </ul>
          )}
          <RefHints
            checks={parsed.vars.flatMap((v) => checkRefs(v.value, refData)).filter((c) => c.status !== "ok")}
            warnings={parsed.vars.filter((v) => hasMalformedRef(v.value)).map((v) => `${v.key}: ${MALFORMED_REF_TEXT}`)}
          />
          <div style={{ display: "flex", alignItems: "center", gap: space.sm, marginTop: space.md }}>
            <button
              type="button"
              onClick={() => void saveRaw()}
              disabled={saving || parsed.errors.length > 0 || (diff.set.length === 0 && diff.remove.length === 0)}
              style={buttonStyle("primary", saving || parsed.errors.length > 0 || (diff.set.length === 0 && diff.remove.length === 0))}
            >
              {saving ? "Saving…" : "Save changes"}
            </button>
            <button type="button" onClick={closeRaw} style={buttonStyle("secondary")} disabled={saving}>Cancel</button>
            <span style={{ fontSize: fontSize.sm, color: color.textMuted }}>{diffSummary(diff, before)}</span>
          </div>
        </section>
      ) : (
        <>
          <form onSubmit={addEnvVar} aria-label="Add a variable" style={{ marginBottom: space.xl }}>
            <div style={{ display: "flex", gap: space.sm, alignItems: "flex-start" }}>
              <input
                type="text"
                aria-label="Name"
                placeholder="NAME"
                {...SECRET_INPUT_PROPS}
                value={newKey}
                onChange={(e) => setNewKey(e.target.value)}
                style={{ ...inputStyle, ...mono, flex: 1 }}
              />
              <ReferenceInput
                value={newValue}
                onChange={setNewValue}
                refData={refData}
                ariaLabel="Value"
                placeholder="value or ${{service.VARIABLE}}"
                excludeId={serviceId}
              />
              <button type="submit" disabled={!newKey.trim() || !!keyIssue} style={buttonStyle("primary", !newKey.trim() || !!keyIssue)}>
                Add
              </button>
            </div>
            {keyIssue && <div style={{ fontSize: fontSize.sm, color: color.warningText, marginTop: space.xs }}>{keyIssue}</div>}
            <RefHints checks={newChecks} warnings={hasMalformedRef(newValue) ? [MALFORMED_REF_TEXT] : []} />
          </form>

          {/* A refresh after a save keeps the table in place (PROD-2). */}
          {loading && envVars.length === 0 ? (
            <div style={{ textAlign: "center", padding: space.xxl, color: color.textMuted }}>Loading…</div>
          ) : envVars.length === 0 ? (
            <div style={{ textAlign: "center", padding: space.xxl, color: color.textMuted, background: color.surface, borderRadius: radius.lg, border: `1px dashed ${color.border}` }}>
              <div style={{ color: color.text, fontWeight: 500 }}>No variables yet</div>
              <div style={{ fontSize: fontSize.sm, marginTop: space.xs }}>Add one above, or paste a .env file in the Raw editor.</div>
            </div>
          ) : (
            <div ref={tableRef} role="table" aria-label="Variables" style={{ border: `1px solid ${color.border}`, borderRadius: radius.lg, overflow: "hidden" }}>
              <div role="row" style={{ display: "grid", gridTemplateColumns: "minmax(120px, 0.8fr) 1.6fr auto", gap: space.md, padding: "8px 12px", background: color.surface, borderBottom: `1px solid ${color.border}`, fontSize: fontSize.xs, color: color.textSubtle, textTransform: "uppercase", letterSpacing: "0.04em" }}>
                <span role="columnheader">Name</span>
                <span role="columnheader">Value</span>
                <span role="columnheader" style={{ textAlign: "right" }}>Actions</span>
              </div>
              {envVars.map((v, i) => {
                // PROD-2: a pure reference holds no secret and is listed as written.
                const pure = !!v.reference;
                const revealedHere = visible.has(v.key);
                const shown = pure || revealedHere;
                const plain = pure ? v.value : revealed?.[v.key];
                // PROD-1: checked while masked too, from the names the API lists.
                const checks = savedRowChecks(v, revealedHere ? plain : undefined, refData);
                const warnings = shown && plain !== undefined && hasMalformedRef(plain) ? [MALFORMED_REF_TEXT] : [];
                return (
                  <div
                    role="row"
                    key={v.key}
                    style={{ display: "grid", gridTemplateColumns: "minmax(120px, 0.8fr) 1.6fr auto", gap: space.md, alignItems: "center", padding: "10px 12px", borderTop: i === 0 ? "none" : `1px solid ${color.border}` }}
                  >
                    <span role="cell" title={v.key} style={{ ...mono, fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{v.key}</span>
                    <span role="cell" style={{ minWidth: 0 }}>
                      {editing?.key === v.key ? (
                        <form onSubmit={saveEdit} style={{ display: "flex", gap: space.xs }}>
                          <input
                            autoFocus
                            {...SECRET_INPUT_PROPS}
                            aria-label={`New value for ${v.key}`}
                            value={editing.value}
                            onChange={(e) => setEditing({ key: v.key, value: e.target.value })}
                            onKeyDown={(e) => {
                              if (e.key === "Escape" && !isImeKey(e.nativeEvent)) {
                                e.stopPropagation();
                                closeEdit(v.key);
                              }
                            }}
                            style={{ ...inputStyle, ...mono, flex: 1, minWidth: 0, padding: "4px 8px" }}
                          />
                          <button type="submit" style={{ ...buttonStyle("primary"), padding: "4px 10px", fontSize: fontSize.sm }}>Save</button>
                          <button type="button" onClick={() => closeEdit(v.key)} style={iconButton}>Cancel</button>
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
                      <RefHints checks={checks} warnings={warnings} />
                    </span>
                    <span role="cell" style={{ display: "flex", gap: space.xs, justifyContent: "flex-end" }}>
                      {!pure && (
                        <button type="button" onClick={() => toggle(v.key)} style={iconButton} aria-label={`${shown ? "Hide" : "Show"} ${v.key}`}>
                          {shown ? "Hide" : "Show"}
                        </button>
                      )}
                      {!isGeneratedPassword(serviceType, v.key) && editing?.key !== v.key && (
                        <button type="button" data-edit-key={v.key} onClick={() => startEdit(v)} style={iconButton} aria-label={`Edit ${v.key}`}>
                          Edit
                        </button>
                      )}
                      {!isGeneratedPassword(serviceType, v.key) && (
                        <button type="button" onClick={() => deleteEnvVar(v.key)} style={{ ...buttonStyle("danger"), padding: "4px 10px", fontSize: fontSize.sm }} aria-label={`Delete ${v.key}`}>
                          Delete
                        </button>
                      )}
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </>
      )}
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
