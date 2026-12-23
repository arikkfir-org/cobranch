// Tests of cantStart and cantStartText in lib/format.js: whether a run, a delivery, a root or a task has failed to start for
// ten minutes, and what its warning banner says.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which format.js imports, looks up the page's root as it loads.
globalThis.document = { getElementById: () => null };
const { cantStart, cantStartText, whenExactly } = await import("../public/assets/lib/format.js");

const reason = "Cobranch couldn't prepare this organization's job namespace";

test("cantStart", async (t) => {
  const cases = [
    { name: "nothing", of: null, want: false },
    { name: "a run with no start problem", of: { state: "queued" }, want: false },
    { name: "a start that failed for less than ten minutes", of: { startProblem: { reason, stalled: false } }, want: false },
    { name: "a start that failed for ten minutes", of: { startProblem: { reason, stalled: true } }, want: true },
    { name: "a task whose pod waited ten minutes", of: { state: "running", startProblem: { reason: "The cluster has no node for its pod", stalled: true } }, want: true },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(cantStart(c.of), c.want));
});

test("cantStartText", async (t) => {
  const now = new Date(2026, 11, 20, 18, 28, 0).getTime();
  const since = new Date(2026, 11, 20, 18, 16, 0);
  const time = since.toLocaleTimeString(undefined, { timeStyle: "short" });
  const minute = 60 * 1000;
  const cases = [
    { name: "tried again in minutes", retryIn: 14 * minute, attemptCount: 7, want: `It was tried 7 times since ${time}, and is tried again in 14 minutes.` },
    { name: "part of a minute counts as one", retryIn: 20 * 1000, attemptCount: 7, want: `It was tried 7 times since ${time}, and is tried again in a minute.` },
    { name: "a try that is due", retryIn: -5 * 1000, attemptCount: 8, want: `It was tried 8 times since ${time}, and is tried again now.` },
    { name: "the longest wait", retryIn: 60 * minute, attemptCount: 12, want: `It was tried 12 times since ${time}, and is tried again in an hour.` },
    { name: "one try", retryIn: 3 * minute, attemptCount: 1, want: `It was tried 1 time since ${time}, and is tried again in 3 minutes.` },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(cantStartText({ reason, since: since.toISOString(), attemptCount: c.attemptCount,
      retryAt: new Date(now + c.retryIn).toISOString() }, now), "Can't start yet: " + reason + ". " + c.want));
  }
  const waits = "The cluster has no node for its pod";
  const pods = [
    { name: "a pod that waits fails in minutes", retryIn: 14 * minute, want: `Its pod has waited since ${time}, and it fails in 14 minutes if its pod still waits.` },
    { name: "a pod that waits past its timeout", retryIn: -5 * 1000, want: `Its pod has waited since ${time}, and it fails now if its pod still waits.` },
    { name: "a pod of a long timeout", retryIn: 150 * minute, want: `Its pod has waited since ${time}, and it fails in 2 hours if its pod still waits.` },
  ];
  for (const c of pods) {
    await t.test(c.name, () => assert.equal(cantStartText({ reason: waits, since: since.toISOString(), attemptCount: 0,
      retryAt: new Date(now + c.retryIn).toISOString() }, now), "Can't start yet: " + waits + ". " + c.want));
  }
  await t.test("a start that failed first on another day says its date", () => {
    const before = new Date(2026, 11, 19, 9, 5, 0).toISOString();
    assert.equal(cantStartText({ reason, since: before, attemptCount: 30, retryAt: new Date(now + 60 * minute).toISOString() }, now),
      "Can't start yet: " + reason + ". It was tried 30 times since " + whenExactly(before) + ", and is tried again in an hour.");
  });
});
