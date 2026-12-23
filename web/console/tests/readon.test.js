// Tests of lib/readon.js, which folds a diff's file and, when its viewer had scrolled into it, brings the next file to
// the top. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { foldReadingOn } from "../public/assets/lib/readon.js";

// page is a card at card on the screen and its header at header, each card with a 1px border, in a list of cards
// (cards) scrolled by content, scrolled down by scrollTop; with next, another card after it, and with after, a third
// after that. A card in hidden doesn't show once folded, as a file hidden once viewed doesn't: "card", "next". Scrolling
// a card into view writes what it asked to events and scrolls content to 5000, as the next card's top would. content
// lays a fold out when asked its height, or at the next frame (layout); with scroll anchoring on, it scrolls up by the
// height a card hidden at the top gave up (left), as a browser holding the next card still does.
const page = ({ card, header, next, after, hidden = [], scrollTop }) => {
  const events = [];
  const content = { scrollTop, parentElement: null, style: {}, left: 0,
    layout() {
      if (this.style.overflowAnchor !== "none") this.scrollTop = Math.max(0, this.scrollTop - this.left);
      this.left = 0;
    },
    get offsetHeight() {
      this.layout();
      return 10000;
    } };
  const cards = { scrollTop: 0, parentElement: content };
  const element = (name, top, border = 0) => ({
    clientTop: border,
    getClientRects: () => hidden.includes(name) ? [] : [{ top }],
    parentElement: cards,
    getBoundingClientRect: () => ({ top }),
    scrollIntoView: (options) => {
      events.push("scroll " + name + " " + options.block);
      content.scrollTop = 5000;
    },
  });
  const shown = element("card", card, 1);
  shown.nextElementSibling = next ? element("next", 900, 1) : null;
  if (after) shown.nextElementSibling.nextElementSibling = element("after", 1400, 1);
  return { events, content, card: shown, header: element("header", header) };
};

test("foldReadingOn", async (t) => {
  // A header's top is 1px below its card's own, under its border, unless it is pinned.
  const cases = [
    { name: "a card whose top shows folds where it is", page: { card: 100, header: 101, next: true, scrollTop: 300 },
      want: ["fold"], back: ["unfold"], scrollTop: 300 },
    { name: "a card at the top folds where it is", page: { card: 0, header: 1, next: true, scrollTop: 300 },
      want: ["fold"], back: ["unfold"], scrollTop: 300 },
    { name: "a card whose border alone is above the screen folds where it is", page: { card: -1, header: 0, next: true, scrollTop: 300 },
      want: ["fold"], back: ["unfold"], scrollTop: 300 },
    { name: "a header off its place by rounding alone isn't pinned", page: { card: 10.3, header: 11.4, next: true, scrollTop: 300 },
      want: ["fold"], back: ["unfold"], scrollTop: 300 },
    { name: "a card scrolled past its top brings the next card to the top", page: { card: -400, header: 0, next: true, scrollTop: 5610 },
      want: ["fold", "scroll next start"], back: ["unfold"], scrollTop: 5610 },
    { name: "a card two pixels past its top brings the next card to the top", page: { card: -2, header: 0, next: true, scrollTop: 300 },
      want: ["fold", "scroll next start"], back: ["unfold"], scrollTop: 300 },
    { name: "the last card scrolled past its top brings itself to the top", page: { card: -400, header: 0, next: false, scrollTop: 5610 },
      want: ["fold", "scroll card start"], back: ["unfold"], scrollTop: 5610 },
    { name: "a card scrolled past its top passes over a hidden next card", page: { card: -400, header: 0, next: true, after: true, hidden: ["next"], scrollTop: 5610 },
      want: ["fold", "scroll after start"], back: ["unfold"], scrollTop: 5610 },
    { name: "a card scrolled past its top with only hidden cards after it brings itself to the top", page: { card: -400, header: 0, next: true, hidden: ["next"], scrollTop: 5610 },
      want: ["fold", "scroll card start"], back: ["unfold"], scrollTop: 5610 },
    { name: "a card hidden once folded, with only hidden cards after it, scrolls nothing", page: { card: -400, header: 0, next: true, hidden: ["card", "next"], scrollTop: 5610 },
      want: ["fold"], back: ["unfold"], scrollTop: 5610 },
    { name: "a card hidden once folded brings the next card to the top", page: { card: -400, header: 0, next: true, hidden: ["card"], scrollTop: 5610 },
      want: ["fold", "scroll next start"], back: ["unfold"], scrollTop: 5610 },
    // ENG-573: the second file, at the top under the pinned stats, hid and took the page to its top.
    { name: "a card at the top hidden once folded leaves its place to the next", page: { card: 0, header: 1, next: true, hidden: ["card"], scrollTop: 383 },
      left: 667, want: ["fold"], folded: 383, back: ["unfold"], scrollTop: 383 },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const p = page(c.page);
      const back = foldReadingOn(p.card, p.header, () => {
        p.events.push("fold");
        p.content.left = c.left || 0;
      }, () => p.events.push("unfold"));
      p.content.layout();
      assert.deepEqual(p.events, c.want, "folded");
      if (c.folded !== undefined) assert.equal(p.content.scrollTop, c.folded, "where its viewer reads once it is folded");
      p.events.length = 0;
      back();
      assert.deepEqual(p.events, c.back, "taken back");
      assert.equal(p.content.scrollTop, c.scrollTop, "where its viewer reads once it is taken back");
    });
  }
});
