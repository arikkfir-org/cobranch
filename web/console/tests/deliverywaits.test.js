// Tests of lib/deliverywaits.js: why a queued delivery waits, the runs it waits for and the roots a waiting root
// waits for.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { awaitedRoots, awaitedRuns, waitReason } from "../public/assets/lib/deliverywaits.js";

test("waitReason", async (t) => {
  const cases = [
    { name: "nothing", of: null, want: "" },
    { name: "a queued delivery that waits for a job", of: { state: "queued", reason: "waits for job ci/go" }, want: "waits for job ci/go" },
    { name: "a queued delivery that says nothing", of: { state: "queued", reason: "" }, want: "" },
    { name: "a failed delivery's reason is no wait", of: { state: "failed", reason: "job ci/go failed" }, want: "" },
    { name: "a delivery waiting for a member", of: { state: "waiting", reason: "waits for a member to start it" }, want: "" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(waitReason(c.of), c.want));
});

const run = (id, name, number, state) => ({ job: { id, displayName: name }, number, state });

test("awaitedRuns", async (t) => {
  const cases = [
    { name: "no runs", runs: [], want: [] },
    { name: "only the runs yet to end, by job name", runs: [run("a", "ci/manifests", 32, "succeeded"), run("b", "ci/go", 31, "running"), run("c", "build", 33, "queued")], want: [33, 31] },
    { name: "a job run again counts by its newest run", runs: [run("b", "ci/go", 27, "running"), run("b", "ci/go", 31, "succeeded")], want: [] },
    { name: "a job's newest run still runs after an older one failed", runs: [run("b", "ci/go", 31, "running"), run("b", "ci/go", 27, "failed")], want: [31] },
    { name: "a run that waits for a member", runs: [run("b", "ci/go", 31, "waiting")], want: [31] },
    { name: "ended runs", runs: [run("a", "x", 1, "failed"), run("b", "y", 2, "cancelled")], want: [] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(awaitedRuns(c.runs).map((r) => r.number), c.want));
});

test("awaitedRoots", async (t) => {
  const roots = [{ name: "gcp", state: "running" }, { name: "traefik", state: "succeeded" }, { name: "gateways", state: "waiting" }, { name: "keda", state: "applying" }];
  const cases = [
    { name: "a root with no dependencies", r: { state: "waiting" }, want: [] },
    { name: "the dependencies yet to end", r: { state: "waiting", dependsOn: ["gcp", "traefik", "gateways", "keda"] }, want: ["gcp", "gateways", "keda"] },
    { name: "every dependency ended", r: { state: "waiting", dependsOn: ["traefik"] }, want: [] },
    { name: "a root that started", r: { state: "running", dependsOn: ["gcp"] }, want: [] },
    { name: "a dependency of another environment's roots", r: { state: "waiting", dependsOn: ["elsewhere"] }, want: [] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(awaitedRoots(c.r, roots), c.want));
});
