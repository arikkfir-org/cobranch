import { plainText } from "./ansi.js";
import { api, apiPage } from "./api.js";
import { copyBranchName, copyTagName } from "./code.js";
import { queuedNote } from "./deliverywaits.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { fact, healthBadge, notesLog, quiet, releaseBadge, section } from "./facts.js";
import { age, cantStart, capitalized, commitLink, doing, doingOrState, fromNow, plural, shortSHA, timeLeft, whenExactly } from "./format.js";
import { icon } from "./icons.js";
import { readTagged } from "./live.js";
import { popover } from "./menu.js";
import { candidateFor, candidateName, candidateWords } from "./mergequeue.js";
import { chartOf } from "./releases.js";
import { render } from "./router.js";
import { follows } from "./state.js";

// An environment as the Figma file's Branch · Environment and Repository · Delivery screens draw it: its health and
// how it stands as Badge/Quiet, its facts as Fact rows, its objects in a table, and its deliveries, resyncs left out.

// dryBadge marks an environment in dry mode, and a delivery that ran in it: it observed its roots and applied nothing.
export const dryBadge = () => h("span", { class: "badge-quiet tone-info", title: "Plans and compares, and applies nothing" }, "Dry run");

// wouldChange is what a dry delivery that succeeded found: what would change, or that nothing would.
export const wouldChange = (d) => (d.reason ? plainText(d.reason).replace(/^dry run: /i, "") : "nothing would change");

// states are each reconciliation state's Badge/Quiet: Synced, Drift while the controller applies or waits to try
// again, Error once it gave up, and Paused.
const states = {
  sync: ["neutral", "Synced"],
  drift: ["warning", "Drift"],
  error: ["danger", "Error"],
  paused: ["warning", "Paused"],
};
// stateBadge is how e stands; Can't start in its place while d, its delivery that hasn't ended, has failed to start for
// ten minutes.
const stateBadge = (e, d) => [cantStart(d) ? quiet("warning", "Can't start") : quiet(...(states[e.state] || states.drift)), e.dryRun ? dryBadge() : null];

// tries is when the controller tries e again after a failed delivery, in minutes from now, or null when it doesn't.
export const tries = (e) => (e.state === "drift" && e.retryAt ? Math.ceil((new Date(e.retryAt) - Date.now()) / 60000) : null);

// retrying is what e's status line adds after a failed delivery: when the controller tries again, or that it gave up.
function retrying(e) {
  if (e.state === "error") return " · gave up retrying";
  const minuteCount = tries(e);
  if (minuteCount === null) return "";
  return " · tries again " + (minuteCount < 1 ? "now" : "in " + plural(minuteCount, "minute"));
}

// glyphs are each delivery state's icon and tone in a Delivery row.
export const deliveryGlyphs = {
  waiting: ["clock", null, "Waiting"],
  queued: ["circle-dashed", null, "Queued"],
  rendering: ["loader-circle", "info", "Rendering"],
  applying: ["loader-circle", "info", "Applying"],
  deleting: ["loader-circle", "info", "Deleting"],
  succeeded: ["circle-check", "success", "Succeeded"],
  failed: ["circle-x", "danger", "Failed"],
  cancelled: ["ban", null, "Cancelled"],
};
export const ended = (d) => ["succeeded", "failed", "cancelled"].includes(d.state);
const running = (d) => ["rendering", "applying", "deleting"].includes(d.state);

// took is how long from one moment to another, or to now, as a delivery's line says it: 48 s, 3 min, 2 h.
export function took(from, to) {
  const s = Math.max(0, Math.round(((to ? new Date(to) : new Date()) - new Date(from)) / 1000));
  return s < 60 ? s + " s" : s < 3600 ? Math.floor(s / 60) + " min" : Math.floor(s / 3600) + " h";
}

// deliveryLeft says how long a delivery has until it ends, if it goes as its target's deliveries usually do
// (timeLeft): "about 20 s left". It is null once the delivery ended, while it can't start, and without an estimate.
export const deliveryLeft = (d) => (ended(d) || cantStart(d) ? null : timeLeft(d.estimate, d.queuedAt, d.startedAt, [" s", " min", " h"]));

