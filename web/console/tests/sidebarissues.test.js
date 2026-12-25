// Tests of the issues under Issues in the sidebar (pages/org/issues.js nav.items, lib/sidebar.js subItemsOf,
// lib/issues.js sidebarIssuePaths and sidebarIssueOrder): what the sidebar asks the API for, and which five issues it
// shows, in which order. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/sidebar.js, lib/issues.js and what they import make a few elements as they load, which this test doesn't look at.
const element = () => ({ children: [], style: { setProperty() {} }, classList: { add() {}, toggle() {} }, setAttribute() {}, addEventListener() {}, append() {} });
globalThis.document = { getElementById: () => null, createElement: element, createElementNS: element, addEventListener() {} };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { sidebarIssueOrder, sidebarIssuePaths } = await import("../public/assets/lib/issues.js");
const { subItemsOf } = await import("../public/assets/lib/sidebar.js");
const { nav } = await import("../public/assets/pages/org/issues.js");

const org = { slug: "acme", viewerPermissions: ["org.read", "issues.read"] };

// conditions are the conditions of the filter a path asks for, with its limit.
function conditions(path) {
  const url = new URL(path, "http://api.test");
  return { path: url.pathname, conditions: JSON.parse(url.searchParams.get("filter")).conditions, limit: url.searchParams.get("limit") };
}

test("sidebarIssuePaths", async (t) => {
  const newest = { path: "/orgs/acme/issues", limit: "5",
    conditions: [{ property: "status", operator: "none_of", values: ["merged", "delivered", "canceled", "duplicate"] }] };
  const cases = [
    { name: "no issue opened", visited: [], want: [newest] },
    { name: "issues opened, by their numbers", visited: ["42", "7"],
      want: [newest, { path: "/orgs/acme/issues", limit: "2", conditions: [{ property: "identifier", operator: "any_of", values: ["42", "7"] }] }] },
    { name: "keys that are no issue's number left out", visited: ["0", "x", "042", "2147483648", "9"],
      want: [newest, { path: "/orgs/acme/issues", limit: "1", conditions: [{ property: "identifier", operator: "any_of", values: ["9"] }] }] },
    { name: "only keys that are no issue's number", visited: ["x"], want: [newest] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(sidebarIssuePaths(org, c.visited).map(conditions), c.want));
  }
});

// issue is an issue as the sidebar holds it: its number, status and the minute of the hour it last changed.
const issue = (number, status, minute) => ({ key: String(number), label: "ACME-" + number + " Issue", status,
  updatedAt: "2026-12-25T12:" + String(minute).padStart(2, "0") + ":00" + (minute % 2 ? ".5" : ".123456") + "Z" });
const keys = (items) => items.map((i) => i.key);

