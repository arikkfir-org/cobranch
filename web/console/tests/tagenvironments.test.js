// Tests of how the Console shows an environment of tags (lib/environments.js): its row on the Delivery page names the
// tag it runs where a branch's environment names the branch, and the Targets card says what each target delivers. Run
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
const { environmentsCard, targetsCard } = await import("../public/assets/lib/environments.js");
const { icon } = await import("../public/assets/lib/icons.js");

// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (typeof el === "string" ? el : el.children.map(textOf).join(""));
// all are an element and every element under it.
const all = (el) => (typeof el === "string" ? [] : [el, ...el.children.flatMap(all)]);
// at makes the links the cards draw.
const at = { environment: (id) => "/environments/" + id, delivery: (id, n) => "/environments/" + id + "/" + n, commit: (sha) => "/commit/" + sha,
  branchPage: (name, tab) => "/branches/" + name + (tab ? "?tab=" + tab : ""), history: (ref) => "/commits/" + ref, blob: (ref, path) => "/blob/" + ref + "/" + path };

test("an environment's row names its branch, or the tag it runs", async (t) => {
  const cases = [
    { name: "a branch's environment", env: { branch: "main" }, glyph: "git-branch", text: "main", href: "/branches/main?tab=environment", copy: "Copy branch name main" },
    { name: "an environment of tags", env: { tag: "v1.2.0" }, glyph: "tag", text: "v1.2.0", href: "/commits/v1.2.0", copy: "Copy tag name v1.2.0" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const e = { id: "env-1", target: { id: "t-1", displayName: "release" }, health: "healthy", sync: "synced", ...c.env };
      const title = all(environmentsCard(at, [e])).find((el) => el.className === "card-row-title");
      const glyph = title.children.find((el) => el.className === "icon" && el !== title.children[0]);
      assert.equal(glyph.innerHTML, icon(c.glyph).innerHTML);
      const link = title.children.find((el) => el.className === "environment-branch");
      assert.equal(textOf(link), c.text);
      assert.equal(link.getAttribute("href"), c.href);
      assert.equal(title.children.at(-1).getAttribute("aria-label"), c.copy);
    });
  }
});

test("the Targets card says what each target delivers", async (t) => {
  const target = { name: "release", branches: [], tags: [], namespace: "shop", url: "" };
  const cases = [
    { name: "branches", target: { ...target, branches: ["feature/**", "fix/**"] }, want: "feature/**, fix/**" },
    { name: "tags", target: { ...target, tags: ["v*.*.*", "!v*-*"] }, want: "tags v*.*.*, !v*-*" },
    { name: "tags of commits a branch reaches", target: { ...target, tags: ["v*"], reachableFrom: "main" }, want: "tags v* on main" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const els = all(targetsCard(at, [c.target], true));
      assert.deepEqual(els.filter((el) => el.tagName === "TH").map(textOf), ["Target", "Delivers", "Namespace", "URL"]);
      assert.equal(textOf(els.filter((el) => el.tagName === "TD")[1]), c.want);
    });
  }
});
