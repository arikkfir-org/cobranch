// Tests of how long a run or a delivery waited before it began, and how long it ran then (lib/runs.js,
// lib/environments.js, lib/delivery.js). A run in a pod waits in its queue and then for its pod, until its first step
// starts. Run with `node --test web/console/tests/`.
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
const { began, pushRuns, ran, timesKept, tookInAll, tookInAllKept, waited, waitedThenRan } = await import("../public/assets/lib/runs.js");
const { unfollow } = await import("../public/assets/lib/state.js");
const { deliveryWaitedThenRan, environmentsCard } = await import("../public/assets/lib/environments.js");
const { metaLine } = await import("../public/assets/lib/delivery.js");

// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (typeof el === "string" ? el : el.children.map(textOf).join(""));

// ago is the moment s seconds before now.
const ago = (s) => new Date(Date.now() - s * 1000).toISOString();

const queuedAt = "2026-12-25T12:03:33Z";
const startedAt = "2026-12-25T12:03:38Z";
const stepsStartedAt = "2026-12-25T12:04:05Z";
const endedAt = "2026-12-25T12:06:55Z";
const pod = { kind: "pod" };

test("began", async (t) => {
  const cases = [
    { name: "a run in a pod that kept when its first step started", r: { definition: pod, startedAt, stepsStartedAt }, want: stepsStartedAt },
    { name: "a run in a pod whose steps say it first", r: { definition: pod, startedAt },
      steps: [{ startedAt: "2026-12-25T12:04:30Z" }, { startedAt: "2026-12-25T12:04:05.5Z" }, { startedAt: null }], want: "2026-12-25T12:04:05.500Z" },
    { name: "a run in a pod that kept it, whatever its steps say", r: { definition: pod, startedAt, stepsStartedAt }, steps: [{ startedAt: "2026-12-25T12:05:00Z" }], want: stepsStartedAt },
    { name: "a run whose pod started no step yet", r: { definition: pod, startedAt }, steps: [{ startedAt: null }], want: null },
    { name: "a run of a script", r: { definition: { kind: "script" }, startedAt }, want: null },
    { name: "a run of a webhook begins when it starts", r: { definition: { kind: "webhook" }, startedAt }, want: startedAt },
    { name: "a run of an agent that hasn't started", r: { definition: { kind: "agent" } }, want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(began(c.r, c.steps), c.want));
});

test("waited", async (t) => {
  const cases = [
    { name: "a run that waits in its queue", r: { definition: pod, queuedAt: ago(40) }, want: "40s" },
    { name: "a run whose pod waits", r: { definition: pod, queuedAt: ago(75), startedAt: ago(70) }, want: "1m 15s" },
    { name: "a run that began", r: { definition: pod, queuedAt, startedAt, stepsStartedAt, endedAt }, want: "32s" },
    { name: "a run that began by its steps", r: { definition: pod, queuedAt, startedAt }, steps: [{ startedAt: "2026-12-25T12:04:00Z" }], want: "27s" },
    { name: "a run that ended before it began", r: { definition: pod, queuedAt, startedAt, endedAt }, want: "3m 22s" },
    { name: "a run of a webhook", r: { definition: { kind: "webhook" }, queuedAt, startedAt, endedAt }, want: "5s" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(waited(c.r, c.steps), c.want));
});

test("ran", async (t) => {
  const cases = [
    { name: "a run that hasn't begun", r: { definition: pod, queuedAt, startedAt }, want: "—" },
    { name: "a run that ran", r: { definition: pod, queuedAt, startedAt, stepsStartedAt, endedAt }, want: "2m 50s" },
    { name: "a run that runs", r: { definition: pod, queuedAt: ago(100), startedAt: ago(90), stepsStartedAt: ago(38) }, want: "38s" },
    { name: "a run that ran over an hour", r: { definition: pod, queuedAt, stepsStartedAt, endedAt: "2026-12-25T13:09:30Z" }, want: "1h 05m" },
    { name: "a run of an agent", r: { definition: { kind: "agent" }, queuedAt, startedAt, endedAt }, want: "3m 17s" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(ran(c.r, c.steps), c.want));
});

test("waitedThenRan", async (t) => {
  const cases = [
    { name: "a run that ran", r: { definition: pod, queuedAt, startedAt, stepsStartedAt, endedAt }, want: "waited 32s · ran 2m 50s" },
    { name: "a run that hasn't begun", r: { definition: pod, queuedAt: ago(40), startedAt: ago(35) }, want: "waited 40s" },
    { name: "a run that began by its steps", r: { definition: pod, queuedAt, startedAt, endedAt }, steps: [{ startedAt: stepsStartedAt }], want: "waited 32s · ran 2m 50s" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(waitedThenRan(c.r, c.steps), c.want));
});

// A merge card's candidate rows say each run's times with timesKept, which says them again every five seconds while
// the run hasn't ended, until its words were on the page and left it, or never came onto it in a minute. Each case
// says, tick by tick, whether the words are on the page then, and what they say after it.
test("timesKept keeps a run's times current while it hasn't ended", async (t) => {
  const now = Date.parse("2026-12-25T12:10:00Z");
  const before = (s) => new Date(now - s * 1000).toISOString();
  const running = { definition: pod, queuedAt: before(60), stepsStartedAt: before(40) };
  const cases = [
    { name: "a run that runs", r: running, ticks: [[true, "waited 20s · ran 45s"], [true, "waited 20s · ran 50s"]] },
    { name: "a run that waits for its pod", r: { definition: pod, queuedAt: before(30), startedAt: before(28) }, ticks: [[true, "waited 35s"]] },
    { name: "a run that ended", r: { definition: pod, queuedAt: before(300), stepsStartedAt: before(280), endedAt: before(100) },
      ticks: [[true, "waited 20s · ran 3m 00s"]] },
    { name: "a run whose page is still drawing", r: running, ticks: [[false, "waited 20s · ran 45s"], [true, "waited 20s · ran 50s"]] },
    { name: "a run whose words left the page", r: running, ticks: [[true, "waited 20s · ran 45s"], [false, "waited 20s · ran 45s"], [true, "waited 20s · ran 45s"]] },
    { name: "a run whose page never showed", r: running,
      ticks: [...["45s", "50s", "55s", "1m 00s", "1m 05s", "1m 10s", "1m 15s", "1m 20s", "1m 25s", "1m 30s", "1m 35s", "1m 35s"]
        .map((ran) => [false, "waited 20s · ran " + ran]), [true, "waited 20s · ran 1m 35s"]] },
  ];
  for (const c of cases) {
    await t.test(c.name, (t) => {
      t.mock.timers.enable({ apis: ["Date", "setInterval"], now });
      t.after(() => { unfollow(); t.mock.timers.reset(); });
      const [span] = timesKept([c.r]);
      for (const [shown, want] of c.ticks) {
        span.isConnected = shown;
        t.mock.timers.tick(5000);
        assert.equal(span.textContent || textOf(span), want);
      }
    });
  }
});

// A page keeps several words current at once: a push's card says each of its runs' times and how long they took in
// all. Each stops by itself, and the others go on.
test("words kept current on one page stop one by one", (t) => {
  const now = Date.parse("2026-12-25T12:10:00Z");
  const before = (s) => new Date(now - s * 1000).toISOString();
  t.mock.timers.enable({ apis: ["Date", "setInterval"], now });
  t.after(() => { unfollow(); t.mock.timers.reset(); });
  const runs = [{ definition: pod, queuedAt: before(60), stepsStartedAt: before(40) }, { definition: pod, queuedAt: before(50), stepsStartedAt: before(45) }];
  const [first, second] = timesKept(runs);
  const inAll = tookInAllKept(runs);
  const said = () => [first, second, inAll].map((span) => span.textContent || textOf(span));
  const ticks = [
    { shown: [true, true, true], want: ["waited 20s · ran 45s", "waited 5s · ran 50s", "1m 05s so far"] },
    { shown: [false, true, true], want: ["waited 20s · ran 45s", "waited 5s · ran 55s", "1m 10s so far"] },
    { shown: [true, true, false], want: ["waited 20s · ran 45s", "waited 5s · ran 1m 00s", "1m 10s so far"] },
    { shown: [true, false, true], want: ["waited 20s · ran 45s", "waited 5s · ran 1m 00s", "1m 10s so far"] },
  ];
  for (const tick of ticks) {
    [first, second, inAll].forEach((span, i) => { span.isConnected = tick.shown[i]; });
    t.mock.timers.tick(5000);
    assert.deepEqual(said(), tick.want);
  }
  // Every word left the page, so nothing says them again: words kept from now on start anew.
  const [again] = timesKept([runs[0]]);
  again.isConnected = true;
  t.mock.timers.tick(5000);
  assert.equal(again.textContent, "waited 20s · ran 1m 05s");
});

test("tookInAll", async (t) => {
  const now = Date.parse("2026-12-25T12:10:00Z");
  const before = (s) => new Date(now - s * 1000).toISOString();
  const cases = [
    { name: "no runs", runs: [], want: null },
    { name: "runs that ended", runs: [{ queuedAt: before(600), endedAt: before(400) }, { queuedAt: before(598), endedAt: before(311) }], want: "took 4m 49s" },
    { name: "one that still runs", runs: [{ queuedAt: before(724), endedAt: before(400) }, { queuedAt: before(700) }], want: "12m 04s so far" },
    { name: "a job run again later counts until its last run ended",
      runs: [{ queuedAt: before(100), endedAt: before(40) }, { queuedAt: before(4000), endedAt: before(3900) }], want: "took 1h 06m" },
    { name: "times written with and without fractions of a second",
      runs: [{ queuedAt: "2026-12-25T12:00:00.9Z", endedAt: "2026-12-25T12:01:00Z" }, { queuedAt: "2026-12-25T12:00:00Z", endedAt: "2026-12-25T12:01:00.5Z" }], want: "took 1m 01s" },
  ];
  for (const c of cases) {
    await t.test(c.name, (t) => {
      t.mock.timers.enable({ apis: ["Date"], now });
      t.after(() => t.mock.timers.reset());
      assert.equal(tookInAll(c.runs), c.want);
      const span = tookInAllKept(c.runs);
      assert.equal(span && textOf(span), c.want);
    });
  }
});

// A page reads a push's newest hundred runs, so a full page may lack the run queued first: it says no total.
test("tookInAllKept says nothing for a page that may lack a push's first runs", async (t) => {
  const ended = (count) => Array.from({ length: count }, () => ({ queuedAt: "2026-12-25T12:00:00Z", endedAt: "2026-12-25T12:04:49Z" }));
  const cases = [
    { name: "fewer runs than a page holds", runs: ended(99), want: "took 4m 49s" },
    { name: "as many runs as a page holds", runs: ended(100), want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const span = tookInAllKept(c.runs);
      assert.equal(span && textOf(span), c.want);
    });
  }
});

test("pushRuns keeps a push's runs to its commit and its branch", async (t) => {
  const cases = [
    { name: "a live branch, by its name", b: { id: "b-1", name: "feature/login" }, want: "/repos/website/runs?sha=abc&branch=feature%2Flogin&limit=100" },
    { name: "an archived branch, by its ID", b: { id: "b-1", name: "feature/login", archivedAt: "2026-12-25T12:00:00Z" }, want: "/repos/website/runs?sha=abc&branchID=b-1&limit=100" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(pushRuns("/repos/website", c.b, "abc"), c.want));
});

const delivery = { queuedAt: "2026-12-25T12:06:33Z", startedAt: "2026-12-25T12:07:36Z", endedAt: "2026-12-25T12:08:07Z" };

test("deliveryWaitedThenRan", async (t) => {
  const cases = [
    { name: "a delivery that ran", d: delivery, want: "waited 1 min · ran 31 s" },
    { name: "a delivery that waits", d: { queuedAt: ago(48) }, want: "waited 48 s" },
    { name: "a delivery that runs", d: { queuedAt: ago(200), startedAt: ago(20) }, want: "waited 3 min · ran 20 s" },
    { name: "a delivery cancelled before it started", d: { queuedAt: delivery.queuedAt, endedAt: delivery.endedAt }, want: "waited 1 min" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(deliveryWaitedThenRan(c.d), c.want));
});

test("a delivery's line says how long it waited, then ran", async (t) => {
  const at = { commit: (sha) => "/commit/" + sha, branchPage: (b) => "/branch/" + b, branchIcon: () => null };
  const base = { trigger: "push", branch: "main", sha: "c0ffee1", subject: "fix: the thing" };
  const cases = [
    { name: "a delivery that ran", d: { ...base, ...delivery, state: "succeeded" }, want: "waited 1 min · ran 31 s" },
    { name: "a delivery cancelled before it started", d: { ...base, queuedAt: delivery.queuedAt, endedAt: delivery.endedAt, state: "cancelled" }, want: "waited 1 min" },
    { name: "a queued delivery says when it was queued", d: { ...base, queuedAt: ago(48), state: "queued" }, want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const text = textOf(metaLine(at, c.d, null));
      if (c.want) assert.match(text, new RegExp(c.want));
      else assert.doesNotMatch(text, /waited/);
    });
  }
});

test("an environment's row on the Delivery page says how long its newest delivery waited, then ran", async (t) => {
  const at = { environment: (id) => "/environments/" + id, delivery: (id, n) => "/environments/" + id + "/" + n, branchPage: (b) => "/branches/" + b, branchIcon: () => null };
  const base = { number: 7, kind: "deliver", ...delivery };
  const cases = [
    { name: "a delivery", d: { ...base, state: "succeeded" }, want: /#7 delivered .* ago · waited 1 min · ran 31 s/ },
    { name: "a dry run", d: { ...base, state: "succeeded", dryRun: true }, want: /#7 dry run .* ago · waited 1 min · ran 31 s/ },
    { name: "a resync", d: { ...base, kind: "resync", state: "succeeded" }, want: /#7 resynced .* ago · waited 1 min · ran 31 s/ },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const e = { id: "env-1", target: { id: "t-1", displayName: "production" }, health: "healthy", sync: "synced", branch: "main", latestDelivery: c.d };
      assert.match(textOf(environmentsCard(at, [e])), c.want);
    });
  }
});
