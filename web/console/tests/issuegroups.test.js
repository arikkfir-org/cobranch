// Tests of lib/issuegroups.js, which reads, follows, places and selects the issues of a view's groups for the issues
// table and the issues board. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/issuegroups.js uses. Its selectors are those the module asks for: any
// element with a number, one that shows, one of a given number, and the controls of an issue.
class Element {
  constructor(tag, number = null) {
    Object.assign(this, { tag, dataset: number === null ? {} : { number: String(number) }, children: [], parent: null, hidden: false });
    const classes = new Set();
    this.classList = { toggle: (c, on) => (on ? classes.add(c) : classes.delete(c)), contains: (c) => classes.has(c) };
  }
  get firstChild() { return this.children[0] || null; }
  get lastElementChild() { return this.children.at(-1) || null; }
  get nextSibling() { return this.parent?.children[this.parent.children.indexOf(this) + 1] || null; }
  get isConnected() { return true; }
  insertBefore(node, at) {
    node.remove();
    this.children.splice(at ? this.children.indexOf(at) : this.children.length, 0, node);
    node.parent = this;
  }
  append(...nodes) { nodes.forEach((node) => this.insertBefore(node, null)); }
  remove() {
    if (this.parent) this.parent.children.splice(this.parent.children.indexOf(this), 1);
    this.parent = null;
  }
  contains(el) { return el === this || this.children.some((c) => c.contains(el)); }
  matches(selector) {
    if (!selector.startsWith("[data-number")) return selector.split(", ").includes(this.tag);
    const number = /"(\d+)"/.exec(selector)?.[1];
    return "number" in this.dataset && (!number || this.dataset.number === number) && !(selector.endsWith(":not([hidden])") && this.hidden);
  }
  closest(selector) { return this.matches(selector) ? this : this.parent?.closest(selector) || null; }
  querySelectorAll(selector) { return this.children.flatMap((c) => [...(c.matches(selector) ? [c] : []), ...c.querySelectorAll(selector)]); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  focus() { document.activeElement = this; }
}

const plain = () => ({ children: [], style: { setProperty() {} }, classList: { add() {}, toggle() {} }, setAttribute() {}, addEventListener() {}, append() {} });
globalThis.document = { getElementById: () => null, createElement: plain, createElementNS: plain, addEventListener() {}, querySelector: () => null, hidden: false, activeElement: null };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme/issues");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

// sights are what the IntersectionObservers under test watch, each element with the callback that hears of it.
const sights = new Map();
globalThis.IntersectionObserver = class {
  constructor(callback) { this.callback = callback; }
  observe(target) { sights.set(target, this.callback); }
  unobserve(target) { sights.delete(target); }
};
const setInSight = (target, isIntersecting) => sights.get(target)([{ target, isIntersecting }]);

const { setConfig } = await import("../public/assets/lib/state.js");
const { clickedIssue, createGroups, isOpen, issueAPIPath, issueOf, keyedIssue, leafOf, moveItem, placeLeaves, putChildren, showGroups, shownNumbers } = await import("../public/assets/lib/issuegroups.js");
setConfig({ restURL: "https://api.cobranch.test" });

const wait = (millis) => new Promise((resolve) => setTimeout(resolve, millis));

// until waits for done to answer true, and fails after three seconds.
async function until(done, what) {
  for (let n = 0; !done(); n++) {
    if (n > 300) assert.fail("never happened: " + what);
    await wait(10);
  }
}

// fakeAPI is the REST API of one group of issues. A read that waits is held until the issues change or it is
// abandoned. Its reads of the issues that don't wait are counted, and fail while failing is true.
function fakeAPI(issues) {
  const server = { issues, version: 1, readCount: 0, failing: false, held: new Set(),
    change(next) {
      server.issues = next;
      server.version++;
      for (const release of server.held) release();
      server.held.clear();
    } };
  globalThis.fetch = async (address, { signal, headers }) => {
    const url = new URL(address);
    const counts = url.pathname.endsWith("/groups");
    if (url.searchParams.get("waitSeconds") && headers["If-None-Match"] === `"${server.version}"`) {
      await new Promise((resolve, reject) => {
        server.held.add(resolve);
        signal.addEventListener("abort", () => reject(new Error("abandoned")), { once: true });
      });
    } else if (!counts && !url.searchParams.get("waitSeconds")) {
      server.readCount++;
      if (server.failing) return Response.json({ detail: "down" }, { status: 503 });
    }
    return Response.json(counts ? { count: server.issues.length } : { issues: server.issues }, { headers: { ETag: `"${server.version}"` } });
  };
  return server;
}

// layoutOf is a layout of one group, as the table and the board make theirs, with drawn, the numbers it drew an element
// for, in order.
function layoutOf(options = {}) {
  const drawn = [];
  const t = createGroups({ org: { slug: "acme" }, root: new Element("section"), selectedClass: "selected", onCount() {}, fail() {}, box: () => new Element("div"),
    itemOf: (_, issue) => {
      drawn.push(issue.number);
      return new Element("article", issue.number);
    },
    sync: (t, first) => {
      const wanted = new Map();
      t.root.append(leafOf(t, wanted, [], t.answer.count).box);
      return placeLeaves(t, wanted, first);
    }, ...options });
  return { t, drawn };
}

const shown = { filter: { match: "all", conditions: [] }, groupBy: [], sort: [], properties: [] };

test("isOpen", async (t) => {
  const cases = [
    { name: "a group with issues", count: 1, values: ["todo"], closed: [], want: true },
    { name: "an empty group", count: 0, values: ["todo"], closed: [], want: false },
    { name: "a group the viewer closed", count: 1, values: ["todo"], closed: ["todo"], want: false },
    { name: "a group within a closed one", count: 1, values: ["todo", "high"], closed: ["todo"], want: false },
    { name: "a group beside a closed one", count: 1, values: ["todo", "high"], closed: ["todo,low", "backlog"], want: true },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(isOpen({ closed: new Set(c.closed) }, { count: c.count, values: c.values, key: c.values.join(",") }), c.want));
  }
});

