// Tests of how long a run or a delivery has left, estimated from how its job's runs or its target's deliveries usually
// do, and of how often they succeeded (lib/format.js, lib/runs.js, lib/environments.js, lib/delivery.js). Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/icons.js's icon use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), style: { setProperty() {} } });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {} };
globalThis.window = globalThis;
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { secondsLeft, successRates, timeLeft } = await import("../public/assets/lib/format.js");
const { ratesLine, runLeft, waitedThenRan } = await import("../public/assets/lib/runs.js");
const { deliveryLeft, deliveryWaitedThenRan } = await import("../public/assets/lib/environments.js");
const { metaLine } = await import("../public/assets/lib/delivery.js");

// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (typeof el === "string" ? el : el.children.map(textOf).join(""));

// ago is the moment s seconds before now.
const ago = (s) => new Date(Date.now() - s * 1000).toISOString();

// usual is an estimate: what waits 40 seconds and runs 250 on average.
const usual = { days: 7, successCount: 12, failureCount: 1, waitSeconds: 40, runSeconds: 250 };
const pod = { kind: "pod" };
const at = { commit: () => "#", branchPage: () => "#", branchIcon: () => "", environment: () => "#" };

test("secondsLeft", async (t) => {
  const now = Date.parse("2026-12-25T12:00:00Z");
  const before = (s) => new Date(now - s * 1000).toISOString();
  const cases = [
    { name: "nothing without an estimate", estimate: undefined, queuedAt: before(10), want: null },
    { name: "nothing from an estimate without a usual run", estimate: { days: 7, successCount: 0, failureCount: 3 }, queuedAt: before(10), want: null },
    { name: "what waits: the rest of the usual wait, then the usual run", estimate: usual, queuedAt: before(10), want: 280 },
    { name: "what waited longer than usual: the usual run", estimate: usual, queuedAt: before(600), want: 250 },
    { name: "what began: the rest of the usual run, whatever it waited", estimate: usual, queuedAt: before(600), beganAt: before(100), want: 150 },
    { name: "what ran longer than usual: less than nothing", estimate: usual, queuedAt: before(600), beganAt: before(300), want: -50 },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(secondsLeft(c.estimate, c.queuedAt, c.beganAt, now), c.want));
});

