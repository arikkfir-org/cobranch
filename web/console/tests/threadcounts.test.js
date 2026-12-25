// Tests of a branch's threads on the lines of its diff (lib/diffthreads.js, lib/diff.js threadsBadge, lib/chat.js
// threadBoard): each file that holds threads counts them open / resolved on its Files row and on its card's header;
// a thread shows under the line its position names, where its lines are now, folded once resolved, or folded at the
// top of its file when the diff shows its line nowhere, as outdated once it has no position; and what the chat's updates bring shows without a reload.
// A reviewer drafts a reply to a thread (lib/drafts.js), which shows under it, counts with the review's drafts and goes
// with the review (lib/reviews.js). Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/diff.js, lib/chat.js and the helpers they call use to draw a diff's threads.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, disabled: false, checked: false, title: "", textContent: "", innerHTML: "", value: "",
      children: [], parent: null, attributes: new Map(), style: { setProperty() {} }, isConnected: true });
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
  dispatch(type) { for (const [t, fn] of this.listeners) if (t === type) fn({ currentTarget: this, target: this, stopPropagation() {}, preventDefault() {} }); }
  // take makes children this element's, each leaving the element that held it, as the DOM moves a node.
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
  querySelector(tag) { return find(this, (el) => el !== this && el.tagName === tag); }
  focus() {}
  getBoundingClientRect() { return { top: 0 }; }
  requestSubmit() { this.dispatch("submit"); }
  get scrollHeight() { return 0; }
}

// find answers the first element under el, depth first, for which match is true; all answers every one.
function all(el, match, out = []) {
  if (!el || typeof el !== "object") return out;
  if (match(el)) out.push(el);
  for (const c of [el.children || []].flat(Infinity)) all(c, match, out);
  return out;
}
const find = (el, match) => all(el, match)[0] || null;
const hasClass = (name) => (el) => typeof el.className === "string" && el.className.split(" ").includes(name);
const isBadge = hasClass("badge-threads");
// textOf is the text el and what it holds show, hidden parts left out.
const textOf = (el) => typeof el !== "object" || !el ? String(el ?? "") : el.hidden ? "" : [el.children].flat(Infinity).map(textOf).join("") + (el.children.length ? "" : el.textContent);
const button = (el, label) => find(el, (b) => b.tagName === "button" && textOf(b) === label);
// shown is what a badge shows: its count, its tone, or "none" while it is hidden.
const shown = (badge) => badge.hidden ? "none" : badge.children[1].children[0] + " " + badge.className.split(" ")[1];

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createTextNode: (text) => text, addEventListener() {}, documentElement: {} };
globalThis.getComputedStyle = () => ({ getPropertyValue: () => "", colorScheme: "light", display: "block" });
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
const stored = new Map(); // what the tab's session keeps
globalThis.sessionStorage = { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, v), removeItem: (k) => stored.delete(k) };
globalThis.location = { href: "http://console.test/", hash: "" };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and a diff asks every five whether it still shows. This test
// shows no pages, and the timers would keep it running.
globalThis.setInterval = () => 0;
const tick = () => new Promise((r) => setTimeout(r, 0));
// A composer marks code in its text (lib/codemarks.js), which reads a textarea's own value.
globalThis.HTMLTextAreaElement = class { get value() { return this.text || ""; } set value(v) { this.text = v; } setRangeText() {} };
globalThis.requestAnimationFrame = () => 0;

