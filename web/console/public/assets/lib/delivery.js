import { ansiLines, ansiReader, plainText } from "./ansi.js";
import { api } from "./api.js";
import { copyBranchName } from "./code.js";
import { h, replaceKeepingScroll } from "./dom.js";
import { cantStart, cantStartText, capitalized, fromNow, plural, subject, whenExactly } from "./format.js";
import { deliveryGlyphs, dryBadge, emptyCentred, ended, fact, notesLog, releaseBadge, section, sha, took, tries, wouldChange } from "./environments.js";
import { banner } from "./forms.js";
import { icon } from "./icons.js";
import { newLines, shownLog } from "./livelog.js";
import { logText } from "./logtext.js";
import { candidateFor } from "./mergequeue.js";
import { principal } from "./principal.js";
import { changesSentence, chartOf, releaseNoteText } from "./releases.js";
import { render } from "./router.js";
import { candidateParts, duration } from "./runs.js";
import { config, follows } from "./state.js";
import { followStream } from "./stream.js";

// A delivery's page (Delivery · Dry run, Delivery · Root failed): what it delivered and how it went, and its roots
// beside the log of the one selected.

// rootStates are how a root's state draws in its row: its icon, its tone, and, for one that hasn't run, quiet.
const rootStates = {
  waiting: { word: "Not started", icon: "circle-dashed", quiet: true },
  running: { word: "Running", icon: "loader-circle", tone: "info" },
  applying: { word: "Applying", icon: "loader-circle", tone: "info" },
  succeeded: { word: "Succeeded", icon: "circle-check", tone: "success" },
  failed: { word: "Failed", icon: "circle-x", tone: "danger" },
  skipped: { word: "Skipped", icon: "circle-dashed", quiet: true },
};
const rootKinds = { terraform: "Terraform", kubernetes: "Kubernetes", helm: "Helm", image: "Image", bucket: "Bucket" };
// rootName is a root's name as the page says it: a delivery to a target that lists no roots has one, named *.
const rootName = (r) => (r.name === "*" ? "All roots" : r.name);
// causes are what queued a delivery, as its line says it.
const causes = { push: "pushed", redeliver: "Sync now", resume: "resumed", schedule: "scheduled", drift: "after drift", retry: "a retry" };

