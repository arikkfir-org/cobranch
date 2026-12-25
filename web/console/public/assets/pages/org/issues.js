import { taskPage, worksIn } from "../../lib/agent.js";
import { api } from "../../lib/api.js";
import { branchBadge } from "../../lib/branches.js";
import { issueSubject } from "../../lib/chat.js";
import { copyBranchName, designStyle, mdxStyle } from "../../lib/code.js";
import { markCode } from "../../lib/codemarks.js";
import { ask, openDialog } from "../../lib/dialog.js";
import { h } from "../../lib/dom.js";
import { ago, capitalized, since, when, whenExactly } from "../../lib/format.js";
import { banner, failure, field, input, selectBox, textarea } from "../../lib/forms.js";
import { avatar, icon } from "../../lib/icons.js";
import { blockedMark, branchHref, causeWords, issueChoices, issueList, issuePath, issuesPath, issueStatuses, issueStatusTag, item, labelTag, labelTones, linkEventWords, linkOrigins, linkVerbs, listTabLinks, openFilter, sidebarIssueOrder, sidebarIssuePaths } from "../../lib/issues.js";
import { pageHeading, recrumb } from "../../lib/layout.js";
import { drawAgain, followLists, readTagged } from "../../lib/live.js";
import { renderedFrame, writtenFrame } from "../../lib/markdown.js";
import { renderDescription, sentence } from "../../lib/mdx.js";
import { mentionMenu } from "../../lib/mentionmenu.js";
import { checkButton, closeMenu, popover, saving, showSaving } from "../../lib/menu.js";
import { visiting } from "../../lib/organization.js";
import { principal } from "../../lib/principal.js";
import { go } from "../../lib/router.js";
import { remember } from "../../lib/sidebar.js";
import { base, me } from "../../lib/state.js";
import { issueIcon } from "../../lib/statusicons.js";
import { plainSubject, subjectLine } from "../../lib/subjectline.js";

// subjectHelp says, under a subject line's field, which of its Markdown renders.
const subjectHelp = "One line. Code, bold, italic and strikethrough render.";

// descriptionHelp says, under a description's field, what it is written in.
const descriptionHelp = "Markdown, or MDX when it uses Cobranch's components: Aside, Badge, Card, CardGrid, Steps, Tabs and TabItem, Flow and Sequence.";

// nav puts Issues in the sidebar, counting the open ones. Under it are five issues at most, from those the viewer
// opened last and the newest open ones, in the order of sidebarIssueOrder. It follows them all, and the count.
const sidebarCountPath = (org) => issuesPath(org, { filter: openFilter, groups: true });
export const nav = { label: "Issues", order: 10, icon: "circle-dot", itemOrder: sidebarIssueOrder,
  items: async ({ org, visited }) => {
    const paths = [sidebarCountPath(org), ...sidebarIssuePaths(org, visited)];
    const [counted, ...lists] = await Promise.all(paths.map((path) => readTagged(path)));
    const listed = new Map(lists.flatMap((l) => l.data.issues).map((i) => [i.number, issueItem(org, i)]));
    return { count: counted.data.count, items: [...listed.values()], sought: visited, follow: paths.map((path, n) => [path, [counted, ...lists][n].tag]) };
  } };
// allowed opens the list and the labels to a viewer with issues.read at the organization, and an issue's page to anyone
// else too: a visitor reads the issues of the repositories it makes public, one by one, and the API answers no other.
export const allowed = (can, sub) => can("issues.read") || (!!sub && sub !== "new" && sub !== "labels");
// crumbs names the list, its labels, its form or an issue; a visitor's issue alone, until its page names its repository's
// issues before it (visitorCrumbs), since a visitor has no list of the organization's.
export const crumbs = ({ org, sub }) => sub === "labels" ? [{ label: "Labels" }] : visiting(org) ? [{ label: sub }] : [{ label: "Issues", href: base + org.slug + "/issues" },
  ...(sub === "new" ? [{ label: "New" }] : sub ? [{ label: sub }] : [])];
// visitorCrumbs is an issue's breadcrumbs as a visitor reads it: under its repository's issues, where they found it.
const visitorCrumbs = (org, issue) => recrumb([{ label: org.name, href: base + org.slug },
  ...(issue.repository ? [{ label: issue.repository.slug, href: base + org.slug + "/" + issue.repository.slug },
    { label: "Issues", href: base + org.slug + "/" + issue.repository.slug + "/issues" }] : []), { label: issue.identifier }]);
