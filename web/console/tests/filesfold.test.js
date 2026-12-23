// Tests of the Files card of a branch's diff (lib/diff.js): a click on its header collapses it to the header, or
// expands it again, its chevron and button say which, and this browser keeps the choice for every branch. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/diff.js and the helpers it calls use to draw a branch's diff, with the
// classes it holds kept, so a test can tell whether the Files card is collapsed.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, disabled: false, checked: false, title: "", innerHTML: "", children: [],
      attributes: new Map(), style: { setProperty() {} } });
    const classes = () => new Set(this.className.split(" ").filter(Boolean));
    this.classList = {
      toggle: (name, on) => {
        const kept = classes();
        if (on ?? !kept.has(name)) kept.add(name); else kept.delete(name);
        this.className = [...kept].join(" ");
      },
      add: (name) => this.classList.toggle(name, true),
      remove: (name) => this.classList.toggle(name, false),
      contains: (name) => classes().has(name),
    };
    this.listeners = [];
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener(type, fn) { this.listeners.push([type, fn]); }
  // dispatch runs what the element does on an event of type, as its viewer's click, then what parent does unless one
  // stopped it.
  dispatch(type, parent) {
    let stopped = false;
    const event = { stopPropagation: () => { stopped = true; } };
    for (const [t, fn] of this.listeners) if (t === type) fn(event);
    if (parent && !stopped) parent.dispatch(type);
  }
  append(...children) { this.children.push(...children); }
  prepend(...children) { this.children.unshift(...children); }
  replaceChildren(...children) { this.children = children; }
}

// What this browser keeps, by key.
const stored = new Map();
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {}, documentElement: {} };
// wide says whether the diff is wide enough for the Files card to sit beside it, where diff.css hides the chevron.
let wide = false;
globalThis.getComputedStyle = (el) => ({ getPropertyValue: () => "", colorScheme: "light",
  display: wide && el?.className === "diff-files-toggle" ? "none" : "block" });
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, String(v)) };
globalThis.location = { href: "http://console.test/", hash: "" };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

// The diff and the branch's chat, as the fake REST API answers them.
const files = [{ path: "a.go", status: "added", additions: 1, deletions: 0, object: "a1",
  hunks: [{ oldStart: 0, oldLines: 0, newStart: 1, newLines: 1, lines: [{ kind: "added", text: "x", newLine: 1 }] }] }];
const answer = (body) => Promise.resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => body });
globalThis.fetch = (url) => {
  const path = new URL(url, "http://console.test").pathname;
  if (path.endsWith("/chat")) return answer({ threads: [] });
  if (path.endsWith("/diff")) return answer({ base: "b0", head: "h1", additions: 1, deletions: 0, filesLeftOut: 0, files });
  return new Promise(() => {});
};
const { diffView } = await import("../public/assets/lib/diff.js");

// filesCard draws a branch's diff and answers what a test reads of its Files card.
async function filesCard() {
  const branch = "/orgs/acme/repos/web/branches/x";
  const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
  const [parts] = await diffView(branch + "/diff", at, null, { chat: branch + "/chat" }, null, null, null);
  const body = parts.children.find((c) => c.className === "diff-body");
  const card = body.children.find((c) => c.className.split(" ").includes("diff-files"));
  const header = card.children[0];
  const toggle = header.children[0].children[0];
  // side is the button the header shows beside the cards: Collapse files, or Expand files.
  const side = header.children[1];
  return {
    // state is how the card shows: collapsed or not, what the button tells assistive technology, and its chevron.
    state: () => ({
      collapsed: card.classList.contains("diff-files-folded"),
      expanded: toggle.getAttribute("aria-expanded"),
      chevron: toggle.children[0].innerHTML.includes("m9 18 6-6-6-6") ? "right" : "down",
      title: toggle.children[1],
      side: side.getAttribute("aria-label"),
      sideExpanded: side.getAttribute("aria-expanded"),
      sideIcon: side.children[0].innerHTML.includes("m14 9 3 3-3 3") ? "open" : "close",
    }),
    click: () => header.dispatch("click"),
    clickSide: () => side.dispatch("click", header),
  };
}

const open = { collapsed: false, expanded: "true", chevron: "down", title: "Files", side: "Collapse files", sideExpanded: "true", sideIcon: "close" };
const shut = { collapsed: true, expanded: "false", chevron: "right", title: "Files", side: "Expand files", sideExpanded: "false", sideIcon: "open" };

test("collapsing Files", async (t) => {
  const cases = [
    { name: "it shows its list at first", kept: null, clicks: 0, want: open, stored: undefined },
    { name: "a click collapses it and keeps the choice", kept: null, clicks: 1, want: shut, stored: "collapsed" },
    { name: "a second click expands it and keeps the choice", kept: null, clicks: 2, want: open, stored: "expanded" },
    { name: "collapsed on an earlier page, it starts collapsed", kept: "collapsed", clicks: 0, want: shut, stored: "collapsed" },
    { name: "collapsed on an earlier page, a click expands it", kept: "collapsed", clicks: 1, want: open, stored: "expanded" },
    { name: "a value it doesn't know starts it expanded", kept: "sideways", clicks: 0, want: open, stored: "sideways" },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      stored.clear();
      if (c.kept) stored.set("cobranch.diff.files", c.kept);
      const card = await filesCard();
      for (let i = 0; i < c.clicks; i++) card.click();
      assert.deepEqual(card.state(), c.want);
      assert.equal(stored.get("cobranch.diff.files"), c.stored);
    });
  }
});

test("collapsing Files beside the diff", async (t) => {
  const cases = [
    { name: "a click on the header leaves it as it is", side: 0, header: 1, want: open, stored: undefined },
    { name: "the side button collapses it and keeps the choice", side: 1, header: 0, want: shut, stored: "collapsed" },
    { name: "the side button, twice, expands it again", side: 2, header: 0, want: open, stored: "expanded" },
    { name: "a click on the header after the side button keeps it collapsed", side: 1, header: 1, want: shut, stored: "collapsed" },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      stored.clear();
      wide = true;
      try {
        const card = await filesCard();
        for (let i = 0; i < c.side; i++) card.clickSide();
        for (let i = 0; i < c.header; i++) card.click();
        assert.deepEqual(card.state(), c.want);
        assert.equal(stored.get("cobranch.diff.files"), c.stored);
      } finally {
        wide = false;
      }
    });
  }
});
