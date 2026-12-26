// The issues of an epic, as its page and the side panel beside a view of issues show them (Figma "Epic" and "Issues ·
// Epics · Side panel"): how many are delivered, Add issue, and each issue, in a table on the page and as a list in the
// panel. They read and follow the epic's issues as a view of issues does (lib/issuegroups.js), a page at a time.

import { api } from "./api.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { plural } from "./format.js";
import { field, input } from "./forms.js";
import { icon } from "./icons.js";
import { changeIssue, createGroups, leafOf, placeLeaves, showGroups, stopGroups } from "./issuegroups.js";
import { exampleOf, holdsIssues, issuePath, otherNumber, progressMeter, progressWords } from "./issues.js";
import { cellOf, issueCell } from "./issuetable.js";
import { columnWidths, conditionOf, propertyWords } from "./issueviews.js";
import { closeMenu, popover } from "./menu.js";
import { base } from "./state.js";
import { issueStatuses, statusIcon } from "./statusicons.js";
import { subjectLine } from "./subjectline.js";

// epicColumns are the columns of the table of an epic's issues, after the Issue column.
const epicColumns = ["status", "priority", "assignee"];
// issuesIn is the definition of the list of an epic's issues, by the epic's number: every one, the first filed first.
const issuesIn = (epicNumber) => ({ filter: { match: "all", conditions: [conditionOf("epic", "is", [String(epicNumber)])] }, groupBy: [], sort: ["identifier"],
  properties: ["identifier", ...epicColumns] });

// issueCardRow is an issue as a Card/Row of org's issues: its status's icon, then its identifier and its subject line,
// which open it.
export const issueCardRow = (org, i) => h("div", { class: "card-row", "data-number": String(i.number) }, statusIcon(issueStatuses[i.status]), h("div", { class: "card-row-text" },
  h("a", { class: "card-row-title", href: base + issuePath(org, i).slice(1), "data-nav": "" }, h("span", {}, i.identifier, " ", subjectLine(i.title)))));

// epicIssues is the Issues card of page's issue, an epic (lib/issue.js issueContext). compact makes its issues a list
// instead of a table, and scroller is the element that scrolls them, null for the page. show(page) draws the epic's
// progress as page has it, and answers once the issues show, the first time it is called; the card follows them from
// then on, until stop() or the Console draws another page.
export function epicIssues({ org, can, choices, issue: { number } }, { compact = false, scroller = null } = {}) {
  const head = h("header", { class: "card-header" });
  const meter = h("div", { class: "epic-meter", hidden: true });
  const row = compact ? (t, i) => issueCardRow(org, i) : (t, i) => h("tr", { "data-number": String(i.number) }, issueCell(t, i), epicColumns.map((p) => cellOf(t, i, p)));
  const t = createGroups({ org, can, choices, fail: (err) => page.fail(err), scroller, followKind: "epic", root: h("div", { class: "epic-issues" }), box: () => h(compact ? "div" : "tbody"),
    itemOf: row, selectedClass: "row-selected", onCount: () => null, sync: (_, first) => sync(first) });
  const el = h("section", { class: "card" }, head, meter, t.root);
  let page = null;

  // sync draws the card as the count of its issues says, keeping those it shows already.
  async function sync(first = false) {
    const { count } = t.answer;
    const wanted = new Map();
    const box = count ? leafOf(t, wanted, [], count).box : null;
    if (!box) t.root.replaceChildren(emptyNote(org));
    else if (!t.root.contains(box)) t.root.replaceChildren(compact ? box : issuesTable(box));
    drawHead();
    await placeLeaves(t, wanted, first);
  }

  // drawHead draws the card's header and its meter. An epic whose every issue is Canceled or Duplicate has no progress.
  function drawHead() {
    const { progress } = page.issue;
    const { count } = t.answer;
    head.replaceChildren(h("h2", { class: "card-title" }, "Issues"),
      h("span", { class: "card-meta" }, progress ? progressWords(progress) + " delivered" : count ? plural(count, "issue") : "No issues"),
      ...(holdsIssues(org, "issues.write") ? [addIssueButton(page)] : []));
    meter.hidden = !progress;
    meter.replaceChildren(...(progress ? [progressMeter(progress)] : []));
  }

  return { el, number, stop: () => stopGroups(t), show: async (now) => {
    page = now;
    if (t.answer) drawHead(); else await showGroups(t, issuesIn(number), "");
  } };
}

// issuesTable is the table of an epic's issues around body, its rows.
const issuesTable = (body) => h("table", { class: "table issues-table" },
  h("colgroup", {}, h("col", {}), epicColumns.map((p) => h("col", { style: "width: " + columnWidths[p] + "px" }))),
  h("thead", {}, h("tr", {}, ["Issue", ...epicColumns.map((p) => propertyWords[p])].map((word) => h("th", {}, word)))), body);

// emptyNote is what the card says of an epic without issues, to a viewer who may write some of org's or not.
const emptyNote = (org) => h("p", { class: "card-body card-note" }, holdsIssues(org, "issues.write")
  ? "No issue yet. Add a new one, or one that exists: the epic then takes its status from its issues, and shows how many are delivered." : "No issue yet.");

// addIssueButton is Add issue, which opens a menu: a new issue in the epic of page, or one that exists.
function addIssueButton(page) {
  const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu" }, icon("plus"), "Add issue");
  button.addEventListener("click", () => popover(button, "end", (close) => [
    h("a", { class: "menu-item", href: base + page.org.slug + "/issues/new?epic=" + page.issue.number, "data-nav": "", role: "menuitem", onclick: () => closeMenu() },
      icon("plus"), h("span", {}, "New issue")),
    h("button", { class: "menu-item", type: "button", role: "menuitem", onclick: () => { close(); addIssueDialog(page); } }, icon("circle-dot"), h("span", {}, "Existing issue"))],
  "epic-add-menu"));
  return button;
}

// addIssueDialog puts an issue that exists in the epic of page, asking for it by its key and number, from the version
// it has then.
function addIssueDialog({ org, issue: epic, refresh }) {
  const named = input({ name: "issue", required: true, autocomplete: "off" });
  openDialog({ title: "Add an issue to " + epic.identifier, action: "Add issue",
    body: [field("Issue", named, "Its key and number, such as " + exampleOf(epic) + ". An issue in another epic moves to this one.")],
    submit: async () => {
      const issue = await api("GET", "/orgs/" + org.slug + "/issues/" + otherNumber(named.value, exampleOf(epic)));
      await changeIssue({ org }, issue, { epicNumber: epic.number });
      refresh();
    } });
  named.focus();
}
