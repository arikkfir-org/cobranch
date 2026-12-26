// A view of an organization's issues, as its Issues page and a repository's Issues tab show it (Figma "Issues · View"
// and the screens beside it): the view bar over the filters and the table (lib/issuetable.js) or the board
// (lib/issueboard.js). The view bar picks the view, changes its layout, grouping, sort and properties, counts its issues, and saves a change, or acts on the view (More). The
// filters search the issues' text, and hold the view's conditions as chips, each opening its editor, all of them or
// any of them met. A change lives in the address (lib/issueviews.js) until Save keeps it in the view, Save as new view
// keeps it as a new one, or Reset drops it. A repository's tab shows the same views, about the repository alone, and an epic's
// page (Figma "Epic") those of its issues, in the order they were dragged into while the view has no sort.

import { api } from "./api.js";
import { ask, openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { plural } from "./format.js";
import { checkbox, failure, field, input, selectBox } from "./forms.js";
import { avatar, icon } from "./icons.js";
import { issueBoard } from "./issueboard.js";
import { issuePanel } from "./issuepanel.js";
import { holdsIssues, issueCan, issueChoices, issuePath, item, labelTag, propertyIcon } from "./issues.js";
import { issueTable } from "./issuetable.js";
import { alikeProperties, changedParts, changesOf, conditionOf, conditionWords, editedCondition, epicName, epicsAsked, filterProperties, groupProperties, groupWords, issueEstimates,
  issueKinds, issueNumber, issuePriorities, laidOut, listedKind, operatorOf, operatorsOf, operatorWords, patchOf, propertyWords, savedDefinition, shownDefinition, shownProperties, sortProperties, sortWords,
  takesValues, toggledProperty, viewAddress } from "./issueviews.js";
import { readTagged } from "./live.js";
import { closeMenu, popover } from "./menu.js";
import { visiting } from "./organization.js";
import { go } from "./router.js";
import { readSectionAgain } from "./sidebar.js";
import { base, me } from "./state.js";
import { issueStatuses } from "./statusicons.js";

// viewIcons are the icons of the built-in views, in the views menu and the sidebar; a saved view shows a pin once the
// viewer pinned it.
export const viewIcons = { all: "layers", board: "kanban", mine: "user", epics: "boxes" };
// viewHref is the path of a view on the organization's Issues, on a repository's tab, or on an epic's page.
export const viewHref = (org, { repository, epic }, id) => (epic ? issuePath(org, epic) : "/" + org.slug + (repository ? "/" + repository.slug : "") + "/issues") + (id === "all" ? "" : "/views/" + encodeURIComponent(id));

// issuesView is a view of org's issues, of those about repository on its tab, or of those of epic on its page, by its ID:
// the view bar, the filters and the issues, as the address changes the view. An epic's page shows view All issues
// ungrouped, so its order shows whole. can is what the viewer may do at the organization. choicesRead are what the
// issues' menus offer (issueChoices), read when not given.
export async function issuesView({ org, can: orgCan, repository = null, epic = null, choicesRead = issueChoices(org), viewID = "all" }) {
  const viewPath = "/orgs/" + org.slug + "/issue-views/" + encodeURIComponent(viewID);
  let answer;
  const listed = api("GET", "/orgs/" + org.slug + "/issue-views").then((d) => d.views).catch(() => []);
  try {
    answer = await readTagged(viewPath);
  } catch (err) {
    if (err.status === 404) return [noSuchView(org, { repository, epic }, viewID)];
    throw err;
  }
  const choices = await choicesRead;
  const can = issueCan(orgCan, choices.repositories);
  const v = { org, can, orgCan, repository, epic, view: answer.data, viewTag: answer.tag, views: await listed, choices, error: failure() };
  v.path = viewHref(org, v, v.view.id);
  v.saved = savedDefinition(epic && v.view.id === "all" ? { definition: { ...v.view.definition, groupBy: [] } } : v.view);
  const params = new URLSearchParams(location.search);
  v.shown = shownDefinition(v.saved, params);
  v.q = params.get("q")?.trim() || "";
  // The identifier of the one issue the side panel shows, which the address names, so a link to it opens the panel too.
  v.issueKey = params.get("issue");
  const number = issueNumber(v.issueKey);
  v.count = h("span", { class: "issues-count" });
  // The numbers of the issues selected, as text, and the one a range starts at (lib/issuegroups.js).
  v.selection = { numbers: new Set(number ? [number] : []), anchor: number || null };
  v.body = issuesBody({ org, can, choices: v.choices, repository, epic, followKind: epic ? "epic" : "lists", viewID: v.view.id, fail: (err) => v.error.fail(err), empty: () => noIssues(v),
    onCount: (n) => { v.count.textContent = n === null ? "" : plural(n, listedKind(v.shown.filter)); }, onProperties: (properties) => change(v, { ...v.shown, properties }), selection: v.selection, onSelect: () => v.panel.show() });
  v.panel = issuePanel({ org, can, choices: v.choices, selection: v.selection, onName: (identifier) => { v.issueKey = identifier; keepAddress(v, location.hash); }, onClose: () => {
    Object.assign(v.selection, { numbers: new Set(), anchor: null });
    v.body.mark();
    v.panel.show();
  } });
  v.bar = viewBar(v);
  v.filters = filterRow(v);
  await Promise.all([v.body.show(v.shown, v.q), v.panel.show()]);
  return [v.error.el, v.bar.el, v.filters.el, h("div", { class: "issues-body" }, v.body.el, v.panel.el)];
}

// issuesBody is a view's issues in one element, whatever their layout: as a table or as a board, each made of options
// when it first shows. Both take the same options and answer the same (lib/issuetable.js).
function issuesBody(options) {
  const el = h("div", { class: "issues-view-content" });
  const bodies = {};
  let body = null;
  const show = async (shown, q) => {
    const next = bodies[shown.layout] ??= (shown.layout === "board" ? issueBoard : issueTable)(options);
    if (body !== next) body?.stop();
    body = next;
    await next.show(shown, q);
    if (body === next && next.el.parentElement !== el) el.replaceChildren(next.el);
  };
  return { el, show, mark: () => body.mark() };
}

// keepAddress writes v to the address: what the viewer changed of the view, and the issue its side panel shows.
const keepAddress = (v, hash = "") => history.replaceState(null, "", base + viewAddress(v.path, v.issueKey, changesOf(v.saved, v.shown, v.q)).slice(1) + hash);

// change shows v with the definition shown, writing its changes to the address in place of the ones before.
function change(v, shown) {
  v.error.el.hidden = true;
  v.shown = shown;
  keepAddress(v);
  v.bar.refresh();
  v.filters.refresh();
  return v.body.show(shown, v.q);
}

// editsView is whether the viewer may change v's view and delete it: a personal view is its owner's alone, a shared
// one takes issues.write on any repository for its owner and issues.manage at the organization for anyone else, and nobody changes a built-in view.
function editsView(v) {
  const { view } = v;
  if (view.builtIn || !me || visiting(v.org)) return false;
  if (!view.shared) return view.owner?.id === me.id;
  return view.owner?.id === me.id ? holdsIssues(v.org, "issues.write") : v.orgCan("issues.manage");
}

// maxSearch is the longest text the API takes as a condition's value, so the search box holds no more.
const maxSearch = 200;

// barButton is a Small Ghost button of the view bar: its icon, its label and a chevron.
const barButton = (glyph, label) => {
  const text = h("span", {}, label);
  return { el: h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu" }, icon(glyph), text, icon("chevron-down")), text };
};

// viewBar is the view bar: the views menu, whether the view shows as a table or a board, Group, Sort and Properties, then the count and, while the address
// changes the view, Reset, Save as new view and, for a viewer who may change the view, Save; otherwise More.
function viewBar(v) {
  const group = barButton("layers", "");
  group.el.addEventListener("click", () => popover(group.el, "start", () => groupPanel(v), "menu-panel issues-group-panel"));
  const sort = barButton("arrow-up-down", "");
  sort.el.addEventListener("click", () => popover(sort.el, "start", () => sortPanel(v), "menu-panel issues-sort-panel"));
  const properties = barButton("table", "Properties");
  properties.el.addEventListener("click", () => popover(properties.el, "start", () => propertyItems(v), "issues-properties-menu"));
  const actions = h("div", { class: "issues-view-actions" });
  const layout = h("div", { class: "issues-layout" });
  const refresh = () => {
    layout.replaceChildren(segmented([["table", "Table"], ["board", "Board"]], v.shown.layout, (picked) => change(v, laidOut(v.saved, v.shown, picked)), "Layout"));
    group.text.textContent = "Group: " + groupWords(v.shown.groupBy);
    sort.text.textContent = "Sort: " + sortWords(v.shown.sort, Boolean(v.epic));
    actions.replaceChildren(...(changedParts(v.saved, v.shown).length ? editActions(v) : [moreButton(v)]));
  };
  refresh();
  return { el: h("div", { class: "issues-view-bar" }, viewsButton(v), layout, h("span", { class: "issues-view-divider", "aria-hidden": "true" }), group.el, sort.el, properties.el,
    h("span", { class: "issues-spacer" }), v.count, actions), refresh };
}

// viewsButton is the button that names the view shown and opens the views menu.
export function viewsButton(v) {
  const button = h("button", { class: "btn", type: "button", "aria-haspopup": "menu" }, h("span", {}, "View: " + v.view.name), icon("chevron-down"));
  button.addEventListener("click", () => popover(button, "start", () => viewItems(v), "issues-views-menu"));
  return button;
}

// viewItems are the views menu's items, under their headings: the built-in views, those shared with the organization,
// and the viewer's own; the one shown checked. Each opens its view, on the repository's tab when the page is one. A
// note says what a view is. An epic's page leaves out view Epics, since an epic holds none.
function viewItems(v) {
  const link = (view) => h("a", { class: "menu-item", href: base + viewHref(v.org, v, view.id).slice(1), "data-nav": "", role: "menuitemradio",
    "aria-checked": String(view.id === v.view.id), onclick: () => closeMenu() }, icon(viewIcons[view.id] || (view.pinned ? "pin" : "layers")), h("span", {}, view.name));
  const views = (v.views.length ? v.views : [v.view]).filter((view) => !(v.epic && view.id === "epics"));
  const section = (heading, list) => (list.length ? [h("div", { class: "menu-heading" }, heading), list.map(link)] : []);
  return [section("Built in", views.filter((view) => view.builtIn)), section("Shared with " + v.org.name, views.filter((view) => !view.builtIn && view.shared)),
    section("Yours", views.filter((view) => !view.builtIn && !view.shared)),
    h("hr", { class: "menu-divider" }), h("p", { class: "menu-note" }, "A view sets which issues show and how they are laid out.")];
}

// segmented is a Segmented control of choices, each a value and its word, the one at value pressed; pick hears the one
// pressed. label names it where nothing beside it does.
function segmented(choices, value, pick, label = null) {
  const el = h("div", { class: "segmented", role: "group", "aria-label": label });
  const draw = (now) => el.replaceChildren(...choices.map(([choice, word]) => h("button", { type: "button", "aria-pressed": String(choice === now),
    onclick: () => { draw(choice); pick(choice); } }, word)));
  draw(value);
  return el;
}

// offeredProperties are those of properties that a menu offers: without those every issue of the list has alike, unless the
// view uses one, in used.
const offeredProperties = (v, properties, used = []) => properties.filter((p) => !alikeProperties(v).includes(p) || used.includes(p));

// groupPanel is Group's panel. On a table, it is what the issues group by and then by, how the groups draw, and whether
// empty groups show; on a board, the property of its columns, which it always has and which is never the creator, and the
// property of its swim-lanes.
function groupPanel(v) {
  const board = v.shown.layout === "board";
  const offered = offeredProperties(v, groupProperties, v.shown.groupBy);
  const options = (chosen, other) => [board && !other ? null : h("option", { value: "" }, "Nothing"),
    ...offered.filter((p) => p !== other && !(board && !other && p === "creator")).map((p) => h("option", { value: p, selected: p === chosen }, propertyWords[p]))];
  const first = h("select", {}, options(v.shown.groupBy[0] || "", ""));
  const second = h("select", {}, options(v.shown.groupBy[1] || "", v.shown.groupBy[0]));
  second.disabled = !first.value;
  const regroup = () => {
    const groupBy = [first.value, second.value].filter((p, n, all) => p && all.indexOf(p) === n && (n === 0 || all[0]));
    second.replaceChildren(...options(groupBy[1] || "", groupBy[0]));
    second.disabled = !groupBy.length;
    change(v, { ...v.shown, groupBy });
  };
  first.addEventListener("change", regroup);
  second.addEventListener("change", regroup);
  if (board) return [field("Columns", selectBox(first)), field("Swim-lanes", selectBox(second))];
  const empty = h("input", { type: "checkbox", checked: v.shown.emptyGroupsShown, onchange: () => change(v, { ...v.shown, emptyGroupsShown: empty.checked }) });
  return [field("Group by", selectBox(first)), field("Then by", selectBox(second)),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Draw groups as"),
      segmented([["grids", "Separate grids"], ["tree", "One tree"]], v.shown.groupLayout, (groupLayout) => change(v, { ...v.shown, groupLayout }))),
    checkbox(empty, "Show empty groups")];
}

// sortPanel is Sort's panel: a row for each property the issues sort by, three at most, each from the largest
// (Descending) or the smallest (Ascending), and Add sort; newest first breaks every tie. In an epic, a note says what the
// issues' own order is while no sort hides it.
function sortPanel(v) {
  const rows = h("div", { class: "issues-sort-rows" });
  const note = h("p", { class: "menu-note" });
  const set = (sort) => {
    change(v, { ...v.shown, sort });
    draw();
  };
  const draw = () => {
    const sort = v.shown.sort;
    const used = sort.map((k) => k.replace(/^-/, ""));
    const offered = offeredProperties(v, sortProperties, used);
    note.textContent = v.epic && !sort.length ? "Drag an issue up or down to place it. The order is the epic's, the same for everyone. A sort hides it, and changes nothing in it."
      : "Newest first breaks every tie. Issues without the property come last, either way.";
    rows.replaceChildren(...sort.map((key, n) => {
      const property = used[n];
      const select = h("select", { "aria-label": "Sort by" }, offered.filter((p) => p === property || !used.includes(p))
        .map((p) => h("option", { value: p, selected: p === property }, propertyWords[p])));
      select.addEventListener("change", () => set(sort.map((k, m) => (m === n ? (k.startsWith("-") ? "-" : "") + select.value : k))));
      return h("div", { class: "issues-sort-row" }, selectBox(select),
        segmented([["-", "Descending"], ["", "Ascending"]], key.startsWith("-") ? "-" : "", (way) => set(sort.map((k, m) => (m === n ? way + property : k)))),
        h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Remove this sort", title: "Remove this sort",
          onclick: () => set(sort.filter((k, m) => m !== n)) }, icon("x")));
    }), h("button", { class: "btn btn-ghost btn-sm", type: "button", disabled: sort.length >= 3,
      onclick: () => set([...sort, "-" + ["priority", "updated", "created", "status", "estimate"].concat(offered).find((p) => !used.includes(p))]) },
    icon("plus"), "Add sort"));
  };
  draw();
  return [rows, note];
}

