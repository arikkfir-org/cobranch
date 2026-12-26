// Tests of the side panel beside a view of issues (lib/issuepanel.js): one issue in full, several with what they share,
// a change of several and those it fails for, and its check menu of labels (lib/menu.js checkMenu). Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";

// Element is as much of a DOM element as the panel and its menus use.
class Element {
  get firstChild() { return this.children[0] ?? null; }
  get lastElementChild() { return this.children.at(-1) ?? null; }
  get nextSibling() { return this.parent?.children[this.parent.children.indexOf(this) + 1] ?? null; }
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", innerHTML: "", text: "", children: [], attributes: new Map(), listeners: {}, parent: null,
      dataset: {}, style: { setProperty() {}, removeProperty() {} } });
    this.classList = { add: (...names) => { this.className += " " + names.join(" "); }, remove() {}, toggle() {}, contains: (name) => this.className.split(" ").includes(name) };
  }
  get childNodes() { return this.children; }
  get textContent() { return this.text + this.children.map((c) => (c instanceof Element ? c.textContent : String(c))).join(""); }
  set textContent(text) { this.children = []; this.text = text; }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  append(...children) { for (const c of children) this.insertBefore(c, null); }
  insertBefore(child, next) {
    if (child instanceof Element) { child.remove(); child.parent = this; }
    this.children.splice(next ? this.children.indexOf(next) : this.children.length, 0, child);
  }
  replaceChildren(...children) { this.children = []; this.append(...children); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); this.parent = null; }
  contains(el) { return all(this).includes(el); }
  closest(selector) { return this.classList.contains(selector.slice(1)) ? this : this.parent?.closest(selector) ?? null; }
  querySelector() { return null; }
  querySelectorAll() { return []; }
  getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0 }; }
  focus() {}
  click() { return this.listeners.click?.({ currentTarget: this, target: this, preventDefault() {}, stopPropagation() {} }); }
}
// all are an element and every element under it.
const all = (el) => (el instanceof Element ? [el, ...el.children.flatMap(all)] : []);

const body = new Element("body");
const elementsByID = new Map();
const documentListeners = {};
globalThis.document = { createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag),
  getElementById: (id) => elementsByID.get(id) || elementsByID.set(id, new Element("div")).get(id),
  addEventListener: (type, fn) => { documentListeners[type] = fn; }, removeEventListener: (type) => { delete documentListeners[type]; },
  querySelector: () => null, querySelectorAll: () => [], documentElement: new Element("html"), body, activeElement: null, visibilityState: "visible", hidden: false };
globalThis.window = globalThis;
globalThis.innerHeight = 900;
globalThis.location = new URL("http://console.test/acme/issues");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
// The conversation pane is open, so its header names what it is about.
globalThis.localStorage = { getItem: (key) => (key === "cobranch.pane" ? "open" : null), setItem() {} };
// The issues of an epic load whether or not they are in sight, so nothing here is.
globalThis.IntersectionObserver = class { observe() {} unobserve() {} };
globalThis.CSS = { escape: (s) => s };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;

let issues = []; // the organization's issues, as the API lists them
let patches = []; // the changes the API got: their issue's number, version and patch
let readCount = 0; // how many times the API was asked for one issue
let epicIssues = []; // the issues in the epic the panel shows
let readRefusals = {}; // the API's answer to a read of an issue, by its number, where it refuses
let refusals = {}; // the API's answer to a change of an issue, by its number, where it refuses
const problem = (status, detail) => ({ status, ok: false, headers: { get: () => null }, json: async () => ({ title: detail, detail, code: "x" }) });
const found = (data) => ({ status: 200, ok: true, headers: { get: () => '"1"' }, json: async () => data });
globalThis.fetch = async (url, { method = "GET", headers = {}, body: sent } = {}) => {
  const { pathname, searchParams } = new URL(url, "http://console.test");
  if (searchParams.get("waitSeconds")) return new Promise(() => {});
  const [, number, part] = /^\/v1\/orgs\/acme\/issues\/(\d+)(\/\w+)?$/.exec(pathname) || [];
  if (method === "PATCH") {
    patches.push([Number(number), headers["If-Match"], JSON.parse(sent)]);
    return refusals[number] || found(issues.find((i) => i.number === Number(number)));
  }
  if (number === undefined && pathname.endsWith("/groups")) return found({ count: epicIssues.length, groups: [] });
  if (part) return found({ events: [], relations: [], branches: [], artifacts: [] });
  if (number) {
    readCount++;
    if (readRefusals[number]) return readRefusals[number];
    const one = issues.find((i) => i.number === Number(number));
    return one ? found(one) : problem(404, "No such issue");
  }
  const filter = JSON.parse(searchParams.get("filter") || "{}");
  if (searchParams.has("epicNumber")) return found({ issues: epicIssues });
  return found({ issues: issues.filter((i) => filter.conditions?.[0].values.includes(String(i.number))) });
};
const { changeIssues, issuePanel, labelsPatch } = await import("../public/assets/lib/issuepanel.js");
const { checkMenu } = await import("../public/assets/lib/menu.js");
const { converse, paneElement } = await import("../public/assets/lib/pane.js");
const { setMe, unfollow } = await import("../public/assets/lib/state.js");
setMe({ id: "u1" });

