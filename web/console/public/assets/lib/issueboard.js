// The issues board (Figma "Issues · Board" and "Issues · Board · Swim-lanes"): a view's issues as cards, in a column for
// each value of its first grouping and, with a second, in a swim-lane for each group of that one: a row across every
// column. A cell is where a column crosses a lane, or the whole column without lanes. lib/issuegroups.js reads and
// follows the cells, and draws again only the cards whose issue changed. A card holds its issue's subject line and the
// properties the view picked, those the issue has. A viewer with issues.write drags a card to another cell, which gives
// the issue that column's value and that lane's: the card moves at once, and goes back if the API refuses the change. A
// drop on Duplicate asks first which issue it duplicates. On an epic's page, without a sort, a drop also picks the card's
// place among the cell's (lib/issuedrag.js); elsewhere cards keep the view's sort. A click selects a card, Shift a range and ⌘ or Ctrl one more; the arrow keys move the selection between
// cards and columns, and Enter or a click on its identifier opens an issue.

import { api } from "./api.js";
import { h } from "./dom.js";
import { since, whenExactly } from "./format.js";
import { icon, principalAvatar } from "./icons.js";
import { handOrdered, placeIn, placeItem, savePlace, takeDrags } from "./issuedrag.js";
import { changeIssue, clickedIssue, createGroups, issueAPIPath, issueOf, keyedIssue, leafOf, markSelection, moveItem, placeLeaves, putChildren, selectIssue, selectNone,
  showGroups, stopGroups } from "./issuegroups.js";
import { blockedByMark, branchHref, duplicateDialog, epicIcon, issueKeyLink, issuePath, labelTag, mayMove, moveDialog, progressMeter, progressWords, propertyIcon } from "./issues.js";
import { groupLeading } from "./issuetable.js";
import { alikeProperties, boardOf, groupWord, issueEstimates, issuePriorities, movedCounts, movedIssue, movedPlace, propertyWords } from "./issueviews.js";
import { go } from "./router.js";
import { me } from "./state.js";
import { branchIcon, issueStatuses } from "./statusicons.js";
import { subjectLine } from "./subjectline.js";

// shownBranchCount is how many of an issue's branches its card shows, before it says how many more there are.
const shownBranchCount = 3;
// branchStages are the words for how far a branch got.
const branchStages = { active: "In progress", reviewed: "Reviewed", merged: "Merged", delivered: "Delivered", abandoned: "Abandoned" };

// issueBoard is a view's board for org's issues, those about repository on its tab, or those of epic on its page, with choices (issueChoices) for
// its columns. It takes issueTable's options and answers what it does (lib/issuetable.js).
export function issueBoard({ org, ...options }) {
  const root = h("div", { class: "issues-board" });
  const t = createGroups({ org, ...options, root, scroller: root, sync, box: () => h("div", { class: "board-cell", role: "group" }), itemOf: issueCard,
    selectedClass: "issue-card-selected" });
  t.grid = h("div", { class: "issues-board-grid" });
  // The cell under the card being dragged that takes it.
  t.over = null;
  root.addEventListener("click", (e) => clickedIssue(t, e));
  root.addEventListener("keydown", (e) => keyed(t, e));
  takeDrags(t, { boxSelector: ".board-cell", draggingClass: "issue-card-dragging", targetIn: (leaf, e) => droppedIn(t, leaf, e), showOver: (leaf) => showOver(t, leaf),
    drop: (drag, target) => drop(t, drag, target) });
  // The side panel narrows the board as it opens, which may leave the card just picked out of sight.
  new ResizeObserver(() => {
    if (!t.drag && root.contains(document.activeElement)) document.activeElement.closest(".issue-card")?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }).observe(root);
  return { el: root, show: (shown, q) => showGroups(t, shown, q), mark: () => markSelection(t), stop: () => stopGroups(t) };
}

