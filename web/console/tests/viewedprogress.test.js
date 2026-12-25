// Tests of how far a branch's viewer has read its diff (lib/diff.js): Viewed X / Y counts the files they marked Viewed
// at the content the diff shows, its meter fills to the same share in the stats row, which stays pinned, and Not viewed hides those files, their cards and their rows in Files, keeps the
// choice in this browser, and says why nothing shows once every file is hidden. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/diff.js and the helpers it calls use to draw a branch's diff, with the
// classes it holds kept, so a test can tell what Not viewed hides.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, disabled: false, checked: false, title: "", innerHTML: "", children: [],
      attributes: new Map(), style: { setProperty() {} }, clientTop: 0 });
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
  // dispatch runs what the element does on an event of type, as its viewer's click or change.
  dispatch(type) { for (const [t, fn] of this.listeners) if (t === type) fn(); }
  append(...children) { this.children.push(...children); }
  prepend(...children) { this.children.unshift(...children); }
  replaceChildren(...children) { this.children = children; }
  getBoundingClientRect() { return { top: 0 }; }
  get textContent() { return this.children.map((c) => typeof c === "string" ? c : c.textContent).join(""); }
}

// What this browser keeps, by key.
const stored = new Map();
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {}, documentElement: {} };
globalThis.getComputedStyle = () => ({ getPropertyValue: () => "", colorScheme: "light" });
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, String(v)) };
globalThis.location = { href: "http://console.test/", hash: "" };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

// The diff, the branch's chat and the viewer's marks, as the fake REST API answers them. A PATCH of the marks changes
// them as the API does.
let diff, marks;
const answer = (body) => Promise.resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => body });
globalThis.fetch = (url, options = {}) => {
  const path = new URL(url, "http://console.test").pathname.replace(/^\/v1/, "");
  if (path.endsWith("/viewed")) {
    if (options.method === "PATCH") {
      for (const [p, mark] of Object.entries(JSON.parse(options.body).files)) {
        if (mark) marks[p] = mark; else delete marks[p];
      }
    }
    return answer({ files: { ...marks } });
  }
  if (path.endsWith("/chat")) return answer({ threads: [] });
  if (path.endsWith("/diff")) return answer(diff);
  return new Promise(() => {});
};
const { diffView } = await import("../public/assets/lib/diff.js");

// file is a file the branch adds at path, its content the object object.
const file = (path, object) => ({ path, status: "added", additions: 1, deletions: 0, object,
  hunks: [{ oldStart: 0, oldLines: 0, newStart: 1, newLines: 1, lines: [{ kind: "added", text: "x", newLine: 1 }] }] });

// settle lets the promises already settled run what waits on them, such as a mark the API took.
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0)); };

// draw draws a branch's diff of files, its viewer's marks kept, by path, in kept; without kept, the viewer isn't signed
// in and has none. It answers what a test reads of the page.
async function draw(files, kept) {
  diff = { base: "b0", head: "h1", additions: files.length, deletions: 0, filesLeftOut: 0, files };
  marks = { ...kept };
  const branch = "/orgs/acme/repos/web/branches/x";
  const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
  const [parts] = await diffView(branch + "/diff", at, null, { chat: branch + "/chat" }, kept ? branch + "/viewed" : null, null, null);
  // The Files card and the cards share a body (diff-body), which places them beside each other where there is room.
  const shown = parts.children.flatMap((c) => c.className === "diff-body" ? c.children : [c]);
  const stats = shown.find((c) => c.className.split(" ").includes("diff-stats"));
  const cards = shown.find((c) => c.className.split(" ").includes("diff-cards"));
  const list = shown.find((c) => c.className.includes("diff-files"));
  const note = shown.find((c) => c.className === "diff-left-out");
  const switcher = stats.children.find((c) => c.className === "diff-stats-controls").children.find((c) => c.className.includes("diff-shown"));
  const count = stats.children.find((c) => c.className === "diff-stats-viewed");
  const meter = stats.children.find((c) => c && c.className && c.className.includes("diff-stats-meter"));
  const rows = list.children[1].children;
  return {
    count: count ? count.textContent : null,
    // meter is how far the Viewed meter's bar fills, and pinned whether the stats row stays in view as the page scrolls.
    meter: () => meter ? meter.children[0].style.width : null,
    pinned: stats.className.split(" ").includes("diff-stats-pinned"),
    // options are the labels of the switcher of the files shown, chosen the one it has pressed, and choose presses another.
    options: switcher.children.map((b) => b.children[0]),
    chosen: () => switcher.children.filter((b) => b.getAttribute("aria-pressed") === "true").map((b) => b.children[0]).join(),
    choose: (label) => switcher.children.find((b) => b.children[0] === label).dispatch("click"),
    // hidden are the paths of the files whose cards and rows Not viewed hides, as the stylesheet does.
    hidden: () => {
      const on = cards.classList.contains("diff-hide-viewed") && list.classList.contains("diff-hide-viewed");
      return files.filter((f, i) => on && cards.children[i].classList.contains("diff-card-viewed") && rows[i].classList.contains("diff-files-row-viewed"))
        .map((f) => f.path);
    },
    listHidden: () => list.hidden,
    noteShown: () => !!note && !note.hidden,
    // view checks Viewed in the header of the i-th file's card.
    view: (i) => {
      const box = cards.children[i].children[0].children.find((c) => c.tagName === "label").children[0];
      box.checked = true;
      box.dispatch("change");
    },
    stats,
  };
}

