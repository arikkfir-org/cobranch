// The issues table (Figma "Issues · View" and "Issues · View · Tree"): a view's issues as a grid of the columns its
// properties name, after the Issue column, which holds each issue's identifier, subject line and Blocked mark. Its
// groups show as separate grids, each under its Table/Group header, or as one grid whose groups are Table/Group rows
// that open and close, the second grouping nested in the first; a second grouping in separate grids nests the same way
// in each grid. The table reads how many issues each group holds first, then each group's issues as it scrolls into
// sight, a page at a time. It follows those counts, and the pages of the groups in sight, and once one changes it
// puts the rows of that group in their new order, drawing again only the rows whose issue changed, so the viewer's
// selection, scroll and focus stay. A group that comes back into sight asks with the ETags it read, so it shows what
// changed meanwhile. A change waits while a menu or a dialog is open. Status, priority, estimate, assignee and labels
// edit in place, from a cell's menu, for a viewer with issues.write. A click selects a row, Shift a range and ⌘ or
// Ctrl one more; the arrow keys move the selection, and Enter opens the selected issue. The viewer moves a column by
// dragging its header and resizes it by dragging its edge; this browser keeps each view's widths.

import { worksIn } from "./agent.js";
import { api, apiPage } from "./api.js";
import { copyBranchName } from "./code.js";
import { h } from "./dom.js";
import { since, whenExactly } from "./format.js";
import { avatar, icon, principalAvatar } from "./icons.js";
import { blockedMark, branchHref, issuePath, item, labelTag, nobodyAvatar, propertyIcon, statusItems } from "./issues.js";
import { columnsOf, columnWidths, groupWord, groupsPath, issueEstimates, issuePriorities, leafPath, movedProperty, movedSelection, propertyWords,
  selectedAfter, shownGroups } from "./issueviews.js";
import { pause, readTagged, watchLists } from "./live.js";
import { burstMillis } from "./listchange.js";
import { checkMenu, popover, saving, showSaving } from "./menu.js";
import { principal } from "./principal.js";
import { go } from "./router.js";
import { base, config, follows, me } from "./state.js";
import { branchIcon, issueStatuses, statusIcon } from "./statusicons.js";
import { subjectLine } from "./subjectline.js";

// pageSize is how many issues the table reads of a group at a time.
const pageSize = 50;
// firstLeafCount is how many groups the table reads before it first shows, so it shows with rows rather than empty.
const firstLeafCount = 4;

// issueTable is a view's table for org's issues, or those about repository on its tab, with choices (issueChoices) for
// its cells' menus: show(shown, q) draws it for a definition shown (lib/issueviews.js) and the search text q, and
// answers once it shows. onCount hears how many issues it holds, or null when its read failed; empty() is what it shows when it holds none;
// onProperties(properties) hears the columns' new order once the viewer moves one; fail shows what went wrong.
export function issueTable({ org, can, choices, repository, viewID, fail, empty, onCount, onProperties }) {
  const t = { org, can, choices, repository, fail, empty, onCount, onProperties, root: h("div", { class: "issues-groups" }),
    leaves: new Map(), selected: new Set(), anchor: null, closed: new Set(), stop: null, shown: null, q: "", answer: null,
    widthsKey: "cobranch.issue-columns." + org.id + "." + viewID, targets: new WeakMap() };
  t.widths = { ...columnWidths, ...storedWidths(t.widthsKey) };
  for (const [p, w] of Object.entries(t.widths)) t.root.style.setProperty("--issues-col-" + p, w + "px");
  // The observer watches each group's rows, to read and follow the group while they are in sight, and its last row, to
  // read its next page.
  t.observer = new IntersectionObserver((entries) => entries.forEach((e) => {
    const leaf = t.targets.get(e.target);
    if (!leaf) return;
    if (e.target === leaf.tbody) {
      leaf.inSight = e.isIntersecting;
      tend(t, leaf);
    } else if (e.isIntersecting) loadMore(t, leaf);
  }), { rootMargin: "600px 0px" });
  t.root.addEventListener("click", (e) => clicked(t, e));
  t.root.addEventListener("keydown", (e) => keyed(t, e));
  return { el: t.root, show: (shown, q) => show(t, shown, q) };
}

