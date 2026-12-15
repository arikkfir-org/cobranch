import { ansiLines, plainText } from "./ansi.js";
import { api } from "./api.js";
import { h } from "./dom.js";
import { capitalized, fromNow, plural, subject, whenExactly } from "./format.js";
import { deliveryGlyphs, dryBadge, emptyCentred, ended, fact, notesLog, releaseBadge, section, sha, took, tries, wouldChange } from "./environments.js";
import { banner } from "./forms.js";
import { icon } from "./icons.js";
import { logText } from "./logtext.js";
import { principal } from "./principal.js";
import { changesSentence, chartOf } from "./releases.js";
import { render } from "./router.js";
import { duration } from "./runs.js";
import { config, follows } from "./state.js";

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
const rootKinds = { terraform: "Terraform", kubernetes: "Kubernetes", helm: "Helm" };
// rootName is a root's name as the page says it: a delivery to a target that lists no roots has one, named *.
const rootName = (r) => (r.name === "*" ? "All roots" : r.name);
// The containers every root's pod runs before its own, whose logs the page shows only when the root's own has none.
const setupContainers = ["cobranch-checkout", "cobranch-tools"];
// causes are what queued a delivery, as its line says it.
const causes = { push: "pushed", redeliver: "Sync now", resume: "resumed", schedule: "scheduled", drift: "after drift", retry: "a retry" };

// deliveryPage is a delivery's page: its environment's target and its number, its state, and Dry run when it applied
// nothing; a line of its branch, its commit and the commit's subject, what queued it, when it started and how long it
// took; a banner that says why it failed or was cancelled, or what a dry run found; and its Roots card beside the
// selected root's log. To a visitor, and for a delivery that planned no roots, an Empty state takes the cards' place.
// Until the delivery ends, the page reads it again every five seconds, its roots and their logs too, and draws again
// whole once its state changes.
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
  // An environment that was torn down leaves the banner without when it tries again; roots or logs that can't be
  // read, as from a rest-server of the release before while a rollout replaces it, leave the cards saying so.
  const [e, roots, logs] = await Promise.all([
    api("GET", path + "/environments/" + rest[0]).catch(() => null),
    visitor ? [] : api("GET", deliveryPath + "/roots").then((answer) => answer.roots, () => []),
    visitor ? [] : api("GET", deliveryPath + "/logs").then((answer) => answer.logs, (err) => err),
  ]);
  const view = { d, roots, logs };
  const body = h("div", { class: "run-body" });
  const draw = () => body.replaceChildren(...deliveryBody(path, view, visitor, select));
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
    metaLine(at, d), outcome(d, e));
  if (!ended(d)) follow(deliveryPath, view, visitor, header, draw);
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
function metaLine(at, d) {
  const parts = [d.kind === "teardown" ? "tears down what the environment holds" : d.subject ? subject(d.subject) : null,
    [causes[d.trigger] || d.trigger, d.startedBy ? [" by ", principal(d.startedBy)] : null]];
  if (d.state === "waiting") parts.push("waiting for a member to start it");
  else if (!d.startedAt) parts.push(h("span", { title: whenExactly(d.queuedAt) }, "queued " + fromNow(d.queuedAt)));
  else parts.push(h("span", { title: whenExactly(d.startedAt) }, "started " + fromNow(d.startedAt)), took(d.startedAt, d.endedAt));
  return h("p", { class: "run-meta" }, icon("git-branch"),
    h("a", { href: at.branchPage(d.branch), "data-nav": "", title: "Branch " + d.branch }, d.branch),
    d.sha ? sha(at, d.sha) : null,
    h("span", { class: "run-meta-text" }, parts.filter(Boolean).map((p) => ["· ", p, " "])));
}

// sentence ends text with a full stop, unless it ends with one of its own.
const sentence = (text) => (/[.!?]$/.test(text) ? text : text + ".");

// outcome is the banner under a delivery's line: why it failed, and, while it is its environment's newest, when the
// environment tries again or that it gave up; why it was cancelled; or, for a dry run that succeeded, what would
// change, and that nothing was applied.
function outcome(d, e) {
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
// why it shows none.
function deliveryBody(path, view, visitor, select) {
  const { d, roots, logs } = view;
  if (visitor) return [emptyCentred("eye", "Roots and logs are the members’", "The organization’s members read a delivery’s roots and their logs.")];
  if (!roots.length) return [noRoots(d)];
  const picked = roots.find((r) => r.name === new URLSearchParams(location.search).get("root")) || pick(roots);
  const rows = roots.map((r) => rootRow(r, r === picked, () => select(r.name)));
  const card = h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Roots"),
    d.startedAt ? h("span", { class: "card-meta" }, took(d.startedAt, d.endedAt)) : null), h("nav", { "aria-label": "Roots" }, rows));
  const log = rootLog(path, d, picked, logs);
  return [h("div", { class: "run-columns" }, card, picked.release ? h("div", { class: "delivery-root" }, releaseCard(d, picked), log) : log)];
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
    rel.notes ? [section("Notes", "NOTES.txt of revision " + rel.revision), notesLog(rel.notes)]
      : releaseNote(d, r));
}