// deliveryWaitedThenRan says how long a delivery waited before it started, how long it ran once it did, and how long
// it has left while it hasn't ended: "waited 1 min · ran 31 s · about 20 s left". A delivery waits in its queue: for
// its commit's jobs, for the delivery before it, or for a member. It waits until now while it waits, and until it
// ended if it never started.
export const deliveryWaitedThenRan = (d) =>
  ["waited " + took(d.queuedAt, d.startedAt || d.endedAt), d.startedAt ? "ran " + took(d.startedAt, d.endedAt) : null, deliveryLeft(d)].filter(Boolean).join(" · ");

// sha links a commit, in Code/Small; with no at.commit, for a viewer who can't read the commits it would link, it shows
// the SHA alone.
export const sha = (at, commit) => at.commit ? h("a", { class: "environment-sha", href: at.commit(commit), "data-nav": "" }, shortSHA(commit))
  : h("span", { class: "environment-sha environment-sha-plain" }, shortSHA(commit));

// standing says how a delivery stands, as an environment's status line says it after its number, in parts: its
// commit links its page through at.commit. It also says whether it says a failure.
function standing(at, d) {
  const reason = d.reason ? ": " + plainText(d.reason) : "";
  if (d.state === "failed") return [["failed " + fromNow(d.endedAt || d.queuedAt) + reason], true];
  if (d.state === "cancelled") return [["cancelled " + fromNow(d.endedAt || d.queuedAt) + reason], false];
  if (d.state === "waiting") return [[plainText(d.reason) || "waits to start"], false];
  if (cantStart(d)) return [["queued " + fromNow(d.queuedAt) + " · " + plainText(d.reason)], false];
  if (d.state === "queued") return [["queued", d.sha ? [" for ", commitLink(at, d.sha)] : "", queuedNote(d, false), andLeft(d)], false];
  if (running(d)) return [[doingOrState(d), d.sha ? [" ", commitLink(at, d.sha)] : "", " · " + deliveryWaitedThenRan(d)], false];
  if (d.dryRun) return [["dry run " + fromNow(d.endedAt) + " · " + deliveryWaitedThenRan(d)], false];
  return [[(d.kind === "resync" ? "resynced " : "delivered ") + fromNow(d.endedAt) + " · " + deliveryWaitedThenRan(d)], false];
}

// andLeft is deliveryLeft after a dot, where a line says it after other words; nothing when deliveryLeft is null.
const andLeft = (d) => (deliveryLeft(d) ? " · " + deliveryLeft(d) : "");

// numbered is how a delivery stands, as an environment's status line says it: its number, then its standing.
function numbered(at, d) {
  const [text, danger] = standing(at, d);
  return [["#" + d.number + " ", text], danger];
}

// statusText is what e's status line says after its revision: its newest delivery, or what it waits for, then the
// last that delivered it, with how long that took; and for a paused environment behind its branch, that the push
// waits. head is its branch's head, when known. It says it in parts, whose commits link their pages through at.commit.
function statusText(at, e, list, head) {
  const newest = list[0];
  const pending = list.find((d) => !ended(d));
  const last = list.find((d) => d.state === "succeeded" && d.kind === "deliver");
  let text, danger = false;
  // A resync is not in list, so a failed one, of found drift or a look at Terraform roots, comes from e's newest of
  // any kind.
  const latest = e.latestDelivery;
  const failed = latest && latest.state === "failed" && (!newest || latest.number >= newest.number) ? latest : null;
  if (failed) {
    [text, danger] = numbered(at, failed);
    text = [text, retrying(e)];
  } else if (newest && newest.state === "cancelled") [text, danger] = numbered(at, newest);
  else if (pending) {
    [text] = numbered(at, pending);
    const busy = pending.state === "queued" && list.find((d) => d !== pending && running(d));
    if (busy) text = [text, ", waiting for #" + busy.number + " to finish " + busy.state];
  } else if (last) {
    text = "#" + last.number + (last.dryRun ? " dry run " : " delivered ") + fromNow(last.endedAt) + " · " + deliveryWaitedThenRan(last) +
      (last.dryRun ? ": " + wouldChange(last) : "");
  }
  else text = "Nothing delivered yet";
  if (e.paused && e.sync === "out_of_sync" && !pending) {
    text = [text, " · ", head && head !== e.revision ? [commitLink(at, head), " was pushed since and waits"] : "a push since waits", " until the environment resumes"];
  }
  return [text, danger];
}