// visitorsSeeSubject says that a visitor reads an issue's comments on its page; subject is that conversation.
export const visitorsSeeSubject = true;
export const subject = ({ org, can, sub }) => {
  const number = sub && /^(?:[A-Za-z][A-Za-z0-9]*-)?(\d+)$/.exec(sub);
  return number ? issueSubject(org, Number(number[1]), sub, can) : null;
};

// heading is the list's Page header, with New issue for a viewer with issues.write and the tabs Open, Closed and
// All; New issue's and Labels'; and none on an issue's page, which heads itself.
export const heading = ({ org, can, sub }) => {
  if (sub === "new") return pageHeading({ title: "New issue", description: "Say what should change and why. Assign it to an agent to have it start." });
  if (sub === "labels") return pageHeading({ title: "Labels", description: org.name + "'s labels, shared by every repository's issues. A label an issue names that doesn't exist yet is created here.", actions: [] });
  if (sub) return null;
  const params = new URLSearchParams(location.search);
  return pageHeading({ title: "Issues", description: "What " + org.name + " has decided to do, across its repositories. Assign an issue to an agent and it opens a branch and a task.",
    actions: can("issues.write") ? [newIssueButton(org)] : [],
    tabs: listTabLinks("/" + org.slug + "/issues", params) });
};
export default ({ org, main, can, sub, head }) => showIssues(org, main, can, sub, head);

const newIssueButton = (org) => h("a", { class: "btn btn-primary", href: base + org.slug + "/issues/new", "data-nav": "" }, icon("plus"), "New issue");

// The priorities, most urgent first.
const issuePriorities = {
  urgent: { word: "Urgent", icon: "triangle-alert" },
  high: { word: "High", icon: "signal-high" },
  medium: { word: "Medium", icon: "signal-medium" },
  low: { word: "Low", icon: "signal-low" },
  none: { word: "No priority", icon: "minus" },
};
// The estimates, smallest first: a size, not a number.
const issueEstimates = {
  none: { word: "No estimate" }, xs: { word: "XS" }, s: { word: "S" }, m: { word: "M" }, l: { word: "L" }, xl: { word: "XL" },
};
// issueItem is an issue as the sidebar's Issues lists it: its status's icon, its identifier and subject line, with its
// status and the time it last changed, by which the sidebar orders it.
const issueItem = (org, i) => ({ key: String(i.number), label: i.identifier + " " + i.title, subject: true, href: base + issuePath(org, i).slice(1),
  statusIcon: issueStatuses[i.status], status: i.status, updatedAt: i.updatedAt });
