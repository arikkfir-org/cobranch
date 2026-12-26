// Tests of an issue's relations in the Console (lib/issue.js, lib/issues.js): the Relations card and its
// Remove, the Blocked by mark and Copy issue key in the issue's header, the Status menu's Duplicate, which asks which issue it duplicates,
// and what the activity says about a relation. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as the page and its dialog (lib/dialog.js) use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", innerHTML: "", textContent: "", value: "", children: [], attributes: new Map(), listeners: {},
      dataset: {}, style: { setProperty() {}, removeProperty() {} } });
    this.classList = { add() {}, remove() {}, toggle() {}, contains: () => false };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  append(...children) { for (const c of children) { if (c instanceof Element) c.parent = this; this.children.push(c); } }
  replaceChildren(...children) { this.children = []; this.append(...children); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); }
  showModal() { this.open = true; }
  close() { this.open = false; this.listeners.close?.(); }
  focus() {}
}
// all are an element and every element under it.
const all = (el) => (el instanceof Element ? [el, ...el.children.flatMap(all)] : []);
// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (el instanceof Element ? el.textContent + el.children.map(textOf).join("") : String(el));
const byClass = (el, name) => all(el).filter((x) => x.className.split(" ").includes(name));
const buttonNamed = (el, word) => all(el).find((x) => x.tagName === "BUTTON" && textOf(x).trim() === word);

let calls = []; // the REST API's calls: their methods and paths
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag),
  addEventListener() {}, querySelector: () => null, querySelectorAll: () => [], documentElement: new Element("html"), body: new Element("body") };
globalThis.window = globalThis;
globalThis.location = { href: "http://console.test/acme/issues/ACME-2", origin: "http://console.test", pathname: "/acme/issues/ACME-2", search: "", hash: "" };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;
globalThis.fetch = (url, { method = "GET" } = {}) => {
  const { pathname } = new URL(url, "http://console.test");
  // The status icons read the statuses of the issues they show (lib/statusicons.js). Those reads aren't found here, and
  // calls leaves them out.
  if (method === "GET" && pathname === "/v1/orgs/acme/issues") return Promise.resolve({ status: 404, ok: false, headers: { get: () => null }, json: async () => ({}) });
  calls.push([method, pathname]);
  return Promise.resolve({ status: 204, ok: true, headers: { get: () => null }, json: async () => ({}) });
};
const { eventWords, issueHeader, relationsCard } = await import("../public/assets/lib/issue.js");
const { statusItems } = await import("../public/assets/lib/issues.js");

const org = { id: "o1", slug: "acme", name: "Acme", viewerPermissions: ["org.read", "issues.read", "issues.write"] };
const issue = { id: "i2", identifier: "ACME-2", number: 2, title: "Fix the footer", status: "todo", blockedBy: [], labels: [], version: 1 };
const path = "/orgs/acme/issues/2";
// page is what the issue's page hands its parts, for a viewer who holds permissions.
const page = (permissions, changes = {}) => {
  const refreshed = [];
  return { org, issue: { ...issue, ...changes }, can: (p) => permissions.includes(p), fail: (err) => { throw err; }, path, tag: '"1"', refreshed,
    refresh: () => refreshed.push(true), save() {} };
};
// settled waits for the promises the clicks started.
const settled = () => new Promise((resolve) => setTimeout(resolve, 0));
const relation = (kind, number, status, title = "Write docs") => ({ kind, issue: { id: "i" + number, identifier: "ACME-" + number, number, title, status } });

test("the Relations card shows each relation in the issue's own words", async (t) => {
  const cases = [
    { name: "blocked by", relation: relation("blocked_by", 5, "in_progress"), meta: "Blocked by", status: "In progress" },
    { name: "blocks", relation: relation("blocks", 3, "todo"), meta: "Blocks", status: "Todo" },
    { name: "related to", relation: relation("related", 1, "delivered"), meta: "Related to", status: "Delivered" },
    { name: "duplicates", relation: relation("duplicates", 7, "backlog"), meta: "Duplicates", status: "Backlog" },
    { name: "duplicated by", relation: relation("duplicated_by", 8, "duplicate"), meta: "Duplicated by", status: "Duplicate" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const card = relationsCard(page(["issues.read"]), [c.relation]);
      const [row] = byClass(card, "card-row");
      const [title] = byClass(row, "card-row-title");
      assert.equal(textOf(title), c.relation.issue.identifier + " Write docs");
      assert.equal(title.getAttribute("href"), "/acme/issues/" + c.relation.issue.identifier);
      assert.equal(title.children[0].getAttribute("aria-label"), c.status, "the title starts with the issue's status icon");
      assert.equal(title.children[0].dataset.statusKey, "issue acme " + c.relation.issue.number, "the icon follows the issue's status");
      assert.equal(textOf(byClass(row, "card-row-meta")[0]), c.meta);
      assert.equal(textOf(byClass(card, "card-meta")[0]), "1 issue");
    });
  }
});

