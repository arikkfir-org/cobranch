import { branchBadge, reviewingCheck } from "../../lib/branches.js";
import { copyBranchName } from "../../lib/code.js";
import { h } from "../../lib/dom.js";
import { ago, capitalized, commitLink, plural, separated, since, whenExactly } from "../../lib/format.js";
import { icon, machineAvatar } from "../../lib/icons.js";
import { pageHeading } from "../../lib/layout.js";
import { drawAgain, followLists, readTagged } from "../../lib/live.js";
import { visibilities } from "../../lib/organization.js";
import { author as principalAuthor, authorFace, principalParts } from "../../lib/principal.js";
import { repoLinks } from "../../lib/repository.js";
import { reviewerState, reviewingShort, reviewsWhat } from "../../lib/reviewerdata.js";
import { base } from "../../lib/state.js";

// nav puts Activity in the sidebar beside Overview.
export const nav = { label: "Activity", order: 5, icon: "activity" };
// allowed keeps the activity to members: a visitor reads no agent, task or member.
export const allowed = (can) => can("org.read");
export const crumbs = [{ label: "Activity" }];
export const view = "organization";

export const heading = () => pageHeading({ title: "Activity", description: "What needs you, what the agents are doing, and what happened" });

// How many repositories the page shows, and how much of what happened.
const shownRepositories = 3;
const shownActivity = 10;

// The organization's Activity: the branches that need the viewer and the repositories pushed to last in its main
// column, and beside them its agents at work, with what its reviewers have them review, and what happened last in the
// repositories the viewer reads. It follows them all while it shows. Tasks and reviewers that fail to arrive leave no
// agent working or reviewing.
export default async function show({ org, main, can }) {
  const path = "/orgs/" + org.slug;
  const paths = [path + "/attention", path + "/repos", path + "/agents", path + "/tasks?state=running&state=waiting&limit=100",
    path + "/activity?limit=" + shownActivity, path + "/reviewers"];
  const answers = await Promise.all(paths.map((p, i) => i === 3 || i === 5 ? readTagged(p).catch(() => null) : readTagged(p)));
  const [attention, repositories, agents, working, activity, reviewers] = [answers[0].data.branches, answers[1].data.repositories, answers[2].data.agents,
    answers[3] ? answers[3].data.tasks : [], answers[4].data.activity, answers[5] ? answers[5].data.reviewers : []];
  main.replaceChildren(h("div", { class: "activity-columns" },
    h("div", { class: "activity-main" }, attentionCard(org, attention), repositoriesCard(org, repositories, can)),
    h("div", { class: "activity-side" }, agentsCard(org, agents.filter((a) => !a.retiredAt), working, reviewers, can), activityCard(org, activity))));
  const drawn = main.firstElementChild;
  const still = () => drawn.isConnected;
  followLists(paths.map((p, i) => [p, answers[i]?.tag]), still, () => drawAgain(() => show({ org, main, can }), still));
}

// branches is how many branches n is, as a count says it.
const branches = (n) => n + (n === 1 ? " branch" : " branches");

// card is a Card titled title, with meta or an action in its header, holding body.
const card = (title, aside, ...body) => h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, title), aside), ...body);

// note is the line a card shows while it has nothing to list.
const note = (text) => h("p", { class: "card-body card-note" }, text);

// attentionCard is Needs your attention: each branch that needs the viewer as a Branch row, its name linked to its
// page over its repository, its base and why it needs them, then its status and its head's author.
// Copy branch name follows each name.
function attentionCard(org, list) {
  const row = ({ repository, branch: b, need }) => h("li", { class: "branch-row" }, icon("git-branch"), h("div", { class: "row-text" },
    h("span", { class: "row-name" }, h("a", { class: "row-title", href: base + org.slug + "/" + repository + "/branches/" + b.name.split("/").map(encodeURIComponent).join("/"), "data-nav": "" }, b.name),
      copyBranchName(b.name)),
    h("span", { class: "row-meta" }, separated([repository, "into " + (b.base || "main"), ...why(repoLinks(org, { slug: repository }), b, need)]))),
  b.status ? branchBadge(b.status) : null, author(b));
  return card("Needs your attention", list.length ? h("span", { class: "card-meta" }, branches(list.length)) : null,
    list.length ? h("ul", { class: "list" }, list.map(row)) : note("Nothing needs you right now."));
}

// author is the avatar of whoever wrote a branch's head, opening their card: an agent's, or a person's.
const author = (b) => b.commit ? authorFace(b.commit.author) : null;

