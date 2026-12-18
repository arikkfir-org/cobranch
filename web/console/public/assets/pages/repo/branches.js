import { annotationStatuses, commitAnnotations } from "../../lib/annotations.js";
import { api, apiPage } from "../../lib/api.js";
import { archivedNamed } from "../../lib/archived.js";
import { autoMergeMethods, autoMergeOffParts, autoMergedFor, autoMergedHow, mergeMethods, methodWords } from "../../lib/automerge.js";
import { branchBadge, branchStatuses, archiveBranch, archiveDialog, archivePolicyHelp, checkShort, descriptionCard, mayArchive, processingWhat, reviewingCheck } from "../../lib/branches.js";
import { branchSubject } from "../../lib/chat.js";
import { copyBranchName } from "../../lib/code.js";
import { dialog } from "../../lib/dialog.js";
import { diffView } from "../../lib/diff.js";
import { h } from "../../lib/dom.js";
import { banner, checkbox, field, input } from "../../lib/forms.js";
import { environmentsOf } from "../../lib/environments.js";
import { fromNow, plural, shortSHA, whenExactly } from "../../lib/format.js";
import { commitListRow } from "../../lib/history.js";
import { icon } from "../../lib/icons.js";
import { issueBadge } from "../../lib/issues.js";
import { readTagged } from "../../lib/live.js";
import { popover } from "../../lib/menu.js";
import { candidateAnnotations, candidateWords, ejectedWhy, mergeQueueOf, newestRuns, ordinal, queueStanding } from "../../lib/mergequeue.js";
import { visiting } from "../../lib/organization.js";
import { busyUntil } from "../../lib/reads.js";
import { adviceFrom, openTask, pendingWhy, requiredReviewers, reviewerStanding, reviewerState, reviewerStates, reviewersOf } from "../../lib/reviewerdata.js";
import { commitReviews, reviewDrafting } from "../../lib/reviews.js";
import { go, render } from "../../lib/router.js";
import { branchJobs } from "../../lib/runs.js";
import { base, me, setCarried } from "../../lib/state.js";
import { countTabs } from "../../lib/tabs.js";
import { mergeCard, repositoryBranches } from "./index.js";
import { author as authorPrincipal, principal } from "../../lib/principal.js";

// branches/ shows a branch's page, and the repository's branches without a name: their address before they became
// the repository's first tab (index.js), which they light.
export const under = "";
export const view = (rest) => rest.length ? branchView() : "repository.branches";
// A branch's page has a heading of its own, and the pane shows its conversation.
export const heading = (rest) => !rest.length;
// A branch's page names the branch last in the breadcrumbs, with Copy branch name after it.
export const crumbs = ({ root, rest }) => rest.length ? [{ label: "Branches", href: root }, { label: rest.join("/"), copyButton: copyBranchName(rest.join("/")) }]
  : [{ label: "Branches" }];
// visitorsSeeSubject says that a visitor reads a branch's chat on its page, as anyone who reads the repository does.
export const visitorsSeeSubject = true;
export const subject = ({ org, repo, path, at, rest, can }) => rest.length ? branchSubject(org, repo, path, at, rest.join("/"), can) : null;
export default (ctx) => ctx.rest.length ? repositoryBranch(ctx, ctx.rest.join("/")) : repositoryBranches(ctx);

// branchTabs are a branch's tabs, by the name its page's tab= names: what it is and would merge, then its changes,
// the runs of its head and its environments; each counts as the page view it names. The default branch merges
// nothing, so it has no changes. An archived branch's page has them too (archived.js).
export const branchTabs = {
  "": { label: "Overview", view: "repository.branch" },
  changes: { label: "Files changed", view: "repository.changes" },
  jobs: { label: "Jobs", view: "repository.runs" },
  environment: { label: "Environment", view: "repository.environments" },
};
// tabShown is the branch's tab the page's address names, its overview when it names none it has.
export const tabShown = () => {
  const tab = new URLSearchParams(location.search).get("tab") || "";
  return Object.hasOwn(branchTabs, tab) ? tab : "";
};
const branchView = () => branchTabs[tabShown()].view;

// repositoryBranch is a branch's page: its heading, with Merge and its menu for a viewer who may; how its merge
// stands, requirement by requirement; and its tabs. A name no live branch has opens the page of the branch archived last
// under it, or says there is none. It follows
// the branch, whose answer holds its head's annotations and reviews, and its Jobs tab the runs it shows.
async function repositoryBranch(ctx, name) {
  let b;
  try {
    const answer = await readTagged(ctx.path + "/branches/" + encodeURIComponent(name));
    b = answer.data;
    ctx.follow(ctx.path + "/branches/" + encodeURIComponent(name), answer.tag);
  } catch (err) {
    if (err.status !== 404) throw err;
    return noLiveBranch(ctx, name);
  }
  const tab = b.base || tabShown() !== "changes" ? tabShown() : "";
  // The base's requirements, which b's checks stand against: b's own are those of merges into it.
  const base = b.base && checking.includes(b.status) ? await api("GET", ctx.path + "/branches/" + encodeURIComponent(b.base)).catch(() => null) : null;
  const required = base && base.requirements;
  // b's environments, which its header opens when exactly one of them has an address, and its Environment tab draws
  // and follows.
  const envs = { path: ctx.path + "/environments?" + new URLSearchParams({ branch: b.name }) };
  envs.read = readTagged(envs.path);
  return [branchHeader(ctx, b, envs.read.then((r) => r.data.environments), required), settingsError(b),
    b.status ? mergeStatus(ctx, b, tab, required, await queueParts(ctx, b, required)) : null,
    branchTabBar(ctx, b, tab), ...await tabContent(ctx, b, tab, envs)].filter(Boolean);
}

