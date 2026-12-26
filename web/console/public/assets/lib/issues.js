import { api } from "./api.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { plural } from "./format.js";
import { banner, field, input } from "./forms.js";
import { avatar, icon } from "./icons.js";
import { issueKinds, issueNumber, issuePriorities } from "./issueviews.js";
import { closeMenu } from "./menu.js";
import { visiting } from "./organization.js";
import { base } from "./state.js";
import { issueIcon, issueStatuses, statusIcon } from "./statusicons.js";
import { plainSubject, subjectLine } from "./subjectline.js";

// issueStatuses are the issue statuses, as lib/statusicons.js draws them.
export { issueStatuses };
// issueTag is an issue's status as a Tag in its tone, as a branch's link dialog shows it.
export const issueTag = (status) => h("span", { class: "tag tone-" + issueStatuses[status].tone }, issueStatuses[status].word);
// issueStatusTag is an issue's status as a Tag in its tone that leads with the status's icon, as the issue's page shows
// it.
export const issueStatusTag = (status) => h("span", { class: "tag tone-" + issueStatuses[status].tone }, icon(issueStatuses[status].icon), issueStatuses[status].word);

// linkVerbs are the words for what a branch does for an issue it links to, by the link's verb, in the order a branch
// lists its issues: those it fixes, then those it is part of.
export const linkVerbs = { fixes: "fixes", "part-of": "part of" };
// linkOrigins say what made a branch's link to an issue: its name, its description or a person.
export const linkOrigins = { name: "by its name", description: "by its description", hand: "by hand" };
// branchIssueLinks are the issues a branch works on as its meta line names them, each linked to its page after its
// live status icon: those it fixes, then those it is part of, such as " · fixes ACME-42, ACME-43 · part of ACME-30".
export const branchIssueLinks = (org, issues) => Object.keys(linkVerbs).map((verb) => {
  const linked = issues.filter((i) => i.verb === verb);
  return linked.length ? [" · " + linkVerbs[verb] + " ", linked.flatMap((i, n) => [n ? ", " : null, issueIcon(org.slug, i), "\u00a0",
    h("a", { href: base + org.slug + "/issues/" + i.identifier, "data-nav": "", title: plainSubject(i.title) }, i.identifier)])] : null;
});

// linkHow says what made a branch's link to issue i, and what set its verb where that was something else: a person, or
// the description saying part of.
export function linkHow(i) {
  const made = "Linked " + linkOrigins[i.linkOrigin];
  if (i.verbOrigin === "hand") return i.linkOrigin === "hand" ? made : made + ", its verb set by hand";
  if (i.verb !== "part-of") return made;
  return made + (i.linkOrigin === "description" ? ", which says part of" : ", and its description says part of");
}

// linkEventWords says what a link event did with a branch, and what did it: linked it, with what it does for the issue
// unless the event is older than verbs, changed its verb, or unlinked it, by hand or because its name or description
// stopped naming the issue. A branch the viewer can't read goes unnamed.
export function linkEventWords(e) {
  const b = e.branch || {};
  const what = b.name ? b.repository + "/" + b.name : "a branch of a repository you don't read";
  if (e.kind === "issue.branch_unlinked") return "unlinked " + what + (b.origin === "name" || b.origin === "description" ? ", whose " + b.origin + " no longer names it" : "");
  if (b.previousVerb) return "changed " + what + " from " + linkVerbs[b.previousVerb] + " to " + linkVerbs[b.verb] + ", " + linkOrigins[b.origin];
  if (!b.verb) return "linked " + what + (b.origin === "name" ? " by its name" : "");
  return "linked " + what + ", which " + (b.verb === "fixes" ? "fixes it" : "is part of it") + ", " + linkOrigins[b.origin];
}

// branchEvents say what happened to the branch that moved an issue, after the branch's name.
const branchEvents = { linked: "was linked", unlinked: "was unlinked", verb_changed: "changed its verb", pushed: "got new commits",
  reviewed: "got a review", merged: "was merged", delivered: "was delivered", archived: "was archived", restored: "was restored" };

// issueEvents say what happened to the issue that moved the epic it is in, after the issue's identifier.
const issueEvents = { joined: "joined it", left: "left it", deleted: "was deleted", status_changed: "changed status" };

// causeWords say which branch moved an issue, or which of an epic's issues moved the epic, and what happened to it.
export function causeWords(c) {
  if (issueEvents[c.event]) return (c.issue || "an issue you don't read") + " " + issueEvents[c.event];
  const what = c.branch ? c.repository + "/" + c.branch : "a branch of a repository you don't read";
  return what + " " + (branchEvents[c.event] || c.event);
}