// why says why a branch needs the viewer, in the parts its row's meta joins: who opened it and what it waits for
// from them, or what holds it back, or what it waits for. at links its repository's pages.
function why(at, b, need) {
  const by = ["opened by ", b.commit ? principalAuthor(b.commit.author) : "someone"];
  switch (need) {
  case "review": return [by, "waiting for your review"];
  case "merge": return [by, "waiting for your merge"];
  case "fix": return [blocker(b.checks.find((c) => !c.met))];
  default: return [waiting(at, b)];
  }
}

// blocker says what an unmet check holds a Blocked branch back with.
function blocker(c) {
  if (!c) return "blocked";
  switch (c.kind) {
  case "reviewer": return reviewerState(c.reviewerState).short(c.name);
  case "annotation": return c.status === "failed" ? c.name + " failed" : "waiting for " + c.name;
  case "approvals": return "needs " + plural(Math.max(c.required - c.count, 1), "more approval");
  case "threads": return plural(c.count, "review comment") + " open";
  case "issue": return "no issue linked";
  default: return "blocked";
  }
}

// waiting says what a Processing branch of the viewer's waits for: its jobs, an agent's review (a required reviewer's,
// or one whose approval would count toward approvals that fall short), or Cobranch working out its last push. Its
// head links its commit's page through at.
function waiting(at, b) {
  const running = b.checks.find((c) => c.kind === "annotation" && ["pending", "in_progress"].includes(c.status));
  if (running) return [running.name + (running.status === "pending" ? " pending on " : " running on "), commitLink(at, b.head)];
  const reviewing = reviewingCheck(b);
  return reviewing ? reviewingShort(b, reviewing) : ["jobs running on ", commitLink(at, b.head)];
}

// repositoriesCard is Repositories: those pushed to last as Repository rows, each linked to its page over its
// description, its branches and when it was last pushed to, and its visibility, with View all for the rest.
function repositoriesCard(org, list, can) {
  const last = (r) => (r.summary?.lastPushAt ? Date.parse(r.summary.lastPushAt) : 0);
  const shownRepos = [...list].sort((a, b) => last(b) - last(a) || a.slug.localeCompare(b.slug)).slice(0, shownRepositories);
  const meta = (s) => [branches(s?.openBranches || 0), s?.readyBranches ? s.readyBranches + " ready to merge" : null,
    s?.lastPushAt ? "updated " + since(s.lastPushAt) : "no pushes yet"].filter(Boolean).join(" · ");
  const row = (r) => h("li", { class: "repository-row" }, icon("folder-git-2"), h("div", { class: "row-text" },
    h("a", { class: "row-title", href: base + org.slug + "/" + r.slug, "data-nav": "" }, r.slug),
    r.description ? h("span", { class: "row-description" }, r.description) : null, h("span", { class: "row-meta" }, meta(r.summary))),
  h("span", { class: "tag", title: visibilities[r.visibility]?.title }, visibilities[r.visibility]?.name || capitalized(r.visibility)));
  return card("Repositories", list.length ? h("a", { href: base + org.slug + "/repos", "data-nav": "" }, "View all") : null,
    list.length ? h("ul", { class: "list" }, shownRepos.map(row)) : h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("folder-git-2")),
      h("h2", { class: "empty-title" }, "No repository yet"),
      h("p", { class: "empty-description" }, can("repos.create") ? "Make " + org.name + "'s first repository and push to it." : "None of " + org.name + "'s repositories is shared with you yet."),
      can("repos.create") ? h("a", { class: "btn btn-primary", href: base + org.slug + "/new", "data-nav": "" }, icon("plus"), "New repository") : null));
}

// The states an agent at work shows, as its Tag says them, in the order the card lists them.
const agentStates = [{ word: "Working", tone: "info" }, { word: "Watching", tone: "ai" }, { word: "Idle", tone: "neutral" }];