// deliveryPage is a delivery's page: its environment's target and its number, its state, and Dry run when it applied
// nothing; a line of its branch, its commit and the commit's subject, what queued it, when it started and how long it
// took; a banner that says why it failed or was cancelled, or what a dry run found; and its Roots card beside the
// selected root's log. To a visitor, and for a delivery that planned no roots, an Empty state takes the cards' place.
// Until the delivery ends, the page follows its stream: its roots, and their logs' lines as they are written
// (followDelivery). It draws again whole once the delivery's state changes.
export async function deliveryPage(ctx) {
  const { path, at, rest, orgCan } = ctx;
  const none = () => [emptyCentred("search", "No delivery #" + rest[1], "This environment has no delivery with that number. Its page lists every delivery it has.")];
  if (!/^[1-9][0-9]*$/.test(rest[1])) return none();
  const deliveryPath = path + "/deliveries/" + rest[1];
  let d;
  try {
    d = await api("GET", deliveryPath);
  } catch (err) {
    if (err.status !== 404 && err.status !== 400) throw err;
    return none();
  }
  if (d.environmentID !== rest[0]) return none();
  const visitor = !orgCan("org.read");
  // A delivery that hasn't ended has its roots and their logs from its stream.
  const streamed = !ended(d);
  // An environment that was torn down leaves the banner without when it tries again; roots or logs that can't be
  // read, as from a rest-server of the release before while a rollout replaces it, leave the cards saying so.
  const [e, roots, logs] = await Promise.all([
    api("GET", path + "/environments/" + rest[0]).catch(() => null),
    visitor || streamed ? [] : api("GET", deliveryPath + "/roots").then((answer) => answer.roots, () => []),
    visitor || streamed ? [] : api("GET", deliveryPath + "/logs").then((answer) => answer.logs, (err) => err),
  ]);
  const view = { d, roots, logs, live: streamed && !visitor ? new Map() : null };
  const body = h("div", { class: "run-body" });
  // The line under the title and its banners, drawn again as the stream brings the delivery and its roots: a start
  // that fails shows there without a change of state.
  const meta = h("div", { class: "run-meta-slot" });
  const drawMeta = () => meta.replaceChildren(...[metaLine(at, view.d, e), outcome(view.d, e), ...rootsCantStart(view.roots)].filter(Boolean));
  // draw draws the body again and keeps the Roots list scrolled where it was. It runs when the viewer picks a root, and
  // when the log the page shows changed.
  const draw = () => {
    drawMeta();
    replaceKeepingScroll(body, ".delivery-roots > nav", ...deliveryBody(path, view, visitor, select));
  };
  // refresh draws the Roots card, the shown log's header and a Helm root's Release card again in place, while the
  // stream fills the logs. The log stays as it is, and so do the viewer's selection and place in it. The body draws
  // again whole when the log it shows changed, as when the root's own container starts to log.
  const refresh = () => {
    drawMeta();
    const picked = view.roots.length ? pickedRoot(view.roots) : null;
    const log = picked && view.live ? liveRootLog(view.live, picked) : null;
    const card = log && log.el.closest(".card");
    if (!card || log !== view.shown || Boolean(picked.release) !== card.parentElement.classList.contains("delivery-root")) return draw();
    // The Roots card keeps where its list was scrolled to.
    const shownRoots = body.querySelector(".run-columns").firstElementChild;
    const scrolledTo = shownRoots.querySelector("nav").scrollTop;
    const roots = rootsCard(view.d, view.roots, picked, select);
    shownRoots.replaceWith(roots);
    roots.querySelector("nav").scrollTop = scrolledTo;
    card.firstElementChild.replaceWith(rootLogHeader(path, view.d, picked, log, true));
    if (picked.release) card.previousElementSibling.replaceWith(releaseCard(view.d, picked));
  };
  // select shows a root's log and names the root in the address, so a reload or a link keeps it.
  const select = (name) => {
    history.replaceState(history.state, "", location.pathname + "?root=" + encodeURIComponent(name));
    draw();
  };
  draw();
  const header = h("header", { class: "run-header" },
    h("div", { class: "run-title-line" }, icon("globe"), h("h1", { class: "run-title" },
      h("a", { class: "delivery-target", href: at.environment(d.environmentID), "data-nav": "", title: "Open the environment" }, d.target), h("span", { class: "run-number" }, "#" + d.number)),
      stateBadge(d), d.dryRun ? dryBadge() : null),
    meta);
  if (streamed) await followDelivery(deliveryPath, view, visitor, refresh);
  return [h("div", { class: "run-page" }, header, body)];
}

// stateBadge is a delivery's state as a Badge draws it, why in its tooltip.
function stateBadge(d) {
  const [glyph, tone, word] = d.kind === "teardown" && !ended(d) ? ["trash-2", "info", "Deleting"] : deliveryGlyphs[d.state];
  return h("span", { class: "badge tone-" + (tone || "neutral"), title: d.reason ? capitalized(plainText(d.reason)) : null }, icon(glyph), word);
}

// metaLine is the line under a delivery's title: its branch and its commit, linked, then the commit's subject, or that
// it tears its environment down, what queued it and who started it, and when it started and how long it took, or
// that it hasn't.
// Copy branch name follows the branch. A merge queue candidate's delivery shows the queued branch and the candidate
// instead, with no Copy branch name: the candidate's own branch is hidden. A visitor's candidate names the merge queue
// in place of the queued branch.
function metaLine(at, d, e) {
  const candidate = candidateFor(e && e.candidate, d.branch);
  const parts = [d.kind === "teardown" ? "tears down what the environment holds" : d.subject ? subject(d.subject) : null,
    [causes[d.trigger] || d.trigger, d.startedBy ? [" by ", principal(d.startedBy)] : null]];
  if (d.state === "waiting") parts.push("waiting for a member to start it");
  else if (!d.startedAt) parts.push(h("span", { title: whenExactly(d.queuedAt) }, "queued " + fromNow(d.queuedAt)));
  else parts.push(h("span", { title: whenExactly(d.startedAt) }, "started " + fromNow(d.startedAt)), took(d.startedAt, d.endedAt));
  return h("p", { class: "run-meta" }, icon("git-branch"),
    candidate ? candidateParts(at, candidate)
      : [h("a", { href: at.branchPage(d.branch), "data-nav": "", title: "Branch " + d.branch }, d.branch), copyBranchName(d.branch)],
    d.sha ? sha(at, d.sha) : null,
    h("span", { class: "run-meta-text" }, parts.filter(Boolean).map((p) => ["· ", p, " "])));
}

