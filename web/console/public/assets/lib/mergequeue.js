import { plural } from "./format.js";

// mergequeue.js says how a branch stands in its base's merge queue, in the words the Console uses for it. A base that
// requires the queue carries `requirements.mergeQueue`. A branch joins the queue when someone turns its auto-merge on.
// While it is in the queue, its auto-merge carries `queue`: its place, and its candidate once the queue tests it.

// mergeQueueOf is the merge queue a base's requirements ask for, or null when they ask for none.
export const mergeQueueOf = (requirements) => (requirements && requirements.mergeQueue) || null;

// ordinal is a place in the queue as words write it: 1st, 2nd, 3rd, 4th, 11th, 21st.
export function ordinal(position) {
  const lastTwo = position % 100;
  if (lastTwo >= 11 && lastTwo <= 13) return position + "th";
  return position + ({ 1: "st", 2: "nd", 3: "rd" }[position % 10] || "th");
}

// timeoutWords is how long a candidate may take before the queue ejects it, in the largest whole unit: 1 hour,
// 90 minutes, 45 seconds.
export function timeoutWords(seconds) {
  if (seconds && seconds % 3600 === 0) return plural(seconds / 3600, "hour");
  if (seconds && seconds % 60 === 0) return plural(seconds / 60, "minute");
  return plural(seconds, "second");
}

// queueStanding is where a branch stands in the queue. It is "waiting" while its auto-merge waits for it to be Ready,
// "queued" while it waits its turn, and "tested" while the queue builds and tests its candidate. It is null when the
// branch isn't in the queue.
export function queueStanding(b) {
  if (!b.autoMerge) return null;
  const queue = b.autoMerge.queue;
  if (!queue) return "waiting";
  return queue.candidate ? "tested" : "queued";
}

// ejectedWhy says why the queue ejected a branch, from its autoMergeEnded. It names the required annotation that failed
// on the candidate. Without one, it says what the API's message says, such as a conflict with the base or the timeout.
export function ejectedWhy(ended) {
  if (ended.annotation && ended.candidate) return ended.annotation + " failed on candidate #" + ended.candidate.number;
  return ended.message || "the queue could not merge it";
}

// branchCount is how many branches the queue holds, in words: 1 branch, 2 branches.
export const branchCount = (count) => count + (count === 1 ? " branch" : " branches");

// candidateWords names a candidate: candidate #17.
export const candidateWords = (candidate) => "candidate #" + candidate.number;

// candidateFor is the merge queue candidate that an environment or a run of branch belongs to, or null for any other
// branch. A member's environment or run carries its candidate: the number and the queued branch. A visitor may not
// read the queue, so theirs carries none. Then the number comes from the candidate's hidden branch, cobranch/queue/17,
// and the queued branch stays unnamed. The Console never shows a hidden branch.
export function candidateFor(candidate, branch) {
  if (candidate) return candidate;
  const digits = /^cobranch\/queue\/([1-9][0-9]*)$/.exec(branch || "");
  return digits ? { number: Number(digits[1]) } : null;
}

// candidateName names a candidate in text: the queued branch and the candidate, or the merge queue and the candidate
// when the viewer may not read the queued branch.
export const candidateName = (candidate) => (candidate.branch || "merge queue") + " · " + candidateWords(candidate);

// newestRuns maps each job's ID to its newest run among runs. A branch's page uses it to link a candidate's
// annotations to their runs. Runs come newest first, so a job's first run is its newest.
export function newestRuns(runs) {
  const byJob = new Map();
  for (const r of runs) if (!byJob.has(r.job.id)) byJob.set(r.job.id, r);
  return byJob;
}

// candidateAnnotations are a candidate's annotations in the order its page lists them: those the base requires first,
// in the order the base names them, then the rest as they came. A required annotation not yet posted stands as one
// without a status, so the page can say it hasn't started.
export function candidateAnnotations(annotations, requiredNames) {
  const byName = new Map(annotations.map((a) => [a.name, a]));
  const required = requiredNames.map((name) => ({ annotation: byName.get(name) || { name }, required: true }));
  const others = annotations.filter((a) => !requiredNames.includes(a.name)).map((a) => ({ annotation: a, required: false }));
  return [...required, ...others];
}
