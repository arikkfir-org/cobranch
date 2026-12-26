// Views of an organization's issues as the issues table and the issues board show them (docs/cobranch/designs/issue-management.mdx,
// "Table", "Board" and "Saved views"): a view's definition as the address changes it, the API's paths that answer it, the words
// its view bar and its filters say, the groups it shows, what moving a card changes, and how a click selects its issues.
// A change to a view's layout, filter, grouping, sort, columns or groups lives in the address, as query parameters, until someone saves it. This module
// draws nothing, so its tests run in Node (web/console/tests/issueviews.test.js).

import { issueStatuses } from "./statusicons.js";
import { plainSubject } from "./subjectline.js";

// The priorities, most urgent first, as a priority group's rank orders them.
export const issuePriorities = {
  urgent: { word: "Urgent", icon: "triangle-alert", rank: "1" },
  high: { word: "High", icon: "signal-high", rank: "2" },
  medium: { word: "Medium", icon: "signal-medium", rank: "3" },
  low: { word: "Low", icon: "signal-low", rank: "4" },
  none: { word: "No priority", icon: "minus" },
};
// The estimates, smallest first: a size, not a number. A cell shows a dash for none.
export const issueEstimates = {
  none: { word: "No estimate" }, xs: { word: "XS", rank: "1" }, s: { word: "S", rank: "2" }, m: { word: "M", rank: "3" },
  l: { word: "L", rank: "4" }, xl: { word: "XL", rank: "5" },
};
// The kinds: an issue, or an epic, which holds the issues of one large piece of work.
export const issueKinds = { issue: { word: "Issue", icon: "circle-dot" }, epic: { word: "Epic", icon: "boxes" } };

// propertyWords name each property of an issue that a view shows, filters, groups or sorts by.
export const propertyWords = {
  identifier: "Identifier", kind: "Kind", title: "Subject line", status: "Status", priority: "Priority", estimate: "Estimate", assignee: "Assignee",
  creator: "Creator", labels: "Labels", epic: "Epic", progress: "Progress", repository: "Repository", branches: "Branches", relations: "Relations",
  blocked_by: "Blocked by",
  created: "Created", updated: "Updated", closed: "Closed", text: "Text",
};
// shownProperties are what a table may show of each issue besides its subject line, in the Properties menu's order.
// The identifier and the Blocked by mark show in the Issue column, before and after the subject line; the rest are
// columns of their own.
export const shownProperties = ["identifier", "status", "priority", "estimate", "assignee", "creator", "labels", "epic", "progress", "repository",
  "branches", "blocked_by", "created", "updated", "closed"];
// defaultProperties are what a view that names none shows, as the API says.
export const defaultProperties = ["identifier", "status", "priority", "estimate", "assignee", "labels", "repository", "updated"];
// groupProperties are what a list groups by; sortProperties what it sorts by; filterProperties what the Filter menu
// offers a condition on. The search box is the filter's condition on text.
export const groupProperties = ["status", "priority", "estimate", "assignee", "labels", "epic", "repository", "creator"];
export const sortProperties = ["identifier", "title", "status", "priority", "estimate", "assignee", "creator", "epic", "repository", "created", "updated",
  "closed"];
export const filterProperties = ["identifier", "kind", "status", "priority", "estimate", "assignee", "creator", "labels", "epic", "repository", "branches",
  "relations", "created", "updated", "closed"];
// columnWidths are each column's width in pixels as the design system draws it, until the viewer resizes it. The Issue
// column takes the width the others leave.
export const columnWidths = { status: 136, priority: 120, estimate: 92, assignee: 150, creator: 150, labels: 116, epic: 206, progress: 160, repository: 120,
  branches: 220, created: 100, updated: 100, closed: 100 };
// alikeProperties are the properties that every issue of a list has alike, so the list neither shows nor offers them: the
// repository on a repository's tab, and on an epic's page the epic, the kind and the progress, which only an epic has.
export const alikeProperties = ({ repository, epic }) => [...(repository ? ["repository"] : []), ...(epic ? ["epic", "kind", "progress"] : [])];
// columnsOf are the columns a definition's properties make after the Issue column, in its order.
export const columnsOf = (definition) => definition.properties.filter((p) => columnWidths[p]);