const hunk = { oldStart: 1, oldLines: 1, newStart: 1, newLines: 1, lines: [{ kind: "context", text: "x", oldLine: 1, newLine: 1 }] };
const files = [
  { path: "a.go", status: "modified", additions: 1, deletions: 1, object: "a1", hunks: [hunk] },
  { path: "b.go", status: "modified", additions: 1, deletions: 1, object: "b1", hunks: [hunk] },
  { path: "c.go", oldPath: "old/c.go", status: "renamed", additions: 0, deletions: 0, object: "c1", hunks: [hunk] },
  { path: "d.go", status: "modified", additions: 1, deletions: 1, object: "d1", hunks: [hunk] },
];
const ada = { id: "p1", displayName: "Ada", username: "ada" };
const message = (id, body, extra = {}) => ({ id, version: 1, body, author: ada, createdAt: "2026-12-18T09:00:00Z", ...extra });
// sideOf is the side of the diff each of its commits is; a thread on another commit has no position unless it names one.
const sideOf = { h1: "head", b0: "base" };
// thread is a thread on line 1 of path at commit sha, whose lines are still there when sha is one of the diff's commits.
const thread = (id, sha, path, extra = {}) => {
  const anchor = extra.anchor || { sha, path, startLine: 1, endLine: 1 };
  return { id, version: 1, createdAt: "2026-12-18T09:00:00Z", anchor, ...(sideOf[sha] ? { position: { side: sideOf[sha], ...anchor } } : {}),
    messages: [message(id + "m1", "Why " + id + "?")], ...extra };
};
// movedTo is where the lines of a thread on another commit are now: line 1 of path at the diff's head.
const movedTo = (path) => ({ outdated: true, position: { side: "head", sha: "h1", path, startLine: 1, endLine: 1 } });
const resolved = { resolvedAt: "2026-12-18T10:00:00Z" };
let threads = [];
let shownFiles = files; // the files the diff answers
let update = null; // answers the chat's updates the diff waits for
const posted = [];
const submitted = []; // the reviews submitted
const answer = (body) => Promise.resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => body });
globalThis.fetch = (url, options = {}) => {
  const path = new URL(url, "http://console.test").pathname;
  if (options.method === "PATCH") {
    const id = path.split("/").pop();
    const body = JSON.parse(options.body);
    // The API refuses a change that names another version of the thread than it holds.
    if (options.headers["If-Match"] !== `"${threads.find((t) => t.id === id).version}"`) return Promise.resolve({ status: 412, ok: false, headers: { get: () => null }, json: async () => ({ detail: "The thread changed." }) });
    return answer({ ...threads.find((t) => t.id === id), messages: undefined, resolvedAt: body.resolved ? "2026-12-18T12:00:00Z" : null, version: threads.find((t) => t.id === id).version + 1 });
  }
  if (options.method === "POST" && path.endsWith("/reviews")) {
    submitted.push(JSON.parse(options.body));
    return answer({ id: "r1", state: "approved" });
  }
  if (options.method === "POST") {
    posted.push(path);
    threads.find((t) => t.id === path.split("/").at(-2)).version++; // a reply changes its thread's version
    return answer(message("new", JSON.parse(options.body).body));
  }
  if (path.includes("/chat/threads/")) return answer({ ...threads.find((t) => t.id === path.split("/").pop()), messages: undefined });
  if (path.endsWith("/chat")) return answer({ threads, updatesCursor: "c1" });
  if (path.endsWith("/chat/updates")) return new Promise((resolve) => { update = (u) => resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => ({ updates: [u], updatesCursor: "c2" }) }); });
  if (path.endsWith("/diff")) return answer({ base: "b0", head: "h1", additions: 3, deletions: 3, filesLeftOut: 0, files: shownFiles });
  return new Promise(() => {});
};
const { diffView } = await import("../public/assets/lib/diff.js");
const { lineThreads } = await import("../public/assets/lib/diffthreads.js");
const { draftedNote, draftsOf } = await import("../public/assets/lib/drafts.js");
const { commitReviews } = await import("../public/assets/lib/reviews.js");

