// Tests of lib/mergequeue.js, which says how a branch stands in its base's merge queue, in the Console's words. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which lib/format.js imports, looks the page's root up as it loads.
globalThis.document = { getElementById: () => null };
const { branchCount, candidateAnnotations, candidateFor, candidateName, candidateWords, ejectedWhy, newestRuns, ordinal, queueNext, queueStanding, shownStatus, timeoutWords } =
  await import("../public/assets/lib/mergequeue.js");

const dana = { id: "p-dana", displayName: "Dana" };

test("ordinal writes a place in the queue", () => {
  const cases = [[1, "1st"], [2, "2nd"], [3, "3rd"], [4, "4th"], [10, "10th"], [11, "11th"], [12, "12th"], [13, "13th"], [21, "21st"],
    [22, "22nd"], [101, "101st"], [111, "111th"]];
  for (const [position, want] of cases) assert.equal(ordinal(position), want, String(position));
});

test("timeoutWords says the timeout in its largest whole unit", () => {
  const cases = [[3600, "1 hour"], [7200, "2 hours"], [5400, "90 minutes"], [60, "1 minute"], [45, "45 seconds"], [3601, "3601 seconds"]];
  for (const [seconds, want] of cases) assert.equal(timeoutWords(seconds), want, String(seconds));
});

test("queueStanding says where a branch stands in the queue", () => {
  const candidate = { number: 17, branch: "cobranch/queue/17", commit: "c0ffee", base: "05f5a7b", since: "2026-12-17T21:00:00Z" };
  const cases = [
    { name: "auto-merge off", b: {}, want: null },
    { name: "waits to be Ready", b: { autoMerge: { holder: dana } }, want: "waiting" },
    { name: "waits its turn", b: { autoMerge: { holder: dana, queue: { position: 2 } } }, want: "queued" },
    { name: "first, its candidate not built yet", b: { autoMerge: { holder: dana, queue: { position: 1 } } }, want: "queued" },
    { name: "tested", b: { autoMerge: { holder: dana, queue: { position: 1, candidate } } }, want: "tested" },
  ];
  for (const c of cases) assert.equal(queueStanding(c.b), c.want, c.name);
});

test("ejectedWhy says why the queue ejected a branch", () => {
  const cases = [
    { name: "a required annotation failed", ended: { reason: "ejected", annotation: "ci/test", candidate: { number: 17, commit: "c0ffee" }, message: "ci/test failed" },
      want: "ci/test failed on candidate #17" },
    { name: "the timeout passed", ended: { reason: "ejected", candidate: { number: 17, commit: "c0ffee" }, message: "candidate #17 took longer than 1 hour" },
      want: "candidate #17 took longer than 1 hour" },
    { name: "a conflict with main", ended: { reason: "ejected", message: "it conflicts with main" }, want: "it conflicts with main" },
    { name: "nothing said", ended: { reason: "ejected" }, want: "the queue could not merge it" },
  ];
  for (const c of cases) assert.equal(ejectedWhy(c.ended), c.want, c.name);
});

test("branchCount and candidateWords name the queue's size and a candidate", () => {
  assert.equal(branchCount(1), "1 branch");
  assert.equal(branchCount(2), "2 branches");
  assert.equal(candidateWords({ number: 17 }), "candidate #17");
});

test("newestRuns keeps each job's newest run", () => {
  const runs = [{ number: 416, job: { id: "j-test" } }, { number: 415, job: { id: "j-build" } }, { number: 410, job: { id: "j-test" } }];
  assert.deepEqual([...newestRuns(runs)].map(([jobID, r]) => [jobID, r.number]), [["j-test", 416], ["j-build", 415]]);
});