// storedWidths are the column widths this browser keeps for a view, in pixels, by property.
function storedWidths(key) {
  try {
    const widths = JSON.parse(localStorage.getItem(key) || "{}");
    return Object.fromEntries(Object.entries(widths).filter(([p, w]) => columnWidths[p] && Number.isFinite(w)));
  } catch {
    return {};
  }
}

// options are the API's options of the table's reads: the search text, and the repository its tab is about.
const options = (t) => ({ q: t.q, repository: t.repository?.id || "" });

// show draws the table for a definition shown and the search text q from its counts, dropping what it showed before,
// and follows its counts until it shows another or the Console another page. Groups the viewer closed stay closed
// while the grouping and its layout stay, since another grouping's rows may have no row to open them with. A read the
// API refuses, such as of a filter that isn't one, leaves the table empty and says why.
async function show(t, shown, q) {
  t.stop?.abort();
  const stop = new AbortController();
  t.stop = stop;
  follows(stop);
  if (t.shown?.groupLayout !== shown.groupLayout || t.shown.groupBy.join() !== shown.groupBy.join()) t.closed.clear();
  t.shown = shown;
  t.q = q;
  t.leaves = new Map();
  const path = groupsPath(t.org, shown, options(t));
  let answer;
  try {
    answer = await readTagged(path);
  } catch (err) {
    if (stop.signal.aborted) return;
    t.root.replaceChildren();
    t.onCount(null);
    t.fail(err);
    return;
  }
  if (stop.signal.aborted) return;
  t.answer = answer.data;
  await sync(t, true);
  followGroups(t, path, answer.tag, stop.signal);
}

// followGroups follows the table's counts, and draws its groups again once they change. It starts a task later, once
// the page that awaits the table's first draw has put it in the page.
async function followGroups(t, path, tag, signal) {
  await new Promise((resolve) => setTimeout(resolve));
  let delay = 1000;
  while (!signal.aborted && await watchLists([[path, tag]], () => t.root.isConnected, signal)) {
    await settled(t, signal);
    try {
      const answer = await readTagged(path);
      if (signal.aborted) return;
      tag = answer.tag;
      t.answer = answer.data;
      sync(t);
      delay = 1000;
    } catch {
      delay = await pause(delay);
    }
  }
}

// settled waits for the burst of changes a change came in to end, then while the viewer has a menu or a dialog open,
// since what it opened from may redraw.
async function settled(t, signal) {
  await new Promise((resolve) => setTimeout(resolve, burstMillis));
  while (!signal.aborted && document.querySelector("dialog[open], .app-popover")) await new Promise((resolve) => setTimeout(resolve, 500));
}

// sync draws the table's groups as its counts say, keeping each group it already shows with its rows, and gives the
// focus back to what held it: a group's row is drawn again, so its toggle by the group's key. With first, it answers
// once the first groups' rows have shown.
async function sync(t, first = false) {
  const answer = t.answer;
  t.onCount(answer.count);
  const focused = t.root.contains(document.activeElement) ? document.activeElement : null;
  const wanted = new Map();
  const blocks = !answer.count ? [t.empty()] : !t.shown.groupBy.length ? [grid(t, [leafOf(t, wanted, [], answer.count).tbody])]
    : t.shown.groupLayout === "tree" ? treeBlocks(t, wanted) : gridBlocks(t, wanted);
  for (const [key, leaf] of t.leaves) if (!wanted.has(key)) leaf.stop.abort();
  t.leaves = wanted;
  t.root.replaceChildren(...blocks);
  const again = focused?.isConnected ? focused
    : [...t.root.querySelectorAll(".table-group-toggle")].find((b) => b.dataset.key === focused?.dataset.key);
  again?.focus({ preventScroll: true });
  for (const leaf of wanted.values()) {
    for (const { tr } of leaf.rows.values()) tr.hidden = !isOpen(t, leaf);
    observe(t, leaf);
    tend(t, leaf);
  }
  markSelection(t);
  if (first) await Promise.all([...wanted.values()].filter((leaf) => leaf.count && isOpen(t, leaf)).slice(0, firstLeafCount).map((leaf) => loadMore(t, leaf)));
}

// isOpen is whether a group shows its rows: it holds some, and the viewer didn't close it, nor the group it is in.
const isOpen = (t, leaf) => leaf.count > 0 && !t.closed.has(leaf.key) && !(leaf.values.length > 1 && t.closed.has(leaf.values[0]));

