import { stateBadge, taskLink, taskTitle } from "./agent.js";
import { annotationStatuses } from "./annotations.js";
import { api } from "./api.js";
import { markCode } from "./codemarks.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { field, textarea } from "./forms.js";
import { plural } from "./format.js";
import { icon } from "./icons.js";
import { renderedFrame } from "./markdown.js";

// The branch statuses as the design system draws them, the same way.
export const branchStatuses = {
  processing: { word: "Processing", icon: "loader-circle", tone: "info" },
  blocked: { word: "Blocked", icon: "octagon-alert", tone: "danger" },
  empty: { word: "Empty", icon: "circle-dashed", tone: "neutral" },
  merged: { word: "Merged", icon: "git-merge", tone: "inverse" },
  ready: { word: "Ready", icon: "circle-check", tone: "success" },
};
// branchBadge is a branch's status as a badge, as annotationBadge draws an annotation's.
export function branchBadge(status) {
  const s = branchStatuses[status];
  return h("span", { class: "badge tone-" + s.tone }, icon(s.icon), s.word);
}

// reviewerCheckStates are the states of a required agent's approval, and of the open review task approvals that fall
// short wait for: a word for each, its icon and tone, and whether it is of the head; why one blocks a branch, said in
// full of the agent named; and the three that keep it Processing.
export const reviewerCheckStates = {
  waiting: { word: "Waits for a member to start its review", icon: "circle-pause", tone: "neutral", head: true, pending: true },
  queued: { word: "Queued", icon: "clock", tone: "neutral", head: true, pending: true },
  running: { word: "Reviewing", icon: "loader-circle", tone: "info", head: true, pending: true },
  approved: { word: "Approved", icon: "circle-check", tone: "success", head: true },
  changes_requested: { word: "Changes requested", icon: "circle-alert", tone: "warning", head: true, why: (n) => n + " requested changes on its head." },
  not_approved: { word: "Not approved", icon: "circle-x", tone: "danger", head: true, why: (n) => n + " reviewed its head without approving it." },
  unreviewed: { word: "Not reviewed", icon: "circle-x", tone: "danger", head: true, why: (n) => n + " hasn't reviewed its head: ask it for a review." },
  failed: { word: "Failed", icon: "circle-x", tone: "danger", head: true, why: (n) => n + "'s review failed: " },
  cancelled: { word: "Cancelled", icon: "circle-x", tone: "danger", head: true, why: (n) => n + "'s review was cancelled: " },
  not_reviewing: { word: "Doesn't review this branch", icon: "circle-x", tone: "danger", why: (n) => "None of " + n + "'s reviewers takes this branch's pushes." },
  missing: { word: "No such agent", icon: "circle-x", tone: "danger", why: (n) => "No agent of the repository's or its organization's is named " + n + "." },
};
// reviewerState is the state of check c, a required agent's approval, as reviewerCheckStates has it.
export const reviewerState = (c) => reviewerCheckStates[c.reviewerState] || reviewerCheckStates.unreviewed;

// checkShort names an unmet check in a few words, as a merge card's title and a branch row say it.
export function checkShort(b, c) {
  if (c.kind === "annotation") return c.name + (c.status ? " " + annotationStatuses[c.status].word.toLowerCase() : " missing");
  if (c.kind === "linear_history") return "merge commits in its history";
  if (c.kind === "approvals") return c.count + " of " + plural(c.required, "approval");
  if (c.kind === "reviewer") return c.name + " " + reviewerState(c).word.toLowerCase();
  return plural(c.count, "commit") + " behind " + b.base;
}

// reviewingCheck is b's check that waits for a review of its head: a required agent's approval, or approvals that fall
// short, which any approval counts toward.
export const reviewingCheck = (b) => b.checks.find((c) => (c.kind === "reviewer" || c.kind === "approvals") && reviewerCheckStates[c.reviewerState] && reviewerCheckStates[c.reviewerState].pending);

// processingWhat names what keeps b Processing, in a few words.
export function processingWhat(b) {
  const running = b.checks.find((c) => c.kind === "annotation" && (c.status === "pending" || c.status === "in_progress"));
  const reviewing = reviewingCheck(b);
  if (running) return running.name + " " + annotationStatuses[running.status].word.toLowerCase();
  return reviewing ? (reviewing.kind === "reviewer" ? reviewing.name : "review") + " " + reviewerCheckStates[reviewing.reviewerState].word.toLowerCase() : "processing its last push";
}

// mayArchive reports whether the viewer may archive b: with repo.push, and repo.bypass too for a branch main's
// /cobranch.yaml names. main is never archived.
export const mayArchive = (b, can) => b.name !== "main" && can("repo.push") && (!b.requirements || can("repo.bypass"));

