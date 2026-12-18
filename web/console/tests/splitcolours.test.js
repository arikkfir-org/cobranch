// Tests of how Split colours a branch's changed lines (lib/diff.js splitRows): a removed line beside the added line that
// replaced it shows on both sides as changed; a line added or removed alone shows on its side, with nothing on the
// other. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/diff.js and the helpers it calls use to draw a branch's diff.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, disabled: false, checked: false, title: "", textContent: "", innerHTML: "",
      children: [], attributes: new Map(), style: { setProperty() {} } });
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
  // dispatch runs what the element does on an event of type, as its viewer's click.
  dispatch(type) { for (const [t, fn] of this.listeners) if (t === type) fn({ currentTarget: this, stopPropagation() {}, preventDefault() {} }); }
  append(...children) { this.children.push(...children); }
  prepend(...children) { this.children.unshift(...children); }
  replaceChildren(...children) { this.children = children; }
}

// find answers the first element under el, depth first, that holds a child or text for which match is true.
function find(el, match) {
  if (!el || typeof el !== "object") return null;
  if (match(el)) return el;
  for (const c of [el.children || []].flat(Infinity)) {
    const found = find(c, match);
    if (found) return found;
  }
  return null;
}
// rowsOf answers every Split row of lines under el, each as its two halves' kinds: context, removed, added, changed or
// empty. A hunk's header is no row of lines.
function rowsOf(el, out = []) {
  if (!el || typeof el !== "object") return out;
  if (el.className === "diff-split-row") {
    const kind = (half) => {
      const c = half.className.split(" ");
      return c.includes("diff-filler") ? "empty" : c.includes("diff-changed") ? "changed " + c[1].slice(5) : c[1].slice(5);
    };
    const kinds = el.children.map(kind);
    if (!kinds.includes("hunk")) out.push(kinds.join(" | "));
    return out;
  }
  for (const c of [el.children || []].flat(Infinity)) rowsOf(c, out);
  return out;
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createTextNode: (text) => text, addEventListener() {}, documentElement: {} };
globalThis.getComputedStyle = () => ({ getPropertyValue: () => "", colorScheme: "light", display: "block" });
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: (k) => k === "cobranch.diff.layout" ? "split" : null, setItem() {} };
globalThis.location = { href: "http://console.test/" };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

let lines = [];
const answer = (body) => Promise.resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => body });
globalThis.fetch = (url) => {
  const path = new URL(url, "http://console.test").pathname;
  if (path.endsWith("/diff")) {
    const hunk = { oldStart: 1, oldLines: 9, newStart: 1, newLines: 9, lines };
    return answer({ base: "b0", head: "h1", additions: 1, deletions: 1, filesLeftOut: 0,
      files: [{ path: "a.go", status: "modified", additions: 1, deletions: 1, object: "a1", hunks: [hunk] }] });
  }
  return new Promise(() => {});
};
const { diffView } = await import("../public/assets/lib/diff.js");

// line is a line of kind with text, numbered as the hunk goes.
const context = (text) => ({ kind: "context", text, oldLine: 1, newLine: 1 });
const removed = (text) => ({ kind: "removed", text, oldLine: 2 });
const added = (text) => ({ kind: "added", text, newLine: 2 });

test("colouring Split's lines", async (t) => {
  const cases = [
    { name: "a changed line shows on both sides as changed", lines: [context("x"), removed("count := 1"), added("count := 2")],
      want: ["context | context", "changed removed | changed added"] },
    { name: "an added line alone leaves the left empty", lines: [context("x"), added("y := 3")],
      want: ["context | context", "empty | added"] },
    { name: "a removed line alone leaves the right empty", lines: [removed("y := 3"), context("x")],
      want: ["removed | empty", "context | context"] },
    { name: "lines that differ entirely don't pair", lines: [removed("return fmt.Errorf(\"acknowledging\")"), added("}")],
      want: ["removed | empty", "empty | added"] },
    { name: "after a changed line, the rest stand alone, removed first",
      lines: [removed("count := 1"), removed("return fmt.Errorf(\"acknowledging\")"), added("count := 2"), added("}"), added("ok := true")],
      want: ["changed removed | changed added", "removed | empty", "empty | added", "empty | added"] },
    { name: "a changed line after lines alone keeps its place",
      lines: [removed("return fmt.Errorf(\"acknowledging\")"), removed("count := 1"), added("}"), added("count := 2")],
      want: ["removed | empty", "empty | added", "changed removed | changed added"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      lines = c.lines;
      const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
      const [parts] = await diffView("/orgs/acme/repos/web/branches/x/diff", at, null, null, null, null, null);
      assert.deepEqual(rowsOf(parts), c.want);
    });
  }
});