// The operators a condition's menu offers on each property, as the filter's words for them. "is" and "is not" take one
// value or more: the API's is and is_not for one, any_of and none_of for more.
const operatorsByProperty = {
  identifier: ["is", "is_not"], kind: ["is", "is_not"], status: ["is", "is_not"], priority: ["is", "is_not", "is_set", "is_not_set"], estimate: ["is", "is_not", "is_set", "is_not_set"],
  assignee: ["is", "is_not", "is_set", "is_not_set"], creator: ["is", "is_not", "is_set", "is_not_set"], labels: ["is", "is_not", "is_set", "is_not_set"],
  epic: ["is", "is_not", "is_set", "is_not_set"], repository: ["is", "is_not", "is_set", "is_not_set"], branches: ["is_set", "is_not_set"], relations: ["is_set", "is_not_set"],
  created: ["before", "after"], updated: ["before", "after"], closed: ["before", "after", "is_set", "is_not_set"],
};
export const operatorsOf = (property) => (Object.hasOwn(operatorsByProperty, property) ? operatorsByProperty[property] : []);
// takenOperators are the operators the API takes for a property, as it names them: a menu's "is" and "is not" stand
// for any_of and none_of too, text, which the search writes, takes contains alone, and branches and relations take
// the IDs no menu offers.
const takenOperators = (property) => (property === "text" ? ["contains"]
  : property === "branches" || property === "relations" ? ["is", "is_not", "any_of", "none_of", "is_set", "is_not_set"]
    : operatorsOf(property).flatMap((o) => (o === "is" ? ["is", "any_of"] : o === "is_not" ? ["is_not", "none_of"] : [o])));
// editedCondition is whether a condition's menu can show it: one on a property the menu offers, with an operator the
// menu has for it. A condition on text, or on branches or relations by their IDs, is only read and removed.
export const editedCondition = (c) => operatorsOf(c.property).includes(operatorOf(c));
export const operatorWords = { is: "is", is_not: "is not", is_set: "is set", is_not_set: "is not set", before: "is before", after: "is after", contains: "contains" };
// valuedOperators take values; the others none.
const valuedOperators = ["is", "is_not", "before", "after", "contains"];
export const takesValues = (operator) => valuedOperators.includes(operator);

// operatorOf is the operator a condition's menu shows for an API condition: any_of as "is", none_of as "is not".
export const operatorOf = (c) => ({ any_of: "is", none_of: "is_not" })[c.operator] || c.operator;
// conditionOf is the API's condition for a property, an operator as operatorOf names it, and its values: null while
// an operator that takes values has none. One that takes none holds an empty list, as the API answers it, so that a
// condition made here equals the one a view saved.
export function conditionOf(property, operator, values = []) {
  if (!takesValues(operator)) return { property, operator, values: [] };
  if (!values.length) return null;
  if (operator === "is" && values.length > 1) return { property, operator: "any_of", values };
  if (operator === "is_not" && values.length > 1) return { property, operator: "none_of", values };
  return { property, operator, values: operator === "before" || operator === "after" ? values.slice(0, 1) : values };
}

// boardGrouping is a grouping as a board takes it: the property of its columns, which is never the creator, and status
// when it names none, then the property of its swim-lanes.
export const boardGrouping = ([first, second]) => (first === "creator" ? [second || "status", first] : [first || "status", ...(second ? [second] : [])]);

