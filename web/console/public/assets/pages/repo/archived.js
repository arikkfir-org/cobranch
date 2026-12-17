import { commitAnnotations } from "../../lib/annotations.js";
import { api } from "../../lib/api.js";
import { restoreButton } from "../../lib/archived.js";
import { autoMergedFor, autoMergedHow } from "../../lib/automerge.js";
import { branchBadge, descriptionCard } from "../../lib/branches.js";
import { archivedSubject } from "../../lib/chat.js";
import { copyBranchName } from "../../lib/code.js";
import { openDialog } from "../../lib/dialog.js";
import { diffView } from "../../lib/diff.js";
import { h } from "../../lib/dom.js";
import { archivedDeliveries } from "../../lib/environments.js";
import { banner, field, input } from "../../lib/forms.js";
import { fromNow, plural, shortSHA, whenExactly } from "../../lib/format.js";
import { icon } from "../../lib/icons.js";
import { nameCrumb } from "../../lib/layout.js";
import { readTagged } from "../../lib/live.js";
import { visiting } from "../../lib/organization.js";
import { busyUntil } from "../../lib/reads.js";
import { commitReviews } from "../../lib/reviews.js";
import { go } from "../../lib/router.js";
import { branchJobs } from "../../lib/runs.js";
import { base } from "../../lib/state.js";
import { countTabs } from "../../lib/tabs.js";
import { branchTabs, tabShown } from "./branches.js";
import { author as authorPrincipal, principal } from "../../lib/principal.js";

// archived/<id> shows an archived branch's page, as the Branch · Archived screens draw it. Its ID names it, since its
// name is free for another branch; the page lights the repository's Branches tab, as a live branch's does.
export const under = "";
export const view = () => branchTabs[tabShown()].view || "repository.branch";
export const heading = false;
export const accepts = (rest) => rest.length === 1;
// The branch's name takes the last crumb's place once the page has read it, with Copy branch name after it.
export const crumbs = ({ root }) => [{ label: "Branches", href: root + "?state=archived" }, { label: "Archived branch" }];
// The pane shows the conversation the branch had, or the repository's when the branch can't be read.
// visitorsSeeSubject says that a visitor reads an archived branch's chat on its page, as on a live branch's.
export const visitorsSeeSubject = true;
export const subject = ({ org, repo, path, at, rest, can }) => readArchived(path, rest[0]).then(({ data }) => archivedSubject(org, repo, path, at, data, can), () => null);
export default (ctx) => archivedBranch(ctx, ctx.rest[0]);

// readArchived reads the archived branch of id of the repository at path, and its ETag, once for a page and its pane's
// subject: the one that reads second within two seconds takes what the first read, and leaves nothing to take after
// it, so that a page drawn again reads it afresh.
let cachedBranch = null;
function readArchived(path, id) {
  const url = path + "/archived-branches/" + encodeURIComponent(id);
  const cachedRead = cachedBranch && cachedBranch.url === url && Date.now() - cachedBranch.at <= 2000 ? cachedBranch.read : null;
  cachedBranch = cachedRead ? null : { url, at: Date.now(), read: readTagged(url) };
  return cachedRead || cachedBranch.read;
}

// archivedBranch is an archived branch's page: its heading, that it is archived, by whom and when, and its tabs, each
// what the branch's was when it was archived. The things done there are Restore, in its banner for a viewer who may
// push to the repository, and Delete for good, at the end of its Overview for one who manages it: it has no Merge, no
// menu and no review form. It
// follows the branch, and its Jobs and Environment tabs what they show; an ID no archived branch has says so.
async function archivedBranch(ctx, id) {
  let b;
  try {
    const answer = await readArchived(ctx.path, id);
    b = answer.data;
    ctx.follow(ctx.path + "/archived-branches/" + encodeURIComponent(id), answer.tag);
  } catch (err) {
    if (err.status !== 404 && err.status !== 400) throw err;
    return [h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("archive")), h("h1", { class: "empty-title" }, "No such archived branch"),
      h("p", { class: "empty-description" }, "This repository has no archived branch at this address."),
      h("a", { class: "btn", href: ctx.root + "?state=archived", "data-nav": "" }, "Archived branches"))];
  }
  nameCrumb(b.name, copyBranchName(b.name));
  // A branch archived unmerged while the repository had no main has no changes to show.
  const changes = b.merged || !!b.base;
  const tab = changes || tabShown() !== "changes" ? tabShown() : "";
  return [archivedHeader(ctx, b), archivedBanner(ctx, b), archivedTabBar(ctx, b, tab, changes), ...await tabContent(ctx, b, tab)].filter(Boolean);
}

