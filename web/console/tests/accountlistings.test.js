// Tests of the widths of Account's lists (pages/settings.css): a card cuts what is past its edge, so a row's button
// shows only while no text makes its table wider than the card. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const settingsCSS = readFileSync(new URL("../public/assets/pages/settings.css", import.meta.url), "utf8");

test("a token's permissions, however many, never widen its list", () => {
  const rule = /^\.listing td:first-child \.row-meta \{([^}]*)\}/m.exec(settingsCSS);
  assert.ok(rule, "nothing keeps the line of a token's permissions from widening its list");
  const cases = [
    { name: "the line asks for no width of its own", want: /(^|[;\s])width: 0;/ },
    { name: "the line fills the column it is given", want: /min-width: 100%;/ },
  ];
  for (const c of cases) assert.match(rule[1], c.want, c.name);
});