const branch = "/orgs/acme/repos/web/branches/x";
const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
// drawn is the branch's diff with its threads: its Files rows, its files' cards, the switcher of the files shown, and the
// note that says why none shows.
async function drawn() {
  const [parts] = await diffView(branch + "/diff", at, null, { chat: branch + "/chat", post: true, moderate: true }, null, null, null);
  const [list, , cards] = parts.children.find((el) => el.className === "diff-body").children;
  return { rows: list.children[1].children, cards: cards.children, list, body: cards, switcher: find(parts, hasClass("diff-shown")), layout: find(parts, hasClass("diff-layout")), note: find(parts, hasClass("diff-left-out")) };
}
// placed is where a card shows its threads: those at its top and those under its lines, each folded or open.
const placed = (card) => {
  const state = (el) => el.getAttribute("data-thread") + (find(el, hasClass("app-thread-messages")).hidden ? " folded" : " open");
  const top = find(card, hasClass("diff-threads"));
  return { top: all(top, hasClass("diff-thread")).map(state), lines: all(card, hasClass("diff-thread")).filter((el) => el.parent !== top).map(state) };
};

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
    { name: "an open thread on a commit the branch moved on from counts too", threads: [thread("t1", "old", "d.go", { outdated: true })],
      want: ["none", "none", "none", "1 / 0 tone-warning"] },
    { name: "a thread whose lines moved to a renamed file counts there", threads: [thread("t1", "old", "gone/c.go", movedTo("c.go"))],
      want: ["none", "none", "1 / 0 tone-warning", "none"] },
    { name: "a thread on no line counts nowhere", threads: [{ id: "t1", version: 1, messages: [] }], want: ["none", "none", "none", "none"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = c.threads;
      const { rows, cards } = await drawn();
      assert.deepEqual(rows.map((row) => shown(find(row, isBadge))), c.want, "Files rows");
      assert.deepEqual(cards.map((card) => shown(find(card.children[0], isBadge))), c.want, "file headers");
    });
  }
});

test("With comments", async (t) => {
  // withComments is a diff that shows only files with unresolved comments, and what a test reads of it: the files whose
  // cards and rows show, as the stylesheet has it, and the note while none does.
  const withComments = async () => {
    const page = await drawn();
    page.switcher.children.find((b) => b.children[0] === "With comments").dispatch("click");
    return { page, shows: () => {
      assert.ok(hasClass("diff-only-commented")(page.body) && hasClass("diff-only-commented")(page.list));
      const paths = files.filter((f, i) => hasClass("diff-card-commented")(page.cards[i])).map((f) => f.path);
      assert.deepEqual(files.filter((f, i) => hasClass("diff-files-row-commented")(page.rows[i])).map((f) => f.path), paths, "Files rows");
      assert.equal(page.list.hidden, !paths.length);
      return paths.length ? paths : textOf(page.note);
    } };
  };
  const none = "No file has unresolved comments. Choose All to see every file.";
  const cases = [
    { name: "a file with an unresolved comment shows", threads: [thread("t1", "h1", "a.go")], want: ["a.go"] },
    { name: "a file whose comments are all resolved doesn't", threads: [thread("t1", "h1", "a.go", resolved), thread("t2", "h1", "b.go")], want: ["b.go"] },
    { name: "one unresolved among resolved is enough", threads: [thread("t1", "h1", "a.go", resolved), thread("t2", "h1", "a.go")], want: ["a.go"] },
    { name: "a renamed file shows for a comment on its old path", threads: [thread("t1", "b0", "old/c.go")], want: ["c.go"] },
    { name: "an outdated comment that is unresolved counts", threads: [thread("t1", "old", "d.go", { outdated: true })], want: ["d.go"] },
    { name: "without unresolved comments, a note says why no file shows", threads: [thread("t1", "h1", "a.go", resolved)], want: none },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = c.threads;
      assert.deepEqual((await withComments()).shows(), c.want);
    });
  }
  await t.test("a file leaves as its last comment is resolved", async () => {
    threads = [thread("t1", "h1", "a.go"), thread("t2", "h1", "b.go")];
    const { page, shows } = await withComments();
    assert.deepEqual(shows(), ["a.go", "b.go"]);
    button(page.cards[0], "Resolve").dispatch("click");
    await tick();
    assert.deepEqual(shows(), ["b.go"]);
  });
  await t.test("the choice stays as the layout changes", async () => {
    threads = [thread("t1", "h1", "b.go")];
    const { page, shows } = await withComments();
    page.layout.children[1].dispatch("click");
    assert.deepEqual(shows(), ["b.go"]);
  });
});

