// Tests of opening a message's link (#message-<id>), in the conversation pane (lib/chat.js conversation) and on the lines
// of a branch's diff (lib/diff.js, lib/diffthreads.js): the thread that holds the message opens, resolved or outdated
// too, the message comes into view, unfolded from a file Not viewed hides, and is marked; a message the conversation
// doesn't hold says so. A link the address names after the pane drew moves the mark, or clears it and the banner once it
// names none, a Markdown file's thread shows its lines without changing the viewer's view, and a link to a branch only
// archived opens it, on the tab and at the message the link names (pages/repo/branches.js noLiveBranch). And Copy link,
// which copies the link the API answers. And a link inside a message, which keeps its title. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/chat.js, lib/diff.js and the helpers they call use here.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, disabled: false, checked: false, title: "", textContent: "", innerHTML: "", value: "",
      children: [], parent: null, attributes: new Map(), style: { setProperty() {} }, isConnected: true, scrollTop: 0, scrollHeight: 0, clientHeight: 0 });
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
  dispatch(type) { for (const [t, fn] of this.listeners) if (t === type) fn({ currentTarget: this, target: this, stopPropagation() {}, preventDefault() {} }); }
  click() { this.dispatch("click"); }
  take(children) {
    for (const c of children) if (c instanceof Element) { c.remove(); c.parent = this; }
    return children;
  }
  append(...children) { this.children.push(...this.take(children)); }
  prepend(...children) { this.children.unshift(...this.take(children)); }
  replaceChildren(...children) {
    this.children.forEach((c) => { if (c instanceof Element) c.parent = null; });
    this.children = [];
    this.append(...children);
  }
  remove() {
    if (this.parent) this.parent.children.splice(this.parent.children.indexOf(this), 1);
    this.parent = null;
  }
  after(...els) { const p = this.parent; p.children.splice(p.children.indexOf(this) + 1, 0, ...p.take(els)); }
  replaceWith(el) {
    if (!this.parent) return;
    this.after(el);
    this.remove();
  }
  get nextElementSibling() { return this.parent ? this.parent.children[this.parent.children.indexOf(this) + 1] || null : null; }
  // closest and querySelector take a tag or a class, which is all the code under test asks for.
  matches(selector) { return selector.startsWith(".") ? this.classList.contains(selector.slice(1)) : this.tagName === selector; }
  closest(selector) { return this.matches(selector) ? this : this.parent && this.parent.closest(selector); }
  querySelector(selector) { return find(this, (el) => el !== this && el.matches(selector)); }
  scrollIntoView() { scrolled.push(this); }
  focus() {}
}

function all(el, match, out = []) {
  if (!el || typeof el !== "object") return out;
  if (match(el)) out.push(el);
  for (const c of [el.children || []].flat(Infinity)) all(c, match, out);
  return out;
}
const find = (el, match) => all(el, match)[0] || null;
const hasClass = (name) => (el) => typeof el.className === "string" && el.className.split(" ").includes(name);
const textOf = (el) => typeof el !== "object" || !el ? String(el ?? "") : el.hidden ? "" : [el.children].flat(Infinity).map(textOf).join("") + (el.children.length ? "" : el.textContent);
const tick = () => new Promise((r) => setTimeout(r, 0));
const scrolled = []; // the elements brought into view, in order
const copied = []; // what went on the clipboard
const moved = []; // the addresses the Console moved to

const stored = new Map(); // what this browser keeps, by key
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createTextNode: (text) => text, addEventListener() {},
  documentElement: {}, body: new Element("body") };
globalThis.getComputedStyle = () => ({ getPropertyValue: () => "", colorScheme: "light", display: "block" });
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, String(v)) };
globalThis.location = { href: "http://console.test/", pathname: "/acme/web/branches/x", search: "", hash: "" };
globalThis.history = { state: null, replaceState: (state, title, url) => moved.push(url), pushState: (state, title, url) => moved.push("pushed " + url) };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and a diff asks every five whether it still shows: the timers
// would keep this test running.
globalThis.setInterval = () => 0;
globalThis.requestAnimationFrame = (fn) => setTimeout(fn, 0);
globalThis.HTMLTextAreaElement = class { get value() { return this.text || ""; } set value(v) { this.text = v; } setRangeText() {} };
Object.defineProperty(globalThis, "navigator", { configurable: true, value: { clipboard: { writeText: (text) => { copied.push(text); return Promise.resolve(); } } } });

