// Tests that the Console's copies of the design pages' diagrams (public/assets/frames/designs/), which draw an issue
// description's Flow and Sequence, stay the same as the design pages' own (docs/cobranch/designs/components/), and
// that a description's data draws no markup of its own in them. The Console's image is built from web/console alone,
// so it can't link to them. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { flow, seq } from "../public/assets/frames/designs/diagrams.js";

test("the design pages' diagrams, copied", async (t) => {
  for (const name of ["diagrams.js", "components.css"]) {
    await t.test(name, async () => {
      const [copy, design] = await Promise.all([new URL("../public/assets/frames/designs/" + name, import.meta.url),
        new URL("../../../docs/cobranch/designs/components/" + name, import.meta.url)].map((url) => readFile(url, "utf8")));
      assert.ok(copy === design, "public/assets/frames/designs/" + name + " differs from docs/cobranch/designs/components/" + name + ": copy it again");
    });
  }
});

test("a description's data draws only the diagram's own markup", async (t) => {
  const markup = '"><img src="https://example.com/t.png">';
  const nodes = [{ id: "a", x: 0, y: 0, title: "A", tone: markup }, { id: "b", x: 240, y: 0, title: "B" }];
  const cases = [
    { name: "a node's tone", svg: flow({ nodes }) },
    { name: "an edge's tone", svg: flow({ nodes, edges: [{ from: "a", to: "b", tone: markup, both: true }] }) },
    { name: "a group's tone", svg: flow({ nodes, groups: [{ x: 0, y: 0, w: 400, h: 120, tone: markup }] }) },
    { name: "a text's class and anchor", svg: flow({ nodes, texts: [{ x: 0, y: 0, text: "t", cls: markup, anchor: markup }] }) },
    { name: "a width", svg: flow({ nodes, width: markup }), viewBox: "0 0 760 " },
    { name: "an actor's, a message's and a note's tone", svg: seq({ width: markup, actors: [{ id: "a", name: "A", tone: markup }, { id: "b", name: "B" }],
      steps: [{ from: "a", to: "b", text: "hi", tone: markup }, { note: "n", over: ["a"], tone: markup }] }), viewBox: "0 0 760 " },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      assert.doesNotMatch(c.svg, /<img|tone-"/);
      if (c.viewBox) assert.ok(c.svg.includes('viewBox="' + c.viewBox), c.svg.slice(0, 120));
    });
  }
  await t.test("a known tone draws", () => assert.match(flow({ nodes: [{ id: "a", x: 0, y: 0, title: "A", tone: "danger" }] }), /class="box tone-danger"/));
});
