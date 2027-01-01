// Checks of redesign worker C: variables, connect, settings.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { check } from "./harness.ts";

const source = (name: string) => readFileSync(new URL(`../../src/components/${name}.tsx`, import.meta.url), "utf8");

await check("redesign C: Show reveals one key, in both variable screens", () => {
  assert.ok(source("VariablesTab").includes("`?reveal=true&keys=${encodeURIComponent(key)}`"));
  assert.ok(source("SharedVariablesDialog").includes("?reveal=true&keys=${encodeURIComponent(key)}`"));
  // The rows they share put only the name in a title.
  assert.doesNotMatch(source("settings/VariableRows"), /title=\{(?!name\})/);
});

await check("redesign C: every free-text setting has the secret-input attributes", () => {
  const tags = source("ServiceSettingsTab").split(/<(?:Input|Textarea)\s/).slice(1);
  assert.equal(tags.length, 2);
  for (const t of tags) assert.ok(t.slice(0, t.indexOf("/>")).includes("{...SECRET_INPUT_PROPS}"), t.slice(0, 80));
});

await check("redesign C: a composing Enter does not submit a variable form", () => {
  for (const [name, forms] of [["VariablesTab", 2], ["SharedVariablesDialog", 1]] as const) {
    assert.equal(source(name).split("<form").length - 1, forms, name);
    assert.equal(source(name).split('if (e.key === "Enter") e.preventDefault();').length - 1, forms, name);
  }
});

await check("redesign C: Settings offers Delete in every state", () => {
  const s = source("ServiceSettingsTab");
  // Managed, load failed, loading, loaded.
  assert.equal(s.split("<SettingsSections").length - 1, 4);
  assert.equal(s.split("{dangerSection}").length - 1, 4);
});