// savedDefinition is a view's definition as its table or its board draws it, with the API's defaults in place of what it
// leaves out: a table, every issue, no grouping, newest first, the default properties, separate grids, no empty groups. Each condition
// holds its property, operator and values in that order, as conditionOf and filterOf make them, so that the same
// condition compares equal wherever it came from.
export function savedDefinition(view) {
  const d = view.definition || {};
  const layout = d.layout === "board" ? "board" : "table";
  return {
    layout,
    filter: { match: d.filter?.match === "any" ? "any" : "all",
      conditions: (d.filter?.conditions || []).map((c) => ({ property: c.property, operator: c.operator, values: c.values || [] })) },
    groupBy: layout === "board" ? boardGrouping(d.groupBy || []) : d.groupBy || [],
    sort: d.sort || [],
    properties: d.properties?.length ? d.properties : defaultProperties,
    groupLayout: d.groupLayout === "tree" ? "tree" : "grids",
    emptyGroupsShown: !!d.emptyGroupsShown,
  };
}

// namesOf are the names of a comma-separated list that known holds, each once.
const namesOf = (text, known) => [...new Set(text.split(",").map((s) => s.trim()).filter((s) => known.includes(s)))];
// sortOf is a comma-separated sort, each key a sortable property, with - before it for the largest first.
const sortOf = (text) => [...new Set(text.split(",").map((s) => s.trim()).filter((s) => sortProperties.includes(s.replace(/^-/, ""))))].slice(0, 3);

// filterOf is a filter as the address holds it, JSON, or null when it isn't one: its conditions, each on a property
// the API knows with an operator it takes.
export function filterOf(text) {
  let f;
  try {
    f = JSON.parse(text);
  } catch {
    return null;
  }
  if (!f || typeof f !== "object" || Array.isArray(f)) return null;
  const conditions = (Array.isArray(f.conditions) ? f.conditions : []).filter((c) => c && typeof c === "object" && takenOperators(c.property).includes(c.operator)
    && (c.values === undefined || (Array.isArray(c.values) && c.values.every((v) => typeof v === "string"))));
  return { match: f.match === "any" ? "any" : "all", conditions: conditions.map((c) => ({ property: c.property, operator: c.operator, values: c.values || [] })) };
}

// shownDefinition is what the Issues page shows of a view whose definition is saved, as the address's params change it:
// layout, filter, groupBy, sort, properties, groupLayout and emptyGroups each replace that part of it. A part the
// address holds but that isn't one leaves the view's as it is.
export function shownDefinition(saved, params) {
  const d = { ...saved };
  if (["table", "board"].includes(params.get("layout"))) d.layout = params.get("layout");
  if (params.has("filter")) d.filter = filterOf(params.get("filter")) || saved.filter;
  if (params.has("groupBy")) d.groupBy = namesOf(params.get("groupBy"), groupProperties).slice(0, 2);
  if (d.layout === "board") d.groupBy = boardGrouping(d.groupBy);
  if (params.has("sort")) d.sort = sortOf(params.get("sort"));
  if (params.has("properties")) d.properties = namesOf(params.get("properties"), shownProperties);
  if (["grids", "tree"].includes(params.get("groupLayout"))) d.groupLayout = params.get("groupLayout");
  if (["true", "false"].includes(params.get("emptyGroups"))) d.emptyGroupsShown = params.get("emptyGroups") === "true";
  return d;
}

// The parts of a definition, each with the address's param that changes it and how the param writes it.
const parts = [
  ["layout", "layout", (d) => d.layout],
  ["filter", "filter", (d) => JSON.stringify(d.filter)],
  ["groupBy", "groupBy", (d) => d.groupBy.join(",")],
  ["sort", "sort", (d) => d.sort.join(",")],
  ["properties", "properties", (d) => d.properties.join(",")],
  ["groupLayout", "groupLayout", (d) => d.groupLayout],
  ["emptyGroupsShown", "emptyGroups", (d) => String(d.emptyGroupsShown)],
];

// changedParts are the parts of a definition shown that differ from the one saved.
export const changedParts = (saved, shown) => parts.filter(([, , write]) => write(saved) !== write(shown)).map(([part]) => part);

// changesOf are the address's params that make shown of saved: one for each part that differs, and the search text q,
// when there is one.
export function changesOf(saved, shown, q = "") {
  const params = new URLSearchParams();
  for (const [, param, write] of parts) if (write(saved) !== write(shown)) params.set(param, write(shown));
  if (q) params.set("q", q);
  return params;
}

