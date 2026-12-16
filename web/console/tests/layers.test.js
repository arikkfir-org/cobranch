// Tests of the app shell's layers in lib/shell.css: a menu the shell opens from a button (lib/menu.js) shows above
// every layer that can hold its button, so the organization switcher's menu shows over the sidebar that slides in on a
// phone and over its scrim. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const shellCSS = readFileSync(new URL("../public/assets/lib/shell.css", import.meta.url), "utf8");

// zIndex is the z-index that the rules whose selector is exactly selector set, wherever they are in shell.css.
function zIndex(selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const rules = [...shellCSS.matchAll(new RegExp("(?:^|[{}\\n])\\s*" + escaped + "\\s*\\{([^}]*)\\}", "g"))];
  const value = rules.map((r) => /z-index:\s*(\d+)/.exec(r[1])).find(Boolean);
  assert.ok(value, "no rule of shell.css for " + selector + " sets a z-index");
  return Number(value[1]);
}

test("a menu the shell opens shows above every layer that can hold its button", () => {
  const popover = zIndex(".app-popover");
  const layers = [
    { name: "the conversation pane over the content", selector: ".app-pane" },
    { name: "the scrim behind a phone's sidebar", selector: ".app.app-sidebar-open .app-scrim" },
    { name: "a phone's sidebar", selector: ".app-sidebar-slot" },
  ];
  for (const layer of layers) assert.ok(popover > zIndex(layer.selector), "a menu shows under " + layer.name);
});

test("the page's progress line stays above a menu", () => {
  assert.ok(zIndex(".app-page-progress") > zIndex(".app-popover"));
});
