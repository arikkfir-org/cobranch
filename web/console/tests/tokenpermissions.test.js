// Tests of changing what a personal token may do from Account (pages/settings.js): what its dialog ticks, and what it
// asks the REST API for. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as the dialog (lib/dialog.js) uses.
class Element {
  constructor(tagName) { Object.assign(this, { tagName: tagName.toUpperCase(), className: "", textContent: "", value: "", children: [], attributes: new Map(), listeners: {}, dataset: {} }); }
  get firstChild() { return this.children[0] || null; }
  setAttribute(k, v) { this.attributes.set(k, String(v)); if (k === "value") this.value = v; }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  append(...children) { for (const c of children) { if (c instanceof Element) c.parent = this; this.children.push(c); } }
  replaceChildren(...children) { this.children = []; this.append(...children); }
  replaceWith(el) { el.parent = this.parent; this.parent.children.splice(this.parent.children.indexOf(this), 1, el); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); }
  querySelector() { return null; }
  showModal() { this.open = true; }
  close() { this.open = false; this.listeners.close?.(); }
}
const all = (el, match) => el instanceof Element ? [...(match(el) ? [el] : []), ...el.children.flatMap((c) => all(c, match))] : [];
const find = (el, match) => all(el, match)[0] || null;
const hasClass = (name) => (el) => el.className.split(" ").includes(name);
const textOf = (el) => el instanceof Element ? el.textContent + el.children.map(textOf).join("") : String(el);

let changes = []; // the changes the REST API was asked for: their paths, If-Match, type and bodies
let answer = null; // what it answers them
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag), createTextNode: (text) => text,
  addEventListener() {}, querySelector: () => null, querySelectorAll: () => [], documentElement: new Element("html"), body: new Element("body"), head: new Element("head") };
globalThis.window = globalThis;
globalThis.location = { href: "http://console.test/settings", pathname: "/settings", search: "", hash: "" };
globalThis.history = { state: null, replaceState() {}, pushState() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
globalThis.requestAnimationFrame = () => 0;
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;
globalThis.fetch = async (url, { method, headers, body }) => {
  changes.push([method, new URL(url, "http://console.test").pathname, headers["If-Match"], headers["Content-Type"], JSON.parse(body)]);
  const [status, problem] = answer;
  return { status, ok: status < 300, headers: { get: () => null }, json: async () => problem || {} };
};
const { setPermissions } = await import("../public/assets/lib/state.js");
const { editToken } = await import("../public/assets/pages/settings.js");

test("the dialog changes a token's permissions, from the version it read, or says why not", async (t) => {
  const cases = [
    { name: "one more", held: ["repo.read"], toggle: ["repo.push"], answer: [200], want: ["repo.push", "repo.read"] },
    { name: "one fewer", held: ["repo.push", "repo.read"], toggle: ["repo.push"], answer: [200], want: ["repo.read"] },
    { name: "one held that the list lacks is kept", held: ["orgs.create", "repo.read"], toggle: ["org.read"], answer: [200], want: ["org.read", "repo.read", "orgs.create"] },
    { name: "none left", held: ["repo.read"], toggle: ["repo.read"], wantError: "Pick at least one permission for the token." },
    { name: "changed meanwhile", held: ["repo.read"], toggle: ["repo.push"], answer: [412, { code: "precondition.failed", detail: "It changed since you read it: read it again." }],
      want: ["repo.push", "repo.read"], wantError: "It changed since you read it: read it again." },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      [changes, answer] = [[], c.answer];
      let refreshCount = 0;
      document.body.replaceChildren();
      setPermissions(["org.read", "repo.push", "repo.read"]);
      editToken({ id: "t1", name: "Laptop", permissions: c.held, version: 3 }, () => { refreshCount++; });
      const dialog = find(document.body, hasClass("dialog"));
      const boxes = all(dialog, (el) => el.tagName === "INPUT");
      assert.match(textOf(dialog), /Edit permissions.*What Laptop may do/);
      assert.deepEqual(boxes.filter((b) => b.checked).map((b) => b.value).sort(), c.held, "it starts from what the token holds");
      for (const p of c.toggle) { const box = boxes.find((b) => b.value === p); box.checked = !box.checked; }

      await find(dialog, (el) => el.tagName === "FORM").listeners.submit({ preventDefault() {} });
      assert.deepEqual(changes, c.want ? [["PATCH", "/v1/me/tokens/t1", '"3"', "application/merge-patch+json", { permissions: c.want }]] : []);
      assert.equal(dialog.open, !!c.wantError);
      assert.equal(refreshCount, c.wantError ? 0 : 1);
      if (c.wantError) assert.equal(textOf(find(dialog, hasClass("banner"))), c.wantError);
    });
  }
});
