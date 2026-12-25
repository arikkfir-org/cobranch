// Tests of the issues table's views (lib/issueviews.js): a view's definition as the address changes it, what the
// address and a save hold of a change, the API's paths the table reads, the words of its chips and buttons, the groups
// it shows with empty ones, and how clicks and keys select its rows and move its columns. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/issueviews.js and what it imports make a few elements as they load, which this test doesn't look at.
const element = () => ({ children: [], style: { setProperty() {} }, classList: { add() {}, toggle() {} }, setAttribute() {}, addEventListener() {}, append() {} });
globalThis.document = { getElementById: () => null, createElement: element, createElementNS: element, addEventListener() {} };
globalThis.window = globalThis;
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
globalThis.setInterval = () => 0;
const { changedParts, changesOf, conditionOf, conditionWords, defaultProperties, editedCondition, filterParams, groupsPath, groupWords, issueNumber, leafPath, movedProperty, movedSelection, operatorOf,
  patchOf, savedDefinition, selectedAfter, shownDefinition, shownGroups, sortWords, toggledProperty, viewAddress } = await import("../public/assets/lib/issueviews.js");

const org = { slug: "acme" };
const saved = savedDefinition({ definition: { groupBy: ["status"], sort: ["-priority"] } });
const closed = { property: "status", operator: "none_of", values: ["delivered", "canceled"] };
const choices = {
  members: [{ userID: "u1", displayName: "bea" }, { userID: "u2", displayName: "Al" }],
  agents: [{ id: "a1", name: "Builder" }],
  labels: [{ id: "l1", name: "bug" }, { id: "l2", name: "Api" }],
  repositories: [{ id: "r1", slug: "web", name: "web" }, { id: "r2", slug: "api", name: "api" }],
};

test("savedDefinition", () => {
  const tt = [
    { name: "nothing saved: every issue, ungrouped, newest first, the default columns, separate grids",
      view: { definition: {} },
      want: { filter: { match: "all", conditions: [] }, groupBy: [], sort: [], properties: defaultProperties, groupLayout: "grids", emptyGroupsShown: false } },
    { name: "a view that says it all",
      view: { definition: { filter: { match: "any", conditions: [closed] }, groupBy: ["assignee", "status"], sort: ["estimate"], properties: ["status"], groupLayout: "tree", emptyGroupsShown: true } },
      want: { filter: { match: "any", conditions: [closed] }, groupBy: ["assignee", "status"], sort: ["estimate"], properties: ["status"], groupLayout: "tree", emptyGroupsShown: true } },
  ];
  for (const { name, view, want } of tt) assert.deepEqual(savedDefinition(view), want, name);
});

test("shownDefinition", () => {
  const tt = [
    { name: "no params: the view as saved", params: "", want: saved },
    { name: "each part the address changes", params: "filter=" + encodeURIComponent(JSON.stringify({ match: "any", conditions: [closed] })) +
      "&groupBy=assignee,labels&sort=title,-created&properties=status,labels&groupLayout=tree&emptyGroups=true",
      want: { filter: { match: "any", conditions: [closed] }, groupBy: ["assignee", "labels"], sort: ["title", "-created"], properties: ["status", "labels"],
        groupLayout: "tree", emptyGroupsShown: true } },
    { name: "no grouping and no sort, which the address says with empty params", params: "groupBy=&sort=",
      want: { ...saved, groupBy: [], sort: [] } },
    { name: "what isn't a part leaves the view's: a broken filter, unknown names, a third grouping, a fourth sort, an unknown layout",
      params: "filter=%7Bnope&groupBy=status,height,labels,priority&sort=-priority,title,height,created,updated&groupLayout=board&emptyGroups=maybe",
      want: { ...saved, groupBy: ["status", "labels"], sort: ["-priority", "title", "created"] } },
    { name: "a filter keeps the conditions the API takes: a known property with one of its operators, a search's text; none without values holds an empty list",
      params: "filter=" + encodeURIComponent(JSON.stringify({ conditions: [{ property: "state", operator: "is", values: ["todo"] }, { property: "constructor", operator: "is" },
        { property: "created", operator: "is", values: ["2026-12-01T00:00:00Z"] }, { property: "status", operator: "any_of", values: ["todo", "backlog"] },
        { property: "labels", operator: "is_set" }, { property: "text", operator: "contains", values: ["footer"] },
        { property: "branches", operator: "any_of", values: ["b1"] }] })),
      want: { ...saved, filter: { match: "all", conditions: [{ property: "status", operator: "any_of", values: ["todo", "backlog"] },
        { property: "labels", operator: "is_set", values: [] }, { property: "text", operator: "contains", values: ["footer"] },
        { property: "branches", operator: "any_of", values: ["b1"] }] } } },
  ];
  for (const { name, params, want } of tt) assert.deepEqual(shownDefinition(saved, new URLSearchParams(params)), want, name);
});