// sync draws the board's columns, lanes and cells as its counts say, keeping each cell it already shows with its cards
// where they are. With first, it answers once the first cells' cards have shown.
async function sync(t, first = false) {
  const { answer } = t;
  t.onCount(answer.count);
  const wanted = new Map();
  if (!answer.count) {
    t.board = null;
    t.root.replaceChildren(t.empty());
    return placeLeaves(t, wanted, first);
  }
  const [columnsProperty, lanesProperty] = t.shown.groupBy;
  t.board = boardOf(answer, t.shown, t.choices, { meID: me?.id, repositoryID: t.repository?.id });
  const { columns, lanes } = t.board;
  const row = (lane) => columns.map((column) => {
    const inLane = lane && column.groups?.find((g) => g.value === lane.value);
    const leaf = leafOf(t, wanted, [column.value, ...(lane ? [lane.value] : [])], lane ? inLane?.count || 0 : column.count);
    leaf.place = [column, ...(lane ? [lane] : [])];
    leaf.box.setAttribute("aria-label", leaf.place.map((g, n) => groupWord(t.shown.groupBy[n], g)).join(", "));
    return leaf.box;
  });
  const rows = lanes ? lanes.map((lane) => [h("div", { class: "issues-board-lane" }, groupHeader(lanesProperty, lane)), row(lane)]) : [row(null)];
  t.grid.style.setProperty("--issues-board-columns", String(columns.length));
  t.grid.classList.toggle("issues-board-lanes", Boolean(lanes));
  putChildren(t.grid, [...columns.map((column) => groupHeader(columnsProperty, column)), ...rows.flat(Infinity)]);
  putChildren(t.root, [t.grid]);
  await placeLeaves(t, wanted, first);
}

// groupHeader is a column's or a lane's Table/Group header: what leads its name, its name and how many cards it holds.
const groupHeader = (property, g) => h("div", { class: "table-group-header" }, groupLeading(property, g),
  h("span", { class: "table-group-label" }, groupWord(property, g)), h("span", { class: "table-group-count" }, String(g.count)));

// issueCard is an issue's Issue card: an epic's icon, its identifier, which opens it, its Blocked by mark and whom it
// is assigned to, its subject line, then its epic, or an epic's progress, its other properties, its labels and its
// branches. While saving, a spinner leads the assignee, and the card stays.
export function issueCard(t, i, saving = false) {
  const shows = (p) => t.shown.properties.includes(p) && !alikeProperties(t).includes(p);
  const head = [epicIcon(i), shows("identifier") ? issueKeyLink(t.org, i) : null, shows("blocked_by") ? blockedByMark(i) : null,
    saving ? icon("loader-circle", "Saving") : null, shows("assignee") && i.assignee ? principalAvatar(i.assignee) : null].filter(Boolean);
  const properties = t.shown.properties.filter(shows).map((p) => cardProperty(t, i, p)).filter(Boolean);
  const branches = shows("branches") ? i.branches : [];
  return h("article", { class: "issue-card", "data-number": String(i.number), tabindex: "-1", draggable: (t.can("issues.write", i) || handOrdered(t)) && !saving ? "true" : null,
    "aria-busy": saving ? "true" : null },
  head.length ? h("div", { class: "issue-card-head" }, head) : null,
  h("span", { class: "issue-card-title" }, subjectLine(i.title)),
  shows("epic") && i.epic ? h("div", { class: "issue-card-epic" }, propertyIcon("epic"), subjectLine(i.epic.title)) : null,
  shows("progress") && i.progress ? h("div", { class: "issue-card-progress" }, progressMeter(i.progress), progressWords(i.progress)) : null,
  properties.length ? h("div", { class: "issue-card-properties" }, properties) : null,
  shows("labels") && i.labels.length ? h("div", { class: "issue-card-labels" }, i.labels.map(labelTag)) : null,
  branches.slice(0, shownBranchCount).map((b) => cardBranch(t, b)),
  branches.length > shownBranchCount ? h("div", { class: "issue-card-properties" }, h("span", {}, "+" + (branches.length - shownBranchCount) + (branches.length === shownBranchCount + 1 ? " more branch" : " more branches"))) : null);
}

