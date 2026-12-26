// The side panel beside a view of issues (Figma "Issues · Side panel" and the screens beside it), whichever layout
// draws the view. With one issue selected it shows the issue in full, as its page does and with the same parts
// (lib/issue.js), and the conversation pane its comments. With several, it shows the properties they share, Mixed where
// they differ, and changes one on all of them: each issue changes on its own, from the version read, and the panel says
// which didn't and why. It follows what it shows, live, and draws again only the parts that changed, so a description
// stays as it is while its issue's status moves.

import { worksIn } from "./agent.js";
import { issueSubject } from "./chat.js";
import { h } from "./dom.js";
import { epicIssues, issueCardRow } from "./epic.js";
import { plural } from "./format.js";
import { banner, failure } from "./forms.js";
import { icon } from "./icons.js";
import { assigneeItems, assignToAgent, branchesCard, choiceItems, descriptionView, factMenu, factRow, issueActivity, issueContext, issueFacts, issuePanelHeader, labelChoices,
  noDescription, propertyChoices, propertyValue, readIssue, relationsCard } from "./issue.js";
import { filesCard } from "./issuefiles.js";
import { changeIssue, settled } from "./issuegroups.js";
import { epicItems, issuesPath } from "./issues.js";
import { pause, readTagged, watchLists } from "./live.js";
import { checkMenu, saving, showSaving } from "./menu.js";
import { readOnly, visiting } from "./organization.js";
import { converseOn } from "./pane.js";
import { follows } from "./state.js";

// settleMillis is how long, in milliseconds, the panel waits before it reads another selection, so holding an arrow
// key reads only the issue it stops at.
const settleMillis = 200;
// readCount is how many of the issues selected one read asks for, which is the most a condition of a filter names.
const readCount = 100;
// changesAtOnce is how many issues a change of several sends to the API at a time.
const changesAtOnce = 6;

// issuePanel is the side panel of a view of org's issues, for a viewer who may do what can answers, with choices
// (issueChoices) for its menus. selection holds the numbers of the issues selected, as text; show() shows them once
// they changed, hides the panel when none is, and answers once it shows. onName hears the identifier of the one issue
// it shows, or its number while a read of it fails, null for none or several, and onClose drops the selection.
export function issuePanel({ org, can, choices, selection, onName, onClose }) {
  const p = { org, can, choices, selection, onName, onClose, key: "", conversationNumber: null, epicIssues: null, parts: new Map(), failures: null, error: failure(),
    el: h("aside", { class: "card issue-panel", "aria-label": "Selected issues", hidden: true }) };
  return { el: p.el, show: () => show(p) };
}

// followed is the signal of what the panel follows from now on, in place of what it followed before.
function followed() {
  const stop = new AbortController();
  follows(stop, "panel");
  return stop.signal;
}

// converse gives the conversation pane subject, the issue of number's, or the page's own again for null.
function converse(p, number, subject = null, ask) {
  p.conversationNumber = number;
  converseOn(subject, ask);
}

async function show(p) {
  const signal = followed();
  const { size } = p.selection.numbers;
  p.failures = null;
  if (size !== 1) {
    dropEpicIssues(p);
    p.onName(null);
    converse(p, null);
  }
  if (!size) {
    p.el.hidden = true;
    return place(p, "", []);
  }
  if (!p.el.hidden) await new Promise((resolve) => setTimeout(resolve, settleMillis));
  if (!signal.aborted) await draw(p, signal);
}

// draw reads the issues selected, draws them, and follows them. A read that fails says why in their place, and is
// tried again after delay, then longer, unless the viewer may not read them. The conversation pane leaves another
// issue's comments, and keeps this one's, with what the viewer writes there.
async function draw(p, signal, notice = null, delay = 1000) {
  const numbers = [...p.selection.numbers];
  try {
    const lists = numbers.length === 1 ? await drawIssue(p, numbers[0], signal, notice) : await drawIssues(p, numbers, signal);
    if (!signal.aborted) follow(p, lists, signal);
  } catch (err) {
    if (signal.aborted) return;
    dropEpicIssues(p);
    place(p, "failed", [["header", "", () => panelHeader(p, "Selected issues")], ["failed", err.message, () => note(banner("danger", "This can't be shown now", err.message))]]);
    if (numbers.length === 1) p.onName(numbers[0]);
    if (numbers[0] !== p.conversationNumber) converse(p, null);
    if ([401, 403].includes(err.status)) return;
    pause(delay).then((longer) => { if (!signal.aborted) draw(p, signal, notice, longer); });
  }
}