// leafOf is the group of issues at values, one value for each level of the grouping, as the table shows it: the one
// it shows already, or a new one, holding count issues.
function leafOf(t, wanted, values, count) {
  const key = values.join(",");
  let leaf = t.leaves.get(key);
  if (!leaf) {
    leaf = { key, values, tbody: h("tbody", {}), head: null, rows: new Map(), pages: [], next: null, loaded: false, loading: null, paused: null, delay: 1000, follow: null,
      inSight: false, more: null, stop: new AbortController() };
    const { tbody, stop } = leaf;
    t.stop.signal.addEventListener("abort", () => stop.abort(), { once: true });
    stop.signal.addEventListener("abort", () => {
      leaf.follow?.abort();
      t.observer.unobserve(tbody);
    }, { once: true });
    t.targets.set(tbody, leaf);
    t.observer.observe(tbody);
  }
  leaf.count = count;
  wanted.set(key, leaf);
  return leaf;
}

// setHead puts a group's Table/Group row at the top of its rows, in place of the one before.
function setHead(leaf, row) {
  if (leaf.head) leaf.head.replaceWith(row); else leaf.tbody.prepend(row);
  leaf.head = row;
}

// gridBlocks are the table's groups as separate grids: each of the first grouping under its Table/Group header, an
// empty one with no grid, and each of the second as a Table/Group row in its grid.
function gridBlocks(t, wanted) {
  const [first, second] = t.shown.groupBy;
  return shownGroups(t.answer, t.shown, t.choices, { meID: me?.id, repositoryID: t.repository?.id }).map((g) => {
    const header = h("div", { class: "table-group-header" }, groupLeading(first, g), h("span", { class: "table-group-label" }, groupWord(first, g)),
      h("span", { class: "table-group-count" }, String(g.count)));
    if (!g.count) return h("section", { class: "issues-group" }, header);
    const bodies = second ? (g.groups || []).map((s) => {
      const leaf = leafOf(t, wanted, [g.value, s.value], s.count);
      setHead(leaf, groupRow(t, leaf.key, 1, second, s));
      return leaf.tbody;
    }) : [leafOf(t, wanted, [g.value], g.count).tbody];
    return h("section", { class: "issues-group" }, header, grid(t, bodies));
  });
}

// treeBlocks are the table's groups as one grid of Table/Group rows, those of the second grouping under each of the
// first, while that one is open.
function treeBlocks(t, wanted) {
  const [first, second] = t.shown.groupBy;
  const bodies = shownGroups(t.answer, t.shown, t.choices, { meID: me?.id, repositoryID: t.repository?.id }).flatMap((g) => {
    if (!second) {
      const leaf = leafOf(t, wanted, [g.value], g.count);
      setHead(leaf, groupRow(t, leaf.key, 1, first, g));
      return [leaf.tbody];
    }
    const head = h("tbody", {}, groupRow(t, g.value, 1, first, g));
    if (!g.count || t.closed.has(g.value)) return [head];
    return [head, ...(g.groups || []).map((s) => {
      const leaf = leafOf(t, wanted, [g.value, s.value], s.count);
      setHead(leaf, groupRow(t, leaf.key, 2, second, s));
      return leaf.tbody;
    })];
  });
  return [grid(t, bodies)];
}

// grid is a Table of the definition's columns holding bodies, the rows of its groups.
function grid(t, bodies) {
  const columns = shownColumns(t);
  return h("table", { class: "table issues-table", style: "min-width: calc(" + ["240px", ...columns.map((p) => "var(--issues-col-" + p + ")")].join(" + ") + ")" },
    h("colgroup", {}, h("col", {}), columns.map((p) => h("col", { style: "width: var(--issues-col-" + p + ")" }))),
    h("thead", {}, h("tr", {}, h("th", {}, "Issue"), columns.map((p) => headerCell(t, p)))), bodies);
}

// headerCell is a column's Table/Header cell, which the viewer drags to move the column, and whose edge they drag to
// resize it.
function headerCell(t, p) {
  const edge = h("span", { class: "table-resize", "aria-hidden": "true" });
  const th = h("th", { draggable: "true", "data-property": p }, propertyWords[p], edge);
  th.addEventListener("dragstart", (e) => {
    e.dataTransfer.setData("text/x-cobranch-property", p);
    e.dataTransfer.effectAllowed = "move";
  });
  th.addEventListener("dragover", (e) => { if (e.dataTransfer.types.includes("text/x-cobranch-property")) e.preventDefault(); });
  th.addEventListener("drop", (e) => {
    const from = e.dataTransfer.getData("text/x-cobranch-property");
    if (!from || from === p) return;
    e.preventDefault();
    const r = th.getBoundingClientRect();
    t.onProperties(movedProperty(t.shown.properties, from, p, e.clientX > r.left + r.width / 2));
  });
  edge.addEventListener("pointerdown", (e) => resize(t, p, th, edge, e));
  return th;
}