// sentence ends text with a full stop, unless it ends with one of its own.
const sentence = (text) => (/[.!?]$/.test(text) ? text : text + ".");

// rootsCantStart are the warning banners of the roots that have failed to start for ten minutes, each named.
const rootsCantStart = (roots) => roots.filter(cantStart).map((r) => banner("warning", null, (r.name === "*" ? "" : "Root " + r.name + ": ") + cantStartText(r.startProblem)));

// outcome is the banner under a delivery's line: that it can't start yet; why it failed, and, while it is its environment's newest, when the
// environment tries again or that it gave up; why it was cancelled; or, for a dry run that succeeded, what would
// change, and that nothing was applied.
function outcome(d, e) {
  if (cantStart(d)) return banner("warning", null, cantStartText(d.startProblem) + " Nothing was delivered.");
  if (d.state === "cancelled") return banner("danger", null, sentence(capitalized(plainText(d.reason) || "cancelled")));
  if (d.state === "failed") {
    const newest = e && e.latestDelivery && e.latestDelivery.number === d.number;
    const minuteCount = newest ? tries(e) : null;
    const next = !newest ? "" : e.state === "error" ? " The environment gave up retrying; a new commit or Sync now tries again."
      : minuteCount === null ? "" : " The environment tries again " + (minuteCount < 1 ? "now" : "in " + plural(minuteCount, "minute")) + ".";
    return banner("danger", null, sentence("Failed: " + (plainText(d.reason) || "it ended with an error")) + next);
  }
  if (d.state === "succeeded" && d.dryRun) {
    return banner("info", null, sentence("Dry run: " + wouldChange(d)) + " Terraform roots were planned and Kubernetes roots compared with the cluster; nothing was applied.");
  }
  return null;
}

// deliveryBody is what a delivery's page shows under its header: its Roots card beside the selected root's log, or
// why it shows none. While the stream fills the logs, it keeps in view.shown the log it shows.
function deliveryBody(path, view, visitor, select) {
  const { d, roots } = view;
  view.shown = undefined;
  if (visitor) return [emptyCentred("eye", "Roots and logs are the members’", "The organization’s members read a delivery’s roots and their logs.")];
  if (!roots.length) return [noRoots(d)];
  const picked = pickedRoot(roots);
  const log = rootLog(path, view, picked);
  return [h("div", { class: "run-columns" }, rootsCard(d, roots, picked, select), picked.release ? h("div", { class: "delivery-root" }, releaseCard(d, picked), log) : log)];
}

// pickedRoot is the root whose log a delivery's page shows: the one the address names, else pick's.
const pickedRoot = (roots) => roots.find((r) => r.name === new URLSearchParams(location.search).get("root")) || pick(roots);

// rootsCard is a delivery's Roots card: a row for each root, picked's selected, and how long the delivery took.
function rootsCard(d, roots, picked, select) {
  const rows = roots.map((r) => rootRow(r, r === picked, () => select(r.name)));
  return h("section", { class: "card delivery-roots" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Roots"),
    d.startedAt ? h("span", { class: "card-meta" }, took(d.startedAt, d.endedAt)) : null), h("nav", { "aria-label": "Roots" }, rows));
}

// releaseCard is a Helm root's Release card above its log (Delivery · Helm release): Helm's status of the revision and
// its number, the release's name, namespace and chart, what a dry run would change, and the notes Helm rendered from
// the chart's NOTES.txt; or, until its pod reports, why it shows no more.
function releaseCard(d, r) {
  const rel = r.release;
  const changes = rel.changes || [];
  const chart = chartOf(rel);
  return h("section", { class: "card delivery-release" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Release", rel.status ? releaseBadge(rel.status) : null),
      rel.revision ? h("span", { class: "card-meta" }, "revision " + rel.revision) : null),
    h("div", { class: "facts" }, fact("Name", rel.name, true), fact("Namespace", rel.namespace, true), chart ? fact("Chart", chart, true) : null,
      changes.length ? fact("Would change", changesSentence(changes)) : null),
    rel.notes ? [section("Notes", rel.revision ? "NOTES.txt of revision " + rel.revision : "NOTES.txt as an install would render it"), notesLog(rel.notes)]
      : releaseNote(d, r));
}