const bug = { id: "l1", name: "Bug", tone: "red" };
const docs = { id: "l2", name: "Docs", tone: "green" };
const alice = { id: "u1", displayName: "Alice", kind: "user" };
const org = { id: "o1", slug: "acme", name: "Acme", viewerPermissions: ["org.read", "issues.read", "issues.write"] };
const choices = { members: [{ userID: "u1", displayName: "Alice" }], agents: [], labels: [bug, docs], repositories: [],
  epics: [{ number: 7, identifier: "ACME-7", title: "Billing", open: true }] };
const issueOf = (number, changes) => ({ id: "i" + number, identifier: "ACME-" + number, number, kind: "issue", title: "Issue " + number, status: "todo", priority: "high", estimate: "m",
  assignee: null, repository: null, labels: [], blockedBy: [], description: "", descriptionHTML: "", creator: alice, createdAt: "2026-12-01T10:00:00Z", updatedAt: "2026-12-01T10:00:00Z",
  version: number, ...changes });

beforeEach(() => {
  unfollow();
  issues = [];
  epicIssues = [];
  patches = [];
  readCount = 0;
  readRefusals = {};
  refusals = {};
});

// wait lets what was started, such as a read and what it draws, end.
const wait = () => new Promise((resolve) => setTimeout(resolve, 20));
// shown is the panel with the issues of numbers selected, for a viewer who holds permissions, and the names onName heard.
async function shown(numbers, permissions = ["issues.read", "issues.write"]) {
  const names = [];
  const selection = { numbers: new Set(numbers.map(String)), anchor: null };
  const panel = issuePanel({ org: { ...org, viewerIssuePermissions: permissions }, can: (p) => permissions.includes(p), choices, selection, onName: (name) => names.push(name), onClose() { selection.numbers = new Set(); } });
  await panel.show();
  return { panel, selection, names, el: panel.el };
}
// factsOf are what the panel's Fact rows say, by their label, and rowOf the row of one.
const rowOf = (el, label) => all(el).find((x) => x.className === "fact-row" && x.children[0].textContent === label);
const factsOf = (el) => Object.fromEntries(all(el).filter((x) => x.className === "fact-row").map((row) => [row.children[0].textContent, row.children[1].textContent]));
const menuItems = () => all(body).filter((x) => x.className === "menu-item");
const pick = (word) => menuItems().find((x) => x.textContent === word).click();
const buttonIn = (el) => all(el).find((x) => x.tagName === "BUTTON");
// closeMenus closes the open menu as a click outside does, and escape as Escape does.
const closeMenus = () => documentListeners.pointerdown?.({ target: new Element("div") });
const escape = () => documentListeners.keydown?.({ key: "Escape", preventDefault() {} });

test("the panel with one issue shows it in full", async () => {
  issues = [issueOf(2, { labels: [bug], assignee: alice })];
  const { el, names } = await shown([2]);
  assert.equal(el.hidden, false);
  assert.deepEqual(names, ["ACME-2"]);
  const { Status, Priority, Estimate, Assignee, Labels, Repository } = factsOf(el);
  assert.deepEqual({ Status, Priority, Estimate, Assignee, Labels, Repository },
    { Status: "Todo", Priority: "High", Estimate: "M", Assignee: "Alice", Labels: "Bug", Repository: "One you can’t read" });
  for (const word of ["ACME-2", "Issue 2", "Relations", "Activity"]) assert.ok(el.textContent.includes(word), word);
});