// follow draws the panel again once one of lists, what it shows, changes, and the viewer has no menu or dialog open.
async function follow(p, lists, signal) {
  if (!await watchLists(lists, () => true, signal, { gone: true })) return;
  await settled(p, signal);
  if (!signal.aborted) draw(p, signal);
}

// place shows parts in the panel, each a name, what it is drawn from and what draws it, for the selection key names.
// A part the panel shows already, drawn from the same, stays where it is: moving a description's frame would load it
// again. The focus stays on the button that held it, by its label, though the button was drawn again.
function place(p, key, parts) {
  const again = p.key === key;
  const focused = p.el.contains(document.activeElement) ? document.activeElement.getAttribute("aria-label") : null;
  const old = again ? p.parts : new Map();
  p.key = key;
  p.error.el.hidden = true;
  p.parts = new Map(parts.map(([name, from, build]) => {
    const source = JSON.stringify(from);
    return [name, old.get(name)?.source === source ? old.get(name) : { source, els: [build()].flat().filter(Boolean) }];
  }));
  const els = [...p.parts.values()].flatMap((part) => part.els);
  for (const el of [...p.el.children]) if (!els.includes(el)) el.remove();
  els.forEach((el, n) => { if (p.el.children[n] !== el) p.el.insertBefore(el, p.el.children[n] || null); });
  if (!again) p.el.scrollTop = 0;
  if (parts.length) p.el.hidden = false;
  if (focused && !p.el.contains(document.activeElement)) p.el.querySelector('[aria-label="' + CSS.escape(focused) + '"]')?.focus({ preventScroll: true });
}

// closeButton closes the panel, which drops the selection.
const closeButton = (p) => h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Close the side panel", title: "Close", onclick: () => p.onClose() }, icon("x"));
// panelHeader is the panel's header where it shows no single issue.
const panelHeader = (p, title) => h("header", { class: "card-header issue-panel-header" }, h("h2", { class: "card-title" }, title), closeButton(p));
// note is a Banner at the top of the panel.
const note = (el) => h("div", { class: "issue-panel-note" }, el);

// drawIssue shows the issue of number in full, and answers the lists to follow it by; an issue that isn't there says
// so. The conversation pane shows its comments meanwhile.
async function drawIssue(p, number, signal, notice) {
  const { org, can, choices } = p;
  const key = "issue " + number;
  let read;
  try {
    read = await readIssue(org, number);
  } catch (err) {
    if (err.status !== 404) throw err;
    if (signal.aborted) return [];
    dropEpicIssues(p);
    p.onName(null);
    converse(p, null);
    place(p, key, [["header", "", () => panelHeader(p, "No such issue")],
      ["missing", "", () => h("p", { class: "card-body card-note" }, "The issue was deleted, or never was in " + org.name + ".")]]);
    return [];
  }
  if (signal.aborted) return [];
  const { issue } = read;
  const page = issueContext(read, { org, can, choices, fail: p.error.fail, refresh: (message) => draw(p, followed(), message ? { key, message } : null), onDelete: p.onClose });
  await showEpicIssues(p, page);
  if (signal.aborted) return [];
  const { message = "" } = notice?.key === key ? notice : {};
  place(p, key, [
    ["header", issue, () => issuePanelHeader(page, closeButton(p))],
    ["notice", message, () => (message ? note(banner("warning", null, message)) : null)],
    ["error", "", () => note(p.error.el)],
    ["facts", issue, () => h("div", { class: "facts" }, issueFacts(page))],
    ["description", [issue.description, issue.descriptionHTML], () => h("div", { class: "issue-panel-description" }, descriptionView(org, issue, noDescription(page.can)))],
    ["epic issues", [issue.kind], () => p.epicIssues?.el],
    ["files", [issue.identifier, issue.repository, read.files], () => filesCard(page, read.files)],
    ["relations", [issue.identifier, read.relations], () => relationsCard(page, read.relations)],
    ["branches", [issue.identifier, read.branches], () => (issue.kind === "epic" ? null : branchesCard(org, issue, read.branches))],
    ["agent", issue, () => { const button = assignToAgent(page); return button && h("div", { class: "issue-panel-agent" }, button); }],
    ["activity", read.events, () => issueActivity(issue, read.events)],
  ]);
  p.onName(issue.identifier);
  const subject = issueSubject(org, issue.number, issue.identifier, page.can);
  converse(p, number, visiting(org) ? readOnly(subject, org) : subject, can("agents.assign"));
  return read.lists;
}

