// Tests of sharing one issue in the Console: the Shared with card and its Share dialog (lib/issue.js), what the viewer
// may do with an issue they hold a role on alone (lib/issues.js issueCan and mayMove), and the repository it doesn't
// name to them. Run with `node --test web/console/tests/`.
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

let calls = []; // the REST API's calls: their methods, paths and bodies
let answer = null; // what it answers with; null for no body
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag),
  addEventListener() {}, querySelector: () => null, querySelectorAll: () => [], documentElement: new Element("html"), body: new Element("body") };
globalThis.window = globalThis;
globalThis.location = { href: "http://console.test/acme/issues/ACME-2", origin: "http://console.test", pathname: "/acme/issues/ACME-2", search: "", hash: "" };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;
globalThis.fetch = (url, { method = "GET", body } = {}) => {
  calls.push([method, new URL(url, "http://console.test").pathname, ...(body ? [JSON.parse(body)] : [])]);
  return Promise.resolve({ status: answer ? 200 : 204, ok: true, headers: { get: () => null }, json: async () => answer });
};
const { issueFacts, sharedCard } = await import("../public/assets/lib/issue.js");
const { issueCan, mayMove } = await import("../public/assets/lib/issues.js");
const { subject } = await import("../public/assets/pages/org/issues.js");

const web = { id: "r1", slug: "web", viewerPermissions: ["issues.read", "issues.write", "issues.manage"], summary: {} };
const api = { id: "r2", slug: "api", viewerPermissions: ["issues.read", "issues.write"], summary: {} };
const docs = { id: "r3", slug: "docs", viewerPermissions: ["issues.read"], summary: {} };
const choices = { members: [{ userID: "u2", displayName: "Sam Lee" }, { userID: "u1", displayName: "Alice" }], repositories: [web, api, docs], labels: [], epics: [],
  agents: [{ id: "a1", name: "Builder" }, { id: "a2", name: "Old one", retiredAt: "2026-12-01T10:00:00Z" }] };
const issue = { id: "i2", identifier: "ACME-2", number: 2, kind: "issue", title: "Fix the footer", status: "todo", priority: "none", estimate: "none", assignee: null, blockedBy: [], labels: [],
  repository: web, createdAt: "2026-12-01T10:00:00Z", version: 1 };
// page is what the issue's page hands its parts, for a viewer who holds permissions on the issue itself.
const page = (permissions, changes = {}, repositories = choices.repositories) => {
  const refreshed = [];
  const shown = { ...issue, viewerPermissions: permissions, ...changes };
  const can = issueCan(() => false, repositories);
  return { org: { id: "o1", slug: "acme", name: "Acme" }, issue: shown, can: (p, other = shown) => can(p, other), choices: { ...choices, repositories }, path: "/orgs/acme/issues/2",
    fail: (err) => { throw err; }, refreshed, refresh: () => refreshed.push(true), save() {} };
};
// settled waits for the promises the clicks started.
const settled = () => new Promise((resolve) => setTimeout(resolve, 0));
const grants = [{ principalID: "a1", kind: "agent", displayName: "Builder", role: "editor" }, { principalID: "u2", kind: "user", displayName: "Sam Lee", role: "reader" }];
const manage = ["issues.read", "issues.write", "issues.manage"];

test("the Shared with card shows who holds the issue alone, and only who manages it shares it", async (t) => {
  const cases = [
    { name: "a manager", permissions: manage, grants, rows: ["BuilderEditor", "Sam LeeReader"], share: true, stops: ["Stop sharing with Builder", "Stop sharing with Sam Lee"] },
    { name: "a manager, shared with nobody", permissions: manage, grants: [], rows: [], share: true, stops: [], note: "Nobody by name. Whoever may read the issues of web reads it." },
    { name: "an editor", permissions: ["issues.read", "issues.write"], grants, rows: ["BuilderEditor", "Sam LeeReader"], share: false, stops: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const card = sharedCard(page(c.permissions, {}, []), c.grants);
      assert.deepEqual(byClass(card, "card-row").map(textOf), c.rows);
      assert.equal(!!buttonNamed(card, "Share"), c.share);
      assert.deepEqual(all(card).map((x) => x.getAttribute("aria-label")).filter((l) => l?.startsWith("Stop")), c.stops);
      assert.equal(byClass(card, "card-note").map(textOf).join(""), c.note || "");
    });
  }
  await t.test("a reader sees no card while it is shared with nobody", () => assert.equal(sharedCard(page(["issues.read"], {}, []), []), null));
});

