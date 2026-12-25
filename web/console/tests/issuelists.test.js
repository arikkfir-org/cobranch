// Tests of what the Console asks the API for its lists of issues (lib/issues.js issuesPath): the path of a list and of
// its counts, as the sidebar reads them. The views' own reads are in issueviews.test.js. Run with
// `node --test web/console/tests/`.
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
const { issuesPath, openFilter } = await import("../public/assets/lib/issues.js");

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
    { name: "the counts, always by status", options: { groups: true, groupBy: "assignee" },
      want: { path: "/orgs/acme/issues/groups", conditions: null, query: { groupBy: "status" } } },
    { name: "the open ones' counts, about a repository", options: { groups: true, filter: openFilter, repository: "r1" },
      want: { path: "/orgs/acme/issues/groups", conditions: [open], query: { groupBy: "status", repository: "r1" } } },
  ];
  for (const { name, options, want } of tt) assert.deepEqual(asked(issuesPath(org, options)), want, name);
});