test("issueAPIPath", () => assert.equal(issueAPIPath({ org: { slug: "acme" } }, { number: 42 }), "/orgs/acme/issues/42"));

test("issueOf", async (t) => {
  const leaves = new Map([["todo", { items: new Map([[1, { issue: { number: 1 } }]]) }], ["done", { items: new Map([[2, { issue: { number: 2 } }]]) }]]);
  for (const c of [{ number: "1", want: { number: 1 } }, { number: "2", want: { number: 2 } }, { number: "3", want: null }]) {
    await t.test(c.number, () => assert.deepEqual(issueOf({ leaves }, new Element("tr", c.number)), c.want));
  }
});

test("shownNumbers", async (t) => {
  const cases = [
    { name: "none", items: [], want: [] },
    { name: "in their order", items: [[7], [3]], want: ["7", "3"] },
    { name: "without those hidden", items: [[7], [3, true], [5]], want: ["7", "5"] },
    { name: "an issue in two groups once", items: [[7], [3], [7]], want: ["7", "3"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const root = new Element("section");
      root.append(...c.items.map(([number, hidden = false]) => Object.assign(new Element("article", number), { hidden })));
      assert.deepEqual(shownNumbers(root), c.want);
    });
  }
});

test("putChildren", async (t) => {
  const cases = [
    { name: "the same children", before: ["a", "b"], after: ["a", "b"] },
    { name: "one more", before: ["a", "c"], after: ["a", "b", "c"] },
    { name: "one gone", before: ["a", "b", "c"], after: ["a", "c"] },
    { name: "another order", before: ["a", "b", "c"], after: ["c", "a", "b"] },
    { name: "all others", before: ["a", "b"], after: ["c"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const nodes = Object.fromEntries(["a", "b", "c"].map((name) => [name, new Element(name)]));
      const el = new Element("div");
      el.append(...c.before.map((name) => nodes[name]));
      putChildren(el, c.after.map((name) => nodes[name]));
      assert.deepEqual(el.children.map(({ tag }) => tag), c.after);
    });
  }
});

test("putChildren leaves in place what stays, when what was before it goes", () => {
  const [gone, stays, fresh] = ["gone", "stays", "fresh"].map((name) => new Element(name));
  const el = new Element("div");
  el.append(gone, stays);
  const inserted = [];
  const { insertBefore } = el;
  el.insertBefore = (node, at) => { inserted.push(node.tag); insertBefore.call(el, node, at); };
  putChildren(el, [fresh, stays]);
  assert.deepEqual([el.children.map(({ tag }) => tag), inserted], [["fresh", "stays"], ["fresh"]]);
});

test("moveItem", async (t) => {
  for (const c of [{ index: 0, want: [3, 1, 2] }, { index: 1, want: [1, 3, 2] }, { index: 2, want: [1, 2, 3] }]) {
    await t.test("to " + c.index, () => {
      const leaf = { head: new Element("tr"), box: new Element("tbody"), items: new Map([1, 2, 3].map((number) => [number, { el: new Element("tr", number) }])) };
      moveItem(leaf, 3, c.index);
      assert.deepEqual([[...leaf.items.keys()], leaf.box.children.map((el) => Number(el.dataset.number) || "head")], [c.want, ["head", ...c.want]]);
    });
  }
});

