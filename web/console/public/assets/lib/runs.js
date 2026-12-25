import { annotationStatuses } from "./annotations.js";
import { plainText } from "./ansi.js";
import { api, apiPage } from "./api.js";
import { copyBranchName } from "./code.js";
import { h } from "./dom.js";
import { cantStart, capitalized, commitLink, plural, shortSHA, since, successRates, timeLeft, whenExactly } from "./format.js";
import { icon, machineAvatar } from "./icons.js";
import { candidateFor, candidateName, candidateWords } from "./mergequeue.js";
import { principalFace } from "./principal.js";
import { go, render } from "./router.js";
import { follows } from "./state.js";

// The run states, drawn as the annotation statuses are.
export const runStates = {
  waiting: { word: "Waiting", icon: "circle-pause", tone: "neutral" },
  queued: { word: "Queued", icon: "clock", tone: "neutral" },
  running: { word: "Running", icon: "loader-circle", tone: "info" },
  succeeded: { word: "Succeeded", icon: "circle-check", tone: "success" },
  failed: { word: "Failed", icon: "circle-x", tone: "danger" },
  cancelled: { word: "Cancelled", icon: "ban", tone: "neutral" },
};
// runStatuses are the words a run's state reads as, the annotations' that the jobs design maps runs onto: Pending while
// it waits or is queued, In progress while it runs, then Successful or Failed, a cancellation reading Failed.
export const runStatuses = {
  pending: { word: "Pending", tone: "neutral", states: ["waiting", "queued"] },
  in_progress: { word: "In progress", tone: "info", states: ["running"] },
  successful: { word: "Successful", tone: "success", states: ["succeeded"] },
  failed: { word: "Failed", tone: "danger", states: ["failed", "cancelled"] },
};
// runStatus is a run's status as Badge/Quiet draws it in a table, its state and why in its tooltip; Can't start, as a
// warning, for a run that can't.
export function runStatus(r) {
  if (cantStart(r)) return h("span", { class: "badge-quiet tone-warning", title: runStates[r.state].word + ": " + r.startProblem.reason }, "Can't start");
  const s = Object.values(runStatuses).find((v) => v.states.includes(r.state));
  return h("span", { class: "badge-quiet tone-" + s.tone, title: runStates[r.state].word + (r.reason ? ": " + capitalized(r.reason) : "") }, s.word);
}

// clock is how long from one moment to another, or to now, as the Jobs table says it: 38s, 4m 12s, 1h 05m.
function clock(from, to) {
  const s = Math.max(0, Math.round(((to ? new Date(to) : new Date()) - new Date(from)) / 1000));
  const two = (n) => String(n).padStart(2, "0");
  return s < 60 ? s + "s" : s < 3600 ? Math.floor(s / 60) + "m " + two(s % 60) + "s" : Math.floor(s / 3600) + "h " + two(Math.floor(s / 60) % 60) + "m";
}

// duration is how long a step, a root or a task ran: until now while it runs, and a dash before it starts.
export const duration = (x) => x.startedAt ? clock(x.startedAt, x.endedAt) : "—";

// began is when a run began to run. A run in a pod begins when its first step starts. The run says when once Cobranch
// kept it, and steps, as its page reads them, say it before then. A run of a webhook or an agent has no steps, so it
// begins when it starts. Until it begins, a run waits: in its queue, then for its pod.
export function began(r, steps = []) {
  if (r.definition.kind === "webhook" || r.definition.kind === "agent") return r.startedAt || null;
  const times = steps.filter((s) => s.startedAt).map((s) => new Date(s.startedAt).getTime());
  return r.stepsStartedAt || (times.length ? new Date(Math.min(...times)).toISOString() : null);
}

// waited is how long a run waited before it began: until now while it waits, and until it ended if it never began.
export const waited = (r, steps = []) => clock(r.queuedAt, began(r, steps) || r.endedAt);

// ran is how long a run ran once it began: until now while it runs, and a dash before it begins.
export function ran(r, steps = []) {
  const at = began(r, steps);
  return at ? clock(at, r.endedAt) : "—";
}

// runLeft says how long a run has until it ends, if it goes as its job's runs usually do (timeLeft): "about 3m left". It
// is null once the run ended, while it can't start, and without an estimate.
export const runLeft = (r, steps = []) => (r.endedAt || cantStart(r) ? null : timeLeft(r.estimate, r.queuedAt, began(r, steps), ["s", "m", "h"]));