// blockedByMark is the mark of an issue that open issues block: a Warning Tag that names the first and counts the
// others, whose title names them all; null while none does. Its status says Blocked only once someone sets it.
export function blockedByMark(issue) {
  const [first, ...others] = issue.blockedBy || [];
  if (!first) return null;
  return h("span", { class: "tag tone-warning", title: "Blocked by " + issue.blockedBy.join(", ") }, icon("arrow-left"),
    h("span", { class: "tag-words" }, "Blocked by "), h("span", {}, first + (others.length ? " +" + others.length : "")));
}

// epicIcon is the icon that tells an epic from an issue, before its identifier; null for an issue.
export function epicIcon(issue) {
  if (issue.kind !== "epic") return null;
  const el = icon(issueKinds.epic.icon, "Epic");
  el.className += " epic-icon";
  return el;
}
// epicMark is the mark of an issue in an epic: a Tag that names the epic and opens it; null in none.
export const epicMark = (org, { epic }) => (epic ? h("a", { class: "tag", href: base + issuePath(org, epic).slice(1), "data-nav": "", title: "In epic " + epic.identifier },
  icon(issueKinds.epic.icon), h("span", { class: "tag-words" }, plainSubject(epic.title))) : null);
// progressWords say how many of an epic's issues are delivered, and progressMeter shows it as a Meter, a bar without words.
export const progressWords = ({ deliveredCount, issueCount }) => deliveredCount + " of " + issueCount;
export const progressMeter = ({ deliveredCount, issueCount }) => h("span", { class: "meter-share meter-success", "aria-hidden": "true" },
  h("span", { class: "meter-bar", style: "width: " + (100 * deliveredCount / issueCount).toFixed(1) + "%" }));

// closedStatuses are the statuses that close an issue: Delivered, Canceled and Duplicate.
const closedStatuses = ["delivered", "canceled", "duplicate"];
// openFilter is the API's filter of the issues still open: those in no status that closes one.
export const openFilter = { conditions: [{ property: "status", operator: "none_of", values: closedStatuses }] };
// sidebarClosedStatuses are the statuses whose issues the sidebar lists after the open ones. Merged is one of them
// there, unlike in the lists: its work is done, and only its delivery is to come.
const sidebarClosedStatuses = ["merged", ...closedStatuses];
// sidebarIssuePaths are the API's paths of the issues the sidebar's Issues picks from: the newest five that it counts
// as open, then those the viewer opened last, by the numbers that visited holds, when it holds any. A key that is no
// issue's number is left out.
export function sidebarIssuePaths(org, visited) {
  const newest = issuesPath(org, { filter: { conditions: [{ property: "status", operator: "none_of", values: sidebarClosedStatuses }] }, limit: "5" });
  const numbers = visited.filter((key) => /^[1-9][0-9]{0,9}$/.test(key) && Number(key) < 2 ** 31);
  if (!numbers.length) return [newest];
  return [newest, issuesPath(org, { filter: { conditions: [{ property: "identifier", operator: "any_of", values: numbers }] }, limit: String(numbers.length) })];
}
// sidebarIssueOrder orders the sidebar's issues, each with its status and the time it last changed (updatedAt): the
// open ones first, then the one that changed last.
export function sidebarIssueOrder(a, b) {
  const closed = (i) => (sidebarClosedStatuses.includes(i.status) ? 1 : 0);
  const changedAt = (i) => Date.parse(i.updatedAt) || 0;
  return closed(a) - closed(b) || changedAt(b) - changedAt(a);
}
// issuesPath is the API's path of an organization's issues, or with groups of how many there are by status, that
// filter shows, with the query's other parameters.
export function issuesPath(org, { filter, groups, ...query } = {}) {
  const params = new URLSearchParams(query);
  if (filter?.conditions?.length) params.set("filter", JSON.stringify(filter));
  if (groups) params.set("groupBy", "status");
  return "/orgs/" + org.slug + "/issues" + (groups ? "/groups" : "") + (params.toString() ? "?" + params : "");
}
// propertyIcon is the icon that leads the value of an issue's property wherever the Console shows it with one, in its
// row or its menu: a status's Status icon, a priority's own icon, the ruler of every estimate, a kind's own icon, the
// epic's of every epic, and a repository's own icon, or the folder of one that has none. A repository's value is the
// repository as the API lists it.
export function propertyIcon(property, value) {
  switch (property) {
    case "status": return statusIcon(issueStatuses[value]);
    case "priority": return icon(issuePriorities[value]?.icon || "minus");
    case "estimate": return icon("ruler");
    case "kind": return icon(issueKinds[value].icon);
    case "epic": return icon(issueKinds.epic.icon);
    case "repository": return icon(value?.summary?.icon || "folder-git-2");
  }
  return null;
}
// nobodyAvatar is the avatar of an issue without an assignee: a dashed circle, at size as avatar takes it.
export function nobodyAvatar(size = 20) {
  const el = avatar("Nobody", false, size);
  el.className += " avatar-unclaimed";
  return el;
}
// issuePath is an issue's page under the Console's root: by its identifier, though the page reads only its number.
export const issuePath = (org, i) => "/" + org.slug + "/issues/" + i.identifier;
// issueKeyLink is an issue's identifier as the link to its page, muted as the identifier is.
export const issueKeyLink = (org, i) => h("a", { class: "issue-key-link", href: base + issuePath(org, i).slice(1), "data-nav": "", draggable: "false", title: "Open its page" },
  h("code", {}, i.identifier));