test("clickedIssue and keyedIssue", async (t) => {
  const cases = [
    { name: "on the issue", at: (item) => item, wantSelected: ["2"], wantKeyed: "2" },
    { name: "on its text", at: (item) => item.children[0], wantSelected: ["2"], wantKeyed: "2" },
    { name: "on its link", at: (item) => item.children[1], wantSelected: [], wantKeyed: undefined },
    { name: "on no issue", at: (item) => item.parent, wantSelected: [], wantKeyed: null },
    { name: "with Ctrl, adding it", at: (item) => item, modifiers: { ctrlKey: true }, before: ["1"], wantSelected: ["1", "2"], wantKeyed: "2" },
    { name: "with Shift, up to it", at: (item) => item, modifiers: { shiftKey: true }, before: ["4"], wantSelected: ["2", "3", "4"], wantKeyed: "2" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const before = c.before || [];
      const { t: layout } = layoutOf({ selection: { numbers: new Set(before), anchor: before[0] || null } });
      const items = [1, 2, 3, 4].map((number) => new Element("article", number));
      items[1].append(new Element("span"), new Element("a"));
      layout.root.append(...items);
      const target = c.at(items[1]);
      const keyed = keyedIssue({ target });
      assert.equal(keyed ? keyed.dataset.number : keyed, c.wantKeyed);
      clickedIssue(layout, { target, shiftKey: false, metaKey: false, ctrlKey: false, ...c.modifiers });
      assert.deepEqual([...layout.selection.numbers].toSorted(), c.wantSelected);
      assert.deepEqual(items.filter((item) => item.classList.contains("selected")).map((item) => item.dataset.number), c.wantSelected);
    });
  }
});

// issue is an issue as the API answers it, at version 1 whatever else of it changed.
const issue = (number, more = {}) => ({ number, version: 1, labels: [], branches: [], ...more });

test("a change draws again only the issues that changed", async (t) => {
  const cases = [
    { name: "a label, which leaves the version", after: [issue(1), issue(2, { labels: ["ui"] })], wantDrawn: [2], wantShown: ["1", "2"] },
    { name: "a branch, which leaves the version", after: [issue(1, { branches: ["ship"] }), issue(2)], wantDrawn: [1], wantShown: ["1", "2"] },
    { name: "another order", after: [issue(2), issue(1)], wantDrawn: [], wantShown: ["2", "1"] },
    { name: "one gone and one new", after: [issue(3), issue(1)], wantDrawn: [3], wantShown: ["3", "1"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const server = fakeAPI([issue(1), issue(2)]);
      const { t: layout, drawn } = layoutOf();
      await showGroups(layout, shown, "");
      const [leaf] = layout.leaves.values();
      const before = new Map(leaf.box.children.map((el) => [el.dataset.number, el]));
      setInSight(leaf.box, true);
      await until(() => server.held.size === 2, "the layout follows its counts and its group");
      drawn.length = 0;
      server.change(c.after);
      await until(() => leaf.pages[0][1] === '"2"', "the group is read again");
      assert.deepEqual(shownNumbers(layout.root), c.wantShown);
      assert.deepEqual(drawn, c.wantDrawn);
      for (const el of leaf.box.children) {
        const { number } = el.dataset;
        assert.equal(el === before.get(number), before.has(number) && !c.wantDrawn.includes(Number(number)), "issue " + number);
      }
      layout.stop.abort();
    });
  }
});

test("a group's read that failed is tried again only while the group shows", async (t) => {
  const cases = [
    { name: "in sight", leave() {}, wantRetried: true },
    { name: "out of sight", leave: (_, leaf) => setInSight(leaf.box, false), wantRetried: false },
    { name: "closed", leave: (layout, leaf) => {
      layout.closed.add(leaf.key);
      layout.sync(layout);
    }, wantRetried: false },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const server = fakeAPI([issue(1)]);
      const { t: layout } = layoutOf();
      await showGroups(layout, shown, "");
      const [leaf] = layout.leaves.values();
      setInSight(leaf.box, true);
      await until(() => server.held.size === 2, "the layout follows its counts and its group");
      server.failing = true;
      const { readCount } = server;
      server.change([issue(1, { labels: ["ui"] })]);
      await until(() => server.readCount > readCount, "the group's read fails");
      await until(() => server.held.size > 0, "the counts are followed again");
      server.failing = false;
      c.leave(layout, leaf);
      const failedCount = server.readCount;
      await wait(1200);
      assert.equal(server.readCount > failedCount, c.wantRetried);
      layout.stop.abort();
    });
  }
});

test("a change waits while the layout is busy", async () => {
  const server = fakeAPI([issue(1), issue(2)]);
  const { t: layout } = layoutOf();
  await showGroups(layout, shown, "");
  const [leaf] = layout.leaves.values();
  setInSight(leaf.box, true);
  await until(() => server.held.size === 2, "the layout follows its counts and its group");
  layout.busyCount++;
  server.change([issue(2)]);
  await wait(600);
  assert.deepEqual(shownNumbers(layout.root), ["1", "2"]);
  layout.busyCount--;
  await until(() => shownNumbers(layout.root).join() === "2", "the change shows once the layout is idle");
  layout.stop.abort();
});
