import { h } from "./dom.js";
import { fact, healthBadge, healths, notesLog, quiet, releaseBadge, section } from "./facts.js";
import { capitalized, fromNow, plural, whenExactly } from "./format.js";
import { changesSentence, chartOf, releaseNoteText } from "./releases.js";

// The card a delivery's page shows above the selected root's log, made for the root's kind (Delivery · Root · Image,
// Bucket, Terraform, Kubernetes and Helm): what the root's pod reported of it, or, for a root that applies objects,
// what its environment holds of it. A root that reported nothing shows its log alone.

// shownObjectCount is how many of a bucket's changed objects its card lists before Show all.
const shownObjectCount = 8;
// reportedResourceCount is how many of a plan's resources a Terraform root's pod reports at most.
const reportedResourceCount = 500;

// imageStates, bucketStates and terraformStates are each kind's root states as Badge/Quiet draws them.
const imageStates = { copying: ["info", "Copying"], published: ["success", "Published"], unchanged: ["neutral", "Unchanged"],
  pending: ["warning", "Would copy"], failed: ["danger", "Failed"] };
const bucketStates = { publishing: ["info", "Publishing"], published: ["success", "Published"], unchanged: ["neutral", "Unchanged"],
  pending: ["warning", "Would publish"], failed: ["danger", "Failed"] };
const terraformStates = { unchanged: ["neutral", "Unchanged"], planned: ["warning", "Planned"], applying: ["info", "Applying"],
  applied: ["success", "Applied"], destroying: ["info", "Destroying"], destroyed: ["neutral", "Destroyed"], failed: ["danger", "Failed"] };
// destinationStates are what an image root's pod did or found at a destination.
const destinationStates = { copied: ["success", "Copied"], present: ["neutral", "Already in place"], missing: ["warning", "Missing"],
  differs: ["warning", "Differs"] };
// objectStates are what a bucket root's pod did to an object or found of it, each with the word its count takes and
// what a delivery would do about one a dry delivery found.
const objectStates = {
  written: { tone: "success", word: "Written", counted: "written" },
  deleted: { tone: "warning", word: "Deleted", counted: "deleted" },
  missing: { tone: "warning", word: "Missing", counted: "missing", would: "Write it" },
  differs: { tone: "warning", word: "Differs", counted: "differ", would: "Write it" },
  extra: { tone: "warning", word: "Extra", counted: "extra", would: "Delete it" },
  unchanged: { tone: "neutral", word: "Unchanged", counted: "unchanged" },
};
// resourceActions are what a Terraform plan does to a resource; one it deletes and creates, it replaces.
const resourceActions = { create: ["success", "Create"], update: ["info", "Update"], delete: ["danger", "Delete"], replace: ["warning", "Replace"] };
// resourceResults are how the apply of a plan ended for a resource.
const resourceResults = { applied: ["success", "Applied"], failed: ["danger", "Failed"], unreached: ["neutral", "Not reached"] };
// objectActions are what a root's apply did to an object.
const objectActions = { created: ["success", "Created"], configured: ["info", "Configured"], unchanged: ["neutral", "Unchanged"],
  pruned: ["warning", "Pruned"] };
// worstFirst are an object's healths, the one a root's card takes first.
const worstFirst = ["degraded", "missing", "progressing", "unknown", "healthy"];

const badge = (states, state) => quiet(...(states[state] || ["neutral", capitalized(state)]));
const none = () => h("span", { class: "cell-muted" }, "—");
// shortDigest is a digest as a table shows it: its algorithm and its first twelve digits.
const shortDigest = (digest) => digest.replace(/^(sha256:[0-9a-f]{12}).*$/, "$1");

// card is a root's card: what it is and its state, when its pod reported, and its facts, sections and tables.
const card = (title, state, reportedAt, ...body) => h("section", { class: "card root-card" },
  h("div", { class: "card-header" }, h("h2", { class: "card-title" }, title, state),
    reportedAt ? h("span", { class: "card-meta", title: whenExactly(reportedAt) }, "reported " + fromNow(reportedAt)) : null), body);

// table is a root's table of rows under its columns' names; cls sizes its columns.
const table = (cls, columns, rows) => h("table", { class: "table root-table " + cls },
  h("thead", {}, h("tr", {}, columns.map((c) => h("th", {}, c)))), h("tbody", {}, rows));

const dependsOn = (r) => (r.dependsOn && r.dependsOn.length ? fact("Depends on", r.dependsOn.join(", "), true) : null);
const note = (text) => h("p", { class: "card-body card-note" }, text);