// cardProperty is a property of an issue on its card, after its icon or its name; null for one the issue doesn't have,
// and for those a card shows elsewhere.
function cardProperty(t, i, p) {
  const timed = (glyph, word, at) => (at ? h("span", { title: whenExactly(at) }, icon(glyph), word + since(at)) : null);
  switch (p) {
    case "status": return h("span", {}, propertyIcon(p, i.status), issueStatuses[i.status].word);
    case "priority": return i.priority === "none" ? null : h("span", {}, propertyIcon(p, i.priority), issuePriorities[i.priority].word);
    case "estimate": return i.estimate === "none" ? null : h("span", { title: propertyWords.estimate }, propertyIcon(p), issueEstimates[i.estimate].word);
    case "creator": return i.createdBy ? h("span", {}, icon("user"), "By " + i.createdBy.displayName) : null;
    case "repository": return i.repository ? h("span", {}, propertyIcon(p, t.choices.repositories.find((r) => r.id === i.repository.id)), h("code", {}, i.repository.slug)) : null;
    case "created": return timed("clock", "Created ", i.createdAt);
    case "updated": return timed("clock", "", i.updatedAt);
    case "closed": return timed("circle-check", "Closed ", i.closedAt);
  }
  return null;
}

// cardBranch is a branch of an issue on its card: its status's icon, its name, which opens it while it is live, and how
// far it got.
const cardBranch = (t, b) => h("div", { class: "issue-card-branch" }, branchIcon(t.org.slug, b.repository.slug, { name: b.name, archived: b.deleted }),
  b.deleted ? h("code", { title: b.name }, b.name)
    : h("a", { href: branchHref(t.org, b.repository.slug, b.name), "data-nav": "", draggable: "false", title: b.name }, b.name), h("span", {}, branchStages[b.stage]));

// droppedIn is what dropping the card on the cell leaf changes: the issue (movedIssue), its place in the epic (placeIn), or
// both, or null when the drop would change nothing, or an issue that the viewer doesn't hold issues.write on, or
// may not move to the repository where it would go (mayMove).
function droppedIn(t, leaf, e) {
  const { issue, leaf: from } = t.drag;
  const move = movedIssue(issue, t.shown.groupBy, from.place, leaf.place);
  if (leaf !== from && !move) return null;
  if (move && !(t.can("issues.write", issue) && (!move.patch.repositoryID || mayMove(t.can, issue, move.issue.repository)))) return null;
  const place = placeIn(t, leaf, issue.number, e.clientY);
  return move || place ? { move, place } : null;
}

// showOver shows the cell leaf as the one that takes the card, in place of the one before; null for none. The cell the card
// is in shows the line of its place alone.
function showOver(t, leaf) {
  const box = leaf && leaf !== t.drag.leaf ? leaf.box : null;
  if (t.over === box) return;
  t.over?.classList.remove("board-cell-over");
  box?.classList.add("board-cell-over");
  t.over = box;
}

// drop moves the card to the cell it is dropped on, and to its place there, once the viewer agreed to move its issue to
// another repository (moveDialog).
function drop(t, { leaf, issue }, { leaf: to, move, place }) {
  if (!move) return placeItem(t, leaf, issue.number, place);
  const { patch } = move;
  const save = () => { if (patch.status === "duplicate") markDuplicate(t, issue, patch); else moveCard(t, issue, leaf, to, move, place); };
  if (!patch.repositoryID) return save();
  moveDialog({ org: t.org, issue, repository: t.choices.repositories.find((r) => r.id === patch.repositoryID), move: save });
}

// markDuplicate asks which issue a card dropped on Duplicate duplicates, then gives its issue what else patch changes:
// its lane's value. The card moves once the API made it a duplicate, and stays if the viewer thinks better of it.
function markDuplicate(t, issue, { status, ...patch }) {
  const path = issueAPIPath(t, issue);
  duplicateDialog({ issue, path, refresh: async () => {
    if (Object.keys(patch).length) await changeIssue(t, await api("GET", path), patch);
  } });
}

