// Tests of the handle between two parts side by side (lib/resizehandle.js): a drag and the keyboard's arrows set the
// width of the part before it within its range, and keep it once it settles; a double click goes back to the first.
// Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as the handle uses.
class Element {
  constructor() {
    Object.assign(this, { className: "", children: [], attributes: new Map(), listeners: new Map(), classList: { add() {}, remove() {} } });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  addEventListener(type, fn) { this.listeners.set(type, fn); }
  dispatch(type, event = {}) { this.listeners.get(type)({ button: 0, pointerId: 1, preventDefault() {}, ...event }); }
  append(...children) { this.children.push(...children); }
  setPointerCapture() {}
}
globalThis.document = { getElementById: () => null, createElement: () => new Element() };
const { resizeHandle } = await import("../public/assets/lib/resizehandle.js");

test("resizing", async (t) => {
  const drag = (from, ...to) => (handle) => {
    handle.dispatch("pointerdown", { clientX: from });
    to.forEach((clientX) => handle.dispatch("pointermove", { clientX }));
    handle.dispatch("lostpointercapture");
  };
  const press = (...keys) => (handle) => keys.forEach((key) => handle.dispatch("keydown", { key }));
  const cases = [
    { name: "a drag sets the width by as much as it moves", act: drag(300, 320, 380), width: 360, kept: [360] },
    { name: "a drag stops at the least width", act: drag(300, 10), width: 200, kept: [200] },
    { name: "a drag stops at the greatest width", act: drag(300, 2000), width: 600, kept: [600] },
    { name: "a press that moves nowhere keeps nothing", act: drag(300), width: 280, kept: [] },
    { name: "another button drags nothing", act: (handle) => { handle.dispatch("pointerdown", { button: 2, clientX: 300 }); handle.dispatch("pointermove", { clientX: 400 }); }, width: 280, kept: [] },
    { name: "moving over it drags nothing", act: (handle) => handle.dispatch("pointermove", { clientX: 400 }), width: 280, kept: [] },
    { name: "the arrows move it a step", act: press("ArrowRight", "ArrowRight", "ArrowLeft"), width: 296, kept: [296, 312, 296] },
    { name: "Home and End take it to its ends", act: press("Home", "End"), width: 600, kept: [200, 600] },
    { name: "another key leaves it", act: press("a"), width: 280, kept: [] },
    { name: "a double click goes back to the first width", act: (handle) => { drag(300, 400)(handle); handle.dispatch("dblclick"); }, width: 280, kept: [380, "reset"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      let width = 280;
      const kept = [];
      const handle = resizeHandle("Width of Files", { range: () => ({ min: 200, max: 600, width }), resize: (to) => { width = to; },
        kept: (to) => kept.push(to), reset: () => { width = 280; kept.push("reset"); } });
      c.act(handle);
      assert.deepEqual({ width, kept }, { width: c.width, kept: c.kept });
      handle.dispatch("focus");
      assert.deepEqual(["min", "max", "now"].map((name) => handle.attributes.get("aria-value" + name)), ["200", "600", String(width)]);
    });
  }
});
