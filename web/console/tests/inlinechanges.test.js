// Tests of lib/inlinechanges.js, which finds what changed inside a diff's paired lines. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { changedRanges, lineChanges } from "../public/assets/lib/inlinechanges.js";

// marked is text with each of ranges wrapped in [ ], to read a case's answer at a glance.
const marked = (text, ranges) => {
  let out = "", at = 0;
  for (const [start, end] of ranges) {
    out += text.slice(at, start) + "[" + text.slice(start, end) + "]";
    at = end;
  }
  return out + text.slice(at);
};

test("changedRanges", async (t) => {
  const cases = [
    { name: "a renamed call and its argument",
      before: "    if err := w.client.Ack(ctx, p.ID); err != nil {", after: "    if err := w.graph.Write(ctx, p); err != nil {",
      want: ["    if err := w.[client].[Ack](ctx, p[.ID]); err != nil {", "    if err := w.[graph].[Write](ctx, p); err != nil {"] },
    { name: "words replaced by several, joined across the spaces between them",
      before: `return fmt.Errorf("acknowledging %s", err)`, after: `return fmt.Errorf("writing graph for %s", err)`,
      want: [`return fmt.Errorf("[acknowledging] %s", err)`, `return fmt.Errorf("[writing graph for] %s", err)`] },
    { name: "text added at the end marks on the new line alone",
      before: "f(a)", after: "f(a, b)",
      want: ["f(a)", "f(a[, b])"] },
    { name: "a change of whitespace alone marks the whitespace",
      before: "  arikkfir-docs   = { public = true }", after: "  arikkfir-docs                 = { public = true }",
      want: ["  arikkfir-docs[   ]= { public = true }", "  arikkfir-docs[                 ]= { public = true }"] },
    { name: "the same text marks nothing", before: "    }", after: "    }", want: ["    }", "    }"] },
    { name: "lines that differ almost entirely mark nothing", before: "import os", after: "return render(page, data)", want: null },
    { name: "indentation alone doesn't make lines alike", before: "        alpha beta", after: "        gamma delta", want: null },
    { name: "an empty line beside one of whitespace", before: "", after: "  ", want: ["", "[  ]"] },
    { name: "words of other scripts are whole tokens", before: "שלום עולם", after: "שלום חבר", want: ["שלום [עולם]", "שלום [חבר]"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const got = changedRanges(c.before, c.after);
      assert.deepEqual(got && [marked(c.before, got.before), marked(c.after, got.after)], c.want);
    });
  }
  await t.test("lines too long to compare mark nothing", () => {
    const long = Array.from({ length: 600 }, (_, i) => "w" + i).join(" ");
    assert.equal(changedRanges(long, long + " x"), null);
  });
  await t.test("comparisons stop marking once a task's budget is spent, and mark again in the next", async () => {
    const nextTask = () => new Promise((resolve) => setTimeout(resolve));
    // Each pair compares 499 tokens with 501, near the per-pair limit; 16 fit the budget.
    const words = Array.from({ length: 250 }, (_, i) => "w" + i).join(" ");
    await nextTask();
    const marks = Array.from({ length: 17 }, () => changedRanges(words, words + " x") !== null);
    assert.deepEqual(marks, [...Array(16).fill(true), false]);
    await nextTask();
    assert.notEqual(changedRanges(words, words + " x"), null);
  });
});

test("lineChanges", async (t) => {
  // lines are a hunk's lines, each given as its kind's sign and its text.
  const lines = (...ls) => ls.map(([sign, text]) => ({ kind: { " ": "context", "+": "added", "-": "removed" }[sign], text }));
  // answer is each line of ls that has changes, as its text with them marked.
  const answer = (ls) => {
    const changes = lineChanges(ls);
    return ls.filter((l) => changes.has(l)).map((l) => l.kind[0] + " " + marked(l.text, changes.get(l)));
  };
  const cases = [
    { name: "a removed line pairs with the added line after it",
      lines: lines([" ", "a"], ["-", "x = 1"], ["+", "x = 2"], [" ", "b"]), want: ["r x = [1]", "a x = [2]"] },
    { name: "runs pair line by line, the longer run's rest unpaired",
      lines: lines(["-", "one(1)"], ["-", "two(2)"], ["+", "one(10)"], ["+", "two(20)"], ["+", "three(3)"]),
      want: ["r one([1])", "r two([2])", "a one([10])", "a two([20])"] },
    { name: "added lines before removed ones don't pair", lines: lines(["+", "x = 2"], ["-", "x = 1"]), want: [] },
    { name: "a run broken by unchanged lines pairs within itself",
      lines: lines(["-", "a(1)"], [" ", "keep"], ["+", "a(2)"]), want: [] },
    { name: "a pair that differs almost entirely has none", lines: lines(["-", "import os"], ["+", "return render(page, data)"]), want: [] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(answer(c.lines), c.want));
});
