// Tests of the Console's keyboard shortcuts (lib/shortcuts.js): the conversation pane's is ⌘J on a Mac and Ctrl+J
// elsewhere, with no other modifier. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

import { paneKey, paneKeyName } from "../public/assets/lib/shortcuts.js";

const key = (over) => ({ key: "j", metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...over });

test("paneKey", () => {
  const cases = [
    { name: "⌘J on a Mac", e: key({ metaKey: true }), onMac: true, want: true },
    { name: "⌘J with Caps Lock", e: key({ key: "J", metaKey: true }), onMac: true, want: true },
    { name: "Ctrl+J on a Mac breaks a line", e: key({ ctrlKey: true }), onMac: true, want: false },
    { name: "Ctrl+J elsewhere", e: key({ ctrlKey: true }), onMac: false, want: true },
    { name: "the Windows key with J elsewhere", e: key({ metaKey: true }), onMac: false, want: false },
    { name: "both modifiers", e: key({ metaKey: true, ctrlKey: true }), onMac: true, want: false },
    { name: "J alone", e: key({}), onMac: true, want: false },
    { name: "with Shift", e: key({ metaKey: true, shiftKey: true }), onMac: true, want: false },
    { name: "with Alt", e: key({ ctrlKey: true, altKey: true }), onMac: false, want: false },
    { name: "another letter", e: key({ key: "k", metaKey: true }), onMac: true, want: false },
    { name: "an event with no key", e: key({ key: undefined, metaKey: true }), onMac: true, want: false },
  ];
  for (const c of cases) assert.equal(paneKey(c.e, c.onMac), c.want, c.name);
});

test("paneKeyName", () => {
  assert.equal(paneKeyName(true), "⌘J");
  assert.equal(paneKeyName(false), "Ctrl+J");
});