// tabContent is what b's tab shows: its overview, with the agents reviewing its head, its changes with its chat's
// threads on their lines and the reviews of its head, the runs of its head and the jobs it starts by hand, or its
// environments.
async function tabContent(ctx, b, tab, envs) {
  const { org, repo, path, at, can, fail } = ctx;
  if (tab === "changes") {
    const drafting = reviewDrafting(path, b, can);
    const branch = path + "/branches/" + encodeURIComponent(b.name);
    // Only a signed-in viewer keeps Viewed marks.
    return [...await diffView(branch + "/diff", at, drafting, branchSubject(org, repo, path, at, b.name, can), me ? branch + "/viewed" : null),
      b.commit ? commitReviews(path, b.commit, can, fail, drafting) : null];
  }
  if (tab === "jobs") return branchJobs(path, at, b, can, fail, ctx.follow);
  if (tab === "environment") {
    const { data, tag } = await envs.read;
    ctx.follow(envs.path, tag);
    return environmentsOf(ctx, b, data.environments);
  }
  const annotations = b.commit ? commitAnnotations(path, b.commit, can, fail, await annotationPages(ctx, b, envs)) : null;
  if (!b.status) return [await recentCommits(ctx, b), mergeCard(ctx, b), annotations];
  return [descriptionCard(path, b, can, true, render), b.status === "merged" ? null : await branchCommits(ctx, b), annotations, reviewersCard(ctx, b),
    b.commit ? commitReviews(path, b.commit, can, fail, reviewDrafting(path, b, can)) : null];
}

// reviewersCard is Reviewers: each person and agent reviewing b's head, a row each (Pattern/Reviewer row), with how
// they stand, Required for one whose approval b's base requires, and, for an agent and a viewer who may push, Start
// review for a task that waits for a member or a required agent that hasn't reviewed the head, or Review again once it
// has; null when nobody reviews it.
function reviewersCard({ org, path, can, fail }, b) {
  const reviewers = reviewersOf(b);
  if (!reviewers.length || !b.commit) return null;
  const required = requiredReviewers(b);
  const sha = shortSHA(b.head);
  const ask = (username, button) => {
    button.disabled = true;
    api("POST", path + "/branches/" + encodeURIComponent(b.name) + "/review", { agent: username })
      .then(render, (err) => { button.disabled = false; fail(err); });
  };
  const row = (item) => {
    const s = reviewerStanding(item, b.commit.reviews, sha);
    const label = !item.agent || !item.username ? null : s.waiting ? "Start review" : s.open ? null : "Review again";
    return h("li", { class: "reviewer-row" }, h("span", { class: "tone-" + s.tone }, icon(s.icon)),
      principal({ ...item.reviewer, username: item.username }, { agent: item.agent, org }), required.has(item.reviewer.id) ? h("span", { class: "tag" }, "Required") : null,
      h("span", { class: "reviewer-row-detail" }, s.words, item.task ? [" · ", reviewTaskLink(org, item.task)] : null),
      label && can("repo.push") ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: (e) => ask(item.username, e.currentTarget) }, label) : null);
  };
  return h("section", { class: "card", id: "reviewers" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Reviewers"), h("code", { class: "card-meta" }, "on " + sha)),
    h("ul", { class: "list" }, reviewers.map(row)));
}

// annotationPages answers the Console's page of each annotation on b's head that has one: a job's latest run there, or
// the environment of b whose target set it. What fails to arrive leaves those names to their links.
async function annotationPages({ path, at }, b, envs) {
  const [runs, environments] = await Promise.all([
    api("GET", path + "/runs?" + new URLSearchParams({ sha: b.commit.sha, limit: "100" })).then((p) => p.runs, () => []),
    envs.read.then((r) => r.data.environments, () => [])]);
  const pages = new Map();
  for (const [jobID, r] of newestRuns(runs)) pages.set(jobID, at.run(r.number));
  for (const e of environments) if (e.target && !pages.has(e.target.id)) pages.set(e.target.id, at.environment(e.id));
  return (a) => (a.principal && pages.get(a.principal.id)) || null;
}

// branchTabBar is b's tabs (Tab), each a link to its page, Files changed with the files its diff changes and Jobs with
// the runs of its head, once counted: at once as they were counted last, and until they were counted once, the bar
// stays hidden, so it draws once, with them (lib/tabs.js countTabs). A count that fails to arrive leaves the tab as it
// was.
function branchTabBar({ path, at }, b, shownTab) {
  const tabs = Object.entries(branchTabs).filter(([t]) => b.base || t !== "changes")
    .map(([t, { label }]) => [t, h("a", { class: "tab", href: at.branchPage(b.name, t), "data-nav": "", "aria-current": t === shownTab ? "page" : null }, label)]);
  const loads = {
    changes: () => api("GET", path + "/branches/" + encodeURIComponent(b.name) + "/diff-counts").then((c) => c.fileCount || null),
    jobs: () => api("GET", path + "/runs?" + new URLSearchParams({ sha: b.head, limit: "1" })).then((page) => page.total || null),
  };
  const bar = h("nav", { class: "tab-bar", "aria-label": b.name }, tabs.map(([, a]) => a));
  const { settled, reads } = countTabs(tabs.filter(([t]) => loads[t]).map(([t, a]) => [a, loads[t]]));
  busyUntil(bar, settled, reads);
  return bar;
}

