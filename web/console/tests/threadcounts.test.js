// Tests of the review thread counts on a branch's diff (lib/diff.js threadsBadge, lib/diffthreads.js tally): each file
// that holds threads shows open / resolved on its Files row and on its card's header, amber while any is open, grey
// once all are resolved, and counts again as a thread resolves. Run with `node --test web/console/tests/`.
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
const isBadge = (el) => typeof el.className === "string" && el.className.split(" ").includes("badge-threads");
// shown is what a badge shows: its count, its tone, or "none" while it is hidden.
const shown = (badge) => badge.hidden ? "none" : badge.children[1].children[0] + " " + badge.className.split(" ")[1];

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createTextNode: (text) => text, addEventListener() {}, documentElement: {} };
globalThis.getComputedStyle = () => ({ getPropertyValue: () => "", colorScheme: "light", display: "block" });
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.location = { href: "http://console.test/" };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

const hunk = { oldStart: 1, oldLines: 1, newStart: 1, newLines: 1, lines: [{ kind: "context", text: "x", oldLine: 1, newLine: 1 }] };
const files = [
  { path: "a.go", status: "modified", additions: 1, deletions: 1, object: "a1", hunks: [hunk] },
  { path: "b.go", status: "modified", additions: 1, deletions: 1, object: "b1", hunks: [hunk] },
  { path: "c.go", oldPath: "old/c.go", status: "renamed", additions: 0, deletions: 0, object: "c1", hunks: [hunk] },
  { path: "d.go", status: "modified", additions: 1, deletions: 1, object: "d1", hunks: [hunk] },
];
// thread is a thread on line 1 of path at commit sha.
const thread = (id, sha, path, extra = {}) => ({ id, version: 1, anchor: { sha, path, startLine: 1, endLine: 1 }, messages: [], ...extra });
const resolved = { resolvedAt: "2026-12-18T10:00:00Z" };
let threads = [];
const answer = (body) => Promise.resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => body });
globalThis.fetch = (url, options = {}) => {
  const path = new URL(url, "http://console.test").pathname;
  if (options.method === "PATCH") {
    const id = path.split("/").pop();
    const body = JSON.parse(options.body);
    return answer({ ...threads.find((t) => t.id === id), resolvedAt: body.resolved ? "2026-12-18T12:00:00Z" : null, version: 2 });
  }
  if (path.endsWith("/chat")) return answer({ threads });
  if (path.endsWith("/diff")) return answer({ base: "b0", head: "h1", additions: 3, deletions: 3, filesLeftOut: 0, files });
  return new Promise(() => {});
};
const { diffView } = await import("../public/assets/lib/diff.js");
const { lineThreads } = await import("../public/assets/lib/diffthreads.js");
const { threadDrawn } = await import("../public/assets/lib/chat.js");

test("counting a file's threads", async (t) => {
  const cases = [
    { name: "no threads show no count", threads: [], want: ["none", "none", "none", "none"] },
    { name: "an open thread counts amber", threads: [thread("t1", "h1", "a.go")], want: ["1 / 0 tone-warning", "none", "none", "none"] },
    { name: "resolved threads alone count grey", threads: [thread("t1", "h1", "b.go", resolved), thread("t2", "old", "b.go", { ...resolved, outdated: true })],
      want: ["none", "0 / 2 tone-neutral", "none", "none"] },
    { name: "open and resolved count together, amber", threads: [thread("t1", "h1", "a.go"), thread("t2", "h1", "a.go", resolved)],
      want: ["1 / 1 tone-warning", "none", "none", "none"] },
    { name: "a renamed file counts threads on its old path", threads: [thread("t1", "b0", "old/c.go"), thread("t2", "h1", "c.go")],
      want: ["none", "none", "2 / 0 tone-warning", "none"] },
    { name: "an open thread whose lines changed since counts nowhere", threads: [thread("t1", "old", "d.go", { outdated: true })],
      want: ["none", "none", "none", "none"] },
    { name: "a thread on no line counts nowhere", threads: [{ id: "t1", version: 1, messages: [] }], want: ["none", "none", "none", "none"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = c.threads;
      const branch = "/orgs/acme/repos/web/branches/x";
      const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
      const [parts] = await diffView(branch + "/diff", at, null, { chat: branch + "/chat" }, null, null, null);
      const body = parts.children.find((el) => el.className === "diff-body");
      const [list, cards] = body.children;
      const rows = list.children[1].children;
      assert.deepEqual(rows.map((row) => shown(find(row, isBadge))), c.want, "Files rows");
      assert.deepEqual(cards.children.map((card) => shown(find(card.children[0], isBadge))), c.want, "file headers");
    });
  }
});

