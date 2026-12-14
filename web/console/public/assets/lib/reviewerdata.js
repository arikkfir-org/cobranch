// What the Console makes of review agents' data, apart from the pages that draw them (Settings › Reviewers, a
// repository's Settings › Reviewers and a branch's page): how a reviewer's patterns and the repositories it takes read,
// the body its form sends, how a required reviewer's check and an agent's review of a branch's head stand, and which
// change requests are only advice.
import { capitalized, plural } from "./format.js";

// andList joins names as a sentence lists them: "A", "A and B", "A, B and C".
export const andList = (names) => names.length < 2 ? names.join("") : names.slice(0, -1).join(", ") + " and " + names[names.length - 1];

// repositoryCount names a number of repositories.
const repositoryCount = (n) => n === 1 ? "1 repository" : n + " repositories";

// takesEverything reports whether a list of patterns takes every name: none at all, or ** alone, which the API keeps
// for a list left out.
export const takesEverything = (patterns) => !patterns || !patterns.length || (patterns.length === 1 && patterns[0] === "**");

// patternLists are the lists of a reviewer's patterns that narrow the pushes it reviews, each with its label: none
// for one that reviews every push. A repository's own reviewer has no repositories.
export const patternLists = (r) => [["Repositories", r.repositories], ["Branches", r.branches], ["Paths", r.paths]]
  .filter(([, patterns]) => !takesEverything(patterns));

// shownSlugCount is how many of the repositories a reviewer takes its row names before it counts the rest.
const shownSlugCount = 4;

// takesWords is what an organization reviewer's Takes today says: how many of the organization's repositories its
// patterns take now, all of them where it names none, and their slugs, the first few and a count of the rest.
export function takesWords(r) {
  const n = r.takes.length;
  const count = !n ? "No repository" : takesEverything(r.repositories) && n > 1 ? "All " + n + " repositories" : repositoryCount(n);
  const slugs = r.takes.slice(0, shownSlugCount).join(", ") + (n > shownSlugCount ? ", +" + (n - shownSlugCount) : "");
  return [count, slugs];
}

// instructionsLine is the first line of a reviewer's instructions, as its row shows them, or that it has none of its
// own.
export const instructionsLine = (r) => (r.instructions || "").split("\n").map((l) => l.trim()).find(Boolean) || "No instructions beyond the agent’s own";

// lines is a textarea's text as a list: one pattern or path a line, trimmed, blank lines left out.
export const lines = (text) => text.split("\n").map((l) => l.trim()).filter(Boolean);

// patternText is a list of patterns as its textarea shows it, one a line: empty for a list that takes everything.
export const patternText = (patterns) => takesEverything(patterns) ? "" : patterns.join("\n");

// reviewerBody is what Add reviewer (change false) and Change reviewer (change true) send from the form's fields: the
// agent by its name, as main's /cobranch.yaml names one, a list for each textarea, and the most diff lines, which the
// API defaults when left empty. An empty textarea takes everything, include none: Add leaves its list out, and Change
// sends null, since the API refuses an empty list.
export function reviewerBody(f, change) {
  const body = { agent: f.agent, required: f.required, instructions: f.instructions.trim() };
  for (const name of ["repositories", "branches", "paths", "include"]) {
    const list = lines(f[name]);
    if (list.length) body[name] = list;
    else if (change) body[name] = null;
  }
  if (String(f.maxDiffLines).trim()) body.maxDiffLines = Number(f.maxDiffLines);
  return body;
}

// sentence ends words with a full stop, unless they end with one already.
const sentence = (words) => /[.!?]$/.test(words) ? words : words + ".";
// because adds a reason to words, where there is one.
const because = (words, reason) => reason ? words + ": " + reason : words;