// branchName is the name to give a branch that works on an issue: its identifier and the words of its subject line in
// lowercase, cut at a word within 60 characters, as Linear's "Copy git branch name" does.
function branchName(i) {
  const words = plainSubject(i.title).toLowerCase().normalize("NFKD").replace(/[̀-ͯ'’]/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
  const name = (i.identifier.toLowerCase() + "-" + words).replace(/-$/, "");
  return name.length <= 60 ? name : name.slice(0, 61).replace(/-[^-]*$/, "");
}
// A label's colour, by the names the label dialog offers.
const labelColors = { gray: "Gray", blue: "Blue", green: "Green", yellow: "Yellow", red: "Red" };

// showIssues is the Issues page's: the list, the form that creates one, the labels, or an issue's page, by what
// follows issues/.
function showIssues(org, main, can, sub, head) {
  if (sub === "new" && can("issues.write")) return showNewIssue(org, main, can);
  if (sub === "labels") return showLabels(org, main, can, head);
  if (sub && sub !== "new") return showIssue(org, main, can, sub);
  return showIssueList(org, main, can, head);
}

// showIssueList is the organization's issues (issueList), counted in the heading's tabs.
async function showIssueList(org, main, can, head) {
  main.replaceChildren(...await issueList({ org, can, tabs: head }));
}


// showNewIssue is the form that creates an issue: the repository it is about, its title and description, whom it is
// assigned to and its labels, by name, those the organization lacks made first for a viewer with issues.manage.
async function showNewIssue(org, main, can) {
  const { members, agents, repositories, labels } = await issueChoices(org);
  const error = failure();
  // A repository's Issues tab asks for one about it.
  const about = new URLSearchParams(location.search).get("repository");
  const repository = h("select", { name: "repositoryID" }, h("option", { value: "" }, "No repository"),
    repositories.map((r) => h("option", { value: r.id, selected: r.id === about }, r.slug)));
  const title = input({ name: "title", required: true, maxlength: 200, placeholder: "Show pushes before the worker finishes" });
  const description = textarea({ name: "description", rows: 4, maxlength: 65536 });
  const assign = can("agents.assign");
  // offer lists who may take the issue: its members, and the agents that work in the repository it is about, drawn
  // again when that changes, keeping the choice while it is still offered.
  const assignee = h("select", { name: "assigneeID" });
  const offer = () => {
    const chosen = assignee.value;
    assignee.replaceChildren(h("option", { value: "" }, "Nobody yet"),
      ...members.map((m) => h("option", { value: m.userID }, m.displayName + (m.userID === me.id ? " (you)" : ""))),
      ...(assign ? agents.filter((a) => worksIn(a, repository.value || undefined)).map((a) => h("option", { value: a.id }, a.name + (a.repositorySlug ? " · " + a.repositorySlug + "'s agent" : " · agent"))) : []));
    assignee.value = [...assignee.options].some((o) => o.value === chosen) ? chosen : "";
  };
  offer();
  repository.addEventListener("change", offer);
  const labelsInput = input({ name: "labels", placeholder: labels.slice(0, 2).map((l) => l.name).join(", ") || "bug, docs", autocomplete: "off" });
  const create = h("button", { class: "btn btn-primary", type: "submit" }, "Create issue");
  main.replaceChildren(error.el, h("form", { class: "card new-issue", onsubmit: async (e) => {
    e.preventDefault();
    create.disabled = true;
    try {
      const labelIDs = await labelsNamed(org, labels, labelsInput.value, can("issues.manage"));
      const i = await api("POST", "/orgs/" + org.slug + "/issues", { title: title.value, description: description.value,
        assigneeID: assignee.value || undefined, repositoryID: repository.value || undefined, labelIDs });
      go(issuePath(org, i));
    } catch (err) {
      error.fail(err);
      create.disabled = false;
    }
  } },
  h("div", { class: "card-body" },
    field("Repository", selectBox(repository), "Optional. With a repository, its branch opens there; without one, the issue is the organization's."),
    field("Subject line", title, subjectHelp),
    descriptionField(org, description, "new", descriptionHelp + " Evidence and \"Done when\" help an agent act on it."),
    field("Assignee", selectBox(assignee), assign ? "Nobody yet, a member, or an agent, which starts on it." : "Nobody yet, or a member."),
    field("Labels", labelsInput, can("issues.manage") ? "Comma-separated; new ones are created." : "Comma-separated, of the organization's labels.")),
  h("footer", { class: "card-footer" }, h("a", { class: "btn", href: base + org.slug + "/issues", "data-nav": "" }, "Cancel"), create)));
  title.focus();
}

// labelsNamed answers the IDs of the labels a comma-separated text names, by name in any case, making those the
// organization lacks for a viewer who may (manage), and refusing them otherwise.
async function labelsNamed(org, labels, text, manage) {
  const names = [...new Set(text.split(",").map((n) => n.trim()).filter(Boolean))];
  const ids = [];
  for (const name of names) {
    const knownLabel = labels.find((l) => l.name.toLowerCase() === name.toLowerCase());
    if (knownLabel) { ids.push(knownLabel.id); continue; }
    if (!manage) throw new Error("There is no label " + name + ", and making one takes issues.manage.");
    const newLabel = await api("POST", "/orgs/" + org.slug + "/labels", { name, color: "gray", description: "" });
    labels.push(newLabel);
    ids.push(newLabel.id);
  }
  return ids;
}

// showIssue is an issue's page: its key, status and title over its rendered description, its relations to other
// issues, the branches linked to it and its activity, oldest first, without its comments, which the conversation pane
// holds; beside them, its properties, each changed from its menu for a viewer with issues.write, from the version the
// page shows, and Assign to an agent. It opens the issue by the number its identifier ends in, so a link made before
// the organization changed its key still opens it. It follows the issue, its activity, its relations and its branches,
// and draws itself again once one changes, or once the issue is deleted. A visitor finds it under its repository's
// issues in the breadcrumbs.
async function showIssue(org, main, can, identifier, notice) {
  const number = /^(?:[A-Za-z][A-Za-z0-9]*-)?(\d+)$/.exec(identifier);
  if (!number) return go("/" + org.slug + "/issues", true);
  const path = "/orgs/" + org.slug + "/issues/" + number[1];
  let answer;
  try {
    answer = await readTagged(path);
  } catch (err) {
    if (err.status !== 404) throw err;
    return main.replaceChildren(h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("circle-dot")),
      h("h2", { class: "empty-title" }, "No such issue"), h("p", { class: "empty-description" }, "There is no " + (visiting(org) ? "public issue " : "issue ") + identifier + " in " + org.name + "."),
      visiting(org) ? h("a", { class: "btn", href: base + org.slug, "data-nav": "" }, "Back to its repositories")
        : h("a", { class: "btn", href: base + org.slug + "/issues", "data-nav": "" }, "Back to the issues"))));
  }
  const issue = answer.data;
  if (issue.identifier !== identifier) return go(issuePath(org, issue), true);
  const write = can("issues.write");
  if (visiting(org)) visitorCrumbs(org, issue);
  else remember(org, "issues", issueItem(org, issue));
  const [activity, related, linkedBranches, choices] = await Promise.all([readTagged(path + "/activity"), readTagged(path + "/relations"),
    readTagged(path + "/branches"), issueChoices(org)]);
  const [events, relations, branches] = [activity.data.events, related.data.relations, linkedBranches.data.branches];
  const error = failure();
  const refresh = (message) => showIssue(org, main, can, issue.identifier, message);
  const tag = '"' + issue.version + '"';
  // save changes the fields patch names from the version shown, and shows the issue as it then is: when someone
  // changed it meanwhile, as they left it, saying so.
  const save = (patch) => api("PATCH", path, patch, { "Content-Type": "application/merge-patch+json", "If-Match": tag })
    .then(() => refresh()).catch((err) => (err.status === 412 ? refresh("Someone changed it meanwhile: here it is as they left it. Make your change again.") : error.fail(err)));
  const page = { org, issue, can, choices, save, fail: error.fail, path, tag, refresh };
  main.replaceChildren(notice ? banner("warning", null, notice) : "", error.el, h("div", { class: "issue-columns" },
    h("div", { class: "issue-main" }, issueHeader(page), descriptionView(org, issue, write ? "No description yet. Edit adds one." : "No description."),
    relationsCard(page, relations), branchesCard(org, issue, branches), issueActivity(issue, events)),
    h("aside", { class: "issue-side" }, h("section", { class: "card" }, h("div", { class: "facts" }, issueFacts(page))),
      write && can("agents.assign") && choices.agents.some((a) => worksIn(a, issue.repository?.id)) ? assignToAgent(page) : null)));
  const still = () => error.el.isConnected;
  followLists([[path, answer.tag], [path + "/activity", activity.tag], [path + "/relations", related.tag], [path + "/branches", linkedBranches.tag]], still,
    () => drawAgain(() => showIssue(org, main, can, issue.identifier), still), { gone: true });
}