// propertyItems are Properties' items: what the table or a card shows of each issue, each checked while it shows, but not what
// every issue has alike. The last one checked stays, since a view that names none shows the default ones.
function propertyItems(v) {
  return [offeredProperties(v, shownProperties).map((p) => {
    const b = h("button", { class: "menu-item", type: "button", role: "menuitemcheckbox", "aria-checked": String(v.shown.properties.includes(p)),
      onclick: () => {
        if (v.shown.properties.length === 1 && v.shown.properties[0] === p) return;
        change(v, { ...v.shown, properties: toggledProperty(v.shown.properties, p) });
        b.setAttribute("aria-checked", String(v.shown.properties.includes(p)));
      } }, h("span", {}, propertyWords[p]));
    return b;
  }), v.shown.layout === "board" ? null : [h("hr", { class: "menu-divider" }), h("p", { class: "menu-note" }, "Drag a column's header to move it, and its edge to resize it.")]];
}

// editActions are the view bar's buttons while the address changes the view: Reset, which shows it as saved, Save as
// new view, and Save for a viewer who may change it. A visitor saves nothing.
function editActions(v) {
  const reset = h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => go(viewAddress(v.path, v.issueKey)) }, "Reset");
  if (!me || visiting(v.org)) return [reset];
  const saveNew = h("button", { class: "btn btn-sm", type: "button", onclick: () => saveDialog(v) }, "Save as new view");
  const save = h("button", { class: "btn btn-primary btn-sm", type: "button", onclick: async () => {
    save.disabled = true;
    try {
      await api("PATCH", "/orgs/" + v.org.slug + "/issue-views/" + encodeURIComponent(v.view.id), { definition: patchOf(v.saved, v.shown) },
        { "Content-Type": "application/merge-patch+json", "If-Match": v.viewTag });
      go(viewAddress(v.path, v.issueKey, new URLSearchParams(v.q ? { q: v.q } : {})), true);
    } catch (err) {
      v.error.fail(err);
      save.disabled = false;
    }
  } }, "Save");
  return editsView(v) ? [reset, saveNew, save] : [reset, saveNew];
}

