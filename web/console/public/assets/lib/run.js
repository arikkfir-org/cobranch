import { activeTask } from "./agent.js";
import { ansiLines, ansiReader } from "./ansi.js";
import { annotationStatuses } from "./annotations.js";
import { api } from "./api.js";
import { copyBranchName } from "./code.js";
import { h } from "./dom.js";
import { cantStart, cantStartText, capitalized, fromNow, shortSHA, size, subject, whenExactly } from "./format.js";
import { banner } from "./forms.js";
import { icon } from "./icons.js";
import { recrumb } from "./layout.js";
import { newLines } from "./livelog.js";
import { logText } from "./logtext.js";
import { candidateFor } from "./mergequeue.js";
import { principal } from "./principal.js";
import { logFindingsBanner, logFindingsPath } from "./publication.js";
import { render } from "./router.js";
import { began, candidateParts, duration, noRuns, ran, ratesLine, runActions, runLeft, runStates, runStatuses, waited, waitedThenRan } from "./runs.js";
import { base, config, follows } from "./state.js";
import { followStream } from "./stream.js";
import { transcriptCard } from "./task.js";

// stepStates are how a step's state draws in its row and its log's header: its icon, its tone, and, for a step that
// hasn't started, quiet.
const stepStates = {
  succeeded: { word: "Succeeded", icon: "circle-check", tone: "success" },
  failed: { word: "Failed", icon: "circle-x", tone: "danger" },
  running: { word: "Running", icon: "loader-circle", tone: "info" },
  waiting: { word: "Not started", icon: "circle-dashed", quiet: true },
  unknown: { word: "Ran before runs kept their steps' states", icon: "circle", quiet: true },
};
// active are the states of a run that hasn't ended, whose page reads it again until it does.
const active = ["waiting", "queued", "running"];

// repositoryRun is a run's page (Repository · Jobs · Run): its job, number and status, with Start, Cancel or Re-run
// and Download logs; a line of its ref, commit, cause, when it started, how long it ran and which attempt it is; a
// banner when it failed or was cancelled, and, for someone who may decide them, one when its logs hold what looks like
// a secret nobody decided yet, its repository being public; and its steps beside the log of the one selected, or its
// job's definition.
// A webhook's run shows where it posted; an agent's run, its task in place of steps and its transcript in place of a
// log; and a run that hasn't started an Empty state. While it waits, is queued or runs, the page follows its stream:
// its steps, and its logs' lines as they are written (followRun). An agent's run follows its task's transcript stream
// while the task works (followAgentRun). Either draws again once the run's state changes.
export async function repositoryRun({ org, repo, path, at, rest, can, root, fail }) {
  const runPath = path + "/runs/" + encodeURIComponent(rest[0]);
  let r;
  try {
    r = await api("GET", runPath);
  } catch (err) {
    if (err.status !== 404 && err.status !== 400) throw err;
    return [noRuns("search", "No run #" + rest[0], "This repository has no run with that number. Jobs lists every run it has.")];
  }
  recrumb([{ label: org.name, href: base + org.slug }, { label: repo.slug, href: root }, { label: r.job.displayName + " #" + r.number }]);
  const pod = r.definition.kind !== "webhook" && r.definition.kind !== "agent";
  const podStarted = pod && Boolean(r.startedAt);
  // A commit or a first attempt that can't be read leaves the line without its subject or its pusher's name; steps
  // that can't be read, as from a rest-server of the release before while a rollout replaces it, leave those its logs
  // name; logs that can't be read leave the log card saying why.
  // Findings that can't be read leave the banner out.
  const searched = podStarted && !active.includes(r.state) && repo.visibility === "public" && can("repo.manage");
  // A run that hasn't ended, but an agent's, has its steps and logs from its stream.
  const streamed = r.definition.kind !== "agent" && active.includes(r.state);
  const [commit, first, steps, logs, found, artifacts] = await Promise.all([
    api("GET", path + "/commits/" + r.sha).catch(() => null),
    r.rerunOf ? api("GET", path + "/runs/" + r.rerunOf).catch(() => null) : r,
    podStarted && !streamed ? api("GET", runPath + "/steps").then((d) => d.steps, () => []) : [],
    podStarted && !streamed ? api("GET", runPath + "/logs").then((d) => d.logs, (err) => err) : [],
    searched ? api("GET", logFindingsPath(org, repo) + "?run=" + r.number).then((d) => d.findings.filter((f) => !f.decision), () => []) : [],
    // Artifacts that can't be read leave their card out.
    podStarted && !streamed ? api("GET", runPath + "/artifacts").then((d) => d.artifacts, () => []) : [],
  ]);
  const view = { r, commit, first, steps, logs, artifacts, task: await runTask(org, r), live: streamed ? new Map() : null };
  const meta = h("div", { class: "run-meta-slot" });
  const body = h("div", { class: "run-body" });
  const drawMeta = () => meta.replaceChildren(...[metaLine(at, view.r, view.steps, commit, first), ratesLine(view.r.performance, ["run", "runs"]), failure(view.r, can),
    logFindingsBanner(found, root + "/settings/publication")].filter(Boolean));
  const draw = () => {
    drawMeta();
    body.replaceChildren(...runBody(org, path, view, select));
  };
  // refresh draws the run's line, its steps and its log's header again in place, while the stream fills its logs. The
  // log stays as it is, and so do the viewer's selection and place in it. The body draws again whole when the step
  // whose log it shows changed, as when the next step starts.
  const refresh = () => {
    const columns = body.querySelector(".run-columns");
    const picked = view.steps.length ? shownStep(view.steps) : undefined;
    if (!columns || (picked ? picked.name : picked) !== view.shown) return draw();
    drawMeta();
    const [card, side] = columns.children;
    card.replaceWith(stepsCard(view.r, view.steps, picked, select));
    if (!picked) return;
    const log = liveLog(view.live, picked.name);
    side.firstElementChild.replaceWith(stepLogHeader(path, view.r, picked, log, true));
    liveBody(picked, log);
  };
  // refreshTask draws an agent's run's line and its Task card again in place, and its transcript, from view.task as its
  // stream leaves it. The transcript adds its new steps in place itself.
  const refreshTask = () => {
    drawMeta();
    const columns = body.querySelector(".run-columns");
    if (!columns || !view.task) return;
    columns.firstElementChild.replaceWith(taskCard(view, select));
    if (columns.lastElementChild === view.task.transcript.el) view.task.transcript.redraw(view.task.t);
  };
  // select shows a step's log, or the definition (step null), and names it in the address, so a reload or a link keeps it.
  const select = (step) => {
    history.replaceState(history.state, "", location.pathname + (step === null ? "?definition" : step ? "?step=" + encodeURIComponent(step) : ""));
    draw();
  };
  draw();
  // An installation that keeps no logs has none to download once the run ended.
  const downloadable = podStarted && (r.state === "running" || (Array.isArray(logs) && logs.length > 0));
  const header = h("header", { class: "run-header" },
    h("div", { class: "run-title-line" }, icon("bot"), h("h1", { class: "run-title" }, h("span", {}, r.job.displayName), h("span", { class: "run-number" }, "#" + r.number)),
      statusBadge(r), h("div", { class: "run-actions" }, runActions(path, at, r, can, fail), downloadable ? downloadButton(runPath, r, fail) : null)),
    meta);
  if (streamed) await followRun(runPath, view, refresh);
  else if (active.includes(r.state)) followAgentRun(runPath, view, refreshTask);
  return [h("div", { class: "run-page" }, header, body)];
}