// showEpicIssues readies the Issues section of page's issue, an epic: the one the panel shows already, which follows its
// issues by itself, or a new one. For an issue it drops the section of the epic before.
async function showEpicIssues(p, page) {
  const epicNumber = page.issue.kind === "epic" ? page.issue.number : null;
  if (p.epicIssues?.number !== epicNumber) dropEpicIssues(p);
  if (epicNumber) await (p.epicIssues ??= epicIssues(page, p.el)).show(page);
}
// dropEpicIssues stops following the issues of the epic the panel no longer shows.
function dropEpicIssues(p) {
  p.epicIssues?.stop();
  p.epicIssues = null;
}

// drawIssues shows the issues of numbers together: how many they are, which of them the last change failed for, the
// properties a change of several takes, and the issues, each linked to its page. It answers the lists to follow them by.
async function drawIssues(p, numbers, signal) {
  const paths = [];
  for (let n = 0; n < numbers.length; n += readCount) {
    paths.push(issuesPath(p.org, { filter: { conditions: [{ property: "identifier", operator: "any_of", values: numbers.slice(n, n + readCount) }] }, limit: String(readCount) }));
  }
  const answers = await Promise.all(paths.map((path) => readTagged(path)));
  if (signal.aborted) return [];
  const issuesByNumber = new Map(answers.flatMap((a) => a.data.issues).map((i) => [String(i.number), i]));
  const issues = numbers.map((number) => issuesByNumber.get(number)).filter(Boolean);
  const kind = issues.length && issues.every((i) => i.kind === "epic") ? "epic" : "issue";
  place(p, "issues", [
    ["header", [issues.length, kind], () => panelHeader(p, plural(issues.length, kind) + " selected")],
    ["failures", p.failures, () => (p.failures ? note(failuresBanner(p)) : null)],
    ["facts", issues, () => h("div", { class: "facts" }, sharedFacts(p, issues))],
    ["issues", issues.map((i) => [i.identifier, i.title, i.status]), () => h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, kind === "epic" ? "Epics" : "Issues")), issues.map((i) => issueCardRow(p.org, i)))],
  ]);
  return paths.map((path, n) => [path, answers[n].tag]);
}

// failuresBanner says how many of the issues the last change failed for, and why each did, until the viewer dismisses
// it, changes the issues again or selects others.
function failuresBanner(p) {
  const { count, failures } = p.failures;
  const dismiss = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Dismiss", title: "Dismiss", onclick: (e) => {
    p.failures = null;
    e.currentTarget.closest(".issue-panel-note").remove();
  } }, icon("x"));
  return banner("danger", failures.length + " of " + (count === 1 ? "1 issue" : count + " issues") + (failures.length === 1 ? " wasn’t changed" : " weren’t changed"),
    failures.map(([identifier, reason]) => h("span", { class: "issue-panel-failure" }, identifier + ": " + reason)), dismiss);
}

// mixed is the value of a property on which the issues selected differ.
const mixed = () => [icon("ellipsis"), h("span", { class: "fact-mixed" }, "Mixed")];

// propertyOf is an issue's value of the field a patch names, as the patch would set it.
const propertyOf = (issue, field) => (field === "assigneeID" ? issue.assignee?.id ?? null : field === "epicNumber" ? issue.epic?.number ?? null : issue[field]);