// branchHeader is b's heading: its name and status, who wants to merge what into its base, when it was created and the
// issue it works on; and Environment, which opens the address of its one environment that has one, then Merge when
// ready, Merge and the branch's menu, for a viewer who may use them: a member, since a visitor reaches its history from
// its commits. Merge when ready shows while b is Processing or Blocked and its auto-merge is off; required is its
// base's requirements, when they could be read, which decide how it may merge.
// While the base requires its merge queue, Add to merge queue takes the place of Merge when ready and Merge, until b is
// in the queue.
// Copy branch name follows the name.
function branchHeader(ctx, b, envs, required) {
  const title = h("div", { class: "branch-title" }, icon("git-branch"), h("h1", {}, b.name), copyBranchName(b.name),
    b.status ? branchBadge(b.status) : h("span", { class: "tag" }, "Default branch"));
  const queue = mergeQueueOf(required);
  const whenReady = !queue && mayMerge(ctx, b) && !b.autoMerge && (b.status === "processing" || b.status === "blocked")
    ? h("button", { class: "btn", type: "button", onclick: () => autoMergeDialog(ctx, b, required) }, icon("clock"), "Merge when ready") : null;
  const merge = !mayMerge(ctx, b) ? null : queue ? (!b.autoMerge && checking.includes(b.status) ? addToQueue(ctx, b) : null)
    : h("button", { class: "btn btn-primary", type: "button", disabled: b.status !== "ready",
      title: b.status === "ready" ? null : "It merges once it is Ready", onclick: () => mergeDialog(ctx, b) }, icon("git-merge"), "Merge");
  const more = visiting(ctx.org) ? null : h("button", { class: "icon-btn", type: "button", "aria-haspopup": "menu", "aria-label": "More", title: "More" }, icon("ellipsis"));
  if (more) more.onclick = () => branchMenu(more, ctx, b, queue);
  const actions = h("div", { class: "page-header-actions" }, whenReady, merge, more);
  // Environments that fail to arrive leave the header without the button.
  envs.then((list) => {
    const open = list.filter((e) => e.url);
    if (open.length === 1) actions.prepend(h("a", { class: "btn", href: open[0].url, target: "_blank", rel: "noopener", title: "Open " + open[0].url }, "Environment", icon("external-link")));
  }, () => {});
  return h("header", { class: "page-header branch-header" }, h("div", { class: "page-header-text" }, title, h("p", { class: "branch-meta" }, branchMeta(ctx, b))), actions);
}

// addToQueue is Add to merge queue, which turns b's auto-merge on for the viewer. That puts b in its base's merge queue
// once b is Ready. It turns on only an auto-merge that is off (If-None-Match), as Merge when ready does.
function addToQueue({ path, fail }, b) {
  const button = h("button", { class: "btn btn-primary", type: "button", title: b.status === "ready" ? null : "It joins the queue once it is Ready" },
    icon("list-plus"), "Add to merge queue");
  button.onclick = () => {
    button.disabled = true;
    api("PUT", path + "/branches/" + encodeURIComponent(b.name) + "/auto-merge", {}, { "If-None-Match": "*" })
      .then(render, (err) => { button.disabled = false; fail(err); });
  };
  return button;
}

// branchMeta is the line under b's name: whose head it is and what it would merge, or what it is, when it was created,
// and the issue it works on, for a viewer who may read issues: the organization's, or the repository's, as a visitor.
function branchMeta({ org, at, can, orgCan }, b) {
  const author = b.commit && b.commit.author;
  const who = author ? [authorPrincipal(author)] : [];
  const into = [" into ", h("code", {}, b.base)];
  const head = h("a", { href: at.commit(b.head), "data-nav": "" }, h("code", {}, shortSHA(b.head)));
  const holder = autoMergedFor(b);
  let what;
  if (!b.status) what = [...who, author ? " pushed " : "At ", head, " · updated ", fromNow(b.updatedAt)];
  else if (b.status === "merged") what = ["Merged", ...into, holder ? [" " + autoMergedHow(b) + ", for ", principal(holder)] : b.merge && b.merge.by ? [" by ", principal(b.merge.by)] : "", " ",
    fromNow(b.merge ? b.merge.at : b.updatedAt)];
  else if (b.ahead === undefined) what = [...who, " pushed ", head, "; Cobranch is working out what it would merge", ...into];
  else if (!b.ahead) what = ["Nothing to merge: every commit of it is in ", h("code", {}, b.base), " already"];
  else what = [...who, " wants to merge ", plural(b.ahead, "commit"), ...into];
  const issue = b.issue && (orgCan("issues.read") || can("issues.read")) ? [" · linked to ", h("a", { href: base + org.slug + "/issues/" + b.issue.identifier, "data-nav": "",
    title: b.issue.title }, b.issue.identifier)] : null;
  return [...what, b.status ? [" · created ", h("span", { title: whenExactly(b.createdAt) }, fromNow(b.createdAt))] : null, issue];
}

// settingsError says why the /cobranch.yaml at b's head doesn't parse, and that its jobs run nothing until it does;
// null when it parses.
function settingsError(b) {
  if (!b.settingsError) return null;
  return h("div", { class: "banner banner-danger", role: "alert" }, icon("octagon-alert"), h("div", { class: "banner-text" },
    h("strong", { class: "banner-title" }, "/cobranch.yaml doesn't parse at " + shortSHA(b.head)), h("p", {}, "Its jobs run nothing at this head until it does:"),
    h("pre", { class: "settings-error" }, b.settingsError)));
}

// The tone of each branch status's merge card: Merged and Empty have nothing left to hold them back.
const statusTones = { blocked: "danger", processing: "info", ready: "success", empty: "neutral", merged: "neutral" };