// statusBadge is a run's status as its job's annotation says it (Badge/Annotation), its state and why in its tooltip.
function statusBadge(r) {
  const status = Object.entries(runStatuses).find(([, v]) => v.states.includes(r.state))[0];
  const s = annotationStatuses[status];
  return h("span", { class: "badge tone-" + s.tone, title: runStates[r.state].word + (r.reason ? ": " + capitalized(r.reason) : "") }, icon(s.icon), s.word);
}

// metaLine is the line under a run's title: its branch or tag and its commit, linked, then the commit's subject, what
// queued it, when it started or why it hasn't, how long it waited and then ran, by steps as the page has them, how long it has left, for a
// re-run, its attempt, the run it re-runs and who re-ran it, and how many ID tokens it was issued, for which
// audiences. It wraps rather than cut what it says.
// Copy branch name follows a branch. A merge queue candidate's run names the queued branch and the candidate instead.
function metaLine(at, r, steps, commit, first) {
  const tag = r.ref.startsWith("refs/tags/");
  const ref = r.ref.replace(/^refs\/(heads|tags)\//, "");
  const candidate = candidateFor(r.candidate, tag ? null : ref);
  const parts = [commit ? subject(commit.message) : null, cause(r, first)];
  if (r.state === "waiting") parts.push("waiting for a member to start it");
  else if (!r.startedAt) {
    parts.push(h("span", { title: whenExactly(r.queuedAt) }, "queued " + fromNow(r.queuedAt) + (r.state === "queued" && r.reason && !cantStart(r) ? "; " + r.reason : "")));
    // A run that ended before it started waited all along; one that waits says so by when it was queued.
    if (r.endedAt) parts.push("waited " + waited(r));
    else parts.push(runLeft(r));
  }
  else {
    // A member who started a run that waited is named, unless they are who pushed it.
    const starter = r.startedBy && !r.rerunOf && r.startedBy.id !== r.trigger.actorID ? [" by ", principal(r.startedBy)] : "";
    // Its pod waits for the cluster: said here until it is stalled, which the banner says.
    const waits = r.state === "running" && r.startProblem && !cantStart(r) ? "; " + r.startProblem.reason : "";
    parts.push([h("span", { title: whenExactly(r.startedAt) }, "started " + fromNow(r.startedAt) + waits), starter], waitedThenRan(r, steps));
  }
  if (r.rerunOf) {
    parts.push("attempt " + r.attempt, ["re-run of ", h("a", { href: at.run(r.rerunOf), "data-nav": "" }, "#" + r.rerunOf), r.startedBy ? [" by ", principal(r.startedBy)] : null]);
  }
  if (r.idTokensIssued) {
    // The audiences are the members' to see: a visitor reads the count alone.
    const audiences = r.idTokenAudiences?.length ? " for " + r.idTokenAudiences.join(", ") : "";
    parts.push(h("span", { title: "The ID tokens this run asked for, to prove who it is to other systems" },
      r.idTokensIssued + (r.idTokensIssued === 1 ? " ID token" : " ID tokens") + audiences));
  }
  return h("p", { class: "run-meta" }, tag ? icon("tag") : candidate && !candidate.branch ? icon("git-branch") : null,
    candidate ? candidateParts(at, candidate)
      : [tag ? null : at.branchIcon({ name: ref }), h("a", { href: tag ? at.tree(ref) : at.branchPage(ref), "data-nav": "", title: (tag ? "Tag " : "Branch ") + ref }, ref),
        tag ? null : copyBranchName(ref)],
    // A commit that can't be read, as one no live branch reaches is to a visitor, isn't linked.
    commit ? h("a", { href: at.commit(r.sha), "data-nav": "", title: r.sha }, shortSHA(r.sha)) : h("span", { class: "run-meta-sha", title: r.sha }, shortSHA(r.sha)),
    h("span", { class: "run-meta-text" }, parts.filter(Boolean).map((p) => ["· ", p, " "])));
}

// cause says what queued a run, and who did, when the run knows their name: its first attempt's cause, unless a
// member started that one, which hides who pushed.
function cause(r, first) {
  const t = r.trigger;
  const actor = first && first.causedBy && first.causedBy.id === t.actorID ? first.causedBy : null;
  const by = actor ? [" by ", principal(actor)] : "";
  return ({
    push: ["pushed", by],
    tag: ["tagged", by],
    annotation: "after annotation " + t.name + (t.state ? " " + t.state : ""),
    review: ["after a review" + (t.state ? " (" + t.state + ")" : ""), by],
    event: ["event " + t.name + " posted", by],
    schedule: "on its schedule",
    manual: ["run by hand", by],
  })[t.kind] || t.kind;
}

// failure is the banner of a run that failed or was cancelled, saying why, and, for a viewer who may re-run it, what
// Re-run does; an agent's run that succeeded says what its task found; and a run that can't start says so, as
// a warning.
function failure(r, can) {
  if (cantStart(r)) return banner("warning", null, cantStartText(r.startProblem));
  if (r.state === "succeeded" && r.definition.kind === "agent" && r.reason && r.reason !== "Succeeded") return banner("success", null, r.reason);
  if (r.state === "cancelled") return banner("danger", null, capitalized(r.reason || "cancelled") + ".");
  if (r.state !== "failed") return null;
  const branch = r.ref.startsWith("refs/heads/");
  const next = [branch && r.trigger.kind === "push" ? "Every push checks the branch again" : null, can("jobs.run") ? "Re-run tries this commit once more" : null].filter(Boolean);
  return banner("danger", null, "Failed: " + (r.reason || "it ended with an error") + "." + (next.length ? " " + next.join("; ") + "." : ""));
}

// runBody is what a run's page shows under its header: a webhook's card; an agent's task; an Empty state while it has
// no steps; or its Steps card, over its Artifacts card when it kept any, beside the selected step's log, or its
// definition. It keeps in view.shown the step whose
// log it shows: null for the definition.
function runBody(org, path, view, select) {
  const { r, steps, logs } = view;
  view.shown = undefined;
  if (r.definition.kind === "agent") return agentBody(org, view, select);
  if (r.definition.kind === "webhook") {
    const url = r.definition.webhook.url;
    return [h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Webhook")),
      h("p", { class: "card-body card-note" }, (r.startedAt ? "Posted to " + url : "Posts to " + url + " once it starts") + ". Its receiver keeps its own logs."))];
  }
  const shownSteps = steps.length ? steps : keptSteps(logs);
  if (!shownSteps.length) return [notStarted(r)];
  const picked = shownStep(shownSteps);
  view.shown = picked && picked.name;
  const card = stepsCard(r, shownSteps, picked, select);
  const side = view.artifacts.length ? h("div", { class: "run-side" }, card, artifactsCard(path, r, view.artifacts)) : card;
  return [h("div", { class: "run-columns" }, side, picked ? stepLog(path, r, picked, logs, view.live) : definition(r))];
}

