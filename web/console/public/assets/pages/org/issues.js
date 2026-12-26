import { worksIn } from "../../lib/agent.js";
import { api } from "../../lib/api.js";
import { issueSubject } from "../../lib/chat.js";
import { ask, openDialog } from "../../lib/dialog.js";
import { h } from "../../lib/dom.js";
import { epicHead } from "../../lib/epic.js";
import { banner, failure, field, input, selectBox, textarea } from "../../lib/forms.js";
import { icon } from "../../lib/icons.js";
import { assignToAgent, branchesCard, descriptionField, descriptionHelp, descriptionView, issueActivity, issueContext, issueFacts, issueHeader, noDescription,
  readIssue, relationsCard, subjectHelp } from "../../lib/issue.js";
import { filesCard } from "../../lib/issuefiles.js";
import { holdsIssues, issueCan, issueChoices, issuePath, issuesPath, issueStatuses, labelTag, labelTones, openFilter, sidebarIssueOrder, sidebarIssuePaths } from "../../lib/issues.js";
import { conditionOf, epicName, filterParams } from "../../lib/issueviews.js";
import { pageHeading, recrumb } from "../../lib/layout.js";
import { putChildren } from "../../lib/issuegroups.js";
import { drawAgain, followLists, readTagged } from "../../lib/live.js";
import { visiting } from "../../lib/organization.js";
import { go } from "../../lib/router.js";
import { remember } from "../../lib/sidebar.js";
import { base, me } from "../../lib/state.js";
import { issuesView, viewHref, viewIcons } from "../../lib/viewbar.js";

// nav puts Issues in the sidebar, counting the open ones. Under it are the views first: All issues, Board, My issues for a
// member, Epics, and the views the viewer pinned. Then come five issues at most, from those the viewer opened last and the
// newest open ones, in the order of sidebarIssueOrder. It follows the issues and the count; the views list has no ETag
// to follow, so the pages that pin, rename or delete a view read the section again.
const sidebarCountPath = (org) => issuesPath(org, { filter: openFilter, groups: true });
export const nav = { label: "Issues", order: 10, icon: "circle-dot", itemOrder: sidebarIssueOrder,
  items: async ({ org, visited }) => {
    const paths = [sidebarCountPath(org), ...sidebarIssuePaths(org, visited)];
    const views = visiting(org) ? Promise.resolve([]) : api("GET", "/orgs/" + org.slug + "/issue-views").then((d) => d.views).catch(() => []);
    const [counted, ...lists] = await Promise.all(paths.map((path) => readTagged(path)));
    const listed = new Map(lists.flatMap((l) => l.data.issues).map((i) => [i.number, issueItem(org, i)]));
    return { count: counted.data.count, items: [...listed.values()], leading: viewItems(org, await views), sought: visited,
      follow: paths.map((path, n) => [path, [counted, ...lists][n].tag]) };
  } };
// viewItems are the views the sidebar shows under Issues: All issues, Board, My issues and Epics, built in, then the views the viewer
// pinned, by name. Each is current only on its own address, not on an issue's page under it.
function viewItems(org, views) {
  const shown = views.filter((v) => (v.builtIn && viewIcons[v.id] && (v.id !== "mine" || me)) || (!v.builtIn && v.pinned));
  const builtIn = Object.keys(viewIcons);
  const ordered = [...shown.filter((v) => v.builtIn).sort((a, b) => builtIn.indexOf(a.id) - builtIn.indexOf(b.id)),
    ...shown.filter((v) => !v.builtIn).sort((a, b) => a.name.localeCompare(b.name))];
  return ordered.map((v) => ({ key: "view-" + v.id, label: v.builtIn && v.id === "all" ? "All issues" : v.builtIn && v.id === "mine" ? "My issues" : v.name,
    href: base + viewHref(org, {}, v.id).slice(1), icon: v.builtIn ? viewIcons[v.id] : "pin", exact: true }));
}
// allowed opens the list and the labels to a member with issues.read at the organization or on any of its repositories,
// and an issue's page to anyone else too: a visitor reads the issues of the repositories it makes public, one by one, and the API answers no other.
export const allowed = (can, sub, org) => (!visiting(org) && holdsIssues(org, "issues.read")) || (!!sub && sub !== "new" && sub !== "labels" && sub !== "views");
// crumbs names the list, its labels, its form or an issue; a visitor's issue alone, until its page names its repository's
// issues before it (visitorCrumbs), since a visitor has no list of the organization's.
export const crumbs = ({ org, sub }) => sub === "labels" ? [{ label: "Labels" }] : visiting(org) ? [{ label: sub }] : [{ label: "Issues", href: base + org.slug + "/issues" },
  ...(sub === "new" ? [{ label: "New" }] : sub === "views" ? [] : sub ? [{ label: sub }] : [])];