// checking are the statuses whose merge requirements a branch's page lists, as its checks stand against them.
const checking = ["blocked", "processing", "ready"];

// mergeStatus is how b's merge stands: why it is Blocked or Processing, or that it is Ready, Empty or Merged, over
// each of its merge requirements as its status last worked them out, and its auto-merge, which an Empty branch shows
// too, since it stays on until someone turns it off, as the Branch screen draws them. tab is the tab shown, whose
// sections its action may link. required is the base's requirements. When they ask for a merge queue, the queue's rows
// replace the auto-merge row. parts is what queueParts read about the queue.
function mergeStatus(ctx, b, tab, required, parts) {
  const s = branchStatuses[b.status];
  const queue = mergeQueueOf(required);
  // A visitor reads no auto-merge, so the queue's next step for b isn't theirs to see.
  const [title, message, action] = statusReason(ctx, b, tab, visiting(ctx.org) ? null : queue);
  const last = queue ? queueRows(ctx, b, required, parts) : autoMergeRow(ctx, b);
  const rows = (checking.includes(b.status) ? [...checkRows(ctx, b, queue), last]
    : b.status === "empty" ? [last] : []).filter(Boolean);
  return h("section", { class: "card merge-status tone-" + statusTones[b.status] },
    h("div", { class: "merge-status-reason" }, icon(s.icon), h("div", { class: "banner-text" }, h("strong", { class: "banner-title" }, title),
      message ? h("p", {}, message) : null), action),
    rows.length ? h("ul", { class: "list" }, rows) : null);
}

// statusReason is the title of b's merge card, the sentence beneath it, and the link to what it names, if any: the
// reviews on the Overview and Files changed tabs, the annotations on the Overview, which alone show them. Where the base
// requires a merge queue, a Ready branch's sentence says what the queue does with it next.
function statusReason({ at }, b, tab, queue) {
  const s = branchStatuses[b.status];
  const go = (href, label) => h("a", { class: "btn btn-ghost btn-sm", href, "data-nav": href.startsWith("#") ? null : "" }, label);
  if (b.status === "merged") {
    const holder = autoMergedFor(b);
    return ["Merged into " + b.base, [holder ? [autoMergedHow(b).replace(/^./, (c) => c.toUpperCase()) + ", for ", principal(holder)] : ["By ", b.merge && b.merge.by ? principal(b.merge.by) : "a principal since gone"], " · ",
      b.merge ? whenExactly(b.merge.at) : whenExactly(b.updatedAt), ". Archive the branch to tear down its environments."], go(at.history(b.base), "History")];
  }
  if (b.status === "empty") return ["Nothing to merge", ["Every commit of it is in ", h("code", {}, b.base), " already."], null];
  if (b.status === "ready") return ["Ready to merge", ["It meets every requirement of ", h("code", {}, b.base), " at ", shortSHA(b.head), ".",
    queue ? " " + queueNext(b) : null], null];
  const c = b.status === "blocked" ? b.checks.find((c) => !c.met) : null;
  if (b.status === "processing" || !c) return [s.word + ": " + processingWhat(b), [whyNot(b), " Every push checks the branch again."], null];
  // A required reviewer that doesn't review the branch, can't approve it or whose username no one has, has no review to
  // view.
  const reviewed = c.kind === "approvals" || (c.kind === "reviewer" && !["not_reviewing", "missing", "cannot_approve"].includes(c.reviewerState));
  const action = reviewed && (tab === "" || tab === "changes") ? go("#reviews", "View reviews")
    : c.kind === "annotation" && tab === "" ? go("#annotations", "View annotations") : null;
  return [s.word + ": " + checkShort(b, c), [whyNot(b), " Every push checks the branch again."], action];
}

// checkRows are b's merge requirements as check rows: its required annotations together, then its approvals, each
// required reviewer's approval, a person's or an agent's, by username, the change requests that are only advice, being
// up to date with its base and linear history, each with how it stands on b's head. An agent's review that its
// approvals or its approval wait for links its task. queue is the base's merge queue, if it requires one. Then being up
// to date isn't required, and a row says that the queue brings in the base's newer commits.
function checkRows({ org }, b, queue) {
  const sha = shortSHA(b.head);
  const on = " on " + sha;
  const of = (kind) => b.checks.filter((c) => c.kind === kind);
  const taskOf = (agentID) => (b.reviewTasks || []).find((t) => t.agent.id === agentID);
  const rows = [];
  const annotations = of("annotation");
  if (annotations.length) {
    const failing = annotations.find((c) => c.status === "failed") || annotations.find((c) => !c.status) || annotations.find((c) => !c.met);
    const s = failing && failing.status ? annotationStatuses[failing.status] : null;
    rows.push(failing ? checkRow(s ? s.icon : "circle-x", s ? s.tone : "danger", "Required annotations pass", failing.name + " " + (s ? s.word.toLowerCase() : "missing") + on)
      : checkRow("circle-check", "success", "Required annotations pass", plural(annotations.length, "annotation") + " successful" + on));
  }
  const approvals = of("approvals")[0];
  if (approvals) {
    const s = reviewerStates[approvals.reviewerState];
    const t = s && s.pending ? openTask(b, approvals) : null;
    const reviewing = s && s.pending ? [" · ", s.short(t ? t.agent.displayName : "an agent"), t ? [" · ", reviewTaskLink(org, t)] : null] : null;
    rows.push(checkRow(...(reviewing ? [s.icon, s.tone] : met(approvals)), "At least " + plural(approvals.required, "approval"),
      [approvals.count + " of " + approvals.required + on, reviewing]));
  }
  for (const c of of("reviewer")) {
    const s = reviewerState(c.reviewerState);
    const t = c.reviewerKind === "agent" ? taskOf(c.principalID) : null;
    rows.push(checkRow(s.icon, s.tone, c.name + " approves", [s.detail(sha, c.reason), t ? [" · ", reviewTaskLink(org, t)] : null]));
  }
  for (const reviewer of adviceFrom(b, b.commit ? b.commit.reviews : [])) {
    rows.push(checkRow("message-square", "neutral", [principal(reviewer), " requested changes"], "Advice: not a required reviewer"));
  }
  if (queue) rows.push(checkRow("list-ordered", "info", "Merges through the queue", b.behind ? "The queue brings in " + b.base + "'s " + plural(b.behind, "newer commit")
    : b.behind === 0 ? "Up to date with " + b.base : "The queue brings in " + b.base + "'s newest commits"));
  for (const c of of("up_to_date")) rows.push(checkRow(...met(c), ["Up to date with ", h("code", {}, b.base)], plural(c.count, "commit") + " behind"));
  const linear = of("linear_history")[0];
  rows.push(linear ? checkRow(...met(linear), "Linear history", linear.met ? "No merge commits" : linear.count ? plural(linear.count, "merge commit") : "Not worked out yet")
    : checkRow("circle", "neutral", "Linear history", "Not required"));
  return rows;
}
const met = (c) => c.met ? ["circle-check", "success"] : ["circle-x", "danger"];