// waitedThenRan says how long a run waited, how long it ran once it began, and how long it has left while it hasn't
// ended: "waited 35s · ran 2m 50s · about 1m left".
export const waitedThenRan = (r, steps = []) =>
  ["waited " + waited(r, steps), began(r, steps) ? "ran " + ran(r, steps) : null, runLeft(r, steps)].filter(Boolean).join(" · ");

// ratesLine is the line under a run's or a delivery's own line, which says how often its job's runs, or its target's
// deliveries, succeeded (successRates) over each span of performance; null when none ended in any. nouns name what
// it counts, one and many.
export const ratesLine = (performance, nouns) => (successRates(performance, nouns) ? h("p", { class: "run-meta" }, successRates(performance, nouns)) : null);

// current are the words that the page shown keeps current, each with what says it, and what stops them all.
let current = null;

// keptCurrent is a span that says what say answers. While live, it says it again every five seconds, as a run's page
// says its own times (lib/run.js followRun). That stops when the Console draws the page again or another page, or once
// the span was on the page and no longer is. A page may take more than five seconds to draw, so a span not yet on it
// keeps going, for a minute at most: a draw that another overtook never shows it.
function keptCurrent(say, live, attrs = {}) {
  const span = h("span", attrs, say());
  if (!live) return span;
  if (!current || current.stop.signal.aborted) {
    const kept = current = { words: [], stop: new AbortController() };
    follows(kept.stop, "own");
    const ticks = setInterval(() => {
      kept.words = kept.words.filter((w) => {
        w.shown ||= w.span.isConnected;
        const going = w.shown ? w.span.isConnected : ++w.waitCount < 12;
        if (going && !document.hidden) w.span.textContent = w.say();
        return going;
      });
      if (!kept.words.length) kept.stop.abort();
    }, 5000);
    kept.stop.signal.addEventListener("abort", () => clearInterval(ticks), { once: true });
  }
  current.words.push({ span, say, shown: false, waitCount: 0 });
  return span;
}

// timesKept says how long each of runs waited and ran, as waitedThenRan does, in a span each, in their order. The words
// of a run that hasn't ended stay current (keptCurrent).
export const timesKept = (runs) => runs.map((r) => keptCurrent(() => waitedThenRan(r), !r.endedAt));

// tookInAll says how long runs took in all, from when the first of them was queued until the last ended: "took 4m 49s".
// While one of them hasn't ended, it says how long they have taken: "12m 04s so far". It is null without runs.
export function tookInAll(runs) {
  if (!runs.length) return null;
  const queuedAt = Math.min(...runs.map((r) => Date.parse(r.queuedAt)));
  if (runs.some((r) => !r.endedAt)) return clock(queuedAt) + " so far";
  return "took " + clock(queuedAt, Math.max(...runs.map((r) => Date.parse(r.endedAt))));
}

// pushRunCount is how many of a push's runs a page reads at most, the newest of them.
const pushRunCount = 100;

// pushRuns is the path of the runs at sha on b, under the repository's path: b's alone, so that those of another
// branch at that commit, or of the merge queue's candidate, stay out.
export const pushRuns = (path, b, sha) => path + "/runs?" + new URLSearchParams({ sha, ...runsOf(b), limit: String(pushRunCount) });

// tookInAllKept says tookInAll of runs, a push's as pushRuns reads them, in a span, kept current while one of them
// hasn't ended (keptCurrent). It is null without runs. It is null for as many as a page holds too: the push may have
// older runs, queued before these, so the time would come out too short.
export const tookInAllKept = (runs) =>
  (runs.length && runs.length < pushRunCount ? keptCurrent(() => tookInAll(runs), runs.some((r) => !r.endedAt)) : null);

// runsTable is a repository's runs as the Jobs screen's table draws them, newest first, a page at a time, Older runs
// adding the next under those shown. load shows the page at from, in place of those shown unless adding, and answers
// it, or null when it failed or a later load overtook it.
export function runsTable(path, at, fail) {
  const rows = h("tbody");
  const table = h("table", { class: "table runs-table" },
    h("thead", {}, h("tr", {}, ["Job", "Branch", "Commit", "Status", "Started", "Waited", "Duration", "By"].map((t) => h("th", {}, t)))), rows);
  const more = h("button", { class: "btn btn-sm", type: "button", hidden: true }, "Older runs");
  let next = null;
  let loadCount = 0;
  async function load(from, adding) {
    const generation = ++loadCount;
    more.disabled = true;
    try {
      const page = await apiPage(from);
      if (generation !== loadCount) return null;
      if (!adding) rows.replaceChildren();
      rows.append(...page.data.runs.map((r) => runRow(at, r)));
      next = page.next;
      more.hidden = !next;
      return page;
    } catch (err) {
      if (generation === loadCount) fail(err);
      return null;
    } finally {
      if (generation === loadCount) more.disabled = false;
    }
  }
  more.addEventListener("click", () => load(next, true));
  return { table, more, load };
}

