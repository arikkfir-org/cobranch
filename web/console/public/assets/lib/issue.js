// An issue in full, as its page (pages/org/issues.js) and the side panel beside a view of issues (lib/issuepanel.js)
// show it: what they read of it, and its parts. Its header, description, properties, relations, branches and activity
// are each built from what was read, and save each change at once, from the version read.

import { taskPage, worksIn } from "./agent.js";
import { api } from "./api.js";
import { branchBadge } from "./branches.js";
import { copyBranchName, copyIssueKey, designStyle, mdxStyle } from "./code.js";
import { markCode } from "./codemarks.js";
import { ask, openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { ago, capitalized, since, when, whenExactly } from "./format.js";
import { banner, field, input, selectBox, textarea } from "./forms.js";
import { avatar, icon, principalAvatar } from "./icons.js";
import { blockedByMark, branchHref, causeWords, epicIcon, epicItems, epicMark, exampleOf, issueKeyLink, issuePath, issueStatuses, issueStatusTag, item, labelTag, linkEventWords,
  linkOrigins, linkVerbs, mayMove, moveDialog, nobodyAvatar, otherNumber, propertyIcon, statusItems } from "./issues.js";
import { takeFiles } from "./issuefiles.js";
import { issueEstimates, issuePriorities } from "./issueviews.js";
import { readTagged } from "./live.js";
import { renderedFrame, writtenFrame } from "./markdown.js";
import { renderDescription, sentence } from "./mdx.js";
import { mentionMenu } from "./mentionmenu.js";
import { checkButton, closeMenu, popover, saving, showSaving } from "./menu.js";
import { visiting } from "./organization.js";
import { principal, principalParts } from "./principal.js";
import { base, me } from "./state.js";
import { issueIcon } from "./statusicons.js";
import { plainSubject, subjectLine } from "./subjectline.js";

// readIssue reads an issue of org in full, by its number: the issue, its activity's events, its relations, its branches
// and its files, and for withGrants whom it is shared with (grants), with its path in the API and the lists to follow it
// by, each a path and the ETag of what was read.
export async function readIssue(org, number, withGrants = false) {
  const path = "/orgs/" + org.slug + "/issues/" + number;
  const paths = ["", "/activity", "/relations", "/branches", "/artifacts", ...(withGrants ? ["/access"] : [])].map((part) => path + part);
  const answers = await Promise.all(paths.map((p) => readTagged(p)));
  const [issue, { events }, { relations }, { branches }, { artifacts: files }, { grants } = { grants: [] }] = answers.map((a) => a.data);
  return { issue, events, relations, branches, files, grants, path, lists: paths.map((p, n) => [p, answers[n].tag]) };
}

// issueContext is what the parts of an issue read in full (readIssue) are built from: the issue, org, what the viewer
// may do with it (can, as issueCan answers it), choices as issueChoices answers them, and save(patch), which changes the fields patch names from the
// version read, and shows the issue as it then is, through refresh(notice): when someone changed it meanwhile, as they
// left it, notice saying so. fail shows any other refusal, and onDelete runs once the viewer deleted it.
export function issueContext({ issue, path }, { org, can, choices, refresh, fail, onDelete }) {
  const tag = '"' + issue.version + '"';
  const save = (patch) => api("PATCH", path, patch, { "Content-Type": "application/merge-patch+json", "If-Match": tag })
    .then(() => refresh()).catch((err) => (err.status === 412 ? refresh("Someone changed it meanwhile: here it is as they left it. Make your change again.") : fail(err)));
  return { org, issue, can: (p, other = issue) => can(p, other), choices, save, fail, path, tag, refresh, onDelete };
}

// taskAtWork are the states of a task still at work on its issue, which the issue's Task row shows as a Quiet badge.
const taskAtWork = { queued: { word: "Queued", tone: "neutral" }, running: { word: "Running", tone: "ai" }, waiting: { word: "Waiting", tone: "neutral" } };

// createdLabel is when an issue was opened, as its properties say it: how long ago on its first day, its date after.
const createdLabel = (at) => Date.now() - new Date(at).getTime() < 24 * 60 * 60 * 1000 ? capitalized(since(at)) : when(at);

// propertyValue is an issue's value of property (status, priority, estimate, assignee or epic) after its icon.
export function propertyValue(property, issue) {
  if (property === "epic") return [propertyIcon("epic"), issue.epic ? subjectLine(issue.epic.title) : "No epic"];
  if (property === "assignee") return issue.assignee ? [principalAvatar(issue.assignee, 16), issue.assignee.displayName] : [nobodyAvatar(16), "Nobody yet"];
  return [propertyIcon(property, issue[property]), propertyChoices[property][issue[property]].word];
}
// propertyChoices are the values of the properties that take one of a few, each with its word.
export const propertyChoices = { status: issueStatuses, priority: issuePriorities, estimate: issueEstimates };

// factRow is a Fact row: a property's label, then its value.
export const factRow = (label, ...value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label), h("div", { class: "fact-value" }, value));