// saveDialog saves the view as the address shows it as a new view, by the name the viewer gives it: shared with the
// organization, for a viewer with issues.write on any of its repositories who leaves it ticked, or their own.
function saveDialog(v) {
  const name = input({ name: "name", required: true, maxlength: 100, value: v.view.builtIn ? "" : v.view.name + " (copy)", autocomplete: "off" });
  const sharing = holdsIssues(v.org, "issues.write");
  const shared = h("input", { type: "checkbox", name: "shared", checked: sharing });
  openDialog({ title: "Save as new view", action: "Save view",
    body: [field("Name", name), sharing ? h("div", { class: "field" }, checkbox(shared, "Share it with everyone in " + v.org.name),
      h("span", { class: "field-help" }, "A shared view belongs to the organization: its members read it and pin it. Leave it unticked to keep the view to yourself.")) : null],
    submit: async () => {
      const view = await api("POST", "/orgs/" + v.org.slug + "/issue-views", { name: name.value.trim(), shared: sharing && shared.checked, definition: v.shown });
      go(viewHref(v.org, v, view.id));
    } });
  name.focus();
}

// moreButton is More, the view's actions: rename, pin or unpin, share or make personal, copy its link, and delete, each
// as the viewer may; a built-in view's link alone.
function moreButton(v) {
  const button = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "More", title: "More" }, icon("ellipsis"));
  button.addEventListener("click", () => popover(button, "end", (close) => viewActions(v, close), "issues-view-actions-menu"));
  return button;
}

