// Tests of the Tab bar in components.css: it scrolls sideways when its tabs don't fit, and never up or down, so a wheel
// turned with the pointer on a page's tabs scrolls the page. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const componentsCSS = readFileSync(new URL("../public/assets/components.css", import.meta.url), "utf8");

// declarations are the properties and values of the rules of components.css whose selector is exactly selector, the
// later rule's value winning.
function declarations(selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const rules = [...componentsCSS.matchAll(new RegExp("(?:^|[{}\\n])\\s*" + escaped + "\\s*\\{([^}]*)\\}", "g"))];
  assert.ok(rules.length, "no rule of components.css for " + selector);
  const values = new Map();
  for (const [, body] of rules) {
    for (const d of body.split(";")) {
      const at = d.indexOf(":");
      if (at > 0) values.set(d.slice(0, at).trim(), d.slice(at + 1).trim());
    }
  }
  return values;
}

test("a tab bar scrolls sideways and never up or down", () => {
  const bar = declarations(".tab-bar");
  assert.equal(bar.get("overflow-x"), "auto", "a tab bar whose tabs don't fit no longer scrolls sideways");
  // A box that scrolls sideways scrolls up and down too unless it says otherwise, and the selected tab's underline
  // reaches a pixel below the bar (.tab's margin-bottom), so the bar would take the wheel from the page.
  assert.match(bar.get("overflow-y") ?? "", /^(hidden|clip)$/, "a tab bar scrolls up and down, taking the wheel from the page");
});