// factMenu is a Fact row whose value is a Small Ghost button that opens a Menu of the items build(choose) returns;
// choose(value, patch) closes it and saves patch with save, the button showing value saving meanwhile (showSaving).
export function factMenu(label, value, build, save) {
  const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": label + ": change it" }, value, icon("chevron-down"));
  button.addEventListener("click", () => saving(button) || popover(button, "start", (close) => build((picked, patch) => { close(); showSaving(button, picked, save(patch)); })));
  return factRow(label, button);
}

// choiceItems are the items of a menu that picks a value of property among choices, words by value, each with its
// icon, the one at value checked.
export const choiceItems = (property, choices, value, choose) => Object.entries(choices).map(([v, { word }]) =>
  item(word, v === value, () => choose([propertyIcon(property, v), word], { [property]: v }), propertyIcon(property, v)));

// assigneeItems are the items of a menu that assigns to nobody, to one of members or to one of agents, the one of ID
// assigneeID checked: null for nobody, undefined for none of them.
export const assigneeItems = ({ members, agents }, assigneeID, choose) => [
  item("Nobody", assigneeID === null, () => choose([nobodyAvatar(16), "Nobody yet"], { assigneeID: null }), nobodyAvatar()),
  members.map((m) => item(m.displayName + (m.userID === me.id ? " (you)" : ""), m.userID === assigneeID,
    () => choose([avatar(m.displayName, false, 16), m.displayName], { assigneeID: m.userID }), avatar(m.displayName))),
  agents.map((a) => item(a.name, a.id === assigneeID, () => choose([avatar(a.name, true, 16), a.name], { assigneeID: a.id }), avatar(a.name, true)))];

// labelChoices are the organization's labels as the choices of a check menu (lib/menu.js checkMenu), marks(label)
// saying how each is marked.
export const labelChoices = (labels, marks) => labels.map((l) => ({ id: l.id, name: l.name, title: l.description, lead: labelTag(l), ...marks(l) }));

