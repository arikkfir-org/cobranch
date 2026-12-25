import { annotationStatuses, commitAnnotations } from "../../lib/annotations.js";
import { api, apiPage } from "../../lib/api.js";
import { archivedNamed } from "../../lib/archived.js";
import { autoMergeOffParts, autoMergedFor, autoMergedHow, mergeMethods } from "../../lib/automerge.js";
import { branchStatuses } from "../../lib/branchdata.js";
import { branchBadge, branchNumber, archiveBranch, archiveDialog, archivePolicyHelp, checkShort, descriptionCard, mayArchive, processingWhat, reviewingCheck } from "../../lib/branches.js";
import { branchSubject, headAuthorOf } from "../../lib/chat.js";
import { copyBranchName } from "../../lib/code.js";
import { dialog } from "../../lib/dialog.js";
import { diffView } from "../../lib/diff.js";
import { h } from "../../lib/dom.js";
import { banner, checkbox, field, input } from "../../lib/forms.js";
import { environmentsOf } from "../../lib/environments.js";
import { commitLink, fromNow, plural, shortSHA, whenExactly } from "../../lib/format.js";
import { commitListRow } from "../../lib/history.js";
import { icon } from "../../lib/icons.js";
import { branchIssueLinks, issueTag, linkHow } from "../../lib/issues.js";
import { readTagged } from "../../lib/live.js";
import { popover } from "../../lib/menu.js";
import { candidateAnnotations, candidateWords, ejectedWhy, newestRuns, ordinal, queueNext, queueStanding, shownStatus } from "../../lib/mergequeue.js";
import { visiting } from "../../lib/organization.js";
import { busyUntil } from "../../lib/reads.js";
import { adviceFrom, openTask, pendingWhy, requiredReviewers, reviewerStanding, reviewerState, reviewerStates, reviewersOf } from "../../lib/reviewerdata.js";
import { commitReviews, reviewDrafting } from "../../lib/reviews.js";
import { go, render } from "../../lib/router.js";
import { branchJobs, pushRuns, timesKept, tookInAllKept } from "../../lib/runs.js";
import { base, me, setCarried } from "../../lib/state.js";
import { subjectLine } from "../../lib/subjectline.js";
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
  const [parts, headRuns] = b.status ? await Promise.all([queueParts(ctx, b), runsAtHead(ctx, b)]) : [];
  return [branchHeader(ctx, b, envs.read.then((r) => r.data.environments)), settingsError(ctx.at, b),
    b.status ? mergeStatus(ctx, b, tab, required, parts, headRuns) : null,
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
    return [...await diffView(branch + "/diff", at, drafting, branchSubject(org, repo, path, at, b.name, can, headAuthorOf(b)), me ? branch + "/viewed" : null),
      b.commit ? commitReviews(path, b.commit, can, fail, drafting, at) : null];
  }
  if (tab === "jobs") return branchJobs(path, at, b, can, fail, ctx.follow);
  if (tab === "environment") {
    const { data, tag } = await envs.read;
    ctx.follow(envs.path, tag);
    return environmentsOf(ctx, b, data.environments);
  }
  const annotations = b.commit ? commitAnnotations(path, b.commit, can, fail, await annotationPages(ctx, b, envs), at) : null;
  if (!b.status) return [await recentCommits(ctx, b), mergeCard(ctx, b), annotations];
  return [descriptionCard(path, b, can, true, render), b.status === "merged" ? null : await branchCommits(ctx, b), annotations, reviewersCard(ctx, b),
    b.commit ? commitReviews(path, b.commit, can, fail, reviewDrafting(path, b, can), at) : null];
}