// laidOut is a definition shown in another layout. A board needs a grouping, so a view without one groups by status
// there; back in the view's own layout, its own grouping returns unless the viewer picked another meanwhile.
export function laidOut(saved, shown, layout) {
  if (layout === "board") return { ...shown, layout, groupBy: boardGrouping(shown.groupBy) };
  return { ...shown, layout, groupBy: boardGrouping(saved.groupBy).join() === shown.groupBy.join() ? saved.groupBy : shown.groupBy };
}

// listedKind is the kind of issue that a list with filter shows, which its words name: epic for one that asks for epics
// alone, as the view Epics does, and issue for any other.
export function listedKind(filter) {
  const epics = filter.conditions.some((c) => epicsAsked(c)) && (filter.match === "all" || filter.conditions.length === 1);
  return epics ? "epic" : "issue";
}
// epicsAsked is whether a condition asks for epics alone.
export const epicsAsked = (c) => c.property === "kind" && c.values.length === 1 && ((c.operator === "is" && c.values[0] === "epic") || (c.operator === "is_not" && c.values[0] === "issue"));

// issueNumber is the number of the issue that value names by its key and number, such as ACME-12, or by its number alone,
// as text; undefined when it names none.
export const issueNumber = (value) => /^(?:[A-Za-z][A-Za-z0-9]*-)?(\d+)$/.exec(value?.trim())?.[1];

// viewAddress is the address of the view at path with params, and with issueKey, the issue its side panel shows, when
// there is one.
export function viewAddress(path, issueKey, params = new URLSearchParams()) {
  const shown = new URLSearchParams(params);
  if (issueKey) shown.set("issue", issueKey);
  return path + (shown.size ? "?" + shown : "");
}

// filterParams are the address's params that show a view filtered by conditions alone, all of them, as a link to such
// a list holds them: a label's issues.
export const filterParams = (conditions) => new URLSearchParams({ filter: JSON.stringify({ match: "all", conditions }) });

// patchOf is the part of a definition shown that differs from the one saved, as a view's merge patch changes it.
export const patchOf = (saved, shown) => Object.fromEntries(changedParts(saved, shown).map((part) => [part, shown[part]]));

// requestFilter is the filter the API answers for a definition shown and the search text q: its conditions, then text
// contains q. With "Any of", the search is one of the conditions an issue may meet.
export function requestFilter(shown, q = "") {
  const conditions = [...shown.filter.conditions, ...(q ? [{ property: "text", operator: "contains", values: [q] }] : [])];
  return { match: shown.filter.match, conditions };
}

// queryOf is the API's query for a definition shown: its filter, grouping and sort, each left out when it has
// none, which with no view means every issue, ungrouped, newest first; the repository a repository's tab is about; and the
// number of the epic whose page it is, whose issues stand in the epic's own order when the definition has no sort.
function queryOf(shown, { q = "", repository = "", epicNumber = null } = {}, grouped = true) {
  const params = new URLSearchParams();
  const filter = requestFilter(shown, q);
  if (filter.conditions.length) params.set("filter", JSON.stringify(filter));
  if (grouped && shown.groupBy.length) params.set("groupBy", shown.groupBy.join(","));
  if (repository) params.set("repository", repository);
  if (epicNumber) params.set("epicNumber", String(epicNumber));
  return params;
}

// groupsPath is the API's path of how many issues a definition shown holds, in all and in each group.
export function groupsPath(org, shown, options = {}) {
  const params = queryOf(shown, options);
  return "/orgs/" + org.slug + "/issues/groups" + (params.toString() ? "?" + params : "");
}

// leafPath is the API's path of the first page of a group's issues, by its values at each level of the grouping (none
// for an ungrouped list), limit at a time.
export function leafPath(org, shown, values, options = {}, limit = 50) {
  const params = queryOf(shown, options);
  if (shown.sort.length) params.set("sort", shown.sort.join(","));
  if (values.length) params.set("group", values.join(","));
  params.set("limit", String(limit));
  return "/orgs/" + org.slug + "/issues?" + params;
}