// issueFacts are an issue's properties as Fact rows: its status, priority, estimate, assignee, the task its agent
// works on it in, labels, the epic it is in unless it is one itself, repository, and when and by whom it was created
// and closed. Its status, priority, estimate, assignee, epic and repository lead with their icon, and so does an empty
// one, which keeps the values in line. For a viewer with issues.write each of the first is a Small Ghost button that
// opens a Menu of its choices, each with its icon, checked as the issue stands, and saves a pick at once, showing it
// saving (showSaving); its labels open a check menu (checkButton), which saves them all once it closes. The Status
// menu's Duplicate asks first which issue it duplicates (duplicateDialog), and the Repository menu, of those the viewer
// may move it to (mayMove), whether to move it there (moveDialog). page is the issue's issueContext.
export function issueFacts(page) {
  const { org, issue, can, choices, save } = page;
  const write = can("issues.write");
  // menu is a fact as a menu, or its value alone for a reader.
  const menu = (label, value, build) => (write ? factMenu(label, value, build, save) : factRow(label, value));
  const listMenu = (label, property) => menu(label, propertyValue(property, issue), (choose) => choiceItems(property, propertyChoices[property], issue[property], choose));
  const { members, agents, repositories, labels, epics } = choices;
  const labelIDs = issue.labels.map((l) => l.id);
  const repositoryValue = [propertyIcon("repository", repositories.find((r) => r.id === issue.repository?.id)), issue.repository ? issue.repository.slug : can("issues.read", {}) ? "No repository" : "One you can’t read"];
  const targets = repositories.filter((r) => r.id === issue.repository?.id || mayMove(can, issue, r));
  const movable = targets.some((r) => r.id !== issue.repository?.id);
  const moveTo = (r) => { closeMenu(); if (r.id !== issue.repository?.id) moveDialog({ org, issue, repository: r, move: () => save({ repositoryID: r.id }) }); };
  const offered = agents.filter((a) => (can("agents.assign") && worksIn(a, issue.repository?.id)) || a.id === issue.assignee?.id);
  return [
    menu("Status", propertyValue("status", issue), (choose) => statusItems(page, choose)),
    listMenu("Priority", "priority"),
    listMenu("Estimate", "estimate"),
    menu("Assignee", propertyValue("assignee", issue), (choose) => assigneeItems({ members, agents: offered }, issue.assignee?.id ?? null, choose)),
    issue.task && taskAtWork[issue.task.state] ? factRow("Task", h("a", { class: "issue-task", href: taskPage(org, issue.task, issue.assignee.id), "data-nav": "" }, "#" + issue.task.number),
      h("span", { class: "badge-quiet tone-" + taskAtWork[issue.task.state].tone }, taskAtWork[issue.task.state].word)) : null,
    write && labels.length ? factRow("Labels", checkButton({ choices: labelChoices(labels, (l) => ({ checked: labelIDs.includes(l.id) })),
      save: (added, removed) => save({ labelIDs: [...labelIDs.filter((id) => !removed.some((l) => l.id === id)), ...added.map((l) => l.id)] }),
      empty: "None", "aria-label": "Labels: change them" }))
      : menu("Labels", issue.labels.length ? issue.labels.map((l) => l.name).join(", ") : "None", () =>
        [h("a", { class: "menu-item", href: base + org.slug + "/issues/labels", "data-nav": "", role: "menuitem" }, h("span", {}, "No labels yet: make one"))]),
    issue.kind === "epic" ? null : menu("Epic", propertyValue("epic", issue), (choose) => epicItems(epics, issue.epic?.number ?? null, choose)),
    movable ? menu("Repository", repositoryValue, () => targets.map((r) => item(r.slug, r.id === issue.repository?.id, () => moveTo(r), propertyIcon("repository", r))))
      : factRow("Repository", repositoryValue),
    factRow("Created", [h("span", { title: whenExactly(issue.createdAt) }, createdLabel(issue.createdAt)), " by ", issue.createdBy ? principal(issue.createdBy, { org }) : "someone since gone"]),
    issue.closedAt ? factRow("Closed", h("span", { title: whenExactly(issue.closedAt) }, when(issue.closedAt))) : null,
  ];
}

// subjectHelp says, under a subject line's field, which of its Markdown renders.
export const subjectHelp = "One line. Code, bold, italic and strikethrough render.";

// descriptionHelp says, under a description's field, what it is written in.
export const descriptionHelp = "Markdown, or MDX when it uses Cobranch's components: Aside, Badge, Card, CardGrid, Steps, Tabs and TabItem, Flow and Sequence.";