test("who holds issues.write adds and removes relations, and a reader only reads them", async (t) => {
  const cases = [
    { name: "a writer with relations", permissions: ["issues.read", "issues.write"], relations: [relation("related", 1, "todo"), relation("blocks", 3, "todo")],
      add: true, removes: 2 },
    { name: "a writer with none", permissions: ["issues.read", "issues.write"], relations: [], add: true, removes: 0, note: true },
    { name: "a reader with relations", permissions: ["issues.read"], relations: [relation("related", 1, "todo")], add: false, removes: 0 },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const card = relationsCard(page(c.permissions), c.relations);
      assert.equal(!!buttonNamed(card, "Add relation"), c.add);
      assert.equal(all(card).filter((x) => x.tagName === "BUTTON" && textOf(x) === "Remove").length, c.removes);
      assert.equal(byClass(card, "card-note").length, c.note ? 1 : 0);
    });
  }
  await t.test("a reader sees no card while the issue has no relation", () => {
    assert.equal(relationsCard(page(["issues.read"]), []), null);
  });
  await t.test("Remove takes off the relation by its name in the issue's words", async () => {
    calls = [];
    const p = page(["issues.read", "issues.write"]);
    const card = relationsCard(p, [relation("blocked_by", 5, "todo")]);
    buttonNamed(card, "Remove").listeners.click();
    await settled();
    assert.deepEqual(calls, [["DELETE", "/v1/orgs/acme/issues/2/relations/blocked_by/5"]]);
    assert.equal(p.refreshed.length, 1);
  });
});

test("the header names the open issues that block the issue", async (t) => {
  const cases = [
    { name: "none", issue: { blockedBy: [] }, want: [] },
    { name: "one", issue: { blockedBy: ["ACME-5"] }, want: [["Blocked by ACME-5", "Blocked by ACME-5"]] },
    { name: "several", issue: { blockedBy: ["ACME-5", "ACME-7", "ACME-9"] }, want: [["Blocked by ACME-5 +2", "Blocked by ACME-5, ACME-7, ACME-9"]] },
    { name: "status Blocked, with no issue in the way", issue: { status: "blocked", blockedBy: [] }, want: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const header = issueHeader(page(["issues.read", "issues.write"], c.issue));
      assert.deepEqual(byClass(header, "tone-warning").map((x) => [textOf(x), x.getAttribute("title")]), c.want);
    });
  }
});

test("Copy issue key follows the key in the header of an issue's page", async (t) => {
  const copied = [];
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { clipboard: { writeText: async (text) => { copied.push(text); } } } });
  const cases = [
    { name: "an issue, for a viewer who may change it", permissions: ["issues.read", "issues.write"], issue: {} },
    { name: "an issue, for a reader", permissions: ["issues.read"], issue: {} },
    { name: "an epic", permissions: ["issues.read"], issue: { kind: "epic", identifier: "ACME-7", number: 7 } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      copied.length = 0;
      const key = c.issue.identifier ?? issue.identifier;
      const marks = byClass(issueHeader(page(c.permissions, c.issue)), "issue-marks")[0].children;
      const button = marks[marks.findIndex((x) => x.tagName === "CODE" && textOf(x) === key) + 1];
      assert.equal(button.getAttribute("aria-label"), "Copy issue key " + key);
      await button.onclick();
      assert.deepEqual(copied, [key]);
    });
  }
});

