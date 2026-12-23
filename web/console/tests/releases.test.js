// Tests of lib/releases.js, what the Console makes of a Helm release's data: how Helm's status of a revision draws,
// which chart it names, its notes' lines, what a dry run would change and why a release shows no notes. Run with `node --test web/console/tests/`.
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
const { changesSentence, chartOf, notesLines, releaseNoteText, releaseTone, releaseWord } = await import("../public/assets/lib/releases.js");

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

test("releaseNoteText", async (t) => {
  const site = { name: "site", namespace: "shop", uninstalled: false };
  const cases = [
    { name: "an uninstall Helm reported", r: { ...site, uninstalled: true, revision: 3, status: "uninstalled" }, state: "succeeded", ended: true,
      want: "The commit no longer declares this root, so the delivery uninstalled its release." },
    { name: "an uninstall of a release the cluster didn't hold", r: { ...site, uninstalled: true }, state: "succeeded", ended: true,
      want: "The commit no longer declares this root, and the cluster held no release of it to uninstall." },
    { name: "an uninstall Helm is at", r: { ...site, uninstalled: true }, state: "running", ended: false,
      want: "Helm is at work on it; its revision, status and chart show here once it is done." },
    { name: "a release Helm reported", r: { ...site, revision: 2, status: "deployed" }, state: "succeeded", ended: true, want: null },
    { name: "a dry run of an install, which makes no revision", r: { ...site, changes: ["would be installed, as it isn't installed"] }, state: "succeeded",
      ended: true, want: null },
    { name: "a root waiting on others", r: site, state: "waiting", ended: false,
      want: "Helm starts once the roots it depends on succeed; its revision, status and chart show here once it is done." },
    { name: "a root that never started", r: site, state: "skipped", ended: true, want: "Helm never ran: the root didn't start." },
    { name: "a delivery that ended while the root waited", r: site, state: "waiting", ended: true, want: "Helm never ran: the root didn't start." },
    { name: "a root that failed before Helm reported", r: site, state: "failed", ended: true,
      want: "Helm reported nothing: the root ended before it was done. Its log says why." },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(releaseNoteText(c.r, c.state, c.ended), c.want));
  }
});