// choiceOf finds a principal, a label or a repository of choices by its ID.
const principalOf = (choices, id) => choices.members.find((m) => m.userID === id) || choices.agents.find((a) => a.id === id);
const principalName = (p) => p?.displayName || p?.name;
// epicOf finds an epic of choices by the identifier or the number that names it.
const epicOf = (choices, name) => choices.epics.find((e) => String(e.number) === issueNumber(name));
// epicName is an epic's identifier and its subject line, as a group or a menu names it.
export const epicName = (epic) => epic.identifier + " " + plainSubject(epic.title);

// valueWord is the word for a value of a condition on property.
export function valueWord(property, value, choices, meID = null) {
  switch (property) {
    case "epic": {
      const epic = epicOf(choices, value);
      return value === "none" ? "no epic" : epic ? plainSubject(epic.title) : issueNumber(value) === value ? "an epic" : value;
    }
    case "status": return issueStatuses[value]?.word || value;
    case "priority": return issuePriorities[value]?.word || value;
    case "estimate": return issueEstimates[value]?.word || value;
    case "assignee": case "creator":
      if (value === "me" || value === meID) return "me";
      return value === "none" ? "nobody" : principalName(principalOf(choices, value)) || "someone";
    case "labels": return value === "none" ? "no label" : choices.labels.find((l) => l.id === value)?.name || "a label";
    case "repository": return value === "none" ? "no repository" : choices.repositories.find((r) => r.id === value)?.slug || "a repository";
    case "created": case "updated": case "closed": return new Date(value).toLocaleDateString(undefined, { dateStyle: "medium" });
    case "text": return "“" + value + "”";
  }
  return value;
}

// conditionWords is a condition as its chip says it, such as "Status is not Delivered, Canceled": three values at
// most, then how many more. A condition on branches or relations names how many it lists.
export function conditionWords(c, choices, meID = null) {
  const head = propertyWords[c.property] + " " + operatorWords[operatorOf(c)];
  if (!c.values?.length) return head;
  if (c.property === "branches" || c.property === "relations") return head + " one of " + c.values.length;
  const words = c.values.map((v) => valueWord(c.property, v, choices, meID));
  return head + " " + (words.length > 3 ? words.slice(0, 2).join(", ") + " and " + (words.length - 2) + " more" : words.join(", "));
}

// sortWords says what a sort sorts by, as the Sort button names it: when it names nothing, newest first, or in an epic the
// order its issues were dragged into.
export const sortWords = (sort, inEpic = false) => (sort.length ? sort.map((k) => propertyWords[k.replace(/^-/, "")]).join(", ") : inEpic ? "Manual" : "Newest first");
// groupWords says what a grouping groups by, as the Group button names it.
export const groupWords = (groupBy) => (groupBy.length ? groupBy.map((p) => propertyWords[p]).join(", ") : "None");

// groupWord is the word for a group of a grouping by property, from what the group names.
export function groupWord(property, g) {
  switch (property) {
    case "status": return issueStatuses[g.value]?.word || g.value;
    case "priority": return issuePriorities[g.value]?.word || g.value;
    case "estimate": return issueEstimates[g.value]?.word || g.value;
    case "assignee": return g.value === "none" ? "Unassigned" : principalName(g.principal) || "Someone since gone";
    case "creator": return g.value === "none" ? "Someone since gone" : principalName(g.principal) || "Someone since gone";
    case "labels": return g.value === "none" ? "No label" : g.label?.name || "A label";
    case "epic": return g.value === "none" ? "No epic" : g.epic ? epicName(g.epic) : "An epic";
    case "repository": return g.value === "none" ? "No repository" : g.repository?.slug || "A repository";
  }
  return g.value;
}