// statusLines are e's status: its health and how it stands, the commit it holds and what its deliveries say, then its
// URL; while a teardown runs, that alone. Its objects are those of the last apply until the teardown ends, so the line
// counts none as remaining.
function statusLines(at, e, list, head) {
  const teardown = list[0] && list[0].kind === "teardown" && !ended(list[0]) ? list[0] : null;
  const url = e.url ? h("p", { class: "environment-line" }, icon("globe"), h("a", { href: e.url, target: "_blank", rel: "noopener" }, e.url)) : null;
  if (teardown) {
    return [h("p", { class: "environment-line" }, quiet("info", "Deleting"), h("span", { class: "environment-text" }, "Teardown #" + teardown.number +
      " deletes what the environment holds · " + (teardown.startedAt ? "started " + fromNow(teardown.startedAt) : "queued " + fromNow(teardown.queuedAt))))];
  }
  const [text, danger] = statusText(at, e, list, head);
  return [h("p", { class: "environment-line" }, healthBadge(e.health), stateBadge(e, list.find((d) => !ended(d))), e.revision ? ["at", sha(at, e.revision)] : null,
    h("span", { class: "environment-text" + (danger ? " tone-danger" : "") }, e.revision ? "· " : "", text)), url];
}

// clusterName says which cluster a target delivers to: its secret's name, for a viewer who may see it, else that a
// secret holds it, or this installation's own.
const clusterName = (t, own) => t.clusterName ? t.clusterName + " (secret)" : t.clusterSecretID ? h("span", { class: "environment-quiet", title: t.clusterSecretID }, "A secret")
  : h("span", { class: own ? null : "environment-quiet" }, own || "This installation");

// why is why an environment is torn down: its branch is gone, or, while the branch lives, main's targets no longer give
// it one. An environment of tags is torn down when main drops it or its tags.
const why = (e, live) => (!e.branch ? "main dropped it or its tags" : live ? "main stopped matching the branch" : "the branch was archived");

// tornDown says when e is torn down: once its branch is gone, or main's targets no longer give it one, and while a
// teardown runs, why it does. live is whether its branch still is.
function tornDown(e, list, live) {
  const teardown = list[0] && list[0].kind === "teardown" && !ended(list[0]) ? list[0] : null;
  if (teardown) return "Now: " + why(e, live) + " " + fromNow(teardown.queuedAt);
  if (!e.branch) return "When main drops it or its tags";
  return e.branch === "main" ? "When main stops matching it" : "When the branch is archived, or when main stops matching it";
}

// rendered names what a root renders: its kind, then its directory, or a chart of a chart repository or a registry
// as a delivery's log names it.
const rendered = (r) => r.kind + " " + (!r.chart ? r.path : r.chart.name + " " + r.chart.version + (r.chart.repository ? " of " + r.chart.repository : ""));

// facts are e's cluster, but to a visitor, its namespace, what its branch's head renders, when it is torn down, and,
// in dry mode, that its deliveries apply nothing.
const facts = (e, list, live, visitor) => h("div", { class: "facts environment-facts" },
  visitor ? null : fact("Cluster", clusterName(e, "This installation’s cluster")),
  fact("Namespace", e.namespace, true),
  fact("Renders", e.renders.length ? e.renders.map(rendered).join(" · ") : h("span", { class: "environment-quiet" }, "Nothing: no root renders for it"), e.renders.length > 0),
  fact("Torn down", tornDown(e, list, live)),
  e.dryRun ? fact("Mode", "Dry run: deliveries plan and compare, and apply nothing") : null);

