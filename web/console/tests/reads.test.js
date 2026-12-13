// Tests of lib/reads.js, which keeps what the sidebar's sections and a tab bar's counts read, and hides a part of the
// page until its first reads settle. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { busyUntil, readStore } from "../public/assets/lib/reads.js";

// deferred is a promise with the functions that settle it.
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

// element is the part of an element busyUntil uses, keeping its attributes in a Map.
function element() {
  const attributes = new Map();
  return { attributes, setAttribute: (k, v) => attributes.set(k, v), removeAttribute: (k) => attributes.delete(k) };
}

test("readStore", async (t) => {
  const cases = [
    { name: "a read that answers keeps its value and settles", load: () => Promise.resolve(3),
      want: { value: 3, settled: true, failed: false, answeredValues: [3] } },
    { name: "a read that fails settles, marked failed", load: () => Promise.reject(new Error("refused")),
      want: { value: undefined, settled: true, failed: true, answeredValues: [] } },
    { name: "a load that throws settles, marked failed", load: () => { throw new Error("refused"); },
      want: { value: undefined, settled: true, failed: true, answeredValues: [] } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const store = readStore(60000);
      const answeredValues = [];
      assert.equal(store.settled("k"), false);
      await store.read("k", c.load, false, (v) => answeredValues.push(v));
      const entry = store.entry("k");
      assert.deepEqual({ value: entry.value, settled: store.settled("k"), failed: entry.failed, answeredValues }, c.want);
    });
  }

  await t.test("a read in flight is not settled, and a second read answers its promise rather than starting one", async () => {
    const store = readStore(60000);
    const first = deferred();
    let loadCount = 0;
    const reading = store.read("k", () => { loadCount++; return first.promise; });
    assert.equal(store.settled("k"), false);
    assert.equal(store.read("k", () => { loadCount++; return 2; }), reading);
    first.resolve(1);
    await reading;
    assert.equal(loadCount, 1);
    assert.equal(store.entry("k").value, 1);
  });

  await t.test("a fresh read starts no other, unless again", async () => {
    let clock = 0;
    const store = readStore(60000, () => clock);
    await store.read("k", () => 1);
    clock = 59999;
    await store.read("k", () => 2);
    assert.equal(store.entry("k").value, 1);
    await store.read("k", () => 3, true);
    assert.equal(store.entry("k").value, 3);
  });

  await t.test("a stale read reads again", async () => {
    let clock = 0;
    const store = readStore(60000, () => clock);
    await store.read("k", () => 1);
    clock = 60000;
    await store.read("k", () => 2);
    assert.equal(store.entry("k").value, 2);
  });

  await t.test("a failed read keeps the value before it", async () => {
    const store = readStore(0);
    await store.read("k", () => 1);
    await store.read("k", () => Promise.reject(new Error("refused")));
    assert.deepEqual({ value: store.entry("k").value, failed: store.entry("k").failed }, { value: 1, failed: true });
    await store.read("k", () => 2);
    assert.deepEqual({ value: store.entry("k").value, failed: store.entry("k").failed }, { value: 2, failed: false });
  });

  await t.test("keep sets a value without a read, and settles it", async () => {
    const store = readStore(0);
    store.keep("k", 4);
    assert.deepEqual({ value: store.entry("k").value, settled: store.settled("k") }, { value: 4, settled: true });
    await store.read("k", () => Promise.reject(new Error("refused")));
    assert.equal(store.entry("k").value, 4);
  });

  await t.test("keys are their own", async () => {
    const store = readStore(60000);
    await store.read("a", () => 1);
    assert.equal(store.settled("b"), false);
    assert.equal(store.entry("b"), undefined);
  });
});

test("busyUntil", async (t) => {
  await t.test("settled marks nothing busy", async () => {
    const el = element();
    const pending = deferred();
    const shown = busyUntil(el, true, [pending.promise]);
    assert.equal(el.attributes.has("aria-busy"), false);
    await shown;
  });

  await t.test("a read that stalls shows el after longestMillis", async () => {
    const el = element();
    const stalled = deferred();
    const shown = busyUntil(el, false, [stalled.promise], 20);
    assert.equal(el.attributes.get("aria-busy"), "true");
    await shown;
    assert.equal(el.attributes.has("aria-busy"), false);
  });

  const cases = [
    { name: "unsettled stays busy until its reads answer", settle: (d) => d.resolve() },
    { name: "unsettled stays busy until its reads fail", settle: (d) => d.reject(new Error("refused")) },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const el = element();
      const first = deferred();
      const second = deferred();
      const shown = busyUntil(el, false, [first.promise, second.promise]);
      assert.equal(el.attributes.get("aria-busy"), "true");
      first.resolve();
      await new Promise((r) => setTimeout(r, 0));
      assert.equal(el.attributes.get("aria-busy"), "true");
      c.settle(second);
      await shown;
      assert.equal(el.attributes.has("aria-busy"), false);
    });
  }
});