test("Viewed X / Y", async (t) => {
  const files = [file("a.go", "a1"), file("b.go", "b1"), file("c.go", "c1")];
  const cases = [
    { name: "nothing marked", kept: {}, want: "Viewed 0 / 3", meter: "0.0%" },
    { name: "a file marked at the content it shows counts", kept: { "a.go": { object: "a1" } }, want: "Viewed 1 / 3", meter: "33.3%" },
    { name: "a file changed since its mark doesn't", kept: { "a.go": { object: "a1" }, "b.go": { object: "old" } }, want: "Viewed 1 / 3", meter: "33.3%" },
    { name: "every file marked", kept: { "a.go": { object: "a1" }, "b.go": { object: "b1" }, "c.go": { object: "c1" } }, want: "Viewed 3 / 3", meter: "100.0%" },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      stored.clear();
      const page = await draw(files, c.kept);
      assert.deepEqual({ count: page.count, meter: page.meter(), pinned: page.pinned }, { count: c.want, meter: c.meter, pinned: true });
    });
  }
  await t.test("a viewer who isn't signed in has neither the count nor Not viewed", async () => {
    stored.clear();
    const page = await draw(files, null);
    assert.deepEqual({ count: page.count, options: page.options, meter: page.meter(), pinned: page.pinned }, { count: null, options: ["All", "With comments"], meter: null, pinned: false });
  });
  await t.test("a viewer who isn't signed in sees every file where Not viewed was kept", async () => {
    stored.clear();
    stored.set("cobranch.diff.shown", "not-viewed");
    const page = await draw(files, null);
    assert.deepEqual({ chosen: page.chosen(), hidden: page.hidden() }, { chosen: "All", hidden: [] });
  });
  await t.test("the count follows each mark", async () => {
    stored.clear();
    const page = await draw(files, {});
    page.view(1);
    await settle();
    assert.deepEqual({ count: page.stats.children.find((c) => c.className === "diff-stats-viewed").textContent, meter: page.meter() }, { count: "Viewed 1 / 3", meter: "33.3%" });
  });
});

test("Not viewed", async (t) => {
  const files = [file("a.go", "a1"), file("b.go", "b1"), file("c.go", "c1")];
  const kept = { "a.go": { object: "a1" }, "b.go": { object: "old" } };
  await t.test("at first, every file shows", async () => {
    stored.clear();
    const page = await draw(files, kept);
    assert.deepEqual(page.options, ["All", "Not viewed", "With comments"]);
    assert.equal(page.chosen(), "All");
    assert.deepEqual(page.hidden(), []);
  });
  await t.test("chosen, it hides the files marked at the content they show, and keeps the choice", async () => {
    stored.clear();
    const page = await draw(files, kept);
    page.choose("Not viewed");
    assert.equal(page.chosen(), "Not viewed");
    assert.deepEqual(page.hidden(), ["a.go"]);
    assert.equal(stored.get("cobranch.diff.shown"), "not-viewed");
    assert.equal(page.listHidden(), false);
    assert.equal(page.noteShown(), false);
  });
  await t.test("kept from an earlier page, it hides them from the start", async () => {
    stored.clear();
    stored.set("cobranch.diff.shown", "not-viewed");
    const page = await draw(files, kept);
    assert.equal(page.chosen(), "Not viewed");
    assert.deepEqual(page.hidden(), ["a.go"]);
  });
  await t.test("a file marked while it is on hides it", async () => {
    stored.clear();
    stored.set("cobranch.diff.shown", "not-viewed");
    const page = await draw(files, kept);
    page.view(2);
    await settle();
    assert.deepEqual(page.hidden(), ["a.go", "c.go"]);
  });
  await t.test("once every file is marked and hidden, Files goes and a note says why", async () => {
    stored.clear();
    stored.set("cobranch.diff.shown", "not-viewed");
    const page = await draw(files, kept);
    page.view(1);
    page.view(2);
    await settle();
    assert.deepEqual(page.hidden(), ["a.go", "b.go", "c.go"]);
    assert.equal(page.listHidden(), true);
    assert.equal(page.noteShown(), true);
  });
  await t.test("back to All, every file shows again", async () => {
    stored.clear();
    stored.set("cobranch.diff.shown", "not-viewed");
    const page = await draw(files, { "a.go": { object: "a1" }, "b.go": { object: "b1" }, "c.go": { object: "c1" } });
    page.choose("All");
    assert.deepEqual(page.hidden(), []);
    assert.equal(page.listHidden(), false);
    assert.equal(page.noteShown(), false);
    assert.equal(stored.get("cobranch.diff.shown"), "all");
  });
});