const branch = "/orgs/acme/repos/web/branches/x";
const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
// subject is the branch's conversation, as the pane shows it.
const subject = { key: "branch:acme/web/x", chat: branch + "/chat", post: true, moderate: true, at };
const ada = { id: "p1", displayName: "Ada", username: "ada" };
const message = (id, extra = {}) => ({ id, version: 1, body: "About " + id + ".", author: ada, createdAt: "2026-12-18T09:00:00Z", ...extra });
const resolved = { resolvedAt: "2026-12-18T10:00:00Z" };
const deleted = { body: "", deletedAt: "2026-12-18T11:00:00Z" };
// thread is a thread whose messages are its ID with m1 and m2 after it, on line 1 of a.go at the diff's head unless
// extra says otherwise.
const thread = (id, extra = {}, m2 = {}) => {
  const anchor = { sha: "h1", path: "a.go", startLine: 1, endLine: 1 };
  return { id, version: 1, createdAt: "2026-12-18T09:00:00Z", anchor, position: { side: "head", ...anchor }, messages: [message(id + "m1"), message(id + "m2", m2)], ...extra };
};
const hunk = { oldStart: 1, oldLines: 1, newStart: 1, newLines: 1, lines: [{ kind: "context", text: "x", oldLine: 1, newLine: 1 }] };
const codeFiles = [{ path: "a.go", status: "modified", additions: 1, deletions: 1, object: "a1", hunks: [hunk] },
  { path: "b.go", status: "modified", additions: 1, deletions: 1, object: "b1", hunks: [hunk] }];

let files = codeFiles; // the diff's files
let pages = []; // the chat's pages of threads, newest first, as the API answers them
let viewed = {}; // the viewer's Viewed marks
let archivedBranches = []; // the repository's archived branches
const answer = (body, link) => Promise.resolve({ status: 200, ok: true, headers: { get: (k) => k === "Link" ? link : null }, json: async () => body });
globalThis.fetch = (url) => {
  const u = new URL(url, "http://console.test");
  if (u.pathname.endsWith("/chat")) {
    const n = Number(u.searchParams.get("page") || 1);
    return answer({ threads: pages[n - 1], updatesCursor: "c1" }, n < pages.length ? `<${branch}/chat?page=${n + 1}>; rel="next"` : null);
  }
  if (u.pathname.endsWith("/diff")) return answer({ base: "b0", head: "h1", additions: 2, deletions: 2, filesLeftOut: 0, files });
  if (u.pathname.endsWith("/viewed")) return answer({ files: viewed });
  if (u.pathname.endsWith("/archived-branches")) return answer({ branches: archivedBranches });
  return new Promise(() => {}); // the chat's updates, a Markdown file's preview and a page drawn after a redirect, which never come
};
const { conversation, messageBody } = await import("../public/assets/lib/chat.js");
const { diffView } = await import("../public/assets/lib/diff.js");
const { noLiveBranch } = await import("../public/assets/pages/repo/branches.js");
const { converse, paneElement, setOpen } = await import("../public/assets/lib/pane.js");

// addressing sets the page's address to one with anchor hash, a new address each time; opening, to the link of message
// id.
let opened = 0;
const addressing = (hash) => Object.assign(globalThis.location, { hash, href: "http://console.test/acme/web/branches/x?n=" + ++opened + hash });
const opening = (id) => addressing("#message-" + id);