// tabContent is what the archived branch b's tab shows: the annotations and reviews of its head, with Delete for good
// after them for a viewer who manages the repository, its changes with its chat's threads on their lines, the runs it
// had, or the deliveries its environments took.
async function tabContent(ctx, b, tab) {
  const { org, repo, path, at, can, fail } = ctx;
  const nobody = () => false;
  if (tab === "changes") {
    // A visitor reads code only while a live branch reaches it: the API answers 404 for the diff of a head none does.
    const notPublic = visiting(org) ? () => [codeNotPublic()] : null;
    return diffView(path + "/archived-branches/" + b.id + "/diff", at, null, archivedSubject(org, repo, path, at, b, can), null, notPublic);
  }
  if (tab === "jobs") return branchJobs(path, at, b, nobody, fail, ctx.follow);
  // A visitor who can't read the branch's code isn't linked to its commits, which the API answers 404 for.
  if (tab === "environment") return archivedDeliveries(codeShown(org, b) ? ctx : { ...ctx, at: { ...at, commit: null } }, b);
  // A head whose commit can't be read any more leaves the overview to the banner, which names it.
  const commit = await api("GET", path + "/commits/" + b.head).catch(() => null);
  const head = [descriptionCard(path, b, can, false), ...commit ? [commitAnnotations(path, commit, nobody, fail), commitReviews(path, commit, nobody, fail, null)] : []];
  return can("repo.manage") ? [...head, deleteCard(ctx, b)] : head;
}

// codeNotPublic is what a visitor's Files changed tab shows of an archived branch whose head no live branch reaches,
// whose code the API keeps from them.
const codeNotPublic = () => h("section", { class: "card empty-centred" }, h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("lock")),
  h("h2", { class: "empty-title" }, "Its changes aren’t public"),
  h("p", { class: "empty-description" }, "Visitors read the code a live branch reaches, and no live branch reaches this branch’s head any more.")));

// codeShown is whether the viewer reads b's code: a member does, and a visitor only the code a live branch reaches,
// as main does b's head once b merged or held nothing main lacked.
const codeShown = (org, b) => !visiting(org) || b.merged || b.aheadCount === 0;

// deleteCard is the danger card (Card Tone) whose Delete for good opens the dialog that deletes b for good, as the
// organization's Danger zone does for the organization.
const deleteCard = (ctx, b) => h("section", { class: "card card-danger" },
  h("div", { class: "card-row" },
    h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, "Delete this branch for good"),
      h("span", { class: "card-row-meta" }, "Its conversation, its issue link and the Viewed marks on it go. Its commits keep their reviews, annotations and runs.")),
    h("div", { class: "card-row-actions" }, h("button", { class: "btn btn-danger", type: "button", onclick: () => deleteDialog(ctx, b) }, "Delete for good"))));

// deleteDialog asks the viewer to type b's name before it deletes b for good at the head they saw, then opens the
// repository's archived branches. A head that moved meanwhile, or agent tasks that still work on b, show in its banner
// and keep it open.
function deleteDialog({ path, root }, b) {
  const name = input({ name: "confirm", required: true, autocomplete: "off", spellcheck: false });
  const dialog = openDialog({ title: "Delete " + b.name + " for good?", action: "Delete for good", danger: true,
    body: [h("p", {}, "Its conversation, its issue link and the Viewed marks on it go. Its commits are still served by their SHAs, " + shortSHA(b.head) +
      " among them, with their reviews, annotations and runs; its deliveries and its agents’ tasks stay, naming no branch. The audit log keeps a record " +
      "of what was deleted. This can’t be undone."),
    field("Type " + b.name + " to confirm", name)],
    submit: async () => {
      await api("DELETE", path + "/archived-branches/" + encodeURIComponent(b.id), undefined, { "If-Match": `"${b.head}"` });
      go((root + "?state=archived").slice(base.length - 1), true);
    } });
  // The action waits for the name, as typed.
  const confirm = dialog.querySelector(".dialog-footer .btn-danger");
  const check = () => { confirm.disabled = name.value.trim() !== b.name; };
  name.addEventListener("input", check);
  check();
  name.focus();
}