test("the panel with an epic shows its issues, and nothing of branches", async (t) => {
  const progress = { deliveredCount: 1, issueCount: 2 };
  const cases = [
    { name: "with issues", epicIssues: [issueOf(3), issueOf(4, { status: "delivered" })], progress, says: ["1 of 2 delivered", "ACME-3 Issue 3", "ACME-4 Issue 4"] },
    { name: "with every issue canceled", epicIssues: [issueOf(3, { status: "canceled" })], says: ["1 issue", "ACME-3 Issue 3"] },
    { name: "without issues", epicIssues: [], says: ["No issues", "No issue yet. Add a new one"] },
    { name: "without issues, for a reader", epicIssues: [], permissions: ["issues.read"], says: ["No issues", "No issue yet."], lacks: ["Add issue"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      issues = [issueOf(2, { kind: "epic", progress: c.progress })];
      ({ epicIssues } = c);
      const { panel, selection, el } = await shown([2], c.permissions);
      for (const words of c.says) assert.ok(el.textContent.includes(words), el.textContent);
      for (const words of ["Fixed by", ...(c.lacks || [])]) assert.ok(!el.textContent.includes(words), words);
      assert.equal(factsOf(el).Epic, undefined);
      const section = all(el).find((x) => x.className === "epic-issues");
      await panel.show();
      assert.ok(all(el).includes(section), "the panel shown again keeps the issues it shows");
      issues.push(issueOf(3));
      selection.numbers = new Set(["3"]);
      await panel.show();
      assert.ok(!all(el).some((x) => x.className === "epic-issues"), "an issue shows none");
    });
  }
});

test("the panel follows the selection", async (t) => {
  const cases = [
    { name: "none hides it", numbers: [], hidden: true, names: [null, null] },
    { name: "an issue that isn't there says so", numbers: [9], says: "No such issue", names: [null, null] },
    { name: "several says how many", numbers: [2, 3], says: "2 issues selected", names: [null, null] },
    { name: "several, one of them gone, counts those there are", numbers: [2, 9], says: "1 issue selected", names: [null, null] },
    { name: "another issue replaces the first", numbers: [3], says: "Issue 3", names: [null, "ACME-3"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      issues = [issueOf(2), issueOf(3)];
      const { panel, selection, names, el } = await shown([]);
      assert.equal(el.hidden, true);
      selection.numbers = new Set(c.numbers.map(String));
      await panel.show();
      assert.equal(el.hidden, !!c.hidden);
      if (c.says) assert.ok(el.textContent.includes(c.says), el.textContent);
      assert.deepEqual(names, c.names);
    });
  }
});

// paneTitle is what the conversation pane is about.
const paneTitle = () => all(paneElement()).find((x) => x.className === "app-pane-subject")?.textContent;

test("a read of an issue that fails says why, and leaves another issue's comments", async (t) => {
  const cases = [
    { name: "a failure is tried again", refusal: problem(500, "Broken"), from: 2, title: "Page", triedAgain: true },
    { name: "a refusal for good isn't", refusal: problem(403, "Not yours"), from: 2, title: "Page", triedAgain: false },
    { name: "the same issue's comments stay", refusal: problem(500, "Broken"), from: 3, title: "ACME-3", triedAgain: true },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      issues = [issueOf(2), issueOf(3)];
      converse({ key: "page", title: "Page" });
      const { panel, selection, names, el } = await shown([c.from]);
      await wait();
      assert.equal(paneTitle(), "ACME-" + c.from);
      readRefusals = { 3: c.refusal };
      selection.numbers = new Set(["3"]);
      await panel.show();
      await wait();
      assert.ok(el.textContent.includes((await c.refusal.json()).detail), el.textContent);
      assert.equal(paneTitle(), c.title);
      assert.equal(names.at(-1), "3");
      const count = readCount;
      await new Promise((resolve) => setTimeout(resolve, 1700));
      assert.equal(readCount > count, c.triedAgain);
    });
  }
});

test("a part of the panel whose issue changed elsewhere stays in place", async () => {
  issues = [issueOf(2)];
  const { panel, el } = await shown([2]);
  const description = all(el).find((x) => x.className === "issue-panel-description");
  issues = [issueOf(2, { status: "in_progress", version: 3 })];
  await panel.show();
  assert.equal(factsOf(el).Status, "In progress");
  assert.ok(el.children.includes(description));
});