// descriptionView is an issue's description as its page shows it: MDX rendered in the browser, Markdown as the API
// rendered it, or what nothing says when it has none.
const descriptionView = (org, issue, nothing) => issue.descriptionFormat === "mdx" ? mdxDescription(org, issue)
  : issue.descriptionHTML ? writtenFrame(issue.descriptionHTML) : h("p", { class: "page-header-description" }, nothing);

// descriptionField is the Description field of an issue's editor: its label beside Write and Preview, then the text
// box, or under Preview the draft as the issue's page will show it once saved, then help. The issue is identifier,
// "new" for one not yet filed. Each Preview asks the API to render the draft, and shows the latest answer only.
function descriptionField(org, description, identifier, help) {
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

// issueHeader is the top of an issue's page: its key line, its key, status and Blocked mark, then, for a viewer with issues.write,
// Edit, which edits its title and description, and, for a member, More: its branch name and its link to copy, and
// Delete for issues.manage; then its title.
export function issueHeader({ org, issue, can, save, fail, path, tag }) {
  const name = branchName(issue);
  const copy = (word, glyph, text) => h("button", { class: "menu-item", type: "button", role: "menuitem", title: text,
    onclick: () => { closeMenu(); navigator.clipboard.writeText(text).catch(fail); } }, icon(glyph), h("span", {}, word));
  const more = visiting(org) ? null : h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "More", title: "More" }, icon("ellipsis"));
  more?.addEventListener("click", () => popover(more, "end", (close) => [copy("Copy branch name", "git-branch", name),
    copy("Copy link", "link", location.origin + base + issuePath(org, issue).slice(1)),
    can("issues.manage") ? [h("hr", { class: "menu-divider" }), h("button", { class: "menu-item menu-item-danger", type: "button", role: "menuitem", onclick: () => {
      close();
      ask("Delete " + issue.identifier + "?", "It goes with its activity and comments. An issue that won't be done is Canceled instead.", "Delete",
        () => api("DELETE", path, undefined, { "If-Match": tag }).then(() => go("/" + org.slug + "/issues")));
    } }, icon("x"), h("span", {}, "Delete issue"))] : null], "issue-more-menu"));
  const edit = () => {
    const title = input({ name: "title", required: true, maxlength: 200, value: issue.title });
    const description = textarea({ name: "description", rows: 10, maxlength: 65536 });
    description.value = issue.description;
    openDialog({ title: "Edit " + issue.identifier, action: "Save", body: [field("Subject line", title, subjectHelp), descriptionField(org, description, issue.identifier, descriptionHelp)],
      submit: () => save({ title: title.value, description: description.value }) });
  };
  return h("header", { class: "issue-header" },
    h("div", { class: "issue-key" }, h("code", { class: "row-mono" }, issue.identifier), issueStatusTag(issue.status), issue.blocked ? blockedMark() : null,
      h("span", { class: "issue-spacer" }),
      can("issues.write") ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: edit }, icon("pencil"), "Edit") : null, more),
    h("h1", { class: "page-header-title" }, subjectLine(issue.title, "large")));
}