// visitorCrumbs is an issue's breadcrumbs as a visitor reads it: under its repository's issues, where they found it.
const visitorCrumbs = (org, issue) => recrumb([{ label: org.name, href: base + org.slug },
  ...(issue.repository ? [{ label: issue.repository.slug, href: base + org.slug + "/" + issue.repository.slug },
    { label: "Issues", href: base + org.slug + "/" + issue.repository.slug + "/issues" }] : []), { label: issue.identifier }]);
// visitorsSeeSubject says that a visitor reads an issue's comments on its page; subject is that conversation, where what
// the viewer may do follows the issue's repository, unless they may do everything at the organization, or only read.
export const visitorsSeeSubject = true;
export const subject = ({ org, can, sub }) => {
  const number = sub && /^(?:[A-Za-z][A-Za-z0-9]*-)?(\d+)$/.exec(sub);
  if (!number) return null;
  const subjectFor = (canHere) => issueSubject(org, Number(number[1]), sub, canHere);
  if (visiting(org) || can("issues.manage") || !holdsIssues(org, "issues.write")) return subjectFor(can);
  const root = "/orgs/" + org.slug;
  return Promise.all([api("GET", root + "/issues/" + number[1]), api("GET", root + "/repos")])
    .then(([issue, { repositories }]) => subjectFor((p) => issueCan(can, repositories)(p, issue)));
};

// newKind is the kind of what the New issue form creates, as its address says.
const newKind = () => (new URLSearchParams(location.search).get("kind") === "epic" ? "epic" : "issue");

// heading is the issues' Page header, with New issue, or New epic over the view Epics, for a viewer with issues.write
// on any repository, over the view the page shows; New issue's, New epic's and Labels'; and none on an issue's page, which heads itself.
export const heading = ({ org, sub, rest }) => {
  if (sub === "new" && newKind() === "epic") return pageHeading({ title: "New epic", description: "Say what the work is for, and when it is done. Its issues say how, one by one." });
  if (sub === "new") return pageHeading({ title: "New issue", description: "Say what should change and why. Assign it to an agent to have it start." });
  if (sub === "labels") return pageHeading({ title: "Labels", description: org.name + "'s labels, shared by every repository's issues. A label an issue names that doesn't exist yet is created here.", actions: [] });
  if (sub && sub !== "views") return null;
  return pageHeading({ title: "Issues", description: "What " + org.name + " has decided to do, across its repositories. Assign an issue to an agent and it opens a branch and a task.",
    actions: holdsIssues(org, "issues.write") ? [newIssueButton(org, sub === "views" && rest?.[0] === "epics" ? "epic" : "issue")] : [] });
};
export default ({ org, main, can, sub, rest, head }) => showIssues(org, main, can, sub, rest, head);

const newIssueButton = (org, kind) => h("a", { class: "btn btn-primary", href: base + org.slug + "/issues/new" + (kind === "epic" ? "?kind=epic" : ""), "data-nav": "" },
  icon("plus"), "New " + kind);

// issueItem is an issue as the sidebar's Issues lists it: its status's icon, its identifier and subject line, with its
// status and the time it last changed, by which the sidebar orders it.
const issueItem = (org, i) => ({ key: String(i.number), label: i.identifier + " " + i.title, subject: true, href: base + issuePath(org, i).slice(1),
  statusIcon: issueStatuses[i.status], status: i.status, updatedAt: i.updatedAt });
// A label's colour, by the names the label dialog offers.
const labelColors = { gray: "Gray", blue: "Blue", green: "Green", yellow: "Yellow", red: "Red" };