// autoMergeRow is b's auto-merge as the last row of its merge card: while it is on, for whom it merges by itself once
// Ready, how and since when, with Turn off for a viewer who may merge b; once it went off, why and when; null when it
// was never on, or went off for a reason this Console doesn't know.
function autoMergeRow(ctx, b) {
  const a = b.autoMerge;
  if (a) {
    const off = mayMerge(ctx, b) ? h("button", { class: "btn btn-sm", type: "button", onclick: (e) => turnOffAutoMerge(ctx, b, e.currentTarget) }, "Turn off") : null;
    return checkRow("git-merge", "info", ["Merges by itself once Ready, for ", principal(a.holder)],
      h("span", { title: whenExactly(a.since) }, (a.method ? methodWords[a.method] : "As " + b.base + " allows") + " · turned on " + fromNow(a.since)), off);
  }
  const why = b.autoMergeEnded && autoMergeOffParts(b.autoMergeEnded, (p) => principal(p));
  return why ? checkRow("circle-slash", "neutral", ["Auto-merge went off: ", why], h("span", { title: whenExactly(b.autoMergeEnded.at) }, fromNow(b.autoMergeEnded.at))) : null;
}

// queueNext says what the merge queue does next with a Ready branch b. The queue tests it now, or merges it when its
// turn comes. If b isn't in the queue, the sentence asks to add it.
function queueNext(b) {
  const standing = queueStanding(b);
  if (standing === "tested") return "The merge queue is testing it with " + b.base + " now.";
  return standing ? "The merge queue merges it when its turn comes." : "Add it to the merge queue to merge it.";
}

// queueParts reads what b's merge card needs to know about the merge queue. required is the base's requirements. While
// the queue tests b, it reads the candidate, and the page follows the queue so that the annotations stay current. It
// also reads the newest run of each job at the candidate's commit, and the candidate's environments by target. The
// annotation rows link to them. After the queue ejected b, it reads the run of the annotation that failed. It answers
// null when none of this applies. A read that fails is left out.
async function queueParts({ path, follow }, b, required) {
  if (!mergeQueueOf(required)) return null;
  const runsAt = (sha) => api("GET", path + "/runs?" + new URLSearchParams({ sha, limit: "100" })).then((p) => p.runs, () => []);
  if (queueStanding(b) === "tested") {
    const answer = await readTagged(path + "/merge-queue").catch(() => null);
    if (!answer) return null;
    follow(path + "/merge-queue", answer.tag);
    const candidate = answer.data.candidate;
    if (!candidate || candidate.queued !== b.name) return null;
    const [runs, environments] = await Promise.all([runsAt(candidate.commit),
      api("GET", path + "/environments?" + new URLSearchParams({ branch: candidate.branch })).then((d) => d.environments, () => [])]);
    return { candidate, runs: newestRuns(runs), environments: new Map(environments.map((e) => [e.target.id, e])) };
  }
  const ended = !b.autoMerge && b.autoMergeEnded;
  if (!ended || ended.reason !== "ejected" || !ended.candidate || !ended.annotation) return null;
  const failedRun = (await runsAt(ended.candidate.commit)).find((r) => r.job.displayName === ended.annotation);
  return failedRun ? { failedRun } : null;
}