// expiry is when an artifact goes, as its row says it: expires in 40 min, in 5 h or in 3 days, kept while delivered
// when a delivery holds it, and nothing where the installation keeps it.
export function expiry(a, now = Date.now()) {
  if (a.held) return "kept while delivered";
  if (!a.expiresAt) return "";
  const minutes = Math.floor((new Date(a.expiresAt) - now) / 60000);
  if (minutes < 1) return "expires soon";
  return "expires in " + (minutes < 60 ? minutes + " min" : minutes < 48 * 60 ? Math.floor(minutes / 60) + " h" : Math.floor(minutes / (24 * 60)) + " days");
}

// artifactsCard is a run's Artifacts card: a row for each artifact it kept, a link that downloads its archive, with
// when it expires.
export function artifactsCard(path, r, artifacts) {
  const rows = artifacts.map((a) => h("a", { class: "step-row step-row-quiet", download: a.name + ".tar", title: "Download " + a.name + ", a tar of " + size(a.sizeBytes),
    href: config.restURL + "/v1" + path + "/runs/" + r.number + "/artifacts/" + encodeURIComponent(a.name) + "/content" },
  icon("archive"), h("span", { class: "step-row-name" }, a.name), expiry(a) ? h("span", { class: "step-row-time" }, expiry(a)) : null));
  return h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Artifacts")), h("nav", { "aria-label": "Artifacts" }, rows));
}

