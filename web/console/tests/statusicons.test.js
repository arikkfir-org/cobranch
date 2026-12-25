// Tests of the status icons before links to issues and branches (lib/statusicons.js): which lists the page reads their
// statuses from, what a read of those lists says of each, how each icon draws, and that an icon on the page follows
// its issue or its branch as its status changes. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h, lib/icons.js's icon and lib/statusicons.js use. It is on the
// page until a test takes it off.
class Element {
  constructor(tagName) {
    const style = new Map();
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", innerHTML: "", children: [], attributes: new Map(), dataset: {}, isConnected: true,
      style: { setProperty: (k, v) => style.set(k, v), getPropertyValue: (k) => style.get(k) ?? "" } });
    this.classList = { add: (...names) => { this.className += " " + names.join(" "); } };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
}

globalThis.document = { hidden: false, getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {} };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme/website");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = globalThis.sessionStorage = { getItem: () => null, setItem() {}, removeItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

// The API: organization beta's issues, by the numbers a filter names, and the branches of its repository web, each
// answered at once, then once they change. Its repository secret refuses the viewer, and untagged answers no ETag.
// Every other list is not found.
let branches = [], branchesVersion = 1, branchesChanged = () => {};
let issues = {}, issuesVersion = 1, issuesChanged = () => {};
const asked = [];
const json = (status, data, etag) => ({ ok: status < 300, status, headers: { get: (k) => k === "ETag" ? etag : null }, json: async () => data });
globalThis.fetch = async (url, { headers }) => {
  const address = new URL(url);
  const path = address.pathname.split("/v1")[1];
  asked.push(path);
  if (path === "/orgs/beta/repos/web/branches") {
    if (headers["If-None-Match"] === String(branchesVersion)) await new Promise((resolve) => { branchesChanged = resolve; });
    return json(200, { branches }, String(branchesVersion));
  }
  if (path === "/orgs/beta/issues") {
    if (headers["If-None-Match"] === String(issuesVersion)) await new Promise((resolve) => { issuesChanged = resolve; });
    const numbers = JSON.parse(address.searchParams.get("filter")).conditions[0].values.map(Number);
    return json(200, { issues: numbers.filter((n) => issues[n]).map((n) => ({ number: n, status: issues[n] })) }, String(issuesVersion));
  }
  if (path === "/orgs/beta/repos/secret/branches") return json(403, { title: "Forbidden" });
  if (path === "/orgs/beta/repos/untagged/branches") return json(200, { branches: [{ name: "five", status: "ready" }] }, null);
  return json(404, { title: "Not Found" });
};
const { setConfig } = await import("../public/assets/lib/state.js");
setConfig({ restURL: "https://api.test" });
const { archivedBranch, branchIcon, issueIcon, issueStatuses, listsOf, statusesOf } = await import("../public/assets/lib/statusicons.js");

test("listsOf reads an organization's issues by their numbers and a repository's branches whole", () => {
  const filterOf = (path) => {
    const url = new URL(path, "http://api.test");
    return { path: url.pathname, values: JSON.parse(url.searchParams.get("filter")).conditions[0].values, limit: url.searchParams.get("limit") };
  };
  const issues = listsOf("issues acme", [], ["42", "7", "42"]);
  assert.deepEqual(issues.map(([path, keys]) => [filterOf(path), keys]),
    [[{ path: "/orgs/acme/issues", values: ["7", "42"], limit: "2" }, ["issue acme 7", "issue acme 42"]]], "the numbers, in order, once each");
  const many = listsOf("issues acme", [], Array.from({ length: 150 }, (_, n) => String(n + 1)));
  assert.deepEqual(many.map(([path]) => filterOf(path).limit), ["100", "50"], "a hundred numbers at most in each list");
  assert.deepEqual(listsOf("branches acme/website", ["branch branches acme/website main", "branch branches acme/website main", "branch branches acme/website fix"], []),
    [["/orgs/acme/repos/website/branches", ["branch branches acme/website main", "branch branches acme/website fix"]]], "one list for the repository's branches");
});