// queueRows are the last rows of b's merge card while its base requires a merge queue, as the Branch · Merge queue
// screens draw them. While b waits to be Ready, or waits its turn, one row says so and for whom. While the queue tests
// b, one row names the candidate, and a row under it shows each of the candidate's annotations. These rows have Remove
// from queue for a viewer who may merge b. After the queue ejected b, a row says why, with View run when the page knows
// the failed run. After b left the queue another way, a row says how. It is null when b was never in the queue.
// required is the base's requirements, and parts is what queueParts read.
function queueRows(ctx, b, required, parts) {
  const a = b.autoMerge;
  const remove = a && mayMerge(ctx, b) ? h("button", { class: "btn btn-sm", type: "button", onclick: (e) => turnOffAutoMerge(ctx, b, e.currentTarget) },
    "Remove from queue") : null;
  const added = a ? h("span", { title: whenExactly(a.since) }, "Added " + fromNow(a.since)) : null;
  const standing = queueStanding(b);
  if (standing === "waiting") return checkRow("clock", "neutral", ["Joins the merge queue once Ready, for ", principal(a.holder)], added, remove);
  if (standing === "queued") return checkRow("list-ordered", "info", ["In the merge queue, " + ordinal(a.queue.position) + ", for ", principal(a.holder)], added, remove);
  if (standing === "tested") {
    const c = a.queue.candidate;
    return [checkRow("loader-circle", "info", ["Being tested as " + candidateWords(c) + ", for ", principal(a.holder)],
      h("span", { title: whenExactly(c.since) }, "Built " + fromNow(c.since) + " with " + b.base + " at " + shortSHA(c.base)), remove),
    parts && parts.candidate ? candidateRows(ctx, required, parts) : null];
  }
  const ended = b.autoMergeEnded;
  if (!ended) return null;
  const when = h("span", { title: whenExactly(ended.at) }, fromNow(ended.at));
  if (ended.reason === "ejected") {
    const run = parts && parts.failedRun ? h("a", { class: "btn btn-ghost btn-sm", href: ctx.at.run(parts.failedRun.number), "data-nav": "" }, "View run") : null;
    return checkRow("list-x", "danger", "Left the merge queue: " + ejectedWhy(ended), when, run);
  }
  const why = ended.reason === "turned_off" ? [ended.by ? principal(ended.by) : "someone since gone", " removed it"] : autoMergeOffParts(ended, (p) => principal(p));
  return why ? checkRow("circle-slash", "neutral", ["Left the merge queue: ", why], when) : null;
}

// candidateRows show the annotations on the candidate, a row each, under the row that names the candidate. The
// annotations that the base requires come first. Each row says whether the base requires it and how it stands. A
// required annotation that isn't posted yet hasn't started. Each name links its run or its environment, when the page
// knows it. required is the base's requirements.
function candidateRows({ at }, required, { candidate, runs, environments }) {
  return candidateAnnotations(candidate.annotations || [], required.annotations || []).map(({ annotation: a, required: isRequired }) => {
    const s = a.status ? annotationStatuses[a.status] : null;
    const run = a.principal ? runs.get(a.principal.id) : null;
    const env = a.principal ? environments.get(a.principal.id) : null;
    const href = run ? at.run(run.number) : env ? at.environment(env.id) : null;
    const row = checkRow(s ? s.icon : "circle", s ? s.tone : "neutral", href ? h("a", { href, "data-nav": "" }, a.name) : a.name,
      [isRequired ? "Required" : "Not required", s ? s.word : "Not started", run ? "run #" + run.number : null].filter(Boolean).join(" · "));
    row.classList.add("check-row-candidate");
    return row;
  });
}

// turnOffAutoMerge turns b's auto-merge off from button, at the version the page shows: one turned on again since
// stays on, and the page, drawn again as the branch changes, shows it.
function turnOffAutoMerge({ path, fail }, b, button) {
  button.disabled = true;
  api("DELETE", path + "/branches/" + encodeURIComponent(b.name) + "/auto-merge", undefined, { "If-Match": '"' + b.autoMerge.version + '"' })
    .then(render, (err) => { button.disabled = false; fail(err); });
}
// reviewTaskLink links an agent's review task.
const reviewTaskLink = (org, t) => h("a", { href: base + org.slug + "/tasks/" + t.taskNumber, "data-nav": "" }, "task #" + t.taskNumber);
// checkRow is one requirement of a branch's merge (Check row, until the Patterns page draws it): an icon in its tone,
// what is required, and how it stands; and an action, when it has one.
const checkRow = (iconName, tone, label, detail, action = null) => h("li", { class: "check-row" }, h("span", { class: "tone-" + tone }, icon(iconName)),
  h("span", { class: "check-row-label" }, label), h("span", { class: "check-row-detail" }, detail), action);

// whyNot says, in a sentence, what holds b back when it is Blocked or Processing: the first requirement it fails, or
// what it waits for.
function whyNot(b) {
  if (b.status === "processing") {
    const running = b.checks.find((c) => c.kind === "annotation" && (c.status === "pending" || c.status === "in_progress"));
    const reviewing = reviewingCheck(b);
    if (running) return running.name + " is " + annotationStatuses[running.status].word.toLowerCase() + " on " + shortSHA(b.head) + ".";
    if (!reviewing) return "Cobranch is processing the push that last moved it.";
    return reviewing.kind === "reviewer" ? reviewerState(reviewing.reviewerState).why(reviewing.name, shortSHA(b.head))
      : pendingWhy(reviewing, openTask(b, reviewing), shortSHA(b.head));
  }
  const c = b.checks.find((c) => !c.met);
  if (!c) return "Cobranch works its requirements out once it has processed the push that last moved it.";
  if (c.kind === "annotation") return c.name + (c.status === "failed" ? " failed on " : " isn't Successful on ") + shortSHA(b.head) + ".";
  if (c.kind === "linear_history") return b.base + " requires linear history, and " + (c.count ? plural(c.count, "merge commit") + " are" : "a merge commit is") + " among its commits.";
  if (c.kind === "approvals") return b.base + " requires " + plural(c.required, "approval") + " of its head, and it has " + (c.count || "none") + ".";
  if (c.kind === "reviewer") return reviewerState(c.reviewerState).why(c.name, shortSHA(b.head), c.reason);
  return "It is " + plural(c.count, "commit") + " behind " + b.base + ": bring it up to date.";
}