// shown is what a link shows: how many messages are marked, whether the thread of the one marked is open, what the
// message brought into view last says ("Deleted" for one deleted), and whether the pane says the message isn't there.
const shown = (el) => {
  const linked = all(el, hasClass("chat-message-linked"));
  const thread = linked[0] ? linked[0].closest(".app-thread-messages") : null;
  const missing = find(el, hasClass("banner-info"));
  const said = scrolled.length ? textOf(find(scrolled.at(-1), (p) => p.tagName === "p")).replace(/^Deleted.*/, "Deleted") : null;
  return { marked: linked.length, open: !!thread && !thread.hidden, inView: said, missing: !!missing && !missing.hidden };
};

test("opening a message's link in the pane", async (t) => {
  const cases = [
    { name: "a reply in an open thread opens, comes into view and is marked", pages: [[thread("t1")]], id: "t1m2",
      want: { marked: 1, open: true, inView: "About t1m2.", missing: false } },
    { name: "a reply in a resolved thread opens it", pages: [[thread("t1", resolved)]], id: "t1m2",
      want: { marked: 1, open: true, inView: "About t1m2.", missing: false } },
    { name: "a message on an older page shows once the pane reads it", pages: [[thread("t2")], [thread("t1")]], id: "t1m2",
      want: { marked: 1, open: true, inView: "About t1m2.", missing: false } },
    { name: "a deleted message opens as deleted, marked", pages: [[thread("t1", {}, deleted)]], id: "t1m2",
      want: { marked: 1, open: true, inView: "Deleted", missing: false } },
    { name: "a message the conversation doesn't hold says so", pages: [[thread("t1")]], id: "gone",
      want: { marked: 0, open: false, inView: null, missing: true } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      pages = c.pages;
      scrolled.length = 0;
      opening(c.id);
      const el = await conversation(subject, new AbortController().signal);
      for (let i = 0; i < 5; i++) await tick();
      assert.deepEqual(shown(el), c.want);
    });
  }
});

test("opening a message's link on a branch's changes", async (t) => {
  const outdated = { outdated: true, position: undefined, anchor: { sha: "old", path: "a.go", startLine: 9, endLine: 9 } };
  const cases = [
    { name: "a reply under its line comes into view, marked", threads: [thread("t1")], id: "t1m2", want: { marked: 1, open: true, inView: "About t1m2.", folded: false } },
    { name: "a reply in a resolved thread opens it", threads: [thread("t1", resolved)], id: "t1m2", want: { marked: 1, open: true, inView: "About t1m2.", folded: false } },
    { name: "a reply in an outdated thread opens it at the top of its file", threads: [thread("t1", outdated)], id: "t1m2",
      want: { marked: 1, open: true, inView: "About t1m2.", folded: false } },
    { name: "a reply in a file Not viewed hides unfolds the file", threads: [thread("t1")], viewed: { "a.go": { object: "a1" } }, id: "t1m2",
      want: { marked: 1, open: true, inView: "About t1m2.", folded: false } },
    { name: "a deleted message comes into view as deleted, marked", threads: [thread("t1", {}, deleted)], id: "t1m2",
      want: { marked: 1, open: true, inView: "Deleted", folded: false } },
    { name: "a message no thread on the lines holds leaves the diff where it was", threads: [thread("t1")], viewed: { "a.go": { object: "a1" } }, id: "gone",
      want: { marked: 0, open: false, inView: null, folded: true } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      pages = [c.threads];
      viewed = c.viewed || {};
      stored.set("cobranch.diff.shown", "not-viewed");
      scrolled.length = 0;
      opening(c.id);
      const [parts] = await diffView(branch + "/diff", at, null, subject, branch + "/viewed", null, null);
      assert.deepEqual({ hiding: find(parts, hasClass("diff-cards")).classList.contains("diff-hide-viewed"), viewed: find(parts, hasClass("diff-card")).classList.contains("diff-card-viewed") },
        { hiding: true, viewed: !!c.viewed }, "before the page shows");
      for (let i = 0; i < 3; i++) await tick();
      const { marked, open, inView } = shown(parts);
      assert.deepEqual({ marked, open, inView, folded: find(parts, hasClass("diff-card")).classList.contains("diff-card-viewed") }, c.want);
    });
  }
});

