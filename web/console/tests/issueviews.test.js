// Tests of the views of the issues table and the issues board (lib/issueviews.js): a view's definition as the address changes it, what the
// address and a save hold of a change, the API's paths the table reads, the words of its chips and buttons, the groups
// it shows with empty ones, a board's columns and lanes and what moving a card changes, and how clicks and keys select
// issues and move columns. Run with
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
const { boardOf, changedParts, changesOf, conditionOf, conditionWords, listedKind, defaultProperties, editedCondition, filterParams, groupsPath, groupWords, issueNumber, laidOut, leafPath, movedCounts, movedIssue, movedPlace, movedProperty,
  placeAmong, movedSelection, operatorOf,
  patchOf, savedDefinition, selectedAfter, shownDefinition, shownGroups, sortWords, toggledProperty, viewAddress } = await import("../public/assets/lib/issueviews.js");

const org = { slug: "acme" };
const saved = savedDefinition({ definition: { groupBy: ["status"], sort: ["-priority"] } });
const closed = { property: "status", operator: "none_of", values: ["delivered", "canceled"] };
const choices = {
  members: [{ userID: "u1", displayName: "bea" }, { userID: "u2", displayName: "Al" }],
  agents: [{ id: "a1", name: "Builder" }],
  labels: [{ id: "l1", name: "bug" }, { id: "l2", name: "Api" }],
  repositories: [{ id: "r1", slug: "web", name: "web" }, { id: "r2", slug: "api", name: "api" }],
  epics: [{ number: 7, identifier: "ACME-7", title: "Billing", open: true }, { number: 9, identifier: "ACME-9", title: "A *public* API", open: true },
    { number: 3, identifier: "ACME-3", title: "Dark mode", open: false }],
};

test("savedDefinition", () => {
  const tt = [
    { name: "nothing saved: every issue, ungrouped, newest first, the default columns, separate grids",
      view: { definition: {} },
      want: { layout: "table", filter: { match: "all", conditions: [] }, groupBy: [], sort: [], properties: defaultProperties, groupLayout: "grids", emptyGroupsShown: false } },
    { name: "a board without a grouping takes its columns from the status", view: { definition: { layout: "board" } },
      want: { layout: "board", filter: { match: "all", conditions: [] }, groupBy: ["status"], sort: [], properties: defaultProperties, groupLayout: "grids", emptyGroupsShown: false } },
    { name: "a view that says it all",
      view: { definition: { filter: { match: "any", conditions: [closed] }, groupBy: ["assignee", "status"], sort: ["estimate"], properties: ["status"], groupLayout: "tree", emptyGroupsShown: true } },
      want: { layout: "table", filter: { match: "any", conditions: [closed] }, groupBy: ["assignee", "status"], sort: ["estimate"], properties: ["status"], groupLayout: "tree", emptyGroupsShown: true } },
  ];
  for (const { name, view, want } of tt) assert.deepEqual(savedDefinition(view), want, name);
});