// releaseNote is the note a Helm root's release card ends with when its release shows no notes, where that needs saying.
function releaseNote(d, r) {
  const text = releaseNoteText(r.release, r.state, ended(d));
  return text ? h("p", { class: "card-body card-note" }, text) : null;
}

// noRoots is the Empty state of a delivery with no roots to show: it hasn't planned them yet, or it ended without any,
// as one that ended before it planned them, or before deliveries kept their roots.
function noRoots(d) {
  if (!ended(d)) return emptyCentred("clock", "No roots yet", "The delivery plans its roots once the controller takes it; they and their logs appear here.");
  return emptyCentred("ban", "No roots", "The delivery ended without running a root" + (d.reason ? ": " + plainText(d.reason) : "") + ".");
}

// pick is the root a delivery's page shows unless the address names one: the first that failed, else the one running,
// else the first.
const pick = (roots) => roots.find((r) => r.state === "failed") || roots.find((r) => r.state === "running" || r.state === "applying") || roots[0];

// rootRow is a root in the Roots card (Run/Step row): its state's icon, its name, and, once it started, what runs it
// and for how long; a link to its log.
function rootRow(r, selected, open) {
  const st = rootStates[r.state] || rootStates.waiting;
  const glyph = icon(st.icon, st.word + (r.reason ? ": " + plainText(r.reason) : ""));
  if (st.tone) glyph.classList.add("tone-" + st.tone);
  return h("a", { class: "step-row" + (st.quiet ? " step-row-quiet" : ""), href: "?root=" + encodeURIComponent(r.name), "aria-current": String(selected),
    onclick: (e) => { e.preventDefault(); open(); } },
  glyph, h("span", { class: "step-row-name" }, rootName(r)), r.startedAt ? h("span", { class: "step-row-time" }, rootKinds[r.kind] + " · " + duration(r)) : null);
}

// rootLog is the card of a root's log (Log/Line): its header, and each line with its number. It shows the log of the
// root's own container, or, when that logged nothing, of the last before it that did, which says why the root never
// reached its own (shownLog). While the stream fills the logs (view.live), the card holds the log the stream fills,
// and view.shown keeps it.
function rootLog(path, view, r) {
  const { d, logs, live } = view;
  if (live) {
    const log = liveRootLog(live, r);
    view.shown = log;
    return h("section", { class: "card" }, rootLogHeader(path, d, r, log, true),
      log ? log.el : h("div", { class: "log" }, h("p", { class: "log-note" }, noLog(d, r, logs, log))));
  }
  const log = shownLog(Array.isArray(logs) ? logs.filter((l) => l.root === r.name) : [], (l) => Boolean(l.text));
  return h("section", { class: "card" }, rootLogHeader(path, d, r, log, false),
    h("div", { class: "log" }, log && log.text ? logLines(log.text) : h("p", { class: "log-note" }, noLog(d, r, logs, log))));
}

// rootLogHeader is the header of a root's log card: the root's name, the container the log is of and how long the
// root ran, Live while it's read from the running pod, and Raw, which opens it as text, once it has text. A log the
// stream fills is live while its root runs or applies.
function rootLogHeader(path, d, r, log, streamed) {
  const raw = log ? config.restURL + "/v1" + path + "/deliveries/" + d.number + "/logs/" + encodeURIComponent(r.name) + "/" + encodeURIComponent(log.container) : null;
  const meta = [log ? log.container : null, r.startedAt ? duration(r) : null].filter(Boolean).join(" · ");
  const live = streamed ? r.state === "running" || r.state === "applying" : Boolean(log && log.live);
  const hasText = streamed ? Boolean(log && log.count) : Boolean(log && log.text);
  return h("div", { class: "card-header" }, h("h2", { class: "card-title" }, rootName(r)),
    meta ? h("span", { class: "card-meta" }, meta) : null,
    live ? h("span", { class: "badge-quiet tone-info" }, "Live") : null,
    hasText ? h("a", { class: "btn btn-ghost btn-sm", href: raw, target: "_blank", rel: "noopener", title: "Open " + rootName(r) + "'s log as text" }, "Raw") : null);
}