// shownStep is the step whose log a run's page shows: the one the address names, else pick's; null while the page
// shows the definition.
function shownStep(steps) {
  const params = new URLSearchParams(location.search);
  return params.has("definition") ? null : steps.find((s) => s.name === params.get("step")) || pick(steps);
}

// stepsCard is a run's Steps card: a row for each step, picked's selected, and Definition, selected when picked is
// null. Its header says how long the run ran once its first step started.
function stepsCard(r, steps, picked, select) {
  const rows = steps.map((s) => stepRow(s, s === picked, () => select(s.name)));
  rows.push(h("a", { class: "step-row step-row-quiet", href: "?definition", "aria-current": String(picked === null),
    onclick: (e) => { e.preventDefault(); select(null); } }, icon("file-code"), h("span", { class: "step-row-name" }, "Definition")));
  return h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Steps"),
    began(r, steps) ? h("span", { class: "card-meta" }, ran(r, steps)) : null), h("nav", { "aria-label": "Steps" }, rows));
}

// runTask is the task an agent's run started, as {t, transcript}, its transcript read; null for another run, one
// that started none, or a task the viewer may not see.
async function runTask(org, r) {
  if (r.definition.kind !== "agent" || !r.taskNumber) return null;
  const path = "/orgs/" + org.slug + "/tasks/" + r.taskNumber;
  const t = await api("GET", path).catch(() => null);
  if (!t) return null;
  const transcript = transcriptCard(t, org);
  await transcript.read(path).catch(() => false);
  return { t, path, transcript };
}

// taskSteps are how a task's state draws as its run's one step: a cancelled task failed the run, and a task that waits
// for an answer still runs.
const taskSteps = { queued: "waiting", running: "running", waiting: "running", succeeded: "succeeded", failed: "failed", cancelled: "failed" };

// agentBody is an agent's run under its header (Run · Agent): its Task card, with its task's row and Definition,
// beside the task's transcript, with Open task, or the run's definition; an Empty state while the run has no task.
function agentBody(org, view, select) {
  const { r, task } = view;
  if (!task) return [noTask(r)];
  const { t, transcript } = task;
  const card = taskCard(view, select);
  if (new URLSearchParams(location.search).has("definition")) return [h("div", { class: "run-columns" }, card, definition(r))];
  transcript.redraw(t);
  const head = transcript.el.querySelector(".card-header");
  if (!head.querySelector("[data-open-task]")) {
    // In a span, since a card's header draws a link of its own as the Card's link, and Open task is a Ghost button.
    head.append(h("span", { "data-open-task": "" }, h("a", { class: "btn btn-ghost btn-sm", href: base + org.slug + "/agents/" + t.agent.id + "/tasks/" + t.number, "data-nav": "" }, "Open task")));
  }
  return [h("div", { class: "run-columns" }, card, transcript.el)];
}

