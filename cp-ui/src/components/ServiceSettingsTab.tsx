import { SOURCE_LOCKED_TEXT } from "../lib/access";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { getService, humanizeApiError, updateSettings } from "../lib/api";
import { privateDomain } from "../lib/serviceName";
import { isFileOrigin, originBadge, parseDetectResult, type DetectResult } from "../lib/detect";
import { downState, NOT_ANSWERING } from "../lib/containerState";
import { isLegacyBuildType, isManagedDb, pickConnectionDeployment } from "../lib/serviceActions";
import {
  FIELD_LABELS, HELP_BRANCH, HELP_BUILDER, HELP_COMMAND_SECRET, HELP_DOCKERFILE_PATH, HELP_HEALTHCHECK_PATH, HELP_HEALTHCHECK_TIMEOUT,
  HELP_DETECTED_COMMAND, HELP_LEGACY_BUILD_FIELD, HELP_PREDEPLOY, HELP_RESTART, HELP_ROOT_DIRECTORY, HELP_TARGET_PORT, HELP_TARGET_PORT_LEGACY,
  EMPTY_SERVICE_GITHUB_NOTE, EMPTY_SERVICE_NOTE, HELP_IMAGE, PREVIEW_SAVED_NOTE, PREVIEW_UNSAVED_NOTE, RESTART_MANAGED, displayValue, formFromService, rebaseForm, settingsDiff, settingsError, sourceProblem,
  type FieldName, type ServiceJSON, type SettingsForm,
} from "../lib/settings";
import { unlinkedNotice } from "../lib/github";
import { isTopModal } from "../hooks/useDialogFocus";
import { useGitHub } from "../hooks/useGitHub";
import { GitHubSourceCard } from "./github/GitHubSourceCard";
import type { LeaveGuard } from "./github/ConnectGitHub";
import type { Deployment } from "./deployments/types";
import { imageProblem } from "../lib/imageRef";
import { isImeKey } from "../lib/ime";
import { SECRET_INPUT_PROPS, color, font, fontSize, noticeStyle, radius, helpStyle, labelStyle } from "../lib/theme";
import { AmberList, DetectCard } from "./DetectCard";
import { HelpText } from "./HelpText";
import { ExternalLinkIcon } from "./brand/icons";
import { Badge } from "./ui/Badge";
import { Button } from "./ui/Button";
import { CopyButton } from "./ui/CopyButton";
import { Input, Select, Textarea } from "./ui/Input";
import { Skeleton, SkeletonGroup } from "./ui/Skeleton";
import { ErrorState } from "./ui/states";
import { ChangeBar, type BarMessage } from "./settings/ChangeBar";
import { DangerZone } from "./settings/DangerZone";
import { focusSettingsNav } from "./settings/focusNav";
import { NameField } from "./settings/NameField";
import { Section, SettingsSections, type SectionItem } from "./settings/Sections";
import { SourceSection } from "./settings/SourceSection";

// The Settings tab (Plan 4 Task 12): Service, Source, Detection, Build,
// Deploy, Networking and the danger zone, with a section menu. A field set in
// a repo config file is read-only with "set in <file>"; Save sends only the
// changed fields (PATCH), and a 400 invalid_settings shows its message under
// the field.

const SECTIONS: SectionItem[] = [
  { id: "service", title: "Service" },
  { id: "source", title: "Source" },
  { id: "detection", title: "Detection" },
  { id: "build", title: "Build" },
  { id: "deploy", title: "Deploy" },
  { id: "networking", title: "Networking" },
  { id: "danger", title: "Danger zone" },
];
const pick = (...ids: string[]) => SECTIONS.filter((s) => ids.includes(s.id));

// Short values get a short field.
const SHORT = new Set<FieldName>(["healthcheckTimeout", "restartMaxRetries", "targetPort", "restartPolicy", "builder"]);

