import { useEffect, useMemo, useRef, useState } from "react";
import { getService, humanizeApiError, renameService, updateSettings } from "../lib/api";
import { NAME_TOO_SHORT, nameProblem, nameTakenMessage, privateDomain, renamedMessage, renameNote, reservedProblem } from "../lib/serviceName";
import { ApiError } from "../lib/errors";
import { isFileOrigin, originBadge, parseDetectResult, type DetectResult } from "../lib/detect";
import { isLegacyBuildType, isManagedDb } from "../lib/serviceActions";
import {
  FIELD_LABELS, HELP_BRANCH, HELP_BUILDER, HELP_COMMAND_SECRET, HELP_DOCKERFILE_PATH, HELP_HEALTHCHECK_PATH, HELP_HEALTHCHECK_TIMEOUT,
  HELP_DETECTED_COMMAND, HELP_LEGACY_BUILD_FIELD, HELP_PREDEPLOY, HELP_RESTART, HELP_ROOT_DIRECTORY, HELP_TARGET_PORT, HELP_TARGET_PORT_LEGACY,
  EMPTY_SERVICE_NOTE, HELP_IMAGE, PREVIEW_SAVED_NOTE, PREVIEW_UNSAVED_NOTE, RESTART_MANAGED, displayValue, formFromService, settingsDiff, settingsError, sourceProblem,
  type FieldName, type ServiceJSON, type SettingsForm,
} from "../lib/settings";
import { imageProblem } from "../lib/imageRef";
import { isImeKey } from "../lib/ime";
import { SECRET_INPUT_PROPS, color, font, fontSize, inputStyle as tokenInput, noticeStyle, radius, space, buttonStyle } from "../lib/theme";
import { AmberList, DetectCard } from "./DetectCard";
import { HelpText } from "./HelpText";

// The Settings tab (Plan 4 Task 12): Source, Build, Deploy, Networking. A
// field set in a repo config file is read-only with "set in <file>"; Save
// sends only the changed fields (PATCH), and a 400 invalid_settings shows
// its message under the field.

interface ServiceSettingsTabProps {
  projectId: string;
  service: { id: string; name: string; serviceType: string };
  // The newest deployment's buildInfo (origins, ignored keys, warnings of the
  // last build) and the live public URL, if any.
  latestBuildInfo?: unknown;
  publicUrl?: string | null;
  // A detect result the user just saw (New flow), used until a save
  // (VER-OBS-2).
  initialPreview?: DetectResult | null;
  // The service was renamed (Plan 4 P2-1); the page updates its copy.
  onRenamed?: (id: string, name: string) => void;
  // The slug the running deployment still answers at after a rename
  // (pendingRunningSlug), and the report of a rename that changed the slug.
  // The panel keeps them: it sees the deployments (BB-2).
  runningSlug?: string;
  onSlugRenamed?: (oldSlug: string) => void;
  // Redesign seams, not used yet: onDelete opens the delete dialog (the danger
  // zone, worker C); onDirtyChange reports unsaved changes, so the panel can
  // ask before it closes (workers C and D).
  onDelete?: () => void;
  onDirtyChange?: (dirty: boolean) => void;
}

// Design tokens (lib/theme.ts, UI polish next step 1).
const inputStyle: React.CSSProperties = { ...tokenInput, padding: "9px 12px", fontSize: fontSize.md };

const sectionTitle: React.CSSProperties = {
  margin: `${space.xl}px 0 ${space.md}px`,
  fontSize: fontSize.sm,
  fontWeight: 600,
  color: color.textMuted,
  textTransform: "uppercase",
  letterSpacing: "0.5px",
};

const help: React.CSSProperties = { marginTop: 5, fontSize: fontSize.sm, color: color.textMuted, lineHeight: 1.5 };

