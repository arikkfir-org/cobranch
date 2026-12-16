// Tests of lib/readon.js, which folds a diff's file and, when its viewer had scrolled into it, brings the next file to
// the top. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { foldReadingOn } from "../public/assets/lib/readon.js";

// element is as much of a DOM element as foldReadingOn reads, named name, at top on the screen, with a border of
// border above its content; scrolling it into view writes what it asked to events.
const element = (name, top, events, border = 0) => ({
  clientTop: border,
  getBoundingClientRect: () => ({ top }),
  scrollIntoView: (options) => events.push("scroll " + name + " " + options.block),
});

test("foldReadingOn", async (t) => {
  // Each card has a 1px border; its header's top is 1px below the card's own unless it is pinned.
  const cases = [
    { name: "a card whose top shows folds where it is", card: 100, header: 101, next: true, want: ["fold"] },
    { name: "a card at the top folds where it is", card: 0, header: 1, next: true, want: ["fold"] },
    { name: "a card whose border alone is above the screen folds where it is", card: -1, header: 0, next: true, want: ["fold"] },
    { name: "a card scrolled past its top brings the next card to the top", card: -400, header: 0, next: true, want: ["fold", "scroll next start"] },
    { name: "a card two pixels past its top brings the next card to the top", card: -2, header: 0, next: true, want: ["fold", "scroll next start"] },
    { name: "the last card scrolled past its top comes to the top itself", card: -400, header: 0, next: false, want: ["fold", "scroll card start"] },
    { name: "a header off its place by rounding alone isn't pinned", card: 10.3, header: 11.4, next: true, want: ["fold"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const events = [];
      const card = element("card", c.card, events, 1);
      card.nextElementSibling = c.next ? element("next", 5000, events, 1) : null;
      foldReadingOn(card, element("header", c.header, events), () => events.push("fold"));
      assert.deepEqual(events, c.want);
    });
  }
});