test("sidebarIssueOrder", async (t) => {
  const cases = [
    { name: "open before closed, Merged closed", issues: [issue(1, "merged", 50), issue(2, "backlog", 10), issue(3, "delivered", 40), issue(4, "in_review", 5)],
      want: ["2", "4", "1", "3"] },
    { name: "the latest change first, whatever its fraction of a second", issues: [issue(1, "todo", 1), issue(2, "todo", 3), issue(3, "todo", 2)],
      want: ["2", "3", "1"] },
    { name: "each closed status alike", issues: [issue(1, "canceled", 1), issue(2, "duplicate", 2), issue(3, "delivered", 3)], want: ["3", "2", "1"] },
    { name: "a time not known last", issues: [{ key: "1", status: "todo" }, issue(2, "todo", 0)], want: ["2", "1"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(keys(c.issues.toSorted(sidebarIssueOrder)), c.want));
  }
});

test("subItemsOf", async (t) => {
  // Issues ACME-1 to ACME-4 last changed at the same minute.
  const same = (number, status) => issue(number, status, 30);
  const cases = [
    { name: "nothing read yet: those opened, in the order of visits", entry: undefined, visited: [same(3, "todo"), same(1, "todo")], want: ["3", "1"] },
    { name: "five at most, open first, the latest change first", entry: { items: [issue(1, "todo", 1), issue(2, "merged", 59), issue(3, "todo", 3),
      issue(4, "todo", 4), issue(5, "todo", 5), issue(6, "todo", 6)], sought: [], itemOrder: sidebarIssueOrder }, visited: [], want: ["6", "5", "4", "3", "1"] },
    { name: "a tie goes to the issue opened last", entry: { items: [same(1, "todo"), same(2, "todo"), same(3, "todo")], sought: ["2", "3"],
      itemOrder: sidebarIssueOrder }, visited: [same(2, "todo"), same(3, "todo")], want: ["2", "3", "1"] },
    { name: "an issue opened takes its status as read now", entry: { items: [same(1, "delivered"), same(2, "todo")], sought: ["1"],
      itemOrder: sidebarIssueOrder }, visited: [same(1, "todo")], want: ["2", "1"] },
    { name: "an issue looked for and not found is gone", entry: { items: [same(2, "todo")], sought: ["1"], itemOrder: sidebarIssueOrder },
      visited: [same(1, "todo")], want: ["2"] },
    { name: "an issue opened since the read stays", entry: { items: [issue(2, "todo", 1)], sought: [], itemOrder: sidebarIssueOrder },
      visited: [issue(1, "todo", 2)], want: ["1", "2"] },
    { name: "a section with no order keeps those opened first", entry: { items: [same(1, "todo"), same(2, "todo")] }, visited: [same(2, "todo")],
      want: ["2", "1"] },
    { name: "a section that reads all its items drops one gone", entry: { items: [same(1, "todo")], whole: true }, visited: [same(2, "todo")], want: ["1"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(keys(subItemsOf(c.entry, c.visited)), c.want));
  }
});

// views are the organization's views as the API lists them: the built-in ones, a pinned view and one that isn't, and a
// pinned board.
const views = [{ id: "all", name: "All issues", builtIn: true, definition: { layout: "table" } }, { id: "board", name: "Board", builtIn: true, definition: { layout: "board" } },
  { id: "mine", name: "My issues", builtIn: true, definition: { layout: "table" } }, { id: "epics", name: "Epics", builtIn: true, definition: { layout: "table" } }, { id: "v2", name: "Triage", pinned: true, definition: { layout: "table" } },
  { id: "v1", name: "Bugs", pinned: true, definition: { layout: "table" } }, { id: "v3", name: "Old", pinned: false, definition: { layout: "table" } },
  { id: "v4", name: "Lanes", pinned: true, definition: { layout: "board" } }];

// answering stands in for the API: it answers each list of issues it is asked for with the issues that answers maps
// its filter's first property to, the counts with 3 open issues, each with an ETag that names what it answered, and the
// views with views.
function answering(answers) {
  const asked = [];
  globalThis.fetch = async (url) => {
    const u = new URL(url, "http://api.test");
    asked.push(u.pathname);
    if (u.pathname.endsWith("/issue-views")) return { status: 200, ok: true, headers: { get: () => null }, json: async () => ({ views }) };
    const filter = JSON.parse(u.searchParams.get("filter"));
    const data = u.pathname.endsWith("/groups") ? { count: 3, groups: [] } : { issues: answers[filter.conditions[0].property] };
    return { status: 200, ok: true, headers: { get: () => '"' + filter.conditions[0].property + '"' }, json: async () => data };
  };
  return asked;
}

test("nav.items of Issues", async (t) => {
  // listed is an issue as the API lists it.
  const listed = (number, status) => ({ number, identifier: "ACME-" + number, title: "Issue " + number, status, updatedAt: "2026-12-25T12:00:00Z" });
  const cases = [
    { name: "nothing opened: the count and the newest open issues", visited: [], answers: { status: [listed(5, "todo")] },
      want: { asked: ["/v1/orgs/acme/issue-views", "/v1/orgs/acme/issues", "/v1/orgs/acme/issues/groups"], items: [["5", "todo"]], sought: [], tags: ['"status"', '"status"'] } },
    { name: "the issues opened too, once each", visited: ["2", "5"], answers: { status: [listed(5, "todo")], identifier: [listed(5, "todo"), listed(2, "merged")] },
      want: { asked: ["/v1/orgs/acme/issue-views", "/v1/orgs/acme/issues", "/v1/orgs/acme/issues", "/v1/orgs/acme/issues/groups"], items: [["5", "todo"], ["2", "merged"]],
        sought: ["2", "5"], tags: ['"status"', '"status"', '"identifier"'] } },
    { name: "a visitor: no views", org: { slug: "acme", viewerPermissions: [] }, visited: [], answers: { status: [listed(5, "todo")] },
      want: { asked: ["/v1/orgs/acme/issues", "/v1/orgs/acme/issues/groups"], items: [["5", "todo"]], sought: [], tags: ['"status"', '"status"'], leading: [] } },
  ];
  // leading are the views over the issues for a signed-out member: All issues, Board and Epics, then those they pinned by
  // name; My issues needs a viewer.
  const leading = [["view-all", "All issues", "layers", "https://cobranch.test/acme/issues"],
    ["view-board", "Board", "kanban", "https://cobranch.test/acme/issues/views/board"], ["view-epics", "Epics", "boxes", "https://cobranch.test/acme/issues/views/epics"], ["view-v1", "Bugs", "pin", "https://cobranch.test/acme/issues/views/v1"],
    ["view-v4", "Lanes", "pin", "https://cobranch.test/acme/issues/views/v4"], ["view-v2", "Triage", "pin", "https://cobranch.test/acme/issues/views/v2"]];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const asked = answering(c.answers);
      const r = await nav.items({ org: c.org || org, visited: c.visited });
      assert.deepEqual({ asked: asked.toSorted(), count: r.count, items: r.items.map((i) => [i.key, i.status]), sought: r.sought, tags: r.follow.map(([, tag]) => tag),
        leading: r.leading.map((i) => [i.key, i.label, i.icon, new URL(i.href, location.href).href]) }, { leading, ...c.want, count: 3 });
      assert.ok(r.leading.every((i) => i.exact));
      assert.equal(nav.itemOrder, sidebarIssueOrder);
    });
  }
});