// rootCard is the card of root r, of a delivery to environment e, or null for one with nothing to show of its kind:
// reports hold what the delivery's pods reported of its image, bucket and Terraform roots, and the objects its
// environment holds; ended says whether the delivery has, and look whether it looked for drift.
export function rootCard(r, { e, reports, ended, look }) {
  const named = (list) => (list || []).find((report) => report.name === r.name);
  if (r.kind === "image") return named(reports.image) ? imageCard(r, named(reports.image), look) : null;
  if (r.kind === "bucket") return named(reports.bucket) ? bucketCard(r, named(reports.bucket)) : null;
  if (r.kind === "terraform") return named(reports.terraform) ? terraformCard(r, named(reports.terraform)) : null;
  // An object applied before roots applied apart names none, as the one root of a delivery that lists none.
  const objects = touchedObjects((reports.objects || []).filter((o) => (o.root || "*") === r.name), r.objects || []);
  if (r.kind === "helm") return r.release ? releaseCard(r, objects, ended) : null;
  return objects.length ? kubernetesCard(r, e, objects) : null;
}

// imageCard is an image root's card: its source and the digest it resolved to, what a look for drift put
// back or that a dry delivery copied nothing, and each destination with what the pod did or found there and the digest
// it wrote over, or what a delivery would do.
function imageCard(r, image, look) {
  const dry = image.state === "pending";
  const destinations = image.destinations || [];
  const replacedCount = destinations.filter((d) => d.replacedDigest).length;
  const changeCount = destinations.filter((d) => d.state !== "present").length;
  const would = (d) => (d.state === "differs" ? "Replace it" : d.state === "missing" ? "Copy it" : none());
  const row = (d) => h("tr", {}, h("td", { class: "cell-mono", title: d.reference }, d.reference), h("td", {}, badge(destinationStates, d.state)),
    dry ? h("td", { class: "cell-muted", title: d.state === "differs" ? "It holds " + d.digest : null }, would(d))
      : h("td", { class: "cell-mono", title: d.replacedDigest || null }, d.replacedDigest ? shortDigest(d.replacedDigest) : "–"));
  return card("Image", badge(imageStates, image.state), image.reportedAt,
    h("div", { class: "facts" }, fact("Source", image.source, true), image.sourceDigest ? fact("Digest", image.sourceDigest, true) : null,
      look && !dry && replacedCount ? fact("Drift", replacedCount + " of " + plural(destinations.length, "tag") + " held another image, and "
        + (replacedCount === 1 ? "was" : "were") + " put back") : null,
      dry ? fact("Dry run", "Nothing was copied") : null, dependsOn(r)),
    section("Destinations", dry ? changeCount + " of " + plural(destinations.length, "tag") + " would change"
      : plural(destinations.length, "tag") + " · " + changeCount + " copied"),
    destinations.length ? table("root-destinations", ["Destination", "State", dry ? "A delivery would" : "Replaced"], destinations.map(row))
      : note("It reported no destinations."));
}

// countsSentence says a bucket root's objects by state: 12 written · 3 deleted · 233 unchanged.
export const countsSentence = (counts) => Object.keys(objectStates).filter((state) => counts[state])
  .map((state) => counts[state] + " " + objectStates[state].counted).join(" · ") || "None";

// bucketCard is a bucket root's card: its source, the bucket it publishes to, its objects counted by state, and the
// objects it changed, or that a dry delivery found to change; those it left as they were are counted, not listed. A
// long list shows its first rows, and Show all the rest of those the pod reported.
function bucketCard(r, bucket) {
  const dry = bucket.state === "pending";
  const counts = bucket.counts || {};
  const totalCount = Object.values(counts).reduce((sum, n) => sum + n, 0);
  const changedCount = totalCount - (counts.unchanged || 0);
  const changed = (bucket.objects || []).filter((o) => o.state !== "unchanged");
  const row = (o) => {
    const st = objectStates[o.state] || { tone: "neutral", word: capitalized(o.state) };
    return h("tr", {}, h("td", { class: "cell-mono", title: o.key }, o.key), h("td", {}, quiet(st.tone, st.word)),
      dry ? h("td", { class: "cell-muted" }, st.would || none()) : null);
  };
  const rows = h("tbody", {}, changed.slice(0, shownObjectCount).map(row));
  const more = changed.length > shownObjectCount ? h("p", { class: "card-body card-note root-more" },
    h("span", {}, "Showing " + shownObjectCount + " of the " + plural(changedCount, "object") + " it " + (dry ? "would change" : "changed") + "."
      + (counts.unchanged ? " The " + counts.unchanged + " unchanged are counted, not listed." : "")),
    h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => { rows.append(...changed.slice(shownObjectCount).map(row)); more.remove(); } },
      "Show all " + changed.length)) : null;
  return card("Bucket", badge(bucketStates, bucket.state), bucket.reportedAt,
    h("div", { class: "facts" }, fact("Source", bucket.source, true),
      fact("Destination", (bucket.bucket ? bucket.bucket + " · " : "") + bucket.destination, true),
      fact("Objects", countsSentence(counts)), dry ? fact("Dry run", "Nothing was written or deleted") : null, dependsOn(r)),
    section("Objects", changedCount + (dry ? " would change of " : " changed of ") + totalCount),
    changed.length ? [h("table", { class: "table root-table " + (dry ? "root-destinations" : "root-objects-written") },
      h("thead", {}, h("tr", {}, ["Object", "State", dry ? "A delivery would" : null].filter(Boolean).map((c) => h("th", {}, c)))), rows), more]
      : note(changedCount ? "It reported none of the objects it changed." : "Every object already matched: nothing to write or delete."));
}

