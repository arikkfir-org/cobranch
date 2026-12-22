// What a delivery, or one of its roots, that hasn't started waits for, as the Console says it.
import { plainText } from "./ansi.js";

// waitReason is why queued delivery d hasn't started, in the server's words: the jobs of its commit, its commit's
// push, or a start that failed and is tried again. Empty for one that says nothing, or isn't queued.
export const waitReason = (d) => (d && d.state === "queued" && d.reason ? plainText(d.reason) : "");

// The states of a run that has yet to end.
const unendedStates = ["waiting", "queued", "running"];

// awaitedRuns are the runs a delivery of a commit waits for, among the commit's runs: the newest run of each job,
// where it has yet to end, by job name. A job run again counts by its newest run, as the delivery counts it.
export function awaitedRuns(runs) {
  const newest = new Map();
  for (const r of runs) {
    const seen = newest.get(r.job.id);
    if (!seen || r.number > seen.number) newest.set(r.job.id, r);
  }
  return [...newest.values()].filter((r) => unendedStates.includes(r.state)).sort((a, b) => a.job.displayName.localeCompare(b.job.displayName));
}

// awaitedRoots are the names of the roots that waiting root r depends on and that have yet to end, among its
// delivery's roots; none for a root that has started.
export function awaitedRoots(r, roots) {
  if (r.state !== "waiting" || !r.dependsOn) return [];
  const unendedRootNames = new Set(roots.filter((o) => ["waiting", "running", "applying"].includes(o.state)).map((o) => o.name));
  return r.dependsOn.filter((name) => unendedRootNames.has(name));
}

// rootWaitNote says which roots waiting root r starts after, among its delivery's roots; empty when it waits for none.
export function rootWaitNote(r, roots) {
  const names = awaitedRoots(r, roots);
  return names.length ? "It starts once " + names.join(", ") + " succeeded." : "";
}

// busyDelivery is the delivery of its environment that queued delivery d waits behind, among the environment's
// deliveries: one that has started and hasn't ended. None for a delivery that isn't queued.
export const busyDelivery = (d, deliveries) => (d.state === "queued"
  && deliveries.find((o) => o.number !== d.number && !["queued", "waiting", "succeeded", "failed", "cancelled"].includes(o.state))) || null;

// sentence ends text with a full stop, unless it ends with one of its own.
const sentence = (text) => (/[.!?]$/.test(text) ? text : text + ".");

// waitParts are the parts of the banner that says why queued delivery d hasn't started, each a text, a run to link
// ({ run }) or a delivery to link ({ delivery }): the jobs of its commit it waits for, as runs holds them
// (awaitedRuns), else the server's reason, else busy, the delivery of its environment it waits behind. None when it
// waits for nothing the Console knows.
export function waitParts(d, runs, busy) {
  if (!d || d.state !== "queued") return [];
  if (waitReason(d) && runs.length) {
    return ["Waits for " + (runs.length === 1 ? "job " : "jobs "), ...runs.flatMap((r, i) => [i ? ", " : "", { run: r }, " (" + r.state + ")"]).filter(Boolean),
      " of its commit. It starts once " + (runs.length === 1 ? "it succeeds." : "they succeed.")];
  }
  if (waitReason(d)) return [sentence(waitReason(d).charAt(0).toUpperCase() + waitReason(d).slice(1))];
  return busy ? ["Waits for ", { delivery: busy }, " of this environment to finish " + busy.state + "."] : [];
}

// queuedNote is what a queued delivery's line says after when it was queued: its reason, as a start that can't
// start yet when stalled says so.
export const queuedNote = (d, stalled) => (d.reason ? (stalled ? " · can't start yet: " : " · ") + plainText(d.reason) : "");