// reviewerStates are how a required reviewer's check stands, by its reviewerState: its row's icon and tone and what
// its detail says of the head; what holds the branch back, in a few words (short, a merge card's title and a branch's
// row) and in a sentence (why), given the agent's name and the head; and the three that keep a branch Processing.
export const reviewerStates = {
  waiting: { icon: "circle-pause", tone: "neutral", pending: true, detail: () => "Waiting for a member to start it",
    short: (n) => n + " waiting to start", why: (n, sha) => n + ", a required reviewer, waits for a member to start its review of " + sha + "." },
  queued: { icon: "clock", tone: "neutral", pending: true, detail: () => "Queued",
    short: (n) => n + " queued", why: (n, sha) => n + ", a required reviewer, is queued to review " + sha + "." },
  running: { icon: "loader-circle", tone: "info", pending: true, detail: (sha) => "Reviewing " + sha,
    short: (n) => n + " reviewing", why: (n, sha) => n + ", a required reviewer, is reviewing " + sha + "." },
  approved: { icon: "circle-check", tone: "success", detail: (sha) => "Approved " + sha,
    short: (n) => n + " approved", why: (n, sha) => n + " approved " + sha + "." },
  changes_requested: { icon: "circle-alert", tone: "warning", detail: (sha) => "Changes requested on " + sha,
    short: (n) => n + " requested changes", why: (n, sha) => n + ", a required reviewer, requested changes on " + sha + "." },
  not_approved: { icon: "circle-x", tone: "danger", detail: (sha) => "Reviewed " + sha + " without approving it",
    short: (n) => n + " didn’t approve", why: (n, sha) => n + ", a required reviewer, reviewed " + sha + " without approving it." },
  unreviewed: { icon: "circle-x", tone: "danger", detail: (sha) => "Hasn’t reviewed " + sha,
    short: (n) => n + " hasn’t reviewed it", why: (n, sha) => n + ", a required reviewer, hasn’t reviewed " + sha + ": ask it for a review." },
  failed: { icon: "circle-x", tone: "danger", detail: (sha, reason) => because("Failed", reason),
    short: (n) => n + "’s review failed", why: (n, sha, reason) => sentence(because(n + "’s review of " + sha + " failed", reason)) },
  cancelled: { icon: "circle-x", tone: "danger", detail: (sha, reason) => because("Cancelled", reason),
    short: (n) => n + "’s review was cancelled", why: (n, sha, reason) => sentence(because(n + "’s review of " + sha + " was cancelled", reason)) },
  not_reviewing: { icon: "circle-x", tone: "danger", detail: () => "Doesn’t review this branch",
    short: (n) => n + " doesn’t review this branch", why: (n) => "This repository requires " + n + "’s approval, and none of " + n + "’s reviewers takes this branch’s push." },
  missing: { icon: "circle-x", tone: "danger", detail: () => "No agent has this name",
    short: (n) => "no agent named " + n, why: (n) => "This repository requires the approval of an agent named " + n + ", and no agent has that name." },
};
// reviewerState is how a reviewer's check stands, one the Console doesn't know yet standing as not reviewed.
export const reviewerState = (state) => reviewerStates[state] || reviewerStates.unreviewed;

// openTask is the review task of b's head that keeps its approvals check Processing: the first of its agents' latest
// tasks in the state the check names; null when there is none.
export const openTask = (b, c) => (b.reviewTasks || []).find((t) => t.state === c.reviewerState) || null;

// reviewingShort names, in a few words, the review of b's head that its check c waits for, by its agent: a required
// reviewer's, or the open task's that keeps its approvals short.
export function reviewingShort(b, c) {
  const t = c.kind === "reviewer" ? null : openTask(b, c);
  return reviewerState(c.reviewerState).short(c.kind === "reviewer" ? c.name : t ? t.agent.displayName : "an agent");
}

// pendingWhy says, in a sentence, which review of b's head keeps its approvals short while it is open, by the task
// that holds them: the agent's approval would count toward them.
export function pendingWhy(c, t, sha) {
  const n = t ? t.agent.displayName : "An agent";
  const verbs = { waiting: " waits for a member to start its review of ", queued: " is queued to review ", running: " is reviewing " };
  return n + (verbs[c.reviewerState] || verbs.running) + sha + ", and its approval counts toward the approvals.";
}

// latestReviews are each reviewer's latest review in reviews, the one that counts, in the order they first reviewed:
// a review whose reviewer is gone stands alone.
export function latestReviews(reviews) {
  const latest = [];
  for (const r of reviews || []) {
    const i = r.reviewer ? latest.findIndex((l) => l.reviewer && l.reviewer.id === r.reviewer.id) : -1;
    if (i >= 0) latest[i] = r;
    else latest.push(r);
  }
  return latest;
}