// relationKinds are the ways an issue relates to another, as the issue names each: the word and the icon of its row in
// the Relations card, and what its activity says was done (added) and undone (removed) to relate them, given the other
// issue's identifier.
const relationKinds = {
  blocked_by: { word: "Blocked by", icon: "octagon-alert", added: (o) => "marked it blocked by " + o, removed: (o) => "unmarked it blocked by " + o },
  blocks: { word: "Blocks", icon: "arrow-right", added: (o) => "marked it blocking " + o, removed: (o) => "unmarked it blocking " + o },
  duplicates: { word: "Duplicates", icon: "copy", added: (o) => "marked it a duplicate of " + o, removed: (o) => "unmarked it a duplicate of " + o },
  duplicated_by: { word: "Duplicated by", icon: "copy", added: (o) => "marked " + o + " a duplicate of it", removed: (o) => "unmarked " + o + " a duplicate of it" },
  related: { word: "Related to", icon: "link", added: (o) => "related it to " + o, removed: (o) => "unrelated it from " + o },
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

// otherNumber is the number of the issue that value names by its key and number, such as ACME-12, or by its number
// alone; example is such a key and number, which the refusal of anything else shows.
function otherNumber(value, example) {
  const number = /^(?:[A-Za-z][A-Za-z0-9]*-)?(\d+)$/.exec(value.trim());
  if (!number) throw new Error("Name the other issue by its key and number, such as " + example + ".");
  return number[1];
}
// exampleOf is an issue's key with another number, which the relation dialogs give as an example.
const exampleOf = (issue) => issue.identifier.replace(/\d+$/, String(issue.number > 1 ? issue.number - 1 : issue.number + 1));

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

// duplicateDialog makes the issue a duplicate of another of the organization's issues, which it asks for by its key
// and number: the Status menu's Duplicate opens it, since an issue is a Duplicate only of another.
function duplicateDialog({ issue, path, refresh }) {
  const other = input({ name: "other", required: true, autocomplete: "off" });
  openDialog({ title: "Mark " + issue.identifier + " a duplicate", action: "Mark duplicate",
    body: [field("Duplicate of", other, issue.identifier + " closes as Duplicate. Removing the relation later moves it to Backlog.")],
    submit: () => api("PUT", path + "/relations/duplicates/" + otherNumber(other.value, exampleOf(issue))).then(() => refresh()) });
  other.focus();
}

// branchesCard is an issue's Fixed by card: the branches linked to it, each as a Branch row, its name, linked to its
// page, which opens the archived branch's once it is archived, over its repository, its verb and what made the link,
// and its status, or that it is archived; with none, how a member links one.
// Copy branch name follows each name.
function branchesCard(org, issue, branches) {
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

// issueActivity is an issue's activity, newest first: each event a line of who did what, through which app if one
// acted as them, and when.
const issueActivity = (issue, events) => h("section", { class: "issue-activity" },
  h("div", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Activity"))),
  h("ol", { class: "issue-events" }, [...events].reverse().map((e) => h("li", { class: "event-row" },
    h("span", {}, e.actor ? principal(e.actor) : "Someone since gone", (e.app ? " via " + e.app.name : "") + " ", eventWords(issue, e)),
    h("time", { datetime: e.at, title: whenExactly(e.at) }, capitalized(ago(e.at)))))));

// eventWords says what an event did to issue, a change each field it changed, joined by dots: a new subject line
// shows as it renders. A move that the branches made also names the branch behind it.
export function eventWords(issue, e) {
  if (e.kind === "issue.created") return "opened " + issue.identifier;
  if (e.kind === "issue.task_started") return "started task #" + e.task.number + (e.task.branch ? " on " + e.task.branch : "");
  if (e.kind === "issue.branch_linked" || e.kind === "issue.branch_unlinked") return linkEventWords(e);
  if (e.kind === "issue.relation_added" || e.kind === "issue.relation_removed") {
    const r = e.relation;
    if (!r) return "changed its relations";
    const other = r.identifier + (r.deleted ? ", since deleted," : "");
    return e.kind === "issue.relation_added" ? relationKinds[r.kind].added(other) : relationKinds[r.kind].removed(other);
  }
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
      case "repository": return c.to ? "made it about " + c.to : "made it about no repository";
      case "labels": return c.to ? "labeled it " + c.to : "took off its labels";
    }
    return "changed its " + c.field;
  }).flatMap((words, n) => (n ? [" · ", words] : [words]));
  return e.cause ? [...changeWords, ", because " + causeWords(e.cause)] : changeWords;
}