// showIssues is the Issues page's: a view of the issues, the form that creates one, the labels, or an issue's page,
// by what follows issues/. Its address alone shows view All issues, and views/<id> another, as an epic's page does.
async function showIssues(org, main, can, sub, rest, head) {
  if (sub === "new" && holdsIssues(org, "issues.write")) return showNewIssue(org, main, can);
  if (sub === "labels") return showLabels(org, main, can, head);
  if (sub === "views" && rest?.[0]) return main.replaceChildren(...await issuesView({ org, can, viewID: rest[0] }));
  if (sub && sub !== "new" && sub !== "views") return showIssue(org, main, can, sub, { viewID: (rest?.[0] === "views" && rest[1]) || "all" });
  main.replaceChildren(...await issuesView({ org, can }));
}

// showNewIssue is the form that creates an issue, or an epic (newKind): the repository it belongs to, one where the
// viewer holds issues.write, the epic it is in, for an issue, its title and description, whom it is assigned to and its labels, by name, those the organization lacks made
// first for a viewer with issues.manage.
async function showNewIssue(org, main, can) {
  const { members, agents, repositories, labels, epics } = await issueChoices(org);
  const kind = newKind();
  const error = failure();
  const writable = repositories.filter((r) => issueCan(can, repositories)("issues.write", { repository: r }));
  // A repository's Issues tab asks for one in it.
  const asked = writable.length === 1 ? writable[0].id : new URLSearchParams(location.search).get("repository");
  const repository = h("select", { name: "repositoryID", required: true }, h("option", { value: "" }, "Choose a repository"),
    writable.map((r) => h("option", { value: r.id, selected: r.id === asked }, r.slug)));
  // An epic's Add issue asks for one in it.
  const inEpic = new URLSearchParams(location.search).get("epic");
  const epic = kind === "epic" ? null : h("select", { name: "epicNumber" }, h("option", { value: "" }, "No epic"),
    epics.filter((e) => e.open || String(e.number) === inEpic).map((e) => h("option", { value: String(e.number), selected: String(e.number) === inEpic }, epicName(e))));
  const title = input({ name: "title", required: true, maxlength: 200, placeholder: kind === "epic" ? "Sign in with a passkey" : "Show pushes before the worker finishes" });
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
  const create = h("button", { class: "btn btn-primary", type: "submit" }, "Create " + kind);
  main.replaceChildren(error.el, h("form", { class: "card new-issue", onsubmit: async (e) => {
    e.preventDefault();
    create.disabled = true;
    try {
      const labelIDs = await labelsNamed(org, labels, labelsInput.value, can("issues.manage"));
      const i = await api("POST", "/orgs/" + org.slug + "/issues", { kind, epicNumber: Number(epic?.value) || undefined, title: title.value, description: description.value,
        assigneeID: assignee.value || undefined, repositoryID: repository.value, labelIDs });
      go(issuePath(org, i));
    } catch (err) {
      error.fail(err);
      create.disabled = false;
    }
  } },
  h("div", { class: "card-body" },
    field("Repository", selectBox(repository), kind === "epic" ? "Whoever may read this repository’s issues reads this epic. Its issues can be in any repository."
      : "Whoever may read this repository’s issues reads this one. Its branches can be in any repository."),
    epic ? field("Epic", selectBox(epic), "Optional. The larger piece of work this issue is part of.") : null,
    field("Subject line", title, subjectHelp),
    descriptionField(org, description, "new", descriptionHelp + (kind === "epic" ? "" : " Evidence and \"Done when\" help an agent act on it.")),
    field("Assignee", selectBox(assignee), (kind === "epic" ? "Who leads it: nobody yet, or a member" + (assign ? " or an agent" : "") + " who may read it."
      : "Nobody yet, or a member" + (assign ? " or an agent" : "") + " who may read the issue." + (assign ? " An agent starts on it." : ""))),
    field("Labels", labelsInput, can("issues.manage") ? "Comma-separated; new ones are created." : "Comma-separated, of the organization's labels.")),
  h("footer", { class: "card-footer" }, h("a", { class: "btn", href: base + org.slug + "/issues" + (kind === "epic" ? "/views/epics" : ""), "data-nav": "" }, "Cancel"), create)));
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

// showIssue is an issue's page: its key, status and title over its rendered description, its files, its relations to
// other issues, the branches linked to it and its activity, oldest first, without its comments, which the conversation
// pane holds; beside them, its properties, each changed from its menu for a viewer with issues.write on it, from the
// version the page shows, and Assign to an agent. An epic's page shows its issues (epicSection), at the page's full
// width, in place of branches and of Assign to an agent, in the view of viewID; epic is the section that shows them
// already, when the page draws itself again, with notice, what it has to say. It opens the issue by the number its
// identifier ends in, so a link made before the organization changed its key still opens it. It follows the issue, its
// activity, its files, its relations and its branches, and draws itself again once one changes, or once the issue is
// deleted. A visitor finds it under its repository's issues in the breadcrumbs.
async function showIssue(org, main, can, identifier, { viewID = "all", notice = null, epic = null } = {}) {
  const number = /^(?:[A-Za-z][A-Za-z0-9]*-)?(\d+)$/.exec(identifier);
  if (!number) return go("/" + org.slug + "/issues", true);
  let read, choices;
  try {
    [read, choices] = await Promise.all([readIssue(org, number[1]), issueChoices(org)]);
  } catch (err) {
    if (err.status !== 404) throw err;
    return main.replaceChildren(h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("circle-dot")),
      h("h2", { class: "empty-title" }, "No such issue"), h("p", { class: "empty-description" }, "There is no " + (visiting(org) ? "public issue " : "issue ") + identifier + " in " + org.name + "."),
      visiting(org) ? h("a", { class: "btn", href: base + org.slug, "data-nav": "" }, "Back to its repositories")
        : h("a", { class: "btn", href: base + org.slug + "/issues", "data-nav": "" }, "Back to the issues"))));
  }
  const { issue } = read;
  if (issue.identifier !== identifier) return go(viewHref(org, { epic: issue }, viewID) + location.search, true);
  if (visiting(org)) visitorCrumbs(org, issue);
  else remember(org, "issues", issueItem(org, issue));
  const error = failure();
  const again = (message) => showIssue(org, main, can, issue.identifier, { viewID, notice: message, epic: section });
  const page = issueContext(read, { org, can: issueCan(can, choices.repositories), choices, fail: error.fail, refresh: again, onDelete: () => go("/" + org.slug + "/issues") });
  const section = issue.kind === "epic" ? epic || await epicSection(page, viewID) : null;
  section?.show(page);
  const columns = (...parts) => h("div", { class: "issue-columns" }, h("div", { class: "issue-main" }, issueHeader(page), descriptionView(org, issue, noDescription(page.can)), parts),
    h("aside", { class: "issue-side" }, h("section", { class: "card" }, h("div", { class: "facts" }, issueFacts(page))), assignToAgent(page)));
  const files = filesCard(page, read.files);
  const relations = relationsCard(page, read.relations);
  const activity = issueActivity(issue, read.events);
  // The section stays in the page while the rest is drawn again, with its scroll and a drag in it.
  putChildren(main, [notice ? banner("warning", null, notice) : null, error.el,
    ...(section ? [columns(), section.el, files, relations, activity] : [columns(files, relations, branchesCard(org, issue, read.branches), activity)])].filter(Boolean));
  const still = () => error.el.isConnected;
  followLists(read.lists, still, () => drawAgain(() => again(), still), { gone: true });
}

// epicSection is the issues of page's issue, an epic, on its page: how many are delivered, Add issue, and the view of
// viewID, as Issues shows it (lib/viewbar.js). show(page) draws the epic's progress as page has it. The view follows its
// issues itself, until the Console draws another page.
async function epicSection({ org, can, choices, issue }, viewID) {
  const head = h("div", { class: "epic-section-head" });
  const view = await issuesView({ org, can, choicesRead: choices, epic: issue, viewID });
  return { el: h("section", { class: "epic-section" }, head, view), show: (page) => head.replaceChildren(...epicHead(page, "section")) };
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
    h("td", { class: "cell-number" }, h("a", { href: base + viewHref(org, {}, "all").slice(1) + "?" + filterParams([conditionOf("labels", "is", [l.id])]), "data-nav": "", title: l.issues === 1 ? "1 issue" : l.issues + " issues" }, String(l.issues))),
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