test("issueNumber", () => {
  const tt = [["ACME-42", "42"], ["42", "42"], [" ACME-42 ", "42"], ["ACME-", undefined], ["login", undefined], ["ACME-42x", undefined], ["", undefined], [null, undefined]];
  for (const [value, want] of tt) assert.equal(issueNumber(value), want, String(value));
});

test("viewAddress keeps the issue the side panel shows", () => {
  const tt = [
    { name: "the view as saved, as Reset shows it", params: undefined, want: "/acme/issues?issue=ACME-42", alone: "/acme/issues" },
    { name: "a search, as Save keeps it", params: new URLSearchParams({ q: "login" }), want: "/acme/issues?q=login&issue=ACME-42", alone: "/acme/issues?q=login" },
    { name: "a change of the view", params: changesOf(saved, { ...saved, sort: [] }), want: "/acme/issues?sort=&issue=ACME-42", alone: "/acme/issues?sort=" },
  ];
  for (const { name, params, want, alone } of tt) {
    assert.equal(viewAddress("/acme/issues", "ACME-42", params), want, name);
    assert.equal(viewAddress("/acme/issues", null, params), alone, name + ", with no issue");
  }
});

test("changesOf, changedParts and patchOf", () => {
  const tt = [
    { name: "the view as saved", shown: saved, q: "", want: { params: "", parts: [], patch: {} } },
    { name: "the search alone isn't a change", shown: saved, q: "login", want: { params: "q=login", parts: [], patch: {} } },
    { name: "grouped by two, sorted by none, drawn as a tree", shown: { ...saved, groupBy: ["status", "assignee"], sort: [], groupLayout: "tree" }, q: "",
      want: { params: "groupBy=status%2Cassignee&sort=&groupLayout=tree", parts: ["groupBy", "sort", "groupLayout"],
        patch: { groupBy: ["status", "assignee"], sort: [], groupLayout: "tree" } } },
    { name: "a condition and empty groups", shown: { ...saved, filter: { match: "all", conditions: [closed] }, emptyGroupsShown: true }, q: "",
      want: { params: "filter=" + encodeURIComponent(JSON.stringify({ match: "all", conditions: [closed] })).replace(/%20/g, "+") + "&emptyGroups=true",
        parts: ["filter", "emptyGroupsShown"], patch: { filter: { match: "all", conditions: [closed] }, emptyGroupsShown: true } } },
  ];
  for (const { name, shown, q, want } of tt) {
    assert.deepEqual({ params: changesOf(saved, shown, q).toString(), parts: changedParts(saved, shown), patch: patchOf(saved, shown) }, want, name);
    assert.deepEqual(shownDefinition(saved, changesOf(saved, shown, q)), shown, name + ": the address shows it again");
  }
  // The API answers a condition's operator before its property; the same condition made again in its menu is no change.
  const answered = savedDefinition({ definition: { filter: { conditions: [{ operator: "is", property: "status", values: ["todo"] },
    { operator: "is_set", property: "labels", values: [] }] } } });
  const again = { ...answered, filter: { match: "all", conditions: [conditionOf("status", "is", ["todo"]), conditionOf("labels", "is_set")] } };
  assert.deepEqual({ params: changesOf(answered, again, "").toString(), parts: changedParts(answered, again), patch: patchOf(answered, again) },
    { params: "", parts: [], patch: {} }, "a condition the API answered, made again");
});

// asked is a path's parts: its path, its filter, and its other parameters.
function asked(path) {
  const url = new URL(path, "http://api.test");
  const { filter, ...query } = Object.fromEntries(url.searchParams);
  return { path: url.pathname, filter: filter ? JSON.parse(filter) : null, query };
}

test("groupsPath and leafPath", () => {
  const plain = savedDefinition({ definition: {} });
  const filtered = { ...saved, filter: { match: "any", conditions: [closed] }, groupBy: ["status", "assignee"] };
  const tt = [
    { name: "no view's parts: every issue's counts, and its newest first", shown: plain, values: [], options: {},
      want: [{ path: "/orgs/acme/issues/groups", filter: null, query: {} }, { path: "/orgs/acme/issues", filter: null, query: { limit: "50" } }] },
    { name: "a group of a grouping by two, with the view's filter and the search, on a repository's tab", shown: filtered, values: ["todo", "u1"],
      options: { q: "log in", repository: "r1" },
      want: [{ path: "/orgs/acme/issues/groups", filter: { match: "any", conditions: [closed, { property: "text", operator: "contains", values: ["log in"] }] },
        query: { groupBy: "status,assignee", repository: "r1" } },
      { path: "/orgs/acme/issues", filter: { match: "any", conditions: [closed, { property: "text", operator: "contains", values: ["log in"] }] },
        query: { groupBy: "status,assignee", repository: "r1", sort: "-priority", group: "todo,u1", limit: "50" } }] },
  ];
  for (const { name, shown, values, options, want } of tt) {
    assert.deepEqual([asked(groupsPath(org, shown, options)), asked(leafPath(org, shown, values, options))], want, name);
  }
});