// archivedTabBar is b's tabs (Tab), each a link to its page, Files changed, which a branch with changes to show has,
// with the files its diff changes and Jobs with the runs it had, once counted: at once as they were counted last, and
// until they were counted once, the bar stays hidden, so it draws once, with them (lib/tabs.js countTabs). A count that
// fails to arrive leaves the tab as it was.
function archivedTabBar({ path, at }, b, shownTab, changes) {
  const tabs = Object.entries(branchTabs).filter(([t]) => changes || t !== "changes")
    .map(([t, { label }]) => [t, h("a", { class: "tab", href: at.archived(b.id, t), "data-nav": "", "aria-current": t === shownTab ? "page" : null }, label)]);
  const loads = {
    changes: () => api("GET", path + "/archived-branches/" + b.id + "/diff-counts").then((c) => c.fileCount || null),
    jobs: () => api("GET", path + "/runs?" + new URLSearchParams({ branchID: b.id, limit: "1" })).then((page) => page.total || null),
  };
  const bar = h("nav", { class: "tab-bar", "aria-label": b.name }, tabs.map(([, a]) => a));
  const { settled, reads } = countTabs(tabs.filter(([t]) => loads[t]).map(([t, a]) => [a, loads[t]]));
  busyUntil(bar, settled, reads);
  return bar;
}

// archivedHeader is b's heading: its name, that it is archived, and Merged or Not merged; who merged it into main, or
// for whom it merged by itself, or whose head wanted to merge what, when it was created and the issue it worked on, for
// a viewer who may read issues.
// Copy branch name follows the name.
function archivedHeader({ org, orgCan }, b) {
  const title = h("div", { class: "branch-title" }, icon("archive"), h("h1", {}, b.name), copyBranchName(b.name), h("span", { class: "tag" }, "Archived"),
    b.merged ? branchBadge("merged") : h("span", { class: "tag" }, "Not merged"));
  const commits = b.aheadCount ? plural(b.aheadCount, "commit") : "it";
  const into = [" into ", h("code", {}, "main")];
  const author = b.commit && b.commit.author;
  const merger = b.merge && b.merge.by;
  const holder = autoMergedFor(b);
  let what;
  if (holder) what = ["Merged", ...into, " " + autoMergedHow(b) + ", for ", principal(holder)];
  else if (b.merged) what = [merger ? [principal(merger), " merged it"] : "Merged", ...into];
  else what = [author ? [authorPrincipal(author), " wanted to merge "] : "Wanted to merge ", commits, ...into];
  const issue = b.issue && orgCan("issues.read") ? [" · linked to ", h("a", { href: base + org.slug + "/issues/" + b.issue.identifier, "data-nav": "",
    title: b.issue.title }, b.issue.identifier)] : null;
  return h("header", { class: "page-header branch-header" }, h("div", { class: "page-header-text" }, title,
    h("p", { class: "branch-meta" }, what, " · created ", h("span", { title: whenExactly(b.createdAt) }, fromNow(b.createdAt)), issue)));
}

// archivedBanner says who archived b and when, after its merge or without one, the head it was at, and what became of
// it: for a branch that never merged with commits main lacked, that no branch holds them any more, and so, to a
// visitor, who reads only the code a live branch reaches, that its changes aren't there for them; with Restore, for a
// viewer who may push to the repository.
function archivedBanner({ org, path, at, can }, b) {
  const by = b.archivedBy ? [" by ", principal(b.archivedBy)] : "";
  const reached = b.merged || b.aheadCount === 0;
  const lost = reached ? "." : ", and " + (b.aheadCount ? "its " + plural(b.aheadCount, "commit") + (b.aheadCount === 1 ? " is" : " are") : "the commits main lacked are") + " on no branch.";
  const kept = codeShown(org, b) ? "its conversation, changes, jobs and deliveries" : "its conversation, jobs and deliveries";
  return banner(b.merged ? "info" : "warning", ["Archived", by, " " + fromNow(b.archivedAt) + (b.merged ? ", after it merged" : ", without merging")],
    "Its head was " + shortSHA(b.head) + lost + " It is no longer a Git ref and its environments are torn down; " + kept + " stay here.",
    can("repo.push") ? restoreButton(path, at, b) : null);
}
