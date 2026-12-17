// Tests of lib/dom.js's replaceKeepingScroll, which a delivery's page uses to draw its body again without its Roots
// list jumping back to the top. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as replaceKeepingScroll uses: its children, and a selector that matches by name.
class Element {
  constructor(name, ...children) {
    Object.assign(this, { name, scrollTop: 0, children });
  }
  replaceChildren(...children) { this.children = children; }
  querySelector(selector) {
    for (const c of this.children) {
      if (c.name === selector) return c;
      const found = c.querySelector(selector);
      if (found) return found;
    }
    return null;
  }
}
globalThis.document = { getElementById: () => null };
const { replaceKeepingScroll } = await import("../public/assets/lib/dom.js");

// page is a delivery body: its columns, with a Roots list scrolled to listTop, and a log.
const page = (listTop) => {
  const list = new Element("roots");
  list.scrollTop = listTop;
  return new Element("body", new Element("columns", new Element("card", list), new Element("log")));
};

test("replaceKeepingScroll", async (t) => {
  const cases = [
    { name: "a scrolled list keeps its place", before: 240, next: () => [new Element("columns", new Element("card", new Element("roots")))], want: 240 },
    { name: "a list at its top stays there", before: 0, next: () => [new Element("columns", new Element("card", new Element("roots")))], want: 0 },
    { name: "a body that had no list starts the new one at its top", before: null, next: () => [new Element("columns", new Element("card", new Element("roots")))], want: 0 },
    { name: "a body that draws no list draws without error", before: 240, next: () => [new Element("empty")], want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const body = c.before === null ? new Element("body", new Element("empty")) : page(c.before);
      const children = c.next();
      replaceKeepingScroll(body, "roots", ...children);
      assert.deepEqual(body.children, children);
      const list = body.querySelector("roots");
      assert.equal(list ? list.scrollTop : null, c.want);
    });
  }
});
