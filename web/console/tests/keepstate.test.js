// Tests of lib/keepstate.js, which draws a page again without losing what its viewer did to it: a frame's loaded
// document, a part's scroll and the focus. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { keeps, pairsOf, replaceKeeping, stateOf } from "../public/assets/lib/keepstate.js";

// page is what the elements under test share: the element with the focus, and each element taken out of the page,
// which a frame loads again after.
const page = { activeElement: null, removed: [] };

// El is as much of a DOM element as replaceKeeping uses. moveBefore moves a connected element without taking it out.
class El {
  constructor(nodeName, attrs = {}, ...children) {
    Object.assign(this, { nodeName, attrs, nodeType: 1, childNodes: [], parentNode: null, scrollTop: 0, scrollLeft: 0, ownerDocument: page });
    this.append(...children);
  }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get id() { return this.attrs.id || ""; }
  get isConnected() { return this.nodeName === "MAIN" || !!this.parentNode?.isConnected; }
  getAttribute(name) { return this.attrs[name] ?? null; }
  detach() { if (this.parentNode) this.parentNode.childNodes.splice(this.parentNode.childNodes.indexOf(this), 1); this.parentNode = null; }
  remove() { this.detach(); page.removed.push(this); }
  append(...nodes) { for (const n of nodes) { n.detach(); n.parentNode = this; this.childNodes.push(n); } }
  replaceChildren(...nodes) { [...this.childNodes].filter((n) => !nodes.includes(n)).forEach((n) => n.remove()); this.append(...nodes); }
  focus() { page.activeElement = this; }
}
// Moving is an element of a browser that moves one without loading it again.
class Moving extends El {
  moveBefore(node, before) {
    node.detach();
    node.parentNode = this;
    this.childNodes.splice(this.childNodes.indexOf(before), 0, node);
  }
}

const el = (name, attrs, ...children) => new Moving(name, attrs, ...children);
const names = (els) => els.map((e) => e.nodeName + (e.attrs["data-key"] ? "#" + e.attrs["data-key"] : "") + (e.id ? "#" + e.id : ""));

test("pairsOf", async (t) => {
  const row = (key) => el("LI", { "data-key": key });
  const banner = () => el("DIV", { class: "alert" }), columns = () => el("DIV", { class: "columns" });
  const cases = [
    { name: "elements without keys pair by their name, class and place", olds: [el("P"), el("UL"), el("P")], news: [el("P"), el("UL"), el("P")], want: [[0, 0], [2, 2], [1, 1]] },
    { name: "a keyed row added above leaves each row its own", olds: [row("a"), row("b")], news: [row("new"), row("a"), row("b")], want: [[0, 1], [1, 2]] },
    { name: "a keyed row removed pairs with none", olds: [row("a"), row("b")], news: [row("b")], want: [[1, 0]] },
    { name: "keyed rows moved keep their pairs", olds: [row("a"), row("b")], news: [row("b"), row("a")], want: [[0, 1], [1, 0]] },
    { name: "an id tells an element as a key does", olds: [el("DIV", { id: "x" }), el("DIV")], news: [el("DIV"), el("DIV", { id: "x" })], want: [[0, 1], [1, 0]] },
    { name: "an element of another name pairs with none", olds: [el("P")], news: [el("DIV")], want: [] },
    { name: "a row without a key added above pairs no row with another's", olds: [el("LI"), el("LI")], news: [el("LI"), el("LI"), el("LI")], want: [] },
    { name: "a row without a key removed pairs no row with another's", olds: [el("LI"), el("LI")], news: [el("LI")], want: [] },
    { name: "a banner that appears above a section leaves the section its own", olds: [banner(), columns()], news: [banner(), el("DIV", { class: "banner" }), columns()], want: [[0, 0], [1, 2]] },
    { name: "a second banner of the same class pairs neither, and the section still", olds: [banner(), columns()], news: [banner(), banner(), columns()], want: [[1, 2]] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(pairsOf(c.olds, c.news).map(([old, now]) => [c.olds.indexOf(old), c.news.indexOf(now)]), c.want));
  }
});

test("keeps", async (t) => {
  const cases = [
    { name: "a frame of the same document", old: el("IFRAME", { srcdoc: "<p>a" }), now: el("IFRAME", { srcdoc: "<p>a" }), want: true },
    { name: "a frame of another document", old: el("IFRAME", { srcdoc: "<p>a" }), now: el("IFRAME", { srcdoc: "<p>b" }), want: false },
    { name: "a frame of the same address", old: el("IFRAME", { src: "/x" }), now: el("IFRAME", { src: "/x" }), want: true },
    { name: "a frame of another address", old: el("IFRAME", { src: "/x" }), now: el("IFRAME", { src: "/y" }), want: false },
    { name: "an element its page keeps", old: el("DIV", { "data-keep": "1" }), now: el("DIV", { "data-keep": "1" }), want: true },
    { name: "an element its page keeps, of another value", old: el("DIV", { "data-keep": "1" }), now: el("DIV", { "data-keep": "2" }), want: false },
    { name: "any other element", old: el("DIV"), now: el("DIV"), want: false },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(keeps(c.old, c.now), c.want));
});