// rankOf orders the groups of a grouping by property as the API does: statuses in their workflow, priorities from
// urgent, estimates from the smallest, people, labels and repositories by name, and epics by subject line. none comes last.
function rankOf(property, g) {
  if (g.value === "none") return null;
  switch (property) {
    case "status": return String(Object.keys(issueStatuses).indexOf(g.value) + 1).padStart(2, "0");
    case "priority": return issuePriorities[g.value]?.rank ?? null;
    case "estimate": return issueEstimates[g.value]?.rank ?? null;
    case "assignee": case "creator": return (principalName(g.principal) || "").toLowerCase();
    case "labels": return (g.label?.name || "").toLowerCase();
    case "epic": return (g.epic?.title || "").toLowerCase();
    case "repository": return (g.repository?.name || "").toLowerCase();
  }
  return g.value;
}

// knownGroups are every group a grouping by property may hold, each without issues: the statuses, priorities and
// estimates, and the organization's members and agents, labels, open epics, each with none, and repositories (only the one
// a repository's tab is about), without none, since every issue belongs to one.
function knownGroups(property, choices, repositoryID) {
  const none = { value: "none", count: 0 };
  const people = [...choices.members.map((m) => ({ value: m.userID, count: 0, principal: { id: m.userID, displayName: m.displayName } })),
    ...choices.agents.map((a) => ({ value: a.id, count: 0, principal: { id: a.id, displayName: a.name } }))];
  switch (property) {
    case "status": return Object.keys(issueStatuses).map((value) => ({ value, count: 0 }));
    case "priority": return Object.keys(issuePriorities).map((value) => ({ value, count: 0 }));
    case "estimate": return Object.keys(issueEstimates).map((value) => ({ value, count: 0 }));
    case "assignee": case "creator": return [...people, none];
    case "labels": return [...choices.labels.map((l) => ({ value: l.id, count: 0, label: l })), none];
    case "epic": return [...choices.epics.filter((e) => e.open).map((e) => ({ value: String(e.number), count: 0, epic: e })), none];
    case "repository": return [...choices.repositories.filter((r) => !repositoryID || r.id === repositoryID).map((r) => ({ value: r.id, count: 0, repository: r }))];
  }
  return [];
}

// allowedBy is whether a filter lets a group of a grouping by property hold issues: a filter that every issue must
// meet rules out the values its conditions on the property exclude.
function allowedBy(filter, property, value, meID) {
  if (filter.match !== "all" && filter.conditions.length > 1) return true;
  return filter.conditions.filter((c) => c.property === property).every((c) => {
    const values = (c.values || []).map((v) => (v === "me" ? meID : property === "epic" ? issueNumber(v) || v : v));
    switch (c.operator) {
      case "is": case "any_of": return values.includes(value);
      case "is_not": case "none_of": return !values.includes(value);
      case "is_set": return value !== "none";
      case "is_not_set": return value === "none";
    }
    return true;
  });
}

// shownGroups are the groups of the first grouping a table shows, from the API's (only those that hold issues): with
// emptyGroupsShown, also each group it may hold that the filter doesn't rule out, without issues, in the API's order.
export function shownGroups(answer, shown, choices, { meID = null, repositoryID = "" } = {}) {
  if (!shown.emptyGroupsShown || !shown.groupBy.length) return answer.groups;
  const property = shown.groupBy[0];
  const byValue = new Map(answer.groups.map((g) => [g.value, g]));
  const extra = knownGroups(property, choices, repositoryID).filter((g) => !byValue.has(g.value) && allowedBy(shown.filter, property, g.value, meID));
  return ranked(property, [...answer.groups, ...extra]);
}

// ranked are the groups of a grouping by property in the API's order (rankOf), those that rank alike as they came.
function ranked(property, groups) {
  const ranks = groups.map((g, n) => ({ g, n, rank: rankOf(property, g) }));
  ranks.sort((a, b) => (a.rank === null) - (b.rank === null) || (a.rank === null ? 0 : a.rank < b.rank ? -1 : a.rank > b.rank ? 1 : 0) || a.n - b.n);
  return ranks.map((r) => r.g);
}

