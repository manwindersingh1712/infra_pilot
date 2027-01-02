import { useEffect, useState } from "react";
import { RENAME_LIMITED_HELP, renameRefusedText } from "../../lib/access";
import { humanizeApiError, renameService } from "../../lib/api";
import { ApiError } from "../../lib/errors";
import { NAME_TOO_SHORT, nameProblem, nameTakenMessage, nextSlug, privateDomain, renamedMessage, renameNote, reservedProblem } from "../../lib/serviceName";
import { color, fontSize, helpStyle, labelStyle } from "../../lib/theme";
import { HelpText } from "../HelpText";
import { Button } from "../ui/Button";
import { Input } from "../ui/Input";

// NameField renames the service (PATCH /services/:id, Plan 4 P2-1). It has
// its own Rename button: a name is not a build setting and has its own 409.
// serviceOnly: the user has no role on the project, which a rename that
// changes the address needs.
export function NameField({ viewOnly = false, serviceOnly = false, serviceId, name, slug, runningSlug, onRenamed, onSlugChanged }: { viewOnly?: boolean; serviceOnly?: boolean; serviceId: string; name: string; slug?: string; runningSlug?: string; onRenamed?: (id: string, name: string) => void; onSlugChanged?: (slug: string, oldSlug?: string) => void }) {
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
  const refusal = renameRefusedText(saved.slug && privateDomain(saved.slug));
  const problem = draft.trim() === saved.name ? null : nameProblem(draft) ?? reservedProblem(draft, saved.slug) ?? (serviceOnly && saved.slug && nextSlug(saved.slug, draft) !== saved.slug ? refusal : null);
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
      setMsg({ tone: "error", text: err instanceof ApiError && err.code === "name_taken" ? nameTakenMessage(draft) : serviceOnly && err instanceof ApiError && (err.code === "role_forbidden" || err.code === "reference_forbidden") ? refusal : humanizeApiError(err) });
    } finally {
      setBusy(false);
    }
  }

  const bad = shownProblem !== null || msg?.tone === "error";
  return (
    <div data-testid="settings-name">
      <label htmlFor="setting-name" style={labelStyle}>Name</label>
      <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
        <Input
          id="setting-name"
          data-testid="setting-name"
          type="text"
          value={draft}
          disabled={busy || viewOnly}
          invalid={bad}
          aria-describedby={bad ? "setting-name-message setting-name-help" : "setting-name-help"}
          onChange={(e) => {
            setDraft(e.target.value);
            setMsg(null);
          }}
          onBlur={() => setTouched(true)}
          onEnter={() => void rename()}
          style={{ flex: 1 }}
        />
        {!viewOnly && <Button data-testid="setting-name-save" disabled={!changed || problem !== null} loading={busy} onClick={() => void rename()}>
          {busy ? "Renaming…" : "Rename"}
        </Button>}
      </div>
      {(shownProblem || msg) && (
        <div
          id="setting-name-message"
          role={bad ? "alert" : "status"}
          data-testid="setting-name-message"
          style={{ marginTop: 6, fontSize: fontSize.sm, color: bad ? color.dangerText : color.successText }}
        >
          {shownProblem ? shownProblem : msg ? <HelpText text={msg.text} /> : null}
        </div>
      )}
      <div id="setting-name-help" style={helpStyle}>
        <HelpText text={serviceOnly ? RENAME_LIMITED_HELP : renameNote(saved.slug, draft, saved.name, runningSlug)} />
      </div>
    </div>
  );
}