// logLines are a log's lines, numbered, each as its ANSI codes style it.
const logLines = (text) => ansiLines(text.replace(/\n$/, "")).map((runs, i) => logLine(runs, i + 1));

// logLine is line n of a log (Log/Line): its number, and its text as its ANSI codes style it.
const logLine = (runs, n) => h("div", { class: "log-line" }, h("span", { class: "log-time" }, String(n)), logText(runs));

// noLog says why a root shows no log.
function noLog(d, r, logs, log) {
  if (logs instanceof Error) return "The logs couldn't be read: " + logs.message;
  if (log) return log.live ? "Nothing logged yet." : "It logged nothing.";
  if (r.state === "skipped") return "It was skipped" + (r.reason ? ": " + plainText(r.reason) : "") + ".";
  if (r.state === "waiting") return ended(d) ? "It never started." : "It hasn't started yet.";
  if (r.state === "running" || r.state === "applying") return "Nothing logged yet.";
  return "No log was kept for this root.";
}

// liveRootLog is the log of root r that its page shows, of the logs the stream fills (shownLog), or null while the
// stream sent none of r's.
const liveRootLog = (live, r) => shownLog([...live.values()].filter((l) => l.root === r.name), (l) => l.count > 0);

// addRootLines adds a root's log's new lines, as the stream sends them, to the end of the log, which draws nothing
// again. The logs the stream fills are kept in live by root and container: each one's element, which keeps its lines,
// how many it holds, and its colours' state. A line the log already holds is left out. A viewer at the bottom of the
// page stays there, and one who scrolled up stays where they are.
function addRootLines(live, lines) {
  const name = lines.root + "/" + lines.container;
  if (!live.has(name)) live.set(name, { root: lines.root, container: lines.container, el: h("div", { class: "log" }), count: 0, read: ansiReader() });
  const log = live.get(name);
  const { texts } = newLines(log.count, lines);
  if (!texts.length) return;
  const scroller = log.el.closest(".app-content");
  const atBottom = scroller && scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 24;
  log.el.append(...log.read(texts.join("\n")).map((runs, i) => logLine(runs, log.count + i + 1)));
  log.count += texts.length;
  if (atBottom) scroller.scrollTop = scroller.scrollHeight;
}

// followDelivery follows a delivery that hasn't ended through its stream (lib/stream.js), while its page shows. The
// page draws again whole once the delivery's state changes or it ends. Its Roots card and its log's header draw again
// in place (refresh) when its roots change, and every five seconds for their durations, without a read. Each log's
// new lines are added to its end, and the body draws again once the picked root's shown log changes. A visitor's
// stream holds the delivery alone. followDelivery answers once the page can draw: at once for a visitor, else once
// the roots came, within a second and a half.
function followDelivery(deliveryPath, view, visitor, refresh) {
  const stop = new AbortController();
  follows(stop, "own");
  if (!visitor) {
    const ticks = setInterval(() => { if (!document.hidden) refresh(); }, 5000);
    stop.signal.addEventListener("abort", () => clearInterval(ticks), { once: true });
  }
  let ready;
  const drawable = new Promise((resolve) => { ready = resolve; });
  const onEvent = (kind, data) => {
    if (kind === "end" || (kind === "state" && data.state !== view.d.state)) {
      ready();
      // After the page that waited for its roots has drawn, if it did.
      setTimeout(() => { if (!stop.signal.aborted) render(); });
      return true;
    }
    if (kind === "state") {
      view.d = data;
      refresh();
    } else if (kind === "roots") {
      view.roots = data.roots;
      ready();
      refresh();
    } else if (kind === "lines") {
      addRootLines(view.live, data);
      const picked = view.roots.length ? pickedRoot(view.roots) : null;
      if (picked && picked.name === data.root && liveRootLog(view.live, picked) !== view.shown) refresh();
    }
    return false;
  };
  followStream(deliveryPath + "/log-stream", onEvent, stop.signal)
    .catch(() => {}) // the API refused the stream for good, as for a delivery the viewer may no longer read: the page stays as it was
    .finally(ready);
  if (visitor) ready();
  return Promise.race([drawable, new Promise((resolve) => setTimeout(resolve, 1500))]);
}
