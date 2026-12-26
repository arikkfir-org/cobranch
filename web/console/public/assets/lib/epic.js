// What an epic's page and the side panel beside a view of issues show over an epic's issues (Figma "Epic" and "Issues ·
// Epics · Side panel"): how many are delivered, and Add issue; and the panel's list of them, which reads and follows them
// as a view of issues does (lib/issuegroups.js), a page at a time. The page shows them in such a view (lib/viewbar.js).

import { api } from "./api.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { plural } from "./format.js";
import { field, input } from "./forms.js";
import { icon } from "./icons.js";
import { changeIssue, createGroups, leafOf, placeLeaves, showGroups, stopGroups } from "./issuegroups.js";
import { exampleOf, holdsIssues, issuePath, otherNumber, progressMeter, progressWords } from "./issues.js";
import { closeMenu, popover } from "./menu.js";
import { base } from "./state.js";
import { issueStatuses, statusIcon } from "./statusicons.js";
import { subjectLine } from "./subjectline.js";

// everyIssue is the definition of the list of an epic's issues: every one, in the epic's own order.
const everyIssue = { filter: { match: "all", conditions: [] }, groupBy: [], sort: [], properties: ["identifier"] };

// issueCardRow is an issue as a Card/Row of org's issues: its status's icon, then its identifier and its subject line,
// which open it.
export const issueCardRow = (org, i) => h("div", { class: "card-row", "data-number": String(i.number) }, statusIcon(issueStatuses[i.status]), h("div", { class: "card-row-text" },
  h("a", { class: "card-row-title", href: base + issuePath(org, i).slice(1), "data-nav": "" }, h("span", {}, i.identifier, " ", subjectLine(i.title)))));

// epicHead is what stands over an epic's issues, those of page's issue: their heading, how many are delivered, or words
// for an epic whose issues have no progress, Add issue for a viewer with issues.write on any repository, and the meter of the progress. An
// epic whose every issue is Canceled or Duplicate has none. kind is the header it draws: card or section.
export function epicHead(page, kind, words = null) {
  const { progress } = page.issue;
  const meta = progress ? progressWords(progress) + " delivered" : words;
  const title = h("h2", { class: kind === "card" ? "card-title" : "section-header-title" }, "Issues");
  return [h("header", { class: kind + "-header" }, title, meta ? h("span", { class: "card-meta" }, meta) : null, holdsIssues(page.org, "issues.write") ? addIssueButton(page) : null),
    ...(progress ? [h("div", { class: "epic-meter" }, progressMeter(progress))] : [])];
}

// epicIssues is the Issues card of page's issue, an epic (lib/issue.js issueContext), in the side panel, scroller, which
// scrolls it: its issues as a list, in the epic's order. show(page) draws the epic's progress as page has it, and answers
// once the issues show, the first time it is called; the card follows them from then on, until stop() or the Console draws
// another page.
export function epicIssues({ org, can, choices, issue: { number } }, scroller) {
  const head = h("div", {});
  const t = createGroups({ org, can, choices, epic: { number }, fail: (err) => page.fail(err), scroller, followKind: "epic", root: h("div", { class: "epic-issues" }), box: () => h("div", {}),
    itemOf: (_, i) => issueCardRow(org, i), selectedClass: "row-selected", onCount: () => null, sync: (_, first) => sync(first) });
  const el = h("section", { class: "card" }, head, t.root);
  let page = null;

  // sync draws the card as the count of its issues says, keeping those it shows already.
  async function sync(first = false) {
    const { count } = t.answer;
    const wanted = new Map();
    const box = count ? leafOf(t, wanted, [], count).box : null;
    if (!box) t.root.replaceChildren(emptyNote(org));
    else if (!t.root.contains(box)) t.root.replaceChildren(box);
    drawHead();
    await placeLeaves(t, wanted, first);
  }

  const drawHead = () => head.replaceChildren(...epicHead(page, "card", t.answer.count ? plural(t.answer.count, "issue") : "No issues"));

  return { el, number, stop: () => stopGroups(t), show: async (now) => {
    page = now;
    if (t.answer) drawHead(); else await showGroups(t, everyIssue, "");
  } };
}

// emptyNote is what the panel says of an epic without issues, to a viewer who may write some of org's or not.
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
