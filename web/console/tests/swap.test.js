// Tests of lib/swap.js, which keeps the page shown until the next one has drawn, then shows it at once. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { showPage } from "../public/assets/lib/swap.js";

// observers are the MutationObservers the page under test made, each with the element it watches.
const observers = new Set();
globalThis.MutationObserver = class {
  constructor(callback) { this.callback = callback; }
  observe(target) { this.target = target; observers.add(this); }
  disconnect() { observers.delete(this); }
};

// Element is as much of a DOM element as showPage uses; append tells the observers of the element, after the task, as
// a browser does.
class Element {
  constructor(name) {
    this.name = name;
    this.children = [];
    this.parent = null;
    this.scrollTop = 0;
    const classes = new Set();
    this.classList = { add: (c) => classes.add(c), remove: (c) => classes.delete(c), contains: (c) => classes.has(c) };
  }
  get childNodes() { return this.children; }
  get childElementCount() { return this.children.length; }
  append(...children) {
    for (const c of children) {
      c.parent?.children.splice(c.parent.children.indexOf(c), 1);
      c.parent = this;
      this.children.push(c);
    }
    for (const o of observers) if (o.target === this) queueMicrotask(() => observers.has(o) && o.callback());
  }
  replaceChildren(...children) {
    [...this.children].forEach((c) => c.remove());
    this.append(...children);
  }
  remove() {
    if (!this.parent) return;
    this.parent.children.splice(this.parent.children.indexOf(this), 1);
    this.parent = null;
  }
}

// shown is what content shows: the names of its children that aren't pending.
const shown = (content) => content.children.filter((c) => !c.classList.contains("app-pending")).map((c) => c.name);

// page is a page's heading and main, named after it.
const page = (name) => ({ head: new Element(name + " heading"), main: new Element(name + " main") });

const settle = () => new Promise((r) => setTimeout(r, 0));

test("showPage", async (t) => {
  await t.test("the first page shows at once", () => {
    const content = new Element("content");
    const first = page("first");
    showPage(content, [first.head, first.main], first.main, false);
    assert.deepEqual(shown(content), ["first heading", "first main"]);
  });

  await t.test("a shell drawn anew shows its page at once, whatever it held", () => {
    const content = new Element("content");
    content.append(new Element("stale"));
    const first = page("first");
    showPage(content, [first.head, first.main], first.main, false);
    assert.deepEqual(content.children.map((c) => c.name), ["first heading", "first main"]);
  });

  await t.test("the page shown stays until the next one draws, then the next one shows alone", async () => {
    const content = new Element("content");
    const first = page("first");
    const next = page("next");
    showPage(content, [first.head, first.main], first.main, false);
    content.scrollTop = 300;
    showPage(content, [next.head, next.main], next.main, true);
    assert.deepEqual(shown(content), ["first heading", "first main"]);
    assert.equal(next.main.parent, content, "the next page draws into a main that is in the page");
    next.main.append(new Element("section"));
    await settle();
    assert.deepEqual(content.children.map((c) => c.name), ["next heading", "next main"]);
    assert.deepEqual(shown(content), ["next heading", "next main"]);
    assert.equal(content.scrollTop, 0);
  });

  await t.test("a page that draws nothing shows after longestMillis", async () => {
    const content = new Element("content");
    const first = page("first");
    const next = page("next");
    showPage(content, [first.head, first.main], first.main, false);
    showPage(content, [next.head, next.main], next.main, true, 20);
    assert.deepEqual(shown(content), ["first heading", "first main"]);
    await new Promise((r) => setTimeout(r, 40));
    assert.deepEqual(shown(content), ["next heading", "next main"]);
  });

  await t.test("a page another takes the place of before it drew never shows", async () => {
    const content = new Element("content");
    const first = page("first");
    const second = page("second");
    const third = page("third");
    showPage(content, [first.head, first.main], first.main, false);
    showPage(content, [second.head, second.main], second.main, true);
    showPage(content, [third.head, third.main], third.main, true);
    assert.equal(second.main.parent, null);
    second.main.append(new Element("section"));
    await settle();
    assert.deepEqual(shown(content), ["first heading", "first main"]);
    third.main.append(new Element("section"));
    await settle();
    assert.deepEqual(content.children.map((c) => c.name), ["third heading", "third main"]);
  });
});