// taskAtWork are the states of a task still at work on its issue, which the issue's Task row shows as a Quiet badge.
const taskAtWork = { queued: { word: "Queued", tone: "neutral" }, running: { word: "Running", tone: "ai" }, waiting: { word: "Waiting", tone: "neutral" } };

// issueFacts are an issue's properties as Fact rows: its status, priority, estimate, assignee, the task its agent
// works on it in, labels, repository, and when and by whom it was created and closed. For a viewer with issues.write
// each of the first is a Small Ghost button that opens a Menu of its choices, checked as the issue stands, and saves a
// pick at once, showing it saving (showSaving); its labels open a check menu (checkButton), which saves them all once
// it closes. The Status menu's Duplicate asks first which issue it duplicates (duplicateDialog).
function issueFacts(page) {
  const { org, issue, can, choices, save } = page;
  const write = can("issues.write");
  const fact = (label, ...value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label), h("div", { class: "fact-value" }, value));
  // menu is a fact's value as a ghost button opening the items build(choose) returns, or the value alone for a reader;
  // choose(word, patch) closes it and saves patch, the button showing word saving meanwhile.
  const menu = (label, value, build) => {
    if (!write) return fact(label, value);
    const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": label + ": change it" }, value, icon("chevron-down"));
    button.addEventListener("click", () => saving(button) || popover(button, "start", (close) => build((word, patch) => { close(); showSaving(button, word, save(patch)); })));
    return fact(label, button);
  };
  const { members, agents, repositories, labels } = choices;
  const labelIDs = issue.labels.map((l) => l.id);
  const offered = agents.filter((a) => (can("agents.assign") && worksIn(a, issue.repository?.id)) || a.id === issue.assignee?.id);
  return [
    menu("Status", issueStatuses[issue.status].word, (choose) => statusItems(page, choose)),
    menu("Priority", issuePriorities[issue.priority].word, (choose) => Object.entries(issuePriorities).map(([p, pr]) =>
      item(pr.word, p === issue.priority, () => choose(pr.word, { priority: p }), icon(pr.icon)))),
    menu("Estimate", issueEstimates[issue.estimate].word, (choose) => Object.entries(issueEstimates).map(([e, es]) =>
      item(es.word, e === issue.estimate, () => choose(es.word, { estimate: e })))),
    menu("Assignee", issue.assignee ? issue.assignee.displayName : "Nobody yet", (choose) => [item("Nobody", !issue.assignee, () => choose("Nobody yet", { assigneeID: null })),
      members.map((m) => item(m.displayName + (m.userID === me.id ? " (you)" : ""), m.userID === issue.assignee?.id, () => choose(m.displayName, { assigneeID: m.userID }), avatar(m.displayName))),
      offered.map((a) => item(a.name, a.id === issue.assignee?.id, () => choose(a.name, { assigneeID: a.id }), avatar(a.name, true)))]),
    issue.task && taskAtWork[issue.task.state] ? fact("Task", h("a", { class: "issue-task", href: taskPage(org, issue.task, issue.assignee.id), "data-nav": "" }, "#" + issue.task.number),
      h("span", { class: "badge-quiet tone-" + taskAtWork[issue.task.state].tone }, taskAtWork[issue.task.state].word)) : null,
    write && labels.length ? fact("Labels", checkButton({ choices: labels.map((l) => ({ id: l.id, name: l.name, title: l.description, lead: labelTag(l), checked: labelIDs.includes(l.id) })),
      save: (added, removed) => save({ labelIDs: [...labelIDs.filter((id) => !removed.some((l) => l.id === id)), ...added.map((l) => l.id)] }),
      empty: "None", "aria-label": "Labels: change them" }))
      : menu("Labels", issue.labels.length ? issue.labels.map((l) => l.name).join(", ") : "None", () =>
        [h("a", { class: "menu-item", href: base + org.slug + "/issues/labels", "data-nav": "", role: "menuitem" }, h("span", {}, "No labels yet: make one"))]),
    menu("Repository", issue.repository ? issue.repository.slug : "No repository", (choose) => [
      item("No repository", !issue.repository, () => choose("No repository", { repositoryID: null })),
      repositories.map((r) => item(r.slug, r.id === issue.repository?.id, () => choose(r.slug, { repositoryID: r.id }), icon("folder-git-2")))]),
    fact("Created", [h("span", { title: whenExactly(issue.createdAt) }, createdLabel(issue.createdAt)), " by ", issue.createdBy ? principal(issue.createdBy, { org }) : "someone since gone"]),
    issue.closedAt ? fact("Closed", h("span", { title: whenExactly(issue.closedAt) }, when(issue.closedAt))) : null,
  ];
}

