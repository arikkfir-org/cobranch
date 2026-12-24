// Tests of subjectLine and plainSubject in lib/subjectline.js: an issue's subject line, its inline Markdown rendered,
// and its words without their marks. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h uses.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", children: [] });
  }
  setAttribute() {}
  addEventListener() {}
  append(...children) { this.children.push(...children); }
}
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag) };
const { plainSubject, subjectLine } = await import("../public/assets/lib/subjectline.js");

// shape is an element as text: a string as it is, an element as <tag>its children</tag>.
const shape = (node) => (typeof node === "string" ? node : "<" + node.tagName.toLowerCase() + ">" + node.children.map(shape).join("") + "</" + node.tagName.toLowerCase() + ">");

test("subjectLine", async (t) => {
  const cases = [
    { name: "plain words", text: "Fix the footer", want: "Fix the footer" },
    { name: "code", text: "Make `git push` wait", want: "Make <code>git push</code> wait" },
    { name: "nothing renders inside code", text: "Rename `**kwargs`", want: "Rename <code>**kwargs</code>" },
    { name: "bold", text: "Fix **every** link", want: "Fix <strong>every</strong> link" },
    { name: "bold with underscores", text: "Fix __every__ link", want: "Fix <strong>every</strong> link" },
    { name: "italic", text: "Fix *every* link", want: "Fix <em>every</em> link" },
    { name: "italic with underscores", text: "Fix _every_ link", want: "Fix <em>every</em> link" },
    { name: "underscores inside a word stay", text: "Rename snake_case_name", want: "Rename snake_case_name" },
    { name: "strikethrough", text: "Ship ~~Friday~~ Monday", want: "Ship <del>Friday</del> Monday" },
    { name: "marks inside marks", text: "**Ship `v2` now**", want: "<strong>Ship <code>v2</code> now</strong>" },
    { name: "a link is its text", text: "Follow [the guide](https://example.com/guide)", want: "Follow the guide" },
    { name: "an escaped mark is its character", text: "Price \\*not\\* final", want: "Price *not* final" },
    { name: "an unclosed mark stays", text: "Two * three", want: "Two * three" },
    { name: "HTML stays text", text: "Escape <b>tags</b>", want: "Escape <b>tags</b>" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const line = subjectLine(c.text);
      assert.equal(line.className, "subject-line");
      assert.equal(line.children.map(shape).join(""), c.want);
    });
  }
  await t.test("HTML is a string, not an element", () => assert.deepEqual(subjectLine("<img src=x>").children, ["<img src=x>"]));
  const sizes = [
    { name: "Medium when no size is given", size: undefined, want: "subject-line" },
    { name: "Large", size: "large", want: "subject-line subject-line-large" },
    { name: "Small", size: "small", want: "subject-line subject-line-small" },
  ];
  for (const c of sizes) await t.test(c.name, () => assert.equal(subjectLine("Fix `go vet`", c.size).className, c.want));
});

test("plainSubject", async (t) => {
  const cases = [
    { name: "plain words", text: "Fix the footer", want: "Fix the footer" },
    { name: "every mark goes", text: "**Make** `git push` _wait_ for ~~nothing~~ [it](x)", want: "Make git push wait for nothing it" },
    { name: "an escaped mark is its character", text: "Price \\*not\\* final", want: "Price *not* final" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(plainSubject(c.text), c.want));
});
