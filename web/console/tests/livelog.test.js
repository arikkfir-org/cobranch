// Tests of lib/livelog.js, which keeps count of a log that a stream fills on a run's or a delivery's page, and picks
// the log a delivery's root shows. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { newLines, shownLog } from "../public/assets/lib/livelog.js";

// batch is a lines event's batch of texts, the first of them line fromLine, each logged at a time of its own.
const batch = (fromLine, ...texts) => ({ container: "main", fromLine, lines: texts, times: texts.map((t) => "time of " + t) });

test("newLines", async (t) => {
  const cases = [
    { name: "the first batch of an empty log", count: 0, batch: batch(1, "a", "b"), want: ["a", "b"] },
    { name: "the next batch", count: 2, batch: batch(3, "c"), want: ["c"] },
    { name: "a batch the log holds whole", count: 3, batch: batch(1, "a", "b", "c"), want: [] },
    { name: "a batch that repeats the log's last lines", count: 3, batch: batch(2, "b", "c", "d", "e"), want: ["d", "e"] },
    { name: "a stream opened again after the last ID the log read", count: 6, batch: batch(7, "g"), want: ["g"] },
    { name: "a stream opened again from an older ID", count: 6, batch: batch(5, "e", "f", "g"), want: ["g"] },
    { name: "an empty batch", count: 4, batch: batch(5), want: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(newLines(c.count, c.batch), { texts: c.want, times: c.want.map((x) => "time of " + x) }));
  }
});

test("newLines of a delivery's batch, which has no times", () => {
  const delivered = { root: "network", container: "terraform", fromLine: 2, lines: ["b", "c"] };
  assert.deepEqual(newLines(2, delivered), { texts: ["c"], times: [] });
});

test("shownLog", async (t) => {
  // log is a root's log of container, holding text.
  const log = (container, text) => ({ container, text });
  const logged = (l) => Boolean(l.text);
  const cases = [
    { name: "the root's own container's", logs: [log("cobranch-checkout", "cloned"), log("terraform", "planned")], want: "terraform" },
    { name: "the last setup container's that logged, while its own logged nothing",
      logs: [log("cobranch-checkout", "cloned"), log("cobranch-tools", "no such tool"), log("terraform", "")], want: "cobranch-tools" },
    { name: "the checkout's, before the next container logged", logs: [log("cobranch-checkout", "cloned"), log("cobranch-tools", "")], want: "cobranch-checkout" },
    { name: "the last, when none logged", logs: [log("cobranch-checkout", ""), log("render", "")], want: "render" },
    { name: "none of a root with no logs", logs: [], want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const shown = shownLog(c.logs, logged);
      assert.equal(shown && shown.container, c.want);
    });
  }
});