test("the file a message's link showed stays shown in another layout", async (t) => {
  const cases = [
    { name: "a file Not viewed hides", shown: "not-viewed", viewed: { "a.go": { object: "a1" } } },
    { name: "a file With comments leaves out", shown: "with-comments", viewed: {} },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      pages = [[thread("t1", resolved)]];
      viewed = c.viewed;
      stored.set("cobranch.diff.shown", c.shown);
      opening("t1m2");
      const [parts] = await diffView(branch + "/diff", at, null, subject, branch + "/viewed", null, null);
      for (let i = 0; i < 3; i++) await tick();
      for (const label of ["Split", "Unified"]) {
        find(parts, (b) => b.tagName === "button" && textOf(b) === label).click();
        const card = find(parts, hasClass("diff-card"));
        assert.deepEqual({ linked: card.classList.contains("diff-card-linked"), viewed: card.classList.contains("diff-card-viewed") }, { linked: true, viewed: false }, label);
      }
    });
  }
});

// linkShown is what the messages marked say, and whether the pane says the message a link names isn't there.
const linkShown = (el) => ({ marked: all(el, hasClass("chat-message-linked")).map((m) => textOf(find(m, (p) => p.tagName === "p"))),
  missing: !!find(el, (b) => hasClass("banner-info")(b) && !b.hidden) });

test("a link the address names after the pane drew moves the mark", async (t) => {
  const cases = [
    { name: "another message's link marks it, and only it", from: "#message-t1m1", to: "#message-t1m2", want: { marked: ["About t1m2."], missing: false } },
    { name: "a thread's link marks no message", from: "#message-t1m1", to: "#thread-t1", want: { marked: [], missing: false } },
    { name: "a message's link marks it in a conversation drawn without one", from: "", to: "#message-t1m2", want: { marked: ["About t1m2."], missing: false } },
    { name: "a message's link after one the conversation doesn't hold hides the banner", from: "#message-gone", to: "#message-t1m2",
      want: { marked: ["About t1m2."], missing: false } },
    { name: "an address without a link marks nothing", from: "#message-t1m1", to: "", want: { marked: [], missing: false } },
    { name: "an address without a link hides the banner", from: "#message-gone", to: "", want: { marked: [], missing: false } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      pages = [[thread("t1")]];
      addressing(c.from);
      const el = await conversation(subject, new AbortController().signal);
      for (let i = 0; i < 5; i++) await tick();
      addressing(c.to);
      await el.reveal();
      assert.deepEqual(linkShown(el), c.want);
    });
  }
});

test("the pane forgets the message a link named once the page's address names none", async (t) => {
  const cases = [
    { name: "the message marked", from: "#message-t1m1", want: { marked: [], missing: false } },
    { name: "the banner a message the conversation doesn't hold showed", from: "#message-gone", want: { marked: [], missing: false } },
  ];
  setOpen(true);
  for (const c of cases) {
    await t.test(c.name, async () => {
      pages = [[thread("t1")]];
      // Each case's own conversation, which the pane draws anew.
      const page = { ...subject, key: subject.key + c.from };
      addressing(c.from);
      converse(page);
      for (let i = 0; i < 8; i++) await tick();
      addressing("");
      converse(page);
      for (let i = 0; i < 3; i++) await tick();
      assert.deepEqual(linkShown(paneElement()), c.want);
    });
  }
});

test("opening a message's link on a Markdown file's lines", async (t) => {
  const anchor = { sha: "h1", path: "a.md", startLine: 1, endLine: 1 };
  const cases = [
    { name: "a viewer who reads Preview sees the lines, and keeps Preview", view: "preview", want: { inView: "About t1m2.", source: true, kept: "preview" } },
    { name: "a viewer who reads Source sees the lines", view: "source", want: { inView: "About t1m2.", source: true, kept: "source" } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      files = [{ path: "a.md", status: "modified", additions: 1, deletions: 1, object: "m1", hunks: [hunk] }];
      pages = [[thread("t1", { anchor, position: { side: "head", ...anchor } })]];
      viewed = {};
      stored.set("cobranch.diff.markdown", c.view);
      scrolled.length = 0;
      opening("t1m2");
      const [parts] = await diffView(branch + "/diff", at, null, subject, branch + "/viewed", null, null);
      for (let i = 0; i < 3; i++) await tick();
      assert.deepEqual({ inView: shown(parts).inView, source: !find(parts, hasClass("diff-source")).hidden, kept: stored.get("cobranch.diff.markdown") }, c.want);
    });
  }
  files = codeFiles;
});