// objectsTable is what e holds, as its last apply recorded it, each with its kind, health, how much of it is ready and
// its age.
function objectsTable(objects) {
  if (!objects.length) return [section("Objects"), h("p", { class: "card-body card-note environment-note" }, "Nothing applied yet.")];
  const latestDelivery = Math.max(...objects.map((o) => o.delivery || 0));
  const row = (o) => h("tr", {},
    h("td", { class: "cell-mono", title: (o.namespace ? o.namespace + "/" : "") + o.name }, o.name),
    h("td", { class: "cell-muted" }, o.kind),
    h("td", {}, healthBadge(o.health),
      o.message ? h("p", { class: "environment-message" + (o.health === "degraded" ? " tone-danger" : "") }, o.message) : null),
    h("td", {}, o.readiness || ""),
    h("td", { class: "cell-muted", title: o.createdAt ? whenExactly(o.createdAt) : null }, o.createdAt ? age(o.createdAt) : ""));
  return [section("Objects", objects.length + " applied" + (latestDelivery ? " by #" + latestDelivery : "")),
    h("table", { class: "table environment-objects" }, h("thead", {}, h("tr", {}, ["Object", "Kind", "Health", "Ready", "Age"].map((c) => h("th", {}, c)))),
      h("tbody", {}, objects.map(row)))];
}

// openNotes opens a release's notes in a dialog (Repository · Environment · Release notes): what Helm rendered from its
// chart's NOTES.txt for the revision, as Helm stores it.
function openNotes(r) {
  const chart = chartOf(r);
  openDialog({ title: "Notes · " + r.name, body: [h("div", { class: "field-help" }, "NOTES.txt of revision " + r.revision + (chart ? ", chart " + chart : "") + ", as Helm rendered it."),
    notesLog(r.notes)] }).classList.add("release-dialog");
}

// releasesTable is the Helm releases e holds, each with its namespace, chart, revision and Helm's status of it, and
// Notes, which opens what its chart's NOTES.txt rendered; nothing when it holds none.
function releasesTable(releases) {
  if (!releases.length) return null;
  const row = (r) => h("tr", {},
    h("td", { class: "cell-mono", title: "Root " + r.root + (r.delivery ? ", recorded by #" + r.delivery : "") }, r.name),
    h("td", { class: "cell-mono", title: r.namespace }, r.namespace),
    h("td", { class: "cell-muted" }, chartOf(r) || ""),
    h("td", {}, String(r.revision)),
    h("td", {}, r.status ? releaseBadge(r.status) : ""),
    h("td", { class: "environment-release-notes" }, r.notes ? h("button", { class: "btn btn-ghost btn-sm", type: "button", title: "Read the notes of " + r.name + "'s chart",
      onclick: () => openNotes(r) }, "Notes") : null));
  return [section("Releases", plural(releases.length, "release")),
    h("table", { class: "table environment-releases" }, h("thead", {}, h("tr", {}, ["Release", "Namespace", "Chart", "Revision", "Status", ""].map((c) => h("th", {}, c)))),
      h("tbody", {}, releases.map(row)))];
}

// deliveryAside is the end of a Delivery row: when it ended and how long it waited, then ran, why it failed, or what
// it waits on and how long it has left.
function deliveryAside(d) {
  if (d.state === "succeeded") return [fromNow(d.endedAt) + " · " + deliveryWaitedThenRan(d) + (d.dryRun ? " · " + wouldChange(d) : ""), false];
  if (d.state === "failed") return [fromNow(d.endedAt || d.queuedAt) + " · failed" + (d.reason ? ": " + plainText(d.reason) : ""), true];
  if (d.state === "cancelled") return [fromNow(d.endedAt || d.queuedAt) + " · cancelled" + (d.reason ? ": " + plainText(d.reason) : ""), false];
  if (d.state === "waiting") return ["pushed " + fromNow(d.queuedAt) + " · waiting for a member", false];
  if (d.state === "queued") return ["queued " + fromNow(d.queuedAt) + queuedNote(d, cantStart(d)) + andLeft(d), false];
  return ["started " + fromNow(d.startedAt || d.queuedAt) + " · " + doingOrState(d) + andLeft(d), false];
}