test("placing a file's threads", async (t) => {
  const cases = [
    { name: "an open thread shows open under its line", threads: [thread("t1", "h1", "a.go")], want: { top: [], lines: ["t1 open"] } },
    { name: "a resolved thread shows folded under its line", threads: [thread("t1", "h1", "a.go", resolved)], want: { top: [], lines: ["t1 folded"] } },
    { name: "threads on one line show oldest first", threads: [thread("t2", "h1", "a.go", { createdAt: "2026-12-18T11:00:00Z" }), thread("t1", "h1", "a.go")],
      want: { top: [], lines: ["t1 open", "t2 open"] } },
    { name: "a thread whose lines the branch no longer shows is folded at the top of its file", threads: [thread("t1", "old", "a.go", { outdated: true })],
      want: { top: ["t1 folded"], lines: [] } },
    { name: "a thread on an earlier commit shows under the line its lines are on now",
      threads: [thread("t1", "old", "a.go", { anchor: { sha: "old", path: "a.go", startLine: 9, endLine: 9 }, ...movedTo("a.go") })], want: { top: [], lines: ["t1 open"] } },
    { name: "a resolved thread on an earlier commit shows folded under the line its lines are on now",
      threads: [thread("t1", "old", "a.go", { ...resolved, ...movedTo("a.go") })], want: { top: [], lines: ["t1 folded"] } },
    { name: "a thread whose lines were rewritten since shows folded under the lines that took their place",
      threads: [thread("t1", "old", "a.go", { outdated: true, position: { side: "head", sha: "h1", path: "a.go", startLine: 1, endLine: 1, changed: true } })],
      want: { top: [], lines: ["t1 folded"] } },
    { name: "a thread on a file renamed since shows under its line in the file's card", card: 2,
      threads: [thread("t1", "old", "gone/c.go", movedTo("c.go"))], want: { top: [], lines: ["t1 open"] } },
    { name: "a thread on a line the branch removes shows under it at the diff's base",
      threads: [thread("t1", "old", "a.go", { outdated: true, position: { side: "base", sha: "b0", path: "a.go", startLine: 1, endLine: 1 } })],
      want: { top: [], lines: ["t1 open"] }, files: [{ ...files[0], hunks: [{ ...hunk, newLines: 0, lines: [{ kind: "removed", text: "x", oldLine: 1 }] }] }] },
    { name: "a thread on a line outside the change shows folded at the top of its file",
      threads: [thread("t1", "h1", "a.go", { anchor: { sha: "h1", path: "a.go", startLine: 40, endLine: 40 } })], want: { top: ["t1 folded"], lines: [] } },
    { name: "a thread of another file shows nowhere in this one", threads: [thread("t1", "h1", "b.go")], want: { top: [], lines: [] } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = c.threads;
      shownFiles = c.files || files;
      const { cards } = await drawn();
      shownFiles = files;
      assert.deepEqual(placed(cards[c.card || 0]), c.want);
    });
  }
});

test("a thread away from its lines says where they are", async (t) => {
  const cases = [
    { name: "outdated, with the line and commit it names, once the branch shows them no longer",
      thread: thread("t1", "0123456789abcdef", "a.go", { anchor: { sha: "0123456789abcdef", path: "a.go", startLine: 66, endLine: 66 }, outdated: true }),
      want: /^Outdated · Line 66 at 0123456 · 1 message · / },
    { name: "the lines they are on now, outside the change",
      thread: thread("t1", "old", "a.go", { outdated: true, position: { side: "head", sha: "h1", path: "a.go", startLine: 40, endLine: 42 } }),
      want: /^Lines 40–42 · 1 message · / },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = [c.thread];
      const { cards } = await drawn();
      assert.deepEqual(placed(cards[0]), { top: ["t1 folded"], lines: [] });
      assert.match(textOf(find(cards[0], hasClass("app-thread-folded"))), c.want);
    });
  }
});