// resize follows a drag of a column's edge, widening every grid's column with it, and keeps the width once it ends.
function resize(t, p, th, edge, e) {
  e.preventDefault();
  th.draggable = false;
  edge.setPointerCapture(e.pointerId);
  const startX = e.clientX;
  const startWidth = t.widths[p];
  const move = (m) => {
    t.widths[p] = Math.round(Math.min(600, Math.max(60, startWidth + m.clientX - startX)));
    t.root.style.setProperty("--issues-col-" + p, t.widths[p] + "px");
  };
  const end = () => {
    edge.removeEventListener("pointermove", move);
    th.draggable = true;
    try {
      const kept = Object.fromEntries(Object.entries(t.widths).filter(([q, w]) => w !== columnWidths[q]));
      localStorage.setItem(t.widthsKey, JSON.stringify(kept));
    } catch { /* a convenience: the next visit shows the default widths */ }
  };
  edge.addEventListener("pointermove", move);
  edge.addEventListener("lostpointercapture", end, { once: true });
}

// groupLeading is what leads a group's name: its status's or priority's icon, a person's or an agent's avatar, or
// the icon of a label or a repository; an estimate's group has none.
function groupLeading(property, g) {
  switch (property) {
    case "status": return issueStatuses[g.value] ? statusIcon(issueStatuses[g.value]) : null;
    case "priority": return icon(issuePriorities[g.value]?.icon || "minus");
    case "assignee": case "creator": return g.principal ? principalAvatar(g.principal) : avatar("Nobody", false);
    case "labels": return icon("tag");
    case "repository": return icon("folder-git-2");
  }
  return null;
}

// groupRow is a group's Table/Group row at level 1 or 2, by its key: its chevron, open or closed, then its name and
// count; a click opens or closes it. A group without issues stays closed.
function groupRow(t, key, level, property, g) {
  const open = g.count > 0 && !t.closed.has(key);
  const toggle = () => {
    if (!g.count) return;
    if (t.closed.has(key)) t.closed.delete(key); else t.closed.add(key);
    sync(t);
  };
  return h("tr", { class: "table-group-row" + (level === 2 ? " table-group-row-level-2" : ""), onclick: toggle },
    h("td", { colspan: String(1 + shownColumns(t).length) },
      h("button", { class: "table-group-toggle", type: "button", "aria-expanded": String(open), disabled: !g.count, "data-key": key, onclick: (e) => { e.stopPropagation(); toggle(); } },
        icon(open ? "chevron-down" : "chevron-right"), groupLeading(property, g), h("span", { class: "table-group-label" }, groupWord(property, g)),
        h("span", { class: "table-group-count" }, String(g.count)))));
}

// observe watches for a group's last row to come into sight, to read its next page, while it has one to read.
function observe(t, leaf) {
  if (leaf.more) t.observer.unobserve(leaf.more);
  leaf.more = isOpen(t, leaf) && leaf.loaded && leaf.next && !leaf.paused && !leaf.stop.signal.aborted ? leaf.tbody.lastElementChild : null;
  if (!leaf.more) return;
  t.targets.set(leaf.more, leaf);
  t.observer.observe(leaf.more);
}

// tend reads a group's first page once its rows come into sight, and follows the pages it read while they stay there
// and the group is open. Out of sight, or closed, it stops following them: a view of many groups then waits only on
// those the viewer looks at.
function tend(t, leaf) {
  if (leaf.stop.signal.aborted) return;
  if (!leaf.inSight || !isOpen(t, leaf)) {
    leaf.follow?.abort();
    leaf.follow = null;
  } else if (!leaf.loaded) loadMore(t, leaf);
  else if (!leaf.follow) followLeaf(t, leaf);
}

// apiPathOf is the API's path of a page's address, as the table follows it.
const apiPathOf = (at) => (at.startsWith("/") ? at : at.slice(new URL(config.restURL + "/v1", location.href).href.length));