// viewActions are More's items for v's view.
function viewActions(v, close) {
  const { view } = v;
  const path = "/orgs/" + v.org.slug + "/issue-views/" + encodeURIComponent(view.id);
  const run = (act) => async () => {
    close();
    try {
      await act();
    } catch (err) {
      v.error.fail(err);
    }
  };
  const again = () => go(location.pathname.slice(base.length - 1) + location.search, true);
  const patch = (body) => api("PATCH", path, body, { "Content-Type": "application/merge-patch+json", "If-Match": v.viewTag });
  const act = (glyph, word, fn, danger = false) => h("button", { class: "menu-item" + (danger ? " menu-item-danger" : ""), type: "button", role: "menuitem", onclick: run(fn) },
    icon(glyph), h("span", {}, word));
  const edits = editsView(v);
  const owner = !!me && view.owner?.id === me.id;
  return [
    edits ? act("pencil", "Rename", () => renameDialog(v, patch, again)) : null,
    !view.builtIn && me && !visiting(v.org) ? act("pin", view.pinned ? "Unpin from the sidebar" : "Pin to the sidebar",
      () => api(view.pinned ? "DELETE" : "PUT", path + "/pin").then(() => { readSectionAgain(v.org, "issues"); again(); })) : null,
    edits && view.shared && view.owner ? act("lock", "Make personal", () => patch({ shared: false }).then(again)) : null,
    owner && !view.shared && holdsIssues(v.org, "issues.write") ? act("users", "Share with " + v.org.name, () => patch({ shared: true }).then(again)) : null,
    act("link", "Copy link", () => navigator.clipboard.writeText(location.href)),
    edits ? [h("hr", { class: "menu-divider" }), act("trash-2", "Delete view", () => ask("Delete " + view.name, "Everyone who pinned it loses it from their sidebar.",
      "Delete view", () => api("DELETE", path, undefined, { "If-Match": v.viewTag }).then(() => { readSectionAgain(v.org, "issues"); go(viewHref(v.org, v, "all")); })), true)] : null,
  ];
}