// branchName is the name to give a branch that works on an issue: its identifier and the words of its subject line in
// lowercase, cut at a word within 60 characters, as Linear's "Copy git branch name" does.
function branchName(i) {
  const words = plainSubject(i.title).toLowerCase().normalize("NFKD").replace(/[̀-ͯ'’]/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
  const name = (i.identifier.toLowerCase() + "-" + words).replace(/-$/, "");
  return name.length <= 60 ? name : name.slice(0, 61).replace(/-[^-]*$/, "");
}
// descriptionView is an issue's description as its page shows it: MDX rendered in the browser, Markdown as the API
// rendered it, or what nothing says when it has none.
export const descriptionView = (org, issue, nothing) => issue.descriptionFormat === "mdx" ? mdxDescription(org, issue)
  : issue.descriptionHTML ? writtenFrame(issue.descriptionHTML) : h("p", { class: "page-header-description" }, nothing);

// noDescription is what an issue without a description says in its place, to a viewer who may do what can answers.
export const noDescription = (can) => (can("issues.write") ? "No description yet. Edit adds one." : "No description.");

// descriptionField is the Description field of an issue's editor: its label beside Write and Preview, then the text
// box, or under Preview the draft as the issue's page will show it once saved, then help. The issue is identifier,
// "new" for one not yet filed. Each Preview asks the API to render the draft, and shows the latest answer only.
export function descriptionField(org, description, identifier, help) {
  const box = markCode(mentionMenu(description));
  const preview = h("div", { class: "issue-description", hidden: true });
  let asked = 0;
  const view = (word, previewing) => h("button", { type: "button", "aria-pressed": String(!previewing), onclick: (e) => {
    e.currentTarget.parentElement.querySelectorAll("button").forEach((b) => b.setAttribute("aria-pressed", String(b === e.currentTarget)));
    box.hidden = previewing;
    preview.hidden = !previewing;
    if (!previewing) return description.focus();
    const draft = description.value, mine = ++asked;
    preview.replaceChildren(h("p", { class: "muted" }, "Rendering…"));
    // An answer to an earlier Preview draws nothing, so the browser doesn't render an MDX draft nobody will see.
    const latest = (draw) => (answer) => { if (mine === asked) preview.replaceChildren(draw(answer)); };
    api("POST", "/orgs/" + org.slug + "/issues/preview", { description: draft }).then(
      latest((rendered) => descriptionView(org, { ...rendered, description: draft, identifier }, "Nothing to preview yet.")),
      latest((err) => banner("danger", "This draft can't be previewed", err.message)));
  } }, word);
  description.setAttribute("aria-label", "Description");
  return h("div", { class: "field" }, h("div", { class: "issue-description-label" }, h("span", { class: "field-label" }, "Description"),
    h("div", { class: "segmented issue-description-views", role: "group", "aria-label": "View" }, view("Write", false), view("Preview", true))),
  box, preview, h("span", { class: "field-help" }, help));
}

// mdxDescription is an issue's MDX description, which the browser renders (lib/mdx.js renderDescription): Rendering…
// until it shows, with the design pages' stylesheet when it draws a diagram. When it can't be shown, it says why, over
// its source, which shows as a document's code block does.
function mdxDescription(org, issue) {
  const el = h("div", { class: "issue-description" }, h("p", { class: "muted" }, "Rendering…"));
  renderDescription(issue.description, org.slug, issue.identifier)
    .then(async (page) => (page.error === undefined && page.html.includes("dg-fig") ? { ...page, style: page.style + await designStyle() } : page))
    .catch((err) => ({ error: String((err && err.message) || err) }))
    .then((page) => el.replaceChildren(...(page.error === undefined ? [writtenFrame(page.html, mdxStyle() + page.style)]
      : [banner("danger", "This description can't be shown", sentence(page.error)), renderedFrame(h("pre", {}, h("code", {}, issue.description)).outerHTML)])));
  return el;
}

// issueKeyLine is an issue's key line: its key, after an epic's icon, its status, its Blocked by mark and the epic it
// is in, then, for a viewer with issues.write, Edit, which edits its subject line and description, an icon alone when
// compact, and, for a member, More: its branch name and its link to copy, and Delete for issues.manage.
// Unless compact, Copy issue key follows the key.
function issueKeyLine({ org, issue, can, save, fail, path, tag, onDelete }, compact = false) {
  const name = branchName(issue);
  const epic = issue.kind === "epic";
  const copy = (word, glyph, text) => h("button", { class: "menu-item", type: "button", role: "menuitem", title: text,
    onclick: () => { closeMenu(); navigator.clipboard.writeText(text).catch(fail); } }, icon(glyph), h("span", {}, word));
  const more = visiting(org) ? null : h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "More", title: "More" }, icon("ellipsis"));
  more?.addEventListener("click", () => popover(more, "end", (close) => [epic ? null : copy("Copy branch name", "git-branch", name),
    copy("Copy link", "link", location.origin + base + issuePath(org, issue).slice(1)),
    can("issues.manage") ? [h("hr", { class: "menu-divider" }), h("button", { class: "menu-item menu-item-danger", type: "button", role: "menuitem", onclick: () => {
      close();
      ask("Delete " + issue.identifier + "?", epic ? "It goes with its activity and comments. Its issues stay, in no epic. An epic that won't be done is Canceled instead."
        : "It goes with its activity and comments. An issue that won't be done is Canceled instead.", "Delete",
        () => api("DELETE", path, undefined, { "If-Match": tag }).then(() => onDelete()));
    } }, icon("x"), h("span", {}, epic ? "Delete epic" : "Delete issue"))] : null], "issue-more-menu"));
  const edit = () => {
    const title = input({ name: "title", required: true, maxlength: 200, value: issue.title });
    const description = takeFiles(textarea({ name: "description", rows: 10, maxlength: 65536 }), org, issue.number, fail);
    description.value = issue.description;
    openDialog({ title: "Edit " + issue.identifier, action: "Save", body: [field("Subject line", title, subjectHelp), descriptionField(org, description, issue.identifier, descriptionHelp)],
      submit: () => save({ title: title.value, description: description.value }) });
  };
  const editButton = compact ? h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Edit", title: "Edit", onclick: edit }, icon("pencil"))
    : h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: edit }, icon("pencil"), "Edit");
  return [h("div", { class: "issue-marks" }, epicIcon(issue), compact ? issueKeyLink(org, issue) : [h("code", { class: "row-mono" }, issue.identifier), copyIssueKey(issue.identifier)],
    issueStatusTag(issue.status), blockedByMark(issue), epicMark(org, issue)), can("issues.write") ? editButton : null, more];
}