test("counting again as a thread resolves", async () => {
  threads = [thread("t1", "h1", "a.go"), thread("t2", "h1", "a.go", resolved)];
  const tallied = await lineThreads({ chat: "/orgs/acme/repos/web/branches/x/chat", post: true, moderate: true });
  let calls = 0;
  tallied.listen("files\na.go", () => calls++);
  assert.deepEqual(tallied.tally(["a.go"]), { open: 1, resolved: 1 });
  const [view] = tallied.under(threads[0].anchor);
  const resolve = find(view, (el) => el.tagName === "button" && [el.children].flat(Infinity).includes("Resolve"));
  resolve.dispatch("click");
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(tallied.tally(["a.go"]), { open: 0, resolved: 2 });
  assert.equal(calls, 1);
});

test("following the conversation pane", async (t) => {
  const chat = "/orgs/acme/repos/web/branches/x/chat";
  const cases = [
    { name: "resolved in the pane", change: (ts) => ({ ...ts[0], resolvedAt: "2026-12-18T10:00:00Z" }), want: { open: 0, resolved: 2 }, calls: 1 },
    { name: "reopened in the pane", change: (ts) => ({ ...ts[1], resolvedAt: null }), want: { open: 2, resolved: 0 }, calls: 1 },
    { name: "reopened once its lines changed", change: (ts) => ({ ...ts[1], resolvedAt: null, outdated: true }), want: { open: 1, resolved: 0 }, calls: 1 },
    { name: "an outdated open thread resolved in the pane", start: [{ outdated: true }], change: (ts) => ({ ...ts[2], resolvedAt: "2026-12-18T10:00:00Z" }), want: { open: 1, resolved: 2 }, calls: 1 },
    { name: "an outdated resolved thread reopened, then resolved again", start: [{ outdated: true, ...resolved }],
      changes: (ts) => [{ ...ts[2], resolvedAt: null }, { ...ts[2], resolvedAt: "2026-12-18T11:00:00Z" }], want: { open: 1, resolved: 2 }, calls: 2 },
    { name: "an outdated open thread drawn as it was", start: [{ outdated: true }], change: (ts) => ts[2], want: { open: 1, resolved: 1 }, calls: 0 },
    { name: "a thread on no lines", change: (ts) => ({ ...ts[0], anchor: null, resolvedAt: "2026-12-18T10:00:00Z" }), want: { open: 1, resolved: 1 }, calls: 0 },
    { name: "drawn as it was", change: (ts) => ts[0], want: { open: 1, resolved: 1 }, calls: 0 },
    { name: "a thread of another conversation", change: (ts) => ({ ...ts[0], resolvedAt: "2026-12-18T10:00:00Z" }), other: true, want: { open: 1, resolved: 1 }, calls: 0 },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = [thread("t1", "h1", "a.go"), thread("t2", "h1", "a.go", resolved), ...(c.start || []).map((extra) => thread("t3", "h0", "a.go", extra))];
      const tallied = await lineThreads({ chat, post: true, moderate: true });
      let calls = 0;
      // A part drawn again replaces its listener: the first one here is never called.
      tallied.listen("card\na.go", () => { throw new Error("a replaced listener ran"); });
      tallied.listen("card\na.go", () => calls++);
      for (const changed of c.changes ? c.changes(threads) : [c.change(threads)]) threadDrawn(c.other ? chat + "-other" : chat, changed);
      assert.deepEqual({ tally: tallied.tally(["a.go"]), calls }, { tally: c.want, calls: c.calls });
    });
  }
});
