// Tests that the Console's copies of the design pages' diagrams (public/assets/frames/designs/), which draw an issue
// description's Flow and Sequence, stay the same as the design pages' own (docs/cobranch/designs/components/). The
// Console's image is built from web/console alone, so it can't link to them. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";

test("the design pages' diagrams, copied", async (t) => {
  for (const name of ["diagrams.js", "components.css"]) {
    await t.test(name, async () => {
      const [copy, design] = await Promise.all([new URL("../public/assets/frames/designs/" + name, import.meta.url),
        new URL("../../../docs/cobranch/designs/components/" + name, import.meta.url)].map((url) => readFile(url, "utf8")));
      assert.ok(copy === design, "public/assets/frames/designs/" + name + " differs from docs/cobranch/designs/components/" + name + ": copy it again");
    });
  }
});