// statusItems are the Status menu's items, one for each status: choose(word, patch) saves the one picked, but
// Duplicate opens duplicateDialog, since an issue is a Duplicate only of another.
export const statusItems = (page, choose) => Object.entries(issueStatuses).map(([s, st]) =>
  item(st.word, s === page.issue.status, s !== "duplicate" ? () => choose(st.word, { status: s })
    : () => { closeMenu(); if (page.issue.status !== "duplicate") duplicateDialog(page); }, icon(st.icon)));

// createdLabel is when an issue was opened, as its properties say it: how long ago on its first day, its date after.
const createdLabel = (at) => Date.now() - new Date(at).getTime() < 24 * 60 * 60 * 1000 ? capitalized(since(at)) : when(at);

// assignToAgent is Assign to an agent, which opens a Menu of the organization's agents and assigns the issue to the
// one picked, which takes it as a task, showing it saving (showSaving) meanwhile.
function assignToAgent({ issue, choices, save }) {
  const button = h("button", { class: "btn", type: "button", "aria-haspopup": "menu" }, icon("sparkles"), "Assign to an agent");
  button.addEventListener("click", () => saving(button) || popover(button, "start", (close) => choices.agents.filter((a) => worksIn(a, issue.repository?.id)).map((a) =>
    item(a.name, a.id === issue.assignee?.id, () => { close(); showSaving(button, [icon("sparkles"), "Assigning to " + a.name], save({ assigneeID: a.id })); }, avatar(a.name, true)))));
  return button;
}

