import assert from "node:assert/strict";
import { check } from "./harness.ts";
import { diffVars } from "../../src/lib/references.ts";
import { createOnce, notSavedText, rebaseStored, variablesDirty } from "../../src/lib/variableDrafts.ts";

await check("UI-8: one job per id until it ends, also after a failure", async () => {
  const once = createOnce();
  let runs = 0;
  let end = () => {};
  const job = () => { runs++; return new Promise<void>((r) => (end = r)); };
  const first = once("add", job);
  await once("add", job);
  assert.equal(runs, 1);
  void once("delete:A", async () => { runs++; });
  assert.equal(runs, 2);
  end();
  await first;
  await assert.rejects(once("add", () => Promise.reject(new Error("x"))));
  await once("add", async () => { runs++; });
  assert.equal(runs, 3);
});

await check("UI-2: after a partial failure only the rest is sent", () => {
  const base = { A: "1", B: "2", GONE: "x" };
  const text = [{ key: "A", value: "1" }, { key: "B", value: "3" }, { key: "NEW", value: "n" }];
  // B was stored, NEW and the delete were not; OTHER came from elsewhere.
  const next = rebaseStored(base, { A: "1", B: "3", GONE: "x", OTHER: "o" }, ["B", "NEW", "GONE"]);
  const left = diffVars(next, text);
  assert.deepEqual(left, { set: [{ key: "NEW", value: "n" }], remove: ["GONE"] });
  assert.equal(notSavedText(left), "Not saved: NEW. Not deleted: GONE. Save again to retry only these.");
  const all = rebaseStored(base, { A: "1", B: "3", NEW: "n" }, ["B", "NEW", "GONE"]);
  assert.deepEqual(diffVars(all, text), { set: [], remove: [] });
});

await check("UI-5: only changed text is dirty", () => {
  const none = { adding: false, newKey: "", newValue: "", editing: null, raw: null, rawStart: null };
  assert.equal(variablesDirty(none), false);
  assert.equal(variablesDirty({ ...none, adding: true }), false);
  assert.equal(variablesDirty({ ...none, adding: true, newValue: "v" }), true);
  assert.equal(variablesDirty({ ...none, editing: { value: "a", stored: "a" } }), false);
  assert.equal(variablesDirty({ ...none, editing: { value: "b", stored: "a" } }), true);
  assert.equal(variablesDirty({ ...none, raw: "A=1", rawStart: "A=1" }), false);
  assert.equal(variablesDirty({ ...none, raw: "A=2", rawStart: "A=1" }), true);
  assert.equal(variablesDirty({ ...none, raw: "A=1", rawStart: null }), true);
});