test("candidateAnnotations lists the required annotations first, in the base's order, then the rest", () => {
  const build = { name: "ci/build", status: "successful" };
  const test = { name: "ci/test", status: "in_progress" };
  const delivery = { name: "delivery", status: "in_progress" };
  const cases = [
    { name: "all posted", annotations: [delivery, test, build], required: ["ci/build", "ci/test"],
      want: [[build, true], [test, true], [delivery, false]] },
    { name: "a required one not posted yet", annotations: [build], required: ["ci/build", "ci/test"],
      want: [[build, true], [{ name: "ci/test" }, true]] },
    { name: "none required", annotations: [delivery], required: [], want: [[delivery, false]] },
  ];
  for (const c of cases) {
    assert.deepEqual(candidateAnnotations(c.annotations, c.required).map((x) => [x.annotation, x.required]), c.want, c.name);
  }
});

test("candidateFor reads a member's candidate, or a visitor's from the hidden branch's name, and no other branch's", () => {
  const member = { number: 17, branch: "feature/push-worker" };
  const cases = [
    { name: "a member's candidate", candidate: member, branch: "cobranch/queue/17", want: member },
    { name: "a visitor's candidate", candidate: undefined, branch: "cobranch/queue/17", want: { number: 17 } },
    { name: "an ordinary branch", candidate: undefined, branch: "feature/push-worker", want: null },
    { name: "a branch named like the queue's, with a leading zero", candidate: undefined, branch: "cobranch/queue/017", want: null },
    { name: "the queue's prefix alone", candidate: undefined, branch: "cobranch/queue/", want: null },
    { name: "no branch, as a tag's run", candidate: undefined, branch: null, want: null },
  ];
  for (const c of cases) assert.deepEqual(candidateFor(c.candidate, c.branch), c.want, c.name);
});

test("candidateName names the queued branch and the candidate, or the merge queue when the branch is unknown", () => {
  assert.equal(candidateName({ number: 17, branch: "feature/push-worker" }), "feature/push-worker · candidate #17");
  assert.equal(candidateName({ number: 17 }), "merge queue · candidate #17");
});

test("queueNext says what the queue does next with a Ready branch", () => {
  const candidate = { number: 17, branch: "cobranch/queue/17", commit: "c0ffee", base: "05f5a7b", since: "2026-12-17T21:00:00Z" };
  const on = (queue) => ({ holder: dana, since: "2026-12-17T20:00:00Z", version: 1, ...(queue ? { queue } : {}) });
  const cases = [
    { name: "not in the queue", branch: {}, want: "Add it to the merge queue to merge it." },
    { name: "left the queue", branch: { autoMergeEnded: { reason: "ejected", message: "it conflicts with main" } }, want: "Add it to the merge queue to merge it." },
    { name: "about to join", branch: { autoMerge: on() }, want: "The merge queue merges it when its turn comes." },
    { name: "waiting at its place", branch: { autoMerge: on({ position: 2 }) }, want: "It is 2nd in the queue and merges when its turn comes." },
    { name: "being tested", branch: { autoMerge: on({ position: 1, candidate }) }, want: "The queue is testing it with main now, as candidate #17." },
  ];
  for (const { name, branch, want } of cases) assert.equal(queueNext({ base: "main", status: "ready", ...branch }), want, name);
});

test("shownStatus shows a Ready branch in the queue as queued", () => {
  const on = (queue) => ({ holder: dana, since: "2026-12-17T20:00:00Z", version: 1, ...(queue ? { queue } : {}) });
  const cases = [
    { name: "Ready, not in the queue", branch: { status: "ready" }, want: "ready" },
    { name: "Ready, waiting at its place", branch: { status: "ready", autoMerge: on({ position: 2 }) }, want: "queued" },
    { name: "Ready, being tested", branch: { status: "ready", autoMerge: on({ position: 1, candidate: { number: 17 } }) }, want: "queued" },
    { name: "Ready, auto-merge on, not yet placed", branch: { status: "ready", autoMerge: on() }, want: "ready" },
    { name: "Blocked, joins once Ready", branch: { status: "blocked", autoMerge: on() }, want: "blocked" },
    { name: "Ready again after it left the queue", branch: { status: "ready", autoMergeEnded: { reason: "ejected" } }, want: "ready" },
    { name: "Merged", branch: { status: "merged" }, want: "merged" },
    { name: "the default branch", branch: {}, want: undefined },
  ];
  for (const { name, branch, want } of cases) assert.equal(shownStatus(branch), want, name);
});