// reviewersCard is Reviewers: each person and agent reviewing b's head, a row each (Pattern/Reviewer row), with how
// they stand, Required for one whose approval b's base requires, and, for an agent and a viewer who may push, Start
// review for a task that waits for a member or a required agent that hasn't reviewed the head, or Review again once it
// has; null when nobody reviews it.
function reviewersCard({ org, path, at, can, fail }, b) {
  const reviewers = reviewersOf(b);
  if (!reviewers.length || !b.commit) return null;
  const required = requiredReviewers(b);
  const ask = (username, button) => {
    button.disabled = true;
    api("POST", path + "/branches/" + encodeURIComponent(b.name) + "/review", { agent: username })
      .then(render, (err) => { button.disabled = false; fail(err); });
  };
  const row = (item) => {
    const s = reviewerStanding(item, b.commit.reviews, commitLink(at, b.head));
    const label = !item.agent || !item.username ? null : s.waiting ? "Start review" : s.open ? null : "Review again";
    return h("li", { class: "reviewer-row" }, h("span", { class: "tone-" + s.tone }, icon(s.icon)),
      principal({ ...item.reviewer, username: item.username }, { agent: item.agent, org }), required.has(item.reviewer.id) ? h("span", { class: "tag" }, "Required") : null,
      h("span", { class: "reviewer-row-detail" }, s.words, item.task ? [" · ", reviewTaskLink(org, item.task)] : null),
      label && can("repo.push") ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: (e) => ask(item.username, e.currentTarget) }, label) : null);
  };
  return h("section", { class: "card", id: "reviewers" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Reviewers"), h("code", { class: "card-meta" }, "on ", commitLink(at, b.head))),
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
// issues it works on; and Environment, which opens the address of its one environment that has one, then Queue when
// ready, until b is in the queue, and the branch's menu, for a viewer who may use them: a member, since a visitor
// reaches its history from its commits.
// Copy branch name follows the name.
function branchHeader(ctx, b, envs) {
  const title = h("div", { class: "branch-title" }, icon("git-branch"), h("h1", {}, b.name), copyBranchName(b.name),
    b.status ? branchBadge(shownStatus(b)) : h("span", { class: "tag" }, "Default branch"));
  const merge = mayMerge(ctx, b) && !b.autoMerge && checking.includes(b.status) ? addToQueue(ctx, b) : null;
  const more = visiting(ctx.org) ? null : h("button", { class: "icon-btn", type: "button", "aria-haspopup": "menu", "aria-label": "More", title: "More" }, icon("ellipsis"));
  if (more) more.onclick = () => branchMenu(more, ctx, b);
  const actions = h("div", { class: "page-header-actions" }, merge, more);
  // Environments that fail to arrive leave the header without the button.
  envs.then((list) => {
    const open = list.filter((e) => e.url);
    if (open.length === 1) actions.prepend(h("a", { class: "btn", href: open[0].url, target: "_blank", rel: "noopener", title: "Open " + open[0].url }, "Environment", icon("external-link")));
  }, () => {});
  return h("header", { class: "page-header branch-header" }, h("div", { class: "page-header-text" }, title, h("p", { class: "branch-meta" }, branchNumber(b), branchMeta(ctx, b))), actions);
}

// addToQueue is Queue when ready, which turns b's auto-merge on for the viewer. That puts b in its base's merge queue
// once b is Ready. It turns on only an auto-merge that is off (If-None-Match), so one someone turned on meanwhile stays
// theirs.
function addToQueue({ path, fail }, b) {
  const button = h("button", { class: "btn btn-primary", type: "button", title: b.status === "ready" ? null : "It joins the queue once it is Ready" },
    icon("list-plus"), "Queue when ready");
  button.onclick = () => {
    button.disabled = true;
    api("PUT", path + "/branches/" + encodeURIComponent(b.name) + "/auto-merge", {}, { "If-None-Match": "*" })
      .then(render, (err) => { button.disabled = false; fail(err); });
  };
  return button;
}

// branchMeta is the line under b's name: whose head it is and what it would merge, or what it is, when it was created,
// and the issues it works on, for a viewer who may read issues: the organization's, or the repository's, as a visitor.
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
  const issues = b.issues && (orgCan("issues.read") || can("issues.read")) ? branchIssueLinks(org, b.issues) : null;
  return [...what, b.status ? [" · created ", h("span", { title: whenExactly(b.createdAt) }, fromNow(b.createdAt))] : null, issues];
}

// settingsError says why the /cobranch.yaml at b's head doesn't parse, and that its jobs run nothing until it does;
// null when it parses.
function settingsError(at, b) {
  if (!b.settingsError) return null;
  return h("div", { class: "banner banner-danger", role: "alert" }, icon("octagon-alert"), h("div", { class: "banner-text" },
    h("strong", { class: "banner-title" }, "/cobranch.yaml doesn't parse at ", commitLink(at, b.head)), h("p", {}, "Its jobs run nothing at this head until it does:"),
    h("pre", { class: "settings-error" }, b.settingsError)));
}

// The tone of each branch status's merge card: Merged and Empty have nothing left to hold them back.
const statusTones = { blocked: "danger", processing: "info", ready: "success", queued: "info", empty: "neutral", merged: "neutral" };

// checking are the statuses whose merge requirements a branch's page lists, as its checks stand against them.
const checking = ["blocked", "processing", "ready"];

// mergeStatus is how b's merge stands: why it is Blocked or Processing, or that it is Ready, Empty or Merged, over
// each of its merge requirements as its status last worked them out, and how it stands in the merge queue, which an
// Empty branch shows too, since its auto-merge stays on until someone turns it off, as the Branch screen draws them.
// tab is the tab shown, whose sections its action may link. required is the base's requirements. parts is what
// queueParts read about the queue, and headRuns what runsAtHead read.
function mergeStatus(ctx, b, tab, required, parts, headRuns) {
  const shown = shownStatus(b);
  const s = branchStatuses[shown];
  // A visitor reads no auto-merge, so the queue's next step for b isn't theirs to see.
  const [title, message, action] = statusReason(ctx, b, tab, !visiting(ctx.org));
  const last = queueRows(ctx, b, required, parts);
  const rows = (checking.includes(b.status) ? [...checkRows(ctx, b, headRuns), last]
    : b.status === "empty" ? [last] : []).filter(Boolean);
  return h("section", { class: "card merge-status tone-" + statusTones[shown] },
    h("div", { class: "merge-status-reason" }, icon(s.icon), h("div", { class: "banner-text" }, h("strong", { class: "banner-title" }, title),
      message ? h("p", {}, message) : null), action),
    rows.length ? h("ul", { class: "list" }, rows) : null);
}

// statusReason is the title of b's merge card, the sentence beneath it, and the link to what it names, if any: the
// reviews on the Overview and Files changed tabs, the annotations on the Overview, which alone show them, or the
// button that links an issue, for a viewer who may link one. A Ready
// branch's sentence says what the merge queue does with it next, for a viewer who reads its auto-merge (queued), and
// one in the queue is titled so.
function statusReason(ctx, b, tab, queued) {
  const { at, orgCan } = ctx;
  const s = branchStatuses[b.status];
  const go = (href, label) => h("a", { class: "btn btn-ghost btn-sm", href, "data-nav": href.startsWith("#") ? null : "" }, label);
  if (b.status === "merged") {
    const holder = autoMergedFor(b);
    return ["Merged into " + b.base, [holder ? [autoMergedHow(b).replace(/^./, (c) => c.toUpperCase()) + ", for ", principal(holder)] : ["By ", b.merge && b.merge.by ? principal(b.merge.by) : "a principal since gone"], " · ",
      b.merge ? whenExactly(b.merge.at) : whenExactly(b.updatedAt), ". Archive the branch to tear down its environments."], go(at.history(b.base), "History")];
  }
  if (b.status === "empty") return ["Nothing to merge", ["Every commit of it is in ", h("code", {}, b.base), " already."], null];
  if (b.status === "ready") return [shownStatus(b) === "queued" ? "In the merge queue" : "Ready to merge", ["It meets every requirement of ", h("code", {}, b.base), " at ", commitLink(at, b.head), ".",
    queued ? " " + queueNext(b) : null], null];
  const c = b.status === "blocked" ? b.checks.find((c) => !c.met) : null;
  if (b.status === "processing" || !c) return [s.word + ": " + processingWhat(b), [whyNot(at, b), " Every push checks the branch again."], null];
  // A required reviewer that doesn't review the branch, can't approve it or whose username no one has, has no review to
  // view.
  const reviewed = c.kind === "approvals" || (c.kind === "reviewer" && !["not_reviewing", "missing", "cannot_approve"].includes(c.reviewerState));
  const action = reviewed && (tab === "" || tab === "changes") ? go("#reviews", "View reviews")
    : c.kind === "annotation" && tab === "" ? go("#annotations", "View annotations")
    : c.kind === "issue" && orgCan("issues.write") ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => linkDialog(ctx, b) }, "Link to an issue") : null;
  const again = { threads: " Resolving the last one checks the branch again.", issue: " A link checks the branch again, without a push." };
  return [s.word + ": " + checkShort(c), [whyNot(at, b), again[c.kind] || " Every push checks the branch again."], action];
}

