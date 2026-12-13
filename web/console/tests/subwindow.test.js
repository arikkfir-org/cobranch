// Tests of lib/subwindow.js, the window of 10 the sidebar's Repositories shows around the repository the page shows.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { revealedRange, shownRange } from "../public/assets/lib/subwindow.js";

test("shownRange", async (t) => {
  const cases = [
    { name: "ten or fewer show all", count: 10, current: 5, kept: null, want: { start: 0, end: 10 } },
    { name: "fewer than ten show all", count: 3, current: -1, kept: { start: 0, end: 10 }, want: { start: 0, end: 3 } },
    { name: "none shown starts at the first", count: 30, current: -1, kept: null, want: { start: 0, end: 10 } },
    { name: "one of the first ten starts at the first", count: 30, current: 5, kept: null, want: { start: 0, end: 10 } },
    { name: "one past the first ten has four before it", count: 30, current: 12, kept: null, want: { start: 8, end: 18 } },
    { name: "one near the end ends at the last", count: 18, current: 15, kept: null, want: { start: 8, end: 18 } },
    { name: "one the window holds keeps it", count: 30, current: 9, kept: { start: 8, end: 18 }, want: { start: 8, end: 18 } },
    { name: "none shown keeps the window", count: 30, current: -1, kept: { start: 8, end: 18 }, want: { start: 8, end: 18 } },
    { name: "a revealed window that holds it stays revealed", count: 30, current: 25, kept: { start: 8, end: 28 }, want: { start: 8, end: 28 } },
    { name: "one outside the window moves it", count: 30, current: 25, kept: { start: 0, end: 10 }, want: { start: 20, end: 30 } },
    { name: "a window past fewer items moves", count: 15, current: 12, kept: { start: 8, end: 18 }, want: { start: 5, end: 15 } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(shownRange(c.count, c.current, c.kept, 10), c.want));
  }
});

test("revealedRange", async (t) => {
  const cases = [
    { name: "more at the end reveals ten more", count: 30, range: { start: 0, end: 10 }, before: false, want: { start: 0, end: 20 } },
    { name: "more at the end stops at the last", count: 14, range: { start: 0, end: 10 }, before: false, want: { start: 0, end: 14 } },
    { name: "more at the start reveals ten more", count: 30, range: { start: 12, end: 22 }, before: true, want: { start: 2, end: 22 } },
    { name: "more at the start stops at the first", count: 30, range: { start: 8, end: 18 }, before: true, want: { start: 0, end: 18 } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(revealedRange(c.count, c.range, 10, c.before), c.want));
  }
});
