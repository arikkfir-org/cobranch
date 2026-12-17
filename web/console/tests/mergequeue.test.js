// Tests of lib/mergequeue.js, which says how a branch stands in its base's merge queue, in the Console's words. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which lib/format.js imports, looks the page's root up as it loads.
globalThis.document = { getElementById: () => null };
const { branchCount, candidateAnnotations, candidateFor, candidateName, candidateWords, ejectedWhy, mergeQueueOf, newestRuns, ordinal, queueStanding, timeoutWords } =
  await import("../public/assets/lib/mergequeue.js");

const dana = { id: "p-dana", displayName: "Dana" };

test("mergeQueueOf answers the queue a base's requirements ask for", () => {
  const cases = [
    { name: "no requirements read", requirements: null, want: null },
    { name: "no queue", requirements: { annotations: [], linearHistory: false }, want: null },
    { name: "a queue", requirements: { annotations: [], mergeQueue: { timeoutSeconds: 3600 } }, want: { timeoutSeconds: 3600 } },
  ];
  for (const c of cases) assert.deepEqual(mergeQueueOf(c.requirements), c.want, c.name);
});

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