// branchCommits is the card of the commits b would merge: the first of its first-parent history, as many as it is
// ahead of its base, which are exactly those while none of them is a merge; at most a page of them.
async function branchCommits({ path, at }, b) {
  const card = h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Commits"),
    b.ahead === undefined ? null : h("span", { class: "card-meta" }, b.ahead + " ahead of " + b.base + (b.behind ? " · " + b.behind + " behind" : ""))));
  if (!b.ahead) {
    card.append(h("div", { class: "card-body" }, h("p", { class: "muted" }, b.ahead === 0 ? "None to merge."
      : "Cobranch counts them once it has processed the push that last moved the branch.")));
    return card;
  }
  const limit = Math.min(b.ahead, 100);
  const page = await apiPage(path + "/commits?" + new URLSearchParams({ branch: b.name, limit }));
  card.append(h("ul", { class: "list" }, page.data.commits.map(commitListRow(at, b.name))));
  if (b.ahead > limit) card.append(h("div", { class: "card-body" }, h("a", { class: "btn btn-sm", href: at.history(b.name), "data-nav": "" }, "All its history")));
  return card;
}

// recentCommits is the card of the default branch's newest commits, with a link to all its history.
async function recentCommits({ path, at }, b) {
  const page = await apiPage(path + "/commits?" + new URLSearchParams({ branch: b.name, limit: 10 }));
  return h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Commits"),
    h("a", { class: "card-meta", href: at.history(b.name), "data-nav": "" }, "History")),
  h("ul", { class: "list" }, page.data.commits.map(commitListRow(at, b.name))));
}

// noLiveBranch is what a name no live branch has shows: the page of the branch archived last under it, which it opens
// in its place, on the tab the address names, or that the repository has had none.
async function noLiveBranch({ path, at, root }, name) {
  const archived = await archivedNamed(path, name);
  if (archived) {
    go(at.archived(archived.id, tabShown()).slice(base.length - 1), true);
    return [];
  }
  return [h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("git-branch")), h("h1", { class: "empty-title" }, "No branch " + name),
    h("p", { class: "empty-description" }, "No branch of this repository has had that name."), h("a", { class: "btn", href: root, "data-nav": "" }, "Branches"))];
}

// mayMerge reports whether the viewer may merge b, Ready, into its base: with repo.merge, while it has commits to merge.
const mayMerge = ({ can }, b) => b.base && b.status !== "merged" && can("repo.merge");

// branchMenu opens b's menu (Branch more-menu) under anchor: a link to an issue, for a viewer who may link one; its
// history; Merge anyway, for one who may bypass its requirements; and Archive branch. While the base requires a merge
// queue (queue), Merge now, skipping the queue replaces Merge anyway. It shows to the same viewers, whatever b's status.
function branchMenu(anchor, ctx, b, queue) {
  const { at, can, orgCan } = ctx;
  const item = (iconName, label, act, danger) => h("button", { class: "menu-item" + (danger ? " menu-item-danger" : ""), type: "button", role: "menuitem", onclick: act },
    icon(iconName), h("span", {}, label));
  const live = b.base && b.status !== "merged";
  const bypass = live && b.ahead && can("repo.merge") && can("repo.bypass");
  const anyway = bypass && !queue && b.status !== "ready";
  const skip = bypass && queue;
  popover(anchor, "end", (close) => {
    const then = (act) => () => { close(); act(); };
    return [b.base && orgCan("issues.write") ? item("circle-dot", b.issue ? "Link to another issue" : "Link to an issue", then(() => linkDialog(ctx, b))) : null,
      h("a", { class: "menu-item", href: at.history(b.name), "data-nav": "", role: "menuitem", onclick: close }, icon("history"), h("span", {}, "History")),
      anyway ? [h("hr", { class: "menu-divider" }), item("git-branch", "Merge anyway", then(() => mergeDialog(ctx, b, true)))] : null,
      skip ? [h("hr", { class: "menu-divider" }), item("git-merge", "Merge now, skipping the queue", then(() => mergeDialog(ctx, b, b.status !== "ready", true)))] : null,
      mayArchive(b, can) ? [h("hr", { class: "menu-divider" }), item("archive", "Archive branch", then(() => archiveDialog(ctx, b, () => go(at.branchPage(b.name).slice(base.length - 1)))))] : null];
  })?.classList.add("branch-menu");
}