// issueHeader is the top of an issue's page: its key line, then its subject line.
export const issueHeader = (page) => h("header", { class: "issue-header" }, h("div", { class: "issue-key" }, issueKeyLine(page)),
  h("h1", { class: "page-header-title" }, subjectLine(page.issue.title, "large")));

// issuePanelHeader is the top of an issue in the side panel: its key line, whose key opens its page and whose end is
// closeButton, then its subject line.
export const issuePanelHeader = (page, closeButton) => [h("header", { class: "card-header issue-panel-header" }, issueKeyLine(page, true), closeButton),
  h("h2", { class: "issue-panel-subject" }, subjectLine(page.issue.title))];

// relationKinds are the ways an issue relates to another, as the issue names each: the word and the icon of its row in
// the Relations card, and what its activity says was done (added) and undone (removed) to relate them, given the other
// issue's identifier.
const relationKinds = {
  blocked_by: { word: "Blocked by", icon: "arrow-left", added: (o) => "marked it blocked by " + o, removed: (o) => "unmarked it blocked by " + o },
  blocks: { word: "Blocks", icon: "arrow-right", added: (o) => "marked it blocking " + o, removed: (o) => "unmarked it blocking " + o },
  duplicates: { word: "Duplicates", icon: "copy", added: (o) => "marked it a duplicate of " + o, removed: (o) => "unmarked it a duplicate of " + o },
  duplicated_by: { word: "Duplicated by", icon: "copy", added: (o) => "marked " + o + " a duplicate of it", removed: (o) => "unmarked " + o + " a duplicate of it" },
  related: { word: "Related to", icon: "link", added: (o) => "related it to " + o, removed: (o) => "unrelated it from " + o },
};
// artifactWords say what an event did to an artifact on an issue, by its title while it is on the issue.
const artifactName = (a) => (a && a.title ? "“" + a.title + "”" : "an artifact");
const artifactWords = {
  "issue.artifact_added": (a) => "added " + artifactName(a),
  "issue.artifact_opened": (a) => "opened " + artifactName(a) + " to everyone who can read this",
  "issue.artifact_closed": (a) => "closed " + artifactName(a) + " to those it isn't shared with",
  "issue.artifact_removed": (a) => "removed " + artifactName(a),
};
// relationChoices are the relations Add relation offers, in the words of the issue it relates.
const relationChoices = ["related", "blocks", "blocked_by", "duplicates", "duplicated_by"];