// drawn is a page's sections as a draw makes them: a list of rows that scrolls, a frame of document, and a button.
const drawn = (rows, document) => [
  el("UL", { id: "list" }, ...rows.map((key) => el("LI", { "data-key": key }))),
  el("SECTION", {}, el("IFRAME", { srcdoc: document })),
  el("BUTTON", { id: "more" }),
];

test("stateOf", () => {
  const olds = drawn(["a", "b"], "<p>readme"), news = drawn(["new", "a", "b"], "<p>readme");
  olds[0].scrollTop = 120;
  olds[0].children[1].scrollLeft = 7;
  const state = stateOf(olds, news, olds[2]);
  assert.deepEqual(state.kept.map(([old, now]) => [old === olds[1].children[0], now === news[1].children[0]]), [[true, true]]);
  assert.deepEqual(state.scrolled.map(([now, top, left]) => [names([now])[0], top, left]), [["UL#list", 120, 0], ["LI#b", 0, 7]]);
  assert.equal(state.focused, news[2]);
});

test("replaceKeeping", async (t) => {
  const cases = [
    { name: "an unchanged page keeps its frame, its scroll and its focus", rows: ["a", "b"], document: "<p>readme", moving: true, wantFrameKept: true },
    { name: "a row changed above the frame keeps them too", rows: ["new", "a", "b"], document: "<p>readme", moving: true, wantFrameKept: true },
    { name: "a frame whose document changed is the new one", rows: ["a", "b"], document: "<p>readme, edited", moving: true, wantFrameKept: false },
    { name: "a browser that can't move a frame shows the new one, and keeps the rest", rows: ["a", "b"], document: "<p>readme", moving: false, wantFrameKept: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const olds = drawn(["a", "b"], "<p>readme"), news = drawn(c.rows, c.document);
      const error = el("P", { id: "error" });
      const main = c.moving ? el("MAIN", {}, error, ...olds) : new El("MAIN", {}, error, ...olds);
      const content = el("DIV", {}, main);
      const frame = olds[1].children[0];
      Object.assign(content, { scrollTop: 300 });
      olds[0].scrollTop = 120;
      Object.assign(page, { activeElement: olds[2], removed: [] });
      replaceKeeping(main, [error, ...news]);
      assert.deepEqual(names(main.children), ["P#error", "UL#list", "SECTION", "BUTTON#more"]);
      assert.deepEqual(names(main.children[1].children), c.rows.map((key) => "LI#" + key));
      // The page's new elements show, but for the frame that stays: each draw's handlers know its own elements.
      assert.equal(main.children[1], news[0]);
      assert.equal(main.children[2], news[1]);
      assert.equal(main.children[2].children[0] === frame, c.wantFrameKept);
      // A frame taken out of the page loads again when put back: one that stays never leaves it.
      assert.equal(frame.isConnected, c.wantFrameKept);
      assert.equal(page.removed.includes(frame), false);
      assert.equal(page.removed.includes(error), false, "an element drawn again as it is stays in the page");
      assert.equal(news[0].scrollTop, 120);
      assert.equal(content.scrollTop, 300);
      assert.equal(page.activeElement, news[2]);
    });
  }
  await t.test("a frame that is the page's own child stays", () => {
    const frame = el("IFRAME", { srcdoc: "<p>readme" }), kept = el("DIV", { "data-keep": "editor" });
    const main = el("MAIN", {}, el("P"), frame, kept);
    el("DIV", {}, main);
    page.removed = [];
    replaceKeeping(main, [el("P"), el("IFRAME", { srcdoc: "<p>readme" }), el("DIV", { "data-keep": "editor" })]);
    assert.deepEqual(names(main.children), ["P", "IFRAME", "DIV"]);
    assert.equal(main.children[1], frame);
    assert.equal(main.children[2], kept);
    assert.equal(page.removed.includes(frame) || page.removed.includes(kept), false);
  });
  await t.test("a page's first draw has nothing to keep", () => {
    const main = el("MAIN"), content = el("DIV", {}, main);
    content.scrollTop = 300; // the page shown before it, still in place
    const news = drawn(["a"], "<p>readme");
    replaceKeeping(main, news);
    assert.deepEqual(main.children, news);
  });
});
