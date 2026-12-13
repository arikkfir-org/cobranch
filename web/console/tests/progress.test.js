// Tests of lib/progress.js, the line that shows a move to another page while that page loads, and of lib/swap.js
// ending it as the move's page shows. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { drawnProgress, endProgress, startProgress } from "../public/assets/lib/progress.js";
import { pagePending, showPage } from "../public/assets/lib/swap.js";

// Element is as much of a DOM element as progress.js and swap.js use.
class Element {
  constructor(name) {
    this.name = name;
    this.className = "";
    this.attributes = {};
    this.children = [];
    this.parent = null;
    const classes = new Set();
    this.classList = { add: (c) => classes.add(c), remove: (c) => classes.delete(c), contains: (c) => classes.has(c) };
  }
  get childNodes() { return this.children; }
  get childElementCount() { return this.children.length; }
  setAttribute(name, value) { this.attributes[name] = value; }
  append(...children) {
    for (const c of children) {
      c.parent?.children.splice(c.parent.children.indexOf(c), 1);
      c.parent = this;
      this.children.push(c);
    }
    for (const o of observers) if (o.target === this) queueMicrotask(() => observers.has(o) && o.callback());
  }
  replaceChildren(...children) {
    [...this.children].forEach((c) => c.remove());
    this.append(...children);
  }
  remove() {
    if (!this.parent) return;
    this.parent.children.splice(this.parent.children.indexOf(this), 1);
    this.parent = null;
  }
}

const observers = new Set();
globalThis.MutationObserver = class {
  constructor(callback) { this.callback = callback; }
  observe(target) { this.target = target; observers.add(this); }
  disconnect() { observers.delete(this); }
};
globalThis.document = { body: new Element("body"), createElement: (name) => new Element(name) };

// lines are the progress lines the window shows.
const lines = () => document.body.children.filter((c) => c.className === "app-page-progress");

const settle = () => new Promise((r) => setTimeout(r, 0));

test("progress", async (t) => {
  t.afterEach(() => drawnProgress(startProgress(), false));

  // Each case makes moves, then the router draws the latest one's page (drawn), held back or not, and the shell shows a
  // page (shown).
  const cases = [
    { name: "a move shows one line", moves: 1, want: 1 },
    { name: "a second move while one loads keeps the one line", moves: 2, want: 1 },
    { name: "the router drawing the move's page takes the line away", moves: 1, drawn: "shown", want: 0 },
    { name: "a page held back keeps the line", moves: 1, drawn: "held", want: 1 },
    { name: "the shell showing the held-back page takes the line away", moves: 1, drawn: "held", shown: true, want: 0 },
    { name: "the shell showing a page before the router drew the move's keeps the line", moves: 1, shown: true, want: 1 },
    { name: "the router drawing an older move's page keeps the line", moves: 2, drawnOlder: true, want: 1 },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      let move = 0;
      for (let i = 0; i < c.moves; i++) move = startProgress();
      if (c.drawnOlder) drawnProgress(move - 1, false);
      if (c.drawn) drawnProgress(move, c.drawn === "held");
      if (c.shown) endProgress();
      assert.equal(lines().length, c.want);
    });
  }

  await t.test("the line hides from assistive technology", () => {
    startProgress();
    assert.equal(lines()[0].attributes["aria-hidden"], "true");
  });

  await t.test("the line stays while the next page has drawn nothing, and goes as it shows", async () => {
    const content = new Element("content");
    content.append(new Element("shown main"));
    const move = startProgress();
    const main = new Element("next main");
    showPage(content, [main], main, true);
    drawnProgress(move, pagePending());
    await settle();
    assert.equal(lines().length, 1);
    main.append(new Element("table"));
    await settle();
    assert.equal(lines().length, 0);
  });

  await t.test("an older move's page that reaches the shell after a newer move leaves the newer move's line", async () => {
    const content = new Element("content");
    content.append(new Element("shown main"));
    startProgress();
    const newer = startProgress();
    const older = new Element("older main");
    showPage(content, [older], older, true);
    older.append(new Element("table"));
    await settle();
    assert.equal(lines().length, 1);
    const main = new Element("newer main");
    showPage(content, [main], main, true);
    main.append(new Element("table"));
    await settle();
    drawnProgress(newer, pagePending());
    assert.equal(lines().length, 0);
  });

  await t.test("a page that stalls ends the line as it shows", async () => {
    const content = new Element("content");
    content.append(new Element("shown main"));
    const move = startProgress();
    const main = new Element("next main");
    showPage(content, [main], main, true, 1);
    drawnProgress(move, pagePending());
    await new Promise((r) => setTimeout(r, 5));
    assert.equal(lines().length, 0);
  });
});
