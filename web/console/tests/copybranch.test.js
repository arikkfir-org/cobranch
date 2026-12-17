// Tests of Copy branch name (lib/code.js copyBranchName), the button beside a branch's name that copies the name. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/icons.js's icon use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), style: { setProperty() {} } });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {} };
globalThis.window = globalThis;
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
// copied holds what the button put on the clipboard.
const copied = [];
Object.defineProperty(globalThis, "navigator", { value: { clipboard: { writeText: async (text) => { copied.push(text); } } } });
const { copyBranchName } = await import("../public/assets/lib/code.js");

test("copyBranchName", async (t) => {
  const cases = [
    { name: "a branch's name", branch: "feature/push-worker" },
    { name: "main", branch: "main" },
    { name: "a name with characters a URL escapes", branch: "fix/a b#c" },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      copied.length = 0;
      const button = copyBranchName(c.branch);
      assert.equal(button.tagName, "BUTTON");
      assert.equal(button.className, "icon-btn icon-btn-ghost icon-btn-sm");
      assert.equal(button.getAttribute("aria-label"), "Copy branch name " + c.branch);
      assert.equal(button.getAttribute("title"), "Copy branch name " + c.branch);
      await button.onclick();
      assert.deepEqual(copied, [c.branch]);
    });
  }
});