// showLabels lists the organization's labels by name, each with what it is for and how many issues carry it, which
// opens them; for a viewer with issues.manage, New label and each row's Edit and Delete, from the version shown, in
// dialogs.
async function showLabels(org, main, can, head) {
  const path = "/orgs/" + org.slug + "/labels";
  const labels = (await api("GET", path)).labels;
  const manage = can("issues.manage");
  const error = failure();
  const refresh = () => showLabels(org, main, can, head);
  const remove = (l) => ask("Delete " + l.name + "?", l.issues ? "It comes off " + (l.issues === 1 ? "its issue." : "its " + l.issues + " issues.") : "No issue carries it.", "Delete",
    () => api("DELETE", path + "/" + l.id, undefined, { "If-Match": '"' + l.version + '"' }).then(refresh));
  const actions = head?.querySelector(".page-header-actions");
  if (actions) actions.replaceChildren(manage ? h("button", { class: "btn btn-primary", type: "button", onclick: () => labelDialog(path, null, refresh) }, icon("plus"), "New label") : "");
  const row = (l) => h("tr", {}, h("td", {}, labelTag(l)), h("td", { class: "cell-muted" }, l.description),
    h("td", { class: "cell-number" }, h("a", { href: base + org.slug + "/issues?state=all&label=" + l.id, "data-nav": "", title: l.issues === 1 ? "1 issue" : l.issues + " issues" }, String(l.issues))),
    manage ? h("td", { class: "cell-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => labelDialog(path, l, refresh) }, "Edit"),
      h("button", { class: "btn btn-ghost btn-sm tone-danger", type: "button", onclick: () => remove(l) }, "Delete")) : null);
  main.replaceChildren(error.el, labels.length
    ? h("table", { class: "table labels-table" }, h("thead", {}, h("tr", {}, h("th", {}, "Label"), h("th", {}, "Description"), h("th", {}, "Issues"), manage ? h("th", {}, "") : null)),
      h("tbody", {}, labels.map(row)))
    : h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("circle-dot")), h("h2", { class: "empty-title" }, "No labels yet"),
      h("p", { class: "empty-description" }, manage ? "A label tags issues to find them by. Make the first." : "Nobody has made a label yet."),
      manage ? h("button", { class: "btn btn-primary", type: "button", onclick: () => labelDialog(path, null, refresh) }, icon("plus"), "New label") : null)));
}

// labelDialog makes a label, or changes l from the version shown, in a dialog: its name, in lower case, its colour
// picked from Swatches that show the name as each colour's Tag, and its description; then refresh.
function labelDialog(path, l, refresh) {
  const name = input({ name: "name", required: true, maxlength: 50, value: l ? l.name : "", autocomplete: "off" });
  const description = input({ name: "description", maxlength: 200, value: l ? l.description : "" });
  const tags = [];
  const swatches = h("div", { class: "swatches" }, Object.keys(labelTones).map((c) => {
    const tag = h("span", { class: "tag tone-" + labelTones[c] }, icon("check"), h("span", {}, name.value || "label"));
    tags.push(tag);
    const chosen = c === (l ? l.color : "blue");
    return h("label", { class: "swatch" + (chosen ? " is-chosen" : ""), title: labelColors[c] }, h("input", { type: "radio", name: "color", value: c, checked: chosen, "aria-label": labelColors[c] }), tag);
  }));
  swatches.addEventListener("change", () => {
    for (const s of swatches.children) s.classList.toggle("is-chosen", s.firstChild.checked);
  });
  name.addEventListener("input", () => {
    const at = name.selectionStart;
    name.value = name.value.toLowerCase();
    name.setSelectionRange(at, at);
    for (const tag of tags) tag.lastChild.textContent = name.value || "label";
  });
  const body = () => ({ name: name.value, color: swatches.querySelector("input:checked").value, description: description.value });
  openDialog({ title: l ? "Edit label" : "New label", action: l ? "Save" : "Create label",
    body: [field("Name", name, "Lower case; shown as a tag on the issue."),
      h("div", { class: "field", role: "radiogroup", "aria-label": "Colour" }, h("span", { class: "field-label" }, "Colour"), swatches,
        h("span", { class: "field-help" }, "Blue reads as a topic, green as done, yellow as a warning, red as a bug.")),
      field("Description", description, "Optional; shown on the Labels page and as the tag's tooltip.")],
    submit: () => (l ? api("PATCH", path + "/" + l.id, body(), { "Content-Type": "application/merge-patch+json", "If-Match": '"' + l.version + '"' })
      : api("POST", path, body())).then(refresh) });
  name.focus();
}