// renameDialog renames v's view.
function renameDialog(v, patch, again) {
  const name = input({ name: "name", required: true, maxlength: 100, value: v.view.name, autocomplete: "off" });
  openDialog({ title: "Rename view", action: "Rename", body: [field("Name", name)],
    submit: () => patch({ name: name.value.trim() }).then(() => { readSectionAgain(v.org, "issues"); again(); }) });
  name.select();
}

// filterRow is the filters: the search box, which finds the text of the issues' subject lines and descriptions as it
// is typed (a page that draws itself again says its text again, which asks for nothing), the view's conditions as chips, Filter, which adds one, and whether the issues meet all of them or any.
function filterRow(v) {
  let typing = 0;
  const search = h("input", { type: "search", placeholder: "Search issues", "aria-label": "Search issues", maxlength: String(maxSearch), value: v.q, oninput: () => {
    clearTimeout(typing);
    typing = setTimeout(() => {
      if (search.value.trim() === v.q) return;
      v.q = search.value.trim();
      change(v, v.shown);
    }, 250);
  } });
  const chips = h("div", { class: "issues-conditions" });
  const add = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu" }, icon("list-filter"), "Filter");
  add.addEventListener("click", () => popover(add, "start", (close) => offeredProperties(v, filterProperties).map((p) =>
    h("button", { class: "menu-item", type: "button", role: "menuitem", onclick: () => { close(); conditionPanel(v, add, -1, p); } }, h("span", {}, propertyWords[p]))),
  "issues-add-filter-menu"));
  const match = h("div", { class: "issues-match" });
  const refresh = () => {
    const { conditions } = v.shown.filter;
    chips.replaceChildren(...conditions.map((c, n) => chip(v, c, n)));
    match.replaceChildren(conditions.length + (v.q ? 1 : 0) > 1 ? segmented([["all", "All of"], ["any", "Any of"]], v.shown.filter.match,
      (m) => change(v, { ...v.shown, filter: { ...v.shown.filter, match: m } })) : "");
  };
  refresh();
  return { el: h("div", { class: "issues-filters" }, h("div", { class: "input" }, icon("search"), search), chips, add, h("span", { class: "issues-spacer" }), match),
    refresh, clear: () => { search.value = ""; } };
}