// checkRows are b's merge requirements as check rows: its required annotations together, then its approvals, each
// required reviewer's approval, a person's or an agent's, by username, its review comments resolved, an issue linked,
// and the change requests that are only advice,
// each with how it stands on b's head. An agent's review that its approvals or its approval wait for links its task.
// The annotations' row also says how long the runs at b's head, headRuns, took in all, kept current while one hasn't
// ended. The last row says that the merge queue brings in the base's newer commits.
function checkRows({ org, at }, b, headRuns) {
  const head = () => commitLink(at, b.head);
  const on = () => [" on ", head()];
  const of = (kind) => b.checks.filter((c) => c.kind === kind);
  const taskOf = (agentID) => (b.reviewTasks || []).find((t) => t.agent.id === agentID);
  const rows = [];
  const annotations = of("annotation");
  if (annotations.length) {
    const failing = annotations.find((c) => c.status === "failed") || annotations.find((c) => !c.status) || annotations.find((c) => !c.met);
    const s = failing && failing.status ? annotationStatuses[failing.status] : null;
    const took = tookInAllKept(headRuns);
    const inAll = took ? [" · ", took] : null;
    rows.push(failing ? checkRow(s ? s.icon : "circle-x", s ? s.tone : "danger", "Required annotations pass", [failing.name + " " + (s ? s.word.toLowerCase() : "missing"), on(), inAll])
      : checkRow("circle-check", "success", "Required annotations pass", [plural(annotations.length, "annotation") + " successful", on(), inAll]));
  }
  const approvals = of("approvals")[0];
  if (approvals) {
    const s = reviewerStates[approvals.reviewerState];
    const t = s && s.pending ? openTask(b, approvals) : null;
    const reviewing = s && s.pending ? [" · ", s.short(t ? t.agent.displayName : "an agent"), t ? [" · ", reviewTaskLink(org, t)] : null] : null;
    rows.push(checkRow(...(reviewing ? [s.icon, s.tone] : met(approvals)), "At least " + plural(approvals.required, "approval"),
      [approvals.count + " of " + approvals.required, on(), reviewing]));
  }
  for (const c of of("reviewer")) {
    const s = reviewerState(c.reviewerState);
    const t = c.reviewerKind === "agent" ? taskOf(c.principalID) : null;
    rows.push(checkRow(s.icon, s.tone, c.name + " approves", [s.detail(head(), c.reason), t ? [" · ", reviewTaskLink(org, t)] : null]));
  }
  const threads = of("threads")[0];
  if (threads) rows.push(checkRow(...met(threads), "Review comments resolved", threads.count ? plural(threads.count, "review comment") + " open" : "None open"));
  const issue = of("issue")[0];
  if (issue) rows.push(checkRow(...met(issue), "Issue linked", issue.met ? "Linked" : "None linked"));
  for (const reviewer of adviceFrom(b, b.commit ? b.commit.reviews : [])) {
    rows.push(checkRow("message-square", "neutral", [principal(reviewer), " requested changes"], "Advice: not a required reviewer"));
  }
  rows.push(checkRow("list-ordered", "info", "Merges through the queue", b.behind ? "The queue brings in " + b.base + "'s " + plural(b.behind, "newer commit")
    : b.behind === 0 ? "Up to date with " + b.base : "The queue brings in " + b.base + "'s newest commits"));
  return rows;
}
const met = (c) => c.met ? ["circle-check", "success"] : ["circle-x", "danger"];