// agentsCard is Agents at work: each agent as an Agent row, its name linked to its page over what it does now, and
// whether it works on a task (running, or waiting for an answer, as its own page counts it; a running one is named
// first), watches pushes (an agent the organization's reviewers name, while they take a repository), or waits for a
// task.
function agentsCard(org, agents, working, reviewers, can) {
  const tasks = new Map();
  for (const t of working) if (!tasks.has(t.agent.id) || (t.state === "running" && tasks.get(t.agent.id).state !== "running")) tasks.set(t.agent.id, t);
  const at = (a) => {
    const t = tasks.get(a.id);
    if (t) return { state: agentStates[0], does: t.title ? t.title + (t.branch ? " on " + t.branch : "") : "Working on a private task" };
    const reviews = reviewsWhat(reviewers, a.id);
    return reviews ? { state: agentStates[1], does: reviews } : { state: agentStates[2], does: "Waiting for a task" };
  };
  const rows = agents.map((a) => ({ a, ...at(a) })).sort((x, y) => agentStates.indexOf(x.state) - agentStates.indexOf(y.state) || x.a.name.localeCompare(y.a.name));
  const row = ({ a, state, does }) => {
    const named = principalParts(a, { agent: true, org, size: 24 }, "row-title");
    return h("li", { class: "agent-row" }, named.avatar, h("div", { class: "row-text" }, named.name, h("span", { class: "row-meta" }, does)),
      h("span", { class: "tag tone-" + state.tone }, state.word));
  };
  return card("Agents at work", null, rows.length ? h("ul", { class: "list" }, rows.map(row)) : h("div", { class: "card-body card-note activity-none" }, "No agent yet.",
    can("agents.create") ? h("a", { class: "btn btn-sm", href: base + org.slug + "/agents", "data-nav": "" }, "Make an agent") : null));
}

// activityCard is Recent activity: what happened last, newest first, each an Activity/Item of whoever did it, through
// which app if one acted as them, what they did and how long ago.
const activityCard = (org, list) => card("Recent activity", null, list.length ? h("ol", { class: "activity-list" }, list.map((x) => {
  const who = x.actor.kind ? principalParts(x.actor) : { avatar: machineAvatar("Someone since gone", 20, "server"), name: "Someone since gone" };
  return h("li", { class: "activity-item" }, who.avatar, h("span", { title: "In " + x.repository }, who.name, (x.app ? " via " + x.app.name : "") + " ",
    happened(repoLinks(org, { slug: x.repository }), x)),
    h("time", { datetime: x.at, title: whenExactly(x.at) }, capitalized(ago(x.at))));
})) : note("Nothing has happened yet."));

// refName is a ref's name as people say it: a branch's or a tag's without its prefix.
const refName = (ref) => ref.replace(/^refs\/(heads|tags)\//, "");

// zero is the object ID Git names a ref's absence with.
const zero = /^0+$/;

// happened says what x did, after whoever did it, in parts: a commit it names links its page through at.
function happened(at, x) {
  switch (x.kind) {
  case "pushed": {
    const refs = x.refs || [];
    const target = refs.length === 1 ? refName(refs[0].name) : refs.length + " refs";
    // A push that restored an archived branch created its ref again.
    if (x.restoredBranchID && refs.length === 1) return "restored " + target;
    // A branch whose ref a push removes is archived; a tag is gone.
    if (refs.length === 1 && zero.test(refs[0].newSHA)) return (refs[0].name.startsWith("refs/heads/") ? "archived " : "deleted ") + target;
    return x.commits ? "pushed " + plural(x.commits, "commit") + " to " + target : "pushed to " + target;
  }
  case "merged": return "merged " + ((x.mergedHeads || []).map((m) => m.branch).join(", ") || "a branch") + " into main";
  case "reviewed": return { approved: ["approved ", commitLink(at, x.sha), x.branch ? " on " + x.branch : ""],
    changes_requested: ["requested changes on ", x.branch || commitLink(at, x.sha)], neutral: ["commented on ", x.branch || commitLink(at, x.sha)] }[x.reviewState];
  case "branch_deleted": return "deleted " + x.branch + " for good";
  case "delivered": return deliveryPhrase(at, x.delivery, x.sha);
  case "mirror_drifted": {
    const them = x.mirror.driftedRefCount === 1 ? "it" : "them";
    return "found " + plural(x.mirror.driftedRefCount, "ref") + " someone else wrote and " + ({ synced: "put " + them + " back",
      waiting: "waits for its repair to be confirmed" }[x.mirror.syncResult] || "couldn't put " + them + " back");
  }
  case "mirror_failed": return "stopped mirroring: " + x.mirror.reason;
  default: return "created " + x.repository;
  }
}

// deliveryPhrase says what a delivery that ended did to its environment, which it names by its branch, or by the tag
// it delivered; a teardown of an environment no tag reached names neither. The commit it synced to links its page
// through at.
export function deliveryPhrase(at, d, sha) {
  const failed = d.state !== "succeeded";
  const environment = d.environmentBranch ? "environment " + d.environmentBranch : d.tag ? "the environment of tag " + d.tag : "an environment of tags";
  if (d.kind === "teardown") return (failed ? "failed to tear down " : "tore down ") + environment;
  return [(failed ? "failed to sync " : "synced ") + environment, sha ? [" to ", commitLink(at, sha)] : ""];
}
