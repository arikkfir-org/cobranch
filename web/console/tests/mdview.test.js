// Tests of lib/mdview.js, which tells which files of a diff have a rendered Preview, where the API answers one, and
// keeps the view its viewer last chose. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { chosenView, commentsNote, draftsOn, hasFolds, isMarkdown, markStyle, previewable, previewURL, sidesOf, sideStyle, splitSides } from "../public/assets/lib/mdview.js";

// memoryStorage is a Storage that keeps its items in a Map; with broken, every call throws, as a private window's or a
// full quota's storage may.
const memoryStorage = (items = {}, broken = false) => {
  const kept = new Map(Object.entries(items));
  const check = () => { if (broken) throw new Error("storage refused"); };
  return {
    kept,
    getItem: (k) => { check(); return kept.has(k) ? kept.get(k) : null; },
    setItem: (k, v) => { check(); kept.set(k, String(v)); },
  };
};

const hunks = [{ lines: [] }];

test("isMarkdown", async (t) => {
  const cases = [["README.md", true], ["docs/Guide.MD", true], ["notes.markdown", true], ["a.mdown", true], ["a.mkd", true], ["a.mkdn", true],
    ["main.go", false], ["md", false], ["docs.md/main.go", false], ["README", false], [".md", true], ["a.md.txt", false]];
  for (const [path, want] of cases) await t.test(path, () => assert.equal(isMarkdown(path), want));
});

test("previewable", async (t) => {
  const cases = [
    { name: "a Markdown file whose lines changed", f: { path: "README.md", hunks }, want: true },
    { name: "a Markdown file renamed from one", f: { path: "docs/b.md", oldPath: "docs/a.markdown", hunks }, want: true },
    { name: "a Markdown file renamed from another kind", f: { path: "notes.md", oldPath: "notes.txt", hunks }, want: false },
    { name: "a file renamed to another kind", f: { path: "notes.txt", oldPath: "notes.md", hunks }, want: false },
    { name: "a file that isn't Markdown", f: { path: "main.go", hunks }, want: false },
    { name: "a binary file", f: { path: "a.md", binary: true, hunks }, want: false },
    { name: "a file too large to show", f: { path: "a.md", truncated: true, hunks }, want: false },
    { name: "a file renamed without changes", f: { path: "b.md", oldPath: "a.md", hunks: [] }, want: false },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(previewable(c.f), c.want));
});

test("previewURL", async (t) => {
  const repo = "/orgs/acme/repos/website";
  const cases = [
    { name: "between two commits", d: { base: "b1", head: "h1" }, f: { path: "README.md" }, want: repo + "/markdown-diff?base=b1&head=h1&path=README.md" },
    { name: "a renamed file names its old path", d: { base: "b1", head: "h1" }, f: { path: "docs/b.md", oldPath: "docs/a.md" },
      want: repo + "/markdown-diff?base=b1&head=h1&path=docs%2Fb.md&oldPath=docs%2Fa.md" },
    { name: "a first commit has no base", d: { head: "h1" }, f: { path: "a b&c.md" }, want: repo + "/markdown-diff?head=h1&path=a+b%26c.md" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(previewURL(repo, c.d, c.f), c.want));
});

test("chosenView", async (t) => {
  const key = "cobranch.diff.markdown";
  const cases = [
    { name: "nothing kept shows Source", storage: memoryStorage(), then: () => {}, want: "source", kept: undefined },
    { name: "a kept Preview shows Preview", storage: memoryStorage({ [key]: "preview" }), then: () => {}, want: "preview", kept: "preview" },
    { name: "anything else kept shows Source", storage: memoryStorage({ [key]: "split" }), then: () => {}, want: "source", kept: "split" },
    { name: "choosing Preview keeps it", storage: memoryStorage(), then: (v) => v.set("preview"), want: "preview", kept: "preview" },
    { name: "choosing Source keeps it", storage: memoryStorage({ [key]: "preview" }), then: (v) => v.set("source"), want: "source", kept: "source" },
    { name: "storage that refuses keeps the choice while the page is open", storage: memoryStorage({}, true), then: (v) => v.set("preview"), want: "preview", kept: undefined },
    { name: "no storage keeps the choice while the page is open", storage: null, then: (v) => v.set("preview"), want: "preview" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const view = chosenView(c.storage);
      c.then(view);
      assert.equal(view.get(), c.want);
      if (c.storage) assert.equal(c.storage.kept.get(key), c.kept);
    });
  }
});

