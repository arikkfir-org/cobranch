// Tests of lib/listchange.js, which says whether a change to a list a page follows shows on that page: a branch's
// files ask past the changes of the repository's other branches. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { listChanged, sameHead } from "../public/assets/lib/listchange.js";

const branch = (name, head, status) => ({ name, head, status });

test("sameHead", async (t) => {
  const cases = [
    { name: "nothing changed", branches: [branch("main", "a")], want: true },
    { name: "another branch was pushed", branches: [branch("main", "a"), branch("topic", "b", "processing")], want: true },
    { name: "another branch's status changed", branches: [branch("main", "a"), branch("topic", "b", "ready")], want: true },
    { name: "the branch was pushed", branches: [branch("main", "c"), branch("topic", "b")], want: false },
    { name: "the branch is gone", branches: [branch("topic", "a")], want: false },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(sameHead(c.branches, "main", "a"), c.want));
});

test("listChanged", async (t) => {
  // What a push of a new branch does to the repository's branches: the branch, then each change of its status.
  const push = ["processing", "blocked", "ready"].map((status) => ({ tag: status, data: { branches: [branch("main", "a"), branch("topic", "b", status)] } }));
  const pushed = { tag: "pushed", data: { branches: [branch("main", "c")] } };
  const onMain = (d) => sameHead(d.branches, "main", "a");
  const cases = [
    { name: "a list still the one read changes nothing", answers: [null], same: undefined, wantDrawCount: 0 },
    { name: "a page of the whole list draws again at each change", answers: push, same: undefined, wantDrawCount: 3 },
    { name: "a page of one branch's files draws nothing again for another's push", answers: push, same: onMain, wantDrawCount: 0 },
    { name: "a page of one branch's files draws again once for a push to it", answers: [...push, pushed], same: onMain, wantDrawCount: 1 },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(c.answers.filter((a) => listChanged(a, c.same)).length, c.wantDrawCount));
  }
});
