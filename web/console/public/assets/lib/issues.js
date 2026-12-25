import { api, apiPage } from "./api.js";
import { copyBranchName } from "./code.js";
import { h } from "./dom.js";
import { failure } from "./forms.js";
import { since, whenExactly } from "./format.js";
import { avatar, icon } from "./icons.js";
import { followLists, readTagged } from "./live.js";
import { popover } from "./menu.js";
import { principal } from "./principal.js";
import { visiting } from "./organization.js";
import { go } from "./router.js";
import { base, me } from "./state.js";
import { plainSubject, subjectLine } from "./subjectline.js";

// The issue statuses as the design system draws them, in the order the side column offers them (Issue · Status menu):
// Delivered, Canceled and Duplicate close an issue. Merged is still open: its work waits for its delivery. An issue
// becomes a Duplicate only by duplicating another, which the menu asks for.
export const issueStatuses = {
  backlog: { word: "Backlog", icon: "circle-dashed", tone: "neutral" },
  todo: { word: "Todo", icon: "circle", tone: "neutral" },
  in_progress: { word: "In progress", icon: "loader-circle", tone: "info" },
  in_review: { word: "In review", icon: "eye", tone: "warning" },
  merged: { word: "Merged", icon: "git-merge", tone: "success" },
  delivered: { word: "Delivered", icon: "circle-check", tone: "success" },
  canceled: { word: "Canceled", icon: "circle-slash", tone: "neutral" },
  duplicate: { word: "Duplicate", icon: "copy", tone: "neutral" },
};
// issueTag is an issue's status as a Tag in its tone, as the issue's page and a branch's link dialog show it.
export const issueTag = (status) => h("span", { class: "tag tone-" + issueStatuses[status].tone }, issueStatuses[status].word);