test("timeLeft", async (t) => {
  const now = Date.parse("2026-12-25T12:00:00Z");
  const before = (s) => new Date(now - s * 1000).toISOString();
  const run = ["s", "m", "h"];
  const delivery = [" s", " min", " h"];
  const lasting = (runSeconds) => ({ ...usual, runSeconds });
  const cases = [
    { name: "nothing without an estimate", estimate: null, beganAt: before(1), units: run, want: null },
    { name: "seconds, to ten", estimate: usual, beganAt: before(196), units: run, want: "about 50s left" },
    { name: "never less than ten seconds", estimate: usual, beganAt: before(249), units: run, want: "about 10s left" },
    { name: "seconds under a minute", estimate: usual, beganAt: before(196), units: run, want: "about 50s left" },
    { name: "a minute from there", estimate: usual, beganAt: before(195), units: run, want: "about 1m left" },
    { name: "minutes, to the nearest", estimate: usual, beganAt: before(60), units: run, want: "about 3m left" },
    { name: "minutes under an hour and a half", estimate: lasting(5399), beganAt: before(0), units: run, want: "about 90m left" },
    { name: "hours from an hour and a half", estimate: lasting(3 * 3600), beganAt: before(60), units: run, want: "about 3h left" },
    { name: "a delivery's units", estimate: usual, beganAt: before(60), units: delivery, want: "about 3 min left" },
    { name: "a delivery's seconds", estimate: lasting(60), beganAt: before(40), units: delivery, want: "about 20 s left" },
    { name: "over its usual run", estimate: usual, beganAt: before(300), units: run, want: "over its usual 4m" },
    { name: "exactly its usual run", estimate: usual, beganAt: before(250), units: run, want: "over its usual 4m" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(timeLeft(c.estimate, before(900), c.beganAt, c.units, now), c.want));
});

test("successRates", async (t) => {
  const span = (days, successCount, failureCount) => ({ days, successCount, failureCount });
  const runs = ["run", "runs"];
  const cases = [
    { name: "each span's rate, of those that ended", performance: [span(7, 48, 2), span(30, 180, 11), span(90, 512, 51)], nouns: runs,
      want: "Success rate: 96% of 50 runs in 7 days · 94% of 191 in 30 days · 91% of 563 in 90 days" },
    { name: "deliveries", performance: [span(7, 3, 0), span(30, 9, 0), span(90, 24, 2)], nouns: ["delivery", "deliveries"],
      want: "Success rate: 100% of 3 deliveries in 7 days · 100% of 9 in 30 days · 92% of 26 in 90 days" },
    { name: "one of them", performance: [span(7, 1, 0), span(30, 1, 0), span(90, 1, 1)], nouns: runs,
      want: "Success rate: 100% of 1 run in 7 days · 100% of 1 in 30 days · 50% of 2 in 90 days" },
    { name: "a span in which none ended", performance: [span(7, 0, 0), span(30, 0, 0), span(90, 4, 0)], nouns: ["delivery", "deliveries"],
      want: "Success rate: no deliveries in 7 days · none in 30 days · 100% of 4 in 90 days" },
    { name: "a rate that would round up to all says 99", performance: [span(7, 999, 1), span(30, 999, 1), span(90, 999, 1)], nouns: runs,
      want: "Success rate: 99% of 1000 runs in 7 days · 99% of 1000 in 30 days · 99% of 1000 in 90 days" },
    { name: "none that succeeded", performance: [span(7, 0, 2), span(30, 0, 2), span(90, 0, 2)], nouns: runs,
      want: "Success rate: 0% of 2 runs in 7 days · 0% of 2 in 30 days · 0% of 2 in 90 days" },
    { name: "nothing when none ended in any span", performance: [span(7, 0, 0), span(30, 0, 0), span(90, 0, 0)], nouns: runs, want: null },
    { name: "nothing without performance, as in a list", performance: undefined, nouns: runs, want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(successRates(c.performance, c.nouns), c.want));
});

test("ratesLine", async (t) => {
  await t.test("a line of its own", () => {
    const line = ratesLine([{ days: 7, successCount: 1, failureCount: 1 }], ["run", "runs"]);
    assert.equal(line.className, "run-meta");
    assert.equal(textOf(line), "Success rate: 50% of 2 runs in 7 days");
  });
  await t.test("no line when none ended", () => assert.equal(ratesLine([{ days: 7, successCount: 0, failureCount: 0 }], ["run", "runs"]), null));
});

test("a run says how long it has left", async (t) => {
  const stalled = { reason: "The cluster has no node for its pod", stalled: true };
  const cases = [
    { name: "one that waits", r: { definition: pod, queuedAt: ago(10), estimate: usual }, left: "about 5m left", words: "waited 10s · about 5m left" },
    { name: "one that runs", r: { definition: pod, queuedAt: ago(100), startedAt: ago(70), stepsStartedAt: ago(60), estimate: usual }, left: "about 3m left",
      words: "waited 40s · ran 1m 00s · about 3m left" },
    { name: "one whose steps say it began", r: { definition: pod, queuedAt: ago(100), startedAt: ago(70), estimate: usual }, steps: [{ startedAt: ago(60) }],
      left: "about 3m left", words: "waited 40s · ran 1m 00s · about 3m left" },
    { name: "one that ran longer than usual", r: { definition: pod, queuedAt: ago(400), stepsStartedAt: ago(300), estimate: usual }, left: "over its usual 4m",
      words: "waited 1m 40s · ran 5m 00s · over its usual 4m" },
    { name: "one without an estimate", r: { definition: pod, queuedAt: ago(100), stepsStartedAt: ago(60) }, left: null, words: "waited 40s · ran 1m 00s" },
    { name: "one that can't start", r: { definition: pod, queuedAt: ago(700), startProblem: stalled, estimate: usual }, left: null, words: "waited 11m 40s" },
    { name: "one that ended", r: { definition: pod, queuedAt: ago(400), stepsStartedAt: ago(300), endedAt: ago(100), estimate: usual }, left: null,
      words: "waited 1m 40s · ran 3m 20s" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      assert.equal(runLeft(c.r, c.steps), c.left);
      assert.equal(waitedThenRan(c.r, c.steps), c.words);
    });
  }
});

test("a delivery says how long it has left", async (t) => {
  const short = { ...usual, waitSeconds: 60, runSeconds: 60 };
  const stalled = { reason: "Cobranch couldn't create its pod", stalled: true };
  const cases = [
    { name: "one that waits", d: { state: "queued", queuedAt: ago(20), estimate: short }, left: "about 2 min left", words: "waited 20 s · about 2 min left" },
    { name: "one that applies", d: { state: "applying", queuedAt: ago(52), startedAt: ago(40), estimate: short }, left: "about 20 s left",
      words: "waited 12 s · ran 40 s · about 20 s left" },
    { name: "one that ran longer than usual", d: { state: "rendering", queuedAt: ago(200), startedAt: ago(150), estimate: short }, left: "over its usual 1 min",
      words: "waited 50 s · ran 2 min · over its usual 1 min" },
    { name: "one without an estimate", d: { state: "applying", queuedAt: ago(52), startedAt: ago(40) }, left: null, words: "waited 12 s · ran 40 s" },
    { name: "one that can't start", d: { state: "queued", queuedAt: ago(700), startProblem: stalled, estimate: short }, left: null, words: "waited 11 min" },
    { name: "one that ended", d: { state: "succeeded", queuedAt: ago(200), startedAt: ago(150), endedAt: ago(100), estimate: short }, left: null,
      words: "waited 50 s · ran 50 s" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      assert.equal(deliveryLeft(c.d), c.left);
      assert.equal(deliveryWaitedThenRan(c.d), c.words);
    });
  }
});

test("a delivery's line says how long it has left", async (t) => {
  const short = { ...usual, waitSeconds: 60, runSeconds: 60 };
  const cases = [
    { name: "one that waits says it after when it was queued", d: { state: "queued", queuedAt: ago(20), estimate: short }, want: /queued just now · about 2 min left $/ },
    { name: "one that applies says it after how long it ran", d: { state: "applying", queuedAt: ago(52), startedAt: ago(40), estimate: short },
      want: /waited 12 s · ran 40 s · about 20 s left $/ },
    { name: "one that waits, without an estimate", d: { state: "queued", queuedAt: ago(20) }, want: /queued just now $/ },
  ];
  for (const c of cases) await t.test(c.name, () => assert.match(textOf(metaLine(at, { trigger: "push", ...c.d }, null)), c.want));
});
