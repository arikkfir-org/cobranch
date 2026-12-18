// Tests of ago and age in lib/format.js: how long ago a moment was, as task rows, conversations and threads say it,
// and how old something is, as an Age column says it.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which format.js imports, looks up the page's root as it loads.
globalThis.document = { getElementById: () => null };
const { age, ago, when } = await import("../public/assets/lib/format.js");

test("ago", async (t) => {
  const minute = 60 * 1000;
  const cases = [
    { name: "under a minute is just now", before: 30 * 1000, want: "just now" },
    { name: "minutes say ago", before: 5 * minute, want: "5 min ago" },
    { name: "hours say ago", before: 3 * 60 * minute, want: "3 h ago" },
    { name: "a day is yesterday", before: 30 * 60 * minute, want: "yesterday" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(ago(new Date(Date.now() - c.before).toISOString()), c.want));
  }
  await t.test("older is its date", () => {
    const at = new Date(Date.now() - 5 * 24 * 60 * minute).toISOString();
    assert.equal(ago(at), when(at));
  });
});

test("age", async (t) => {
  const minute = 60 * 1000;
  const cases = [
    { name: "minutes say no ago", before: 5 * minute, want: "5 min" },
    { name: "hours say no ago", before: 3 * 60 * minute, want: "3 h" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(age(new Date(Date.now() - c.before).toISOString()), c.want));
  }
});
