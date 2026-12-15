// Tests of lib/whitespace.js, the choice to hide changes of whitespace alone in diffs and the API's URL for it. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { chosenWhitespace, whitespaceURL } from "../public/assets/lib/whitespace.js";

// memoryStorage is a Storage that keeps its items in a Map; with broken, every call throws, as a private window's or a
// full quota's storage may.
const memoryStorage = (items = {}, broken = false) => {
  const kept = new Map(Object.entries(items));
  const check = () => { if (broken) throw new Error("storage refused"); };
  return {
    kept,
    getItem: (k) => { check(); return kept.has(k) ? kept.get(k) : null; },
    setItem: (k, v) => { check(); kept.set(k, String(v)); },
  };
};

test("chosenWhitespace", async (t) => {
  const cases = [
    { name: "nothing kept shows whitespace", items: {}, want: false },
    { name: "a kept ignore hides it", items: { "cobranch.diff.whitespace": "ignore" }, want: true },
    { name: "a kept show shows it", items: { "cobranch.diff.whitespace": "show" }, want: false },
    { name: "a value it doesn't know shows it", items: { "cobranch.diff.whitespace": "all" }, want: false },
    { name: "storage that can't be read shows it", items: { "cobranch.diff.whitespace": "ignore" }, broken: true, want: false },
    { name: "no storage shows it", storage: null, want: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const storage = "storage" in c ? c.storage : memoryStorage(c.items, c.broken);
      assert.equal(chosenWhitespace(storage).ignored(), c.want);
    });
  }
  await t.test("a choice is kept, and read back on the next page", () => {
    const storage = memoryStorage();
    const choice = chosenWhitespace(storage);
    choice.set(true);
    assert.equal(choice.ignored(), true);
    assert.equal(storage.kept.get("cobranch.diff.whitespace"), "ignore");
    assert.equal(chosenWhitespace(storage).ignored(), true);
    choice.set(false);
    assert.equal(storage.kept.get("cobranch.diff.whitespace"), "show");
    assert.equal(chosenWhitespace(storage).ignored(), false);
  });
  await t.test("storage that can't be written keeps the choice while the page is open", () => {
    const choice = chosenWhitespace(memoryStorage({}, true));
    choice.set(true);
    assert.equal(choice.ignored(), true);
  });
});

test("whitespaceURL", async (t) => {
  const cases = [
    { name: "shown leaves the URL as it is", url: "/v1/orgs/acme/repos/web/commits/abc/diff", ignored: false, want: "/v1/orgs/acme/repos/web/commits/abc/diff" },
    { name: "hidden asks the API to ignore it", url: "/v1/orgs/acme/repos/web/commits/abc/diff", ignored: true,
      want: "/v1/orgs/acme/repos/web/commits/abc/diff?whitespace=ignore" },
    { name: "hidden joins a query the URL holds", url: "/v1/orgs/acme/repos/web/branches/x/diff?path=docs", ignored: true,
      want: "/v1/orgs/acme/repos/web/branches/x/diff?path=docs&whitespace=ignore" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(whitespaceURL(c.url, c.ignored), c.want));
});