// branchJobs is b's Jobs tab: its pushes, newest first by when their first run was queued, each a card of the runs
// of its jobs at that commit as Annotation rows, the latest attempt of each, with what its annotation found. The head's
// card leads even before any job ran there, with the jobs it starts by hand and, once each of its runs ended, Re-run
// all; the two newest pushes show, N earlier pushes opens the rest of those the branch's latest hundred runs name, and
// Older pushes those the hundred before name, as long as there are more. A request that fails says so and draws none.
// It follows the runs it read with follow(path, tag), until the viewer opens earlier pushes, which a page drawn again
// would close. An archived branch shows the runs it had, by its ID, which tells them from those of a later branch of
// its name.
export async function branchJobs(path, at, b, can, fail, follow) {
  try {
    const runs = path + "/runs?" + new URLSearchParams({ ...runsOf(b), limit: "100" });
    const page = await apiPage(runs);
    follow(runs, page.tag);
    if (!page.data.runs.length && !(b.manualJobs || []).length) {
      return [noRuns("play", "No runs on this branch", b.archivedAt ? "No job ran on it while it lived."
        : ["Jobs run when a push to this branch matches what they name under ", h("code", {}, "on"), ". Manual jobs appear here with a Run button."])];
    }
    const pushes = [b.head, ...pushesIn(page.data.runs, new Set([b.head]))];
    const seen = new Set(pushes);
    const cards = (shas) => Promise.all(shas.map((sha) => pushCard(path, at, b, sha, can, fail)));
    const looking = (open) => () => { follows(null); return open(); };
    // older answers the cards of the pushes the runs from next on name first, and the line that opens those before.
    const older = async (next) => {
      for (let from = next; from;) {
        const p = await apiPage(from);
        const shas = pushesIn(p.data.runs, seen);
        if (shas.length || !p.next) {
          const pushCards = await cards(shas);
          // Only pushes shown are seen, so that a card that fails to load is read again when the line is retried.
          for (const sha of shas) seen.add(sha);
          return [...pushCards, ...(p.next ? [earlierLine("Older pushes", looking(() => older(p.next)), fail)] : [])];
        }
        from = p.next;
      }
      return [];
    };
    const earlier = pushes.slice(2);
    const line = earlier.length ? earlierLine(earlier.length + " earlier push" + (earlier.length === 1 ? "" : "es"),
      looking(async () => [...await cards(earlier), ...(page.next ? [earlierLine("Older pushes", () => older(page.next), fail)] : [])]), fail)
      : page.next ? earlierLine("Older pushes", looking(() => older(page.next)), fail) : null;
    return [...await cards(pushes.slice(0, 2)), line].filter(Boolean);
  } catch (err) {
    fail(err);
    return [];
  }
}

// runsOf is the query that keeps b's runs: a live branch's by its name, an archived one's by its ID.
const runsOf = (b) => (b.archivedAt ? { branchID: b.id } : { branch: b.name });

// pushesIn are the commits runs ran at that seen lacks, newest push first: by when their first run of those was
// queued.
function pushesIn(runs, seen) {
  const first = new Map();
  for (const r of runs) if (!seen.has(r.sha) && (!first.has(r.sha) || r.queuedAt < first.get(r.sha))) first.set(r.sha, r.queuedAt);
  return [...first].sort(([, x], [, y]) => y.localeCompare(x)).map(([sha]) => sha);
}

// earlierLine is the link under a branch's push cards that opens more of them: what load answers takes its place.
function earlierLine(label, load, fail) {
  const open = h("a", { class: "earlier-pushes", href: "#", role: "button" }, label);
  const line = h("p", {}, open);
  open.addEventListener("click", async (e) => {
    e.preventDefault();
    try {
      line.replaceWith(...await load());
    } catch (err) {
      fail(err);
    }
  });
  return line;
}