test("a thread under the lines that took its own's place says where it was written", async () => {
  threads = [thread("t1", "0123456789abcdef", "a.go", { anchor: { sha: "0123456789abcdef", path: "a.go", startLine: 170, endLine: 172 }, outdated: true,
    position: { side: "head", sha: "h1", path: "a.go", startLine: 1, endLine: 1, changed: true } })];
  const { cards } = await drawn();
  assert.deepEqual(placed(cards[0]), { top: [], lines: ["t1 folded"] });
  assert.match(textOf(find(cards[0], hasClass("app-thread-folded"))), /^Outdated · written on lines 170–172 at 0123456 · 1 message · /);
});

test("a folded thread says how it starts, and opens", async () => {
  threads = [thread("t1", "h1", "a.go", { ...resolved, messages: [message("m1", "Why not a map?\nIt reads better."), message("m2", "Done.")] })];
  const { cards } = await drawn();
  const row = find(cards[0], hasClass("app-thread-resolved"));
  assert.match(textOf(row), /^Resolved · .* · 2 messages · Ada: Why not a map\?Show$/);
  button(row, "Show").dispatch("click");
  assert.deepEqual(placed(cards[0]), { top: [], lines: ["t1 open"] });
  assert.equal(all(cards[0], hasClass("chat-message")).length, 2);
});

test("following the chat's updates", async (t) => {
  const t1 = thread("t1", "h1", "a.go");
  const cases = [
    { name: "a reply shows under its thread", update: { kind: "message.posted", thread: { ...t1, messages: undefined, version: 2 }, message: message("m2", "Because.") },
      want: { top: [], lines: ["t1 open"] }, messages: ["Why t1?", "Because."], tally: { open: 1, resolved: 0 } },
    { name: "an edited message shows as it is now", update: { kind: "message.edited", thread: { ...t1, messages: undefined, version: 2 }, message: message("t1m1", "Is t1 right?", { version: 2 }) },
      want: { top: [], lines: ["t1 open"] }, messages: ["Is t1 right?"], tally: { open: 1, resolved: 0 } },
    { name: "a deleted message says so", update: { kind: "message.deleted", thread: { ...t1, messages: undefined, version: 2 }, message: message("t1m1", "", { version: 2, deletedAt: "2026-12-18T11:00:00Z" }) },
      want: { top: [], lines: ["t1 open"] }, messages: ["Deleted, "], tally: { open: 1, resolved: 0 } },
    { name: "a thread resolved elsewhere folds", update: { kind: "thread.resolved", thread: { ...t1, messages: undefined, ...resolved, version: 2 } },
      want: { top: [], lines: ["t1 folded"] }, messages: ["Why t1?"], tally: { open: 0, resolved: 1 } },
    { name: "a thread started on a line shows under it, after those there",
      update: { kind: "thread.started", thread: { ...thread("t2", "h1", "a.go"), messages: undefined }, message: message("t2m1", "And this?") },
      want: { top: [], lines: ["t1 open", "t2 open"] }, messages: ["Why t1?", "And this?"], tally: { open: 2, resolved: 0 } },
    { name: "a thread started on a line the diff doesn't show joins the top of its file",
      update: { kind: "thread.started", thread: { ...thread("t2", "old", "a.go"), messages: undefined, outdated: true }, message: message("t2m1", "Earlier.") },
      want: { top: ["t2 folded"], lines: ["t1 open"] }, messages: ["Earlier.", "Why t1?"], tally: { open: 2, resolved: 0 } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      threads = [t1];
      const { cards } = await drawn();
      await tick();
      update(c.update);
      await tick();
      assert.deepEqual(placed(cards[0]), c.want);
      assert.deepEqual(all(cards[0], hasClass("chat-message")).map((m) => textOf(find(m, (el) => el.tagName === "p")).replace(/^Deleted, .*/, "Deleted, ")), c.messages);
      assert.equal(shown(find(cards[0].children[0], isBadge)), c.tally.open + " / " + c.tally.resolved + (c.tally.open ? " tone-warning" : " tone-neutral"));
    });
  }
});