// deliveryRow is one of e's deliveries: its state's icon, its number, linking to its page, its commit and the commit's
// subject, or what tears it down, Dry run when it applied nothing, and how it went; Start while it waits, for a viewer holding delivery.run.
function deliveryRow({ path, at, can, fail }, e, d, live) {
  const [glyph, tone, word] = d.kind === "teardown" && d.state !== "failed" ? ["trash-2", null, "Teardown"] : deliveryGlyphs[d.state];
  const mark = icon(glyph, capitalized(doing(d)) || word + (d.reason ? ": " + plainText(d.reason) : ""));
  if (tone) mark.classList.add("tone-" + tone);
  const what = d.kind === "teardown" ? h("span", { class: "delivery-subject" }, "Teardown: " + why(e, live))
    : [sha(at, d.sha), h("span", { class: "delivery-subject", title: d.subject }, d.subject)];
  const [aside, danger] = deliveryAside(d);
  const start = d.state === "waiting" && can("delivery.run") ? h("button", { class: "btn btn-primary btn-sm", type: "button",
    title: "Start #" + d.number + ", delivering " + shortSHA(d.sha) + " to " + e.target.displayName, onclick: () => {
      start.disabled = true;
      api("POST", path + "/deliveries/" + d.number + "/start").then(render).catch((err) => { start.disabled = false; fail(err); });
    } }, icon("play"), "Start") : null;
  return h("li", { class: "delivery-row" }, mark,
    h("a", { class: "delivery-number", href: at.delivery(d.environmentID, d.number), "data-nav": "", title: "Open #" + d.number + ": its roots and their logs" }, "#" + d.number), what,
    d.dryRun ? dryBadge() : null, h("span", { class: "delivery-aside" + (danger ? " tone-danger" : ""), title: whenExactly(d.endedAt || d.startedAt || d.queuedAt) }, aside), start);
}

// deliveriesList is e's deliveries of commits and teardowns, newest first, with a button that lists older ones; the
// page stops following what it shows once the viewer lists them, which a draw would drop.
function deliveriesList(ctx, e, first, live) {
  const list = h("ul", { class: "environment-deliveries" }, first.data.deliveries.map((d) => deliveryRow(ctx, e, d, live)));
  let next = first.next;
  const older = h("button", { class: "btn btn-ghost btn-sm environment-older", type: "button", hidden: !next, onclick: async () => {
    follows(null);
    older.disabled = true;
    try {
      const page = await apiPage(next);
      list.append(...page.data.deliveries.map((d) => deliveryRow(ctx, e, d, live)));
      next = page.next;
      older.hidden = !next;
    } catch (err) {
      ctx.fail(err);
    } finally {
      older.disabled = false;
    }
  } }, "Older deliveries");
  const none = h("p", { class: "card-body card-note environment-note" }, candidateFor(e.candidate, e.branch)
    ? h("span", {}, "No deliveries yet. The merge queue delivers the candidate's commit here.")
    : h("span", {}, "No deliveries yet. A push to ", h("code", {}, e.branch), " delivers it."));
  return [section("Deliveries", "Commits and teardowns; resyncs are not listed", "environment-section-ruled"),
    first.data.deliveries.length ? list : none, older];
}

// act asks the API to redeliver (Sync now), pause or resume e, then draws the page again.
const act = ({ path, fail }, e, verb, button) => {
  if (button) button.disabled = true;
  api("POST", path + "/environments/" + e.id + "/" + verb).then(render).catch((err) => { if (button) button.disabled = false; fail(err); });
};

