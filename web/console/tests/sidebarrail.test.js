// Tests of the sidebar's rail (lib/sidebar.js): Collapse sidebar and Expand sidebar set whether the sidebar shows as its
// rail and keep the choice in this browser, a section's Nav item carries a hidden Working dot in its nav's tone, and
// the dot shows while any of the section's items is working. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h, lib/brand.js and lib/icons.js use, with a class list, the
// focus, and listeners that click runs.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), listeners: new Map(), style: { setProperty() {} } });
    const el = this;
    this.classList = {
      contains: (c) => el.className.split(" ").includes(c),
      toggle(c, on) {
        const classes = el.className.split(" ").filter((x) => x && x !== c);
        if (on) classes.push(c);
        el.className = classes.join(" ");
      },
    };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener(type, fn) { this.listeners.set(type, fn); }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
  focus() { document.activeElement = this; }
  click() { this.listeners.get("click")?.({ preventDefault() {}, stopPropagation() {} }); }
}

const stored = new Map();
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag), addEventListener() {}, activeElement: null };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: (k) => (stored.has(k) ? stored.get(k) : null), setItem: (k, v) => stored.set(k, String(v)) };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { logoRow, navItem, railed, working } = await import("../public/assets/lib/sidebar.js");

// button finds the logo row's button with the label.
const button = (row, label) => row.children.find((e) => e.getAttribute && e.getAttribute("aria-label") === label);

test("railed", async (t) => {
  const cases = [
    { name: "nothing kept", kept: null, railed: false },
    { name: "kept collapsed", kept: "collapsed", railed: true },
    { name: "kept expanded", kept: "expanded", railed: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      stored.clear();
      if (c.kept !== null) stored.set("cobranch.sidebar", c.kept);
      assert.equal(railed(), c.railed);
    });
  }
});

test("logoRow", async (t) => {
  const cases = [
    { name: "Collapse sidebar", from: "app-sidebar", press: "Collapse sidebar", className: "app-sidebar app-sidebar-rail", kept: "collapsed", focused: "Expand sidebar" },
    { name: "Expand sidebar", from: "app-sidebar app-sidebar-rail", press: "Expand sidebar", className: "app-sidebar", kept: "expanded", focused: "Collapse sidebar" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      stored.clear();
      const aside = new Element("aside");
      aside.className = c.from;
      const row = logoRow(aside);
      button(row, c.press).click();
      assert.deepEqual({ className: aside.className, kept: stored.get("cobranch.sidebar"), railed: railed(), focused: document.activeElement.getAttribute("aria-label") },
        { className: c.className, kept: c.kept, railed: c.kept === "collapsed", focused: c.focused });
    });
  }
});

test("navItem", async (t) => {
  const org = { slug: "acme" };
  const cases = [
    { name: "a section, in the info tone", nav: { label: "Repositories", icon: "repo", items: true }, dot: "nav-item-dot nav-sub-item-dot nav-sub-item-dot-pulsing tone-info" },
    { name: "a section, in its own tone", nav: { label: "Agents", icon: "bot", items: true, workingTone: "ai" }, dot: "nav-item-dot nav-sub-item-dot nav-sub-item-dot-pulsing tone-ai" },
    { name: "a page", nav: { label: "Overview", icon: "home" }, dot: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const item = navItem(org, "x", { nav: c.nav }, false);
      const dot = item.children.find((e) => e && String(e.className).startsWith("nav-item-dot"));
      assert.deepEqual({ title: item.getAttribute("title"), dot: dot ? dot.className : null, hidden: dot ? dot.hidden : null },
        { title: c.nav.label, dot: c.dot, hidden: c.dot ? true : null });
    });
  }
});

test("working", async (t) => {
  const cases = [
    { name: "items not read yet", entry: undefined, working: false },
    { name: "no items", entry: { items: [] }, working: false },
    { name: "none working", entry: { items: [{ href: "/acme/a" }, { href: "/acme/b", pulsing: false }] }, working: false },
    { name: "one working", entry: { items: [{ href: "/acme/a" }, { href: "/acme/b", pulsing: true }] }, working: true },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(working(c.entry), c.working));
});