test("statusesOf says each subject's status as its list holds it", () => {
  const issues = statusesOf("issues acme", ["issue acme 7", "issue acme 42"], { issues: [{ number: 7, status: "in_review" }, { number: 9, status: "todo" }] });
  assert.deepEqual([...issues], [["issue acme 7", issueStatuses.in_review], ["issue acme 9", issueStatuses.todo], ["issue acme 42", null]],
    "an issue the list doesn't hold, gone or hidden, shows none");
  const scope = "branches acme/website";
  const branches = statusesOf(scope, [`branch ${scope} main`, `branch ${scope} gone`], { branches: [
    { name: "main" },
    { name: "fix", status: "ready", autoMerge: { queue: { position: 1 } } },
    { name: "done", status: "merged" },
    { name: "old", status: "blocked" },
  ] });
  assert.deepEqual(Object.fromEntries(branches), {
    [`branch ${scope} main`]: { word: null, tone: "neutral" },
    [`branch ${scope} fix`]: { word: "In queue", tone: "info" },
    [`branch ${scope} done`]: { word: "Merged", tone: "merged" },
    [`branch ${scope} old`]: { word: "Blocked", tone: "danger" },
    [`branch ${scope} gone`]: archivedBranch,
  }, "main has no status, a Ready branch in the queue shows In queue, and one no live branch holds shows Archived");
  assert.deepEqual(archivedBranch, { word: "Archived", tone: "merged" }, "an archived branch shows as a merged one does");
});

test("an icon says its status, and names what the page follows it by", () => {
  const branch = (name) => ({ statusScope: "branches acme/website", statusKey: "branch branches acme/website " + name });
  const cases = [
    { name: "an issue by its number", el: issueIcon("acme", { number: 42, status: "in_progress" }), kind: "issue", label: "In progress", tone: "tone-info",
      data: { statusScope: "issues acme", statusKey: "issue acme 42", statusShown: "In progress info", statusNumber: "42" } },
    { name: "an issue by its identifier, before its list is read", el: issueIcon("acme", { identifier: "ACME-7" }), kind: "issue", label: null, tone: null,
      data: { statusScope: "issues acme", statusKey: "issue acme 7", statusShown: "", statusNumber: "7" } },
    { name: "a branch in the merge queue", el: branchIcon("acme", "website", { name: "fix", status: "ready", autoMerge: { queue: { position: 2 } } }), kind: "branch",
      label: "In queue", tone: "tone-info", data: { ...branch("fix"), statusShown: "In queue info" } },
    { name: "a branch before its list is read", el: branchIcon("acme", "website", { name: "new" }), kind: "branch", label: null, tone: "tone-neutral",
      data: { ...branch("new"), statusShown: "" } },
    { name: "a merged branch", el: branchIcon("acme", "website", { name: "done", status: "merged" }), kind: "branch", label: "Merged", tone: "tone-merged",
      data: { ...branch("done"), statusShown: "Merged merged" } },
    { name: "an archived branch, which stays as it is", el: branchIcon("acme", "website", { name: "old", archived: true }), kind: "branch", label: "Archived",
      tone: "tone-merged", data: {} },
    { name: "an issue number past what an issue has", el: issueIcon("acme", { number: 2 ** 31 }), kind: "issue", label: null, tone: null, data: {} },
  ];
  for (const c of cases) {
    const classes = c.el.className.split(" ").filter(Boolean);
    assert.equal(classes.includes("status-icon"), c.kind === "issue", c.name + ": an issue's Status icon, or a branch's icon");
    assert.equal(c.el.getAttribute("aria-label"), c.label, c.name + ": its word");
    assert.equal(classes.find((name) => name.startsWith("tone-")) ?? null, c.tone, c.name + ": its tone");
    assert.deepEqual({ ...c.el.dataset }, c.data, c.name + ": what the page follows it by");
  }
});

// shown is what an icon shows: its tone, and its word.
const shown = (el) => [el.className.split(" ").find((name) => name.startsWith("tone-")) ?? null, el.getAttribute("aria-label")];
const settled = () => new Promise((resolve) => setTimeout(resolve, 20));
const changeBranches = (next) => {
  branches = next;
  branchesVersion++;
  branchesChanged();
  return settled();
};
const changeIssues = (next) => {
  issues = next;
  issuesVersion++;
  issuesChanged();
  return settled();
};
const asks = (path) => asked.filter((p) => p === path).length;
// drawnIcons are the icons the tests below drew, which the last of them takes off the page.
const drawnIcons = [];
const drawnIcon = (el) => {
  drawnIcons.push(el);
  return el;
};