// mergeDialog asks how to merge b into its base, at the head the page shows: a merge commit or a fast-forward, where
// the base requires linear history a fast-forward alone, and only a merge commit for a branch behind it. It says what
// the repository's policy does with b once merged, as Branch · Merge draws it: where the policy archives merged branches
// at once, that it will; otherwise a viewer who may archive b may have it archived once merged, and is told what becomes
// of it if not, and one who may not is told what becomes of it, in the Info banner of the first case, since there is
// nothing to choose. A branch that moved meanwhile is kept, and the merge stands, and one archived first is already as
// asked.
// anyway merges a branch that isn't Ready, past its requirements. skipQueue merges it past its base's merge queue, so
// nothing tests it with the base first.
function mergeDialog({ path, can }, b, anyway, skipQueue = false) {
  // Until the push worker counts a branch's commits, Cobranch picks the method its base allows.
  const known = b.ahead != null;
  const linear = b.checks.some((c) => c.kind === "linear_history");
  const methods = !known ? [] : mergeMethods(b.base).filter(([m]) => (m === "merge" ? !linear : !b.behind));
  const [choice, picked] = methodChoice(methods);
  const how = methods.length > 1 ? choice
    : h("p", {}, !known ? "Cobranch picks how, as " + b.base + " allows." : !methods.length ? "It can't be merged: " + b.base + " requires linear history, and it is behind it."
      : linear ? "By fast-forward: " + b.base + " requires linear history." : "By a merge commit: it is " + plural(b.behind, "commit") + " behind " + b.base + ".");
  const atOnce = b.archivePolicy && b.archivePolicy.mergedAfterSeconds === 0;
  const archive = !atOnce && mayArchive(b, can) ? h("input", { type: "checkbox" }) : null;
  const archiving = atOnce ? banner("info", null, "Once merged, it is archived and its environments are torn down: the repository's policy archives merged branches at once.")
    : archive ? h("div", { class: "field" }, checkbox(archive, "Archive it once merged"), h("span", { class: "field-help" }, archivePolicyHelp(b)))
      : banner("info", null, archivePolicyHelp(b, false));
  const bypassing = anyway ? "It is " + branchStatuses[b.status].word + ": " + (b.status === "blocked" ? whyNot(b) : processingWhat(b) + ".") +
    " Merging it bypasses " + b.base + "'s requirements." : null;
  const skipping = skipQueue ? b.base + " merges through its merge queue. Merging now skips it, so nothing tests the branch with " +
    (b.behind ? b.base + "'s " + plural(b.behind, "newer commit") : b.base) + " first." : null;
  const warning = anyway || skipQueue ? banner("danger", null, [skipping, bypassing].filter(Boolean).join(" ")) : null;
  const merge = async () => {
    if (known && !methods.length) throw new Error("It can't be merged: " + b.base + " requires linear history, and it is behind it.");
    await api("POST", path + "/branches/" + encodeURIComponent(b.name) + "/merge", { head: b.head, method: picked() || undefined, skipQueue: skipQueue || undefined });
    if (archive && archive.checked) await archiveBranch(path, b).catch((err) => { if (err.status !== 404) setCarried(new Error("Merged, but the branch was kept: " + err.message)); });
    render();
  };
  dialog(skipQueue ? "Merge " + b.name + " now, skipping the queue" : "Merge " + b.name + " into " + b.base, [warning, how, archiving],
    skipQueue ? "Merge now" : anyway ? "Merge anyway" : "Merge", anyway || skipQueue ? "btn-danger" : "btn-primary", merge);
}

// autoMergeDialog turns auto-merge on for b, for the viewer, as Branch · Merge when ready · How draws it: it asks how
// b is to merge where its base allows a merge commit and a fast-forward, and says it merges by fast-forward where its
// base requires linear history, as b's checks or required, its base's requirements, say. It turns on only an auto-merge
// that is off (If-None-Match), so one someone turned on meanwhile stays theirs, and the page, drawn again, shows it.
function autoMergeDialog({ path }, b, required) {
  const linear = b.checks.some((c) => c.kind === "linear_history") || !!(required && required.linearHistory);
  const methods = autoMergeMethods(b.base, linear);
  const [choice, picked] = methodChoice(methods);
  const turnOn = () => api("PUT", path + "/branches/" + encodeURIComponent(b.name) + "/auto-merge", methods.length > 1 ? { method: picked() } : {},
    { "If-None-Match": "*" }).then(render);
  dialog("Merge " + b.name + " when ready", [h("p", {}, "Cobranch merges it into " + b.base + " by itself once it is Ready, for you. Its requirements still decide: it never merges past them."),
    methods.length > 1 ? choice : h("p", {}, "By fast-forward: " + b.base + " requires linear history.")], "Merge when ready", "btn-primary", turnOn);
}

// methodChoice is the How field of a merge's dialog, a radio for each of methods with the first picked, and a function
// that answers the method picked: the only one when there is one, null when there is none.
function methodChoice(methods) {
  const radios = methods.map(([m], i) => h("input", { type: "radio", name: "method", value: m, checked: i === 0 }));
  const choice = h("div", { class: "field merge-methods", role: "radiogroup", "aria-label": "How to merge" }, h("span", { class: "field-label" }, "How"),
    methods.map(([, label, help], i) => h("label", { class: "radio" }, radios[i], h("span", {}, label, h("span", { class: "field-help" }, " · " + help)))));
  return [choice, () => (radios.find((r) => r.checked) || { value: null }).value];
}

// linkDialog links b to an issue of the organization, by its identifier or number, in place of the one it works on,
// or unlinks that one.
function linkDialog({ org, path, fail }, b) {
  const issue = input({ name: "issue", required: true, placeholder: org.issueKey + "-42", pattern: "\\s*(?:[A-Za-z][A-Za-z0-9]*-)?\\d+\\s*" });
  const unlink = (e) => {
    e.currentTarget.disabled = true;
    api("DELETE", path + "/branches/" + encodeURIComponent(b.name) + "/issue").then(() => { el.close(); render(); }, (err) => { el.close(); fail(err); });
  };
  const now = b.issue ? h("div", { class: "linked-issue" }, h("span", {}, "It works on ", h("code", {}, b.issue.identifier), " ", b.issue.title), issueBadge(b.issue.state),
    h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: unlink }, "Unlink")) : null;
  const link = () => {
    const number = issue.validity.valid && /(\d+)\s*$/.exec(issue.value);
    if (!number) return Promise.reject(new Error("Name an issue by its identifier or number, such as " + org.issueKey + "-42."));
    return api("PUT", path + "/branches/" + encodeURIComponent(b.name) + "/issue", { number: Number(number[1]) }).then(render);
  };
  const el = dialog("Link " + b.name + " to an issue", [now, field("Issue", issue, "A branch named after an issue, such as " + org.issueKey.toLowerCase() +
    "-42-what-it-does, links itself.")], "Link", "btn-primary", link);
}
