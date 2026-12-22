// Tests of doing in lib/format.js: what a rendering delivery's roots are doing, as its badge and its
// environment's status line say it in place of Rendering.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which format.js imports, looks up the page's root as it loads.
globalThis.document = { getElementById: () => null };
const { doing } = await import("../public/assets/lib/format.js");

test("doing", async (t) => {
  const cases = [
    { name: "a rendering delivery that says nothing", d: { state: "rendering", reason: "" }, want: "" },
    { name: "one that publishes files", d: { state: "rendering", reason: "publishing files" }, want: "publishing files" },
    { name: "one whose roots do several things", d: { state: "rendering", reason: "copying images, publishing files" }, want: "copying images, publishing files" },
    { name: "a queued delivery's reason is why it waits", d: { state: "queued", reason: "waits for job ci/go" }, want: "" },
    { name: "a failed delivery's reason is why it failed", d: { state: "failed", reason: "its pod vanished" }, want: "" },
    { name: "a look keeps the reason it was queued for", d: { state: "rendering", kind: "resync", reason: "" }, want: "" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(doing(c.d), c.want));
});