// withConditions is the definition shown with the filter's conditions in place of its own.
const withConditions = (v, conditions) => ({ ...v.shown, filter: { ...v.shown.filter, conditions } });

// chip is a condition as a Small button that opens its editor; its x, or Delete, takes it away.
function chip(v, c, n) {
  const remove = () => change(v, withConditions(v, v.shown.filter.conditions.filter((x, m) => m !== n)));
  const x = icon("x", "Remove this filter");
  x.addEventListener("click", (e) => { e.stopPropagation(); remove(); });
  const edited = editedCondition(c);
  const button = h("button", { class: "btn btn-sm", type: "button", "aria-haspopup": edited ? "dialog" : null }, h("span", {}, conditionWords(c, v.choices, me?.id)), x);
  if (edited) button.addEventListener("click", () => conditionPanel(v, button, n, c.property));
  button.addEventListener("keydown", (e) => { if (e.key === "Delete" || e.key === "Backspace") remove(); });
  return button;
}

// conditionPanel is a condition's editor under anchor, for the condition at n of the filter, or a new one on property
// (n -1): its property and operator, then its values, each change shown at once. A condition whose operator takes
// values counts once it has one, and keeps its place among the others while it has none. The chips show the
// conditions anew once it closes.
function conditionPanel(v, anchor, n, property) {
  const old = v.shown.filter.conditions[n];
  const state = { n: old ? n : v.shown.filter.conditions.length, placed: Boolean(old), property, operator: old ? operatorOf(old) : operatorsOf(property)[0],
    values: old?.values || [] };
  const body = h("div", { class: "issues-condition" });
  const apply = () => {
    const c = conditionOf(state.property, state.operator, state.values);
    const conditions = [...v.shown.filter.conditions];
    conditions.splice(state.n, state.placed ? 1 : 0, ...(c ? [c] : []));
    state.placed = Boolean(c);
    change(v, withConditions(v, conditions));
  };
  const draw = () => body.replaceChildren(conditionHead(v, state, apply, draw), ...conditionValues(v, state, apply, draw));
  draw();
  popover(anchor, "start", () => [body], "menu-panel issues-condition-panel", () => v.filters.refresh());
}