// actions are e's header buttons: Open where it answers, until a teardown deletes it; Sync now, or Resume while it is paused, for a viewer
// holding delivery.run; and its menu, which pauses or resumes it and, off its own page, opens it.
function actions(ctx, e, list, page) {
  const { at, can } = ctx;
  const may = can("delivery.run");
  const tearing = list[0] && list[0].kind === "teardown" && !ended(list[0]);
  const name = environmentName(e);
  const head = candidateFor(e.candidate, e.branch) ? "the candidate's commit" : e.branch ? "the head of " + e.branch : e.tag ? "tag " + e.tag : "its last tag";
  const open = e.url && !tearing ? h("a", { class: "btn btn-sm", href: e.url, target: "_blank", rel: "noopener", title: "Open " + e.url }, icon("globe"), "Open") : null;
  const main = !may ? null : e.paused ? h("button", { class: "btn btn-primary btn-sm", type: "button", disabled: tearing, title: "Resume " + name + " and deliver " + head,
    onclick: (ev) => act(ctx, e, "resume", ev.currentTarget) }, icon("play"), "Resume")
    : h("button", { class: "btn btn-sm", type: "button", disabled: tearing, title: "Deliver " + head + " to " + name + " again",
      onclick: (ev) => act(ctx, e, "redeliver", ev.currentTarget) }, icon("refresh-cw"), "Sync now");
  // On its own page, the menu holds only Pause or Resume, which a teardown takes away.
  if (page && (!may || tearing)) return [open, main];
  const more = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "More", title: "More" }, icon("ellipsis"));
  more.onclick = () => popover(more, "end", (close) => [
    page ? null : h("a", { class: "menu-item", role: "menuitem", href: at.environment(e.id), "data-nav": "", onclick: close }, icon("globe"), h("span", {}, "Open its page")),
    may && !tearing ? h("button", { class: "menu-item", type: "button", role: "menuitem", onclick: () => { close(); act(ctx, e, e.paused ? "resume" : "pause"); } },
      icon(e.paused ? "play" : "circle-pause"), h("span", {}, e.paused ? "Resume" : "Pause: take no delivery until resumed")) : null]);
  return [open, main, more];
}

// environmentCard is e's card: its target, and its branch or tag on its own page; Open, Sync now or Resume, and its menu;
// its status; its facts; its Helm releases, for a member; its objects; and its deliveries, which it follows with
// ctx.follow(path, tag) as an apply progresses. head is its branch's head, when known, and live whether the branch
// still is.
// On its own page, Copy branch name follows the branch, and Copy tag name the tag.
export async function environmentCard(ctx, e, { page = false, head = "", live = true } = {}) {
  const { path, at, follow, orgCan } = ctx;
  const visitor = !orgCan("org.read");
  const base = path + "/environments/" + e.id;
  const deliveries = base + "/deliveries?" + new URLSearchParams([["kind", "deliver"], ["kind", "teardown"]]);
  // A visitor reads no releases; releases that can't be read, as from a rest-server of the release before while a
  // rollout replaces it, leave the section out.
  const [objectsAnswer, releasesAnswer, first] = await Promise.all([readTagged(base + "/objects"),
    visitor ? null : readTagged(base + "/releases").catch(() => null), apiPage(deliveries)]);
  follow(base + "/objects", objectsAnswer.tag);
  if (releasesAnswer) follow(base + "/releases", releasesAnswer.tag);
  follow(deliveries, first.tag);
  const objects = objectsAnswer.data.objects;
  const releases = releasesAnswer ? releasesAnswer.data.releases : [];
  const list = first.data.deliveries;
  const title = h("h2", { class: "card-title" }, e.target.displayName, page ? [refIcon(e), environmentBranch(at, e)] : null);
  return h("section", { class: "card environment-card", "aria-label": environmentName(e) },
    h("div", { class: "card-header" }, title, actions(ctx, e, list, page)),
    h("div", { class: "environment-status" }, statusLines(at, e, list, head)),
    facts(e, list, live, visitor), releasesTable(releases), objectsTable(objects), deliveriesList(ctx, e, first, live));
}