// reviewAgents are the agents reviewing a branch's head, as Review agents lists them, by name: each with its latest
// review task of the head, and each required agent whose reviewers take the head but that has no task of it yet, such
// as one defined after its push, with none.
export function reviewAgents(b) {
  const tasks = b.reviewTasks || [];
  const unasked = (b.checks || []).filter((c) => c.kind === "reviewer" && c.agentID && !["missing", "not_reviewing"].includes(c.reviewerState) &&
    !tasks.some((t) => t.agent.id === c.agentID));
  return [...tasks.map((t) => ({ agent: t.agent, task: t })), ...unasked.map((c) => ({ agent: { id: c.agentID, displayName: c.name }, task: null }))]
    .sort((x, y) => x.agent.displayName.localeCompare(y.agent.displayName));
}

// taskStanding is how an agent reviewing a branch's head stands, as its row of Review agents says it, from an item of
// reviewAgents: its icon and tone, what it does or did, whether its task is still open, and whether it waits for a
// member to start it. A task that ended well, and an agent with no task, stand as the agent's latest review of the head
// does; an agent with neither hasn't reviewed the head. reviews are the head's.
export function taskStanding({ agent, task }, reviews, sha) {
  if (task && task.state === "waiting") return { icon: "circle-pause", tone: "neutral", words: "Waiting for a member to start it", open: true, waiting: true };
  if (task && task.state === "queued") return { icon: "clock", tone: "neutral", words: "Queued", open: true };
  if (task && task.state === "running") return { icon: "loader-circle", tone: "info", words: "Reviewing " + sha, open: true };
  if (task && (task.state === "failed" || task.state === "cancelled")) return { icon: "circle-x", tone: "danger", words: because(capitalized(task.state), task.reason) };
  const review = latestReviews(reviews).find((r) => r.reviewer && r.reviewer.id === agent.id);
  if (!review) return task ? { icon: "message-square", tone: "neutral", words: "Done without a review of " + sha }
    : { icon: "circle-x", tone: "danger", words: "Hasn’t reviewed " + sha, waiting: true };
  if (review.state === "approved") return { icon: "circle-check", tone: "success", words: "Approved " + sha };
  if (review.state === "changes_requested") return { icon: "circle-alert", tone: "warning", words: "Changes requested on " + sha };
  return { icon: "message-square", tone: "neutral", words: "Commented on " + sha };
}

// requiredAgents are the IDs of the agents whose approval b's base requires of it: its reviewer checks'.
export const requiredAgents = (b) => new Set((b.checks || []).filter((c) => c.kind === "reviewer" && c.agentID).map((c) => c.agentID));

// adviceFrom are the reviewers whose latest review of the head requests changes while no check of b requires their
// approval: their change requests hold nothing back, and the merge card shows them as advice. reviews are the head's.
export const adviceFrom = (b, reviews) => {
  const required = requiredAgents(b);
  return latestReviews(reviews).filter((r) => r.state === "changes_requested" && r.reviewer && !required.has(r.reviewer.id)).map((r) => r.reviewer);
};

// reviewsWords is what a base requires of a merge's reviews, as Merge into main says it: how many approvals, and which
// agents must approve; or that it requires none.
export function reviewsWords(reviews) {
  if (!reviews) return "Not required";
  const names = reviews.reviewers || [];
  const words = [reviews.approvals ? plural(reviews.approvals, "approval") : null,
    names.length ? andList(names) + (names.length === 1 ? " approves" : " approve") : null].filter(Boolean);
  return words.length ? words.join(" · ") : "Not required";
}

// shownWatchCount is how many repositories an agent at work names before it counts the rest.
const shownWatchCount = 3;

// reviewsWhat says what an agent reviews as one of the organization's reviewers, as the Overview's Agents at work says
// it: every push, or some, of the repositories its reviewers take today; null for an agent that reviews none.
export function reviewsWhat(reviewers, agentID) {
  const mine = reviewers.filter((r) => r.agent && r.agent.id === agentID);
  const slugs = [...new Set(mine.flatMap((r) => r.takes))];
  if (!slugs.length) return null;
  const every = mine.every((r) => !r.takes.length || (takesEverything(r.branches) && takesEverything(r.paths)));
  const named = slugs.length > shownWatchCount ? [...slugs.slice(0, shownWatchCount), slugs.length - shownWatchCount + " more"] : slugs;
  return "Reviews " + (every ? "every push" : "pushes") + " in " + andList(named);
}