interface ServiceSettingsTabProps {
  projectId: string;
  service: { id: string; name: string; serviceType: string };
  // A viewer: every field is shown and none can be changed.
  viewOnly?: boolean;
  // The user can change this service but not its project: where its code comes
  // from is fixed for them.
  serviceOnly?: boolean;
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
  // onDelete opens the delete dialog (the danger zone); onDirtyChange reports
  // unsaved changes, so the panel can ask before it closes.
  onDelete?: () => void;
  onDirtyChange?: (dirty: boolean) => void;
  // The deployments the panel knows (how the last push ended), and its
  // unsaved-changes guard for the links to GitHub.
  deployments?: Deployment[];
  onLeave?: LeaveGuard;
}

export function ServiceSettingsTab({ projectId, service, viewOnly = false, serviceOnly = false, latestBuildInfo, publicUrl, initialPreview, onRenamed, runningSlug, onSlugRenamed, onDelete, onDirtyChange, deployments = [], onLeave }: ServiceSettingsTabProps) {
  const serving = pickConnectionDeployment(deployments);
  const notAnswering = serving !== null && downState(serving) !== null;
  const [loaded, setLoaded] = useState<ServiceJSON | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [form, setForm] = useState<SettingsForm | null>(null);
  const [saving, setSaving] = useState(false);
  const githubOn = useGitHub().configured;
  // A change of the GitHub card is on its way: Save waits for it.
  const [cardSaving, setCardSaving] = useState(false);
  const [banner, setBanner] = useState<BarMessage | null>(null);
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
    setLoadError(null);
    setBanner(null);
    setFieldError(null);
    getService(service.id)
      .then((s) => {
        if (cancelled) return;
        if (!s) {
          setLoadError("That service no longer exists, or you no longer have access to it.");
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
  }, [projectId, service.id, service.serviceType, attempt]);

  const nameField = <NameField key={service.id} viewOnly={viewOnly} serviceOnly={serviceOnly} serviceId={service.id} name={service.name} slug={loaded?.slug} runningSlug={runningSlug} onRenamed={onRenamed}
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

  const before = loaded ? formFromService(loaded) : null;
  const emptySource = !isImage && loaded !== null && loaded.repoUrl === null;
  const patch = !managed && before && form ? settingsDiff(before, form, readOnly) : {};
  const changes = Object.keys(patch).length;
  const dirty = changes > 0;

  useEffect(() => {
    onDirtyChange?.(dirty);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dirty]);
  // The tab is gone, and its edits with it.
  const reportDirty = useRef(onDirtyChange);
  reportDirty.current = onDirtyChange;
  useEffect(() => () => reportDirty.current?.(false), []);

  // A save disables the fields, which drops the focus: it goes back to the
  // field afterwards, or to the section menu when the Save button is gone.
  const focusBefore = useRef<HTMLElement | null>(null);
  const wasSaving = useRef(false);
  useEffect(() => {
    if (wasSaving.current && !saving && document.activeElement === document.body && !fieldError) {
      const el = focusBefore.current;
      if (el?.isConnected && el.id.startsWith("setting-")) el.focus({ preventScroll: true });
      else focusSettingsNav();
    }
    wasSaving.current = saving;
  }, [saving, fieldError]);

  // Cmd+S or Ctrl+S saves. Under another modal (a dialog, or the "Desktop
  // required" notice that hides the page) it does nothing.
  const rootId = managed ? "settings-managed" : "settings-tab";
  const saveRef = useRef<() => void>(() => undefined);
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key.toLowerCase() !== "s" || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey || isImeKey(e)) return;
      const panel = document.querySelector(`[data-testid="${rootId}"]`)?.closest<HTMLElement>('[role="dialog"]');
      if (panel && !isTopModal(panel)) {
        e.preventDefault();
        return;
      }
      if (panel && document.activeElement !== document.body && !panel.contains(document.activeElement)) return;
      e.preventDefault();
      saveRef.current();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [rootId]);

  function set(k: FieldName, v: string) {
    setForm((f) => (f ? { ...f, [k]: v } : f));
    setBanner(null);
    if (fieldError?.field === k) setFieldError(null);
  }

  async function save() {
    if (viewOnly || !dirty || !form || saving || cardSaving) return;
    const missing = sourceProblem(form, { serviceType: service.serviceType, hadRepo: loaded?.repoUrl != null });
    if (missing) {
      setFieldError(missing);
      return;
    }
    const forService = service.id;
    focusBefore.current = document.activeElement as HTMLElement | null;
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
      // T4-2: another repository's URL drops the GitHub link.
      setBanner({ tone: "ok", text: (loaded && unlinkedNotice(loaded, updated, patch)) ?? "Saved. Changes apply to the next deployment." });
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
    const fixed = serviceOnly && (k === "repoUrl" || k === "image");
    const help = fixed ? [SOURCE_LOCKED_TEXT] : opts.help;
    const disabled = viewOnly || fixed || opts.disabled || readOnly.has(k) || saving;
    const serverErr = fieldError?.field === k ? fieldError.text : null;
    const err = opts.problem ?? serverErr;
    const value = form ? displayValue(form, effective, readOnly, k) : "";
    const common = {
      id: `setting-${k}`,
      "data-testid": `setting-${k}`,
      disabled,
      invalid: err !== null,
      mono: opts.mono,
      "aria-describedby": [err && `setting-${k}-error`, help && `setting-${k}-help`].filter(Boolean).join(" ") || undefined,
      style: { maxWidth: SHORT.has(k) ? 220 : undefined },
    };
    return (
      <div>
        <label htmlFor={`setting-${k}`} style={labelStyle}>
          {FIELD_LABELS[k]}
          {badge && <Badge tone="info" data-testid={`origin-${k}`} style={{ padding: "1px 7px" }}>{badge}</Badge>}
        </label>
        {opts.choices ? (
          <Select {...common} value={value} onChange={(e) => set(k, e.target.value)}>
            {opts.choices.map(([v, label]) => (
              <option key={v} value={v}>{label}</option>
            ))}
          </Select>
        ) : opts.multiline ? (
          <Textarea {...common} {...SECRET_INPUT_PROPS} rows={2} value={value} placeholder={opts.placeholder} onChange={(e) => set(k, e.target.value)} />
        ) : (
          <Input {...common} {...SECRET_INPUT_PROPS} type="text" value={value} placeholder={opts.placeholder} onChange={(e) => set(k, e.target.value)} />
        )}
        {err && (
          <div id={`setting-${k}-error`} role={opts.problem ? undefined : "alert"} data-testid={`setting-${k}-error`} style={{ marginTop: 6, fontSize: fontSize.sm, color: color.dangerText }}>
            {err}
          </div>
        )}
        {help && (
          <div id={`setting-${k}-help`} style={helpStyle}>
            {help.map((h, i) => <div key={i}><HelpText text={h} /></div>)}
          </div>
        )}
      </div>
    );
  }
  saveRef.current = () => void save();

  const serviceSection = <Section id="service" title="Service" purpose="The name also sets the private domain.">{nameField}</Section>;
  const dangerSection = onDelete && <DangerZone name={service.name} managed={managed} onDelete={onDelete} />;
  const shownSections = (...ids: string[]) => pick(...ids, ...(onDelete ? ["danger"] : []));

  const fact = (label: string, value: ReactNode) => (
    <div style={{ display: "grid", gridTemplateColumns: "120px minmax(0, 1fr)", columnGap: 16, alignItems: "start", padding: "12px 16px", fontSize: fontSize.md }}>
      <span style={{ color: color.textMuted }}>{label}</span>
      <div style={{ minWidth: 0 }}>{value}</div>
    </div>
  );
  const factCard = { border: `1px solid ${color.border}`, borderRadius: radius.card } as const;
  const domain = loaded?.slug ? (
    <div data-testid="private-domain">
      <div style={{ display: "flex", alignItems: "center", gap: 8, minHeight: 20 }}>
        <code style={{ fontFamily: font.mono, color: color.text, overflowWrap: "anywhere" }}>{privateDomain(loaded.slug)}</code>
        <span style={{ margin: "-4px 0" }}><CopyButton iconOnly size="sm" label="Copy private domain" value={privateDomain(loaded.slug)} /></span>
      </div>
      <div style={helpStyle}>
        {managed
          ? "Other services in this project reach the database at this name. The Connect tab has the full address. Not reachable from outside the project."
          : "Other services in this project reach it at this name, on the port the app listens on. Not reachable from outside the project."}
      </div>
      <div data-testid="private-domain-note" style={helpStyle}>
        Active once the service is deployed under this name. If it was last deployed before private domains were added, or renamed since, deploy it again.
      </div>
    </div>
  ) : loadError ? (
    <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
      <span role="alert" style={{ color: color.dangerText }}>{loadError}</span>
      <Button size="sm" onClick={() => setAttempt((n) => n + 1)}>Retry</Button>
    </div>
  ) : (
    <span style={{ color: color.textMuted }}>Loading…</span>
  );

  if (managed) {
    return (
      <SettingsSections testId={rootId} sections={shownSections("service", "deploy", "networking")}>
        {serviceSection}
        <Section id="deploy" title="Deploy" purpose="Databases have no build or deploy settings.">
          <div style={factCard}>{fact("Restart policy", RESTART_MANAGED)}</div>
        </Section>
        <Section id="networking" title="Networking" purpose="How other services reach this database.">
          <div style={factCard}>{fact("Private domain", domain)}</div>
        </Section>
        {dangerSection}
      </SettingsSections>
    );
  }

  if (loadError) {
    return (
      <SettingsSections testId={rootId} sections={shownSections("service")}>
        {serviceSection}
        <ErrorState headingLevel="h3" title="Could not load the settings" message={loadError} onRetry={() => setAttempt((n) => n + 1)} />
        {dangerSection}
      </SettingsSections>
    );
  }
  if (!loaded || !form) {
    return (
      <SettingsSections testId={rootId} sections={shownSections("service")}>
        {serviceSection}
        <SkeletonGroup label="Loading settings…">
          <div style={{ display: "flex", flexDirection: "column", gap: 16 }}>
            <Skeleton width={90} height={20} />
            {[1, 2, 3].map((n) => <Skeleton key={n} height={36} radius={radius.lg} />)}
          </div>
        </SkeletonGroup>
        {dangerSection}
      </SettingsSections>
    );
  }

  const notes = info && (info.ignored.length > 0 || info.warnings.length > 0) && (
    <div style={{ fontSize: fontSize.sm }} data-testid="settings-notes">
      <AmberList items={info.warnings} />
      {info.ignored.length > 0 && <div style={helpStyle}>Ignored keys: {info.ignored.join(", ")}</div>}
    </div>
  );

  return (
    <SettingsSections
      testId={rootId}
      sections={isImage ? shownSections("service", "source", "deploy", "networking") : shownSections("service", "source", ...(emptySource || viewOnly ? [] : ["detection"]), "build", "deploy", "networking")}
      bar={
        <ChangeBar
          changes={changes}
          saving={saving || cardSaving}
          banner={banner}
          fieldNote={fieldError && `${FIELD_LABELS[fieldError.field]}: see the message under the field.`}
          onDiscard={() => {
            setForm(before);
            setFieldError(null);
            setBanner(null);
            focusSettingsNav();
          }}
          onSave={() => void save()}
          onDismiss={() => {
            setBanner(null);
            focusSettingsNav();
          }}
        />
      }
    >
      {serviceSection}
      {isImage ? (
        <SourceSection purpose="The public image this service runs.">
          {field("image", { mono: true, placeholder: "nginx:alpine", help: [HELP_IMAGE], problem: imageProblem(form.image) })}
        </SourceSection>
      ) : (
        <>
          <SourceSection
            purpose="The repository this service is built from."
            card={
              <GitHubSourceCard
                service={loaded}
                viewOnly={viewOnly}
                locked={serviceOnly}
                deployments={deployments}
                sourceDirty={patch.repoUrl !== undefined || patch.branch !== undefined}
                leave={onLeave}
                onSaving={setCardSaving}
                onChanged={(svc, sourceChanged) => {
                  const old = formFromService(loaded);
                  setLoaded(svc);
                  setForm((f) => (f ? rebaseForm(f, old, formFromService(svc)) : f));
                  setBanner(null);
                  if (sourceChanged) {
                    setPreview(null);
                    setPreviewKey((n) => n + 1);
                  }
                }}
              />
            }
          >
            {emptySource && !viewOnly && !serviceOnly && (
              <div role="note" data-testid="settings-empty-source" style={noticeStyle("info")}>
                {githubOn ? EMPTY_SERVICE_GITHUB_NOTE : EMPTY_SERVICE_NOTE}
              </div>
            )}
            {field("repoUrl", { placeholder: "https://github.com/user/repo", help: [loaded.github ? "Another repository's URL disconnects this service from GitHub and turns auto-deploy off." : "Public https:// URLs only"] })}
            {field("branch", { placeholder: "main", help: [HELP_BRANCH] })}
            {field("rootDirectory", { placeholder: "(repository root)", mono: true, help: [HELP_ROOT_DIRECTORY] })}
            {(emptySource || viewOnly) && notes}
          </SourceSection>

          {!emptySource && !viewOnly && (
            <Section id="detection" title="Detection" purpose="What a build would do with the repository, without building it.">
              <DetectCard
                key={`${service.id}-${previewKey}`}
                serviceId={service.id}
                onResult={setPreview}
                note={PREVIEW_SAVED_NOTE}
                disabledReason={dirty ? PREVIEW_UNSAVED_NOTE : null}
              />
              {notes}
            </Section>
          )}

          <Section id="build" title="Build" purpose="How the image is made.">
            {field("builder", { choices: [["auto", "Auto"], ["dockerfile", "Dockerfile"], ["railpack", "Railpack"]], disabled: builderLocked, help: builderLocked ? [HELP_LEGACY_BUILD_FIELD] : [HELP_BUILDER] })}
            {field("buildCommand", { mono: true, placeholder: "(detected)", help: [HELP_DETECTED_COMMAND, HELP_COMMAND_SECRET] })}
            {field("dockerfilePath", { mono: true, placeholder: "Dockerfile", help: [HELP_DOCKERFILE_PATH] })}
          </Section>
        </>
      )}

      <Section id="deploy" title="Deploy" purpose="How the container starts, is checked and is restarted.">
        {!isImage && field("startCommand", { mono: true, placeholder: "(detected)", help: [HELP_DETECTED_COMMAND, HELP_COMMAND_SECRET] })}
        {field("preDeployCommand", { mono: true, multiline: true, placeholder: "npm run migrate", help: [HELP_PREDEPLOY, HELP_COMMAND_SECRET] })}
        {field("healthcheckPath", { mono: true, placeholder: "/health", help: [HELP_HEALTHCHECK_PATH] })}
        {field("healthcheckTimeout", { placeholder: "60", help: [HELP_HEALTHCHECK_TIMEOUT] })}
        {field("restartPolicy", { choices: [["on_failure", "On failure"], ["always", "Always"], ["never", "Never"]], help: [HELP_RESTART] })}
        {form.restartPolicy === "on_failure" && field("restartMaxRetries", { placeholder: "10" })}
        {field("targetPort", { placeholder: "(PORT, 8080)", disabled: legacy, help: legacy ? [HELP_TARGET_PORT_LEGACY] : [HELP_TARGET_PORT] })}
      </Section>

      <Section id="networking" title="Networking" purpose="Where the service can be reached.">
        <div style={factCard}>
          {fact(
            "Public URL",
            publicUrl ? (
              <>
              <a href={publicUrl} target="_blank" rel="noopener noreferrer" style={{ color: color.accentText, display: "inline-flex", alignItems: "center", gap: 6, overflowWrap: "anywhere" }}>
                {publicUrl} <ExternalLinkIcon size={14} />
              </a>
              {notAnswering && <div style={{ marginTop: 2, fontSize: fontSize.sm, color: color.textMuted }}>{NOT_ANSWERING}</div>}
              </>
            ) : (
              <span style={{ color: color.textMuted }}>Deploy the service to get one.</span>
            ),
          )}
          <div style={{ borderTop: `1px solid ${color.border}` }}>{fact("Private domain", domain)}</div>
        </div>
      </Section>
      {dangerSection}
    </SettingsSections>
  );
}