// runsAtHead reads the runs at b's head on b, for a branch whose merge card has a row for its required annotations,
// and the page follows them, so that how long they took in all stays current. It answers none for any other branch,
// and when the read fails.
async function runsAtHead({ path, follow }, b) {
  if (!checking.includes(b.status) || !b.checks.some((c) => c.kind === "annotation")) return [];
  const runsPath = pushRuns(path, b, b.head);
  const answer = await readTagged(runsPath).catch(() => null);
  if (!answer) return [];
  // Under a key of its own: the Jobs tab follows the branch's runs, another query of the same list.
  follow(runsPath, answer.tag, null, runsPath);
  return answer.data.runs;
}

// queueParts reads what b's merge card needs to know about the merge queue. required is the base's requirements. While
// the queue tests b, it reads the candidate, and the page follows the queue so that the annotations stay current. It
// also reads the newest run of each job at the candidate's commit, and the page follows them too, so that how long each
// waited and ran stays current. It reads the candidate's environments by target. The annotation rows link to them.
// After the queue ejected b, it reads the run of the annotation that failed. It answers null when none of this applies.
// A read that fails is left out.
async function queueParts({ path, follow }, b) {
  const runsAt = (sha) => api("GET", path + "/runs?" + new URLSearchParams({ sha, limit: "100" })).then((p) => p.runs, () => []);
  if (queueStanding(b) === "tested") {
    const answer = await readTagged(path + "/merge-queue").catch(() => null);
    if (!answer) return null;
    follow(path + "/merge-queue", answer.tag);
    const candidate = answer.data.candidate;
    if (!candidate || candidate.queued !== b.name) return null;
    const runsPath = path + "/runs?" + new URLSearchParams({ sha: candidate.commit, limit: "100" });
    const [runs, environments] = await Promise.all([readTagged(runsPath).then((answer) => {
      if (!answer) return [];
      // Under a key of its own: the Jobs tab follows the branch's runs, another query of the same list.
      follow(runsPath, answer.tag, null, runsPath);
      return answer.data.runs;
    }, () => []), api("GET", path + "/environments?" + new URLSearchParams({ branch: candidate.branch })).then((d) => d.environments, () => [])]);
    return { candidate, runs: newestRuns(runs), environments: new Map(environments.map((e) => [e.target.id, e])) };
  }
  const ended = !b.autoMerge && b.autoMergeEnded;
  if (!ended || ended.reason !== "ejected" || !ended.candidate || !ended.annotation) return null;
  const failedRun = (await runsAt(ended.candidate.commit)).find((r) => r.job.displayName === ended.annotation);
  return failedRun ? { failedRun } : null;
}