// taskCard is an agent's run's Task card: its task's row, selected while the page shows the transcript, and Definition.
function taskCard(view, select) {
  const { t } = view.task;
  const picked = !new URLSearchParams(location.search).has("definition");
  const row = stepRow({ name: t.agent.displayName + " #" + t.number, state: taskSteps[t.state] || "waiting", startedAt: t.startedAt, endedAt: t.endedAt, reason: "" }, picked, () => select(""));
  row.href = "?";
  const rows = [row, h("a", { class: "step-row step-row-quiet", href: "?definition", "aria-current": String(!picked),
    onclick: (e) => { e.preventDefault(); select(null); } }, icon("file-code"), h("span", { class: "step-row-name" }, "Definition"))];
  return h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Task"),
    t.startedAt ? h("span", { class: "card-meta" }, duration(t)) : null), h("nav", { "aria-label": "Task" }, rows));
}

// noTask is the Empty state of an agent's run with no task to show: it waits for a member or the controller, it ended
// before it started one, or its task is one the viewer may not see.
function noTask(r) {
  const says = {
    waiting: "The run starts when a member starts it; its agent's task appears here.",
    queued: "The run starts when the controller takes it; its agent's task appears here.",
  }[r.state];
  if (says) return noRuns("clock", "No task yet", says);
  if (r.taskNumber) return noRuns("eye", "Not yours to read", "Its task's assigner, the organization's admins and whoever reads its repository see its task.");
  return noRuns("ban", "No task", "The run ended before it started" + (r.reason ? ": " + r.reason : "") + ".");
}

// keptSteps are the steps of a run that ended before runs kept their steps: its logs' containers, in their order,
// whose states it never kept.
const keptSteps = (logs) => (Array.isArray(logs) ? logs.map((l) => ({ name: l.container, state: "unknown", exitCode: 0, reason: "" })) : []);

// pick is the step a run's page shows unless the address names one: the first that failed, else the one running,
// else the last that started, else the first.
const pick = (steps) => steps.find((s) => s.state === "failed") || steps.find((s) => s.state === "running") ||
  [...steps].reverse().find((s) => s.startedAt) || steps[0];

// stepRow is a step in the Steps card (Run/Step row): its state's icon, its name and how long it ran; a link to its log.
function stepRow(s, selected, open) {
  const st = stepStates[s.state] || stepStates.unknown;
  const glyph = icon(st.icon, st.word + (s.reason ? ": " + s.reason : ""));
  if (st.tone) glyph.classList.add("tone-" + st.tone);
  return h("a", { class: "step-row" + (st.quiet ? " step-row-quiet" : ""), href: "?step=" + encodeURIComponent(s.name), "aria-current": String(selected),
    onclick: (e) => { e.preventDefault(); open(); } },
  glyph, h("span", { class: "step-row-name" }, s.name), s.startedAt ? h("span", { class: "step-row-time" }, duration(s)) : null);
}

// notStarted is the Empty state of a run with no steps yet: it waits for a member, for the cluster or for its pod, it
// ended after it started and its steps aren't kept yet, as a run cancelled while it ran until its pod is swept, or it
// ended before it started.
function notStarted(r) {
  const says = {
    waiting: "The run starts when a member starts it; its steps and logs appear here.",
    queued: "The run starts when the cluster takes it; its steps and logs appear here.",
    running: "The run's pod is starting; its steps and logs appear here.",
  }[r.state];
  const why = r.reason ? ": " + r.reason : "";
  if (says) return noRuns("clock", "No steps yet", says);
  if (r.startedAt) return noRuns("clock", "No steps yet", "The run ended after it started" + why + ". Its steps and logs appear here once they're kept from its pod, which can take a few minutes.");
  return noRuns("ban", "No steps", "The run ended before it started" + why + ".");
}

// stepLog is the card of a step's log (Log/Line): its name, how long it ran and how it exited, Live while it's read
// from the running pod, and Raw, which opens it as text; each line with its time since the step started. A step its
// run's end stopped failed without an exit code, which it doesn't say. While the run's stream fills its logs (live),
// the card holds the log the stream fills.
function stepLog(path, r, s, logs, live) {
  if (live) return h("section", { class: "card" }, stepLogHeader(path, r, s, liveLog(live, s.name), true), liveBody(s, liveLog(live, s.name)));
  const log = Array.isArray(logs) ? logs.find((l) => l.container === s.name) : null;
  return h("section", { class: "card" }, stepLogHeader(path, r, s, log, false),
    h("div", { class: "log" }, log && log.text ? logLines(log, s) : h("p", { class: "log-note" }, noLog(r, s, logs, log))));
}