// branchHref is a live branch's page.
export const branchHref = (org, repo, name) => base + org.slug + "/" + repo + "/branches/" + name.split("/").map(encodeURIComponent).join("/");
// epicsPath is the API's path of an organization's epics, the open ones first, as many as a page holds.
const epicsPath = (org) => issuesPath(org, { filter: { conditions: [{ property: "kind", operator: "is", values: ["epic"] }] }, sort: "status,title", limit: "100" });
// epicChoices are the epics an issue may be in, by subject line, each saying whether it is open: a menu offers those that are.
const epicChoices = (epics) => epics.map((e) => ({ ...e, open: !closedStatuses.includes(e.status) })).sort((a, b) => a.title.localeCompare(b.title));
// issueChoices are whom an issue may be assigned to, what it may be about, what it may carry and what it may be in: the
// organization's members and agents, the repositories the viewer reads, and the organization's labels and epics. A visitor reads
// no member, agent or list of epics of the organization, and its labels only where the API lets them: without them, a visitor's list
// filters by no label, and an issue still shows its own.
export async function issueChoices(org) {
  const visitor = visiting(org);
  const labelsPromise = api("GET", "/orgs/" + org.slug + "/labels").then((d) => d.labels);
  const [members, agents, repositories, labels, epics] = await Promise.all([visitor ? [] : api("GET", "/orgs/" + org.slug + "/members").then((d) => d.members),
    visitor ? [] : api("GET", "/orgs/" + org.slug + "/agents").then((d) => d.agents),
    api("GET", "/orgs/" + org.slug + "/repos").then((d) => d.repositories), visitor ? labelsPromise.catch(() => []) : labelsPromise,
    visitor ? [] : api("GET", epicsPath(org)).then((d) => epicChoices(d.issues))]);
  return { members, agents, repositories, labels, epics, agentIDs: new Set(agents.map((a) => a.id)) };
}
// holdsIssues is whether the viewer holds p, issues.read, issues.write or issues.manage, at org or on at least one of its
// repositories, or issues.read on an issue alone: enough to be offered its issues, a new one, or a shared view.
export const holdsIssues = (org, p) => (org.viewerIssuePermissions || []).includes(p);
// issueCan is what the viewer may do with an issue, as can(permission, issue): what they hold at the organization, as
// can answers it, on the issue itself, as the API lists it, or on the issue's repository, one of repositories as the API lists them.
export const issueCan = (can, repositories) => (p, issue) => can(p) || !!issue?.viewerPermissions?.includes(p)
  || (issue?.repository ? repositories : []).some((r) => r.id === issue.repository.id && r.viewerPermissions.includes(p));
// mayMove is whether the viewer, who may do what can (issueCan) answers, may move issue to repository: with issues.write
// on both repositories, since a role on the issue alone moves it nowhere.
export const mayMove = (can, issue, repository) => [issue.repository, repository].every((r) => can("issues.write", { repository: r }));
// A label's colour is one of the design system's tones, so it reads in both themes.
export const labelTones = { gray: "neutral", blue: "info", green: "success", yellow: "warning", red: "danger" };
// labelTag is a label as a Tag in its colour's tone.
export const labelTag = (l) => h("span", { class: "tag tone-" + labelTones[l.color], title: l.description || l.name }, l.name);
// item is a Menu item that checks one choice of several (radio) or toggles one (checkbox), and runs pick; its word
// may be a node, such as a label's Tag.
export const item = (word, checked, pick, lead, role = "menuitemradio") => h("button", { class: "menu-item", type: "button", role, "aria-checked": String(checked), onclick: pick },
  lead || null, h("span", {}, word));