// relationsCard is the card of an issue's relations to the organization's other issues that the viewer reads: each a
// Card/Row of the other issue, linked to its page, which starts with its live status icon, over the relation's name.
// For a viewer with issues.write, Add relation opens relateDialog and each row's Remove takes its relation off; with
// none, the card says what a relation is. A reader sees no card while the issue has no relation.
export function relationsCard(page, relations) {
  const { org, can, fail, path, refresh } = page;
  const write = can("issues.write");
  if (!write && !relations.length) return null;
  const remove = (r) => api("DELETE", path + "/relations/" + r.kind + "/" + r.issue.number).then(() => refresh(), fail);
  const row = (r) => h("div", { class: "card-row" }, icon(relationKinds[r.kind].icon), h("div", { class: "card-row-text" },
    h("a", { class: "card-row-title", href: base + issuePath(org, r.issue).slice(1), "data-nav": "" }, issueIcon(org.slug, r.issue),
      h("span", {}, r.issue.identifier, " ", subjectLine(r.issue.title))),
    h("span", { class: "card-row-meta" }, relationKinds[r.kind].word)),
  write ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => remove(r) }, "Remove") : null);
  return h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Relations"),
    h("span", { class: "card-meta" }, relations.length === 1 ? "1 issue" : relations.length + " issues"),
    write ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => relateDialog(page) }, icon("plus"), "Add relation") : null),
    relations.length ? relations.map(row)
      : h("p", { class: "card-body card-note" }, "No relation yet. A relation links another issue: one this one blocks, one that blocks it, one it duplicates, or one about the same thing."));
}

// relateDialog relates the issue to another of the organization's issues, in a dialog: how it relates, then the other
// issue by its key and number. Duplicates makes it a duplicate of the other.
function relateDialog({ issue, path, refresh }) {
  const kind = h("select", { name: "kind" }, relationChoices.map((k) => h("option", { value: k }, relationKinds[k].word)));
  const other = input({ name: "other", required: true, autocomplete: "off" });
  openDialog({ title: "Relate " + issue.identifier, action: "Relate",
    body: [field("Relation", selectBox(kind), "How " + issue.identifier + " relates to the other issue."),
      field("Issue", other, "Its key and number, such as " + exampleOf(issue) + ". Two issues have one relation at most.")],
    submit: () => api("PUT", path + "/relations/" + kind.value + "/" + otherNumber(other.value, exampleOf(issue))).then(() => refresh()) });
  other.focus();
}