test("a reopened thread opens again", async () => {
  threads = [thread("t1", "h1", "a.go", resolved)];
  const { cards } = await drawn();
  await tick();
  update({ kind: "thread.reopened", thread: { ...threads[0], messages: undefined, resolvedAt: null, version: 2 } });
  await tick();
  assert.deepEqual(placed(cards[0]), { top: [], lines: ["t1 open"] });
});

test("replying and resolving under the line", async () => {
  threads = [thread("t1", "h1", "a.go")];
  const tallied = await lineThreads({ chat: branch + "/chat", post: true, moderate: true });
  let calls = 0;
  // A part drawn again replaces its listener: the first one here is never called.
  tallied.listen("files\na.go", () => { throw new Error("a replaced listener ran"); });
  tallied.listen("files\na.go", () => calls++);
  const [view] = tallied.under(threads[0].position, new Element("div"));
  button(view, "Reply").dispatch("click");
  const form = find(view, (el) => el.tagName === "form");
  form.querySelector("textarea").value = "Because.";
  form.dispatch("submit");
  await tick();
  assert.deepEqual(posted, ["/v1" + branch + "/chat/threads/t1/messages"]);
  assert.equal(all(view, hasClass("chat-message")).length, 2);
  button(view, "Resolve").dispatch("click");
  await tick();
  assert.deepEqual(tallied.tally(["a.go"]), { open: 0, resolved: 1 });
  assert.ok(find(view, hasClass("app-thread-messages")).hidden);
  assert.equal(calls, 2); // the thread read again after the reply, then resolved
});

// drafting is a review's drafts on a branch's head, h1, of its own.
let heads = 0;
const drafting = () => draftsOf("/orgs/acme/repos/web", "x", "h" + ++heads);
// drafts is what a thread view shows of the replies drafted to its thread, each a draft's text, or "editing".
const drafts = (view) => {
  const held = find(view, hasClass("diff-thread-drafts"));
  return !held || held.hidden ? [] : held.children.map((card) => find(card, hasClass("draft-comment-text")) ? textOf(find(card, hasClass("draft-comment-text"))) : "editing");
};

test("drafting a reply to a thread, for the review", async () => {
  threads = [thread("t1", "h1", "a.go")];
  posted.length = 0;
  const d = drafting();
  const tallied = await lineThreads({ chat: branch + "/chat", post: true, moderate: true }, d);
  const [view] = tallied.under(threads[0].position, new Element("div"));
  button(view, "Reply").dispatch("click");
  find(view, (el) => el.tagName === "form").querySelector("textarea").value = "Fixed in h1.";
  button(view, "Add to review").dispatch("click");
  assert.deepEqual(posted, [], "a drafted reply waits for the review");
  assert.equal(find(view, (el) => el.tagName === "form"), null, "the reply box closes");
  assert.deepEqual(d.replies, [{ threadID: "t1", body: "Fixed in h1." }]);
  assert.deepEqual(drafts(view), ["Fixed in h1."]);
  assert.equal(tallied.draftsAt("h1", "a.go"), 1);
  assert.equal(draftedNote(d), "With 1 reply on the changes.");
  assert.deepEqual(JSON.parse(stored.get("cobranch.review-drafts\n/orgs/acme/repos/web\nx\nh" + heads)), { comments: [], replies: d.replies });

  // It stays in sight as its thread folds.
  button(view, "Resolve").dispatch("click");
  await tick();
  assert.ok(find(view, hasClass("app-thread-messages")).hidden);
  assert.deepEqual(drafts(view), ["Fixed in h1."]);
});