// epicItems are the items of a menu that puts an issue in one of epics, those still open and the one of epicNumber, or in
// none, the one at epicNumber checked: null for none, undefined for none of them.
export const epicItems = (epics, epicNumber, choose) => [
  item("No epic", epicNumber === null, () => choose([propertyIcon("epic"), "No epic"], { epicNumber: null }), propertyIcon("epic")),
  epics.filter((e) => e.open || e.number === epicNumber).map((e) => item([e.identifier, " ", subjectLine(e.title)], e.number === epicNumber,
    () => choose([propertyIcon("epic"), subjectLine(e.title)], { epicNumber: e.number }), propertyIcon("epic")))];
// otherNumber is the number of the issue that value names by its key and number, such as ACME-12, or by its number
// alone; it refuses anything else, giving example.
export function otherNumber(value, example) {
  const number = issueNumber(value);
  if (!number) throw new Error("Name the other issue by its key and number, such as " + example + ".");
  return number;
}
// exampleOf is an issue's key with another number, which the relation dialogs give as an example.
export const exampleOf = (issue) => issue.identifier.replace(/\d+$/, String(issue.number > 1 ? issue.number - 1 : issue.number + 1));

// duplicateDialog makes the issue a duplicate of another of the organization's issues, which it asks for by its key
// and number: the Status menu's Duplicate opens it, since an issue is a Duplicate only of another. path is the issue's
// API path, and refresh draws what shows the issue again.
export function duplicateDialog({ issue, path, refresh }) {
  const other = input({ name: "other", required: true, autocomplete: "off" });
  openDialog({ title: "Mark " + issue.identifier + " a duplicate", action: "Mark duplicate",
    body: [field("Duplicate of", other, issue.identifier + " closes as Duplicate. Removing the relation later moves it to Backlog.")],
    submit: () => api("PUT", path + "/relations/duplicates/" + otherNumber(other.value, exampleOf(issue))).then(() => refresh()) });
  other.focus();
}

// moveDialog asks before the issue moves to repository, which move then does: it says who reads the issue from then on,
// and warns when that is everyone, naming how many of its files are open to them once the API answered.
export function moveDialog({ org, issue, repository, move }) {
  const from = issue.repository?.slug;
  const read = (files) => "Anyone will read " + issue.identifier + " with its comments" + (files ? ", activity and " + files : " and activity") + ", signed in or not.";
  const warning = h("span", {}, read("open files"));
  if (repository.visibility === "public") {
    api("GET", "/orgs/" + org.slug + "/issues/" + issue.number + "/artifacts").then(({ artifacts }) => {
      const openCount = artifacts.filter((a) => a.openToReaders).length;
      warning.textContent = read(openCount ? plural(openCount, "open file") : "");
    }, () => {}); // The warning then names the open files without their number.
  }
  const kept = issue.identifier + (issue.kind === "epic" ? ". Its issues stay in their own repositories." : ".");
  openDialog({ title: "Move " + issue.identifier + " to " + repository.slug, action: "Move " + issue.kind, submit: move,
    body: repository.visibility === "public"
      ? [banner("warning", repository.slug + " is public", warning),
        h("p", {}, (from ? "It leaves " + from + ", and stays " : "It stays ") + kept)]
      : [h("p", {}, "Whoever may read the issues of " + repository.slug + " reads it from then on. "
        + (from ? "Whoever reads only those of " + from + " no longer does, unless it is shared with them. " : "") + "It stays " + kept)] });
}

// statusItems are the Status menu's items, one for each status, as the issue's page and the issues table offer them:
// choose(value, patch) saves the one picked, shown as value, but Duplicate opens duplicateDialog, since an issue is a Duplicate only of
// another.
export const statusItems = (page, choose) => Object.entries(issueStatuses).map(([s, st]) =>
  item(st.word, s === page.issue.status, s !== "duplicate" ? () => choose([statusIcon(st), st.word], { status: s })
    : () => { closeMenu(); if (page.issue.status !== "duplicate") duplicateDialog(page); }, statusIcon(st)));
