// What a delivery, or one of its roots, that hasn't started waits for, as the Console says it.

// waitReason is why queued delivery d hasn't started, in the server's words: the jobs of its commit, its commit's
// push, or a start that failed and is tried again. Empty for one that says nothing, or isn't queued.
export const waitReason = (d) => (d && d.state === "queued" && d.reason ? d.reason : "");

// The states of a run that has yet to end.
const unended = ["waiting", "queued", "running"];

// awaitedRuns are the runs a delivery of a commit waits for, among the commit's runs: the newest run of each job,
// where it has yet to end, by job name. A job run again counts by its newest run, as the delivery counts it.
export function awaitedRuns(runs) {
  const newest = new Map();
  for (const r of runs) {
    const seen = newest.get(r.job.id);
    if (!seen || r.number > seen.number) newest.set(r.job.id, r);
  }
  return [...newest.values()].filter((r) => unended.includes(r.state)).sort((a, b) => a.job.displayName.localeCompare(b.job.displayName));
}

// awaitedRoots are the names of the roots that waiting root r depends on and that have yet to end, among its
// delivery's roots; none for a root that has started.
export function awaitedRoots(r, roots) {
  if (r.state !== "waiting" || !r.dependsOn) return [];
  const running = new Set(roots.filter((o) => ["waiting", "running", "applying"].includes(o.state)).map((o) => o.name));
  return r.dependsOn.filter((name) => running.has(name));
}