// pushCard is one push's card on a branch's Jobs tab: when it was pushed (b's last move for its head, else when its
// first run was queued), how long its runs took in all (tookInAll), the latest run of each job at sha on b, by their
// jobs' names, each with its job's annotation there, and, at b's head, the jobs it starts by hand that haven't run
// there, and Re-run all.
async function pushCard(path, at, b, sha, can, fail) {
  const head = sha === b.head;
  // A commit that can't be read leaves its rows without what their annotations found.
  const [list, found] = await Promise.all([api("GET", pushRuns(path, b, sha)),
    api("GET", path + "/commits/" + sha).then((c) => new Map(c.annotations.map((a) => [a.name, plainText(a.summary)])), () => new Map())]);
  const runs = [];
  for (const r of list.runs) if (!runs.some((o) => o.job.id === r.job.id)) runs.push(r);
  const queuedAt = list.runs.reduce((first, r) => (!first || r.queuedAt < first ? r.queuedAt : first), null);
  runs.sort((x, y) => x.job.displayName.localeCompare(y.job.displayName));
  const manual = head ? (b.manualJobs || []).filter((job) => !runs.some((r) => r.job.displayName === job)) : [];
  const ended = runs.length && runs.every((r) => !["waiting", "queued", "running"].includes(r.state));
  const rerun = head && ended && can("jobs.run") ? h("button", { class: "btn btn-sm", type: "button", title: "Run each job again at " + shortSHA(sha) }, "Re-run all") : null;
  rerun?.addEventListener("click", async () => {
    rerun.disabled = true;
    try {
      for (const r of runs) await api("POST", path + "/runs/" + r.number + "/rerun");
      render();
    } catch (err) {
      rerun.disabled = false;
      fail(err);
    }
  });
  const rows = [...runs.map((r) => jobRow(at, r, found.get(r.job.displayName))), ...manual.map((job) => manualRow(path, at, b, job, can, fail))];
  // An archived branch keeps no time of its last move: its head's card says when its first run was queued, as the others.
  const when = (head && b.updatedAt) || queuedAt || b.archivedAt;
  const countLabel = [runs.length ? plural(runs.length, "job") : "no jobs", manual.length ? manual.length + " manual" : null].filter(Boolean).join(" · ");
  const meta = [since(when), tookInAllKept(list.runs), countLabel].filter(Boolean);
  return h("section", { class: "card push-card" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "On ", commitLink(at, sha)),
      h("span", { class: "card-meta", title: whenExactly(when) }, meta.flatMap((part, i) => (i ? [" · ", part] : [part]))), rerun),
    rows.length ? h("ul", { class: "list" }, rows)
      : h("p", { class: "card-body card-note" }, h("span", {}, "No jobs ran on this push: nothing in ", h("code", {}, "/cobranch.yaml"), " names it.")));
}

// jobRow is a run in a push's card (Annotation row, Details off): its status, as its job's annotation says it; its job,
// linking to its page; what the annotation found, or that it waits for a member; its job's avatar; and how long it
// waited, then ran, kept current while it hasn't ended.
function jobRow(at, r, found) {
  const status = Object.entries(runStatuses).find(([, v]) => v.states.includes(r.state))[0];
  const s = annotationStatuses[status];
  const why = r.state === "waiting" ? "Waiting for a member to start it" : cantStart(r) ? "Can't start yet: " + r.startProblem.reason
    : found || (r.reason ? capitalized(r.reason) : "");
  return h("li", { class: "annotation-row" },
    h("span", { class: "tone-" + s.tone }, icon(s.icon, runStates[r.state].word + (r.reason ? ": " + capitalized(r.reason) : ""))),
    h("a", { class: "row-title", href: at.run(r.number), "data-nav": "", title: r.job.displayName + " #" + r.number }, r.job.displayName),
    h("span", { class: "row-description", title: why || null }, why),
    machineAvatar(r.job.displayName), keptCurrent(() => waitedThenRan(r), !r.endedAt, { class: "row-aside", title: r.startedAt ? "Started " + whenExactly(r.startedAt) : null }));
}

// manualRow is a job b's head starts by hand, in its card: its name, and, for a viewer holding jobs.run, Run, which
// starts it at the head and opens its run.
function manualRow(path, at, b, job, can, fail) {
  const run = can("jobs.run") ? h("button", { class: "btn btn-sm", type: "button", title: "Run " + job + " at " + shortSHA(b.head) }, icon("play"), "Run") : null;
  run?.addEventListener("click", () => {
    run.disabled = true;
    api("POST", path + "/branches/" + encodeURIComponent(b.name) + "/jobs/" + encodeURIComponent(job) + "/runs")
      .then((r) => go(at.run(r.number))).catch((err) => { run.disabled = false; fail(err); });
  });
  return h("li", { class: "annotation-row manual-job" }, h("span", { class: "manual-job-icon" }, icon("play", "Manual")),
    h("span", { class: "row-title" }, job), h("span", { class: "row-description" }, "Manual · runs when a member starts it"), run);
}