// queueRows are the last rows of b's merge card, how it stands in the merge queue, as the Branch · Merge queue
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
      h("span", { title: whenExactly(c.since) }, "Built " + fromNow(c.since) + " with " + b.base + " at ", commitLink(ctx.at, c.base)), remove),
    parts && parts.candidate ? candidateRows(ctx, required, parts) : null];
  }
  const ended = b.autoMergeEnded;
  if (!ended) return null;
  const when = h("span", { title: whenExactly(ended.at) }, fromNow(ended.at));
  if (ended.reason === "ejected") {
    const run = parts && parts.failedRun ? h("a", { class: "btn btn-ghost btn-sm", href: ctx.at.run(parts.failedRun.number), "data-nav": "" }, "View run") : null;
    return checkRow("list-x", "danger", "Left the merge queue: " + ejectedWhy(ended), when, run);
  }
  const why = ended.reason === "turned_off" ? [ended.by ? principal(ended.by) : "someone since gone", " removed it"] : autoMergeOffParts(ended, (p) => principal(p), (sha) => commitLink(ctx.at, sha));
  return why ? checkRow("circle-slash", "neutral", ["Left the merge queue: ", why], when) : null;
}

// candidateRows show the annotations on the candidate, a row each, under the row that names the candidate. The
// annotations that the base requires come first. Each row says whether the base requires it and how it stands. A
// required annotation that isn't posted yet hasn't started. Each name links its run or its environment, when the page
// knows it. A run's row also says how long it waited and ran, kept current while it hasn't ended. required is the
// base's requirements.
function candidateRows({ at }, required, { candidate, runs, environments }) {
  const shown = candidateAnnotations(candidate.annotations || [], (required && required.annotations) || [])
    .map((item) => ({ ...item, run: item.annotation.principal ? runs.get(item.annotation.principal.id) : null }));
  const times = timesKept(shown.filter((item) => item.run).map((item) => item.run));
  return shown.map(({ annotation: a, required: isRequired, run }) => {
    const s = a.status ? annotationStatuses[a.status] : null;
    const env = a.principal ? environments.get(a.principal.id) : null;
    const href = run ? at.run(run.number) : env ? at.environment(env.id) : null;
    const standing = [isRequired ? "Required" : "Not required", s ? s.word : "Not started", run ? "run #" + run.number : null].filter(Boolean).join(" · ");
    const row = checkRow(s ? s.icon : "circle", s ? s.tone : "neutral", href ? h("a", { href, "data-nav": "" }, a.name) : a.name,
      run ? [standing, " · ", times.shift()] : standing);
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
// what it waits for. The sentence is parts, whose head links its commit through at.commit, or is its SHA alone.
function whyNot(at, b) {
  const head = commitLink(at, b.head);
  if (b.status === "processing") {
    const running = b.checks.find((c) => c.kind === "annotation" && (c.status === "pending" || c.status === "in_progress"));
    const reviewing = reviewingCheck(b);
    if (running) return [running.name + " is " + annotationStatuses[running.status].word.toLowerCase() + " on ", head, "."];
    if (!reviewing) return "Cobranch is processing the push that last moved it.";
    return reviewing.kind === "reviewer" ? reviewerState(reviewing.reviewerState).why(reviewing.name, head)
      : pendingWhy(reviewing, openTask(b, reviewing), head);
  }
  const c = b.checks.find((c) => !c.met);
  if (!c) return "Cobranch works its requirements out once it has processed the push that last moved it.";
  if (c.kind === "annotation") return [c.name + (c.status === "failed" ? " failed on " : " isn't Successful on "), head, "."];
  if (c.kind === "approvals") return b.base + " requires " + plural(c.required, "approval") + " of its head, and it has " + (c.count || "none") + ".";
  if (c.kind === "threads") return b.base + " requires every review comment resolved, and " + plural(c.count, "review comment") + (c.count === 1 ? " is" : " are") + " open.";
  if (c.kind === "issue") return b.base + " requires a linked issue: name one in the branch's description, or link one by hand.";
  return reviewerState(c.reviewerState).why(c.name, head, c.reason);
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
// in its place, on the tab the address names and with its anchor, such as a message's link, or that the repository has
// had none.
export async function noLiveBranch({ path, at, root }, name) {
  const archived = await archivedNamed(path, name);
  if (archived) {
    go(at.archived(archived.id, tabShown()).slice(base.length - 1) + location.hash, true);
    return [];
  }
  return [h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("git-branch")), h("h1", { class: "empty-title" }, "No branch " + name),
    h("p", { class: "empty-description" }, "No branch of this repository has had that name."), h("a", { class: "btn", href: root, "data-nav": "" }, "Branches"))];
}

// mayMerge reports whether the viewer may merge b, Ready, into its base: with repo.merge, while it has commits to merge.
const mayMerge = ({ can }, b) => b.base && b.status !== "merged" && can("repo.merge");

// branchMenu opens b's menu (Branch more-menu) under anchor: its links to issues, for a viewer who may link one; its
// history; Merge now, skipping the queue, for one who may bypass its requirements, whatever b's status; and Archive
// branch.
function branchMenu(anchor, ctx, b) {
  const { at, can, orgCan } = ctx;
  const item = (iconName, label, act, danger) => h("button", { class: "menu-item" + (danger ? " menu-item-danger" : ""), type: "button", role: "menuitem", onclick: act },
    icon(iconName), h("span", {}, label));
  const live = b.base && b.status !== "merged";
  const skip = live && b.ahead && can("repo.merge") && can("repo.bypass");
  popover(anchor, "end", (close) => {
    const then = (act) => () => { close(); act(); };
    return [b.base && orgCan("issues.write") ? item("circle-dot", "Link to an issue", then(() => linkDialog(ctx, b))) : null,
      h("a", { class: "menu-item", href: at.history(b.name), "data-nav": "", role: "menuitem", onclick: close }, icon("history"), h("span", {}, "History")),
      skip ? [h("hr", { class: "menu-divider" }), item("git-merge", "Merge now, skipping the queue", then(() => mergeDialog(ctx, b)))] : null,
      mayArchive(b, can) ? [h("hr", { class: "menu-divider" }), item("archive", "Archive branch", then(() => archiveDialog(ctx, b, () => go(at.branchPage(b.name).slice(base.length - 1)))))] : null];
  })?.classList.add("branch-menu");
}

// mergeDialog merges b into its base now, past the merge queue, at the head the page shows, as Branch · Merge queue ·
// Merge now draws it: it warns that nothing tests b with its base first, and that a b that isn't Ready bypasses its
// requirements. It asks how: a merge commit or a fast-forward, and only a merge commit for a branch behind its base. It
// says what the repository's policy does with b once merged: where the policy archives merged branches at once, that
// it will; otherwise a viewer who may archive b may have it archived once merged, and is told what becomes of it if
// not, and one who may not is told what becomes of it, in the Info banner of the first case, since there is nothing to
// choose. A branch that moved meanwhile is kept, and the merge stands, and one archived first is already as asked.
function mergeDialog({ path, can }, b) {
  // Until the push worker counts a branch's commits, Cobranch picks the method.
  const known = b.ahead != null;
  const methods = !known ? [] : mergeMethods(b.base).filter(([m]) => m === "merge" || !b.behind);
  const [choice, picked] = methodChoice(methods);
  const how = methods.length > 1 ? choice
    : h("p", {}, !known ? "Cobranch picks how." : "By a merge commit: it is " + plural(b.behind, "commit") + " behind " + b.base + ".");
  const atOnce = b.archivePolicy && b.archivePolicy.mergedAfterSeconds === 0;
  const archive = !atOnce && mayArchive(b, can) ? h("input", { type: "checkbox" }) : null;
  const archiving = atOnce ? banner("info", null, "Once merged, it is archived and its environments are torn down: the repository's policy archives merged branches at once.")
    : archive ? h("div", { class: "field" }, checkbox(archive, "Archive it once merged"), h("span", { class: "field-help" }, archivePolicyHelp(b)))
      : banner("info", null, archivePolicyHelp(b, false));
  const bypassing = b.status === "ready" ? null : "It is " + branchStatuses[b.status].word + ": " + (b.status === "blocked" ? [whyNot(null, b)].flat(Infinity).join("") : processingWhat(b) + ".") +
    " Merging it bypasses " + b.base + "'s requirements.";
  const skipping = b.base + " merges through its merge queue. Merging now skips it, so nothing tests the branch with " +
    (b.behind ? b.base + "'s " + plural(b.behind, "newer commit") : b.base) + " first.";
  const merge = async () => {
    await api("POST", path + "/branches/" + encodeURIComponent(b.name) + "/merge", { head: b.head, method: picked() || undefined, skipQueue: true });
    if (archive && archive.checked) await archiveBranch(path, b).catch((err) => { if (err.status !== 404) setCarried(new Error("Merged, but the branch was kept: " + err.message)); });
    render();
  };
  dialog("Merge " + b.name + " now, skipping the queue", [banner("danger", null, [skipping, bypassing].filter(Boolean).join(" ")), how, archiving], "Merge now", "btn-danger", merge);
}

// methodChoice is the How field of a merge's dialog, a radio for each of methods with the first picked, and a function
// that answers the method picked: the only one when there is one, null when there is none.
function methodChoice(methods) {
  const radios = methods.map(([m], i) => h("input", { type: "radio", name: "method", value: m, checked: i === 0 }));
  const choice = h("div", { class: "field merge-methods", role: "radiogroup", "aria-label": "How to merge" }, h("span", { class: "field-label" }, "How"),
    methods.map(([, label, help], i) => h("label", { class: "radio" }, radios[i], h("span", {}, label, h("span", { class: "field-help" }, " · " + help)))));
  return [choice, () => (radios.find((r) => r.checked) || { value: null }).value];
}

// linkDialog (Branch · Link to an issue) lists the issues b works on, each with its verb, which picking the other one
// changes, and Unlink; and links b to another issue of the organization, by its key or number, as fixing it or as part
// of it. A link or a verb set here stands: b's name and description no longer change it.
function linkDialog({ org, path, fail }, b) {
  const issuesPath = path + "/branches/" + encodeURIComponent(b.name) + "/issues/";
  const settle = (call) => call.then(() => { el.close(); render(); }, (err) => { el.close(); fail(err); });
  const unlink = (i) => (e) => { e.currentTarget.disabled = true; settle(api("DELETE", issuesPath + i.number)); };
  const row = (i) => h("li", { class: "linked-issue" }, h("div", { class: "linked-issue-line" }, h("code", { class: "inline-code" }, i.identifier), subjectLine(i.title, "small"),
    issueTag(i.status), verbChoice(i.verb, (verb) => settle(api("PUT", issuesPath + i.number, { verb }))),
    h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: unlink(i) }, "Unlink")), h("span", { class: "field-help" }, linkHow(i)));
  const now = b.issues && b.issues.length ? h("div", { class: "linked-issues" }, h("span", { class: "field-label" }, "It works on"), h("ul", {}, b.issues.map(row))) : null;
  const issue = input({ name: "issue", required: true, placeholder: org.issueKey + "-42", pattern: "\\s*(?:[A-Za-z][A-Za-z0-9]*-)?\\d+\\s*" });
  let verb = "fixes";
  const verbField = h("div", { class: "field" }, h("span", { class: "field-label" }, "Verb"), verbChoice(verb, (picked) => { verb = picked; }));
  const link = () => {
    const number = issue.validity.valid && /(\d+)\s*$/.exec(issue.value);
    if (!number) return Promise.reject(new Error("Name an issue by its key or number, such as " + org.issueKey + "-42."));
    return api("PUT", issuesPath + number[1], { verb }).then(render);
  };
  const another = h("div", { class: "link-another" }, field("Issue", issue, "Its key or number. A branch links itself to each issue its name or description names."), verbField);
  const el = dialog("Link " + b.name + " to an issue", [now, another], "Link", "btn-primary", link);
  el.classList.add("link-dialog");
}

// verbChoice is a link's verb as a segmented control, Fixes or Part of, with current pressed; pressing the other one
// hands it to pick.
function verbChoice(current, pick) {
  const words = { fixes: "Fixes", "part-of": "Part of" };
  const buttons = Object.entries(words).map(([verb, word]) => h("button", { type: "button", "aria-pressed": String(verb === current), onclick: () => {
    if (verb === current) return;
    current = verb;
    buttons.forEach((button, n) => button.setAttribute("aria-pressed", String(Object.keys(words)[n] === verb)));
    pick(verb);
  } }, word));
  return h("div", { class: "segmented", role: "group", "aria-label": "Verb" }, buttons);
}