test("a branch's icon follows its status, and only the icons whose status changed draw again", async () => {
  branches = [{ name: "main" }, { name: "fix", status: "processing" }];
  const fix = drawnIcon(branchIcon("beta", "web", { name: "fix" }));
  const main = drawnIcon(branchIcon("beta", "web", { name: "main" }));
  const gone = drawnIcon(branchIcon("beta", "web", { name: "gone", status: "ready" }));
  assert.deepEqual(shown(fix), ["tone-neutral", null], "grey before the list is read");
  assert.deepEqual(shown(gone), ["tone-success", "Ready"], "as the page read it, before the list is read");
  await settled();
  assert.deepEqual(shown(fix), ["tone-info", "Processing"]);
  assert.deepEqual(shown(main), ["tone-neutral", null], "main has no status");
  assert.deepEqual(shown(gone), ["tone-merged", "Archived"], "a branch the list doesn't hold was archived");
  main.innerHTML = "as drawn";
  await changeBranches([{ name: "main" }, { name: "fix", status: "ready" }]);
  assert.deepEqual(shown(fix), ["tone-success", "Ready"], "the same element, drawn again in place");
  assert.equal(main.innerHTML, "as drawn", "an icon whose status didn't change isn't drawn again");
  assert.deepEqual(shown(drawnIcon(branchIcon("beta", "web", { name: "fix", status: "processing" }))), ["tone-success", "Ready"],
    "an icon drawn later shows the status read last, at once");
  await changeBranches([{ name: "main" }]);
  assert.deepEqual(shown(fix), ["tone-merged", "Archived"]);
  assert.equal(asks("/orgs/beta/repos/web/branches"), 4, "one read, then one after each answer, which waits for the next change");
});

test("a branch pushed since the list was read is read again at once", async () => {
  branches = [{ name: "main" }, { name: "new", status: "blocked" }];
  branchesVersion++; // the branch is pushed, and the read that waits on the list hasn't answered yet
  const before = asks("/orgs/beta/repos/web/branches");
  const pushed = drawnIcon(branchIcon("beta", "web", { name: "new" }));
  await settled();
  assert.deepEqual(shown(pushed), ["tone-danger", "Blocked"], "not shown as archived");
  assert.equal(asks("/orgs/beta/repos/web/branches"), before + 2, "a read that answers at once, then one that waits");
});

test("an issue's icon follows its status, and goes once the issue does", async () => {
  issues = { 7: "in_review", 42: "in_progress" };
  const seven = drawnIcon(issueIcon("beta", { number: 7 }));
  const fortyTwo = drawnIcon(issueIcon("beta", { identifier: "BETA-42" }));
  assert.deepEqual(shown(fortyTwo), [null, null], "blank before the list is read");
  await settled();
  assert.deepEqual(shown(seven), ["tone-warning", "In review"]);
  assert.deepEqual(shown(fortyTwo), ["tone-info", "In progress"]);
  assert.ok(fortyTwo.className.includes("icon-spin"), "In progress spins");
  assert.equal(asks("/orgs/beta/issues"), 2, "one list for the organization's issues: a read, then one that waits");
  await changeIssues({ 7: "merged" });
  assert.deepEqual(shown(seven), ["tone-success", "Merged"]);
  assert.deepEqual(shown(fortyTwo), [null, null], "an issue gone, or hidden from the viewer, shows none");
  assert.ok(!fortyTwo.className.includes("icon-spin"), "a blank icon doesn't spin");
});

test("a repository the viewer may not read is asked once, and its icons stay as they are", async () => {
  drawnIcon(branchIcon("beta", "secret", { name: "x" }));
  await settled();
  const x = drawnIcon(branchIcon("beta", "secret", { name: "x", status: "ready" }));
  await settled();
  assert.deepEqual(shown(x), ["tone-success", "Ready"]);
  assert.equal(asks("/orgs/beta/repos/secret/branches"), 1);
});

test("a list without an ETag is read once, since it can't be waited on", async () => {
  const five = drawnIcon(branchIcon("beta", "untagged", { name: "five" }));
  await settled();
  await settled();
  assert.deepEqual(shown(five), ["tone-success", "Ready"]);
  assert.equal(asks("/orgs/beta/repos/untagged/branches"), 1);
});

test("a list is no longer asked for once its icons left the page", async () => {
  drawnIcons.forEach((el) => { el.isConnected = false; });
  await changeBranches(branches);
  await changeIssues(issues);
  const before = asked.length;
  await changeBranches(branches);
  await changeIssues(issues);
  assert.equal(asked.length, before);
});