test("editing and removing a drafted reply", async () => {
  threads = [thread("t1", "h1", "a.go")];
  const d = drafting();
  d.replies.push({ threadID: "t1", body: "First." }, { threadID: "t9", body: "Another thread's." });
  const tallied = await lineThreads({ chat: branch + "/chat", post: true, moderate: true }, d);
  const [view] = tallied.under(threads[0].position, new Element("div"));
  assert.deepEqual(drafts(view), ["First."], "the drafts the tab kept show under their threads");
  button(view, "Edit").dispatch("click");
  assert.deepEqual(drafts(view), ["editing"]);
  const form = find(view, (el) => el.tagName === "form");
  assert.equal(form.querySelector("textarea").value, "First.");
  form.querySelector("textarea").value = "Second.";
  form.dispatch("submit");
  assert.deepEqual(drafts(view), ["Second."]);
  assert.deepEqual(d.replies[0], { threadID: "t1", body: "Second." });
  button(view, "Remove").dispatch("click");
  assert.deepEqual(drafts(view), []);
  assert.deepEqual(d.replies, [{ threadID: "t9", body: "Another thread's." }]);
  assert.equal(tallied.draftsAt("h1", "a.go"), 0);
});

test("a reply box offers Add to review only while drafting a review", async () => {
  threads = [thread("t1", "h1", "a.go")];
  const tallied = await lineThreads({ chat: branch + "/chat", post: true, moderate: true });
  const [view] = tallied.under(threads[0].position, new Element("div"));
  button(view, "Reply").dispatch("click");
  assert.equal(button(view, "Add to review"), null);
  assert.ok(button(view, "Reply"));
});

test("counting what a review sends", async (t) => {
  const comment = { anchor: { sha: "h1", path: "a.go", startLine: 1, endLine: 1 }, body: "Rename" };
  const reply = { threadID: "t1", body: "Done" };
  const cases = [
    { name: "nothing drafted", comments: [], replies: [], want: "" },
    { name: "comments alone", comments: [comment, comment], replies: [], want: "With 2 comments on the changes." },
    { name: "replies alone", comments: [], replies: [reply, reply], want: "With 2 replies on the changes." },
    { name: "both", comments: [comment], replies: [reply], want: "With 1 comment and 1 reply on the changes." },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(draftedNote({ comments: c.comments, replies: c.replies }), c.want));
});

test("a tab of an older Console kept the comments alone", () => {
  const key = "cobranch.review-drafts\n/orgs/acme/repos/web\nx\nolder";
  const comment = { anchor: { sha: "h1", path: "a.go", startLine: 1, endLine: 1 }, body: "Rename" };
  stored.set(key, JSON.stringify([comment]));
  const d = draftsOf("/orgs/acme/repos/web", "x", "older");
  assert.deepEqual([d.comments, d.replies], [[comment], []]);
});

test("submitting a review sends its drafted replies with its comments", async () => {
  const d = drafting();
  const comment = { anchor: { sha: "h1", path: "a.go", startLine: 1, endLine: 1 }, body: "Rename" };
  d.comments.push(comment);
  d.replies.push({ threadID: "t1", body: "Fixed." }, { threadID: "t2", body: "Agreed." });
  const card = commitReviews("/orgs/acme/repos/web", { sha: "h1", reviews: [] }, () => true, () => {}, d);
  const form = find(card, hasClass("review-form"));
  assert.equal(textOf(find(form, hasClass("field-help"))), "With 1 comment and 2 replies on the changes.");
  globalThis.FormData = class { get() { return "approved"; } };
  submitted.length = 0;
  form.dispatch("submit");
  await tick();
  assert.deepEqual(submitted, [{ state: "approved", body: "", branch: "x", comments: [comment], replies: [{ threadID: "t1", body: "Fixed." }, { threadID: "t2", body: "Agreed." }] }]);
  assert.deepEqual([d.comments, d.replies], [[], []], "a review sent takes its drafts with it");
  assert.equal(stored.has("cobranch.review-drafts\n/orgs/acme/repos/web\nx\nh" + heads), false);
});