// branchesCard is an issue's Fixed by card: the branches linked to it, each as a Branch row, its name, linked to its
// page, which opens the archived branch's once it is archived, over its repository, its verb and what made the link,
// and its status, or that it is archived; with none, how a member links one.
// Copy branch name follows each name.
export function branchesCard(org, issue, branches) {
  const row = (b) => h("li", { class: "branch-row" }, icon("git-branch"), h("div", { class: "row-text" },
    h("span", { class: "row-name" }, h("a", { class: "row-title", href: branchHref(org, b.repository.slug, b.name), "data-nav": "" }, b.name), copyBranchName(b.name)),
    h("span", { class: "row-meta", title: "Linked " + whenExactly(b.linkedAt) }, b.repository.slug + " · " + linkVerbs[b.verb] + " · linked " + linkOrigins[b.linkOrigin])),
  b.deleted ? h("span", { class: "tag" }, "Archived") : b.status ? branchBadge(b.status) : null);
  const key = issue.identifier;
  return h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Fixed by"),
    h("span", { class: "card-meta" }, branches.length === 1 ? "1 branch" : branches.length + " branches")),
  branches.length ? h("ul", { class: "list" }, branches.map(row))
    : h("p", { class: "card-body card-note" }, "No branch works on it yet" + (visiting(org) ? "." : ": push one whose name holds " + key.toLowerCase() +
      ", write “Part of " + key + "” in a branch’s description, or link one from its page.")));
}

// issueRoles are the roles someone may hold on one issue alone, each with its word.
const issueRoles = { reader: "Reader", editor: "Editor" };

// sharedCard is an issue's Shared with card: who holds a role on it alone (grants), each with that role. For a viewer
// with issues.manage, Share opens shareDialog and each row's x takes the role back; with none, the card says who reads
// it already. Anyone else sees no card while it is shared with nobody.
export function sharedCard(page, grants) {
  const { can, issue, path, fail, refresh } = page;
  const manage = can("issues.manage");
  if (!manage && !grants.length) return null;
  const unshare = (g) => api("DELETE", path + "/access/" + g.principalID).then(() => refresh(), fail);
  const row = (g) => {
    const named = principalParts(g, { agent: g.kind === "agent", size: 24 }, "row-title");
    return h("div", { class: "card-row" }, named.avatar, h("div", { class: "row-text" }, named.name), h("span", { class: "row-aside" }, issueRoles[g.role]),
      manage ? h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Stop sharing with " + g.displayName, title: "Stop sharing",
        onclick: () => unshare(g) }, icon("x")) : null);
  };
  return h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Shared with"),
    manage ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => shareDialog(page) }, icon("users"), "Share") : null),
  grants.length ? grants.map(row) : h("p", { class: "card-body card-note" }, "Nobody by name. Whoever may read the issues of " + (issue.repository?.slug || "its repository") + " reads it."));
}

// shareDialog gives a member or an agent of the organization a role on the issue alone, in place of any they held on it.
function shareDialog({ issue, choices, path, refresh }) {
  const people = [...choices.members.map((m) => ({ id: m.userID, name: m.displayName })),
    ...choices.agents.filter((a) => !a.retiredAt).map((a) => ({ id: a.id, name: a.name + " (agent)" }))].sort((a, b) => a.name.localeCompare(b.name));
  const who = h("select", { name: "principalID", required: true }, h("option", { value: "" }, "Choose someone"), people.map((p) => h("option", { value: p.id }, p.name)));
  const role = h("select", { name: "role" }, Object.entries(issueRoles).map(([r, word]) => h("option", { value: r }, word)));
  openDialog({ title: "Share " + issue.identifier, action: "Share",
    body: [field("Share with", selectBox(who), "They get " + issue.identifier + " alone: nothing of the repository, or of its other issues."),
      field("As", selectBox(role), "A Reader only reads it. An Editor changes it and comments on it.")],
    submit: () => api("POST", path + "/access", { principalID: who.value, role: role.value }).then(() => refresh()) });
}

