// Tests of the sidebar's pulsing dots: a repository's row (pages/org/repos.js repoItem) pulses while one of its job runs
// or deliveries runs, and a row that pulses draws its dot so (lib/sidebar.js subItem). Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/icons.js's icon use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), style: { setProperty() {} } });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener(type, listener) { this.listeners = { ...this.listeners, [type]: listener }; }
  append(...children) {
    for (const c of children) if (c instanceof Element) c.parent = this;
    this.children.push(...children);
  }
  replaceChildren(...children) { this.children = []; this.append(...children); }
  replaceWith(other) {
    const siblings = this.parent.children;
    siblings[siblings.indexOf(this)] = other;
    other.parent = this.parent;
  }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {} };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { repoItem } = await import("../public/assets/pages/org/repos.js");
const { subItem } = await import("../public/assets/lib/sidebar.js");

const org = { slug: "acme" };

test("repoItem", async (t) => {
  const cases = [
    { name: "main passing, nothing running", summary: { mainStatus: "passing", working: false }, dot: "success", dotLabel: "main passing", pulsing: false },
    { name: "main failing, a run going", summary: { mainStatus: "failing", working: true }, dot: "danger", dotLabel: "main failing, a job or delivery running", pulsing: true },
    { name: "no pipelines on main, a delivery going", summary: { mainStatus: "none", working: true }, dot: "info", dotLabel: "a job or delivery running", pulsing: true },
    { name: "no pipelines on main, nothing running", summary: { mainStatus: "none", working: false }, dot: null, dotLabel: null, pulsing: false },
    { name: "no summary", summary: undefined, dot: null, dotLabel: null, pulsing: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const item = repoItem(org, { slug: "website", summary: c.summary });
      assert.deepEqual({ dot: item.dot, dotLabel: item.dotLabel, pulsing: item.pulsing }, { dot: c.dot, dotLabel: c.dotLabel, pulsing: c.pulsing });
    });
  }
});

test("subItem", async (t) => {
  const cases = [
    { name: "a pulsing dot", item: { dot: "ai", dotLabel: "Working", pulsing: true }, dotClass: "nav-sub-item-dot tone-ai nav-sub-item-dot-pulsing" },
    { name: "a still dot", item: { dot: "success", dotLabel: "main passing", pulsing: false }, dotClass: "nav-sub-item-dot tone-success" },
    { name: "no dot", item: {}, dotClass: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const row = subItem({ key: "k", label: "website", href: "/acme/website", ...c.item });
      const dot = row.children.find((e) => e && String(e.className).startsWith("nav-sub-item-dot"));
      assert.equal(dot ? dot.className : null, c.dotClass);
    });
  }
});

test("repoItem visibility badge", async (t) => {
  const cases = [
    { visibility: "public", badge: "globe", badgeLabel: "Public", title: "website · Public" },
    { visibility: "internal", badge: "building-2", badgeLabel: "Internal", title: "website · Internal" },
    { visibility: "private", badge: "lock", badgeLabel: "Private", title: "website · Private" },
    { visibility: undefined, badge: null, badgeLabel: null, title: "website" },
  ];
  for (const c of cases) {
    await t.test(String(c.visibility), () => {
      const item = repoItem(org, { slug: "website", visibility: c.visibility });
      assert.deepEqual({ badge: item.badge, badgeLabel: item.badgeLabel, title: item.title }, { badge: c.badge, badgeLabel: c.badgeLabel, title: c.title });
    });
  }
});

test("subItem badge", async (t) => {
  const cases = [
    { name: "a badge", item: { icon: "folder-git-2", badge: "lock", badgeLabel: "Private" }, badgeLabel: "Private" },
    { name: "no badge", item: { icon: "folder-git-2" }, badgeLabel: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const row = subItem({ key: "k", label: "website", href: "/acme/website", ...c.item });
      const leading = row.children.find((e) => e && e.className === "nav-sub-item-leading");
      const badge = leading ? leading.children.find((e) => e && e.className === "nav-sub-item-badge") : null;
      assert.equal(badge ? badge.getAttribute("aria-label") : null, c.badgeLabel);
      if (badge) assert.equal(badge.getAttribute("role"), "img");
    });
  }
});

test("repoItem icon", async (t) => {
  const cases = [
    { name: "an icon from its README", summary: { icon: { path: "docs/my logo.png", commit: "abc123" } },
      image: "/v1/orgs/acme/repos/website/raw?ref=abc123&path=docs%2Fmy+logo.png" },
    { name: "no icon", summary: { mainStatus: "none" }, image: null },
    { name: "no summary", summary: undefined, image: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const item = repoItem(org, { slug: "website", summary: c.summary });
      assert.equal(item.image, c.image);
      assert.equal(item.icon, "folder-git-2");
    });
  }
});

test("subItem image", async (t) => {
  const cases = [
    { name: "an image in place of the icon", item: { icon: "folder-git-2", image: "/raw?path=logo.png" }, src: "/raw?path=logo.png" },
    { name: "an image under a badge", item: { icon: "folder-git-2", image: "/raw?path=logo.png", badge: "lock", badgeLabel: "Private" }, src: "/raw?path=logo.png" },
    { name: "no image", item: { icon: "folder-git-2" }, src: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const row = subItem({ key: "k", label: "website", href: "/acme/website", ...c.item });
      const first = row.children[0];
      const leading = first.className === "nav-sub-item-leading" ? first.children[0] : first;
      const img = leading.tagName === "IMG" ? leading : null;
      assert.equal(img ? img.getAttribute("src") : null, c.src);
      if (img) assert.equal(img.className, "nav-sub-item-image");
    });
  }
});

test("subItem image that fails to load", async (t) => {
  const folder = '<svg viewBox="0 0 24 24"><path d="M9 20H4';
  const cases = [
    { name: "falls back to the icon", item: { icon: "folder-git-2", image: "/raw?path=logo.png" } },
    { name: "falls back to the icon under a badge", item: { icon: "folder-git-2", image: "/raw?path=logo.png", badge: "lock", badgeLabel: "Private" } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const row = subItem({ key: "k", label: "website", href: "/acme/website", ...c.item });
      const holder = row.children[0].className === "nav-sub-item-leading" ? row.children[0] : row;
      const img = holder.children[0];
      img.listeners.error({ currentTarget: img });
      const leading = holder.children[0];
      assert.equal(leading.tagName, "SPAN");
      assert.ok(leading.innerHTML.startsWith(folder), leading.innerHTML);
      if (c.item.badge) assert.equal(holder.children[1].className, "nav-sub-item-badge");
    });
  }
});
