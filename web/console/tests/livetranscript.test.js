// Tests of lib/livetranscript.js, which keeps a task's transcript that its stream fills on the task's page and its
// run's page. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { drawInPlace, newEntries } from "../public/assets/lib/livetranscript.js";

// numbered are transcript entries with these numbers.
const numbered = (...seqs) => seqs.map((seq) => ({ seq, kind: "turn" }));

test("newEntries", async (t) => {
  const cases = [
    { name: "the first entries of an empty transcript", held: [], added: [1, 2], want: [1, 2] },
    { name: "the next entries", held: [1, 2], added: [3], want: [3] },
    { name: "entries the transcript holds", held: [1, 2, 3], added: [2, 3], want: [] },
    { name: "a stream opened again from an older number", held: [1, 2, 3], added: [2, 3, 4, 5], want: [4, 5] },
    { name: "numbers with gaps", held: [1, 4], added: [7, 9], want: [7, 9] },
    { name: "an empty event", held: [1], added: [], want: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(newEntries(numbered(...c.held), numbered(...c.added)), numbered(...c.want)));
  }
});

// Item is as much of a step's element as drawInPlace uses: it knows its list, and takes another's place in it.
class Item {
  constructor(list, text) { Object.assign(this, { list, text }); }
  replaceWith(other) { this.list.items[this.list.items.indexOf(this)] = other; }
}

// List is as much of a transcript's list as drawInPlace uses.
class List {
  constructor() { this.items = []; }
  append(item) { this.items.push(item); }
}

// step is a step with its key and look.
const step = (key, look = "") => ({ key, look });

test("drawInPlace", async (t) => {
  const cases = [
    { name: "the first steps", before: [], now: [step("1"), step("2 say"), step("2 call 0", "running")],
      want: ["1", "2 say", "2 call 0 running"], kept: [] },
    { name: "the same steps", before: [step("1"), step("2 say")], now: [step("1"), step("2 say")],
      want: ["1", "2 say"], kept: ["1", "2 say"] },
    { name: "a new step", before: [step("1")], now: [step("1"), step("2")], want: ["1", "2"], kept: ["1"] },
    { name: "a call that answered", before: [step("1"), step("2 call 0", "running"), step("2 call 1", "running")],
      now: [step("1"), step("2 call 0", "3 lines"), step("2 call 1", "running"), step("4")],
      want: ["1", "2 call 0 3 lines", "2 call 1 running", "4"], kept: ["1", "2 call 1"] },
    { name: "a task that started", before: [step("1", "0:00")], now: [step("1", "0:05")], want: ["1 0:05"], kept: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const list = new List();
      const drawn = new Map();
      const draw = (s) => new Item(list, (s.key + " " + s.look).trim());
      drawInPlace(list, drawn, c.before, draw);
      const first = new Map([...drawn].map(([key, { el }]) => [key, el]));
      drawInPlace(list, drawn, c.now, draw);
      assert.deepEqual(list.items.map((el) => el.text), c.want);
      assert.deepEqual(c.now.map((s) => s.key).filter((key) => first.get(key) === drawn.get(key).el), c.kept);
      assert.deepEqual([...drawn.values()].map(({ el }) => el), list.items);
    });
  }
});