// sharedFacts are the properties of issues that a change of several takes, as Fact rows: the value they share, or
// Mixed. For a viewer with issues.write on them all each opens the menu that an issue's own does, but Status offers no Duplicate,
// since a duplicate names its original, and Assignee only the agents who work on what each of the issues is about,
// whom the viewer assigns with agents.assign, beside the one they are all assigned to now. Epic shows for issues alone,
// since an epic is in none.
function sharedFacts(p, issues) {
  const { can, choices } = p;
  if (!issues.length) return [];
  const write = issues.every((i) => can("issues.write", i));
  const statusChoices = Object.fromEntries(Object.entries(propertyChoices.status).filter(([status]) => status !== "duplicate"));
  const row = (label, property, field, items) => {
    const shared = issues.every((i) => propertyOf(i, field) === propertyOf(issues[0], field));
    const value = shared ? propertyValue(property, issues[0]) : mixed();
    return write ? factMenu(label, value, (choose) => items(shared ? propertyOf(issues[0], field) : undefined, choose),
      (patch) => changeAll(p, issues, (i) => (patch[field] === propertyOf(i, field) ? null : patch))) : factRow(label, value);
  };
  const listRow = (label, property, offered = propertyChoices[property]) => row(label, property, property, (value, choose) => choiceItems(property, offered, value, choose));
  const agents = choices.agents.filter((a) => issues.every((i) => (can("agents.assign") && worksIn(a, i.repository?.id)) || a.id === i.assignee?.id));
  return [listRow("Status", "status", statusChoices), listRow("Priority", "priority"), listRow("Estimate", "estimate"),
    row("Assignee", "assignee", "assigneeID", (assigneeID, choose) => assigneeItems({ members: choices.members, agents }, assigneeID, choose)),
    labelsRow(p, issues),
    issues.some((i) => i.kind === "epic") ? null : row("Epic", "epic", "epicNumber", (epicNumber, choose) => epicItems(choices.epics, epicNumber, choose))];
}

// labelsRow is the labels of issues as a Fact row: those they share when each carries the same, or Mixed. Its check
// menu marks a label only some of them carry as mixed, which leaves it as each has it until the viewer checks it, for
// all of them, or then unchecks it, for none.
function labelsRow(p, issues) {
  const labelIDs = (i) => i.labels.map((l) => l.id);
  const carried = (id) => issues.filter((i) => labelIDs(i).includes(id)).length;
  const shared = issues.every((i) => labelIDs(i).every((id) => carried(id) === issues.length));
  const value = shared ? [issues[0].labels.map((l) => l.name).join(", ") || "None"] : mixed();
  if (!issues.every((i) => p.can("issues.write", i)) || !p.choices.labels.length) return factRow("Labels", value);
  const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "Labels: change them" }, value, icon("chevron-down"));
  button.addEventListener("click", () => saving(button) || checkMenu(button, "start",
    labelChoices(p.choices.labels, ({ id }) => ({ checked: carried(id) === issues.length, mixed: carried(id) > 0 && carried(id) < issues.length })),
    (added, removed) => showSaving(button, value, changeAll(p, issues, (i) => labelsPatch(labelIDs(i), added.map((l) => l.id), removed.map((l) => l.id))))));
  return factRow("Labels", button);
}

// labelsPatch is the patch that gives an issue with labelIDs those added and takes off those removed, null when it
// changes nothing.
export function labelsPatch(labelIDs, added, removed) {
  const changed = [...labelIDs.filter((id) => !removed.includes(id)), ...added.filter((id) => !labelIDs.includes(id))];
  return changed.length === labelIDs.length && changed.every((id) => labelIDs.includes(id)) ? null : { labelIDs: changed };
}

// changeAll changes each of issues as patchOf(issue) says, and shows them as they then are, with those that failed.
async function changeAll(p, issues, patchOf) {
  const { numbers } = p.selection;
  const failures = await changeIssues(issues, patchOf, (i, patch) => changeIssue(p, i, patch));
  if (p.selection.numbers !== numbers) return;
  p.failures = failures.length ? { count: issues.length, failures } : null;
  await draw(p, followed());
}

// changeIssues changes each of issues with change(issue, patch), a few at a time, patchOf(issue) saying what changes,
// null for an issue that stays as it is. Each changes on its own: it answers those that failed, in order, each its
// identifier and why.
export async function changeIssues(issues, patchOf, change) {
  const changes = issues.map((issue) => [issue, patchOf(issue)]).filter(([, patch]) => patch);
  const reasons = new Map();
  const queue = [...changes];
  const work = async () => {
    for (let next = queue.shift(); next; next = queue.shift()) {
      try {
        await change(...next);
      } catch (err) {
        reasons.set(next[0], err.status === 412 ? "someone else changed it meanwhile. Try again." : err.message);
      }
    }
  };
  await Promise.all(Array.from({ length: changesAtOnce }, work));
  return issues.filter((i) => reasons.has(i)).map((i) => [i.identifier, reasons.get(i)]);
}
