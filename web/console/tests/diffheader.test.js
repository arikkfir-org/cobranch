// Tests of the buttons in a diff file's header (lib/diff.js): they keep one order, Source | Preview on Markdown files,
// then Full file, the file's menu and Viewed, and Full file shows on every file, disabled when there is no more of the
// file to show. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/diff.js and the helpers it calls use to draw a diff.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", hidden: false, disabled: false, checked: false, title: "", innerHTML: "", children: [],
      attributes: new Map(), style: { setProperty() {} } });
    this.classList = { toggle() {}, add() {}, remove() {}, contains: () => false };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  prepend(...children) { this.children.unshift(...children); }
  replaceChildren(...children) { this.children = children; }
}

// The views the fake storage keeps, by key: a test sets the Markdown view its viewer chose.
const stored = new Map();
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, String(v)) };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;

// answers are what the fake REST API answers, by the start of the path asked for. A path it doesn't know never answers,
// as a rendered Markdown change that is still on its way.
let answers = {};
globalThis.fetch = (url) => {
  const path = new URL(url, "http://console.test").pathname.replace(/^\/v1/, "");
  const found = Object.keys(answers).find((p) => path.startsWith(p));
  if (!found) return new Promise(() => {});
  return Promise.resolve({ status: 200, ok: true, headers: { get: () => null }, json: async () => answers[found] });
};
const { diffView } = await import("../public/assets/lib/diff.js");

// lines are n lines of a hunk, all of kind.
const lines = (kind, n) => Array.from({ length: n }, (_, i) => ({ kind, text: "line " + (i + 1), newLine: kind === "removed" ? 0 : i + 1 }));
// A file the change adds: its hunk holds the whole file.
const added = (path) => ({ path, status: "added", additions: 3, deletions: 0, object: "a1",
  hunks: [{ oldStart: 0, oldLines: 0, newStart: 1, newLines: 3, lines: lines("added", 3) }] });
// A file the change modifies at line 10: lines 1 to 9, and those after its hunk, are outside it.
const modified = (path) => ({ path, status: "modified", additions: 1, deletions: 1, object: "b1",
  hunks: [{ oldStart: 10, oldLines: 1, newStart: 10, newLines: 1, lines: [...lines("removed", 1), ...lines("added", 1)] }] });
// A binary file: its lines don't show.
const binary = (path) => ({ path, status: "modified", binary: true, additions: 0, deletions: 0, object: "c1", hunks: [] });

// name says what a control in a header is, and how it shows: a Full file that is disabled says so.
function name(el) {
  const label = el.getAttribute("aria-label") || "";
  if (el.className.includes("diff-view")) return "Source | Preview";
  if (label.startsWith("More for ")) return "More";
  if (label.startsWith("Show full file") || label.startsWith("Show changes only")) return el.disabled ? "Full file, disabled" : "Full file";
  if (label.startsWith("No more of ")) return el.disabled ? "Full file, disabled" : "Full file, enabled with nothing to show";
  if (el.tagName === "LABEL" || el.className.includes("checkbox")) return "Viewed";
  return el.tagName + "." + el.className;
}

// headerControls are the controls that show on the right of each file's header, after its spacer, in order.
async function headerControls(files, viewed) {
  answers = { "/orgs/acme/repos/web/diff": { base: "b0", head: "h1", additions: 0, deletions: 0, filesLeftOut: 0, files },
    "/me/viewed": { files: {} } };
  const at = { blob: (sha, path) => "/acme/web/blob/" + sha + "/" + path };
  const [parts] = await diffView("/orgs/acme/repos/web/diff?base=b0&head=h1", at, null, null, viewed ? "/me/viewed" : null, null, null);
  const cards = parts.children.find((c) => c.className === "diff-cards");
  return cards.children.map((card) => {
    const header = card.children[0];
    const right = header.children.slice(header.children.findIndex((c) => c.className === "spacer") + 1);
    return right.filter((c) => !c.hidden).map(name);
  });
}

test("diff file header", async (t) => {
  const cases = [
    { name: "a file with lines outside its change has Full file", files: [modified("main.go")], viewed: true,
      want: [["Full file", "More", "Viewed"]] },
    { name: "an added file has Full file, disabled", files: [added("new.go")], viewed: true,
      want: [["Full file, disabled", "More", "Viewed"]] },
    { name: "a binary file has Full file, disabled", files: [binary("logo.png")], viewed: true,
      want: [["Full file, disabled", "More", "Viewed"]] },
    { name: "without Viewed marks the menu is last", files: [modified("main.go"), added("new.go")], viewed: false,
      want: [["Full file", "More"], ["Full file, disabled", "More"]] },
    { name: "a Markdown file has Source | Preview before Full file", files: [modified("README.md")], viewed: true,
      want: [["Source | Preview", "Full file", "More", "Viewed"]] },
    { name: "an added Markdown file has Source | Preview before a disabled Full file", files: [added("NOTES.md")], viewed: true,
      want: [["Source | Preview", "Full file, disabled", "More", "Viewed"]] },
    { name: "a Markdown file in Preview has Preview's Full file in Source's place, disabled until its document has folds",
      files: [modified("README.md")], viewed: true, view: "preview", want: [["Source | Preview", "Full file, disabled", "More", "Viewed"]] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      stored.clear();
      if (c.view) stored.set("cobranch.diff.markdown", c.view);
      assert.deepEqual(await headerControls(c.files, c.viewed), c.want);
    });
  }
});