// NameSection renames the service (PATCH /services/:id, Plan 4 P2-1). It has
// its own Rename button: a name is not a build setting and has its own 409.
function NameSection({ serviceId, name, slug, runningSlug, onRenamed, onSlugChanged }: { serviceId: string; name: string; slug?: string; runningSlug?: string; onRenamed?: (id: string, name: string) => void; onSlugChanged?: (slug: string, oldSlug?: string) => void }) {
  const [draft, setDraft] = useState(name);
  const [saved, setSaved] = useState({ name, slug });
  const [busy, setBusy] = useState(false);
  // untilDeploy: the text describes the wait for the next deploy and goes
  // once that deploy is live (BB-2).
  const [msgState, setMsg] = useState<{ tone: "error" | "ok"; text: string; untilDeploy?: boolean } | null>(null);
  const msg = msgState?.untilDeploy && runningSlug === undefined ? null : msgState;
  // PROD-6: the name check shows after blur or a Rename attempt, not on
  // every keystroke.
  const [touched, setTouched] = useState(false);
  // The slug arrives with the service load (after the first render).
  useEffect(() => {
    setSaved((cur) => (cur.slug === undefined && slug !== undefined ? { ...cur, slug } : cur));
  }, [slug]);
  const problem = draft.trim() === saved.name ? null : nameProblem(draft) ?? reservedProblem(draft, saved.slug);
  // PROD-R1-3: only the too-short message waits for blur; a reserved or
  // too-long name says why Rename is disabled at once.
  const shownProblem = touched || (problem !== null && problem !== NAME_TOO_SHORT) ? problem : null;
  const changed = draft.trim() !== saved.name;

  async function rename() {
    setTouched(true);
    if (!changed || problem || busy) return;
    setBusy(true);
    setMsg(null);
    try {
      const updated = await renameService(serviceId, draft);
      const oldSlug = saved.slug;
      setSaved({ name: updated.name, slug: updated.slug });
      setDraft(updated.name);
      setTouched(false);
      setMsg({ tone: "ok", text: updated.slug ? renamedMessage(oldSlug, updated.slug, updated.referencedBy) : "Renamed.", untilDeploy: !!oldSlug && !!updated.slug && oldSlug !== updated.slug });
      onRenamed?.(serviceId, updated.name);
      if (updated.slug) onSlugChanged?.(updated.slug, oldSlug);
    } catch (err) {
      setMsg({ tone: "error", text: err instanceof ApiError && err.code === "name_taken" ? nameTakenMessage(draft) : humanizeApiError(err) });
    } finally {
      setBusy(false);
    }
  }

  return (
    <div style={{ marginBottom: 8 }} data-testid="settings-name">
      <h3 style={{ ...sectionTitle, marginTop: 0 }}>Service</h3>
      <label htmlFor="setting-name" style={{ display: "block", fontSize: 12, fontWeight: 500, color: color.text, marginBottom: 6 }}>Name</label>
      <div style={{ display: "flex", gap: 8 }}>
        <input
          id="setting-name"
          data-testid="setting-name"
          type="text"
          value={draft}
          disabled={busy}
          aria-invalid={shownProblem !== null || msg?.tone === "error"}
          aria-describedby="setting-name-help"
          onChange={(e) => {
            setDraft(e.target.value);
            setMsg(null);
          }}
          onBlur={() => setTouched(true)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !isImeKey(e.nativeEvent)) void rename();
          }}
          style={{ ...inputStyle, flex: 1, borderColor: shownProblem || msg?.tone === "error" ? color.danger : color.border }}
        />
        <button
          type="button"
          data-testid="setting-name-save"
          disabled={!changed || problem !== null || busy}
          onClick={() => void rename()}
          style={{ ...buttonStyle("secondary", !changed || problem !== null || busy), fontSize: fontSize.md }}
        >
          {busy ? "Renaming…" : "Rename"}
        </button>
      </div>
      {(shownProblem || msg) && (
        <div
          role={shownProblem || msg?.tone === "error" ? "alert" : "status"}
          data-testid="setting-name-message"
          style={{ marginTop: 5, fontSize: 12, color: shownProblem || msg?.tone === "error" ? color.dangerText : color.successText }}
        >
          {shownProblem ? shownProblem : msg ? <HelpText text={msg.text} /> : null}
        </div>
      )}
      <div id="setting-name-help" style={help}>
        <HelpText text={renameNote(saved.slug, draft, saved.name, runningSlug)} />
      </div>
    </div>
  );
}