// shortStanding is how e stands on the Delivery page's row, from its newest delivery of any kind: its number, linking
// to its page, then its standing.
function shortStanding(at, e) {
  const d = e.latestDelivery;
  let text = d ? [" ", standing(at, d)[0]] : ["nothing delivered yet"];
  if (e.paused && e.sync === "out_of_sync" && (!d || ended(d))) text = [text, " · a push since waits until resumed"];
  return [d ? h("a", { class: "environment-delivery", href: at.delivery(e.id, d.number), "data-nav": "", title: "Open #" + d.number + ": its roots and their logs" }, "#" + d.number) : null, text];
}

// environmentName is an environment's target and the branch it delivers, as text, or the tag an environment of tags
// was last given; its target alone before its first tag. A merge queue candidate's environment names the queued branch
// and the candidate instead, since the candidate's own branch is hidden.
function environmentName(e) {
  const candidate = candidateFor(e.candidate, e.branch);
  const ref = candidate ? candidateName(candidate) : e.branch || e.tag;
  return e.target.displayName + (ref ? " of " + ref : "");
}

// refIcon is the icon of the tag an environment delivers; none before its first tag, and none for a branch, whose link
// starts with its status icon (environmentBranch).
const refIcon = (e) => (!e.branch && e.tag ? icon("tag") : null);

// tagLink is the tag an environment or a delivery runs, linking to its history, then Copy tag name.
export const tagLink = (at, tag) => [h("a", { class: "environment-branch", href: at.history(tag), "data-nav": "", title: "Tag " + tag }, tag), copyTagName(tag)];

// environmentBranch is the branch an environment delivers, after its live status icon, linking to its page on tab,
// then Copy branch name. A merge queue candidate's environment shows the queued branch and the candidate instead. It
// has no Copy branch name, since the candidate's own branch is hidden. A visitor's candidate names the merge queue in
// place of the queued branch, after icon/git-branch, with no link. An environment of tags shows the tag it was last
// given.
function environmentBranch(at, e, tab) {
  if (!e.branch) return e.tag ? tagLink(at, e.tag) : null;
  const candidate = candidateFor(e.candidate, e.branch);
  if (!candidate) return [at.branchIcon({ name: e.branch }), h("a", { class: "environment-branch", href: at.branchPage(e.branch, tab), "data-nav": "" }, e.branch), copyBranchName(e.branch)];
  if (!candidate.branch) return [icon("git-branch"), h("span", { class: "candidate-tag" }, "merge queue · " + candidateWords(candidate))];
  return [at.branchIcon({ name: candidate.branch }), h("a", { class: "environment-branch", href: at.branchPage(candidate.branch, tab), "data-nav": "" }, candidate.branch),
    h("span", { class: "candidate-tag" }, "· " + candidateWords(candidate))];
}

// environmentRow is e's row in the Delivery page's Environments card: its target, linking to its page, its health,
// how it stands and its branch or tag; where it answers, the commit it holds and its newest delivery, linking to its page; and Open, until a
// teardown deletes it.
// Copy branch name follows the branch, and Copy tag name the tag.
const environmentRow = (at, e) => h("li", { class: "card-row environment-row" }, icon("globe"),
  h("div", { class: "card-row-text" },
    h("div", { class: "card-row-title" }, h("a", { class: "environment-name", href: at.environment(e.id), "data-nav": "" }, e.target.displayName),
      healthBadge(e.health), stateBadge(e, e.latestDelivery), refIcon(e), environmentBranch(at, e, "environment")),
    h("div", { class: "card-row-meta environment-meta" }, e.url ? [h("span", {}, e.url), "·"] : null, e.revision ? sha(at, e.revision) : null,
      h("span", { class: e.latestDelivery && e.latestDelivery.state === "failed" ? "tone-danger" : null }, shortStanding(at, e)))),
  h("div", { class: "card-row-actions" }, e.url && !(e.latestDelivery && e.latestDelivery.kind === "teardown" && !ended(e.latestDelivery))
    ? h("a", { class: "btn btn-sm", href: e.url, target: "_blank", rel: "noopener", title: "Open " + e.url }, icon("globe"), "Open") : null));