// planSentence says a Terraform plan's counts: 2 to add · 1 to change · 1 to destroy, or No changes.
export const planSentence = (t) => [[t.addCount, "add"], [t.changeCount, "change"], [t.destroyCount, "destroy"]]
  .filter(([n]) => n).map(([n, verb]) => n + " to " + verb).join(" · ") || "No changes";

// resourceAction is what a plan does to a resource, as its row says it.
export const resourceAction = (actions) => (actions.includes("delete") && actions.includes("create") ? "replace" : actions[0]);

// resultsSentence counts a plan's resources by how its apply ended for them: 4 planned · 1 applied · 1 failed · 2 not
// reached.
export const resultsSentence = (resources) => [resources.length + " planned", ...Object.entries(resourceResults)
  .map(([result, [, word]]) => [resources.filter((res) => res.result === result).length, word.toLowerCase()])
  .filter(([n]) => n).map(([n, word]) => n + " " + word)].join(" · ");

// resultCell is how the apply ended for a resource, with Terraform's error beneath the badge of one that failed.
const resultCell = (res) => (res.error ? h("td", { class: "cell-two-lines" }, h("span", {}, badge(resourceResults, res.result)), h("span", {}, res.error))
  : h("td", {}, res.result ? badge(resourceResults, res.result) : none()));

// outputsTable is a Terraform root's outputs: each one's name, and its value or that it is sensitive.
const outputsTable = (outputs) => table("root-outputs", ["Output", "Value"], outputs.map((o) => h("tr", {}, h("td", { class: "cell-mono", title: o.name }, o.name),
  o.sensitive ? h("td", {}, quiet("neutral", "Sensitive")) : h("td", { class: "cell-mono" }, o.value || none()))));

// terraformCard is a Terraform root's card: why it failed, its plan's counts, each resource the plan touches with what
// it does to it, the names of the attributes it changes and, once its apply ended, how it ended for the resource, and
// the root's outputs. The plan's values are never reported, and neither are sensitive outputs'; how far a failed apply
// got is in its log when its pod reported no results.
function terraformCard(r, terraform) {
  const resources = terraform.resources || [];
  const outputs = terraform.outputs || [];
  const failed = terraform.state === "failed";
  const ended = resources.some((res) => res.result);
  const row = (res) => h("tr", {}, h("td", { class: "cell-mono", title: res.address }, res.address),
    h("td", {}, badge(resourceActions, resourceAction(res.actions || []))),
    h("td", { class: "cell-mono" }, res.attributes && res.attributes.length ? res.attributes.join(", ") : "–"), ended ? resultCell(res) : null);
  const meta = !resources.length ? "none touched" : failed && ended ? resultsSentence(resources)
    : failed ? resources.length + " planned · which of them were applied is only in the log"
      : resources.length + (terraform.state === "planned" || terraform.state === "applying" ? " planned" : " touched") + " · the plan’s values are never shown";
  const reason = [r.reason ? capitalized(r.reason).replace(/[.!?]?$/, ".") : "", ended ? "" : "The log says how far the apply got."].filter(Boolean).join(" ");
  const sensitiveCount = outputs.filter((o) => o.sensitive).length;
  return card("Terraform", badge(terraformStates, terraform.state), terraform.reportedAt,
    h("div", { class: "facts" }, failed && reason ? fact("Reason", reason) : null, fact("Plan", planSentence(terraform)), dependsOn(r)),
    section("Resources", meta),
    resources.length ? [table(ended ? "root-resources-applied" : "root-resources", ["Resource", "Action", "Changed attributes", ended ? "Apply" : null]
      .filter(Boolean), resources.map(row)),
    resources.length >= reportedResourceCount ? note("Showing the first " + resources.length + " resources its plan touches; its log has them all.") : null]
      : note(failed ? "It failed before its plan was reported." : "Its plan touches no resources: what is live matches the commit."),
    outputs.length ? [section("Outputs", plural(outputs.length, "output") + (sensitiveCount ? " · " + sensitiveCount + " sensitive" : "")), outputsTable(outputs)] : null);
}