test("a link to a branch only archived opens it, on the tab and at the message it names", async (t) => {
  const ctx = { path: "/orgs/acme/repos/web", root: "/acme/web/branches", at: { archived: (id, tab) => "/acme/web/archived/" + id + (tab ? "?tab=" + tab : "") } };
  const archived = [{ id: "a1", name: "x" }];
  const cases = [
    { name: "a message's link on Files changed", search: "?tab=changes", hash: "#message-t1m2", archived, want: ["/acme/web/archived/a1?tab=changes#message-t1m2"] },
    { name: "a message's link on the overview", search: "", hash: "#message-t1m2", archived, want: ["/acme/web/archived/a1#message-t1m2"] },
    { name: "a tab's link without a message", search: "?tab=jobs", hash: "", archived, want: ["/acme/web/archived/a1?tab=jobs"] },
    { name: "a name no branch has had stays", search: "", hash: "#message-t1m2", archived: [], want: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      archivedBranches = c.archived;
      moved.length = 0;
      Object.assign(globalThis.location, { search: c.search, hash: c.hash });
      await noLiveBranch(ctx, "x");
      assert.deepEqual(moved, c.want);
    });
  }
  Object.assign(globalThis.location, { search: "", hash: "" });
});

test("Copy link copies the link the API answers", async (t) => {
  const cases = [
    { name: "a link to the Console", url: "https://cobranch.test/acme/web/branches/x#message-t1m1", want: ["https://cobranch.test/acme/web/branches/x#message-t1m1"] },
    { name: "a path, from an installation that names no Console URL", url: "/acme/web/branches/x#message-t1m1", want: ["http://console.test/acme/web/branches/x#message-t1m1"] },
    { name: "no link, from an API that answers none", url: undefined, want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      pages = [[{ ...thread("t1"), messages: [message("t1m1", { url: c.url })] }]];
      copied.length = 0;
      Object.assign(globalThis.location, { hash: "", href: "http://console.test/acme/web/branches/x" });
      const el = await conversation(subject, new AbortController().signal);
      const button = find(el, (b) => b.tagName === "button" && b.getAttribute("aria-label") === "Copy link");
      if (button) button.click();
      await tick();
      assert.deepEqual(button ? copied : null, c.want);
    });
  }
});

test("a link in a message keeps its title", async (t) => {
  // The parser answers one link, the only element these messages hold.
  const parsed = (attributes) => ({ nodeType: 1, tagName: "A", childNodes: [], classList: { contains: () => false },
    hasAttribute: (k) => k in attributes, getAttribute: (k) => attributes[k] ?? null });
  const cases = [
    { name: "a branch's number, titled with its name", attributes: { href: "http://console.test/acme/web/412", title: "fix-login" }, want: "fix-login" },
    { name: "another site's page", attributes: { href: "https://example.org/", title: "An example" }, want: "An example" },
    { name: "no title", attributes: { href: "http://console.test/acme/web/412" }, want: "" },
    { name: "an address nobody may follow", attributes: { href: "javascript:void 0", title: "Click" }, want: "" },
  ];
  globalThis.Node = { TEXT_NODE: 3, ELEMENT_NODE: 1 };
  Object.assign(globalThis.location, { href: "http://console.test/acme/web/branches/x", origin: "http://console.test" });
  for (const c of cases) {
    await t.test(c.name, () => {
      globalThis.DOMParser = class { parseFromString() { return { body: { childNodes: [parsed(c.attributes)] } }; } };
      const [link] = messageBody("");
      assert.equal(link.title, c.want);
    });
  }
});