test("conditionOf and operatorOf", () => {
  const tt = [
    { name: "is one value", args: ["status", "is", ["todo"]], want: { property: "status", operator: "is", values: ["todo"] } },
    { name: "is either of two", args: ["status", "is", ["todo", "backlog"]], want: { property: "status", operator: "any_of", values: ["todo", "backlog"] } },
    { name: "is neither of two", args: ["labels", "is_not", ["l1", "l2"]], want: { property: "labels", operator: "none_of", values: ["l1", "l2"] } },
    { name: "is set takes no value, and holds none as the API answers it", args: ["assignee", "is_set", ["u1"]],
      want: { property: "assignee", operator: "is_set", values: [] } },
    { name: "before takes one day", args: ["created", "before", ["2026-12-01T00:00:00Z", "2026-12-02T00:00:00Z"]],
      want: { property: "created", operator: "before", values: ["2026-12-01T00:00:00Z"] } },
    { name: "is, before a value is picked", args: ["priority", "is", []], want: null },
  ];
  for (const { name, args, want } of tt) {
    const c = conditionOf(...args);
    assert.deepEqual(c, want, name);
    if (c) assert.equal(operatorOf(c), args[1], name + ": its menu shows the operator picked");
  }
});

test("filterParams", () => {
  const labelled = conditionOf("labels", "is", ["l1"]);
  const shown = { ...saved, filter: { match: "all", conditions: [labelled] } };
  assert.deepEqual(shownDefinition(saved, filterParams([labelled])), shown, "a link's params show the view filtered");
  assert.equal(filterParams([labelled]).toString(), changesOf(saved, shown, "").toString(), "as the view bar writes them");
});

test("editedCondition", () => {
  const tt = [
    { name: "a status among several", c: closed, want: true },
    { name: "branches that are set", c: { property: "branches", operator: "is_set", values: [] }, want: true },
    { name: "branches by their IDs, which no menu offers", c: { property: "branches", operator: "any_of", values: ["b1"] }, want: false },
    { name: "relations by their IDs", c: { property: "relations", operator: "is", values: ["i1"] }, want: false },
    { name: "text, which the search box types", c: { property: "text", operator: "contains", values: ["footer"] }, want: false },
  ];
  for (const { name, c, want } of tt) assert.equal(editedCondition(c), want, name);
});

test("conditionWords, sortWords and groupWords", () => {
  const tt = [
    { name: "statuses", c: closed, want: "Status is not Delivered, Canceled" },
    { name: "the viewer and someone since gone", c: { property: "assignee", operator: "any_of", values: ["me", "u9"] }, want: "Assignee is me, someone" },
    { name: "nobody, by the viewer's own ID too", c: { property: "assignee", operator: "any_of", values: ["none", "u1"] }, meID: "u1", want: "Assignee is nobody, me" },
    { name: "more than three", c: { property: "priority", operator: "any_of", values: ["urgent", "high", "medium", "low"] }, want: "Priority is Urgent, High and 2 more" },
    { name: "labels and repositories by name", c: { property: "labels", operator: "is", values: ["l2"] }, want: "Labels is Api" },
    { name: "a repository", c: { property: "repository", operator: "none_of", values: ["r2", "none"] }, want: "Repository is not api, no repository" },
    { name: "no value", c: { property: "branches", operator: "is_not_set" }, want: "Branches is not set" },
    { name: "issues by their keys", c: { property: "identifier", operator: "any_of", values: ["ACME-1", "ACME-2"] }, want: "Identifier is ACME-1, ACME-2" },
    { name: "text, which a view saved through the API may hold", c: { property: "text", operator: "contains", values: ["footer"] }, want: "Text contains “footer”" },
  ];
  for (const { name, c, meID, want } of tt) assert.equal(conditionWords(c, choices, meID), want, name);
  assert.deepEqual([sortWords([]), sortWords(["-priority", "title"]), groupWords([]), groupWords(["status", "assignee"])],
    ["Newest first", "Priority, Subject line", "None", "Status, Assignee"]);
});