// moveCard shows a card in the cell to at once, at its place there or first in it, and saves what the move changes, then the
// place. The board then puts it in its order. When the API refuses the change, such as of an issue someone changed since the board read it, the card goes
// back, and shows what changed once the board reads it. On a board of labels, the cell it goes to holds it already when
// the issue has that label too: the card there stays in its place, and shows the change. The cell it leaves goes too when
// that was its lane's last card: one that comes back then reads its cards again.
async function moveCard(t, issue, from, to, { issue: moved, patch }, place = null) {
  const { number } = issue;
  const { stop } = t;
  const index = [...from.items.keys()].indexOf(number);
  const item = from.items.get(number);
  const held = to.items.get(number);
  const heldIndex = [...to.items.keys()].indexOf(number);
  const shown = { issue: moved, el: issueCard(t, moved, true) };
  const counted = (a, b) => {
    t.answer = movedCounts(t.answer, a?.place, b?.place);
    sync(t);
  };
  t.busyCount++;
  item.el.remove();
  from.items.delete(number);
  if (held) {
    to.items.set(number, shown);
    held.el.replaceWith(shown.el);
  } else {
    to.items.set(number, shown);
  }
  if (place || !held) moveItem(to, number, place?.index ?? 0);
  counted(from, held ? null : to);
  const still = () => !to.stop.signal.aborted && to.items.get(number) === shown;
  try {
    const saved = await changeIssue(t, issue, patch);
    if (!still()) return;
    const el = issueCard(t, saved);
    if (shown.el === document.activeElement) setTimeout(() => el.focus({ preventScroll: true }));
    shown.el.replaceWith(el);
    to.items.set(number, { issue: saved, el });
    markSelection(t);
    // The issue changed cells whether or not it takes its place there.
    if (place) await savePlace(t, number, place).catch(t.fail);
  } catch (err) {
    t.fail(err);
    if (stop.signal.aborted) return;
    if (still()) {
      if (held) {
        shown.el.replaceWith(held.el);
        to.items.set(number, held);
        moveItem(to, number, heldIndex);
      } else {
        shown.el.remove();
        to.items.delete(number);
      }
    }
    if (!from.stop.signal.aborted) {
      if (!from.items.has(number)) from.items = new Map([...from.items].toSpliced(index, 0, [number, item]));
      putChildren(from.box, [...from.items.values()].map(({ el }) => el));
    }
    counted(held ? null : to, from);
  } finally {
    t.busyCount--;
  }
}

// keyed moves the selection to the card above or below with the arrow keys, or to the next column's, a range with
// Shift, opens the issue of the focused card with Enter, and drops the selection with Escape.
function keyed(t, e) {
  const el = keyedIssue(e);
  if (el === undefined || !t.board) return;
  if (["ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight"].includes(e.key)) {
    e.preventDefault();
    const { columns, lanes } = t.board;
    const boxes = (lanes || [null]).map((lane) => columns.map((column) => t.leaves.get([column.value, ...(lane ? [lane.value] : [])].join(",")).box));
    const lane = el ? boxes.findIndex((row) => row.includes(el.parentElement)) : -1;
    const at = lane < 0 ? null : { lane, column: boxes[lane].indexOf(el.parentElement), index: [...el.parentElement.children].indexOf(el) };
    const to = movedPlace(boxes.map((row) => row.map((box) => box.childElementCount)), at, e.key);
    const card = to && boxes[to.lane][to.column].children[to.index];
    if (card && card !== el) selectIssue(t, card.dataset.number, { range: e.shiftKey }, card);
  } else if (e.key === "Enter" && el) {
    const issue = issueOf(t, el);
    if (issue) go(issuePath(t.org, issue));
  } else if (e.key === "Escape" && t.selection.numbers.size) selectNone(t);
}