test("commentsNote", async (t) => {
  const cases = [[0, 0, 0, ""], [1, 0, 0, "1 thread on this file's lines."], [2, 0, 0, "2 threads on this file's lines."], [0, 1, 0, "1 drafted comment on this file's lines."],
    [3, 2, 0, "3 threads and 2 drafted comments on this file's lines."], [1, 0, 1, "1 thread and 1 drafted reply on this file's lines."],
    [2, 1, 3, "2 threads, 1 drafted comment and 3 drafted replies on this file's lines."]];
  for (const [threadCount, draftCount, replyCount, want] of cases) {
    await t.test(threadCount + ", " + draftCount + " and " + replyCount, () => assert.equal(commentsNote(threadCount, draftCount, replyCount), want));
  }
});

test("markStyle draws every mark the API writes, with tokens alone", () => {
  for (const mark of [".md-added", ".md-removed", ".md-changed", "ins.md-added", "del.md-removed", "a.md-changed", "figure.diagram).md-added", "figure.diagram.md-changed", "details.md-fold>summary"]) assert.ok(markStyle.includes(mark), mark);
  assert.doesNotMatch(markStyle, /#[0-9a-f]{3,8}\b|rgb\(/i);
});

test("sidesOf", async (t) => {
  const cases = [
    { name: "a change between two commits", d: { base: "b1", head: "h1" }, f: { path: "README.md" }, want: [["h1", "README.md"], ["b1", "README.md"]] },
    { name: "a renamed file", d: { base: "b1", head: "h1" }, f: { path: "docs/b.md", oldPath: "docs/a.md" }, want: [["h1", "docs/b.md"], ["b1", "docs/a.md"]] },
    { name: "a diff without a base", d: { head: "h1" }, f: { path: "README.md" }, want: [["h1", "README.md"]] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(sidesOf(c.d, c.f), c.want));
});

test("draftsOn", async (t) => {
  const draft = (sha, path) => ({ anchor: { sha, path } });
  const sides = [["h1", "docs/b.md"], ["b1", "docs/a.md"]];
  const cases = [
    { name: "none drafted", drafts: [], want: 0 },
    { name: "one on each side", drafts: [draft("h1", "docs/b.md"), draft("b1", "docs/a.md")], want: 2 },
    { name: "another file's at the same commits", drafts: [draft("h1", "main.go"), draft("b1", "docs/b.md")], want: 0 },
    { name: "the same path at another commit", drafts: [draft("x9", "docs/b.md"), draft("h1", "docs/b.md")], want: 1 },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(draftsOn(c.drafts, sides), c.want));
});

test("chosenView keeps a choice made from either control", () => {
  const storage = memoryStorage({ "cobranch.diff.markdown": "preview" });
  chosenView(storage).set("source");
  assert.equal(chosenView(storage).get(), "source");
});

test("sideStyle hides the other side's marks", async (t) => {
  const cases = [["old", ".md-added{display:none}"], ["new", ".md-removed{display:none}"]];
  for (const [side, want] of cases) await t.test(side, () => assert.equal(sideStyle(side), want));
});

test("hasFolds", async (t) => {
  const cases = [
    { name: "a fold the API wrote", html: '<p>a</p>\n<details class="md-fold"><summary>2 unchanged blocks</summary>\n<p>b</p>\n<p>c</p>\n</details>', want: true },
    { name: "a document's own details", html: "<details><summary>More</summary><p>b</p></details>", want: false },
    { name: "no details", html: '<p class="md-added">a</p>', want: false },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(hasFolds(c.html), c.want));
});

test("splitSides", async (t) => {
  const cases = [["modified", ["old", "new"]], ["renamed", ["old", "new"]], ["added", [null, "new"]], ["deleted", ["old", null]]];
  for (const [status, want] of cases) await t.test(status, () => assert.deepEqual(splitSides(status), want));
});