export function ServiceSettingsTab({ projectId, service, latestBuildInfo, publicUrl, initialPreview, onRenamed, runningSlug, onSlugRenamed }: ServiceSettingsTabProps) {
  const [loaded, setLoaded] = useState<ServiceJSON | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [form, setForm] = useState<SettingsForm | null>(null);
  const [saving, setSaving] = useState(false);
  const [banner, setBanner] = useState<{ tone: "error" | "ok"; text: string } | null>(null);
  const [fieldError, setFieldError] = useState<{ field: FieldName; text: string } | null>(null);
  const [preview, setPreview] = useState<DetectResult | null>(initialPreview ?? null);
  // Bumped after a save: the preview of the old settings is dropped and the
  // card goes back to idle (PROD-2 a).
  const [previewKey, setPreviewKey] = useState(0);
  const current = useRef(service.id);
  current.current = service.id;

  const managed = isManagedDb(service.serviceType);
  // Plan 4 P2-7: an image service has an image instead of a repo and no
  // build; an empty service (an app without a repo yet) has no preview.
  const isImage = service.serviceType === "image";
  const legacy = isLegacyBuildType(service.serviceType);
  // A legacy docker service always builds with its Dockerfile (the builder
  // is forced), so its Builder setting does nothing until conversion
  // (Task 13 PROD-2). nodejs/nextjs/react no longer build until converted
  // (Task 13 step 5); their build settings feed the conversion's detect.
  const builderLocked = service.serviceType === "docker";

  // A field error scrolls its field into view and focuses it (PROD-2 c).
  useEffect(() => {
    if (!fieldError) return;
    const el = document.getElementById(`setting-${fieldError.field}`);
    el?.scrollIntoView({ block: "center", behavior: "smooth" });
    el?.focus({ preventScroll: true });
  }, [fieldError]);

  useEffect(() => {
    // A managed database loads the service only for its slug (the Name
    // section); its tab never waits for the load.
    let cancelled = false;
    getService(service.id)
      .then((s) => {
        if (cancelled) return;
        if (!s) {
          setLoadError("That service no longer exists.");
          return;
        }
        setLoaded(s);
        setForm(formFromService(s));
      })
      .catch((err) => {
        if (!cancelled) setLoadError(humanizeApiError(err));
      });
    return () => {
      cancelled = true;
    };
  // serviceType: a conversion (Plan 4 Task 13) changed the stored settings.
  }, [projectId, service.id, service.serviceType]);

  const nameSection = <NameSection key={service.id} serviceId={service.id} name={service.name} slug={loaded?.slug} runningSlug={runningSlug} onRenamed={onRenamed}
    onSlugChanged={(slug, oldSlug) => {
      setLoaded((cur) => (cur ? { ...cur, slug } : cur));
      if (oldSlug && oldSlug !== slug) onSlugRenamed?.(oldSlug);
    }} />;

  // Origins and notes: a fresh preview wins over the last build.
  const lastBuild = useMemo(() => parseDetectResult(latestBuildInfo), [latestBuildInfo]);
  const info = preview ?? lastBuild;
  const origin = info?.effective?.origin ?? {};
  const effective = info?.effective?.settings ?? null;
  const readOnly = new Set(Object.keys(origin).filter((k) => isFileOrigin(origin[k])));

  if (managed) {
    return (
      <div style={{ padding: 20, fontSize: 13, color: color.text }} data-testid="settings-managed">
        {nameSection}
        <h3 style={sectionTitle}>Deploy</h3>
        <div style={{ display: "flex", gap: 12 }}>
          <span style={{ color: color.textMuted, minWidth: 120 }}>Restart policy</span>
          <span>{RESTART_MANAGED}</span>
        </div>
        <p style={help}>Databases have no build or deploy settings.</p>
      </div>
    );
  }

  if (loadError) {
    return <div role="alert" style={{ padding: 20, color: color.dangerText, fontSize: 14 }}>{loadError}</div>;
  }
  if (!loaded || !form) {
    return <div style={{ padding: 40, textAlign: "center", color: color.textMuted }}>Loading settings…</div>;
  }

  const before = formFromService(loaded);
  const emptySource = !isImage && loaded.repoUrl === null;
  const patch = settingsDiff(before, form, readOnly);
  const dirty = Object.keys(patch).length > 0;

  function set(k: FieldName, v: string) {
    setForm((f) => (f ? { ...f, [k]: v } : f));
    setBanner(null);
    if (fieldError?.field === k) setFieldError(null);
  }

  async function save() {
    if (!dirty || !form) return;
    const missing = sourceProblem(form, { serviceType: service.serviceType, hadRepo: loaded?.repoUrl != null });
    if (missing) {
      setFieldError(missing);
      return;
    }
    const forService = service.id;
    setSaving(true);
    setBanner(null);
    setFieldError(null);
    try {
      const updated = await updateSettings(service.id, patch);
      if (current.current !== forService) return;
      setLoaded(updated);
      setForm(formFromService(updated));
      setPreview(null);
      setPreviewKey((n) => n + 1);
      setBanner({ tone: "ok", text: "Saved. Changes apply to the next deployment." });
    } catch (err) {
      if (current.current !== forService) return;
      const fe = settingsError(err);
      if (fe?.field) setFieldError({ field: fe.field, text: fe.text });
      else setBanner({ tone: "error", text: fe?.text ?? humanizeApiError(err) });
    } finally {
      if (current.current === forService) setSaving(false);
    }
  }

  // field renders one labelled control with its origin badge, help and error.
  // problem is a live client-side check of the value (P2-7 fix round,
  // STAFF-6 / PROD-3): it goes through the same error slot (aria-invalid,
  // error border) and replaces the server's message for the field, so a
  // refused value shows one message, not two.
  function field(k: FieldName, opts: { help?: string[]; placeholder?: string; mono?: boolean; disabled?: boolean; multiline?: boolean; choices?: [string, string][]; problem?: string | null } = {}) {
    const badge = originBadge(origin[k]);
    const disabled = opts.disabled || readOnly.has(k) || saving;
    const serverErr = fieldError?.field === k ? fieldError.text : null;
    const err = opts.problem ?? serverErr;
    const value = form ? displayValue(form, effective, readOnly, k) : "";
    const common = {
      id: `setting-${k}`,
      "data-testid": `setting-${k}`,
      disabled,
      "aria-invalid": err !== null,
      "aria-describedby": err ? `setting-${k}-error setting-${k}-help` : `setting-${k}-help`,
      style: { ...inputStyle, fontFamily: opts.mono ? font.mono : "inherit", opacity: disabled ? 0.6 : 1, borderColor: err ? color.danger : color.border },
    };
    return (
      <div style={{ marginBottom: 16 }}>
        <label htmlFor={`setting-${k}`} style={{ display: "flex", alignItems: "center", gap: 8, fontSize: 12, fontWeight: 500, color: color.text, marginBottom: 6 }}>
          {FIELD_LABELS[k]}
          {badge && (
            <span data-testid={`origin-${k}`} style={{ fontSize: fontSize.xs, padding: "1px 6px", borderRadius: radius.sm, background: color.infoSoft, color: color.infoText, border: "1px solid rgba(59,130,246,0.3)" }}>
              {badge}
            </span>
          )}
        </label>
        {opts.choices ? (
          <select {...common} value={value} onChange={(e) => set(k, e.target.value)}>
            {opts.choices.map(([v, label]) => (
              <option key={v} value={v}>{label}</option>
            ))}
          </select>
        ) : opts.multiline ? (
          <textarea {...common} {...SECRET_INPUT_PROPS} rows={2} value={value} placeholder={opts.placeholder} onChange={(e) => set(k, e.target.value)} />
        ) : (
          <input {...common} {...SECRET_INPUT_PROPS} type="text" value={value} placeholder={opts.placeholder} onChange={(e) => set(k, e.target.value)} />
        )}
        {err && (
          <div id={`setting-${k}-error`} role={opts.problem ? undefined : "alert"} data-testid={`setting-${k}-error`} style={{ marginTop: 5, fontSize: 12, color: color.dangerText }}>
            {err}
          </div>
        )}
        <div id={`setting-${k}-help`} style={help}>
          {(opts.help ?? []).map((h, i) => (
            <div key={i}>
              <HelpText text={h} />
            </div>
          ))}
        </div>
      </div>
    );
  }

  return (
    <div style={{ padding: 20 }} data-testid="settings-tab">
      {nameSection}
      {isImage ? (
        <>
          <h3 style={sectionTitle}>Source</h3>
          {field("image", { mono: true, placeholder: "nginx:alpine", help: [HELP_IMAGE], problem: imageProblem(form.image) })}
        </>
      ) : (
        <>
          {emptySource ? (
            <div role="note" data-testid="settings-empty-source" style={{ ...noticeStyle("info"), marginTop: space.lg }}>
              {EMPTY_SERVICE_NOTE}
            </div>
          ) : (
            <>
              <h3 style={sectionTitle}>Detection</h3>
              <DetectCard
                key={`${service.id}-${previewKey}`}
                serviceId={service.id}
                onResult={setPreview}
                note={PREVIEW_SAVED_NOTE}
                disabledReason={dirty ? PREVIEW_UNSAVED_NOTE : null}
              />
            </>
          )}
          {info && (info.ignored.length > 0 || info.warnings.length > 0) && (
            <div style={{ marginTop: 10, fontSize: fontSize.sm }} data-testid="settings-notes">
              <AmberList items={info.warnings} />
              {info.ignored.length > 0 && <div style={{ ...help, marginTop: 6 }}>Ignored keys: {info.ignored.join(", ")}</div>}
            </div>
          )}

          <h3 style={sectionTitle}>Source</h3>
          {field("repoUrl", { placeholder: "https://github.com/user/repo", help: ["Public https:// URLs only"] })}
          {field("branch", { placeholder: "main", help: [HELP_BRANCH] })}
          {field("rootDirectory", { placeholder: "(repository root)", mono: true, help: [HELP_ROOT_DIRECTORY] })}

          <h3 style={sectionTitle}>Build</h3>
          {field("builder", { choices: [["auto", "Auto"], ["dockerfile", "Dockerfile"], ["railpack", "Railpack"]], disabled: builderLocked, help: builderLocked ? [HELP_LEGACY_BUILD_FIELD] : [HELP_BUILDER] })}
          {field("buildCommand", { mono: true, placeholder: "(detected)", help: [HELP_DETECTED_COMMAND, HELP_COMMAND_SECRET] })}
          {field("dockerfilePath", { mono: true, placeholder: "Dockerfile", help: [HELP_DOCKERFILE_PATH] })}
        </>
      )}

      <h3 style={sectionTitle}>Deploy</h3>
      {!isImage && field("startCommand", { mono: true, placeholder: "(detected)", help: [HELP_DETECTED_COMMAND, HELP_COMMAND_SECRET] })}
      {field("preDeployCommand", { mono: true, multiline: true, placeholder: "npm run migrate", help: [HELP_PREDEPLOY, HELP_COMMAND_SECRET] })}
      {field("healthcheckPath", { mono: true, placeholder: "/health", help: [HELP_HEALTHCHECK_PATH] })}
      {field("healthcheckTimeout", { placeholder: "60", help: [HELP_HEALTHCHECK_TIMEOUT] })}
      {field("restartPolicy", { choices: [["on_failure", "On failure"], ["always", "Always"], ["never", "Never"]], help: [HELP_RESTART] })}
      {form.restartPolicy === "on_failure" && field("restartMaxRetries", { placeholder: "10" })}
      {field("targetPort", { placeholder: "(PORT, 8080)", disabled: legacy, help: legacy ? [HELP_TARGET_PORT_LEGACY] : [HELP_TARGET_PORT] })}

      <h3 style={sectionTitle}>Networking</h3>
      <div style={{ fontSize: 13, color: color.text, display: "grid", gridTemplateColumns: "auto 1fr", gap: "6px 12px", marginBottom: 16 }}>
        <span style={{ color: color.textMuted }}>Public URL</span>
        {publicUrl ? (
          <a href={publicUrl} target="_blank" rel="noopener noreferrer" style={{ color: color.accentText }}>{publicUrl}</a>
        ) : (
          <span style={{ color: color.textSubtle }}>Deploy the service to get one.</span>
        )}
        <span style={{ color: color.textMuted }}>Private domain</span>
        {loaded?.slug ? (
          <span data-testid="private-domain">
            <code style={{ color: color.text }}>{privateDomain(loaded.slug)}</code>
            <span style={{ display: "block", color: color.textSubtle, fontSize: 12, marginTop: 2 }}>
              Other services in this project reach it at this name, on the port the app listens on. Not reachable from outside the project.
            </span>
            <span data-testid="private-domain-note" style={{ display: "block", color: color.textSubtle, fontSize: 12, marginTop: 2 }}>
              Active once the service is deployed under this name. If it was last deployed before private domains were added, or renamed since, deploy it again.
            </span>
          </span>
        ) : (
          <span style={{ color: color.textSubtle }}>Loading…</span>
        )}
      </div>

      <div style={{ position: "sticky", bottom: 0, padding: "12px 0", background: color.bg, display: "flex", gap: 8, alignItems: "center", justifyContent: "flex-end", borderTop: `1px solid ${color.border}` }}>
        {/* The save result sits next to Save, where the user is looking (PROD-2 c). */}
        {banner && (
          <div
            role={banner.tone === "error" ? "alert" : "status"}
            data-testid="settings-banner"
            style={{ flex: 1, fontSize: 13, lineHeight: 1.4, color: banner.tone === "error" ? color.dangerText : color.successText }}
          >
            {banner.text}
          </div>
        )}
        {!banner && fieldError && (
          <div role="alert" style={{ flex: 1, fontSize: 13, color: color.dangerText }}>
            {FIELD_LABELS[fieldError.field]}: see the message under the field.
          </div>
        )}
        <button
          type="button"
          disabled={!dirty || saving}
          onClick={() => {
            setForm(before);
            setFieldError(null);
            setBanner(null);
          }}
          style={{ ...buttonStyle("secondary", !dirty || saving), fontSize: fontSize.md }}
        >
          Discard
        </button>
        <button
          type="button"
          data-testid="settings-save"
          disabled={!dirty || saving}
          onClick={() => void save()}
          style={{ ...buttonStyle("primary", !dirty || saving), fontSize: fontSize.md }}
        >
          {saving ? "Saving…" : "Save"}
        </button>
      </div>
    </div>
  );
}