test("shownDefinition", () => {
  const tt = [
    { name: "no params: the view as saved", params: "", want: saved },
    { name: "each part the address changes", params: "filter=" + encodeURIComponent(JSON.stringify({ match: "any", conditions: [closed] })) +
      "&groupBy=assignee,labels&sort=title,-created&properties=status,labels&groupLayout=tree&emptyGroups=true",
      want: { layout: "table", filter: { match: "any", conditions: [closed] }, groupBy: ["assignee", "labels"], sort: ["title", "-created"], properties: ["status", "labels"],
        groupLayout: "tree", emptyGroupsShown: true } },
    { name: "no grouping and no sort, which the address says with empty params", params: "groupBy=&sort=",
      want: { ...saved, groupBy: [], sort: [] } },
    { name: "a table shown as a board", params: "layout=board", want: { ...saved, layout: "board" } },
    { name: "a board without columns: by status", params: "layout=board&groupBy=", want: { ...saved, layout: "board" } },
    { name: "a board's columns are never the creator, whose lanes they become", params: "layout=board&groupBy=creator,priority", want: { ...saved, layout: "board", groupBy: ["priority", "creator"] } },
    { name: "what isn't a part leaves the view's: a broken filter, unknown names, a third grouping, a fourth sort, an unknown layout",
      params: "layout=list&filter=%7Bnope&groupBy=status,height,labels,priority&sort=-priority,title,height,created,updated&groupLayout=board&emptyGroups=maybe",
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
    { name: "an epic's issues, in its order", shown: plain, values: [], options: { epicNumber: 70 },
      want: [{ path: "/orgs/acme/issues/groups", filter: null, query: { epicNumber: "70" } }, { path: "/orgs/acme/issues", filter: null, query: { epicNumber: "70", limit: "50" } }] },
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

test("listedKind", () => {
  const epics = conditionOf("kind", "is", ["epic"]);
  const todo = conditionOf("status", "is", ["todo"]);
  const tt = [
    { name: "no condition", conditions: [], want: "issue" },
    { name: "epics alone", conditions: [epics], want: "epic" },
    { name: "epics that meet another condition", conditions: [todo, epics], want: "epic" },
    { name: "epics, or what meets another condition", match: "any", conditions: [todo, epics], want: "issue" },
    { name: "epics alone, under Any of", match: "any", conditions: [epics], want: "epic" },
    { name: "all but issues", conditions: [conditionOf("kind", "is_not", ["issue"])], want: "epic" },
    { name: "both kinds", conditions: [conditionOf("kind", "is", ["epic", "issue"])], want: "issue" },
  ];
  for (const { name, match = "all", conditions, want } of tt) assert.equal(listedKind({ match, conditions }), want, name);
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
    { name: "a kind", c: { property: "kind", operator: "is", values: ["epic"] }, want: "Kind is epic" },
    { name: "epics by their numbers or their keys, and none", c: { property: "epic", operator: "any_of", values: ["9", "ACME-3", "none"] }, want: "Epic is A public API, Dark mode, no epic" },
    { name: "epics that aren't read", c: { property: "epic", operator: "any_of", values: ["55", "ACME-56"] }, want: "Epic is an epic, ACME-56" },
    { name: "no value", c: { property: "branches", operator: "is_not_set" }, want: "Branches is not set" },
    { name: "issues by their keys", c: { property: "identifier", operator: "any_of", values: ["ACME-1", "ACME-2"] }, want: "Identifier is ACME-1, ACME-2" },
    { name: "text, which a view saved through the API may hold", c: { property: "text", operator: "contains", values: ["footer"] }, want: "Text contains “footer”" },
  ];
  for (const { name, c, meID, want } of tt) assert.equal(conditionWords(c, choices, meID), want, name);
  assert.deepEqual([sortWords([]), sortWords([], true), sortWords(["-priority", "title"], true), groupWords([]), groupWords(["status", "assignee"])],
    ["Newest first", "Manual", "Priority, Subject line", "None", "Status, Assignee"]);
});

test("placeAmong", () => {
  // Three issues of 10px each, from the top.
  const items = [7, 4, 9].map((number, n) => ({ number, top: n * 10, bottom: n * 10 + 10 }));
  const tt = [
    { name: "over the upper half of the first", number: 9, y: 2, want: { index: 0, beforeNumber: 7 } },
    { name: "over the lower half of the first", number: 9, y: 8, want: { index: 1, beforeNumber: 4 } },
    { name: "past the last", number: 7, y: 99, want: { index: 2, afterNumber: 9 } },
    { name: "over itself", number: 4, y: 15, want: null },
    { name: "over the half beside it", number: 4, y: 22, want: null },
    { name: "from another group, between two", number: 3, y: 18, want: { index: 2, beforeNumber: 9 } },
    { name: "from another group, last", number: 3, y: 28, want: { index: 3, afterNumber: 9 } },
  ];
  for (const { name, number, y, want } of tt) assert.deepEqual(placeAmong(items, number, y), want, name);
  assert.equal(placeAmong([], 3, 5), null, "in a group without issues");
  assert.equal(placeAmong([items[0]], 7, 5), null, "alone in its group");
});

test("shownGroups", () => {
  const values = (groups) => groups.map((g) => g.value + ":" + g.count);
  const tt = [
    { name: "without empty groups: the API's groups as they are", shown: { ...saved, groupBy: ["status"] },
      answer: [{ value: "todo", count: 2 }, { value: "backlog", count: 1 }], want: ["todo:2", "backlog:1"] },
    { name: "every status the filter leaves, in their workflow's order", shown: { ...saved, groupBy: ["status"], emptyGroupsShown: true, filter: { match: "all", conditions: [closed] } },
      answer: [{ value: "in_review", count: 1 }, { value: "todo", count: 3 }],
      want: ["backlog:0", "todo:3", "in_progress:0", "blocked:0", "in_review:1", "merged:0", "duplicate:0"] },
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
    { name: "epics by subject line, those open", shown: { ...saved, groupBy: ["epic"], emptyGroupsShown: true }, answer: [{ value: "none", count: 2 }],
      want: ["9:0", "7:0", "none:2"] },
    { name: "an epic that a condition names by its key", shown: { ...saved, groupBy: ["epic"], emptyGroupsShown: true,
      filter: { match: "all", conditions: [{ property: "epic", operator: "is", values: ["ACME-7"] }] } }, answer: [], want: ["7:0"] },
  ];
  for (const { name, shown, answer, meID, repositoryID, want } of tt) {
    assert.deepEqual(values(shownGroups({ count: 0, groups: answer }, shown, choices, { meID, repositoryID })), want, name);
  }
});

test("laidOut", () => {
  const ungrouped = { ...saved, groupBy: [] };
  const byStatus = { ...saved, layout: "board", groupBy: ["status"] };
  const tt = [
    { name: "a table without a grouping becomes a board by status", saved: ungrouped, shown: ungrouped, layout: "board", want: byStatus },
    { name: "back in a table, its own grouping returns", saved: ungrouped, shown: byStatus, layout: "table", want: ungrouped },
    { name: "back in a table, a grouping picked on the board stays", saved: ungrouped, shown: { ...byStatus, groupBy: ["priority"] }, layout: "table", want: { ...saved, groupBy: ["priority"] } },
    { name: "a board by assignee as a table", saved: { ...byStatus, groupBy: ["assignee"] }, shown: { ...byStatus, groupBy: ["assignee"] }, layout: "table", want: { ...saved, groupBy: ["assignee"] } },
  ];
  for (const { name, saved: view, shown, layout, want } of tt) assert.deepEqual(laidOut(view, shown, layout), want, name);
});

test("boardOf", () => {
  const words = (groups) => groups && groups.map((g) => g.value + ":" + g.count);
  const website = { value: "r1", repository: { id: "r1", name: "web", slug: "web" } };
  const api = { value: "r2", repository: { id: "r2", name: "api", slug: "api" } };
  const tt = [
    { name: "a column for each value, with cards or without", groupBy: ["priority"], groups: [{ value: "low", count: 2 }],
      want: { columns: ["urgent:0", "high:0", "medium:0", "low:2", "none:0"], lanes: null } },
    { name: "no column that the filter rules out", groupBy: ["priority"], groups: [], conditions: [{ property: "priority", operator: "any_of", values: ["high", "low"] }],
      want: { columns: ["high:0", "low:0"], lanes: null } },
    { name: "a lane for each group of the second grouping that holds cards, in its order, with the cards of its row", groupBy: ["estimate", "repository"],
      groups: [{ value: "s", count: 3, groups: [{ ...website, count: 2 }, { value: "none", count: 1 }] }, { value: "m", count: 2, groups: [{ ...api, count: 1 }, { ...website, count: 1 }] }],
      want: { columns: ["xs:0", "s:3", "m:2", "l:0", "xl:0", "none:0"], lanes: ["r2:1", "r1:3", "none:1"] } },
  ];
  for (const { name, groupBy, groups, conditions = [], want } of tt) {
    const got = boardOf({ count: 0, groups }, { ...saved, layout: "board", groupBy, filter: { match: "all", conditions } }, choices);
    assert.deepEqual({ columns: words(got.columns), lanes: words(got.lanes) }, want, name);
  }
});

test("movedIssue", () => {
  const [bug, apiLabel] = choices.labels;
  const olivia = { id: "u1", displayName: "bea" };
  const issue = { number: 4, status: "todo", priority: "low", estimate: "none", assignee: olivia, repository: { id: "r1", slug: "web" }, labels: [bug], version: 3 };
  const at = (...values) => values.map((value) => (typeof value === "string" ? { value } : value));
  const label = (l) => ({ value: l.id, label: l });
  const tt = [
    { name: "back where it was: nothing", groupBy: ["status"], from: at("todo"), to: at("todo"), want: null },
    { name: "another status", groupBy: ["status"], from: at("todo"), to: at("in_review"), want: { issue: { ...issue, status: "in_review" }, patch: { status: "in_review" } } },
    { name: "another column and another lane", groupBy: ["priority", "estimate"], from: at("low", "none"), to: at("urgent", "xl"),
      want: { issue: { ...issue, priority: "urgent", estimate: "xl" }, patch: { priority: "urgent", estimate: "xl" } } },
    { name: "another lane alone", groupBy: ["status", "assignee"], from: at("todo", "u1"), to: at("todo", { value: "u2", principal: { id: "u2", displayName: "Al" } }),
      want: { issue: { ...issue, assignee: { id: "u2", displayName: "Al" } }, patch: { assigneeID: "u2" } } },
    { name: "Unassigned", groupBy: ["assignee"], from: at("u1"), to: at("none"), want: { issue: { ...issue, assignee: undefined }, patch: { assigneeID: null } } },
    { name: "another repository", groupBy: ["repository"], from: at("r1"), to: at({ value: "r2", repository: { id: "r2", slug: "api" } }),
      want: { issue: { ...issue, repository: { id: "r2", slug: "api" } }, patch: { repositoryID: "r2" } } },
    { name: "No repository: refused, since every issue belongs to one", groupBy: ["repository"], from: at("r1"), to: at("none"), want: null },
    { name: "a label in place of the column's", groupBy: ["labels"], from: at(label(bug)), to: at(label(apiLabel)), want: { issue: { ...issue, labels: [apiLabel] }, patch: { labelIDs: ["l2"] } } },
    { name: "a label it carries too", groupBy: ["labels"], issue: { ...issue, labels: [bug, apiLabel] }, from: at(label(bug)), to: at(label(apiLabel)),
      want: { issue: { ...issue, labels: [apiLabel] }, patch: { labelIDs: ["l2"] } } },
    { name: "its first label", groupBy: ["labels"], issue: { ...issue, labels: [] }, from: at("none"), to: at(label(bug)), want: { issue, patch: { labelIDs: ["l1"] } } },
    { name: "an epic's lane", groupBy: ["status", "epic"], from: at("todo", "none"), to: at("todo", { value: "7", epic: { number: 7, title: "Billing" } }),
      want: { issue: { ...issue, epic: { number: 7, title: "Billing" } }, patch: { epicNumber: 7 } } },
    { name: "No epic", groupBy: ["epic"], issue: { ...issue, epic: { number: 7 } }, from: at("7"), to: at("none"), want: { issue: { ...issue, epic: undefined }, patch: { epicNumber: null } } },
    { name: "an epic on another epic: refused", groupBy: ["epic"], issue: { ...issue, kind: "epic" }, from: at("none"), to: at("7"), want: null },
    { name: "No label", groupBy: ["labels"], issue: { ...issue, labels: [bug, apiLabel] }, from: at(label(bug)), to: at("none"), want: { issue: { ...issue, labels: [] }, patch: { labelIDs: [] } } },
    { name: "another creator's lane: refused, with its column", groupBy: ["status", "creator"], from: at("todo", "u1"), to: at("merged", "u2"), want: null },
    { name: "another column in its creator's lane", groupBy: ["status", "creator"], from: at("todo", "u1"), to: at("merged", "u1"),
      want: { issue: { ...issue, status: "merged" }, patch: { status: "merged" } } },
  ];
  for (const c of tt) assert.deepEqual(movedIssue(c.issue || issue, c.groupBy, c.from, c.to), c.want, c.name);
});

test("movedCounts", () => {
  const nested = [{ value: "todo", count: 2, groups: [{ value: "r1", count: 1 }, { value: "r2", count: 1 }] }, { value: "merged", count: 1, groups: [{ value: "r1", count: 1 }] }];
  const tt = [
    { name: "to a group that holds some", groups: [{ value: "todo", count: 2 }, { value: "merged", count: 1 }], from: ["todo"], to: ["merged"],
      want: [{ value: "todo", count: 1 }, { value: "merged", count: 2 }] },
    { name: "a group's last goes, to a group's first", groups: [{ value: "todo", count: 1 }], from: ["todo"], to: ["merged"], want: [{ value: "merged", count: 1, groups: [] }] },
    { name: "across columns, in its lane", groups: nested, from: ["todo", "r1"], to: ["merged", "r1"],
      want: [{ value: "todo", count: 1, groups: [{ value: "r2", count: 1 }] }, { value: "merged", count: 2, groups: [{ value: "r1", count: 2 }] }] },
    { name: "across lanes, in its column", groups: nested, from: ["merged", "r1"], to: ["merged", "r2"],
      want: [nested[0], { value: "merged", count: 1, groups: [{ value: "r2", count: 1, groups: [] }] }] },
    { name: "to a label the issue has already, which counts it", groups: [{ value: "api", count: 1 }, { value: "ui", count: 1 }], from: ["api"], to: null, want: [{ value: "ui", count: 1 }] },
    { name: "back from there", groups: [{ value: "ui", count: 1 }], from: null, to: ["api"], want: [{ value: "api", count: 1, groups: [] }, { value: "ui", count: 1 }] },
  ];
  const at = (values) => values && values.map((value) => ({ value }));
  const byValue = (groups) => [...groups].sort((a, b) => a.value.localeCompare(b.value)).map((g) => ({ ...g, ...(g.groups ? { groups: byValue(g.groups) } : {}) }));
  for (const { name, groups, from, to, want } of tt) assert.deepEqual(byValue(movedCounts({ count: 3, groups }, at(from), at(to)).groups), byValue(want), name);
});

test("movedPlace", () => {
  const counts = [[2, 0, 3], [0, 1, 1]];
  const at = (lane, column, index) => ({ lane, column, index });
  const tt = [
    { name: "nothing selected: the first card", at: null, key: "ArrowDown", want: at(0, 0, 0) },
    { name: "no card at all", counts: [[0, 0]], at: null, key: "ArrowDown", want: null },
    { name: "down", at: at(0, 0, 0), key: "ArrowDown", want: at(0, 0, 1) },
    { name: "down into the next lane", at: at(0, 2, 2), key: "ArrowDown", want: at(1, 2, 0) },
    { name: "down past the last card stays", at: at(0, 0, 1), key: "ArrowDown", want: at(0, 0, 1) },
    { name: "up into the lane above, at its last card", at: at(1, 2, 0), key: "ArrowUp", want: at(0, 2, 2) },
    { name: "up past the first card stays", at: at(0, 2, 0), key: "ArrowUp", want: at(0, 2, 0) },
    { name: "right over an empty column", at: at(0, 0, 1), key: "ArrowRight", want: at(0, 2, 1) },
    { name: "left to a shorter column", at: at(0, 2, 2), key: "ArrowLeft", want: at(0, 0, 1) },
    { name: "left past the first column with cards stays", at: at(1, 1, 0), key: "ArrowLeft", want: at(1, 1, 0) },
  ];
  for (const c of tt) assert.deepEqual(movedPlace(c.counts || counts, c.at, c.key), c.want, c.name);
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