// linkVerbs are the words for what a branch does for an issue it links to, by the link's verb, in the order a branch
// lists its issues: those it fixes, then those it is part of.
export const linkVerbs = { fixes: "fixes", "part-of": "part of" };
// linkOrigins say what made a branch's link to an issue: its name, its description or a person.
export const linkOrigins = { name: "by its name", description: "by its description", hand: "by hand" };
// branchIssueLinks are the issues a branch works on as its meta line names them, each linked to its page: those it
// fixes, then those it is part of, such as " · fixes ACME-42, ACME-43 · part of ACME-30".
export const branchIssueLinks = (org, issues) => Object.keys(linkVerbs).map((verb) => {
  const linked = issues.filter((i) => i.verb === verb);
  return linked.length ? [" · " + linkVerbs[verb] + " ", linked.flatMap((i, n) => [n ? ", " : null,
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

// causeWords say which branch moved an issue, and what happened to it.
export function causeWords(c) {
  const what = c.branch ? c.repository + "/" + c.branch : "a branch of a repository you don't read";
  return what + " " + (branchEvents[c.event] || c.event);
}

// blockedMark is the Blocked mark of an issue that an open issue blocks: a Danger Tag.
export const blockedMark = () => h("span", { class: "tag tone-danger", title: "An open issue blocks it" }, icon("octagon-alert"), h("span", {}, "Blocked"));

// The list's tabs, each the statuses it shows: Open, Closed (delivered, canceled and duplicate) and All.
const listTabs = [["open", "Open"], ["closed", "Closed"], ["all", "All"]];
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
// countsOf is how many issues the groups of a list by status hold open and how many closed.
export function countsOf(groups) {
  const closedCount = groups.groups.filter((g) => closedStatuses.includes(g.value)).reduce((sum, g) => sum + g.count, 0);
  return { openCount: groups.count - closedCount, closedCount };
}
const stateOf = (params) => (["closed", "all"].includes(params.get("state")) ? params.get("state") : "open");
// listPath is the path of the list at where, an organization's issues or a repository's, with params, each of changes
// set to its value, or dropped for none.
function listPath(where, params, changes) {
  const p = new URLSearchParams(params);
  for (const [name, value] of Object.entries(changes)) if (value) p.set(name, value); else p.delete(name);
  return where + (p.toString() ? "?" + p : "");
}
// listTabLinks are the list's tabs Open, Closed and All, for the list at where under the Console's root, as the
// address's params name them; the list counts them once it reads its issues.
export const listTabLinks = (where, params) => listTabs.map(([state, label]) => h("a", { class: "tab", href: base + listPath(where, params, { state: state === "open" ? "" : state }).slice(1),
  "data-nav": "", "data-state": state, "aria-current": state === stateOf(params) ? "page" : null }, label, state === "all" ? null : h("span", { class: "tab-count", hidden: true })));

// statusIcon is an issue's status as the Issues table leads its row with it: circle-dot while it is open, and its
// status's own icon once it is closed, named in its tooltip.
function statusIcon(status) {
  const s = issueStatuses[status];
  const el = closedStatuses.includes(status) ? icon(s.icon, s.word) : icon("circle-dot", s.word);
  el.classList.add(closedStatuses.includes(status) ? "tone-" + s.tone : "tone-success");
  return el;
}
// issuePath is an issue's page under the Console's root: by its identifier, though the page reads only its number.
export const issuePath = (org, i) => "/" + org.slug + "/issues/" + i.identifier;
// branchHref is a live branch's page.
export const branchHref = (org, repo, name) => base + org.slug + "/" + repo + "/branches/" + name.split("/").map(encodeURIComponent).join("/");
// issueChoices are whom an issue may be assigned to, what it may be about and what it may carry: the
// organization's members and agents, the repositories the viewer reads, and the organization's labels. A visitor reads
// no member or agent of the organization, and its labels only where the API lets them: without them, a visitor's list
// filters by no label, and an issue still shows its own.
export async function issueChoices(org) {
  const visitor = visiting(org);
  const labelsPromise = api("GET", "/orgs/" + org.slug + "/labels").then((d) => d.labels);
  const [members, agents, repositories, labels] = await Promise.all([visitor ? [] : api("GET", "/orgs/" + org.slug + "/members").then((d) => d.members),
    visitor ? [] : api("GET", "/orgs/" + org.slug + "/agents").then((d) => d.agents),
    api("GET", "/orgs/" + org.slug + "/repos").then((d) => d.repositories), visitor ? labelsPromise.catch(() => []) : labelsPromise]);
  return { members, agents, repositories, labels, agentIDs: new Set(agents.map((a) => a.id)) };
}
// A label's colour is one of the design system's tones, so it reads in both themes.
export const labelTones = { gray: "neutral", blue: "info", green: "success", yellow: "warning", red: "danger" };
// labelTag is a label as a Tag in its colour's tone.
export const labelTag = (l) => h("span", { class: "tag tone-" + labelTones[l.color], title: l.description || l.name }, l.name);
// person is a principal as a Person cell or fact shows them (Principal), an agent's linking to its page in org.
const person = (p, agentIDs, org) => principal(p, { agent: agentIDs.has(p.id), org });
// item is a Menu item that checks one choice of several (radio) or toggles one (checkbox), and runs pick; its word
// may be a node, such as a label's Tag.
export const item = (word, checked, pick, lead, role = "menuitemradio") => h("button", { class: "menu-item", type: "button", role, "aria-checked": String(checked), onclick: pick },
  lead || null, h("span", {}, word));
// menuAlign aligns a Menu of width wide to its button's start, or to its end when it would leave the window that way.
const menuAlign = (button, wide) => (button.getBoundingClientRect().left + wide > document.documentElement.clientWidth ? "end" : "start");

// issueList is an organization's issues, or those about one of its repositories, as a table under its filters,
// newest first: those open, closed or all, as the tab the page's query names says, filtered by a text that finds
// titles, descriptions and identifiers, and by the repository, the assignee and a label the query names. The text
// filters as it is typed; the others reload the page. tabs holds the list's tabs (listTabLinks), which it counts and
// keeps the filters in. A repository's list, at <repository>/issues, filters by it alone and leaves out its column.
// The list follows its first page and its counts, and loads them again once they change, dropping the pages More
// added.
export async function issueList({ org, can, tabs, repository }) {
  const list = { org, repository, where: "/" + org.slug + (repository ? "/" + repository.slug : "") + "/issues",
    names: ["repository", "assignee", "label", "q"].filter((n) => !(repository && n === "repository")) };
  const choices = await issueChoices(org);
  const error = failure();
  const tbody = h("tbody", {});
  const columns = [["Issue", ""], ["Repository", "col-repository"], ["Assignee", "col-assignee"], ["Branch", "col-branch"], ["Updated", "col-updated"]]
    .filter(([, c]) => !(repository && c === "col-repository"));
  const table = h("table", { class: "table issues-table", hidden: true }, h("thead", {}, h("tr", {}, columns.map(([t, c]) => h("th", { class: c || null }, t)))), tbody);
  const none = h("div", { class: "card issues-none", hidden: true });
  const count = h("span", { class: "filters-count" });
  const more = h("button", { class: "btn btn-sm", type: "button", hidden: true, onclick: () => load(next, true) }, "More issues");
  let next = null;
  let counts = null;
  let totals = null;
  let typing = 0;
  const text = h("input", { type: "search", placeholder: "Filter issues", "aria-label": "Filter issues", value: paramsOf(list).get("q") || "",
    oninput: () => {
      clearTimeout(typing);
      typing = setTimeout(() => {
        history.replaceState(null, "", base + listPath(list.where, paramsOf(list), { q: text.value.trim() }).slice(1));
        load(null, false);
      }, 250);
    } });
  // load reads the list's first page for the query the address names now, or the page at from, which more adds
  // under those shown, and redraws the counts and the tabs' links to keep the filters. The tabs count every issue
  // of theirs, and the count beside the filters what the filters match of them. A first page it reads, it follows,
  // with the tabs' counts.
  async function load(from, adding) {
    const params = paramsOf(list);
    const filtered = list.names.some((n) => params.get(n));
    const first = listQuery(list, params);
    const counted = listQuery(list, params, { groups: true });
    const everyIssue = listQuery(list, new URLSearchParams(), { groups: true });
    more.disabled = true;
    try {
      const [page, matched, all] = await Promise.all([apiPage(from || first), adding ? null : readTagged(counted),
        filtered && !adding ? readTagged(everyIssue) : null]);
      const { issues } = page.data;
      if (!adding) {
        counts = countsOf(matched.data);
        totals = all ? countsOf(all.data) : counts;
      }
      if (!adding) tbody.replaceChildren();
      tbody.append(...issues.map((i) => issueRow(list, i, choices.agentIDs)));
      next = page.next;
      more.hidden = !next;
      const state = stateOf(params);
      const of = (c, s = state) => (s === "all" ? c.openCount + c.closedCount : s === "open" ? c.openCount : c.closedCount);
      const word = state === "all" ? "issues" : state;
      count.textContent = (filtered ? of(counts) + " of " + of(totals) : of(counts)) + " " + word;
      table.hidden = !tbody.children.length;
      none.hidden = !table.hidden;
      none.replaceChildren(noIssues(list, can, params, totals, choices));
      for (const tab of tabs?.querySelectorAll(".tab[data-state]") || []) {
        const s = tab.dataset.state;
        tab.href = base + listPath(list.where, params, { state: s === "open" ? "" : s }).slice(1);
        const n = tab.querySelector(".tab-count");
        if (n) { n.textContent = String(of(totals, s)); n.hidden = false; }
      }
      if (!adding) {
        followLists([[first, page.tag], [counted, matched.tag], ...(all ? [[everyIssue, all.tag]] : [])], () => tbody.isConnected, () => load(null, false));
      }
    } catch (err) {
      error.fail(err);
    } finally {
      more.disabled = false;
    }
  }
  await load(null, false);
  return [error.el, h("div", { class: "filters issues-filters" }, h("div", { class: "input" }, icon("search"), text), ...issueFilters(list, choices), count),
    table, none, h("div", {}, more)];
}

// paramsOf is the address's query as a list reads it: its text trimmed, or left out when it is blank, and a repository's
// list leaves out the repository it is about.
export function paramsOf(list) {
  const params = new URLSearchParams(location.search);
  const text = params.get("q")?.trim();
  if (text) params.set("q", text); else params.delete("q");
  if (list.repository) params.delete("repository");
  return params;
}

// listQuery is the API's path of list's first page that params name, a hundred at a time, or with groups of how many
// issues its filters match by status, whatever the tab: its tab's statuses, its filters as a filter's conditions, and
// the repository a repository's list is about.
export function listQuery(list, params, { groups = false } = {}) {
  const conditions = [];
  const state = stateOf(params);
  if (!groups && state !== "all") conditions.push({ property: "status", operator: state === "open" ? "none_of" : "any_of", values: closedStatuses });
  for (const [name, property] of [["repository", "repository"], ["assignee", "assignee"], ["label", "labels"]]) {
    const value = list.names.includes(name) && params.get(name);
    if (value) conditions.push(value === "none" ? { property, operator: "is_not_set" } : { property, operator: "is", values: [value] });
  }
  if (params.get("q")) conditions.push({ property: "text", operator: "contains", values: [params.get("q")] });
  return issuesPath(list.org, { filter: { conditions }, groups, ...(groups ? {} : { limit: "100" }), ...(list.repository ? { repository: list.repository.id } : {}) });
}

// issueFilters are list's Repository, Assignee and Label buttons, each opening a Menu of its choices, the one the
// query names checked, and saying it once one is: Label by the label's name alone. Assignee's offers Me and Nobody,
// then the members, then the agents; Label's ends with the way to the labels. A repository's list has no Repository.
function issueFilters(list, { members, agents, repositories, labels }) {
  const pick = (name, label, options, extra, says = (o) => label + ": " + o.text) => {
    const current = paramsOf(list).get(name) || "";
    const chosen = current && options.find((o) => o.value === current);
    const button = h("button", { class: "btn btn-sm", type: "button", "aria-haspopup": "menu" }, icon("chevron-down"), chosen ? says(chosen) : label);
    button.addEventListener("click", () => popover(button, menuAlign(button, 260), (close) => [
      options.map((o) => (o.divider ? h("hr", { class: "menu-divider" })
        : item(o.word, o.value === current, () => { close(); go(listPath(list.where, paramsOf(list), { [name]: o.value }), true); }, o.lead))),
      extra || null], "issues-menu"));
    return button;
  };
  const option = (value, text, word = text, lead = null) => ({ value, text, word, lead });
  const divider = { divider: true };
  const people = [option("", "Anyone"), me ? option(me.id, "Me", "Me", avatar(me.displayName)) : null, option("none", "Nobody"),
    ...(members.length ? [divider] : []), ...members.map((m) => option(m.userID, m.displayName, m.displayName, avatar(m.displayName))),
    ...(agents.length ? [divider] : []), ...agents.map((a) => option(a.id, a.name, a.name, avatar(a.name, true)))].filter(Boolean);
  return [
    list.repository ? null : pick("repository", "Repository", [option("", "Any repository", "Any repository", icon("folder")), option("none", "No repository", "No repository", icon("folder")),
      ...repositories.map((r) => option(r.id, r.slug))]),
    pick("assignee", "Assignee", people),
    pick("label", "Label", [option("", "Any label"), ...labels.map((l) => option(l.id, l.name, labelTag(l)))],
      visiting(list.org) ? null : [h("hr", { class: "menu-divider" }), h("a", { class: "menu-item", href: base + list.org.slug + "/issues/labels", "data-nav": "", role: "menuitem" }, icon("pencil"), h("span", {}, "Manage labels"))],
      (o) => o.text),
  ].filter(Boolean);
}

// noIssues is the card the list shows when it has none to show: none yet, none open or closed, or none the filters
// match, which says what they ask for and clears them; New issue on those that invite one, about the repository a
// repository's list is about.
function noIssues(list, can, params, counts, choices) {
  const state = stateOf(params);
  const newIssue = can("issues.write") ? h("a", { class: "btn btn-primary", href: base + list.org.slug + "/issues/new" + (list.repository ? "?" + new URLSearchParams({ repository: list.repository.id }) : ""),
    "data-nav": "" }, "New issue") : null;
  const [glyph, title, text, action] = list.names.some((n) => params.get(n))
    ? ["circle-dot", "No issue matches", "No " + (state === "all" ? "" : state + " ") + "issue matches" + filterPhrase(params, choices) + ". Clear the filters, or widen the search.",
      h("a", { class: "btn", href: base + listPath(list.where, params, { repository: "", assignee: "", label: "", q: "" }).slice(1), "data-nav": "" }, "Clear filters")]
    : state === "closed" ? ["circle-x", "No closed issues", "Closing an issue moves it here, with the branch that did it and what changed.", null]
      : counts.openCount + counts.closedCount ? ["circle-check", "No open issues", "Every issue is closed. New issue opens the next one; Closed shows what was done.", newIssue]
        : list.repository ? ["circle-dot", "No issues yet", "An issue says what should change in this repository and why. Assign one to an agent and it opens a branch here.", newIssue]
          : ["circle-dot", "No issues yet", "An issue says what should change and why. Assign one to an agent and it opens a branch for it.", newIssue];
  return h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon(glyph)), h("h2", { class: "empty-title" }, title),
    h("p", { class: "empty-description" }, text), action);
}

// filterPhrase says what the filters params name ask for, as No issue matches puts it: the text, the label, the repository
// and the assignee.
function filterPhrase(params, { members, agents, repositories, labels }) {
  const [q, repository, assignee, label] = ["q", "repository", "assignee", "label"].map((n) => params.get(n));
  const fieldOf = (list, id, key) => list.find((x) => (x.userID || x.id) === id)?.[key];
  const who = assignee === "none" ? "nobody" : me && assignee === me.id ? "you" : fieldOf(members, assignee, "displayName") || fieldOf(agents, assignee, "name");
  return [q ? " “" + q + "”" : "", label ? " with label " + (fieldOf(labels, label, "name") || "that label") : "",
    repository === "none" ? " in no repository" : repository ? " in " + (fieldOf(repositories, repository, "slug") || "that repository") : "",
    assignee ? " assigned to " + (who || "them") : ""].join("");
}

// nothing is what an empty cell shows: a dash, as Table/Cell Kind=Unassigned draws it.
const nothing = () => h("span", { class: "cell-unassigned" }, "–");

// issueRow is an issue's row in list's table: its status, key, subject line, Blocked mark and labels, its repository
// unless the list is a repository's, its assignee, the live branch linked to it last, and when it last changed; each of
// them that has a page links to it.
// Copy branch name follows the branch.
const issueRow = (list, i, agentIDs) => h("tr", {},
  h("td", {}, h("span", { class: "cell-issue" }, statusIcon(i.status), h("code", {}, i.identifier),
    h("a", { href: base + issuePath(list.org, i).slice(1), "data-nav": "" }, subjectLine(i.title)), i.blocked ? blockedMark() : null, i.labels.map(labelTag))),
  list.repository ? null : i.repository ? h("td", { class: "cell-mono col-repository" }, h("a", { href: base + list.org.slug + "/" + i.repository.slug, "data-nav": "" }, i.repository.slug))
    : h("td", { class: "col-repository" }, nothing()),
  h("td", {}, i.assignee ? person(i.assignee, agentIDs, list.org) : h("span", { class: "cell-unassigned" }, "Unassigned")),
  i.branch ? h("td", { class: "cell-mono col-branch" }, h("span", { class: "cell-branch" },
    h("a", { href: branchHref(list.org, i.branch.repository.slug, i.branch.name), "data-nav": "" }, i.branch.name), copyBranchName(i.branch.name)))
    : h("td", { class: "col-branch" }, nothing()),
  h("td", { class: "cell-muted col-updated", title: whenExactly(i.updatedAt) }, since(i.updatedAt)));
