// Tests of lib/state.js's follows, which keeps the ways to stop what a page follows live: its lists (lib/live.js
// followLists), and what it reads of its own every few seconds, as a run's or a delivery's page does. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { follows, unfollow } from "../public/assets/lib/state.js";

test("follows", async (t) => {
  const cases = [
    { name: "a page that follows its lists anew goes on reading what it reads of its own", then: () => follows(new AbortController()), want: { lists: true } },
    { name: "a page that reads of its own anew goes on following its lists", then: () => follows(new AbortController(), "own"), want: { own: true } },
    { name: "a page that stops following its lists goes on reading what it reads of its own", then: () => follows(null), want: { lists: true } },
    { name: "the Console drawing another page stops both", then: () => unfollow(), want: { own: true, lists: true } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      unfollow();
      const own = new AbortController();
      const lists = new AbortController();
      follows(own, "own");
      follows(lists);
      c.then();
      assert.deepEqual({ own: own.signal.aborted, lists: lists.signal.aborted }, { own: false, lists: false, ...c.want });
    });
  }
});