// issueActivity is an issue's activity, newest first: each event a line of who did what, through which app if one
// acted as them, and when.
export const issueActivity = (issue, events) => h("section", { class: "issue-activity" },
  h("div", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Activity"))),
  h("ol", { class: "issue-events" }, [...events].reverse().map((e) => h("li", { class: "event-row" },
    h("span", {}, e.actor ? principal(e.actor) : "Someone since gone", (e.app ? " via " + e.app.name : "") + " ", eventWords(issue, e)),
    h("time", { datetime: e.at, title: whenExactly(e.at) }, capitalized(ago(e.at)))))));

// eventWords says what an event did to issue, a change each field it changed, joined by dots: a new subject line
// shows as it renders. A move that the branches made also names the branch behind it, and an epic's the issue.
export function eventWords(issue, e) {
  if (e.kind === "issue.created") return "opened " + issue.identifier;
  if (e.kind === "issue.imported") return "imported " + issue.identifier;
  if (e.kind === "issue.task_started") return "started task #" + e.task.number + (e.task.branch ? " on " + e.task.branch : "");
  if (e.kind === "issue.branch_linked" || e.kind === "issue.branch_unlinked") return linkEventWords(e);
  if (e.kind === "issue.relation_added" || e.kind === "issue.relation_removed") {
    const r = e.relation;
    if (!r) return "changed its relations";
    const other = r.identifier + (r.deleted ? ", since deleted," : "");
    return e.kind === "issue.relation_added" ? relationKinds[r.kind].added(other) : relationKinds[r.kind].removed(other);
  }
  if (artifactWords[e.kind]) return artifactWords[e.kind](e.artifact);
  if (e.kind !== "issue.changed") return e.kind;
  const word = (names, v) => (names[v] ? names[v].word : v);
  const changeWords = e.changes.map((c) => {
    switch (c.field) {
      case "title": return ["renamed it to “", subjectLine(c.to, "small"), "”"];
      case "description": return "edited its description";
      case "status": return "moved it to " + word(issueStatuses, c.to);
      case "priority": return "set its priority to " + word(issuePriorities, c.to);
      case "estimate": return c.to === "none" ? "took off its estimate" : "estimated it " + word(issueEstimates, c.to);
      case "assignee": return c.to ? "assigned " + c.to : "unassigned " + (c.from || "it");
      case "repository": return !c.to ? (c.from ? "moved it out of " + c.from : "moved it to another repository") : c.from ? "moved it from " + c.from + " to " + c.to : "moved it to " + c.to;
      case "epic": return !c.to ? "took it out of epic " + c.from : c.from ? "moved it from epic " + c.from + " to " + c.to : "put it in epic " + c.to;
      case "labels": return c.to ? "labeled it " + c.to : "took off its labels";
    }
    return "changed its " + c.field;
  }).flatMap((words, n) => (n ? [" · ", words] : [words]));
  return e.cause ? [...changeWords, ", because " + causeWords(e.cause)] : changeWords;
}

// assignToAgent is Assign to an agent, which opens a Menu of the organization's agents and assigns the issue to the
// one picked, which takes it as a task, showing it saving (showSaving) meanwhile. It is null for a viewer who may not
// assign it, for an epic, on which no agent works, and where no agent works on what it is about.
export function assignToAgent({ issue, can, choices, save }) {
  if (issue.kind === "epic" || !can("issues.write") || !can("agents.assign") || !choices.agents.some((a) => worksIn(a, issue.repository?.id))) return null;
  const button = h("button", { class: "btn", type: "button", "aria-haspopup": "menu" }, icon("sparkles"), "Assign to an agent");
  button.addEventListener("click", () => saving(button) || popover(button, "start", (close) => choices.agents.filter((a) => worksIn(a, issue.repository?.id)).map((a) =>
    item(a.name, a.id === issue.assignee?.id, () => { close(); showSaving(button, [icon("sparkles"), "Assigning to " + a.name], save({ assigneeID: a.id })); }, avatar(a.name, true)))));
  return button;
}
