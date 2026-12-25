// Tests of what the Console asks the API for its issue lists (lib/issues.js): the path of a list and of its counts, what
// a list reads of its address, the filter each tab and each of the list's filters makes, and how the counts by status
// split into open and closed. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/issues.js and what it imports make a few elements as they load, which this test doesn't look at.
const element = () => ({ children: [], style: { setProperty() {} }, setAttribute() {}, addEventListener() {}, append() {} });
globalThis.document = { getElementById: () => null, createElement: element, addEventListener() {} };
globalThis.window = globalThis;
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { countsOf, issuesPath, listQuery, openFilter, paramsOf } = await import("../public/assets/lib/issues.js");

const org = { slug: "acme" };
const closed = ["delivered", "canceled", "duplicate"];
const open = { property: "status", operator: "none_of", values: closed };

// asked is a path's parts: its path, its filter's conditions, and its other parameters.
function asked(path) {
  const url = new URL(path, "http://api.test");
  const { filter, ...query } = Object.fromEntries(url.searchParams);
  return { path: url.pathname, conditions: filter ? JSON.parse(filter).conditions : null, query };
}

test("issuesPath", () => {
  const tt = [
    { name: "every issue", options: undefined, want: { path: "/orgs/acme/issues", conditions: null, query: {} } },
    { name: "a filter without conditions", options: { filter: { conditions: [] } }, want: { path: "/orgs/acme/issues", conditions: null, query: {} } },
    { name: "the open ones", options: { filter: openFilter, limit: "100" }, want: { path: "/orgs/acme/issues", conditions: [open], query: { limit: "100" } } },
    { name: "a text with the characters an address reserves", options: { filter: { conditions: [{ property: "text", operator: "contains", values: ["a&b=c #1 ?+%"] }] } },
      want: { path: "/orgs/acme/issues", conditions: [{ property: "text", operator: "contains", values: ["a&b=c #1 ?+%"] }], query: {} } },
    { name: "the counts by status", options: { groups: true }, want: { path: "/orgs/acme/issues/groups", conditions: null, query: { groupBy: "status" } } },
    { name: "the counts, always by status, which countsOf reads", options: { groups: true, groupBy: "assignee" },
      want: { path: "/orgs/acme/issues/groups", conditions: null, query: { groupBy: "status" } } },
    { name: "the open ones' counts, about a repository", options: { groups: true, filter: openFilter, repository: "r1" },
      want: { path: "/orgs/acme/issues/groups", conditions: [open], query: { groupBy: "status", repository: "r1" } } },
  ];
  for (const { name, options, want } of tt) assert.deepEqual(asked(issuesPath(org, options)), want, name);
});

test("paramsOf", () => {
  const all = {};
  const tt = [
    { name: "an address without a query", search: "", want: {} },
    { name: "every filter", search: "?state=all&repository=r2&assignee=u1&label=l1&q=log+in",
      want: { state: "all", repository: "r2", assignee: "u1", label: "l1", q: "log in" } },
    { name: "a text between spaces", search: "?q=%20log+in%20", want: { q: "log in" } },
    { name: "a text of spaces alone, which is none", search: "?state=closed&q=%20", want: { state: "closed" } },
    { name: "an empty text", search: "?q=", want: {} },
    { name: "a repository's own list", list: { repository: { id: "r1" } }, search: "?repository=r2&q=login", want: { q: "login" } },
  ];
  for (const { name, list = all, search, want } of tt) {
    globalThis.location = { search };
    assert.deepEqual(Object.fromEntries(paramsOf(list)), want, name);
  }
});

test("listQuery", () => {
  const all = { org, names: ["repository", "assignee", "label", "q"] };
  const website = { org, repository: { id: "r1" }, names: ["assignee", "label", "q"] };
  const page = { limit: "100" };
  const tt = [
    { name: "open, the first tab", params: "", conditions: [open], query: page },
    { name: "closed", params: "state=closed", conditions: [{ property: "status", operator: "any_of", values: closed }], query: page },
    { name: "all", params: "state=all", conditions: null, query: page },
    { name: "a tab there isn't", params: "state=merged", conditions: [open], query: page },
    { name: "about a repository", params: "state=all&repository=r2", conditions: [{ property: "repository", operator: "is", values: ["r2"] }], query: page },
    { name: "about no repository", params: "state=all&repository=none", conditions: [{ property: "repository", operator: "is_not_set" }], query: page },
    { name: "nobody's", params: "state=all&assignee=none", conditions: [{ property: "assignee", operator: "is_not_set" }], query: page },
    { name: "with a label", params: "state=all&label=l1", conditions: [{ property: "labels", operator: "is", values: ["l1"] }], query: page },
    { name: "by a text", params: "state=all&q=log+in", conditions: [{ property: "text", operator: "contains", values: ["log in"] }], query: page },
    { name: "every filter at once", params: "repository=r2&assignee=u1&label=l1&q=login", conditions: [open, { property: "repository", operator: "is", values: ["r2"] },
      { property: "assignee", operator: "is", values: ["u1"] }, { property: "labels", operator: "is", values: ["l1"] },
      { property: "text", operator: "contains", values: ["login"] }], query: page },
    { name: "a repository's own list, which filters by no other", list: website, params: "repository=r2&assignee=u1",
      conditions: [open, { property: "assignee", operator: "is", values: ["u1"] }], query: { ...page, repository: "r1" } },
    { name: "the counts, whatever the tab", params: "state=closed&assignee=u1", groups: true,
      conditions: [{ property: "assignee", operator: "is", values: ["u1"] }], query: { groupBy: "status" } },
    { name: "the counts of a repository's own list", list: website, params: "", groups: true, conditions: null, query: { groupBy: "status", repository: "r1" } },
  ];
  for (const { name, list = all, params, groups = false, conditions, query } of tt) {
    assert.deepEqual(asked(listQuery(list, new URLSearchParams(params), { groups })), { path: "/orgs/acme/issues" + (groups ? "/groups" : ""), conditions, query }, name);
  }
});

test("countsOf", () => {
  const tt = [
    { name: "no issue", groups: [], want: { openCount: 0, closedCount: 0 } },
    { name: "open ones alone, merged among them", groups: [["todo", 2], ["merged", 1]], want: { openCount: 3, closedCount: 0 } },
    { name: "closed ones alone, in each status that closes", groups: [["delivered", 4], ["canceled", 2], ["duplicate", 1]], want: { openCount: 0, closedCount: 7 } },
    { name: "both", groups: [["backlog", 1], ["in_review", 2], ["delivered", 3], ["duplicate", 1]], want: { openCount: 3, closedCount: 4 } },
  ];
  for (const { name, groups, want } of tt) {
    const answer = { count: groups.reduce((sum, [, count]) => sum + count, 0), groupBy: ["status"], groups: groups.map(([value, count]) => ({ value, count })) };
    assert.deepEqual(countsOf(answer), want, name);
  }
});