// archiveDialog asks before it archives b of the repository at path, at the head the page shows: plainly for a Merged
// or Empty branch, and naming the commits main lacks for any other. It lists the agent tasks of org it finds at work on
// b, which archiving cancels, as Branch · Archive · Tasks at work draws them. A task it can't list, private to another
// or started since, comes back named in the archive's refusal, which the dialog shows as a warning before it asks to
// confirm. Once it is archived, onArchived shows where the page goes: the branch's page shows it archived, the
// repository's branches draw themselves without it.
export async function archiveDialog({ org, path }, b, onArchived) {
  const done = b.status === "merged" || b.status === "empty";
  const lacks = b.ahead ? plural(b.ahead, "commit") + " main lacks" : "commits main may lack";
  const tasks = await tasksAtWork(org, b);
  let cancelTasks = tasks.length > 0;
  const them = tasks.length === 1 ? "it" : "them";
  const el = openDialog({ title: "Archive " + b.name + "?", action: cancelTasks ? "Archive and cancel " + plural(tasks.length, "task") : "Archive branch", danger: true,
    body: [h("p", {}, (done ? "Its commits stay in main's history." : "It has " + lacks + ", which no live branch will hold any more.") +
      " Its environments are torn down, and it moves to the archived branches with its conversation, changes, jobs and deliveries."),
    cancelTasks ? h("p", {}, (tasks.length === 1 ? "An agent task is" : plural(tasks.length, "agent task") + " are") + " at work on it. Archiving it cancels " + them + ":") : null,
    cancelTasks ? h("ul", { class: "branch-tasks" }, tasks.map((t) => h("li", { class: "branch-task" },
      taskLink(org, t, "branch-task-title", "#" + t.number + " " + taskTitle(t)), h("span", { class: "branch-task-agent" }, t.agent.displayName), stateBadge(t.state)))) : null],
    submit: async () => {
      try {
        await archiveBranch(path, b, cancelTasks);
      } catch (err) {
        if (err.code === "branch.tasks_at_work" && !cancelTasks) {
          cancelTasks = true;
          el.querySelector(".dialog-footer .btn-danger").textContent = "Confirm and archive";
          err.tone = "warning";
        }
        throw err;
      }
      onArchived();
    } });
}

// tasksAtWork are the agent tasks of org at work on b that the viewer may see, oldest first, or none when they can't be
// read: the archive's refusal names the rest.
const tasksAtWork = (org, b) => api("GET", "/orgs/" + org.slug + "/tasks?" + new URLSearchParams([["branchID", b.id],
  ["state", "queued"], ["state", "running"], ["state", "waiting"], ["limit", "100"]])).then((page) => page.tasks.reverse(), () => []);

// archiveBranch archives b at the head the page showed, which refuses one that moved since, and cancels the agent tasks
// at work on it with cancelTasks, where without it they refuse it.
export const archiveBranch = (path, b, cancelTasks) => api("DELETE", path + "/branches/" + encodeURIComponent(b.name) + (cancelTasks ? "?cancelTasks=true" : ""),
  undefined, { "If-Match": '"' + b.head + '"' });

// archivePolicyHelp says what becomes of b, merged, unless the person archives it: what the repository's policy does with
// it, or why no policy archives it. offered says the person is offered to archive it, and the sentence then starts with
// Otherwise; to one who may not, it says what happens once merged.
export function archivePolicyHelp(b, offered = true) {
  const after = b.archivePolicy && b.archivePolicy.mergedAfterSeconds;
  if (after) return offered ? "Otherwise the repository's policy archives it " + archiveWait(after) + " after it merges."
    : "Once merged, the repository's policy archives it " + archiveWait(after) + " later, and tears down its environments then.";
  const lead = offered ? "Otherwise" : "Once merged,";
  if (b.archivePolicy) return lead + " it stays: the repository's policy keeps merged branches.";
  return lead + (b.requirements ? " it stays: main's /cobranch.yaml names it under branches, which its policy never archives."
    : " it stays: main's /cobranch.yaml doesn't parse, so no policy archives it.");
}

// archiveWait is a policy's wait of seconds as /cobranch.yaml writes it, in days, or in hours when it isn't whole days.
const archiveWait = (seconds) => seconds % 86400 ? plural(seconds / 3600, "hour") : plural(seconds / 86400, "day");

// broughtByLink links b, the branch that brought a commit, as the Commit row and File · Blame draw it: icon/git-branch
// for a live branch, which links its page, or icon/archive for an archived one, which links its archived page, then its
// name, unless named is false, where a blamed run of one line has room for the icon alone, which then names it to
// assistive technology. It traces a line of code to the conversation and the reviews behind it.
export function broughtByLink(at, b, named = true) {
  const said = "Came in with " + b.name + (b.archived ? ", since archived" : "");
  return h("a", { class: "row-branch", href: b.archived ? at.archived(b.id) : at.branchPage(b.name), "data-nav": "", title: said, "aria-label": named ? null : said },
    icon(b.archived ? "archive" : "git-branch"), named ? b.name : null);
}

// descriptionCard is the Description card of a branch's overview: what b says of itself, as a pull request's
// description does, rendered, with Edit for a viewer who may push to the repository while b is live, which opens Edit
// description and, once saved, onSaved. For that viewer a branch without one says what Edit adds; for any other it has
// no card. Main merges into nothing and has none.
export function descriptionCard(path, b, can, live, onSaved) {
  const d = b.description;
  const editable = live && can("repo.push");
  if (!d || (!d.description && !editable)) return null;
  const edit = editable ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => editDescription(path, b, onSaved) }, icon("pencil"), "Edit") : null;
  return h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Description"), edit),
    h("div", { class: "card-body" }, d.description ? renderedFrame(d.descriptionHTML) : h("p", {}, "No description yet. Edit adds one: what this branch changes and why.")));
}

// editDescription opens Edit description, which replaces b's description with the one it holds, from the version
// the page shows: a change someone made meanwhile refuses it, with the reason.
function editDescription(path, b, onSaved) {
  const description = textarea({ name: "description", rows: 10, maxlength: 65536 });
  description.value = b.description.description;
  openDialog({ title: "Edit description", action: "Save",
    body: [field("Description", markCode(description), "Markdown. What this branch changes and why, for whoever reviews it.")],
    submit: async () => {
      await api("PUT", path + "/branches/" + encodeURIComponent(b.name) + "/description", { description: description.value },
        { "If-Match": '"' + b.description.version + '"' });
      onSaved();
    } });
}
