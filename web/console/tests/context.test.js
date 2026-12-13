// Tests of lib/context.js, which works out the unchanged lines a diff leaves out around its hunks and shows more of
// them. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { fileGaps, fileLines, gapControls, hiddenLines, rowShows, showLines, shownLines, sizeEnd, step } from "../public/assets/lib/context.js";

// hunk is a hunk of a diff with its ranges and lines, each given as its kind's sign and its text.
const hunk = (oldStart, oldLines, newStart, newLines, lines) => ({
  oldStart, oldLines, newStart, newLines,
  lines: lines.map(([sign, text, noNewline]) => ({ kind: { " ": "context", "+": "added", "-": "removed" }[sign], text, ...(noNewline ? { noNewline } : {}) })),
});

// context is n unchanged lines.
const context = (n) => Array.from({ length: n }, (_, i) => [" ", "c" + i]);

// file is the text of a file of n lines named l1 to ln, ending with a newline.
const file = (n) => fileLines(Array.from({ length: n }, (_, i) => "l" + (i + 1)).join("\n") + "\n");

test("fileGaps", async (t) => {
  const cases = [
    { name: "a change inside a file leaves lines above it and maybe after it",
      hunks: [hunk(10, 7, 10, 8, [...context(3), ["+", "x"], ...context(4)])],
      want: [{ newFrom: 1, oldFrom: 1, size: 9 }, { newFrom: 18, oldFrom: 17, size: null }] },
    { name: "two changes leave a gap between them, numbered on both sides",
      hunks: [hunk(1, 4, 1, 5, [["+", "x"], ...context(4)]), hunk(30, 6, 31, 5, [...context(3), ["-", "y"], ...context(2)])],
      want: [{ newFrom: 1, oldFrom: 1, size: 0 }, { newFrom: 6, oldFrom: 5, size: 25 }, { newFrom: 36, oldFrom: 36, size: 0 }] },
    { name: "a last hunk with fewer than three lines after its change ends the file",
      hunks: [hunk(5, 4, 5, 5, [...context(3), ["+", "x"], ...context(1)])],
      want: [{ newFrom: 1, oldFrom: 1, size: 4 }, { newFrom: 10, oldFrom: 9, size: 0 }] },
    { name: "a last line without a newline ends the file",
      hunks: [hunk(5, 6, 5, 7, [...context(3), ["+", "x"], [" ", "a"], [" ", "b"], [" ", "c", true]])],
      want: [{ newFrom: 1, oldFrom: 1, size: 4 }, { newFrom: 12, oldFrom: 11, size: 0 }] },
    { name: "an added file leaves nothing out",
      hunks: [hunk(0, 0, 1, 3, [["+", "a"], ["+", "b"], ["+", "c"]])],
      want: [{ newFrom: 1, oldFrom: 1, size: 0 }, { newFrom: 4, oldFrom: 1, size: 0 }] },
    { name: "a deleted file leaves nothing out",
      hunks: [hunk(1, 2, 0, 0, [["-", "a"], ["-", "b"]])],
      want: [{ newFrom: 1, oldFrom: 1, size: 0 }, { newFrom: 1, oldFrom: 3, size: 0 }] },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => {
      assert.deepEqual(fileGaps(tt.hunks), tt.want.map((g) => ({ ...g, top: 0, bottom: 0 })));
    });
  }
});

test("fileLines", async (t) => {
  const cases = [
    { name: "a newline ends the last line", text: "a\nb\n", want: { lines: ["a", "b"], noNewline: false } },
    { name: "a last line without one", text: "a\nb", want: { lines: ["a", "b"], noNewline: true } },
    { name: "an empty file", text: "", want: { lines: [], noNewline: false } },
    { name: "a blank last line", text: "a\n\n", want: { lines: ["a", ""], noNewline: false } },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => assert.deepEqual(fileLines(tt.text), tt.want));
  }
});

test("sizeEnd", async (t) => {
  const cases = [
    { name: "the lines after the last hunk", end: { newFrom: 18, size: null }, count: 40, want: 23 },
    { name: "a file that ends at the last hunk", end: { newFrom: 18, size: null }, count: 17, want: 0 },
    { name: "a size already known stays", end: { newFrom: 18, size: 0 }, count: 40, want: 0 },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => {
      const gaps = [{ newFrom: 1, size: 3 }, tt.end];
      sizeEnd(gaps, tt.count);
      assert.equal(gaps[1].size, tt.want);
    });
  }
});