// touchedObjects are the objects a root's card lists: those its environment holds of it, held, each with what the
// delivery's apply did to it where touched says, and then those the apply pruned, which a torn-down environment may
// still hold.
export function touchedObjects(held, touched) {
  const key = (o) => [o.group || "", o.kind, o.namespace || "", o.name].join("/");
  const actions = new Map(touched.map((o) => [key(o), o.action]));
  const kept = new Set(held.map(key));
  return [...held.map((o) => ({ ...o, action: actions.get(key(o)) })), ...touched.filter((o) => o.action === "pruned" && !kept.has(key(o)))]
    .sort((a, b) => (a.action === "pruned") - (b.action === "pruned"));
}

// objectsSentence counts a root's objects by health: 6 applied · 5 healthy · 1 progressing.
export const objectsSentence = (objects) => [objects.length + " applied", ...worstFirst.slice().reverse()
  .map((health) => [objects.filter((o) => o.health === health).length, health]).filter(([n]) => n).map(([n, health]) => n + " " + health)].join(" · ");

// objectsTable is the objects a root applied, as its environment holds them now, and those it pruned: each with its
// kind, what the delivery's apply did to it, its health and how much of it is ready. A pruned one has neither, though
// a torn-down environment's last inventory still holds what it last read of it.
const objectsTable = (objects) => table("root-objects", ["Object", "Kind", "Apply", "Health", "Ready"], objects.map((o) => {
  const pruned = o.action === "pruned";
  return h("tr", {}, h("td", { class: "cell-mono", title: (o.namespace ? o.namespace + "/" : "") + o.name }, o.name),
    h("td", { class: "cell-muted" }, o.kind), h("td", {}, o.action ? badge(objectActions, o.action) : none()),
    h("td", { title: pruned ? null : o.message || null }, pruned ? none() : healthBadge(o.health)), h("td", {}, pruned ? none() : o.readiness || none()));
}));

// prunedSentence counts the objects of a root that holds none but those its delivery pruned: 3 objects pruned.
const prunedSentence = (objects) => plural(objects.length, "object") + " pruned";

// kubernetesCard is the card of a root that applies manifests: the worst health among its objects, its environment's
// namespace, its objects counted by health, and each object as the environment holds it now, with what the delivery's
// apply did to it and the delivery that last applied them, and then those it pruned; of a root the delivery didn't
// run, those it pruned alone.
function kubernetesCard(r, e, objects) {
  const held = objects.filter((o) => o.action !== "pruned");
  const worst = worstFirst.find((health) => held.some((o) => (healths[o.health] ? o.health : "unknown") === health));
  const latestDelivery = Math.max(0, ...held.map((o) => o.delivery || 0));
  return card("Kubernetes", worst ? healthBadge(worst) : null, null,
    h("div", { class: "facts" }, e && e.namespace ? fact("Namespace", e.namespace, true) : null,
      fact("Objects", held.length ? objectsSentence(held) : prunedSentence(objects)), dependsOn(r)),
    section("Objects", held.length ? held.length + " applied" + (latestDelivery ? " by #" + latestDelivery : "") : prunedSentence(objects)),
    objectsTable(objects));
}

// releaseCard is a Helm root's Release card (Delivery · Root · Helm): Helm's status of the revision and its number,
// the release's name, namespace and chart, what a dry run would change, the objects of the release as the environment
// holds them now with what the revision did to each, those it pruned, and the notes Helm rendered from the chart's NOTES.txt; or, until its pod reports, why it shows no
// more. Of an uninstall, the objects are those it deleted, pruned.
function releaseCard(r, objects, ended) {
  const rel = r.release;
  const changes = rel.changes || [];
  const chart = chartOf(rel);
  const noteText = rel.notes ? null : releaseNoteText(rel, r.state, ended);
  const heldCount = objects.filter((o) => o.action !== "pruned").length;
  return h("section", { class: "card root-card" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Release", rel.status ? releaseBadge(rel.status) : null),
      rel.revision ? h("span", { class: "card-meta" }, "revision " + rel.revision) : null),
    h("div", { class: "facts" }, fact("Name", rel.name, true), fact("Namespace", rel.namespace, true), chart ? fact("Chart", chart, true) : null,
      changes.length ? fact("Would change", changesSentence(changes)) : null, dependsOn(r)),
    objects.length ? [section("Objects", heldCount ? heldCount + " in the release" : prunedSentence(objects)), objectsTable(objects)] : null,
    rel.notes ? [section("Notes", rel.revision ? "NOTES.txt of revision " + rel.revision : "NOTES.txt as an install would render it"), notesLog(rel.notes)]
      : noteText ? note(noteText) : null);
}
