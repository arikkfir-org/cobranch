// Tests of lib/automerge.js, which says what a branch's auto-merge is and was: the methods a merge past the queue
// picks between, why it went off, and whether a merged branch merged by itself. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which lib/format.js imports, looks the page's root up as it loads.
globalThis.document = { getElementById: () => null };
const { autoMergeOffParts, autoMergedFor, autoMergedHow, mergeMethods } = await import("../public/assets/lib/automerge.js");

const dana = { id: "p-dana", displayName: "Dana" };
const noa = { id: "p-noa", displayName: "Noa" };

test("mergeMethods names each method and what it does to the base", () => {
  assert.deepEqual(mergeMethods("trunk"), [["merge", "Merge commit", "keeps its commits, and records the merge in a commit of its own"],
    ["fast_forward", "Fast-forward", "moves trunk to its head"]]);
});

test("autoMergeOffParts says why auto-merge went off", () => {
  const cases = [
    { name: "turned off", ended: { reason: "turned_off", by: noa }, want: "Noa turned it off" },
    { name: "turned off by someone since gone", ended: { reason: "turned_off" }, want: "someone since gone turned it off" },
    { name: "a push by someone who may not merge", ended: { reason: "pushed", by: noa, head: "9f3c2e1aa0b1c2d3e4f5" }, want: "Noa pushed 9f3c2e1 and may not merge the branch" },
    { name: "a push without its head", ended: { reason: "pushed", by: noa }, want: "Noa pushed to it and may not merge the branch" },
    { name: "the holder can no longer merge", ended: { reason: "holder_cannot_merge", by: dana, message: "Dana is suspended" },
      want: "it can no longer merge for Dana: Dana is suspended" },
    { name: "the holder can no longer merge, unsaid why", ended: { reason: "holder_cannot_merge", by: dana }, want: "it can no longer merge for Dana" },
    { name: "the holder is gone", ended: { reason: "holder_cannot_merge", message: "Dana is gone" }, want: "Dana is gone" },
    { name: "the holder is gone, unsaid who", ended: { reason: "holder_cannot_merge" }, want: "its holder is gone" },
    { name: "refused for good", ended: { reason: "refused", by: dana, message: "main's /cobranch.yaml doesn't parse" },
      want: "the merge was refused: main's /cobranch.yaml doesn't parse" },
    { name: "merged by itself", ended: { reason: "merged", by: dana }, want: "it merged the branch for Dana" },
    { name: "merged by hand", ended: { reason: "merged_by_hand", by: noa }, want: "Noa merged the branch" },
    { name: "archived", ended: { reason: "archived", by: noa }, want: "Noa archived the branch" },
    { name: "ejected by the merge queue", ended: { reason: "ejected", annotation: "ci/test", candidate: { number: 17, commit: "c0ffee" } },
      want: "the merge queue ejected it: ci/test failed on candidate #17" },
    { name: "ejected by the merge queue for a conflict", ended: { reason: "ejected", message: "it conflicts with main" },
      want: "the merge queue ejected it: it conflicts with main" },
    { name: "a reason this Console doesn't know", ended: { reason: "something_new", by: noa }, want: null },
  ];
  for (const c of cases) assert.equal(autoMergeOffParts(c.ended)?.join("") ?? null, c.want, c.name);
});

test("autoMergeOffParts puts who's drawing of each principal in its place", () => {
  const who = (p) => ({ principal: p.displayName });
  assert.deepEqual(autoMergeOffParts({ reason: "pushed", by: noa, head: "9f3c2e1aa0b1" }, who), [{ principal: "Noa" }, " pushed ", "9f3c2e1", " and may not merge the branch"]);
  assert.deepEqual(autoMergeOffParts({ reason: "holder_cannot_merge", by: dana, message: "Dana is suspended" }, who),
    ["it can no longer merge for ", { principal: "Dana" }, ": Dana is suspended"]);
  assert.deepEqual(autoMergeOffParts({ reason: "turned_off" }, who), ["someone since gone", " turned it off"]);
});

test("autoMergeOffParts puts commit's drawing of the pushed head in its place", () => {
  const commit = (sha) => ({ commit: sha });
  const cases = [
    { name: "a push with its head", ended: { reason: "pushed", by: noa, head: "9f3c2e1aa0b1" },
      want: ["Noa", " pushed ", { commit: "9f3c2e1aa0b1" }, " and may not merge the branch"] },
    { name: "a push without its head", ended: { reason: "pushed", by: noa }, want: ["Noa", " pushed ", "to it", " and may not merge the branch"] },
  ];
  for (const c of cases) assert.deepEqual(autoMergeOffParts(c.ended, undefined, commit), c.want, c.name);
});

test("autoMergedFor answers whom a merged branch, live or archived, merged for by itself", () => {
  const cases = [
    { name: "merged by its auto-merge", b: { status: "merged", merge: { by: dana }, autoMergeEnded: { reason: "merged", by: dana } }, want: dana },
    { name: "merged by its auto-merge, holder gone from the reason", b: { status: "merged", merge: { by: dana }, autoMergeEnded: { reason: "merged" } }, want: dana },
    { name: "merged by its auto-merge, holder gone", b: { status: "merged", autoMergeEnded: { reason: "merged" } }, want: { displayName: "someone since gone" } },
    { name: "merged by hand while on", b: { status: "merged", merge: { by: noa }, autoMergeEnded: { reason: "merged_by_hand", by: noa } }, want: null },
    { name: "merged, never on", b: { status: "merged", merge: { by: noa } }, want: null },
    { name: "not merged", b: { status: "blocked", autoMergeEnded: { reason: "merged", by: dana } }, want: null },
    { name: "archived after its auto-merge merged it", b: { merged: true, merge: { by: dana }, autoMergeEnded: { reason: "merged", by: dana } }, want: dana },
    { name: "archived after a merge by hand", b: { merged: true, merge: { by: noa } }, want: null },
    { name: "archived while on, never merged", b: { merged: false, autoMergeEnded: { reason: "archived", by: noa } }, want: null },
  ];
  for (const c of cases) assert.deepEqual(autoMergedFor(c.b), c.want, c.name);
});

test("autoMergedHow says a branch the merge queue landed merged through the queue, and any other automatically", () => {
  const cases = [
    { name: "landed by the merge queue", ended: { reason: "merged", candidate: { number: 17, commit: "c0ffee" } }, want: "through the queue" },
    { name: "merged by auto-merge", ended: { reason: "merged" }, want: "automatically" },
    { name: "no ending recorded", ended: undefined, want: "automatically" },
  ];
  for (const c of cases) assert.equal(autoMergedHow({ autoMergeEnded: c.ended }), c.want, c.name);
});
