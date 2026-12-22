// Tests of lib/deliverywaits.js: why a queued delivery waits, the runs it waits for and the roots a waiting root
// waits for.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { awaitedRoots, awaitedRuns, busyDelivery, queuedNote, rootWaitNote, waitParts, waitReason } from "../public/assets/lib/deliverywaits.js";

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

test("rootWaitNote", async (t) => {
  const roots = [{ name: "gcp", state: "running" }, { name: "traefik", state: "succeeded" }, { name: "keda", state: "waiting" }];
  const cases = [
    { name: "a root that waits for two", r: { state: "waiting", dependsOn: ["gcp", "traefik", "keda"] }, want: "It starts once gcp, keda succeeded." },
    { name: "a root that waits for none", r: { state: "waiting", dependsOn: ["traefik"] }, want: "" },
    { name: "a root that runs", r: { state: "running", dependsOn: ["gcp"] }, want: "" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(rootWaitNote(c.r, roots), c.want));
});

test("busyDelivery", async (t) => {
  const list = [{ number: 9, state: "queued" }, { number: 8, state: "applying" }, { number: 7, state: "succeeded" }];
  const cases = [
    { name: "the delivery that runs before it", d: { number: 9, state: "queued" }, list, want: 8 },
    { name: "none runs", d: { number: 9, state: "queued" }, list: [{ number: 9, state: "queued" }, { number: 7, state: "failed" }], want: null },
    { name: "another that is only queued", d: { number: 9, state: "queued" }, list: [{ number: 10, state: "queued" }, { number: 9, state: "queued" }], want: null },
    { name: "a delivery that isn't queued", d: { number: 8, state: "applying" }, list, want: null },
  ];
  for (const c of cases) await t.test(c.name, () => { const got = busyDelivery(c.d, c.list); assert.equal(got ? got.number : null, c.want); });
});

test("waitParts", async (t) => {
  const go = run("b", "ci/go", 31, "running"), manifests = run("a", "ci/manifests", 32, "queued");
  const queued = { state: "queued", reason: "waits for job ci/go" };
  const busy = { number: 8, state: "applying" };
  const cases = [
    { name: "one job", d: queued, runs: [go], want: ["Waits for job ", { run: go }, " (running)", " of its commit. It starts once it succeeds."] },
    { name: "two jobs", d: queued, runs: [go, manifests],
      want: ["Waits for jobs ", { run: go }, " (running)", ", ", { run: manifests }, " (queued)", " of its commit. It starts once they succeed."] },
    { name: "a reason with no runs to link, as for a viewer who may not list them", d: queued, runs: [], want: ["Waits for job ci/go."] },
    { name: "its commit's push", d: { state: "queued", reason: "waits for its commit's push to be processed" }, runs: [], want: ["Waits for its commit's push to be processed."] },
    { name: "the delivery before it", d: { state: "queued", reason: "" }, runs: [], busy, want: ["Waits for ", { delivery: busy }, " of this environment to finish applying."] },
    { name: "a reason comes before the delivery before it", d: queued, runs: [], busy, want: ["Waits for job ci/go."] },
    { name: "nothing known", d: { state: "queued", reason: "" }, runs: [], want: [] },
    { name: "a delivery that started", d: { state: "rendering", reason: "waits for job ci/go" }, runs: [go], want: [] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(waitParts(c.d, c.runs, c.busy || null), c.want));
});

test("queuedNote", async (t) => {
  const cases = [
    { name: "no reason", d: { reason: "" }, stalled: false, want: "" },
    { name: "a reason", d: { reason: "waits for job ci/go" }, stalled: false, want: " · waits for job ci/go" },
    { name: "a stalled start", d: { reason: "the cluster refused its pod" }, stalled: true, want: " · can't start yet: the cluster refused its pod" },
    { name: "a reason with colour codes", d: { reason: "\u001b[31mwaits\u001b[0m for job ci/go" }, stalled: false, want: " · waits for job ci/go" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(queuedNote(c.d, c.stalled), c.want));
});
