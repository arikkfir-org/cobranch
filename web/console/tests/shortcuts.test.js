// Tests of the Console's keyboard shortcuts (lib/shortcuts.js): the conversation pane's is ⌘J on a Mac and Ctrl+J
// elsewhere, with no other modifier, and togglePane answers it only once a press and only where the pane's toggle
// shows; ⌘Enter (Ctrl+Enter elsewhere) in a text area sends its form as its button would, and only while it can be
// sent. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

import { hintSend, paneKey, paneKeyARIA, paneKeyName, sendForm, sendKey, sendKeyARIA, sendKeyName, togglePane } from "../public/assets/lib/shortcuts.js";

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

test("sendKey", () => {
  const enter = (over) => key({ key: "Enter", ...over });
  const cases = [
    { name: "⌘Enter on a Mac", e: enter({ metaKey: true }), onMac: true, want: true },
    { name: "Ctrl+Enter elsewhere", e: enter({ ctrlKey: true }), onMac: false, want: true },
    { name: "Enter alone breaks a line", e: enter({}), onMac: true, want: false },
    { name: "Enter alone elsewhere", e: enter({}), onMac: false, want: false },
    { name: "Ctrl+Enter on a Mac", e: enter({ ctrlKey: true }), onMac: true, want: false },
    { name: "the Windows key with Enter elsewhere", e: enter({ metaKey: true }), onMac: false, want: false },
    { name: "both modifiers", e: enter({ metaKey: true, ctrlKey: true }), onMac: true, want: false },
    { name: "with Shift", e: enter({ metaKey: true, shiftKey: true }), onMac: true, want: false },
    { name: "with Alt", e: enter({ ctrlKey: true, altKey: true }), onMac: false, want: false },
    { name: "another key", e: key({ metaKey: true }), onMac: true, want: false },
  ];
  for (const c of cases) assert.equal(sendKey(c.e, c.onMac), c.want, c.name);
});

test("sendKeyName", () => {
  assert.equal(sendKeyName(true), "⌘Enter");
  assert.equal(sendKeyName(false), "Ctrl+Enter");
  assert.equal(sendKeyARIA(true), "Meta+Enter");
  assert.equal(sendKeyARIA(false), "Control+Enter");
});

// form is as much of a form as sendForm and hintSend use: its text area, holding value, and its elements in order, a
// Cancel before the submit button as a dialog's footer has them, unless o says otherwise. sent lists the buttons it
// was submitted with.
function form(o = {}) {
  const button = (attrs) => ({ type: "submit", disabled: false, title: "", textContent: " Add comment ", attributes: {}, setAttribute(k, v) { this.attributes[k] = v; },
    hasAttribute(k) { return k in this.attributes; }, ...attrs });
  const submit = button(o.button);
  const f = { sent: [], requestSubmit(by) { this.sent.push(by); } };
  const text = { tagName: o.tagName || "TEXTAREA", form: o.formless ? null : f, required: !!o.required, value: o.value ?? "Looks off by one." };
  f.elements = [text, button({ type: "button", textContent: "Cancel" }), ...(o.noSubmit ? [] : [submit, button({ textContent: "Second" })])];
  return { f, text, submit };
}

test("sendForm", () => {
  const cases = [
    { name: "⌘Enter on a Mac sends", want: true },
    { name: "Ctrl+Enter elsewhere sends", e: { metaKey: false, ctrlKey: true }, onMac: false, want: true },
    { name: "a required text area with text sends", o: { required: true }, want: true },
    { name: "an optional text area sends empty", o: { value: "" }, want: true },
    { name: "Enter alone breaks a line", e: { metaKey: false } },
    { name: "Ctrl+Enter on a Mac", e: { metaKey: false, ctrlKey: true } },
    { name: "a held key sends once", e: { repeat: true } },
    { name: "while an IME composes", e: { isComposing: true } },
    { name: "a text area that answered the key itself", e: { defaultPrevented: true } },
    { name: "while sending", o: { button: { disabled: true } } },
    { name: "a required text area that is empty", o: { required: true, value: "" } },
    { name: "a required text area of blanks", o: { required: true, value: " \n " } },
    { name: "a form with no submit button", o: { noSubmit: true } },
    { name: "a text area in no form", o: { formless: true } },
    { name: "an input, which Enter sends by itself", o: { tagName: "INPUT" } },
  ];
  for (const c of cases) {
    const { f, text, submit } = form(c.o);
    let prevented = false;
    sendForm({ ...key({ key: "Enter", metaKey: true }), target: text, defaultPrevented: false, repeat: false, isComposing: false,
      preventDefault: () => { prevented = true; }, ...c.e }, c.onMac ?? true);
    assert.deepEqual(f.sent, c.want ? [submit] : [], c.name);
    assert.equal(prevented, !!c.want, c.name + ": preventDefault");
  }
});

test("hintSend", () => {
  const cases = [
    { name: "on a Mac", onMac: true, wantTitle: "Add comment (⌘Enter)", wantARIA: "Meta+Enter" },
    { name: "elsewhere", onMac: false, wantTitle: "Add comment (Ctrl+Enter)", wantARIA: "Control+Enter" },
    { name: "a button with a title of its own", o: { button: { title: "Send (Enter)" } }, onMac: true, wantTitle: "Send (Enter)" },
    { name: "a hinted button whose label changed", o: { button: { title: "Add comment (⌘Enter)", textContent: "Continue on GitHub", attributes: { "aria-keyshortcuts": "Meta+Enter" } } },
      onMac: true, wantTitle: "Continue on GitHub (⌘Enter)", wantARIA: "Meta+Enter" },
    { name: "a form with no submit button", o: { noSubmit: true }, onMac: true, wantTitle: "" },
    { name: "an input", o: { tagName: "INPUT" }, onMac: true, wantTitle: "" },
  ];
  for (const c of cases) {
    const { text, submit } = form(c.o);
    hintSend({ target: text }, c.onMac);
    assert.equal(submit.title, c.wantTitle, c.name);
    assert.equal(submit.attributes["aria-keyshortcuts"], c.wantARIA, c.name + ": aria-keyshortcuts");
  }
});
