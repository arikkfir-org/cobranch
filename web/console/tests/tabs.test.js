// Tests of lib/tabs.js's tab bar, which draws once with its tabs' counts in place: hidden until its counts were read once,
// then at once with the counts read last. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/tabs.js use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, textContent: "", children: [], attributes: new Map() });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  // querySelector finds the descendant whose class is the selector's one class.
  querySelector(selector) {
    for (const c of this.children.filter((c) => c instanceof Element)) {
      if (selector === "." + c.className) return c;
      const found = c.querySelector(selector);
      if (found) return found;
    }
    return null;
  }
}

// drawnBar is the tab bar the page shows, which document.querySelectorAll searches for recount.
let drawnBar = null;
globalThis.document = {
  getElementById: () => null,
  createElement: (tag) => new Element(tag),
  querySelectorAll: (selector) => drawnBar?.children.filter((a) => selector.includes('[data-tab="' + a.getAttribute("data-tab") + '"]')) || [],
};
const { recount, tabBar } = await import("../public/assets/lib/tabs.js");

// deferred is a promise with the functions that settle it.
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

// settle lets the promises already settled run what waits on them.
const settle = () => new Promise((r) => setTimeout(r, 0));

// draw draws a bar of General and Members, whose count is answered by the promise count gives, under root.
function draw(root, count) {
  const tabs = [["", { tab: { label: "General", order: 0 } }], ["members", { tab: { label: "Members", order: 10 }, count }]];
  drawnBar = tabBar(tabs, "", (p) => root + "/settings" + (p ? "/" + p : ""), {}, "Settings");
  return drawnBar;
}

// shown is what the bar shows: busy (hidden) or the Members tab's count, "" for none.
const shown = (bar) => bar.getAttribute("aria-busy") ? "busy" : (({ hidden, textContent }) => hidden ? "" : textContent)(bar.querySelector(".tab-count"));

test("tabBar", async (t) => {
  await t.test("a bar without counts shows at once", () => {
    const bar = tabBar([["", { tab: { label: "General", order: 0 } }]], "", (p) => "/a/settings" + p, {}, "Settings");
    assert.equal(bar.getAttribute("aria-busy"), null);
  });

  const cases = [
    { name: "a first count answered shows the bar with it", root: "/b", first: (d) => d.resolve(3), want: "3" },
    { name: "a first count that fails shows the bar without it", root: "/c", first: (d) => d.reject(new Error("refused")), want: "" },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const count = deferred();
      const bar = draw(c.root, () => count.promise);
      assert.equal(shown(bar), "busy");
      c.first(count);
      await settle();
      assert.equal(shown(bar), c.want);
    });
  }

  await t.test("a bar drawn again shows the count read last at once, then the one it reads", async () => {
    draw("/d", () => 3);
    await settle();
    const again = deferred();
    const bar = draw("/d", () => again.promise);
    assert.equal(shown(bar), "3");
    again.resolve(4);
    await settle();
    assert.equal(shown(bar), "4");
  });

  await t.test("a count that fails on a later draw keeps the one before it", async () => {
    draw("/e", () => 3);
    await settle();
    const bar = draw("/e", () => Promise.reject(new Error("refused")));
    await settle();
    assert.equal(shown(bar), "3");
  });

  await t.test("a count answered none hides", async () => {
    draw("/g", () => 3);
    await settle();
    const bar = draw("/g", () => null);
    assert.equal(shown(bar), "3");
    await settle();
    assert.equal(shown(bar), "");
  });

  await t.test("recount shows its count and keeps it for the next draw", async () => {
    const bar = draw("/f", () => 3);
    await settle();
    recount("members", 7);
    assert.equal(shown(bar), "7");
    assert.equal(shown(draw("/f", () => new Promise(() => {}))), "7");
  });
});