// boardOf is a board's columns and swim-lanes, from the API's groups: a column for each group the first grouping may
// hold that the filter doesn't rule out, with issues or without, so that a card can move to any of them; and a lane for
// each group of the second that holds issues, counting the cards in its row, or null for a board without lanes.
export function boardOf(answer, shown, choices, options = {}) {
  const [, lanesProperty] = shown.groupBy;
  const columns = shownGroups(answer, { ...shown, emptyGroupsShown: true }, choices, options);
  if (!lanesProperty) return { columns, lanes: null };
  const lanes = new Map();
  for (const g of columns.flatMap((c) => c.groups || [])) lanes.set(g.value, { ...g, count: g.count + (lanes.get(g.value)?.count || 0) });
  return { columns, lanes: ranked(lanesProperty, [...lanes.values()]) };
}

// valuesOfGroup give an issue the value of a group g of a grouping by each property, in place of the value from: a card
// that leaves a label's column takes the label it moves to instead, and keeps its others, or none in No label's.
const valuesOfGroup = {
  status: (i, g) => ({ status: g.value }), priority: (i, g) => ({ priority: g.value }), estimate: (i, g) => ({ estimate: g.value }),
  assignee: (i, g) => ({ assignee: g.principal }), repository: (i, g) => ({ repository: g.repository }),
  epic: (i, g) => ({ epic: g.epic }),
  labels: (i, g, from) => ({ labels: g.value === "none" ? [] : [...i.labels.filter((l) => l.id !== from.value && l.id !== g.value), g.label] }),
};
// patchesOf are the merge patches that save each property of an issue as it is.
const patchesOf = {
  status: (i) => ({ status: i.status }), priority: (i) => ({ priority: i.priority }), estimate: (i) => ({ estimate: i.estimate }),
  assignee: (i) => ({ assigneeID: i.assignee?.id ?? null }), repository: (i) => ({ repositoryID: i.repository?.id ?? null }),
  epic: (i) => ({ epicNumber: i.epic?.number ?? null }), labels: (i) => ({ labelIDs: i.labels.map((l) => l.id) }),
};

// movedIssue is what dropping issue's card changes, from the cell of groups from to the cell of groups to, the column's
// and then the lane's on a board grouped by groupBy: the issue as it will be, and the merge patch that makes it so. It is
// null for a drop that changes nothing, for one on another creator's lane, since nobody changes who created an issue, for
// an epic's on another epic, since an epic is in none, and for one on No repository, since every issue belongs to one.
export function movedIssue(issue, groupBy, from, to) {
  const changed = groupBy.filter((p, n) => from[n].value !== to[n].value);
  if (!changed.length || changed.includes("creator") || (issue.kind === "epic" && changed.includes("epic")) ||
    (changed.includes("repository") && to[groupBy.indexOf("repository")].value === "none")) return null;
  const moved = changed.reduce((i, p) => ({ ...i, ...valuesOfGroup[p](i, to[groupBy.indexOf(p)], from[groupBy.indexOf(p)]) }), issue);
  return { issue: moved, patch: Object.assign({}, ...changed.map((p) => patchesOf[p](moved))) };
}

// movedCounts is the API's counts of a list's groups once an issue left the group at from for the one at to, each the
// groups of one level after another: a group left without issues goes, and one that gets its first joins. On a list
// grouped by labels an issue is in a group for each of its labels, so it may leave one alone, or join one alone: to or
// from is null then.
export function movedCounts(answer, from, to) {
  const counted = (groups, [at, ...inner], change) => {
    const old = groups.find((g) => g.value === at.value) || { ...at, count: 0, groups: [] };
    const next = { ...old, count: old.count + change, ...(inner.length ? { groups: counted(old.groups, inner, change) } : {}) };
    return [...groups.map((g) => (g.value === at.value ? next : g)), ...(groups.includes(old) ? [] : [next])].filter((g) => g.count > 0);
  };
  const left = from ? counted(answer.groups, from, -1) : answer.groups;
  return { ...answer, groups: to ? counted(left, to, 1) : left };
}