test("several issues show what they share", async (t) => {
  const cases = [
    { name: "all the same", second: {}, want: { Status: "Todo", Priority: "High", Estimate: "M", Assignee: "Nobody yet", Labels: "None", Epic: "No epic" } },
    { name: "nothing the same", second: { status: "backlog", priority: "low", estimate: "none", assignee: alice, labels: [bug], epic: { number: 7, title: "Billing" } },
      want: { Status: "Mixed", Priority: "Mixed", Estimate: "Mixed", Assignee: "Mixed", Labels: "Mixed", Epic: "Mixed" } },
    { name: "one label of two shared", first: { labels: [bug] }, second: { labels: [bug, docs] }, want: { Status: "Todo", Priority: "High", Estimate: "M", Assignee: "Nobody yet", Labels: "Mixed", Epic: "No epic" } },
    { name: "the same labels in another order", first: { labels: [docs, bug] }, second: { labels: [bug, docs] },
      want: { Status: "Todo", Priority: "High", Estimate: "M", Assignee: "Nobody yet", Labels: "Docs, Bug", Epic: "No epic" } },
  ];
  for (const c of cases) {
    for (const [viewer, permissions] of [["a writer", ["issues.read", "issues.write"]], ["a reader", ["issues.read"]]]) {
      await t.test(c.name + ", for " + viewer, async () => {
        issues = [issueOf(2, c.first), issueOf(3, c.second)];
        const { el } = await shown([2, 3], permissions);
        assert.deepEqual(factsOf(el), c.want);
        assert.equal(!!buttonIn(rowOf(el, "Status")), viewer === "a writer");
      });
    }
  }
});

test("a change of several issues", async (t) => {
  const cases = [
    { name: "changes each from the version it was read at", label: "Priority", pick: "Urgent", want: [[2, '"2"', { priority: "urgent" }], [3, '"3"', { priority: "urgent" }]] },
    { name: "leaves an issue that has the value already", label: "Status", pick: "Backlog", second: { status: "backlog" }, want: [[2, '"2"', { status: "backlog" }]] },
    { name: "unassigns", label: "Assignee", pick: "Nobody", second: { assignee: alice }, want: [[3, '"3"', { assigneeID: null }]] },
    { name: "puts each in an epic", label: "Epic", pick: "ACME-7 Billing", second: { epic: { number: 7, title: "Billing" } }, want: [[2, '"2"', { epicNumber: 7 }]] },
    { name: "says which issue someone else changed", label: "Estimate", pick: "XS", refusals: { 3: problem(412, "Changed") }, count: 2,
      says: ["1 of 2 issues wasn’t changed", "ACME-3: someone else changed it meanwhile. Try again."] },
    { name: "says why each issue failed", label: "Estimate", pick: "XS", refusals: { 2: problem(403, "You may not"), 3: problem(404, "Gone") }, count: 2,
      says: ["2 of 2 issues weren’t changed", "ACME-2: You may not", "ACME-3: Gone"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      issues = [issueOf(2), issueOf(3, c.second)];
      refusals = c.refusals || {};
      const { el } = await shown([2, 3]);
      buttonIn(rowOf(el, c.label)).click();
      pick(c.pick);
      await wait();
      if (c.want) assert.deepEqual(patches, c.want);
      else assert.equal(patches.length, c.count);
      for (const words of c.says || []) assert.ok(el.textContent.includes(words), el.textContent);
      assert.equal(el.textContent.includes("changed"), !!c.says);
    });
  }
});

test("Status offers several issues no Duplicate", async () => {
  issues = [issueOf(2), issueOf(3)];
  const { el } = await shown([2, 3]);
  buttonIn(rowOf(el, "Status")).click();
  assert.deepEqual(menuItems().map((x) => x.textContent), ["Backlog", "Todo", "In progress", "Blocked", "In review", "Merged", "Delivered", "Canceled"]);
  closeMenus();
});