// releaseNote says why a Helm root's release shows no notes, where that needs saying: the delivery uninstalled it,
// Helm is at work on it, or the root ended before Helm reported.
function releaseNote(d, r) {
  const rel = r.release;
  const reported = rel.revision || rel.status || (rel.changes && rel.changes.length);
  let text = null;
  if (rel.status === "uninstalled") text = "The commit no longer declares this root, so the delivery uninstalled its release.";
  else if (reported) return null;
  else if (r.state === "waiting" && !ended(d)) text = "Helm starts once the roots it depends on succeed; its revision, status and chart show here once it is done.";
  else if (r.state === "running" && !ended(d)) text = "Helm is at work on it; its revision, status and chart show here once it is done.";
  else if (r.state === "skipped" || r.state === "waiting") text = "Helm never ran: the root didn't start.";
  else text = "Helm reported nothing: the root ended before it was done. Its log says why.";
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

// rootLog is the card of a root's log (Log/Line): the root's name, the container the log is of and how long the root
// ran, Live while it's read from the running pod, and Raw, which opens it as text; each line with its number. It
// shows the log of the root's own container, or, when that logged nothing, of the last before it that did, which says
// why the root never reached its own.
function rootLog(path, d, r, logs) {
  const own = Array.isArray(logs) ? logs.filter((l) => l.root === r.name) : [];
  const log = own.find((l) => !setupContainers.includes(l.container) && l.text) || [...own].reverse().find((l) => l.text) || own[own.length - 1] || null;
  const raw = log ? config.restURL + "/v1" + path + "/deliveries/" + d.number + "/logs/" + encodeURIComponent(r.name) + "/" + encodeURIComponent(log.container) : null;
  const meta = [log ? log.container : null, r.startedAt ? duration(r) : null].filter(Boolean).join(" · ");
  return h("section", { class: "card" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, rootName(r)),
      meta ? h("span", { class: "card-meta" }, meta) : null,
      log && log.live ? h("span", { class: "badge-quiet tone-info" }, "Live") : null,
      log && log.text ? h("a", { class: "btn btn-ghost btn-sm", href: raw, target: "_blank", rel: "noopener", title: "Open " + rootName(r) + "'s log as text" }, "Raw") : null),
    h("div", { class: "log" }, log && log.text ? logLines(log.text) : h("p", { class: "log-note" }, noLog(d, r, logs, log))));
}

// logLines are a log's lines, numbered, each as its ANSI codes style it.
const logLines = (text) => ansiLines(text.replace(/\n$/, "")).map((runs, i) => h("div", { class: "log-line" },
  h("span", { class: "log-time" }, String(i + 1)), logText(runs)));

// noLog says why a root shows no log.
function noLog(d, r, logs, log) {
  if (logs instanceof Error) return "The logs couldn't be read: " + logs.message;
  if (log) return log.live ? "Nothing logged yet." : "It logged nothing.";
  if (r.state === "skipped") return "It was skipped" + (r.reason ? ": " + plainText(r.reason) : "") + ".";
  if (r.state === "waiting") return ended(d) ? "It never started." : "It hasn't started yet.";
  if (r.state === "running" || r.state === "applying") return "Nothing logged yet.";
  return "No log was kept for this root.";
}

// follow reads a delivery that hasn't ended again every five seconds while its page shows: the page draws again whole
// once its state changes, and until then its roots and their logs draw again from what it reads.
function follow(deliveryPath, view, visitor, header, draw) {
  const stop = new AbortController();
  follows(stop, "own");
  (async () => {
    while (!stop.signal.aborted) {
      await new Promise((resolve) => setTimeout(resolve, 5000));
      if (stop.signal.aborted || !header.isConnected) return;
      try {
        const now = await api("GET", deliveryPath, undefined, {}, stop.signal);
        if (now.state !== view.d.state) return void render();
        if (visitor) continue;
        const [roots, logs] = await Promise.all([api("GET", deliveryPath + "/roots", undefined, {}, stop.signal).then((answer) => answer.roots),
          api("GET", deliveryPath + "/logs", undefined, {}, stop.signal).then((answer) => answer.logs)]);
        if (!header.isConnected) return;
        Object.assign(view, { d: now, roots, logs });
        draw();
      } catch {
        if (stop.signal.aborted) return;
        // A read that fails leaves the page as it was, and the next one tries again.
      }
    }
  })();
}
