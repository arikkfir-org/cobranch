// The parts of an issue that its page (pages/org/issues.js) shares with whatever else shows an issue in full.

import { taskPage, worksIn } from "./agent.js";
import { h } from "./dom.js";
import { capitalized, since, when, whenExactly } from "./format.js";
import { avatar, icon, principalAvatar } from "./icons.js";
import { issueStatuses, item, labelTag, nobodyAvatar, propertyIcon, statusItems } from "./issues.js";
import { issueEstimates, issuePriorities } from "./issueviews.js";
import { checkButton, popover, saving, showSaving } from "./menu.js";
import { principal } from "./principal.js";
import { base, me } from "./state.js";

// taskAtWork are the states of a task still at work on its issue, which the issue's Task row shows as a Quiet badge.
const taskAtWork = { queued: { word: "Queued", tone: "neutral" }, running: { word: "Running", tone: "ai" }, waiting: { word: "Waiting", tone: "neutral" } };

// createdLabel is when an issue was opened, as its properties say it: how long ago on its first day, its date after.
const createdLabel = (at) => Date.now() - new Date(at).getTime() < 24 * 60 * 60 * 1000 ? capitalized(since(at)) : when(at);

// issueFacts are an issue's properties as Fact rows: its status, priority, estimate, assignee, the task its agent
// works on it in, labels, repository, and when and by whom it was created and closed. Its status, priority, estimate,
// assignee and repository lead with their icon, and so does an empty one, which keeps the values in line. For a viewer
// with issues.write each of the first is a Small Ghost button that opens a Menu of its choices, each with its icon,
// checked as the issue stands, and saves a pick at once, showing it saving (showSaving); its labels open a check menu
// (checkButton), which saves them all once it closes. The Status menu's Duplicate asks first which issue it duplicates
// (duplicateDialog). page is { org, issue, can, choices, save, path, refresh }, choices as issueChoices answers them.
export function issueFacts(page) {
  const { org, issue, can, choices, save } = page;
  const write = can("issues.write");
  const fact = (label, ...value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label), h("div", { class: "fact-value" }, value));
  // menu is a fact's value as a ghost button opening the items build(choose) returns, or the value alone for a reader;
  // choose(value, patch) closes it and saves patch, the button showing value saving meanwhile.
  const menu = (label, value, build) => {
    if (!write) return fact(label, value);
    const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": label + ": change it" }, value, icon("chevron-down"));
    button.addEventListener("click", () => saving(button) || popover(button, "start", (close) => build((picked, patch) => { close(); showSaving(button, picked, save(patch)); })));
    return fact(label, button);
  };
  // listMenu is menu for a property whose choices are a table of words by value, such as issuePriorities.
  const listMenu = (label, property, table) => menu(label, [propertyIcon(property, issue[property]), table[issue[property]].word], (choose) => Object.entries(table).map(([value, { word }]) =>
    item(word, value === issue[property], () => choose([propertyIcon(property, value), word], { [property]: value }), propertyIcon(property, value))));
  const { members, agents, repositories, labels } = choices;
  const labelIDs = issue.labels.map((l) => l.id);
  const offered = agents.filter((a) => (can("agents.assign") && worksIn(a, issue.repository?.id)) || a.id === issue.assignee?.id);
  return [
    menu("Status", [propertyIcon("status", issue.status), issueStatuses[issue.status].word], (choose) => statusItems(page, choose)),
    listMenu("Priority", "priority", issuePriorities),
    listMenu("Estimate", "estimate", issueEstimates),
    menu("Assignee", issue.assignee ? [principalAvatar(issue.assignee, 16), issue.assignee.displayName] : [nobodyAvatar(16), "Nobody yet"], (choose) => [
      item("Nobody", !issue.assignee, () => choose([nobodyAvatar(16), "Nobody yet"], { assigneeID: null }), nobodyAvatar()),
      members.map((m) => item(m.displayName + (m.userID === me.id ? " (you)" : ""), m.userID === issue.assignee?.id,
        () => choose([avatar(m.displayName, false, 16), m.displayName], { assigneeID: m.userID }), avatar(m.displayName))),
      offered.map((a) => item(a.name, a.id === issue.assignee?.id, () => choose([avatar(a.name, true, 16), a.name], { assigneeID: a.id }), avatar(a.name, true)))]),
    issue.task && taskAtWork[issue.task.state] ? fact("Task", h("a", { class: "issue-task", href: taskPage(org, issue.task, issue.assignee.id), "data-nav": "" }, "#" + issue.task.number),
      h("span", { class: "badge-quiet tone-" + taskAtWork[issue.task.state].tone }, taskAtWork[issue.task.state].word)) : null,
    write && labels.length ? fact("Labels", checkButton({ choices: labels.map((l) => ({ id: l.id, name: l.name, title: l.description, lead: labelTag(l), checked: labelIDs.includes(l.id) })),
      save: (added, removed) => save({ labelIDs: [...labelIDs.filter((id) => !removed.some((l) => l.id === id)), ...added.map((l) => l.id)] }),
      empty: "None", "aria-label": "Labels: change them" }))
      : menu("Labels", issue.labels.length ? issue.labels.map((l) => l.name).join(", ") : "None", () =>
        [h("a", { class: "menu-item", href: base + org.slug + "/issues/labels", "data-nav": "", role: "menuitem" }, h("span", {}, "No labels yet: make one"))]),
    menu("Repository", [propertyIcon("repository", repositories.find((r) => r.id === issue.repository?.id)), issue.repository ? issue.repository.slug : "No repository"], (choose) => [
      item("No repository", !issue.repository, () => choose([propertyIcon("repository"), "No repository"], { repositoryID: null }), propertyIcon("repository")),
      repositories.map((r) => item(r.slug, r.id === issue.repository?.id, () => choose([propertyIcon("repository", r), r.slug], { repositoryID: r.id }), propertyIcon("repository", r)))]),
    fact("Created", [h("span", { title: whenExactly(issue.createdAt) }, createdLabel(issue.createdAt)), " by ", issue.createdBy ? principal(issue.createdBy, { org }) : "someone since gone"]),
    issue.closedAt ? fact("Closed", h("span", { title: whenExactly(issue.closedAt) }, when(issue.closedAt))) : null,
  ];
}
