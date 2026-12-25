// Tests of the status icons before links to issues and branches (lib/statusicons.js): which lists the page reads their
// statuses from, what a read of those lists says of each, and how each icon draws. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/icons.js's icon use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", innerHTML: "", children: [], attributes: new Map(), dataset: {}, style: { setProperty() {} } });
    this.classList = { add: (...names) => { this.className += " " + names.join(" "); } };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {}, querySelectorAll: () => [] };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme/website");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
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