test("shownGroups", () => {
  const values = (groups) => groups.map((g) => g.value + ":" + g.count);
  const tt = [
    { name: "without empty groups: the API's groups as they are", shown: { ...saved, groupBy: ["status"] },
      answer: [{ value: "todo", count: 2 }, { value: "backlog", count: 1 }], want: ["todo:2", "backlog:1"] },
    { name: "every status the filter leaves, in their workflow's order", shown: { ...saved, groupBy: ["status"], emptyGroupsShown: true, filter: { match: "all", conditions: [closed] } },
      answer: [{ value: "in_review", count: 1 }, { value: "todo", count: 3 }],
      want: ["backlog:0", "todo:3", "in_progress:0", "in_review:1", "merged:0", "duplicate:0"] },
    { name: "with Any of, no condition rules a group out", shown: { ...saved, groupBy: ["priority"], emptyGroupsShown: true,
      filter: { match: "any", conditions: [{ property: "priority", operator: "is", values: ["high"] }, { property: "status", operator: "is", values: ["todo"] }] } },
      answer: [{ value: "high", count: 2 }], want: ["urgent:0", "high:2", "medium:0", "low:0", "none:0"] },
    { name: "people by name, whatever its case, and nobody last", shown: { ...saved, groupBy: ["assignee"], emptyGroupsShown: true },
      answer: [{ value: "none", count: 4 }, { value: "u1", count: 1, principal: { id: "u1", displayName: "bea" } }],
      want: ["u2:0", "u1:1", "a1:0", "none:4"] },
    { name: "the viewer, as me, alone", shown: { ...saved, groupBy: ["assignee"], emptyGroupsShown: true,
      filter: { match: "all", conditions: [{ property: "assignee", operator: "is", values: ["me"] }] } }, meID: "u2", answer: [], want: ["u2:0"] },
    { name: "on a repository's tab, its repository alone", shown: { ...saved, groupBy: ["repository"], emptyGroupsShown: true }, repositoryID: "r1",
      answer: [], want: ["r1:0"] },
    { name: "labels set: no group of none", shown: { ...saved, groupBy: ["labels"], emptyGroupsShown: true,
      filter: { match: "all", conditions: [{ property: "labels", operator: "is_set" }] } }, answer: [{ value: "l1", count: 1, label: { id: "l1", name: "bug" } }],
      want: ["l2:0", "l1:1"] },
  ];
  for (const { name, shown, answer, meID, repositoryID, want } of tt) {
    assert.deepEqual(values(shownGroups({ count: 0, groups: answer }, shown, choices, { meID, repositoryID })), want, name);
  }
});

test("selectedAfter and movedSelection", () => {
  const keys = ["a", "b", "c", "d"];
  const tt = [
    { name: "a click selects the row alone", selected: ["a", "c"], anchor: "a", key: "b", modifiers: {}, want: { selected: ["b"], anchor: "b" } },
    { name: "Shift selects the range from the anchor, up too", selected: ["c"], anchor: "c", key: "a", modifiers: { range: true }, want: { selected: ["a", "b", "c"], anchor: "c" } },
    { name: "Shift without an anchor selects the row alone", selected: [], anchor: null, key: "b", modifiers: { range: true }, want: { selected: ["b"], anchor: "b" } },
    { name: "⌘ adds a row", selected: ["a"], anchor: "a", key: "d", modifiers: { toggle: true }, want: { selected: ["a", "d"], anchor: "d" } },
    { name: "⌘ takes a row away", selected: ["a", "d"], anchor: "a", key: "a", modifiers: { toggle: true }, want: { selected: ["d"], anchor: "a" } },
  ];
  for (const { name, selected, anchor, key, modifiers, want } of tt) {
    const got = selectedAfter(keys, new Set(selected), anchor, key, modifiers);
    assert.deepEqual({ selected: [...got.selected], anchor: got.anchor }, want, name);
  }
  assert.deepEqual([movedSelection(keys, null, 1), movedSelection(keys, null, -1), movedSelection(keys, "b", 1), movedSelection(keys, "a", -1),
    movedSelection(keys, "d", 1), movedSelection([], null, 1)], ["a", "d", "c", "a", "d", null]);
});

test("movedProperty and toggledProperty", () => {
  const shown = ["identifier", "status", "assignee", "updated"];
  const tt = [
    { name: "before another", got: movedProperty(shown, "updated", "status", false), want: ["identifier", "updated", "status", "assignee"] },
    { name: "after another", got: movedProperty(shown, "status", "assignee", true), want: ["identifier", "assignee", "status", "updated"] },
    { name: "onto a column that isn't shown", got: movedProperty(shown, "status", "labels", true), want: shown },
    { name: "hidden", got: toggledProperty(shown, "status"), want: ["identifier", "assignee", "updated"] },
    { name: "shown again, in the Properties menu's place", got: toggledProperty(shown, "priority"), want: ["identifier", "status", "priority", "assignee", "updated"] },
    { name: "shown again, after every other", got: toggledProperty(shown, "closed"), want: [...shown, "closed"] },
  ];
  for (const { name, got, want } of tt) assert.deepEqual(got, want, name);
});
