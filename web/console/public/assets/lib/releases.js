// What the Console makes of a Helm release's data, apart from the pages that draw it (lib/facts.js, lib/environments.js,
// lib/deliveryroots.js): the tone and word of Helm's status of a revision, the chart it was made from, the lines of its
// chart's notes, what a dry run would change as one sentence, and why a delivery's release shows no notes.
import { capitalized } from "./format.js";
import { andList } from "./reviewerdata.js";

// releaseTones are the tones of Helm's statuses of a release's revision in a Badge/Quiet: deployed, failed, at work,
// and the rest, as uninstalled and superseded, neutral.
const releaseTones = { deployed: "success", failed: "danger", "pending-install": "info", "pending-upgrade": "info", "pending-rollback": "info", uninstalling: "info" };

// releaseTone is the tone Helm's status of a revision draws in.
export const releaseTone = (status) => releaseTones[status] || "neutral";

// releaseWord is Helm's status of a revision as a Badge/Quiet says it: Deployed, Failed, Pending upgrade.
export const releaseWord = (status) => capitalized(status.replace(/-/g, " "));

// chartOf is the chart a release's revision was made from, its name and version, or null before deliveries reported it.
export const chartOf = (r) => (r.chart ? r.chart + (r.chartVersion ? " " + r.chartVersion : "") : null);

// notesLines are the lines of a chart's notes, without the blank lines they end with.
export const notesLines = (notes) => notes.replace(/\n+$/, "").split("\n");

// changesSentence is what a dry run found would change, as one sentence: "Would be upgraded from revision 2, as its
// chart changed and its values changed".
export const changesSentence = (changes) => capitalized(andList(changes));

// releaseNoteText is why a delivery's Helm release r shows no notes, where that needs saying, or null: the delivery
// uninstalled it, or found none to uninstall, Helm is at work on it, or its root, in state, ended before Helm reported;
// ended says whether the delivery has.
export function releaseNoteText(r, state, ended) {
  const reported = r.revision || r.status || (r.changes && r.changes.length);
  if (r.status === "uninstalled") return "The commit no longer declares this root, so the delivery uninstalled its release.";
  if (reported) return null;
  if (r.uninstalled && state === "succeeded") return "The commit no longer declares this root, and the cluster held no release of it to uninstall.";
  if (state === "waiting" && !ended) return "Helm starts once the roots it depends on succeed; its revision, status and chart show here once it is done.";
  if (state === "running" && !ended) return "Helm is at work on it; its revision, status and chart show here once it is done.";
  if (state === "skipped" || state === "waiting") return "Helm never ran: the root didn't start.";
  return "Helm reported nothing: the root ended before it was done. Its log says why.";
}
