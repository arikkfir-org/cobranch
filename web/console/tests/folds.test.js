// Tests of lib/folds.js, which keeps the files a commit's viewer collapsed in this browser's local storage. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { foldedFiles } from "../public/assets/lib/folds.js";

// memoryStorage is a Storage that keeps its items in a Map; with broken, every call throws, as a private window's or a
// full quota's storage may.
const memoryStorage = (items = {}, broken = false) => {
  const kept = new Map(Object.entries(items));
  const check = () => { if (broken) throw new Error("storage refused"); };
  return {
    kept,
    getItem: (k) => { check(); return kept.has(k) ? kept.get(k) : null; },
    setItem: (k, v) => { check(); kept.set(k, String(v)); },
    removeItem: (k) => { check(); kept.delete(k); },
  };
};

const key = "cobranch.diff.folded:/orgs/o/repos/r/commits/abc";

test("foldedFiles", async (t) => {
  const cases = [
    { name: "nothing kept folds nothing", items: {}, then: () => {}, want: { has: { "a.go": false }, kept: undefined } },
    { name: "a kept path stays folded", items: { [key]: '["a.go"]' }, then: () => {}, want: { has: { "a.go": true, "b.go": false }, kept: '["a.go"]' } },
    { name: "collapsing a file keeps it", items: {}, then: (f) => f.set("a.go", true), want: { has: { "a.go": true }, kept: '["a.go"]' } },
    { name: "expanding the last file removes the key", items: { [key]: '["a.go"]' }, then: (f) => f.set("a.go", false), want: { has: { "a.go": false }, kept: undefined } },
    { name: "expanding one file keeps the others", items: { [key]: '["a.go","b.go"]' }, then: (f) => f.set("a.go", false), want: { has: { "a.go": false, "b.go": true }, kept: '["b.go"]' } },
    { name: "another commit's key is its own", items: { [key + "x"]: '["a.go"]' }, then: () => {}, want: { has: { "a.go": false }, kept: undefined } },
    { name: "what isn't JSON folds nothing", items: { [key]: "{" }, then: () => {}, want: { has: { "a.go": false }, kept: "{" } },
    { name: "what isn't a list of paths folds nothing", items: { [key]: '{"a.go":true}' }, then: () => {}, want: { has: { "a.go": false }, kept: '{"a.go":true}' } },
    { name: "a list keeps only its paths", items: { [key]: '["a.go",1,null]' }, then: () => {}, want: { has: { "a.go": true, "1": false }, kept: '["a.go",1,null]' } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const storage = memoryStorage(c.items);
      const folds = foldedFiles(key, storage);
      c.then(folds);
      for (const [path, want] of Object.entries(c.want.has)) assert.equal(folds.has(path), want, path);
      assert.equal(storage.kept.get(key), c.want.kept);
    });
  }
  await t.test("storage that refuses keeps collapsed files while the page is open", () => {
    const folds = foldedFiles(key, memoryStorage({}, true));
    assert.equal(folds.has("a.go"), false);
    folds.set("a.go", true);
    assert.equal(folds.has("a.go"), true);
    folds.set("a.go", false);
    assert.equal(folds.has("a.go"), false);
  });
  await t.test("a browser that refuses its local storage keeps collapsed files while the page is open", () => {
    const own = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
    Object.defineProperty(globalThis, "localStorage", { configurable: true, get: () => { throw new Error("SecurityError"); } });
    try {
      const folds = foldedFiles(key);
      assert.equal(folds.has("a.go"), false);
      folds.set("a.go", true);
      assert.equal(folds.has("a.go"), true);
    } finally {
      if (own) Object.defineProperty(globalThis, "localStorage", own);
      else delete globalThis.localStorage;
    }
  });
});