// placeAmong is the place that a drop at y gives the issue of number in a list's group: beside another of items, each a
// number with its element's top and bottom, in their order. It answers the index the issue takes among them, and the
// number of the issue it comes before or, at the group's end, after. It is null where no other issue is, and where the issue
// already stands.
export function placeAmong(items, number, y) {
  const others = items.filter((item) => item.number !== number);
  if (!others.length) return null;
  const next = others.findIndex(({ top, bottom }) => y < (top + bottom) / 2);
  const index = next < 0 ? others.length : next;
  if (items.findIndex((item) => item.number === number) === index) return null;
  return { index, ...(next < 0 ? { afterNumber: others.at(-1).number } : { beforeNumber: others[next].number }) };
}

// selectedAfter is the rows selected after a click on row key, of the rows keys in their order, with selected those
// selected before and anchor the row a range starts at: alone, with Shift the range from anchor to it, with ⌘ or Ctrl
// (toggle) it added or taken away. It answers the selection and the anchor after it.
export function selectedAfter(keys, selected, anchor, key, { range = false, toggle = false } = {}) {
  if (range && anchor !== null && keys.includes(anchor)) {
    const [from, to] = [keys.indexOf(anchor), keys.indexOf(key)].sort((a, b) => a - b);
    return { selected: new Set(keys.slice(from, to + 1)), anchor };
  }
  if (toggle) {
    const next = new Set(selected);
    if (next.has(key)) next.delete(key); else next.add(key);
    return { selected: next, anchor: key };
  }
  return { selected: new Set([key]), anchor: key };
}

// movedSelection is the row an arrow key moves the selection to, from the one at, of keys in their order: by steps
// (1 down, -1 up), stopping at either end; the first row when nothing is selected.
export function movedSelection(keys, at, step) {
  if (!keys.length) return null;
  const n = keys.indexOf(at);
  if (n < 0) return keys[step > 0 ? 0 : keys.length - 1];
  return keys[Math.min(keys.length - 1, Math.max(0, n + step))];
}

// movedPlace is the place of the card an arrow key moves the selection to, from the card at, each { lane, column, index }:
// counts holds how many cards each cell shows, by lane and then by column. Up and down go on in the column's next lane,
// and left and right go to the lane's next column with cards, as far down it as they can. It answers at when there is
// none that way, the first card when at is null, and null when there is no card.
export function movedPlace(counts, at, key) {
  if (!at) {
    const lane = counts.findIndex((cells) => cells.some((n) => n));
    return lane < 0 ? null : { lane, column: counts[lane].findIndex((n) => n), index: 0 };
  }
  const step = key === "ArrowDown" || key === "ArrowRight" ? 1 : -1;
  if (key === "ArrowLeft" || key === "ArrowRight") {
    let column = at.column + step;
    while (counts[at.lane][column] === 0) column += step;
    const count = counts[at.lane][column];
    return count ? { lane: at.lane, column, index: Math.min(at.index, count - 1) } : at;
  }
  if (at.index + step >= 0 && at.index + step < counts[at.lane][at.column]) return { ...at, index: at.index + step };
  let lane = at.lane + step;
  while (counts[lane]?.[at.column] === 0) lane += step;
  return counts[lane] ? { lane, column: at.column, index: step > 0 ? 0 : counts[lane][at.column] - 1 } : at;
}

// movedProperty is properties with from moved next to to, before it or after it, as a drop of a column's header on
// another's moves its column.
export function movedProperty(properties, from, to, after) {
  const rest = properties.filter((p) => p !== from);
  const at = rest.indexOf(to);
  if (at < 0 || !properties.includes(from)) return properties;
  rest.splice(after ? at + 1 : at, 0, from);
  return rest;
}

// toggledProperty is properties with property shown, or no longer: one shown again takes its place among those shown
// in the Properties menu's order.
export function toggledProperty(properties, property) {
  if (properties.includes(property)) return properties.filter((p) => p !== property);
  const later = shownProperties.slice(shownProperties.indexOf(property) + 1);
  const at = properties.findIndex((p) => later.includes(p));
  return at < 0 ? [...properties, property] : [...properties.slice(0, at), property, ...properties.slice(at)];
}