test("gapControls", async (t) => {
  const gap = (size, top = 0, bottom = 0) => ({ newFrom: 1, oldFrom: 1, size, top, bottom });
  const cases = [
    { name: "above the first change, more over it", g: gap(50), i: 0, count: 2, want: ["up"] },
    { name: "between changes, more under the one above and over the one below", g: gap(50), i: 1, count: 2, want: ["down", "up"] },
    { name: "a short gap shows all at once", g: gap(step), i: 1, count: 2, want: ["all"] },
    { name: "a gap short once some of it shows", g: gap(50, 20, 20), i: 1, count: 2, want: ["all"] },
    { name: "a gap all of whose lines show offers nothing", g: gap(50, 30, 20), i: 1, count: 2, want: [] },
    { name: "after the last change, more under it while its size is unknown", g: gap(null), i: 2, count: 2, want: ["down"] },
    { name: "after the last change, more under it however few are left", g: gap(5), i: 2, count: 2, want: ["down"] },
    { name: "a file that ends at its last change offers nothing after it", g: gap(0), i: 2, count: 2, want: [] },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => assert.deepEqual(gapControls(tt.g, tt.i, tt.count), tt.want));
  }
});

test("rowShows", async (t) => {
  const gap = (size, top = 0, bottom = 0) => ({ newFrom: 1, oldFrom: 1, size, top, bottom });
  const cases = [
    { name: "a hunk's header shows while lines above it are hidden", g: gap(50, 20, 20), i: 1, count: 2, want: true },
    { name: "a hunk's header goes once every line between it and the change above shows", g: gap(50, 30, 20), i: 1, count: 2, want: false },
    { name: "the first hunk's header goes once every line above it shows", g: gap(9, 9), i: 0, count: 2, want: false },
    { name: "the header of a hunk at the file's start shows", g: gap(0), i: 0, count: 2, want: true },
    { name: "a binary file's hunk header shows", g: gap(0), i: 1, count: 2, want: true },
    { name: "the row after the last change shows while its size is unknown", g: gap(null), i: 2, count: 2, want: true },
    { name: "the row after the last change shows while lines are left", g: gap(5, 2), i: 2, count: 2, want: true },
    { name: "the row after the last change goes once every line shows", g: gap(5, 5), i: 2, count: 2, want: false },
    { name: "a file that ends at its last change has no row after it", g: gap(0), i: 2, count: 2, want: false },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => assert.equal(rowShows(tt.g, tt.i, tt.count), tt.want));
  }
});

test("showLines", async (t) => {
  // A gap of 50 lines between the change above it and the one below, 10 lines on in the new file.
  const between = () => ({ newFrom: 21, oldFrom: 11, size: 50, top: 0, bottom: 0 });
  const numbers = (lines) => lines.map((l) => [l.oldLine, l.newLine, l.text]);
  const cases = [
    { name: "under the change above, a step from the gap's start", g: between(), presses: [["top", step]],
      want: { lines: [[11, 21, "l21"], [30, 40, "l40"]], count: 20, gap: { top: 20, bottom: 0 } } },
    { name: "over the change below, a step up to the gap's end", g: between(), presses: [["bottom", step]],
      want: { lines: [[41, 51, "l51"], [60, 70, "l70"]], count: 20, gap: { top: 0, bottom: 20 } } },
    { name: "a press past what's left shows what's left", g: between(), presses: [["top", step], ["bottom", step], ["bottom", step]],
      want: { lines: [[31, 41, "l41"], [40, 50, "l50"]], count: 10, gap: { top: 20, bottom: 30 } } },
    { name: "a gap all of whose lines show shows nothing more", g: { ...between(), top: 50 }, presses: [["top", step]],
      want: { lines: [], count: 0, gap: { top: 50, bottom: 0 } } },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => {
      const lines = file(100);
      let shown = [];
      for (const [side, n] of tt.presses) shown = showLines(tt.g, lines, side, n);
      const ends = shown.length ? [shown[0], shown[shown.length - 1]] : [];
      assert.deepEqual(numbers(ends), tt.want.lines);
      assert.equal(shown.length, tt.want.count);
      assert.deepEqual({ top: tt.g.top, bottom: tt.g.bottom }, tt.want.gap);
      assert.ok(shown.every((l) => l.kind === "context"));
    });
  }
  await t.test("the file's last line without a newline says so", () => {
    const g = { newFrom: 3, oldFrom: 3, size: 2, top: 0, bottom: 0 };
    const shown = showLines(g, fileLines("a\nb\nc\nd"), "top", step);
    assert.deepEqual(shown.map((l) => !!l.noNewline), [false, true]);
  });
});

test("shownLines", async (t) => {
  const lines = file(100);
  const g = { newFrom: 21, oldFrom: 11, size: 50, top: 0, bottom: 0 };
  const top = showLines(g, lines, "top", 5), bottom = showLines(g, lines, "bottom", 7);
  const cases = [
    { name: "the lines shown under the change above", side: "top", want: top },
    { name: "the lines shown over the change below", side: "bottom", want: bottom },
  ];
  for (const tt of cases) {
    await t.test(tt.name, () => assert.deepEqual(shownLines(g, lines, tt.side), tt.want));
  }
  await t.test("nothing before the file is read", () => assert.deepEqual(shownLines(g, null, "top"), []));
  await t.test("hiddenLines counts what's left", () => assert.equal(hiddenLines(g), 38));
});