// stepLogHeader is the header of a step's log card: its name, how long it ran and how it exited, Live while it's read
// from the running pod, and Raw once it has text. A log the stream fills is live.
function stepLogHeader(path, r, s, log, streamed) {
  const failureNote = s.state === "failed" ? [s.reason || null, s.exitCode ? "exited " + s.exitCode : null].filter(Boolean).join(" · ") : null;
  const raw = config.restURL + "/v1" + path + "/runs/" + r.number + "/logs/" + encodeURIComponent(s.name);
  const hasText = streamed ? log.count > 0 : Boolean(log && log.text);
  return h("div", { class: "card-header" }, h("h2", { class: "card-title" }, s.name),
    s.startedAt || failureNote ? h("span", { class: "card-meta" }, [s.startedAt ? duration(s) : null, failureNote].filter(Boolean).join(" · ")) : null,
    streamed || (log && log.live) ? h("span", { class: "badge-quiet tone-info" }, "Live") : null,
    hasText ? h("a", { class: "btn btn-ghost btn-sm", href: raw, target: "_blank", rel: "noopener", title: "Open " + s.name + "'s log as text" }, "Raw") : null);
}

// noLog says why a step shows no log.
function noLog(r, s, logs, log) {
  if (logs instanceof Error) return "The logs couldn't be read: " + logs.message;
  if (log) return log.live ? "Nothing logged yet." : "It logged nothing.";
  if (s.state === "waiting") return active.includes(r.state) ? "It hasn't started yet." : "It never started.";
  if (s.state === "running") return "Nothing logged yet.";
  return logs.length ? "No log was kept for this step." : "This installation keeps no logs: it has no object store for them.";
}

// logLines are a log's lines, each with how long after its step started it was logged: m:ss, or h:mm:ss for every
// line of a step that ran past an hour; a log kept before logs kept their times has none. A line's text is drawn as
// its ANSI codes style it.
function logLines(log, s) {
  const lines = ansiLines(log.text.replace(/\n$/, ""));
  const times = log.times || [];
  const from = new Date(s.startedAt || times[0] || 0).getTime();
  const seconds = times.map((t) => secondsSince(from, t));
  const hours = seconds.some((n) => n >= 3600);
  return lines.map((runs, i) => logLine(runs, times[i], i < seconds.length ? seconds[i] : null, hours));
}

// logLine is a line of a log (Log/Line): how long after its step started it was logged, if it says, and its text as
// its ANSI codes style it.
const logLine = (runs, time, seconds, hours) => h("div", { class: "log-line" },
  h("span", { class: "log-time", title: time ? whenExactly(time) : null }, seconds === null ? "" : clock(seconds, hours)), logText(runs));

// secondsSince is how many whole seconds after from, in milliseconds, time is: none before it.
const secondsSince = (from, time) => Math.max(0, Math.floor((new Date(time).getTime() - from) / 1000));

// liveLog is the log of a container that the run's stream fills, kept in live by container: its element, which keeps
// its lines, how many it holds, each one's seconds since its step started, whether they read as h:mm:ss, and its
// colours' state. It makes the log when live holds none yet.
function liveLog(live, container) {
  if (!live.has(container)) live.set(container, { el: h("div", { class: "log" }), count: 0, seconds: [], hours: false, from: null, read: ansiReader() });
  return live.get(container);
}

// liveBody is a log the stream fills, as its card shows it: its lines, or while it has none, why.
function liveBody(s, log) {
  if (!log.count) log.el.replaceChildren(h("p", { class: "log-note" }, s.state === "waiting" ? "It hasn't started yet." : "Nothing logged yet."));
  return log.el;
}

// addLines adds a log's new lines, as the stream sends them, to the end of the log, which draws nothing again. A line
// the log already holds is left out. A viewer at the bottom of the page stays there, and one who scrolled up stays
// where they are. The log's times all turn to h:mm:ss once a line comes an hour after its step started.
function addLines(view, lines) {
  const log = liveLog(view.live, lines.container);
  const { texts, times } = newLines(log.count, lines);
  if (!texts.length) return;
  const step = view.steps.find((s) => s.name === lines.container);
  log.from ??= new Date((step && step.startedAt) || times[0] || 0).getTime();
  const seconds = times.map((t) => secondsSince(log.from, t));
  if (!log.hours && seconds.some((n) => n >= 3600)) {
    log.hours = true;
    log.el.querySelectorAll(".log-time").forEach((el, i) => { el.textContent = clock(log.seconds[i], true); });
  }
  const scroller = log.el.closest(".app-content");
  const atBottom = scroller && scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 24;
  if (!log.count) log.el.replaceChildren();
  log.el.append(...log.read(texts.join("\n")).map((runs, i) => logLine(runs, times[i], seconds[i], log.hours)));
  log.count += texts.length;
  log.seconds.push(...seconds);
  if (atBottom) scroller.scrollTop = scroller.scrollHeight;
}

// clock is a number of seconds as a log's line says it: m:ss, or h:mm:ss.
function clock(n, hours) {
  const two = (k) => String(k).padStart(2, "0");
  return hours ? Math.floor(n / 3600) + ":" + two(Math.floor(n / 60) % 60) + ":" + two(n % 60) : Math.floor(n / 60) + ":" + two(n % 60);
}