// loadMore reads a group's next page, its first while it has none, adds its rows, and follows every page it read. A
// read that fails says why, and the group reads again after a pause that grows, while it is open and in sight.
function loadMore(t, leaf) {
  if (leaf.loading || leaf.paused || (leaf.loaded && !leaf.next) || leaf.stop.signal.aborted) return leaf.loading;
  const at = leaf.next || leafPath(t.org, t.shown, leaf.values, options(t), pageSize);
  leaf.loading = apiPage(at).then((page) => {
    if (leaf.stop.signal.aborted) return;
    leaf.pages.push([apiPathOf(at), page.tag]);
    leaf.next = page.next;
    leaf.loaded = true;
    leaf.delay = 1000;
    placeRows(t, leaf, [...[...leaf.rows.values()].map((r) => r.issue), ...page.data.issues]);
    followLeaf(t, leaf);
  }).catch((err) => {
    if (leaf.stop.signal.aborted) return;
    t.fail(err);
    leaf.paused = pause(leaf.delay).then((delay) => {
      leaf.delay = delay;
      leaf.paused = null;
      observe(t, leaf);
      tend(t, leaf);
    });
  }).finally(() => {
    leaf.loading = null;
    observe(t, leaf);
  });
  return leaf.loading;
}

// followLeaf follows the pages a group read, while it is in sight and open (tend), and reads them again once one
// changes.
async function followLeaf(t, leaf) {
  leaf.follow?.abort();
  leaf.follow = null;
  if (!leaf.inSight || !isOpen(t, leaf) || leaf.stop.signal.aborted) return;
  const stop = new AbortController();
  leaf.follow = stop;
  if (!await watchLists(leaf.pages, () => t.root.isConnected, stop.signal)) return;
  await settled(t, stop.signal);
  if (!stop.signal.aborted) refreshLeaf(t, leaf, 1000);
}

// refreshLeaf reads again the pages a group shows, as many as it read, puts its rows in their new order, and follows
// the pages anew; a read that fails is tried again later, after delay.
async function refreshLeaf(t, leaf, delay) {
  const pages = [];
  const issues = [];
  let at = leafPath(t.org, t.shown, leaf.values, options(t), pageSize);
  let next = null;
  try {
    for (let n = 0; n < Math.max(1, leaf.pages.length) && at; n++) {
      const page = await apiPage(at);
      pages.push([apiPathOf(at), page.tag]);
      issues.push(...page.data.issues);
      at = next = page.next;
    }
  } catch {
    if (leaf.stop.signal.aborted) return;
    return refreshLeaf(t, leaf, await pause(delay));
  }
  if (leaf.stop.signal.aborted) return;
  leaf.pages = pages;
  leaf.next = next;
  placeRows(t, leaf, issues);
  observe(t, leaf);
  followLeaf(t, leaf);
}

// placeRows puts a group's rows in the order of issues, under its Table/Group row: the row of an issue whose version
// it shows already stays as it is, an issue that changed gets a new row in place of its old one, and the rows of
// issues gone go. An issue that a page repeats shows once. The row that held the focus keeps it.
function placeRows(t, leaf, issues) {
  const focusedID = leaf.tbody.contains(document.activeElement) ? document.activeElement.closest("tr.issues-row")?.dataset.id : null;
  const rows = new Map();
  for (const i of issues) {
    if (rows.has(i.id)) continue;
    const old = leaf.rows.get(i.id);
    rows.set(i.id, old && old.issue.version === i.version ? old : { issue: i, tr: issueRow(t, leaf, i) });
  }
  let at = leaf.head ? leaf.head.nextSibling : leaf.tbody.firstChild;
  for (const { tr } of rows.values()) {
    if (tr === at) at = at.nextSibling; else leaf.tbody.insertBefore(tr, at);
  }
  while (at) {
    const gone = at;
    at = at.nextSibling;
    gone.remove();
  }
  leaf.rows = rows;
  for (const { tr } of rows.values()) tr.hidden = !isOpen(t, leaf);
  if (focusedID && rows.has(focusedID)) rows.get(focusedID).tr.focus({ preventScroll: true });
  markSelection(t);
}

// shownColumns are the columns the table draws after the Issue column: the view's, without the repository's on a
// repository's tab, where every issue has the same one.
const shownColumns = (t) => columnsOf(t.shown).filter((p) => !(t.repository && p === "repository"));