test("Stop sharing takes the role back", async () => {
  calls = [];
  const p = page(manage);
  all(sharedCard(p, grants)).find((x) => x.getAttribute("aria-label") === "Stop sharing with Sam Lee").listeners.click();
  await settled();
  assert.deepEqual(calls, [["DELETE", "/v1/orgs/acme/issues/2/access/u2"]]);
  assert.equal(p.refreshed.length, 1);
});

test("Share gives a member or an agent a role on the issue", async () => {
  calls = [];
  const p = page(manage);
  buttonNamed(sharedCard(p, []), "Share").listeners.click();
  const dialog = document.body.children.at(-1);
  assert.equal(textOf(byClass(dialog, "dialog-title")[0]), "Share ACME-2");
  const [who, role] = all(dialog).filter((x) => x.tagName === "SELECT");
  assert.deepEqual(who.children.map(textOf), ["Choose someone", "Alice", "Builder (agent)", "Sam Lee"]);
  assert.deepEqual(role.children.map(textOf), ["Reader", "Editor"]);
  [who.value, role.value] = ["u2", "editor"];
  await all(dialog).find((x) => x.tagName === "FORM").listeners.submit({ preventDefault() {} });
  assert.deepEqual(calls, [["POST", "/v1/orgs/acme/issues/2/access", { principalID: "u2", role: "editor" }]]);
  assert.equal(p.refreshed.length, 1);
});

test("a role on the issue alone changes it, and moves it nowhere", async (t) => {
  const editor = { ...issue, viewerPermissions: ["issues.read", "issues.write"], repository: null };
  const cases = [
    { name: "an editor of the issue alone", issue: editor, writes: true, moves: [] },
    { name: "a reader of the issue alone", issue: { ...editor, viewerPermissions: ["issues.read"] }, writes: false, moves: [] },
    { name: "an editor of the issue who reads its repository", issue: { ...editor, repository: docs }, writes: true, moves: [] },
    { name: "a writer of its repository", issue: { ...editor, repository: api }, writes: true, moves: ["web", "api"] },
  ];
  const can = issueCan(() => false, choices.repositories);
  for (const c of cases) {
    await t.test(c.name, () => {
      assert.equal(can("issues.write", c.issue), c.writes);
      assert.deepEqual(choices.repositories.filter((r) => mayMove(can, c.issue, r)).map((r) => r.slug), c.moves);
    });
  }
});

test("an issue whose repository the viewer can't read says so", () => {
  const facts = issueFacts(page(["issues.read"], { repository: null }));
  assert.ok(facts.some((f) => f && textOf(f) === "RepositoryOne you can’t read"), facts.map(textOf).join(" | "));
});

test("whoever writes the issue comments on it, with a role on it alone too", async (t) => {
  const org = { slug: "acme", viewerPermissions: ["org.view", "org.read"], viewerIssuePermissions: ["issues.read"] };
  for (const [name, permissions, post] of [["an editor", ["issues.read", "issues.write"], true], ["a reader", ["issues.read"], false]]) {
    await t.test(name, async () => {
      answer = { ...issue, viewerPermissions: permissions };
      const conversation = await subject({ org, can: () => false, sub: "ACME-2" });
      answer = null;
      assert.deepEqual([conversation.post, conversation.moderate], [post, false]);
    });
  }
});