// definition is the card of a run's job as /cobranch.yaml declared it when the run was queued, its lines numbered.
function definition(r) {
  const lines = jobYAML(r.definition);
  return h("section", { class: "card" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Definition"), h("span", { class: "card-meta" }, "/cobranch.yaml · " + r.definition.name)),
    h("div", { class: "log" }, lines.map((text, i) => h("div", { class: "log-line" }, h("span", { class: "log-time" }, String(i + 1)), h("span", { class: "log-text" }, text)))));
}

// downloadButton is Download logs: every step's log, read when pressed, in one text file, each under its name.
function downloadButton(runPath, r, fail) {
  const button = h("button", { class: "btn", type: "button", title: "Download every step's log in one file" }, icon("file-code"), "Download logs");
  button.addEventListener("click", async () => {
    button.disabled = true;
    try {
      const { logs } = await api("GET", runPath + "/logs");
      const text = logs.map((l) => "==> " + l.container + " <==\n" + l.text + (l.text.endsWith("\n") || !l.text ? "" : "\n")).join("\n");
      const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
      h("a", { href: url, download: r.job.displayName.replaceAll("/", "-") + "-" + r.number + ".log" }).click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) {
      fail(err);
    } finally {
      button.disabled = false;
    }
  });
  return button;
}

// followRun follows a run that hasn't ended through its stream (lib/stream.js), while its page shows. The page draws
// again whole once the run's state changes or it ends. Its line, its steps and its log's header draw again in place
// (refresh) when its steps change, and every five seconds for their durations, without a read. Each log's new lines
// are added to its end. followRun answers once the page can draw: at once, or for a running run once its steps came,
// within a second and a half.
function followRun(runPath, view, refresh) {
  const stop = new AbortController();
  follows(stop, "own");
  const ticks = setInterval(() => { if (!document.hidden) refresh(); }, 5000);
  stop.signal.addEventListener("abort", () => clearInterval(ticks), { once: true });
  let ready;
  const drawable = new Promise((resolve) => { ready = resolve; });
  const onEvent = (kind, data) => {
    if (kind === "end" || (kind === "state" && data.state !== view.r.state)) {
      ready();
      // After the page that waited for its steps has drawn, if it did.
      setTimeout(() => { if (!stop.signal.aborted) render(); });
      return true;
    }
    if (kind === "state") {
      view.r = data;
      refresh();
    } else if (kind === "steps") {
      view.steps = data.steps;
      ready();
      refresh();
    } else if (kind === "lines") addLines(view, data);
    return false;
  };
  followStream(runPath + "/log-stream", onEvent, stop.signal)
    .catch(() => {}) // the API refused the stream for good, as for a run the viewer may no longer read: the page stays as it was
    .finally(ready);
  // A webhook's run has no pod, so no steps come.
  if (view.r.state !== "running" || view.r.definition.kind === "webhook") ready();
  return Promise.race([drawable, new Promise((resolve) => setTimeout(resolve, 1500))]);
}

// followAgentRun follows an agent's run that hasn't ended while its page shows. While the run's task works, it follows
// the task's transcript stream (lib/task.js): the Task card draws again in place each time the task changes, and the
// transcript adds each new step. Before the task starts and after it ends, it follows the run's own stream, which sends
// only the run's state, since an agent's run has no pod. The page draws again whole once the run's state changes or
// the run ends. The run's line and the Task card also draw again every five seconds for their durations, without a
// read.
function followAgentRun(runPath, view, refreshTask) {
  const stop = new AbortController();
  follows(stop, "own");
  const ticks = setInterval(() => { if (!document.hidden) refreshTask(); }, 5000);
  stop.signal.addEventListener("abort", () => clearInterval(ticks), { once: true });
  const followTask = view.task && activeTask(view.task.t)
    ? view.task.transcript.follow(view.task.path, (t) => { view.task.t = t; refreshTask(); }, stop.signal)
      .catch(() => {}) // the API refused the stream for good, as for a task the viewer may no longer see: the run's own stream is left
    : Promise.resolve();
  followTask.then(() => {
    if (stop.signal.aborted) return;
    return followStream(runPath + "/log-stream", (kind, data) => {
      if (kind !== "end" && (kind !== "state" || data.state === view.r.state)) return false;
      render();
      return true;
    }, stop.signal);
  }).catch(() => {}); // the API refused the stream for good, as for a run the viewer may no longer read: the page stays as it was
}

// jobYAML is a job's definition as /cobranch.yaml declares it, a line each, under its name: its triggers, queue, timeout,
// permissions, artifacts, secrets and cloud, then its work: a pod spec, a script and its image, a webhook, or an agent.
export function jobYAML(d) {
  const job = { on: d.on };
  if (d.queue) job.queue = d.queue;
  // A duration as the file writes it: 30m for 30m0s, 72h for 72h0m0s.
  const written = (duration) => duration.replace(/(\d)m0s$/, "$1m").replace(/(\d)h0m$/, "$1h");
  if (d.timeout) job.timeout = written(d.timeout);
  job.permissions = d.permissions;
  // An artifact as the file writes it: its size as a number of bytes, and the keys that differ from their defaults.
  const kept = (d.artifacts || []).map((a) => ({ source: a.source, name: a.name, ...(a.sizeBytes ? { size: a.sizeBytes } : {}),
    ...(a.saveOnFailures ? { saveOnFailures: true } : {}), ...(a.retention ? { retention: written(a.retention) } : {}),
    ...(a.required ? {} : { required: false }) }));
  const taken = (d.takes || []).map((t) => ({ artifactName: t.name, target: t.target, ...(t.required ? {} : { required: false }) }));
  if (kept.length || taken.length) job.artifacts = [...kept, ...taken];
  for (const k of ["secrets", "cloud", "pod", "script", "image", "webhook", "agent"]) if (d[k]) job[k] = d[k];
  if (!d.checkout && d.kind !== "webhook" && d.kind !== "agent") job.checkout = false;
  // The job's own keys keep the order above; yamlLines orders those of the objects in it.
  return [d.name + ":", ...Object.entries(job).flatMap(([k, x]) => yamlEntry("  " + k + ":", x, "    "))];
}

// yamlLines writes a JSON object or array as YAML's block style, a line each, indented by pad: a short list of
// scalars in flow style, a string of lines as a literal block, and a scalar quoted only where YAML would read it as
// something else.
function yamlLines(v, pad) {
  if (Array.isArray(v)) {
    return v.flatMap((x) => {
      if (x && typeof x === "object" && !Array.isArray(x) && Object.keys(x).length) {
        const [first, ...more] = yamlLines(x, pad + "  ");
        return [pad + "- " + first.trimStart(), ...more];
      }
      return yamlEntry(pad + "-", x, pad + "  ");
    });
  }
  // The database keeps an object's keys in an order of its own: a pod spec reads best with each container's name and
  // image first and its init containers before its containers, as such files are written.
  const keys = Object.keys(v).sort((a, b) => keyRank(a) - keyRank(b));
  return keys.map((k) => [k, v[k]]).flatMap(([k, x]) => yamlEntry(pad + (/^[A-Za-z0-9_][A-Za-z0-9_./-]*$/.test(k) ? k : JSON.stringify(k)) + ":", x, pad + "  "));
}

// keyRank orders an object's keys as yamlLines writes them: those firstKeys names in its order, then the rest as they
// come.
const firstKeys = ["name", "image", "initContainers", "containers"];
const keyRank = (k) => (firstKeys.includes(k) ? firstKeys.indexOf(k) : firstKeys.length);

// yamlEntry is a value after its key or its dash (head): on the same line when it's a scalar, an empty or a short
// list, else under it, indented by pad.
function yamlEntry(head, x, pad) {
  if (typeof x === "string" && x.includes("\n") && !/^[ \t]/.test(x)) {
    const chomp = x.endsWith("\n\n") ? "+" : x.endsWith("\n") ? "" : "-";
    return [head + " |" + chomp, ...x.replace(/\n$/, "").split("\n").map((l) => (l ? pad + l : ""))];
  }
  if (x === null || typeof x !== "object") return [head + " " + yamlScalar(x)];
  if (Array.isArray(x) ? !x.length : !Object.keys(x).length) return [head + (Array.isArray(x) ? " []" : " {}")];
  if (Array.isArray(x) && x.every((e) => e === null || typeof e !== "object") && JSON.stringify(x).length <= 60) return [head + " [" + x.map(yamlScalar).join(", ") + "]"];
  return [head, ...yamlLines(x, pad)];
}

// yamlScalar is a scalar as YAML writes it: plain unless YAML would read it otherwise (a number, a boolean, null,
// an indicator, a comment or a mapping), then quoted as JSON is.
function yamlScalar(x) {
  if (x === null || x === undefined) return "null";
  if (typeof x !== "string") return String(x);
  const quoted = x === "" || /^([\s,[\]{}#&*!|>'"%@`]|[-?:](\s|$))|\s$|:(\s|$)|\s#|[,[\]{}\n\t]/.test(x) ||
    /^(true|false|yes|no|on|off|y|n|null|~|[-+]?(\d[\d_]*(\.\d*)?|\.\d+)([eE][-+]?\d+)?|0x[\da-fA-F]+|0o[0-7]+)$/i.test(x);
  return quoted ? JSON.stringify(x) : x;
}
