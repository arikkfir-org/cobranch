// Tests of lib/livelog.js, which keeps count of a log that a run's stream fills on the run page. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { newLines } from "../public/assets/lib/livelog.js";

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