// conditionHead is a condition editor's property and operator.
function conditionHead(v, state, apply, draw) {
  const property = h("select", { "aria-label": "Property" }, offeredProperties(v, filterProperties, [state.property])
    .map((p) => h("option", { value: p, selected: p === state.property }, propertyWords[p])));
  const operator = h("select", { "aria-label": "Operator" }, operatorsOf(state.property).map((o) => h("option", { value: o, selected: o === state.operator }, operatorWords[o])));
  property.addEventListener("change", () => {
    Object.assign(state, { property: property.value, operator: operatorsOf(property.value)[0], values: [] });
    apply();
    draw();
  });
  // A day stays a day, and a value of the property stays one, from one operator to another.
  const kind = (o) => (!takesValues(o) ? "none" : ["before", "after"].includes(o) ? "day" : "values");
  operator.addEventListener("change", () => {
    if (kind(operator.value) !== kind(state.operator)) state.values = [];
    state.operator = operator.value;
    apply();
    draw();
  });
  return h("div", { class: "issues-condition-head" }, selectBox(property), selectBox(operator));
}

// valueChoices are the values a condition on property offers to check, each with its word and what leads it.
export function valueChoices(v, property) {
  const { members, agents, labels, epics, repositories } = v.choices;
  const people = () => [...(me ? [{ value: "me", word: "Me", lead: avatar(me.displayName) }] : []),
    ...members.filter((m) => m.userID !== me?.id).map((m) => ({ value: m.userID, word: m.displayName, lead: avatar(m.displayName) })),
    ...agents.map((a) => ({ value: a.id, word: a.name, lead: avatar(a.name, true) }))];
  switch (property) {
    case "kind": return Object.entries(issueKinds).map(([value, k]) => ({ value, word: k.word, lead: propertyIcon("kind", value) }));
    case "status": return Object.entries(issueStatuses).map(([value, s]) => ({ value, word: s.word, lead: propertyIcon("status", value) }));
    case "priority": return Object.entries(issuePriorities).map(([value, p]) => ({ value, word: p.word, lead: propertyIcon("priority", value) }));
    case "estimate": return Object.entries(issueEstimates).map(([value, e]) => ({ value, word: e.word, lead: propertyIcon("estimate", value) }));
    case "assignee": case "creator": return people();
    case "labels": return labels.map((l) => ({ value: l.id, word: labelTag(l) }));
    case "epic": return [...epics.filter((e) => e.open), ...epics.filter((e) => !e.open)].map((e) => ({ value: String(e.number), word: epicName(e), lead: propertyIcon("epic") }));
    case "repository": return repositories.map((r) => ({ value: r.id, word: r.slug, lead: propertyIcon("repository", r) }));
  }
  return null;
}