// environmentsCard lists the repository's environments, by target and then branch.
export function environmentsCard(at, envs) {
  const targets = new Set(envs.map((e) => e.target.id)).size;
  return h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Environments"),
    h("span", { class: "card-meta" }, envs.length + " across " + plural(targets, "target"))),
  envs.length ? h("ul", { class: "list" }, envs.map((e) => environmentRow(at, e)))
    : h("p", { class: "card-body card-note" }, "No environments yet. Each target makes one for every branch it matches, on that branch's first push, or one for its tags, with the first that matches."));
}

// targetsCard lists the targets main's /cobranch.yaml declares, their variables unexpanded: to a visitor, without
// their clusters, and without how to change them. Each says the branches it delivers, or its tags and the branch that
// must reach their commits.
export function targetsCard(at, targets, visitor) {
  const delivers = (t) => (t.tags.length ? "tags " + t.tags.join(", ") + (t.reachableFrom ? " on " + t.reachableFrom : "") : t.branches.join(", "));
  const row = (t) => h("tr", {}, h("td", { class: "environment-target" }, t.name), h("td", { class: "cell-mono" }, delivers(t)),
    visitor ? null : h("td", {}, clusterName(t)), h("td", { class: "cell-mono" }, t.namespace), h("td", { class: "cell-mono", title: t.url || null }, t.url || ""));
  return h("section", { class: "card targets-card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Targets")),
    h("table", { class: "table targets-table" + (visitor ? " targets-table-public" : "") }, h("thead", {}, h("tr", {}, ["Target", "Delivers", visitor ? null : "Cluster", "Namespace", "URL"].filter(Boolean).map((c) => h("th", {}, c)))),
      h("tbody", {}, targets.map(row))),
    h("p", { class: "card-body card-note" }, h("span", {}, "Declared under ", h("code", {}, "delivery"), " in ", h("a", { href: at.blob("main", "cobranch.yaml"), "data-nav": "" },
      h("code", {}, "/cobranch.yaml")), " on main." + (visitor ? "" : " Change the file on main to add, rename or drop a target; a branch’s own targets count for nothing."))));
}

// emptyCentred is an Empty state, centred on the page: an icon in a sunken circle, a title and what would fill it.
export const emptyCentred = (glyph, title, text) => h("section", { class: "empty-centred" }, h("div", { class: "empty" },
  h("div", { class: "empty-icon" }, icon(glyph)), h("h2", { class: "empty-title" }, title), h("p", { class: "empty-description" }, text)));

// archivedDeliveries is an archived branch's Environment tab: the deliveries of commits and teardowns to every
// environment it had, newest first, the teardowns its archiving queued among them; or that it had none. Nobody starts
// one there. It follows the first page with ctx.follow(path, tag).
export async function archivedDeliveries(ctx, b) {
  const deliveries = ctx.path + "/archived-branches/" + b.id + "/deliveries?" + new URLSearchParams([["kind", "deliver"], ["kind", "teardown"]]);
  const first = await apiPage(deliveries);
  ctx.follow(deliveries, first.tag);
  if (!first.data.deliveries.length) return [emptyCentred("globe", "No environment", "No target delivered " + b.name + " while it lived.")];
  return [h("section", { class: "card environment-card", "aria-label": "Deliveries of " + b.name },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Environments"), h("span", { class: "card-meta" }, "Torn down when the branch was archived")),
    deliveriesList({ ...ctx, can: () => false }, { branch: b.name }, first, false))];
}

// environmentsOf draws a branch's environments, as its Environment tab does: a card each, or why it has none.
export async function environmentsOf(ctx, b, envs) {
  if (!envs.length) {
    return [emptyCentred("globe", "No environment", "No target in /cobranch.yaml on main matches " + b.name +
      ". Add its pattern to a target’s branches on main to deliver this branch.")];
  }
  return Promise.all(envs.map((e) => environmentCard(ctx, e, { head: b.head })));
}