// apiPath is an issue's path in the API.
const apiPath = (t, i) => "/orgs/" + t.org.slug + "/issues/" + i.number;

// save changes issue i as patch, from the version its row shows: the table follows its groups, so the row moves once
// the change saved.
const save = (t, i, patch) => api("PATCH", apiPath(t, i), patch, { "Content-Type": "application/merge-patch+json", "If-Match": '"' + i.version + '"' })
  .catch((err) => t.fail(err));

// issueRow is an issue's row: the Issue cell, then a cell for each column of the definition.
function issueRow(t, leaf, i) {
  const shown = t.shown.properties;
  return h("tr", { class: "issues-row" + (t.selected.has(i.id) ? " row-selected" : ""), "data-id": i.id, tabindex: "-1" },
    h("td", {}, h("span", { class: "cell-issue" }, shown.includes("status") ? null : statusIcon(issueStatuses[i.status]),
      shown.includes("identifier") ? h("code", {}, i.identifier) : null,
      h("a", { href: base + issuePath(t.org, i).slice(1), "data-nav": "" }, subjectLine(i.title)), shown.includes("blocked") && i.blocked ? blockedMark() : null)),
    shownColumns(t).map((p) => cellOf(t, i, p)));
}

// nothing is what an empty cell shows: a dash, as Table/Cell Kind=Unassigned draws it.
const nothing = () => h("span", { class: "cell-unassigned" }, "–");
// timeCell is a time as a Muted cell: how long ago, and the time itself on hover.
const timeCell = (at) => (at ? h("td", { class: "cell-muted", title: whenExactly(at) }, since(at)) : h("td", {}, nothing()));

// cellOf is an issue's cell of column p: a Menu cell for what edits in place, a Person, Mono or Muted cell for the rest.
function cellOf(t, i, p) {
  switch (p) {
    case "status": return menuCell(t, i, "Status", [statusIcon(issueStatuses[i.status]), issueStatuses[i.status].word],
      (choose) => statusItems({ issue: i, path: apiPath(t, i), refresh: () => null }, choose));
    case "priority": return menuCell(t, i, "Priority", [icon(issuePriorities[i.priority].icon), issuePriorities[i.priority].word],
      (choose) => Object.entries(issuePriorities).map(([v, pr]) => item(pr.word, v === i.priority, () => choose(pr.word, { priority: v }), icon(pr.icon))));
    case "estimate": return menuCell(t, i, "Estimate", i.estimate === "none" ? "–" : issueEstimates[i.estimate].word,
      (choose) => Object.entries(issueEstimates).map(([v, es]) => item(es.word, v === i.estimate, () => choose(es.word, { estimate: v }), propertyIcon("estimate", v))));
    case "assignee": return menuCell(t, i, "Assignee", i.assignee ? [principalAvatar(i.assignee), i.assignee.displayName] : h("span", { class: "cell-unassigned" }, "Unassigned"),
      (choose) => assigneeItems(t, i, choose));
    case "labels": return labelsCell(t, i);
    case "creator": return h("td", {}, i.createdBy ? principal(i.createdBy, { org: t.org }) : h("span", { class: "cell-unassigned" }, "Someone since gone"));
    case "repository": return i.repository ? h("td", { class: "cell-mono" }, h("a", { href: base + t.org.slug + "/" + i.repository.slug, "data-nav": "" }, i.repository.slug))
      : h("td", {}, nothing());
    case "branches": return i.branch ? h("td", { class: "cell-mono" }, h("span", { class: "cell-branch" }, branchIcon(t.org.slug, i.branch.repository.slug, i.branch),
      h("a", { href: branchHref(t.org, i.branch.repository.slug, i.branch.name), "data-nav": "" }, i.branch.name), copyBranchName(i.branch.name)))
      : h("td", {}, nothing());
    case "created": return timeCell(i.createdAt);
    case "updated": return timeCell(i.updatedAt);
    case "closed": return timeCell(i.closedAt);
  }
  return h("td", {});
}

// menuCell is a Table/Cell Kind=Menu: value as a small ghost button that opens the items build(choose) answers, for a
// viewer with issues.write, and saves the one picked, showing it saving (showSaving); for anyone else, the value alone.
function menuCell(t, i, label, value, build) {
  const write = t.can("issues.write");
  const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": label + " of " + i.identifier + ": change it",
    disabled: !write }, value);
  if (write) {
    button.addEventListener("click", () => saving(button) || popover(button, "start", (close) => build((word, patch) => {
      close();
      showSaving(button, word, save(t, i, patch));
    }), "issues-cell-menu"));
  }
  return h("td", { class: "cell-menu" }, button);
}