// noRuns is the card a list of runs shows when it has none: an Empty state saying why, and action under it, if any.
export const noRuns = (glyph, title, text, action = null) => h("section", { class: "card empty-centred" }, h("div", { class: "empty" },
  h("div", { class: "empty-icon" }, icon(glyph)), h("h2", { class: "empty-title" }, title), h("p", { class: "empty-description" }, text), action));

// runRow is a run's row in the Jobs table: its job and number, linking to its page; its branch, linking to its page,
// or tag; its commit; its status; when it started, or was queued while it waits; how long it waited, then ran, and
// how long it has left, kept current while it hasn't ended (keptCurrent); and who caused it.
// Copy branch name follows a branch.
const runRow = (at, r) => {
  const ref = r.ref.replace(/^refs\/(heads|tags)\//, "");
  const candidate = candidateFor(r.candidate, r.ref.startsWith("refs/heads/") ? ref : null);
  return h("tr", {},
    h("td", { class: "cell-mono" }, h("a", { href: at.run(r.number), "data-nav": "" }, r.job.displayName + " #" + r.number)),
    candidate ? h("td", { class: "cell-mono", title: candidateName(candidate) }, candidateBranch(at, candidate))
      : h("td", { class: "cell-mono", title: r.ref.startsWith("refs/tags/") ? "Tag " + ref : ref },
        r.ref.startsWith("refs/heads/") ? h("span", { class: "cell-branch" }, at.branchIcon({ name: ref }), h("a", { href: at.branchPage(ref), "data-nav": "" }, ref), copyBranchName(ref)) : ref),
    h("td", { class: "cell-mono" }, h("a", { href: at.commit(r.sha), "data-nav": "", title: r.sha }, shortSHA(r.sha))),
    h("td", {}, runStatus(r)),
    h("td", { class: "cell-muted", title: whenExactly(r.startedAt || r.queuedAt) }, since(r.startedAt || r.queuedAt)),
    h("td", {}, keptCurrent(() => waited(r), !r.endedAt)),
    h("td", {}, keptCurrent(() => [began(r) ? ran(r) : null, runLeft(r)].filter(Boolean).join(" · ") || "—", !r.endedAt)),
    h("td", {}, causer(r)));
};

// candidateParts show the branch that a merge queue candidate's run tests: the queued branch's live status icon and
// name, linking to its page, then which candidate it is. The candidate's own branch is hidden, so there is no Copy
// branch name.
// A visitor's candidate has no queued branch, so its parts name the merge queue instead, with no link.
export const candidateParts = (at, candidate) => [candidate.branch
  ? [at.branchIcon({ name: candidate.branch }), h("a", { href: at.branchPage(candidate.branch), "data-nav": "" }, candidate.branch)] : h("span", {}, "merge queue"),
  h("span", { class: "candidate-tag" }, "· " + candidateWords(candidate))];
// candidateBranch is the branch cell of a candidate's run in the Jobs table.
const candidateBranch = (at, candidate) => h("span", { class: "cell-branch" }, candidateParts(at, candidate));

// causer is the avatar of who caused a run, by its kind, opening its card: a person, an agent, a job or an API key; its
// job's for a schedule's run; or a dash once whoever caused it is gone.
const causer = (r) => r.causedBy ? principalFace(r.causedBy)
  : r.trigger.kind === "schedule" ? machineAvatar(r.job.displayName + ", on its schedule")
  : h("span", { class: "cell-unassigned", title: "Someone since gone" }, "–");

// runActions are, for a viewer holding jobs.run, Start for a waiting run, Cancel for one that hasn't ended, which
// asks first, and Re-run for one that has, which opens the new run.
export function runActions(path, at, r, can, fail) {
  if (!can("jobs.run")) return null;
  const act = (verb, button, then) => {
    button.disabled = true;
    api("POST", path + "/runs/" + r.number + "/" + verb).then(then).catch((err) => { button.disabled = false; fail(err); });
  };
  const name = r.job.displayName + " #" + r.number;
  const active = ["waiting", "queued", "running"].includes(r.state);
  const start = r.state === "waiting" ? h("button", { class: "btn btn-primary", type: "button", title: "Start " + name,
    onclick: (e) => act("start", e.currentTarget, render) }, icon("play"), "Start") : null;
  const cancel = active ? h("button", { class: "btn", type: "button", title: "Cancel " + name,
    onclick: (e) => confirm("Cancel " + name + "?") && act("cancel", e.currentTarget, render) }, "Cancel") : null;
  const rerun = active ? null : h("button", { class: "btn", type: "button", title: "Run " + name + "'s definition again at its commit",
    onclick: (e) => act("rerun", e.currentTarget, (n) => go(at.run(n.number))) }, "Re-run");
  return [start, cancel, rerun];
}
