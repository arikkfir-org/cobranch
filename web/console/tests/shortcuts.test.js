// Tests of the Console's keyboard shortcuts (lib/shortcuts.js): the conversation pane's is ⌘J on a Mac and Ctrl+J
// elsewhere, with no other modifier, and togglePane answers it only once a press and only where the pane's toggle
// shows. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

import { paneKey, paneKeyARIA, paneKeyName, togglePane } from "../public/assets/lib/shortcuts.js";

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
  assert.equal(paneKeyARIA(true), "Meta+J");
  assert.equal(paneKeyARIA(false), "Control+J");
});

test("togglePane", () => {
  const cases = [
    { name: "opens a closed pane", paneHidden: true, wantOpen: true },
    { name: "closes an open pane", paneHidden: false, wantOpen: false },
    { name: "closing from inside the pane focuses the toggle", paneHidden: false, within: true, wantOpen: false, wantFocus: true },
    { name: "opening never moves the focus", paneHidden: true, within: true, wantOpen: true },
    { name: "a held key toggles once", e: { repeat: true }, paneHidden: true },
    { name: "another key", e: { key: "k" }, paneHidden: true },
    { name: "a page with no pane", toggleHidden: true, paneHidden: true },
    { name: "a card in the shell's place", disconnected: true, paneHidden: true },
  ];
  for (const c of cases) {
    const seen = { prevented: false, focused: false, open: undefined };
    const inside = {};
    const toggle = { hidden: !!c.toggleHidden, isConnected: !c.disconnected, ownerDocument: { activeElement: c.within ? inside : null }, focus: () => { seen.focused = true; } };
    const pane = { hidden: c.paneHidden, contains: (el) => el === inside };
    togglePane({ ...key({ metaKey: true }), preventDefault: () => { seen.prevented = true; }, ...c.e }, toggle, pane, (open) => { seen.open = open; }, true);
    assert.equal(seen.open, c.wantOpen, c.name);
    assert.equal(seen.prevented, c.wantOpen !== undefined, c.name + ": preventDefault");
    assert.equal(seen.focused, !!c.wantFocus, c.name + ": focus");
  }
});
