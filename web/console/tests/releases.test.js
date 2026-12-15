// Tests of lib/releases.js, what the Console makes of a Helm release's data: how Helm's status of a revision draws,
// which chart it names, its notes' lines and what a dry run would change. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h uses.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", children: [], attributes: new Map() });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
}
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag) };
const { changesSentence, chartOf, notesLines, releaseTone, releaseWord } = await import("../public/assets/lib/releases.js");

test("releaseTone and releaseWord", async (t) => {
  const cases = [
    { status: "deployed", tone: "success", word: "Deployed" },
    { status: "failed", tone: "danger", word: "Failed" },
    { status: "pending-upgrade", tone: "info", word: "Pending upgrade" },
    { status: "uninstalling", tone: "info", word: "Uninstalling" },
    { status: "uninstalled", tone: "neutral", word: "Uninstalled" },
    { status: "superseded", tone: "neutral", word: "Superseded" },
  ];
  for (const c of cases) {
    await t.test(c.status, () => {
      assert.equal(releaseTone(c.status), c.tone);
      assert.equal(releaseWord(c.status), c.word);
    });
  }
});

test("chartOf", async (t) => {
  const cases = [
    { name: "a chart and its version", release: { chart: "web", chartVersion: "0.4.0" }, want: "web 0.4.0" },
    { name: "a chart without a version", release: { chart: "web" }, want: "web" },
    { name: "a release recorded before deliveries reported charts", release: {}, want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(chartOf(c.release), c.want));
});

test("notesLines", async (t) => {
  const cases = [
    { name: "the blank lines notes end with go", notes: "Installed web.\n\nOpen it.\n\n", want: ["Installed web.", "", "Open it."] },
    { name: "one line", notes: "Installed web.", want: ["Installed web."] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(notesLines(c.notes), c.want));
});

test("changesSentence", async (t) => {
  const cases = [
    { name: "one change", phrases: ["would be installed, as it is missing"], want: "Would be installed, as it is missing" },
    { name: "two", phrases: ["would be upgraded from revision 2, as its chart changed", "its values changed"],
      want: "Would be upgraded from revision 2, as its chart changed and its values changed" },
    { name: "an uninstall", phrases: ["would be uninstalled, with what Helm owns of the 2 objects it holds"],
      want: "Would be uninstalled, with what Helm owns of the 2 objects it holds" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(changesSentence(c.phrases), c.want));
});