test("the Status menu's Duplicate asks which issue the issue duplicates", async (t) => {
  await t.test("every other status saves at once", () => {
    const chosen = [];
    const items = statusItems(page(["issues.write"]), (value, patch) => chosen.push([value.map(textOf).join(""), patch]));
    assert.deepEqual(items.map(textOf), ["Backlog", "Todo", "In progress", "Blocked", "In review", "Merged", "Delivered", "Canceled", "Duplicate"]);
    items.find((x) => textOf(x) === "In review").listeners.click();
    assert.deepEqual(chosen, [["In review", { status: "in_review" }]]);
  });
  await t.test("Duplicate opens the dialog, which relates the issue to the one named", async () => {
    calls = [];
    const chosen = [];
    const p = page(["issues.write"]);
    statusItems(p, (word, patch) => chosen.push([word, patch])).find((x) => textOf(x) === "Duplicate").listeners.click();
    assert.deepEqual(chosen, []);
    const dialog = document.body.children.at(-1);
    assert.equal(textOf(byClass(dialog, "dialog-title")[0]), "Mark ACME-2 a duplicate");
    all(dialog).find((x) => x.tagName === "INPUT").value = "ACME-1";
    await all(dialog).find((x) => x.tagName === "FORM").listeners.submit({ preventDefault() {} });
    assert.deepEqual(calls, [["PUT", "/v1/orgs/acme/issues/2/relations/duplicates/1"]]);
    assert.equal(p.refreshed.length, 1);
    assert.equal(document.body.children.includes(dialog), false);
  });
  await t.test("a Duplicate's Duplicate opens nothing", () => {
    const before = document.body.children.length;
    statusItems(page(["issues.write"], { status: "duplicate" }), () => assert.fail("saved")).find((x) => textOf(x) === "Duplicate").listeners.click();
    assert.equal(document.body.children.length, before);
  });
});

test("the activity says what was done to a relation, and to the repository", async (t) => {
  const cases = [
    { name: "blocked by, added", e: { kind: "issue.relation_added", relation: { kind: "blocked_by", identifier: "ACME-5" } }, want: "marked it blocked by ACME-5" },
    { name: "duplicates, removed", e: { kind: "issue.relation_removed", relation: { kind: "duplicates", identifier: "ACME-1" } }, want: "unmarked it a duplicate of ACME-1" },
    { name: "related, the other issue deleted since", e: { kind: "issue.relation_removed", relation: { kind: "related", identifier: "ACME-3", deleted: true } },
      want: "unrelated it from ACME-3, since deleted," },
    ...[["from one repository to another", "web", "api", "moved it from web to api"], ["to a repository, from none or from one the viewer doesn't read", "", "api", "moved it to api"],
      ["to a repository the viewer doesn't read", "web", "", "moved it out of web"], ["between two they don't read", "", "", "moved it to another repository"]]
      .map(([name, from, to, want]) => ({ name: "moved " + name, e: { kind: "issue.changed", changes: [{ field: "repository", from, to }] }, want })),
    { name: "a relation to an issue the viewer doesn't read", e: { kind: "issue.relation_added" }, want: "changed its relations" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual([eventWords(issue, c.e)].flat(), [c.want]));
  }
});

test("the activity says what was done to a file", async (t) => {
  const artifact = { id: "a1", title: "crash.log" };
  const cases = [
    { name: "added", e: { kind: "issue.artifact_added", artifact }, want: "added “crash.log”" },
    { name: "opened", e: { kind: "issue.artifact_opened", artifact }, want: "opened “crash.log” to everyone who can read this" },
    { name: "closed", e: { kind: "issue.artifact_closed", artifact }, want: "closed “crash.log” to those it isn't shared with" },
    { name: "removed, which names it no more", e: { kind: "issue.artifact_removed", artifact: { id: "a1" } }, want: "removed an artifact" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(eventWords(issue, c.e), c.want));
  }
});

test("the activity says who imported an issue", () => {
  assert.equal(eventWords(issue, { kind: "issue.imported" }), "imported ACME-2");
});

test("the activity names the branch behind a move its branches made", async (t) => {
  const moved = { field: "status", from: "in_progress", to: "in_review" };
  const cases = [
    { name: "a review", e: { kind: "issue.changed", changes: [moved], statusOrigin: "branches", cause: { repository: "website", branch: "feature", event: "reviewed" } },
      want: ["moved it to In review", ", because website/feature got a review"] },
    { name: "a change by hand", e: { kind: "issue.changed", changes: [moved], statusOrigin: "hand" }, want: ["moved it to In review"] },
    { name: "a move an epic's issues made", e: { kind: "issue.changed", changes: [moved], statusOrigin: "issues", cause: { issue: "ACME-5", event: "joined" } },
      want: ["moved it to In review", ", because ACME-5 joined it"] },
    { name: "an issue put in an epic", e: { kind: "issue.changed", changes: [{ field: "epic", from: "", to: "ACME-4" }] }, want: ["put it in epic ACME-4"] },
    { name: "an issue moved to another epic", e: { kind: "issue.changed", changes: [{ field: "epic", from: "ACME-4", to: "ACME-7" }] }, want: ["moved it from epic ACME-4 to ACME-7"] },
    { name: "an issue taken out of an epic", e: { kind: "issue.changed", changes: [{ field: "epic", from: "ACME-4", to: "" }] }, want: ["took it out of epic ACME-4"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(eventWords(issue, c.e), c.want));
  }
});