// conditionValues are a condition editor's values: a check for each value it offers, the identifiers it names, or a
// day; none for an operator that takes none.
function conditionValues(v, state, apply, draw) {
  if (!takesValues(state.operator)) return [];
  if (state.property === "identifier") {
    const keys = input({ value: state.values.join(", "), placeholder: "ACME-12, ACME-14", "aria-label": "Identifiers", autocomplete: "off" });
    keys.addEventListener("change", () => { state.values = keys.value.split(/[\s,]+/).filter(Boolean).slice(0, 100); apply(); });
    return [keys];
  }
  if (["before", "after"].includes(state.operator)) {
    const day = h("input", { class: "input", type: "date", "aria-label": "Day", value: state.values[0] ? localDay(state.values[0]) : "" });
    day.addEventListener("change", () => { state.values = day.value ? [new Date(day.value + "T00:00").toISOString()] : []; apply(); });
    return [day];
  }
  const choices = valueChoices(v, state.property) || [];
  return [h("div", { class: "issues-condition-values" }, choices.map((c) => item(c.word, state.values.includes(c.value), () => {
    state.values = state.values.includes(c.value) ? state.values.filter((x) => x !== c.value) : [...state.values, c.value];
    apply();
    draw();
  }, c.lead || null, "menuitemcheckbox")))];
}

// localDay is a time's day in the viewer's time zone, as a date field shows it.
function localDay(at) {
  const d = new Date(at);
  return [d.getFullYear(), String(d.getMonth() + 1).padStart(2, "0"), String(d.getDate()).padStart(2, "0")].join("-");
}

// noIssues is the card the table shows when it holds no issue: none that the search or the filter matches, which
// clears them, or none yet, which invites the first. A list of epics (listedKind) speaks of epics, and clearing its
// filter leaves it one. An epic's page has Add issue above its list, so its card has no button.
function noIssues(v) {
  const kind = listedKind(v.shown.filter);
  const kept = kind === "epic" ? v.shown.filter.conditions.filter(epicsAsked) : [];
  const filtered = v.q || v.shown.filter.conditions.length > kept.length;
  const params = new URLSearchParams({ ...(kind === "epic" ? { kind } : {}), ...(v.repository ? { repository: v.repository.id } : {}) });
  const write = v.repository ? v.can("issues.write", { repository: v.repository }) : holdsIssues(v.org, "issues.write");
  const newIssue = write ? h("a", { class: "btn btn-primary", href: base + v.org.slug + "/issues/new" + (params.size ? "?" + params : ""), "data-nav": "" },
    "New " + kind) : null;
  const clear = h("button", { class: "btn", type: "button", onclick: () => {
    v.q = "";
    v.filters.clear();
    change(v, withConditions(v, kept));
  } }, "Clear filters");
  const [glyph, title, text, action] = filtered
    ? [issueKinds[kind].icon, "No " + kind + " matches", "No " + kind + " in this view matches " + (v.q ? "“" + v.q + "”" : "its filter") + ". Change the search or the filter, or clear them.", clear]
    : v.epic ? ["circle-dot", "No issue yet", holdsIssues(v.org, "issues.write")
      ? "Add a new one, or one that exists: the epic then takes its status from its issues, and shows how many are delivered." : "Nobody has put an issue in this epic."]
    : kind === "epic" ? ["boxes", "No epics yet", "An epic holds the issues of one large piece of work, says why they exist, and shows how far the whole is.", newIssue]
    : v.repository ? ["circle-dot", "No issues yet", "An issue says what should change in this repository and why. Assign one to an agent and it opens a branch here.", newIssue]
      : ["circle-dot", "No issues yet", "An issue says what should change and why. Assign one to an agent and it opens a branch for it.", newIssue];
  return h("div", { class: "card empty-centred" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon(glyph)), h("h2", { class: "empty-title" }, title),
    h("p", { class: "empty-description" }, text), action || null));
}

// noSuchView is what a view's address shows once no view the viewer reads has its ID.
const noSuchView = (org, about, id) => h("div", { class: "card empty-centred" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("layers")),
  h("h2", { class: "empty-title" }, "No such view"), h("p", { class: "empty-description" }, "No view " + id + " of " + org.name + "'s issues is yours to read."),
  h("a", { class: "btn", href: base + viewHref(org, about, "all").slice(1), "data-nav": "" }, "All issues")));