test("Assignee offers several issues the agents who may take each", async (t) => {
  const agents = [{ id: "a1", name: "Beth", kind: "agent" }, { id: "a2", name: "Carl", kind: "agent" }];
  const beth = { id: "a1", displayName: "Beth", kind: "agent" };
  const cases = [
    { name: "a viewer who assigns agents", permissions: ["agents.assign"], assignees: [null, null], want: ["Beth", "Carl"] },
    { name: "a viewer who doesn't", permissions: [], assignees: [null, null], want: [] },
    { name: "a viewer who doesn't, of issues an agent has", permissions: [], assignees: [beth, beth], want: ["Beth"], checked: "Beth" },
    { name: "a viewer who doesn't, of issues of which an agent has one", permissions: [], assignees: [beth, null], want: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      choices.agents = agents;
      issues = c.assignees.map((assignee, n) => issueOf(n + 2, { assignee }));
      const { el } = await shown([2, 3], ["issues.read", "issues.write", ...c.permissions]);
      buttonIn(rowOf(el, "Assignee")).click();
      const items = menuItems();
      assert.deepEqual(items.map((x) => x.textContent).filter((word) => agents.some((a) => a.name === word)), c.want);
      if (c.checked) assert.equal(items.find((x) => x.textContent === c.checked).getAttribute("aria-checked"), "true");
      closeMenus();
      choices.agents = [];
    });
  }
});

test("the labels of several issues", async (t) => {
  const cases = [
    { name: "a mixed label left alone stays as each issue has it", picks: ["Docs"], want: [[2, '"2"', { labelIDs: ["l1", "l2"] }], [3, '"3"', { labelIDs: ["l2"] }]] },
    { name: "a mixed label checked goes to every issue", picks: ["Bug"], want: [[3, '"3"', { labelIDs: ["l1"] }]] },
    { name: "a mixed label checked and unchecked goes from every issue", picks: ["Bug", "Bug"], want: [[2, '"2"', { labelIDs: [] }]] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      issues = [issueOf(2, { labels: [bug] }), issueOf(3)];
      const { el } = await shown([2, 3]);
      buttonIn(rowOf(el, "Labels")).click();
      // An item leads with the label's own tag, so it says the name twice.
      for (const word of c.picks) pick(word + word);
      closeMenus();
      await wait();
      assert.deepEqual(patches, c.want);
    });
  }
});

test("checkMenu saves the choices whose check changed", async (t) => {
  const menu = [{ id: "a", name: "a", checked: true }, { id: "b", name: "b" }, { id: "c", name: "c", mixed: true }];
  const cases = [
    { name: "nothing picked", picks: [], marks: ["true", "false", "mixed"], want: null },
    { name: "an unchecked one", picks: ["b"], marks: ["true", "true", "mixed"], want: [["b"], []] },
    { name: "a checked one", picks: ["a"], marks: ["false", "false", "mixed"], want: [[], ["a"]] },
    { name: "a mixed one, checked", picks: ["c"], marks: ["true", "false", "true"], want: [["c"], []] },
    { name: "a mixed one, checked and unchecked", picks: ["c", "c"], marks: ["true", "false", "false"], want: [[], ["c"]] },
    { name: "Escape saves nothing", picks: ["b", "c"], marks: ["true", "true", "true"], escapes: true, want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      let saved = null;
      checkMenu(new Element("button"), "start", menu, (added, removed) => { saved = [added.map((x) => x.id), removed.map((x) => x.id)]; });
      c.picks.forEach(pick);
      assert.deepEqual(menuItems().map((x) => x.getAttribute("aria-checked")), c.marks);
      (c.escapes ? escape : closeMenus)();
      assert.deepEqual(saved, c.want);
    });
  }
});

test("labelsPatch", async (t) => {
  const cases = [
    { name: "adds after those the issue has", labelIDs: ["a"], added: ["b"], removed: [], want: { labelIDs: ["a", "b"] } },
    { name: "removes", labelIDs: ["a", "b"], added: [], removed: ["a"], want: { labelIDs: ["b"] } },
    { name: "one for another", labelIDs: ["a"], added: ["b"], removed: ["a"], want: { labelIDs: ["b"] } },
    { name: "changes nothing where the issue has it already", labelIDs: ["a"], added: ["a"], removed: ["b"], want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(labelsPatch(c.labelIDs, c.added, c.removed), c.want));
});

test("changeIssues sends a few changes at a time, and answers the failures in the issues' order", async () => {
  const many = Array.from({ length: 20 }, (_, n) => issueOf(n + 1));
  let atOnce = 0;
  let most = 0;
  const failures = await changeIssues(many, () => ({ status: "todo" }), async ({ number }) => {
    most = Math.max(most, ++atOnce);
    await new Promise((resolve) => setTimeout(resolve, 21 - number));
    atOnce--;
    if (number % 9 === 0) throw new Error("no " + number);
  });
  assert.deepEqual(failures, [["ACME-9", "no 9"], ["ACME-18", "no 18"]]);
  assert.equal(most, 6);
});