// assigneeItems are the Assignee menu's items: nobody, the organization's members, and the agents that may take the
// issue, which the viewer assigns with agents.assign, beside whoever it is assigned to now.
function assigneeItems(t, i, choose) {
  const { members, agents } = t.choices;
  const offered = agents.filter((a) => (t.can("agents.assign") && worksIn(a, i.repository?.id)) || a.id === i.assignee?.id);
  return [item("Nobody", !i.assignee, () => choose("Unassigned", { assigneeID: null }), nobodyAvatar()),
    members.map((m) => item(m.displayName + (m.userID === me?.id ? " (you)" : ""), m.userID === i.assignee?.id, () => choose(m.displayName, { assigneeID: m.userID }),
      avatar(m.displayName))),
    offered.map((a) => item(a.name, a.id === i.assignee?.id, () => choose(a.name, { assigneeID: a.id }), avatar(a.name, true)))];
}

// labelsCell is an issue's labels as a Table/Cell Kind=Tags, which a viewer with issues.write changes from a check
// menu of the organization's labels; it saves them all once the menu closes.
function labelsCell(t, i) {
  const tags = (labels) => (labels.length ? h("span", { class: "cell-tags" }, labels.map(labelTag)) : nothing());
  const write = t.can("issues.write") && t.choices.labels.length > 0;
  const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "Labels of " + i.identifier + ": change them",
    disabled: !write }, tags(i.labels));
  if (write) {
    const labelIDs = i.labels.map((l) => l.id);
    button.addEventListener("click", () => saving(button) || checkMenu(button, "start",
      t.choices.labels.map((l) => ({ id: l.id, name: l.name, title: l.description, lead: labelTag(l), checked: labelIDs.includes(l.id) })),
      (added, removed, picked) => showSaving(button, tags(picked.map((c) => t.choices.labels.find((l) => l.id === c.id))),
        save(t, i, { labelIDs: picked.map((c) => c.id) }))));
  }
  return h("td", { class: "cell-menu" }, button);
}

// rowIDs are the issues of the rows the table shows, in their order, each once.
const rowIDs = (t) => [...new Set([...t.root.querySelectorAll("tr.issues-row:not([hidden])")].map((tr) => tr.dataset.id))];

// markSelection shows the rows of the issues selected as selected.
function markSelection(t) {
  for (const tr of t.root.querySelectorAll("tr.issues-row")) tr.classList.toggle("row-selected", t.selected.has(tr.dataset.id));
}

// select selects the row of issue id as a click with modifiers does (selectedAfter), and focuses it.
function select(t, id, modifiers = {}) {
  const next = selectedAfter(rowIDs(t), t.selected, t.anchor, id, modifiers);
  t.selected = next.selected;
  t.anchor = next.anchor;
  markSelection(t);
  t.root.querySelector('tr.issues-row[data-id="' + id + '"]:not([hidden])')?.focus({ preventScroll: false });
}

// clicked selects the row a click lands on, unless it lands on a link, a button or a field of the row.
function clicked(t, e) {
  const tr = e.target.closest("tr.issues-row");
  if (!tr || e.target.closest("a, button, input, select")) return;
  select(t, tr.dataset.id, { range: e.shiftKey, toggle: e.metaKey || e.ctrlKey });
}

// keyed moves the selection a row down or up with the arrow keys, a range with Shift, opens the issue of the focused
// row with Enter, and drops the selection with Escape.
function keyed(t, e) {
  const tr = e.target.closest("tr.issues-row");
  if (e.target !== tr && e.target.closest("a, button, input, select")) return;
  if (e.key === "ArrowDown" || e.key === "ArrowUp") {
    e.preventDefault();
    const to = movedSelection(rowIDs(t), tr?.dataset.id ?? null, e.key === "ArrowDown" ? 1 : -1);
    if (to) select(t, to, { range: e.shiftKey });
  } else if (e.key === "Enter" && tr) {
    const link = tr.querySelector(".cell-issue > a");
    if (link) go(link.getAttribute("href").slice(base.length - 1));
  } else if (e.key === "Escape" && t.selected.size) {
    t.selected = new Set();
    t.anchor = null;
    markSelection(t);
  }
}
